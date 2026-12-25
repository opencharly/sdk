package sdk

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/opencharly/spec/callerror"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
)

// DriverMethods are the methods a driver serves (D-DRV-3). A method it leaves nil is no part of its reply to
// `describe`, so core never calls it (D-ROLE-1).
type DriverMethods struct {
	Transition func(context.Context, spec.TransitionInput) error
	Status     func(context.Context, spec.NodeInput) (spec.StatusOutput, error)
	Venue      func(context.Context, spec.NodeInput) (spec.VenueOutput, error)
	Grant      func(context.Context, spec.GrantInput) (spec.GrantOutput, error)
	Admit      func(context.Context, spec.AdmitInput) (spec.AdmitOutput, error)
	Activate   func(context.Context, spec.ActivateInput) error
}

// DriverRow serves the methods of one driver word. A plugin that serves other keys too embeds it beside *Meta
// and their rows in its CharlyServer.
type DriverRow struct {
	word  string
	serve DriverMethods
}

// NewDriverRow serves the methods of the driver word.
func NewDriverRow(word string, methods DriverMethods) *DriverRow { return &DriverRow{word, methods} }

// NewDriverServer is the whole CharlyServer of a plugin that serves only this driver.
func NewDriverServer(module spec.Module, word string, methods DriverMethods) pb.CharlyServer {
	row := NewDriverRow(word, methods)
	d := spec.DescribeOutput{Module: module}
	d.Method.Driver = row.Method()
	return struct {
		*Meta
		*DriverRow
	}{NewMeta(d), row}
}

// Method names the methods of the driver, for the plugin's reply to `describe` (D-PROTO-5).
func (r *DriverRow) Method() map[string][]spec.Word {
	served := []spec.Word{}
	for _, m := range []struct {
		word spec.Word
		is   bool
	}{
		{"transition", r.serve.Transition != nil}, {"status", r.serve.Status != nil}, {"venue", r.serve.Venue != nil},
		{"grant", r.serve.Grant != nil}, {"admit", r.serve.Admit != nil}, {"activate", r.serve.Activate != nil},
	} {
		if m.is {
			served = append(served, m.word)
		}
	}
	return map[string][]spec.Word{r.word: served}
}

func (r *DriverRow) Transition(ctx context.Context, in *pb.TransitionInput) (*pb.TransitionOutput, error) {
	out, call, err := driverCall(ctx, r, in.GetHeaderJson(), in.GetTransition(), "#TransitionInput", "#Done", done(r.serve.Transition))
	return &pb.TransitionOutput{Transition: out, CallId: call}, err
}

func (r *DriverRow) Status(ctx context.Context, in *pb.StatusInput) (*pb.StatusOutput, error) {
	out, call, err := driverCall(ctx, r, in.GetHeaderJson(), in.GetStatus(), "#NodeInput", "#StatusOutput", r.serve.Status)
	return &pb.StatusOutput{Status: out, CallId: call}, err
}

func (r *DriverRow) Venue(ctx context.Context, in *pb.VenueInput) (*pb.VenueOutput, error) {
	out, call, err := driverCall(ctx, r, in.GetHeaderJson(), in.GetVenue(), "#NodeInput", "#VenueOutput", r.serve.Venue)
	return &pb.VenueOutput{Venue: out, CallId: call}, err
}

func (r *DriverRow) Grant(ctx context.Context, in *pb.GrantInput) (*pb.GrantOutput, error) {
	out, call, err := driverCall(ctx, r, in.GetHeaderJson(), in.GetGrant(), "#GrantInput", "#GrantOutput", r.serve.Grant)
	return &pb.GrantOutput{Grant: out, CallId: call}, err
}

func (r *DriverRow) Admit(ctx context.Context, in *pb.AdmitInput) (*pb.AdmitOutput, error) {
	out, call, err := driverCall(ctx, r, in.GetHeaderJson(), in.GetAdmit(), "#AdmitInput", "#AdmitOutput", r.serve.Admit)
	return &pb.AdmitOutput{Admit: out, CallId: call}, err
}

func (r *DriverRow) Activate(ctx context.Context, in *pb.ActivateInput) (*pb.ActivateOutput, error) {
	out, call, err := driverCall(ctx, r, in.GetHeaderJson(), in.GetActivate(), "#ActivateInput", "#Done", done(r.serve.Activate))
	return &pb.ActivateOutput{Activate: out, CallId: call}, err
}

func done[In any](f func(context.Context, In) error) func(context.Context, In) (spec.Done, error) {
	if f == nil {
		return nil
	}
	return func(ctx context.Context, in In) (spec.Done, error) { return spec.Done{}, f(ctx, in) }
}

// driverCall holds one call to the contract: its header, its input and its answer under their definitions
// (D-PROTO-6).
func driverCall[In, Out any](ctx context.Context, r *DriverRow, headerJSON, payload []byte, takes, answers string, serve func(context.Context, In) (Out, error)) ([]byte, string, error) {
	var header spec.CallHeader
	if err := readMessage("#CallHeader", headerJSON, &header); err != nil {
		return nil, "", ofNode(err, "")
	}
	call := string(header.CallID)
	var about struct {
		Identity spec.Ref `json:"identity"`
	}
	var in In
	err := readMessage(takes, payload, &in)
	if err == nil {
		err = json.Unmarshal(payload, &about)
	}
	if err == nil && (string(header.Key) != "driver:"+r.word || serve == nil) {
		err = fmt.Errorf("driver:%s does not serve this method under the key %q", r.word, header.Key)
	}
	if err != nil {
		return nil, call, ofNode(err, about.Identity)
	}
	out, err := serve(ContextWithCallHeader(ctx, headerJSON), in)
	if err != nil {
		return nil, call, ofNode(err, about.Identity)
	}
	raw, err := json.Marshal(out)
	if err == nil {
		var held any
		err = readMessage(answers, raw, &held)
	}
	if err != nil {
		return nil, call, ofNode(callerror.Errorf("internal", "the answer of driver:%s: %s", r.word, err), about.Identity)
	}
	return raw, call, nil
}
