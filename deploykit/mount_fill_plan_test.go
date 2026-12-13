package deploykit

import (
	"errors"
	"io/fs"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/opencharly/spec/spec"
)

func fillPlan() spec.MountFillPlan {
	return spec.MountFillPlan{Mounts: []spec.MountFill{{Volume: "app--data", Path: "/data", Pull: []spec.Pull{
		{"command": "a", "guard": map[string]any{"creates": "/data/a"}},
		{"command": "b", "guard": map[string]any{"creates": "/data/b"}, "timeout": "20m"},
		{"command": "c", "guard": map[string]any{"creates": "/data/c"}, "timeout": "1h", "background": true},
		{"url": "https://example.org/x"},
	}}}}
}

// The plan the unit reads is the plan config wrote; a plan with no mount leaves no file.
func TestMountFillPlanRoundTrip(t *testing.T) {
	root := t.TempDir()
	if err := WriteMountFillPlan(root, "charly-app", fillPlan()); err != nil {
		t.Fatalf("write: %v", err)
	}
	got, err := ReadMountFillPlan(root, "charly-app")
	if err != nil || !reflect.DeepEqual(got, fillPlan()) {
		t.Fatalf("read = %+v, %v; want what was written", got, err)
	}
	if err := WriteMountFillPlan(root, "charly-app", spec.MountFillPlan{}); err != nil {
		t.Fatalf("write empty: %v", err)
	}
	if _, err := os.Stat(MountFillPlanPath(root, "charly-app")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("stat = %v, want no plan file", err)
	}
	if err := WriteMountFillPlan(root, "charly-app", spec.MountFillPlan{}); err != nil {
		t.Errorf("removing an absent plan: %v", err)
	}
}

// The start timeout counts the foreground command rows: the default 60s and 20m, not the
// background hour.
func TestMountFillTimeout(t *testing.T) {
	got, err := MountFillTimeout(fillPlan())
	if err != nil || got != 21*time.Minute {
		t.Fatalf("MountFillTimeout = %v, %v; want 21m", got, err)
	}
}

// A unit with a fill runs it after the container is up and allows its rows their time; without
// one it renders neither.
func TestGenerateQuadlet_MountFill(t *testing.T) {
	cfg := QuadletConfig{BoxName: "app", ImageRef: "localhost/app:1", CharlyBin: "/usr/bin/charly",
		CharlyEnv: []string{"CHARLY_STATE_HOME=/state"}, MountFill: true, MountFillTimeout: 21 * time.Minute}
	got := GenerateQuadlet(cfg)
	for _, want := range []string{"ExecStartPost=/usr/bin/charly config fill app\n", "TimeoutStartSec=2160\n", `Environment="CHARLY_STATE_HOME=/state"`} {
		if !strings.Contains(got, want) {
			t.Errorf("unit lacks %q:\n%s", want, got)
		}
	}
	cfg.MountFill, cfg.MountFillTimeout = false, 0
	if plain := GenerateQuadlet(cfg); strings.Contains(plain, "config fill") || !strings.Contains(plain, "TimeoutStartSec=900\n") {
		t.Errorf("a unit with no fill renders one:\n%s", plain)
	}
}
