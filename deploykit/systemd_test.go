package deploykit

import (
	"errors"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/opencharly/spec/proc/reexectest"
)

// The unit and timer golden tests both live in this file and share this `-update` switch:
// the emitted text is what the operator reads and what systemd parses, so a change to it
// must be a reviewable diff, never a silent drift.
var updateGoldens = false

func TestMain(m *testing.M) {
	flag.BoolVar(&updateGoldens, "update", false, "regenerate testdata/*.golden")
	reexectest.Record()
	own, err := os.MkdirTemp("", "charly-deploykit-test-") // no test writes into the cache or the runtime directory of the user
	if err == nil {
		err = errors.Join(os.Setenv("CHARLY_CACHE_HOME", filepath.Join(own, "cache")), os.Setenv("CHARLY_RUNTIME_DIR", filepath.Join(own, "run")))
	}
	if err != nil {
		panic(err)
	}
	code := reexectest.Main(m)
	_ = os.RemoveAll(own)
	os.Exit(code)
}

func checkGolden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", name)
	if updateGoldens {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading %s (run `go test ./deploykit -update` to regenerate): %v", path, err)
	}
	if string(want) != got {
		t.Errorf("%s mismatch:\n--- want ---\n%s\n--- got ---\n%s", name, want, got)
	}
}

func TestGenerateSystemdUnitGolden(t *testing.T) {
	got := GenerateSystemdUnit(SystemdUnitConfig{
		Name:        "web",
		Description: "charly deployment web",
		StartArgv:   []string{"/usr/bin/nerdctl", "run", "--rm", "--name", "web", "--userns=keep-id:uid=1000,gid=1000", "img"},
		StopArgv:    []string{"/usr/bin/nerdctl", "stop", "web"},
		ExecStartPre: [][]string{
			{"/usr/bin/nerdctl", "rm", "-f", "web"},
		},
		Environment:      map[string]string{"B": "two words", "A": "100%", "C": "plain"},
		WorkingDirectory: "/home/u",
	})
	checkGolden(t, "systemd-unit.service.golden", got)
}

func TestGenerateSystemdUnitOneshotGolden(t *testing.T) {
	got := GenerateSystemdUnit(SystemdUnitConfig{
		Name:        "nightly",
		Description: "charly workflow nightly",
		StartArgv:   []string{"/usr/local/bin/charly", "-C", "/home/u/p/.opencharly/pipelines/nightly", "task", "_pipeline-nightly-run", "--output"},
		StopArgv:    []string{"/usr/bin/true"},
		Type:        "oneshot",
		OmitStop:    true,
	})
	checkGolden(t, "systemd-oneshot.service.golden", got)
}

func TestGenerateSystemdUnitEmptyStart(t *testing.T) {
	if got := GenerateSystemdUnit(SystemdUnitConfig{Name: "x"}); got != "" {
		t.Errorf("a unit with no StartArgv must render empty, got:\n%s", got)
	}
}

func TestGenerateSystemdTimerGolden(t *testing.T) {
	got := GenerateSystemdTimer(TimerConfig{
		Name:               "nightly",
		Description:        "charly workflow nightly",
		OnCalendar:         "*-*-* 03:00:00",
		Persistent:         true,
		RandomizedDelaySec: "15m",
		Service: SystemdUnitConfig{
			StartArgv: []string{"/usr/local/bin/charly", "-C", "/home/u/p/.opencharly/pipelines/nightly", "task", "_pipeline-nightly-run", "--output"},
		},
	})
	checkGolden(t, "systemd-timer.timer.golden", got)
}

func TestGenerateTimerServiceIsOneshotAndStopless(t *testing.T) {
	got := GenerateTimerService(TimerConfig{
		Name:       "nightly",
		OnCalendar: "*-*-* 03:00:00",
		Service: SystemdUnitConfig{
			StartArgv: []string{"/usr/local/bin/charly", "task", "run"},
			StopArgv:  []string{"/usr/bin/true"},
		},
	})
	if !strings.Contains(got, "Type=oneshot\n") {
		t.Errorf("timer service must be Type=oneshot:\n%s", got)
	}
	if strings.Contains(got, "ExecStop=") {
		t.Errorf("timer service must carry no ExecStop:\n%s", got)
	}
	if !strings.Contains(got, "Restart=no\n") || strings.Contains(got, "RestartSec=") {
		t.Errorf("timer service must default to Restart=no without RestartSec:\n%s", got)
	}
	checkGolden(t, "systemd-timer.service.golden", got)
}

func TestGenerateSystemdTimerEmptyOnCalendar(t *testing.T) {
	if got := GenerateSystemdTimer(TimerConfig{Name: "x"}); got != "" {
		t.Errorf("a timer with no OnCalendar must render empty, got:\n%s", got)
	}
}
