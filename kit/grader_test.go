package kit

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/opencharly/sdk/stepkit"
	"github.com/opencharly/spec/spec"
)

// grader_test.go — unit tests for the grader mechanism itself. The RunPlan-dispatch-through-a-live-Runner
// tests live in charly (check_feature_grader_test.go) since they need the core
// Runner/spec.LabelDescriptionSet machinery.

// --- parseVerdict --------------------------------------------------------

func TestParseVerdict_Plain(t *testing.T) {
	pass, ev, ok := parseVerdict("some reasoning here\n" + `{"verdict":"pass","evidence":"the port answered PONG"}`)
	if !ok || !pass || ev != "the port answered PONG" {
		t.Fatalf("got pass=%v ev=%q ok=%v", pass, ev, ok)
	}
}

func TestParseVerdict_Fail(t *testing.T) {
	pass, _, ok := parseVerdict(`{"verdict":"fail","evidence":"connection refused"}`)
	if !ok || pass {
		t.Fatalf("got pass=%v ok=%v, want fail", pass, ok)
	}
}

func TestParseVerdict_StreamJSON(t *testing.T) {
	out := `{"type":"system","subtype":"init"}` + "\n" +
		`{"type":"assistant","message":"checking..."}` + "\n" +
		`{"type":"result","subtype":"success","result":"I probed it. {\"verdict\":\"pass\",\"evidence\":\"ok\"}"}`
	pass, ev, ok := parseVerdict(out)
	if !ok || !pass || ev != "ok" {
		t.Fatalf("stream-json: pass=%v ev=%q ok=%v", pass, ev, ok)
	}
}

func TestParseVerdict_NoVerdict(t *testing.T) {
	if _, _, ok := parseVerdict("just prose, no json object at all"); ok {
		t.Fatal("expected no parseable verdict")
	}
}

func TestParseVerdict_LastWins(t *testing.T) {
	// An earlier illustrative example must not beat the final real verdict.
	out := `for example {"verdict":"fail"} but actually {"verdict":"pass","evidence":"done"}`
	pass, ev, ok := parseVerdict(out)
	if !ok || !pass || ev != "done" {
		t.Fatalf("last-wins: pass=%v ev=%q ok=%v", pass, ev, ok)
	}
}

// --- RunAgentOnce -----------------------------------------------------------

func TestRunAIOnce_CapturesStdout(t *testing.T) {
	ai := &spec.Harness{Argv: []spec.Text{"sh", "-c", `echo '{"verdict":"pass","evidence":"ok"}'`}}
	out, _, err := RunAgentOnce(context.Background(), ai, "ignored", 10*time.Second)
	if err != nil {
		t.Fatalf("RunAgentOnce: %v", err)
	}
	if pass, _, ok := parseVerdict(out); !ok || !pass {
		t.Fatalf("verdict not parsed from %q", out)
	}
}

func TestRunAIOnce_SubstitutesPrompt(t *testing.T) {
	ai := &spec.Harness{Argv: []spec.Text{"printf", "%s", "${PROMPT}"}}
	out, _, err := RunAgentOnce(context.Background(), ai, "HELLO-PROMPT-TOKEN", 10*time.Second)
	if err != nil {
		t.Fatalf("RunAgentOnce: %v", err)
	}
	if !strings.Contains(out, "HELLO-PROMPT-TOKEN") {
		t.Fatalf("${PROMPT} not substituted into argv: %q", out)
	}
}

func TestRunAIOnce_Timeout(t *testing.T) {
	ai := &spec.Harness{Argv: []spec.Text{"sleep", "10"}}
	_, _, err := RunAgentOnce(context.Background(), ai, "x", 150*time.Millisecond)
	if err == nil || err.Error() != "grader timed out after 150ms" {
		t.Fatalf("got %v, want the grader's own timeout", err)
	}
}

// D-PROTO-8: a grader without a timeout of its own ends with its step, and nothing it leaves behind holds the step.
func TestTheGraderEndsWithItsStep(t *testing.T) {
	ctx, cancel := context.WithTimeoutCause(t.Context(), 150*time.Millisecond, errors.New("the step ended"))
	defer cancel()
	g := &AgentGrader{Agent: &spec.Harness{Argv: []spec.Text{"sh", "-c", "sleep 60 & sleep 60"}}}
	started := time.Now()
	r := g.Grade(ctx, stepkit.GraderRequest{Text: "it works"})
	if r.Status != StatusFail || !strings.Contains(r.Message, "the step ended") {
		t.Errorf("%v %q, want a failure that says why it ended", r.Status, r.Message)
	}
	if took := time.Since(started); took > 30*time.Second {
		t.Errorf("the grader's child held it for %v", took)
	}
}

func TestRunAIOnce_NoCommand(t *testing.T) {
	if _, _, err := RunAgentOnce(context.Background(), &spec.Harness{}, "x", time.Second); err == nil {
		t.Fatal("expected error for an ai entry with no command")
	}
}

