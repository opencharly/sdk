package sdk

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/opencharly/spec/callerror"
	"github.com/opencharly/spec/climodel"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
)

// Builder makes an artifact of the start artifact, the IR and the form of a request, and names what it put into the
// `artifact` store. It reaches core through the Executor.
type Builder func(context.Context, *Executor, spec.BuildInput) (spec.WireArtifactRef, error)

// BuildRow serves `build` of the kind `candy` (D-ROLE-1). The plugin embeds it beside its KindRow in its CharlyServer.
type BuildRow struct{ build Builder }

// NewBuildRow serves `build` with this Builder.
func NewBuildRow(build Builder) *BuildRow { return &BuildRow{build} }

// Build answers the artifact.
func (r *BuildRow) Build(ctx context.Context, request *pb.BuildInput) (*pb.BuildOutput, error) {
	var header spec.CallHeader
	if err := climodel.DecodeReceivedJSON("#CallHeader", request.GetHeaderJson(), &header); err != nil {
		return nil, ofNode(err, "")
	}
	var in spec.BuildInput
	err := climodel.DecodeReceivedJSON("#BuildInput", request.GetBuild(), &in)
	if err == nil && header.Key != "kind:candy" {
		err = fmt.Errorf("the key %q has no build", header.Key)
	}
	if err != nil {
		return nil, ofNode(err, in.Identity)
	}
	ctx = ContextWithCallHeader(ctx, request.GetHeaderJson())
	core, err := ExecutorForInvoke(ctx, string(in.Identity))
	if err != nil {
		return nil, ofNode(callerror.Errorf("unavailable", "%s", err), in.Identity)
	}
	artifact, err := r.build(ctx, core, in)
	if err != nil {
		return nil, ofNode(err, in.Identity)
	}
	out, err := json.Marshal(spec.BuildOutput{Artifact: artifact})
	if err != nil {
		return nil, ofNode(callerror.Errorf("internal", "%s", err), in.Identity)
	}
	return &pb.BuildOutput{Build: out, CallId: string(header.CallID)}, nil
}
