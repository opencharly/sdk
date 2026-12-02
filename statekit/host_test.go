package statekit_test

import (
	"encoding/json"
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/opencharly/sdk/statekit"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
)

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	return b
}

// ownsComfyui is a scope whose calling plugin owns exactly the kind of the deployment "comfyui".
func ownsComfyui() *statekit.Scope {
	return &statekit.Scope{OwnsKind: func(id spec.Ref) bool { return id == "comfyui" }}
}

func TestServeStateRoundTripUnderAPermittingScope(t *testing.T) {
	s := open(t)
	sc := ownsComfyui()
	key := spec.StateKey{Identity: "comfyui", Name: "binding"}

	_, err := s.ServeGet(sc, &pb.StoreGetRequest{InputJson: mustJSON(t, spec.StoreKeyWire{State: &key})})
	if status.Code(err) != codes.NotFound {
		t.Fatalf("get before put: code %v (%v), want NotFound", status.Code(err), err)
	}
	value := spec.Opaque{"env": map[string]any{}}
	put, err := s.ServePut(sc, &pb.StorePutRequest{InputJson: mustJSON(t, spec.PutInputWire{State: &value, Key: key})})
	if err != nil {
		t.Fatalf("put: %v", err)
	}
	var po spec.PutOutput
	_ = json.Unmarshal(put.GetOutputJson(), &po)
	if want, _ := statekit.Digest(value); po.Digest != want {
		t.Fatalf("put digest %s, want %s", po.Digest, want)
	}
	got, err := s.ServeGet(sc, &pb.StoreGetRequest{InputJson: mustJSON(t, spec.StoreKeyWire{State: &key})})
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	var gv spec.StoreValueWire
	_ = json.Unmarshal(got.GetOutputJson(), &gv)
	if gv.State == nil {
		t.Fatal("get returned no state arm")
	}
	if d, _ := statekit.Digest(*gv.State); d != po.Digest {
		t.Fatalf("get returned %v, want the value put", gv.State)
	}

	rev, _ := s.Revision("comfyui")
	stale, _ := statekit.Digest("not the current set")
	if _, err := s.ServeStateCommit(sc, &pb.StateCommitRequest{InputJson: mustJSON(t, spec.StateCommitInput{Identity: "comfyui", Revision: stale})}); status.Code(err) != codes.Aborted {
		t.Fatalf("a stale commit: code %v (%v), want Aborted", status.Code(err), err)
	}
	if _, err := s.ServeStateCommit(sc, &pb.StateCommitRequest{InputJson: mustJSON(t, spec.StateCommitInput{Identity: "comfyui", Revision: rev, Record: []spec.StateRecord{}})}); err != nil {
		t.Fatalf("a current commit: %v", err)
	}
}

// TestStateIsDeniedOutsideTheCallersKind is D-PROTO-12: a request with no scope, or naming a
// deployment the caller's plugin does not own, is denied — and denied BEFORE the store is touched.
func TestStateIsDeniedOutsideTheCallersKind(t *testing.T) {
	s := open(t)
	key := spec.StateKey{Identity: "openwebui", Name: "binding"}
	for name, sc := range map[string]*statekit.Scope{"no scope": nil, "another deployment's kind": ownsComfyui(), "a scope with no owner func": {}} {
		if _, err := s.ServeGet(sc, &pb.StoreGetRequest{InputJson: mustJSON(t, spec.StoreKeyWire{State: &key})}); status.Code(err) != codes.PermissionDenied {
			t.Errorf("%s: get code %v (%v), want PermissionDenied", name, status.Code(err), err)
		}
		if _, err := s.ServePut(sc, &pb.StorePutRequest{InputJson: mustJSON(t, spec.PutInputWire{State: &spec.Opaque{}, Key: key})}); status.Code(err) != codes.PermissionDenied {
			t.Errorf("%s: put code %v (%v), want PermissionDenied", name, status.Code(err), err)
		}
		if _, err := s.ServeStateCommit(sc, &pb.StateCommitRequest{InputJson: mustJSON(t, spec.StateCommitInput{Identity: "openwebui"})}); status.Code(err) != codes.PermissionDenied {
			t.Errorf("%s: commit code %v (%v), want PermissionDenied", name, status.Code(err), err)
		}
	}
	if _, err := s.Get(key); err == nil {
		t.Fatal("a denied put wrote a record")
	}
}

// TestTheUnservedRowsAnswerUnimplementedNamingTheirIssue: content, secret and config refuse
// explicitly, naming the issue that tracks them — never a panic and never an empty value.
func TestTheUnservedRowsAnswerUnimplementedNamingTheirIssue(t *testing.T) {
	s := open(t)
	sc := ownsComfyui()
	for name, key := range map[string]spec.StoreKeyWire{
		"content": {Content: spec.Digest("sha256:" + "aa")},
		"secret":  {Secret: "comfy-api-token"},
		"config":  {Config: &struct{}{}},
	} {
		_, err := s.ServeGet(sc, &pb.StoreGetRequest{InputJson: mustJSON(t, key)})
		if status.Code(err) != codes.Unimplemented || !strings.Contains(err.Error(), "opencharly/charly#1362") || !strings.Contains(err.Error(), name) {
			t.Errorf("get %s: %v, want Unimplemented naming the %s row and opencharly/charly#1362", name, err, name)
		}
	}
	_, err := s.ServePut(sc, &pb.StorePutRequest{InputJson: mustJSON(t, spec.PutInputWire{Secret: "aGVsbG8=", Key: "x"})})
	if status.Code(err) != codes.Unimplemented {
		t.Errorf("put secret: code %v (%v), want Unimplemented", status.Code(err), err)
	}
}

// TestAnEmptyStateRecordIsServedAsAPresentArm: an empty record (a deployment with no bindings) is a
// real value, so a permitted put of it is stored and read back, never answered as an unknown row.
func TestAnEmptyStateRecordIsServedAsAPresentArm(t *testing.T) {
	s := open(t)
	sc := ownsComfyui()
	key := spec.StateKey{Identity: "comfyui", Name: "binding"}
	if _, err := s.ServePut(sc, &pb.StorePutRequest{InputJson: mustJSON(t, spec.PutInputWire{State: &spec.Opaque{}, Key: key})}); err != nil {
		t.Fatalf("put of an empty record: %v", err)
	}
	got, err := s.ServeGet(sc, &pb.StoreGetRequest{InputJson: mustJSON(t, spec.StoreKeyWire{State: &key})})
	if err != nil {
		t.Fatalf("get of an empty record: %v", err)
	}
	var gv spec.StoreValueWire
	_ = json.Unmarshal(got.GetOutputJson(), &gv)
	if gv.State == nil || len(*gv.State) != 0 {
		t.Fatalf("get returned %s, want a present, empty state arm", got.GetOutputJson())
	}
}
