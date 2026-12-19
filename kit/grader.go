package kit

// grader.go — the Agent Driven Evaluation (ADE) agent grader (P12a: relocated from
// charly/check_feature_grader.go). AgentGrader is the production StepGrader (the
// interface + GraderRequest live in planrun.go, in this same package): it drives the
// configured `kind: agent` CLI against a live deployment. candy/plugin-check CONSTRUCTS
// an `&AgentGrader{}` value directly (feature_run_gather.go's pluginCheckRunFeatureLive,
// resolving the agent spec via resolveAgentSpec — an InvokeProvider(kind:agent, OpResolve)
// call off the resolved-project envelope's AgentBodies, K1-unblock wave arm 2, no core
// round-trip), so AgentGrader lives in sdk/kit where both a plugin candy and (were core
// ever to need it again) core itself can reference it without a cross-module import.
//
// ADE binds each plan step to a verifier BY SHAPE: a step that embeds a check verb
// (file/http/cdp/mcp/command/…) is graded DETERMINISTICALLY by the runner; a
// prose-only step (an agent-run/agent-check with no verb) binds to an AGENT — this
// grader. The grader spawns the configured `kind: agent` CLI on the host, hands it
// the entity's goal + the step's prose + the live target handle, lets it probe the
// running deployment with the full `charly check` surface, and parses back a
// structured pass/fail verdict.
//
// Bounded by construction: ONE agent invocation per prose step (never the plateau
// loop), wall-clock-capped, and an unparseable / failed / timed-out grader is a FAIL
// with evidence — never a silent pass. The grader is wired only by
// `charly check feature run <deployment>` (a live deployment the agent can reach);
// `charly box feature run` (disposable, no stable target) leaves it nil so prose
// steps stay advisory-skip, and the harness loop never sets it.

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/opencharly/sdk/stepkit"
	"github.com/opencharly/spec/proc"
	"github.com/opencharly/spec/spec"
)

// GraderDefaultTimeout bounds a single grader invocation when neither the
// `charly check feature run --timeout` flag nor the AI entry's own `timeout:` is
// set. Unlike the plateau-bounded harness loop, a grader call MUST be
// wall-clock-bounded so one stuck prose step can't hang an acceptance run.
const GraderDefaultTimeout = 5 * time.Minute

// AgentGrader is the production StepGrader: it drives the configured
// `kind: agent` CLI against a live deployment.
type AgentGrader struct {
	Agent    *spec.Harness // the resolved kind:agent harness (how to launch the CLI)
	Target   string        // the deployment name the agent probes (e.g. "check-pod")
	Instance string        // optional deploy instance
	Timeout  string        // optional Go-duration override (from --timeout)
}

// Grade builds the grader prompt, runs the AI once, and parses its verdict.
func (g *AgentGrader) Grade(ctx context.Context, req stepkit.GraderRequest) stepkit.CheckResult {
	if g == nil || g.Agent == nil {
		return stepkit.CheckResult{CheckResult: spec.CheckResult{Status: StatusFail, Verb: "agent", Message: "agent grader misconfigured (no ai)"}}
	}
	prompt := buildGraderPrompt(req, g.Target, g.Instance)

	timeout := GraderDefaultTimeout
	src := strings.TrimSpace(g.Timeout)
	if src == "" {
		src = strings.TrimSpace(g.Agent.Timeout)
	}
	if src != "" {
		if d, err := time.ParseDuration(src); err == nil && d > 0 {
			timeout = d
		}
	}

	started := time.Now()
	stdout, stderr, err := RunAgentOnce(ctx, g.Agent, prompt, timeout)
	elapsed := time.Since(started)
	if err != nil {
		msg := fmt.Sprintf("agent grader launch failed: %v", err)
		if s := strings.TrimSpace(stderr); s != "" {
			msg += " — " + lastLines(s, 2)
		}
		return stepkit.CheckResult{CheckResult: spec.CheckResult{Status: StatusFail, Verb: "agent", Message: msg, Elapsed: elapsed}}
	}

	pass, evidence, ok := parseVerdict(stdout)
	if !ok {
		return stepkit.CheckResult{CheckResult: spec.CheckResult{
			Status:  StatusFail,
			Verb:    "agent",
			Message: "agent grader returned no parseable verdict: " + lastLines(stdout, 2),
			Elapsed: elapsed,
		}}
	}
	status := StatusFail
	if pass {
		status = StatusPass
	}
	return stepkit.CheckResult{CheckResult: spec.CheckResult{
		Status:  status,
		Verb:    "agent",
		Message: "agent: " + evidence,
		Elapsed: elapsed,
	}}
}

