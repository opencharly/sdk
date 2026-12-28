package sdk

import (
	"context"
	"strings"
	"testing"

	"github.com/opencharly/spec/callerror"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
)

func TestABuildRowAnswersTheArtifactOfItsBuilder(t *testing.T) {
	const digest = "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	const input = `{"identity":"web","start":{"form":"image","digest":"` + digest + `"},"form":"image","os":{},"init":{},"label":{"box":"web","os":"fedora"},"ir":[{"env":{"name":"A","value":"b","append":false}}]}`
	header := func(key string) string {
		return `{"call_id":"` + strings.Repeat("0", 32) + `","key":"` + key + `","project":"` + digest + `","deadline":"60s"}`
	}
	row := NewBuildRow(func(ctx context.Context, core *Executor, in spec.BuildInput) (spec.WireArtifactRef, error) {
		if called, ok := CallHeaderFromContext(ctx); core == nil || !ok || called.Key != "kind:candy" {
			t.Errorf("the builder has the executor %v and the header %+v", core, called)
		}
		if len(in.Ir) == 0 {
			return spec.WireArtifactRef{}, callerror.Errorf("unmet", "nothing to build")
		}
		return spec.WireArtifactRef{Form: in.Form, Digest: in.Start.Digest}, nil
	})
	ctx := ContextWithExecutor(t.Context(), NewInProcExecutor(nil, "web"))
	for _, c := range []struct{ key, input, reply, failure string }{
		{"kind:candy", input, `{"artifact":{"form":"image","digest":"` + digest + `"}}`, ""},
		{"kind:candy", strings.Replace(input, `[{"env":{"name":"A","value":"b","append":false}}]`, "[]", 1), "", "web: unmet: nothing to build"},
		{"kind:candy", strings.Replace(input, `"form":"image","os"`, `"form":"tape","os"`, 1), "", "form"},
		{"kind:pod", input, "", `the key "kind:pod" has no build`},
	} {
		reply, err := row.Build(ctx, &pb.BuildInput{Build: []byte(c.input), HeaderJson: []byte(header(c.key))})
		if c.failure == "" {
			if err != nil || string(reply.GetBuild()) != c.reply || reply.GetCallId() != strings.Repeat("0", 32) {
				t.Errorf("%s: got %s, %v", c.input, reply, err)
			}
			continue
		}
		if failed := callerror.Received(err, nil); failed == nil || !strings.Contains(failed.Error(), c.failure) {
			t.Errorf("%s %s: got %v, want %q", c.key, c.input, failed, c.failure)
		}
	}
}
