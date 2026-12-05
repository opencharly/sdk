package kit

import (
	"os"
	"strings"
	"testing"

	"github.com/opencharly/spec/proc"
	"github.com/opencharly/spec/proc/reexectest"
)

// The build of this process's own executable comes from its charly CLI registration, never from
// executing it: this test binary, asked for `version`, would re-run the suite instead.
func TestCharlyVersionOf_OwnExecutableIsNeverExecuted(t *testing.T) {
	read := reexectest.Log(t)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if v, err := CharlyVersionOf(self); err == nil || !strings.Contains(err.Error(), "not a registered charly CLI") {
		t.Fatalf("unregistered CharlyVersionOf(self) = (%q, %v), want the not-registered refusal", v, err)
	}
	t.Cleanup(proc.RegisterCharlyCLI("2026.339.0900"))
	if v, err := CharlyVersionOf(self); err != nil || v != "2026.339.0900" {
		t.Fatalf("registered CharlyVersionOf(self) = (%q, %v), want the registered build", v, err)
	}
	if got := read(); got != "" {
		t.Fatalf("the test binary was executed with %q", got)
	}
}
