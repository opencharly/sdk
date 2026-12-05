package deploykit

import (
	"strings"
	"testing"

	"github.com/opencharly/spec/proc"
	"github.com/opencharly/spec/proc/reexectest"
)

// The member-DNS diagnostic runs `charly cmd` through the registered charly CLI only: an
// unregistered process — this test binary — gets the not-registered error and executes nothing.
func TestCharlyCmdCapture_UnregisteredExecutesNothing(t *testing.T) {
	read := reexectest.Log(t)
	if _, err := charlyCmdCapture("member", "true"); err == nil || !strings.Contains(err.Error(), "not a registered charly CLI") {
		t.Fatalf("err = %v, want the not-registered refusal", err)
	}
	if got := read(); got != "" {
		t.Fatalf("the test binary was executed with %q", got)
	}
}

// A registered charly CLI runs `cmd <member> <script>` as a child of its own executable.
func TestCharlyCmdCapture_RegisteredRunsItself(t *testing.T) {
	read := reexectest.Log(t)
	t.Cleanup(proc.RegisterCharlyCLI("2026.339.0900"))
	_, _ = charlyCmdCapture("member", "true")
	if got := read(); got != "cmd member true" {
		t.Fatalf("executions = %q, want one `cmd member true`", got)
	}
}
