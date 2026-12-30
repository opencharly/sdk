package deploykit

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/opencharly/spec/spec"
)

// `#Box.init` is declared in the schema and generated into the Box model, and every
// ResolveInitSystem call site passed a hardcoded "" — so authoring `init: systemd`
// on a box did nothing at all, silently, while the parameter it should have reached
// was fully implemented with a correct fall-through.
func TestAuthoredInitIsRead(t *testing.T) {
	cfg := &spec.Config{}
	cfg.SetBox("declared", spec.Box{Init: "systemd"})
	cfg.SetBox("undeclared", spec.Box{})

	if got := AuthoredInit(cfg, "declared"); got != "systemd" {
		t.Errorf("AuthoredInit(declared) = %q, want systemd — the box's init: is ignored", got)
	}
	if got := AuthoredInit(cfg, "undeclared"); got != "" {
		t.Errorf("AuthoredInit(undeclared) = %q, want empty so auto-detect still applies", got)
	}
	if got := AuthoredInit(nil, "declared"); got != "" {
		t.Errorf("AuthoredInit(nil cfg) = %q, want empty", got)
	}
	if got := AuthoredInit(cfg, "missing"); got != "" {
		t.Errorf("AuthoredInit(missing box) = %q, want empty", got)
	}
}

// Regression guard for the way #Box.init went dead in the first place: a call site
// that passes a hardcoded "" cannot honour an authored init, and nothing else in the
// package would notice.
func TestNoResolveInitSystemCallSitePassesHardcodedEmpty(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), `ResolveInitSystem(`) &&
			strings.Contains(string(b), `, "")`) &&
			strings.Contains(string(b), `ResolveInitSystem(g.Candies, candyOrder, "")`) {
			t.Errorf("%s calls ResolveInitSystem with a hardcoded \"\": an authored "+
				"#Box.init cannot reach it. Pass AuthoredInit(cfg, boxName).", f)
		}
	}
}
