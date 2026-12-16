package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/opencharly/spec/exec"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
)

type terminalCallTestServer struct {
	pb.UnimplementedCharlyServer
	accepted chan spec.CallHeader
}

func (s *terminalCallTestServer) Run(stream pb.Charly_RunServer) error   { return s.receive(stream) }
func (s *terminalCallTestServer) Exec(stream pb.Charly_ExecServer) error { return s.receive(stream) }

func (s *terminalCallTestServer) receive(stream terminalReceiver) error {
	call, err := ReceiveTerminalCall(stream)
	if err != nil {
		return err
	}
	got, ok := CallHeaderFromContext(call.Context())
	sent, sentOK := exec.CallHeaderFromContext(call.Context())
	raw, err := relayHeader(call.Context(), "host:core")
	if err != nil {
		return err
	}
	var relayed spec.CallHeader
	if err := json.Unmarshal(raw, &relayed); err != nil {
		return err
	}
	wantRelay := got
	wantRelay.Key = "host:core"
	if !ok || !sentOK || got != call.Header() || relayed != wantRelay ||
		sent.CallID != string(got.CallID) || sent.Project != string(got.Project) ||
		sent.Key != string(got.Key) || sent.Deadline != string(got.Deadline) || sent.Grace != string(got.Grace) ||
		string(call.Input()) != "{}" {
		return status.Error(codes.Internal, "validated context or input did not reach the handler")
	}
	s.accepted <- got
	_, err = call.Recv()
	if errors.Is(err, io.EOF) {
		return nil
	}
	return err
}

type terminalTestClient interface {
	Send(*pb.TerminalFrame) error
	Recv() (*pb.TerminalFrame, error)
	CloseSend() error
}