// buildGraderPrompt renders the instruction handed to the grading agent.
// It states the goal, the exact behaviour to verify, the live target to
// probe, the tools available, and the strict single-line JSON verdict
// contract the parser expects back.
func buildGraderPrompt(req stepkit.GraderRequest, target, instance string) string {
	var b strings.Builder
	b.WriteString("You are an acceptance-test grader for Agent Driven Evaluation. ")
	b.WriteString("Decide, from real evidence, whether ONE behaviour holds on a running deployment.\n\n")
	if strings.TrimSpace(req.Description) != "" {
		b.WriteString("Goal (the entity's purpose): ")
		b.WriteString(req.Description)
		b.WriteByte('\n')
	}
	kw := strings.TrimSpace(req.Keyword)
	if kw == "" {
		kw = "agent-check"
	}
	b.WriteString("\nBehaviour to verify — ")
	b.WriteString(kw)
	b.WriteString(": ")
	b.WriteString(req.Text)
	b.WriteString("\n\n")
	b.WriteString("The deployment under test is named '")
	b.WriteString(target)
	b.WriteString("'")
	if strings.TrimSpace(instance) != "" {
		b.WriteString(" (instance '")
		b.WriteString(instance)
		b.WriteString("')")
	}
	b.WriteString(". You MAY gather evidence by running probes against it, e.g.:\n")
	b.WriteString("  charly cmd ")
	b.WriteString(target)
	b.WriteString(" '<shell>'            # run a shell command inside the deployment\n")
	b.WriteString("  charly check live ")
	b.WriteString(target)
	b.WriteString(" --filter cdp   # Chrome DevTools probes (if it runs a browser)\n")
	b.WriteString("  charly check live ")
	b.WriteString(target)
	b.WriteString(" --filter wl   # desktop screenshot / window probes (wl)\n")
	b.WriteString("  charly status ")
	b.WriteString(target)
	b.WriteString("                   # deployment status\n")
	if req.ReadOnly {
		b.WriteString("Use only what is relevant. Do NOT modify the deployment (read-only assessment).\n\n")
	} else {
		b.WriteString("Use only what is relevant. You MAY change the deployment's state to satisfy the behaviour.\n\n")
	}
	b.WriteString("Decide pass ONLY if the evidence positively confirms the behaviour; otherwise fail. ")
	b.WriteString("If you cannot gather evidence, fail.\n\n")
	b.WriteString("Output discipline: your FINAL line MUST be exactly one JSON object and nothing after it:\n")
	b.WriteString(`{"verdict":"pass","evidence":"<one sentence citing the concrete evidence>"}`)
	b.WriteByte('\n')
	b.WriteString(`or {"verdict":"fail","evidence":"<why it does not hold>"}`)
	b.WriteByte('\n')
	return b.String()
}

