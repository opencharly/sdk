package sdk

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"

	"github.com/opencharly/spec/callerror"
	"github.com/opencharly/spec/climodel"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
	"google.golang.org/grpc"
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

	// Those of the subsystem `secret` (D-PROTO-20). A read or an erase of a name the driver keeps no secret under
	// ends with `not_found`, and a store that is locked or does not answer with `unavailable`. No error quotes a value.
	Read      func(context.Context, spec.SecretKey) (spec.SecretValue, error)
	Write     func(context.Context, spec.SecretWrite) error
	Enumerate func(context.Context, spec.EnumerateInput) (spec.NameList, error)
	Erase     func(context.Context, spec.SecretKey) error

	// The long-running ones hand on each arm of their stream as it comes (D-PROTO-10).
	Realize func(context.Context, spec.RealizeInput, Arm) (spec.RealizeOutput, error)
	Log     func(context.Context, spec.LogInput, Arm) error
	Capture func(context.Context, spec.CaptureInput, Arm) (spec.CaptureOutput, error)
	Restore func(context.Context, spec.RestoreInput, Arm) error

	// These two take input as well. The archive of a copy is the Input for `into` and goes to the Output for `from`.
	Copy    func(context.Context, spec.CopyInput, Terminal) error
	Console func(context.Context, spec.NodeInput, Terminal) error
}

// Arm sends one arm of #Stream to core.
type Arm func(spec.StreamWire) error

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
		{"read", r.serve.Read != nil}, {"write", r.serve.Write != nil}, {"enumerate", r.serve.Enumerate != nil}, {"erase", r.serve.Erase != nil},
		{"realize", r.serve.Realize != nil}, {"log", r.serve.Log != nil}, {"capture", r.serve.Capture != nil}, {"restore", r.serve.Restore != nil},
		{"copy", r.serve.Copy != nil}, {"console", r.serve.Console != nil},
	} {
		if m.is {
			served = append(served, m.word)
		}
	}
	return map[string][]spec.Word{r.word: served}
}

func (r *DriverRow) Transition(ctx context.Context, in *pb.TransitionInput) (*pb.TransitionOutput, error) {
	out, err := driverCall(ctx, r, in.GetHeaderJson(), in.GetTransition(), "#TransitionInput", "#Done", done(r.serve.Transition))
	return &pb.TransitionOutput{Transition: out}, err
}

func (r *DriverRow) Status(ctx context.Context, in *pb.StatusInput) (*pb.StatusOutput, error) {
	out, err := driverCall(ctx, r, in.GetHeaderJson(), in.GetStatus(), "#NodeInput", "#StatusOutput", r.serve.Status)
	return &pb.StatusOutput{Status: out}, err
}

func (r *DriverRow) Venue(ctx context.Context, in *pb.VenueInput) (*pb.VenueOutput, error) {
	out, err := driverCall(ctx, r, in.GetHeaderJson(), in.GetVenue(), "#NodeInput", "#VenueOutput", r.serve.Venue)
	return &pb.VenueOutput{Venue: out}, err
}

func (r *DriverRow) Grant(ctx context.Context, in *pb.GrantInput) (*pb.GrantOutput, error) {
	out, err := driverCall(ctx, r, in.GetHeaderJson(), in.GetGrant(), "#GrantInput", "#GrantOutput", r.serve.Grant)
	return &pb.GrantOutput{Grant: out}, err
}

func (r *DriverRow) Admit(ctx context.Context, in *pb.AdmitInput) (*pb.AdmitOutput, error) {
	out, err := driverCall(ctx, r, in.GetHeaderJson(), in.GetAdmit(), "#AdmitInput", "#AdmitOutput", r.serve.Admit)
	return &pb.AdmitOutput{Admit: out}, err
}

func (r *DriverRow) Activate(ctx context.Context, in *pb.ActivateInput) (*pb.ActivateOutput, error) {
	out, err := driverCall(ctx, r, in.GetHeaderJson(), in.GetActivate(), "#ActivateInput", "#Done", done(r.serve.Activate))
	return &pb.ActivateOutput{Activate: out}, err
}

func (r *DriverRow) Read(ctx context.Context, in *pb.ReadInput) (*pb.ReadOutput, error) {
	out, err := driverCall(ctx, r, in.GetHeaderJson(), in.GetRead(), "#SecretKey", "#SecretValue", r.serve.Read)
	return &pb.ReadOutput{Read: out}, err
}

func (r *DriverRow) Write(ctx context.Context, in *pb.WriteInput) (*pb.WriteOutput, error) {
	out, err := driverCall(ctx, r, in.GetHeaderJson(), in.GetWrite(), "#SecretWrite", "#Done", done(r.serve.Write))
	return &pb.WriteOutput{Write: out}, err
}

func (r *DriverRow) Enumerate(ctx context.Context, in *pb.EnumerateInput) (*pb.EnumerateOutput, error) {
	out, err := driverCall(ctx, r, in.GetHeaderJson(), in.GetEnumerate(), "#EnumerateInput", "#NameList", r.serve.Enumerate)
	return &pb.EnumerateOutput{Enumerate: out}, err
}

func (r *DriverRow) Erase(ctx context.Context, in *pb.EraseInput) (*pb.EraseOutput, error) {
	out, err := driverCall(ctx, r, in.GetHeaderJson(), in.GetErase(), "#SecretKey", "#Done", done(r.serve.Erase))
	return &pb.EraseOutput{Erase: out}, err
}

func (r *DriverRow) Realize(in *pb.RealizeInput, to pb.Charly_RealizeServer) error {
	return driverStream(r, to, in.GetHeaderJson(), in.GetRealize(), "#RealizeInput", "#RealizeOutput", r.serve.Realize)
}