func TestReceiveTerminalCall(t *testing.T) {
	id := strings.Repeat("a", 32)
	raw := []byte(`{"call_id":"` + id + `","key":"subcommand:hop:comment","project":"sha256:` + strings.Repeat("b", 64) + `","deadline":"1m"}`)
	first := func() *pb.TerminalFrame {
		return &pb.TerminalFrame{HeaderJson: raw, CallId: id, InputJson: []byte("{}")}
	}
	follow := func() *pb.TerminalFrame {
		return &pb.TerminalFrame{StreamJson: []byte(`{"chunk":{"data":"AA==","stream":"stdin"}}`)}
	}
	cases := []struct {
		name          string
		frames        func() []*pb.TerminalFrame
		want          codes.Code
		firstAccepted bool
	}{
		{"only valid header", func() []*pb.TerminalFrame { return []*pb.TerminalFrame{first()} }, codes.OK, true},
		{"released sender continuation", func() []*pb.TerminalFrame { return []*pb.TerminalFrame{first(), follow()} }, codes.OK, true},
		{"explicit matching continuation", func() []*pb.TerminalFrame { f := follow(); f.CallId = id; return []*pb.TerminalFrame{first(), f} }, codes.OK, true},
		{"no first frame", func() []*pb.TerminalFrame { return nil }, codes.InvalidArgument, false},
		{"missing header", func() []*pb.TerminalFrame { f := first(); f.HeaderJson = nil; return []*pb.TerminalFrame{f} }, codes.InvalidArgument, false},
		{"missing frame ID", func() []*pb.TerminalFrame { f := first(); f.CallId = ""; return []*pb.TerminalFrame{f} }, codes.InvalidArgument, false},
		{"mismatched frame ID", func() []*pb.TerminalFrame {
			f := first()
			f.CallId = strings.Repeat("c", 32)
			return []*pb.TerminalFrame{f}
		}, codes.InvalidArgument, false},
		{"missing project", func() []*pb.TerminalFrame {
			f := first()
			f.HeaderJson = []byte(`{"call_id":"` + id + `","key":"host:core","deadline":"1m"}`)
			return []*pb.TerminalFrame{f}
		}, codes.InvalidArgument, false},
		{"unknown header field", func() []*pb.TerminalFrame {
			f := first()
			f.HeaderJson = append(append([]byte(nil), raw[:len(raw)-1]...), []byte(`,"claimed_role":"host"}`)...)
			return []*pb.TerminalFrame{f}
		}, codes.InvalidArgument, false},
		{"late header", func() []*pb.TerminalFrame { return []*pb.TerminalFrame{follow(), first()} }, codes.InvalidArgument, false},
		{"duplicate header", func() []*pb.TerminalFrame { return []*pb.TerminalFrame{first(), first()} }, codes.InvalidArgument, true},
		{"wrong continuation ID", func() []*pb.TerminalFrame {
			f := follow()
			f.CallId = strings.Repeat("c", 32)
			return []*pb.TerminalFrame{first(), f}
		}, codes.InvalidArgument, true},
		{"repeated input", func() []*pb.TerminalFrame {
			f := follow()
			f.InputJson = []byte("{}")
			return []*pb.TerminalFrame{first(), f}
		}, codes.InvalidArgument, true},
	}
	for _, row := range []string{"Run", "Exec"} {
		for _, tc := range cases {
			t.Run(row+"/"+tc.name, func(t *testing.T) {
				listener := bufconn.Listen(1 << 20)
				server := grpc.NewServer()
				impl := &terminalCallTestServer{accepted: make(chan spec.CallHeader, 1)}
				pb.RegisterCharlyServer(server, impl)
				go func() { _ = server.Serve(listener) }()
				t.Cleanup(server.Stop)
				conn, err := grpc.NewClient("passthrough:///terminal-test", grpc.WithTransportCredentials(insecure.NewCredentials()),
					grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return listener.DialContext(ctx) }))
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = conn.Close() })
				ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				defer cancel()
				client := pb.NewCharlyClient(conn)
				var stream terminalTestClient
				if row == "Run" {
					stream, err = client.Run(ctx)
				} else {
					stream, err = client.Exec(ctx)
				}
				if err != nil {
					t.Fatal(err)
				}
				for _, frame := range tc.frames() {
					if err := stream.Send(frame); err != nil && !errors.Is(err, io.EOF) {
						t.Fatal(err)
					}
				}
				if err := stream.CloseSend(); err != nil && !errors.Is(err, io.EOF) {
					t.Fatal(err)
				}
				_, err = stream.Recv()
				if errors.Is(err, io.EOF) {
					err = nil
				}
				if status.Code(err) != tc.want {
					t.Fatalf("status %v, want %v", err, tc.want)
				}
				select {
				case observed := <-impl.accepted:
					if !tc.firstAccepted || string(observed.CallID) != id || observed.Grace != "10s" {
						t.Fatalf("unexpected dispatched header %+v", observed)
					}
				default:
					if tc.firstAccepted {
						t.Fatal("valid first frame did not reach the row")
					}
				}
			})
		}
	}
}

type canceledTerminalReceiver struct {
	ctx    context.Context
	cancel context.CancelFunc
	reads  int
}

func (r *canceledTerminalReceiver) Context() context.Context { return r.ctx }
func (r *canceledTerminalReceiver) Recv() (*pb.TerminalFrame, error) {
	r.reads++
	r.cancel()
	return nil, io.EOF
}

func TestReceiveTerminalCallCanceled(t *testing.T) {
	for _, before := range []bool{false, true} {
		ctx, cancel := context.WithCancel(context.Background())
		if before {
			cancel()
		}
		source := &canceledTerminalReceiver{ctx: ctx, cancel: cancel}
		call, err := ReceiveTerminalCall(source)
		cancel()
		if call != nil || status.Code(err) != codes.Canceled || before && source.reads != 0 || !before && source.reads != 1 {
			t.Fatalf("cancel before=%t: call=%v status=%v reads=%d", before, call, err, source.reads)
		}
	}
}
