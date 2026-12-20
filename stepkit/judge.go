package stepkit

import (
	"fmt"
	"strings"

	"github.com/opencharly/spec/matchers"
	"github.com/opencharly/spec/spec"
)

// judge.go — D-ROLE-5: a verb observes once and core applies the step's skip_exit,
// expect_non_zero, exit_status, stdout and stderr to that observation, the same for every verb.

// Judge is the verdict of step over what it observed.
func Judge(step *spec.Step, out spec.CheckOutput) spec.CheckResult {
	result := func(status spec.Status, format string, a ...any) spec.CheckResult {
		return spec.CheckResult{Status: status, Message: fmt.Sprintf(format, a...)}
	}
	if step.SkipExit != nil && out.ExitStatus == *step.SkipExit {
		return result(spec.StatusSkip, "exit=%d: nothing ran", out.ExitStatus)
	}
	want := 0
	if step.ExitStatus != nil {
		want = *step.ExitStatus
	}
	switch {
	case step.ExpectNonZero && out.ExitStatus == 0:
		return result(spec.StatusFail, "exit=0, want non-zero")
	case !step.ExpectNonZero && out.ExitStatus != want:
		return result(spec.StatusFail, "exit=%d, want %d: %s", out.ExitStatus, want, preview(out.Stderr))
	}
	for _, stream := range []struct {
		name, text string
		matcher    *spec.Matcher
	}{{"stdout", out.Stdout, step.Stdout}, {"stderr", out.Stderr, step.Stderr}} {
		if stream.matcher == nil {
			continue
		}
		if err := matchers.Match(stream.text, *stream.matcher); err != nil {
			return result(spec.StatusFail, "%s: %v (got: %s)", stream.name, err, preview(stream.text))
		}
	}
	for _, text := range []string{out.Stdout, out.Stderr} {
		if strings.TrimSpace(text) != "" {
			return result(spec.StatusPass, "%s", strings.TrimSpace(text))
		}
	}
	return result(spec.StatusPass, "exit=%d", out.ExitStatus)
}

// preview keeps a verdict message readable.
func preview(s string) string {
	s = strings.TrimSpace(s)
	const most = 400
	if len(s) > most {
		return s[:most] + "…"
	}
	return s
}