func (r *DriverRow) Log(in *pb.LogInput, to pb.Charly_LogServer) error {
	return driverStream(r, to, in.GetHeaderJson(), in.GetLog(), "#LogInput", "#Done", doneStream(r.serve.Log))
}

func (r *DriverRow) Capture(in *pb.CaptureInput, to pb.Charly_CaptureServer) error {
	return driverStream(r, to, in.GetHeaderJson(), in.GetCapture(), "#CaptureInput", "#CaptureOutput", r.serve.Capture)
}

func (r *DriverRow) Restore(in *pb.RestoreInput, to pb.Charly_RestoreServer) error {
	return driverStream(r, to, in.GetHeaderJson(), in.GetRestore(), "#RestoreInput", "#Done", doneStream(r.serve.Restore))
}

func (r *DriverRow) Copy(call pb.Charly_CopyServer) error {
	return driverTerminal(r, call, "#CopyInput", r.serve.Copy)
}

func (r *DriverRow) Console(call pb.Charly_ConsoleServer) error {
	return driverTerminal(r, call, "#NodeInput", r.serve.Console)
}

// driverTerminal is driverCall for a method that streams both ways: the end of the call is its answer.
func driverTerminal[In any](r *DriverRow, to grpc.BidiStreamingServer[pb.TerminalFrame, pb.TerminalFrame], takes string, serve func(context.Context, In, Terminal) error) error {
	call, err := ReceiveTerminalCall(to)
	if err != nil {
		return err
	}
	header, err := json.Marshal(call.Header())
	if err != nil {
		return err
	}
	var method func(context.Context, In) error
	if serve != nil {
		method = func(ctx context.Context, in In) error {
			input, resize, end := call.received(false)
			defer end()
			send, over := frameSender(to)
			defer over()
			return serve(ctx, in, Terminal{Input: input, Output: chunkWriter{"stdout", send}, Resize: resize})
		}
	}
	_, err = driverCall(call.Context(), r, header, call.Input(), takes, "#Done", done(method))
	return err
}

func doneStream[In any](f func(context.Context, In, Arm) error) func(context.Context, In, Arm) (spec.Done, error) {
	if f == nil {
		return nil
	}
	return func(ctx context.Context, in In, arm Arm) (spec.Done, error) { return spec.Done{}, f(ctx, in, arm) }
}

// driverStream is driverCall for a long-running method: each arm goes out in a frame of its own, and the answer
// in the last one, alone. A call that fails has no answer, so it ends with its error.
func driverStream[In, Out any](r *DriverRow, to interface {
	Context() context.Context
	Send(*pb.StreamFrame) error
}, headerJSON, payload []byte, takes, answers string, serve func(context.Context, In, Arm) (Out, error)) error {
	var call func(context.Context, In) (Out, error)
	if serve != nil {
		var one sync.Mutex // a method may send its output and its errors at once, and a stream takes one frame at a time
		over := false
		call = func(ctx context.Context, in In) (Out, error) {
			defer func() {
				one.Lock()
				over = true // the answer is the last frame, whatever the method left running
				one.Unlock()
			}()
			return serve(ctx, in, func(arm spec.StreamWire) error {
				raw, err := json.Marshal(arm)
				if err != nil {
					return err
				}
				var held any
				if err := climodel.DecodeReceivedJSON("#Stream", raw, &held); err != nil {
					return callerror.Errorf("internal", "driver:%s sends no arm of #Stream: %s", r.word, err)
				}
				one.Lock()
				defer one.Unlock()
				if over {
					return callerror.Errorf("internal", "driver:%s sends an arm after its method returned", r.word)
				}
				return to.Send(&pb.StreamFrame{StreamJson: raw})
			})
		}
	}
	reply, err := driverCall(to.Context(), r, headerJSON, payload, takes, answers, call)
	if err != nil {
		return err
	}
	return to.Send(&pb.StreamFrame{ReplyJson: reply})
}

func done[In any](f func(context.Context, In) error) func(context.Context, In) (spec.Done, error) {
	if f == nil {
		return nil
	}
	return func(ctx context.Context, in In) (spec.Done, error) { return spec.Done{}, f(ctx, in) }
}

// driverCall holds one call to the contract: its header, its input and its answer under their definitions
// (D-PROTO-6).
func driverCall[In, Out any](ctx context.Context, r *DriverRow, headerJSON, payload []byte, takes, answers string, serve func(context.Context, In) (Out, error)) ([]byte, error) {
	var header spec.CallHeader
	if err := climodel.DecodeReceivedJSON("#CallHeader", headerJSON, &header); err != nil {
		return nil, ofNode(err, "")
	}
	var about struct {
		Identity spec.Ref `json:"identity"`
	}
	var in In
	err := climodel.DecodeReceivedJSON(takes, payload, &in)
	if err == nil {
		err = json.Unmarshal(payload, &about)
	}
	if err == nil && (string(header.Key) != "driver:"+r.word || serve == nil) {
		err = fmt.Errorf("driver:%s does not serve this method under the key %q", r.word, header.Key)
	}
	if err != nil {
		return nil, ofNode(err, about.Identity)
	}
	out, err := serve(ContextWithCallHeader(ctx, headerJSON), in)
	if err != nil {
		return nil, ofNode(err, about.Identity)
	}
	raw, err := json.Marshal(out)
	if err == nil {
		var held any
		err = climodel.DecodeReceivedJSON(answers, raw, &held)
	}
	if err != nil {
		return nil, ofNode(callerror.Errorf("internal", "the answer of driver:%s: %s", r.word, err), about.Identity)
	}
	return raw, nil
}
