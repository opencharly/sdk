package statekit

import (
	"encoding/json"
	"errors"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
)

// host.go — the host's `get`/`put`/`state_commit` (DESIGN §4.6) for the `state` row of the store
// table, over the wire messages opencharly/spec#483 added to ExecutorService. charly's reverse server
// delegates its three RPCs here, so the serving logic lives once, beside the store it serves.
//
// PERMISSION (D-PROTO-12, the §4.6 "Permitted when" column): a `state` get, put or commit is allowed
// only when "the caller's plugin owns that deployment's kind". The host derives that from the call it
// serves — never from anything the plugin asserts — and hands it here as a Scope. A request with no
// Scope, or one naming a deployment the scope does not cover, is answered PermissionDenied: the
// table's `denied`.
//
// THE OTHER ROWS. `content`, `secret` and `config` are rows of the same table but have no server-side
// store yet; they answer Unimplemented naming opencharly/charly#1362, which tracks them — an explicit,
// named refusal, never a nil-embedded panic and never a silent empty value.

// unservedRows is the issue the unserved store rows name.
const unservedRows = "opencharly/charly#1362"

// Scope is what the host knows about the call a host request serves (D-PROTO-12).
type Scope struct {
	// OwnsKind reports whether the calling plugin owns the kind of the deployment named identity.
	OwnsKind func(identity spec.Ref) bool
}

func (sc *Scope) permits(identity spec.Ref) bool {
	return sc != nil && sc.OwnsKind != nil && sc.OwnsKind(identity)
}

// ServeGet answers a host `get`.
func (s *Store) ServeGet(scope *Scope, in *pb.StoreGetRequest) (*pb.StoreGetReply, error) {
	var key spec.StoreKeyWire
	if err := json.Unmarshal(in.GetInputJson(), &key); err != nil {
		return nil, status.Errorf(codes.InvalidArgument, "decode #StoreKey: %v", err)
	}
	if key.State == nil {
		return nil, unserved(key.Content != "", key.Secret != "", key.Config != nil)
	}
	if !scope.permits(key.State.Identity) {
		return nil, denied(key.State.Identity)
	}
	v, err := s.Get(*key.State)
	if err != nil {
		return nil, grpcError(err)
	}
	out, err := json.Marshal(spec.StoreValueWire{State: &v})
	if err != nil {
		return nil, status.Errorf(codes.Internal, "encode #StoreValue: %v", err)
	}
	return &pb.StoreGetReply{OutputJson: out}, nil
}

// ServePut answers a host `put`.
func (s *Store) ServePut(scope *Scope, in *pb.StorePutRequest) (*pb.StorePutReply, error) {
	var put spec.PutInputWire
	if err := json.Unmarshal(in.GetInputJson(), &put); err != nil {
		return nil, status.Errorf(codes.InvalidArgument, "decode #PutInput: %v", err)
	}
	if put.State == nil {
		return nil, unserved(put.Content != "", put.Secret != "", false)
	}
	raw, err := json.Marshal(put.Key)
	if err != nil {
		return nil, status.Errorf(codes.InvalidArgument, "decode the state key: %v", err)
	}
	var key spec.StateKey
	if err := json.Unmarshal(raw, &key); err != nil {
		return nil, status.Errorf(codes.InvalidArgument, "decode the state key: %v", err)
	}
	if !scope.permits(key.Identity) {
		return nil, denied(key.Identity)
	}
	digest, err := s.Put(key, *put.State)
	if err != nil {
		return nil, grpcError(err)
	}
	out, err := json.Marshal(spec.PutOutput{Digest: digest})
	if err != nil {
		return nil, status.Errorf(codes.Internal, "encode #PutOutput: %v", err)
	}
	return &pb.StorePutReply{OutputJson: out}, nil
}

// ServeStateCommit answers a host `state_commit`.
func (s *Store) ServeStateCommit(scope *Scope, in *pb.StateCommitRequest) (*pb.Empty, error) {
	var c spec.StateCommitInput
	if err := json.Unmarshal(in.GetInputJson(), &c); err != nil {
		return nil, status.Errorf(codes.InvalidArgument, "decode #StateCommitInput: %v", err)
	}
	if !scope.permits(c.Identity) {
		return nil, denied(c.Identity)
	}
	if err := s.Commit(c); err != nil {
		return nil, grpcError(err)
	}
	return &pb.Empty{}, nil
}

func denied(identity spec.Ref) error {
	return status.Errorf(codes.PermissionDenied, "denied: the calling plugin does not own the kind of deployment %q (D-PROTO-12)", identity)
}

func unserved(content, secret, config bool) error {
	row := "an empty"
	switch {
	case content:
		row = "the content"
	case secret:
		row = "the secret"
	case config:
		row = "the config"
	}
	return status.Errorf(codes.Unimplemented, "%s store row is not served by this host yet (%s); only the state row is", row, unservedRows)
}

func grpcError(err error) error {
	switch {
	case errors.Is(err, ErrNotFound):
		return status.Error(codes.NotFound, err.Error())
	case errors.Is(err, ErrStaleRevision):
		return status.Error(codes.Aborted, err.Error())
	case errors.Is(err, ErrInvalidKey):
		return status.Error(codes.InvalidArgument, err.Error())
	default:
		return status.Error(codes.Internal, err.Error())
	}
}