// RunAgentOnce launches the configured AI CLI exactly once with the given
// prompt and returns its stdout/stderr. It is the bounded, single-shot
// sibling of the harness loop's iteration launcher (candy/plugin-check/harness_loop.go)
// and of LocalCaptureVersion (candy/plugin-check/agent.go) — same host-exec shape, no iteration
// directories, no plateau state. ${PROMPT} in the AI's command argv (and a
// PromptVia: file temp file) is substituted with the prompt text.
func RunAgentOnce(ctx context.Context, ai *spec.Harness, prompt string, timeout time.Duration) (string, string, error) {
	if ai == nil || len(ai.Argv) == 0 {
		return "", "", fmt.Errorf("ai entry has no command")
	}

	argv := make([]string, len(ai.Argv))
	for i, a := range ai.Argv {
		argv[i] = string(a)
	}
	if ai.PromptVia == "file" {
		f, release, err := proc.CreateTempHeld("", "charly-grader-prompt-*.md")
		if err != nil {
			return "", "", fmt.Errorf("writing grader prompt file: %w", err)
		}
		defer release()
		defer func() { _ = os.Remove(f.Name()); proc.UnregisterTempCleanup(f.Name()) }()
		if _, err := f.WriteString(prompt); err != nil {
			_ = f.Close()
			return "", "", err
		}
		_ = f.Close()
		for i := range argv {
			argv[i] = strings.ReplaceAll(argv[i], "${PROMPT_FILE}", f.Name())
		}
	} else {
		for i := range argv {
			argv[i] = strings.ReplaceAll(argv[i], "${PROMPT}", prompt)
		}
	}

	if timeout <= 0 {
		timeout = GraderDefaultTimeout
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmd := exec.CommandContext(cctx, argv[0], argv[1:]...)
	if len(ai.Env) > 0 {
		env := os.Environ()
		for k, v := range ai.Env {
			env = append(env, k+"="+string(v))
		}
		cmd.Env = env
	}
	var stdout, stderr strings.Builder
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if cctx.Err() == context.DeadlineExceeded {
		return stdout.String(), stderr.String(), fmt.Errorf("grader timed out after %s", timeout)
	}
	return stdout.String(), stderr.String(), err
}

// graderVerdict is the JSON shape the grading agent emits.
type graderVerdict struct {
	Verdict  string `json:"verdict"`
	Evidence string `json:"evidence"`
}

// parseVerdict extracts the grader's pass/fail verdict from the AI's output.
// It tolerates two shapes: plain output whose final line is the verdict JSON,
// and `--output-format stream-json` NDJSON whose final {"type":"result"}
// event carries the agent's text in its "result" field. Returns ok=false
// when no `{"verdict":…}` object can be found (caller fails the step).
func parseVerdict(out string) (pass bool, evidence string, ok bool) {
	// First, harvest any stream-json result text so the verdict embedded in
	// the agent's final message is searchable even under NDJSON.
	var text strings.Builder
	text.WriteString(out)
	for line := range strings.SplitSeq(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || !strings.HasPrefix(line, "{") {
			continue
		}
		var ev map[string]any
		if json.Unmarshal([]byte(line), &ev) != nil {
			continue
		}
		if ev["type"] == "result" {
			if r, isStr := ev["result"].(string); isStr {
				text.WriteString("\n")
				text.WriteString(r)
			}
		}
	}

	// Scan for the LAST balanced JSON object that contains "verdict".
	if v, found := lastVerdictObject(text.String()); found {
		var gv graderVerdict
		if json.Unmarshal([]byte(v), &gv) == nil && gv.Verdict != "" {
			return strings.EqualFold(strings.TrimSpace(gv.Verdict), "pass"), gv.Evidence, true
		}
	}
	return false, "", false
}

// lastVerdictObject returns the brace-balanced {...} substring around the LAST
// occurrence of the "verdict" token, so a verdict that follows the agent's
// reasoning (or an earlier illustrative example) wins. Falls back to earlier
// "verdict" occurrences if the nearest one isn't a balanced object.
func lastVerdictObject(s string) (string, bool) {
	const tok = "\"verdict\""
	idx := strings.LastIndex(s, tok)
	for idx >= 0 {
		open := strings.LastIndex(s[:idx], "{")
		if open >= 0 {
			depth := 0
			for j := open; j < len(s); j++ {
				switch s[j] {
				case '{':
					depth++
				case '}':
					depth--
					if depth == 0 {
						return s[open : j+1], true
					}
				}
			}
		}
		// Nearest "verdict" wasn't a balanced object — try an earlier one.
		idx = strings.LastIndex(s[:idx], tok)
	}
	return "", false
}

// lastLines returns the last n non-empty lines of s, joined by " | ", for
// compact one-line error/evidence messages.
func lastLines(s string, n int) string {
	var lines []string
	for l := range strings.SplitSeq(s, "\n") {
		if t := strings.TrimSpace(l); t != "" {
			lines = append(lines, t)
		}
	}
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, " | ")
}
