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

// TypeBind answers what a binding of its type carries beside its name, such as `{"value": …}` for `env`.
type TypeBind func(context.Context, spec.BindInput) (spec.Opaque, error)

// BindName is the TypeBind of a type whose binding carries nothing beside its name, such as `secret`.
func BindName(context.Context, spec.BindInput) (spec.Opaque, error) { return spec.Opaque{}, nil }

// NewTypeServer is the whole CharlyServer of a plugin that serves only this capability type: the module and
// the method of its reply to `describe`, and `bind` (D-CAP-4). A type with a nil bind has no binding of its
// own, such as `device`, which the driver grants: its key stands in the reply without a method, so core never
// calls one (D-ROLE-1). No type served here has an `unbind`.
func NewTypeServer(module spec.Module, word string, bind TypeBind) pb.CharlyServer {
	d := spec.DescribeOutput{Module: module}
	if bind == nil {
		d.Method.Type = map[string][]spec.Word{word: {}}
		return NewMeta(d)
	}
	d.Method.Type = map[string][]spec.Word{word: {"bind"}}
	return &typeServer{NewMeta(d), word, bind}
}

type typeServer struct {
	*Meta
	word string
	bind TypeBind
}

// Bind answers the binding of the pairing that the request holds.
func (s *typeServer) Bind(ctx context.Context, request *pb.BindInput) (*pb.BindOutput, error) {
	var header spec.CallHeader
	if err := climodel.DecodeReceivedJSON("#CallHeader", request.GetHeaderJson(), &header); err != nil {
		return nil, ofNode(err, "")
	}
	var in spec.BindInput
	err := climodel.DecodeReceivedJSON("#BindInput", request.GetBind(), &in)
	if err == nil && string(header.Key) != "type:"+s.word {
		err = fmt.Errorf("the key %q is not the type this plugin serves", header.Key)
	}
	if err != nil {
		return nil, ofNode(err, in.Deployment)
	}
	carried, err := s.bind(ctx, in)
	if err != nil {
		return nil, ofNode(err, in.Deployment)
	}
	out, err := json.Marshal(spec.BindOutput{Binding: spec.Binding{s.word: carried, "name": in.Need.Name}})
	if err != nil {
		return nil, ofNode(callerror.Errorf("internal", "%s", err), in.Deployment)
	}
	return &pb.BindOutput{Bind: out, CallId: string(header.CallID)}, nil
}
