package sdk

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/opencharly/spec/callerror"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
)

// TypeBind answers what a binding of its type carries beside its name, such as `{"value": …}` for `env`.
type TypeBind func(context.Context, spec.BindInput) (spec.Opaque, error)

// NewTypeServer is the whole CharlyServer of a plugin that serves only this capability type: the module and
// the method of its reply to `describe`, and `bind` (D-CAP-4). A nil bind serves a type whose binding carries
// nothing beyond its name. The type has no `unbind`, so core never calls it (D-ROLE-1).
func NewTypeServer(module spec.Module, word string, bind TypeBind) pb.CharlyServer {
	d := spec.DescribeOutput{Module: module}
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
	if err := readMessage("#CallHeader", request.GetHeaderJson(), &header); err != nil {
		return nil, ofNode(err, "")
	}
	var in spec.BindInput
	err := readMessage("#BindInput", request.GetBind(), &in)
	if err == nil && string(header.Key) != "type:"+s.word {
		err = fmt.Errorf("the key %q is not the type this plugin serves", header.Key)
	}
	if err != nil {
		return nil, ofNode(err, in.Deployment)
	}
	carried := spec.Opaque{}
	if s.bind != nil {
		if carried, err = s.bind(ctx, in); err != nil {
			return nil, ofNode(err, in.Deployment)
		}
	}
	out, err := json.Marshal(spec.BindOutput{Binding: spec.Opaque{s.word: carried, "name": in.Need.Name}})
	if err != nil {
		return nil, ofNode(callerror.Errorf("internal", "%s", err), in.Deployment)
	}
	return &pb.BindOutput{Bind: out, CallId: string(header.CallID)}, nil
}