// --- AgentGrader ---------------------------------------------------------

func TestAgentGrader_GradeFail(t *testing.T) {
	ai := &spec.Harness{Argv: []spec.Text{"sh", "-c", `echo '{"verdict":"fail","evidence":"port closed"}'`}}
	g := &AgentGrader{Agent: ai, Target: "check-pod"}
	res := g.Grade(context.Background(), stepkit.GraderRequest{Keyword: "Then", Text: "the port answers"})
	if res.Status != StatusFail {
		t.Fatalf("want StatusFail, got %v", res.Status)
	}
	if !strings.Contains(res.Message, "port closed") {
		t.Fatalf("evidence not surfaced: %q", res.Message)
	}
}

// TestAGraderRefusesATimeoutThatIsNone: neither the one of the call nor the one of the harness is passed over.
func TestAGraderRefusesATimeoutThatIsNone(t *testing.T) {
	for name, g := range map[string]*AgentGrader{
		"the call":    {Timeout: "soon", Agent: &spec.Harness{Argv: []spec.Text{"true"}}},
		"the harness": {Agent: &spec.Harness{Argv: []spec.Text{"true"}, Timeout: "soon"}},
	} {
		if r := g.Grade(t.Context(), stepkit.GraderRequest{Text: "x"}); r.Status != spec.StatusFail || !strings.Contains(r.Message, `invalid timeout "soon"`) {
			t.Errorf("%s: %v %q", name, r.Status, r.Message)
		}
	}
}

func TestAgentGrader_UnparseableIsFail(t *testing.T) {
	ai := &spec.Harness{Argv: []spec.Text{"sh", "-c", `echo "I have no idea"`}}
	g := &AgentGrader{Agent: ai, Target: "check-pod"}
	res := g.Grade(context.Background(), stepkit.GraderRequest{Keyword: "Then", Text: "x"})
	if res.Status != StatusFail {
		t.Fatalf("unparseable grader output must FAIL (never silent pass), got %v", res.Status)
	}
}

// TestAgentGrader_FailedCallIsNoVerdict: a provider failure fails the step and is never reported as
// the harness's own rejection, whatever the CLI prints before it. "agent: <evidence>" is the message
// of an answer; the control rows prove that an answer after the prompt still gets it.
func TestAgentGrader_FailedCallIsNoVerdict(t *testing.T) {
	const (
		quota    = "echo 'API Error: 429 Too Many Requests'"
		noAnswer = "agent grader returned no parseable verdict: "
	)
	for _, c := range []struct {
		name, script, message string
		status                spec.Status
	}{
		{"a 429 alone", quota, noAnswer, StatusFail},
		{"a 429 and exit 1", quota + " >&2; exit 1", "agent grader launch failed: ", StatusFail},
		{"the prompt, then a 429", `printf '%s\n' "$0"; ` + quota, noAnswer, StatusFail},
		{"the prompt quoted, then a 429", `printf '%s\n' "$0" | sed 's/^/> /'; ` + quota, noAnswer, StatusFail},
		{"the prompt wrapped, then a 429", `printf '%s\n' "$0" | fold -w 100; ` + quota, noAnswer, StatusFail},
		{"the prompt, then a rejection", `printf '%s\n' "$0"; echo '{"verdict":"fail","evidence":"it is green"}'`, "agent: it is green", StatusFail},
		{"the prompt, then a confirmation", `printf '%s\n' "$0"; echo '{"verdict":"pass","evidence":"it is blue"}'`, "agent: it is blue", StatusPass},
	} {
		t.Run(c.name, func(t *testing.T) {
			ai := &spec.Harness{Argv: []spec.Text{"sh", "-c", spec.Text(c.script), "${PROMPT}"}}
			res := (&AgentGrader{Agent: ai, Target: "check-pod"}).Grade(context.Background(), stepkit.GraderRequest{Text: "the image is blue", ReadOnly: true})
			if res.Status != c.status || !strings.HasPrefix(res.Message, c.message) {
				t.Fatalf("got status=%v message=%q, want status=%v and the message to begin with %q", res.Status, res.Message, c.status, c.message)
			}
		})
	}
}

// --- buildGraderPrompt ---------------------------------------------------

// TestBuildGraderPrompt_PillarName is the check-coverage gate for the grader
// system prompt naming the ADE pillar ("Agent Driven Evaluation").
func TestBuildGraderPrompt_PillarName(t *testing.T) {
	prompt := buildGraderPrompt(stepkit.GraderRequest{Keyword: "agent-check", Text: "the port answers"}, "check-pod", "")
	if !strings.Contains(prompt, "Agent Driven Evaluation") {
		t.Fatalf("grader prompt must name the pillar 'Agent Driven Evaluation'; got:\n%s", prompt)
	}
}
