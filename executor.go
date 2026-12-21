package sdk

// executor.go — the plugin-side handle to the host's rows of the one method-table service
// (D-PROTO-1, D-PROTO-13). Executor embeds spec/exec.Executor (the venue and store rows) and keeps
// the host client it dials, so a plugin can also reach the rows another key owns through core's
// relay (D-ROLE-3) with the Resolve/Validate/Call/Migrate helpers in relay.go.

import (
	"context"

	"github.com/opencharly/spec/exec"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/transport"
)

// Executor is the plugin-side handle to the host's rows. An out-of-process plugin runs commands on
// the venue and reaches the stores through the host service on the descriptor CHARLY_HOST_SOCKET
// numbers; the plugin never holds the venue executor itself.
type Executor struct {
	*exec.Executor
	client pb.CharlyClient
}

// ExecutorFromHost returns the plugin-side executor for identity over the process's one host
// client, which dials the descriptor CHARLY_HOST_SOCKET numbers (D-PROTO-2). The connection is
// shared by every caller of the process, so no caller closes it.
func ExecutorFromHost(identity string) (*Executor, error) {
	client, err := transport.HostClient()
	if err != nil {
		return nil, err
	}
	return &Executor{Executor: exec.NewInProcExecutor(client, identity), client: client}, nil
}

// NewInProcExecutor wraps an in-proc pb.CharlyClient (no socket) as an *Executor — the
// IN-PROCESS twin of ExecutorFromHost for compiled-in plugins.
func NewInProcExecutor(client pb.CharlyClient, identity string) *Executor {
	return &Executor{Executor: exec.NewInProcExecutor(client, identity), client: client}
}

// executorCtxKey keys the in-proc *Executor carried on the call context.
type executorCtxKey struct{}

// ContextWithExecutor returns ctx carrying an in-proc *Executor. The host's in-proc dispatch calls
// this before invoking a compiled-in plugin so the plugin's ExecutorForInvoke can reach the host
// rows without a socket.
func ContextWithExecutor(ctx context.Context, e *Executor) context.Context {
	return context.WithValue(ctx, executorCtxKey{}, e)
}

// ExecutorFromContext returns the in-proc *Executor carried on ctx, if any.
func ExecutorFromContext(ctx context.Context) (*Executor, bool) {
	e, ok := ctx.Value(executorCtxKey{}).(*Executor)
	return e, ok && e != nil
}

// ExecutorForInvoke resolves the host executor for a plugin's call: an in-proc compiled-in plugin
// gets it from the context; an out-of-process plugin uses the host client of its inherited descriptor.
func ExecutorForInvoke(ctx context.Context, identity string) (*Executor, error) {
	if e, ok := ExecutorFromContext(ctx); ok {
		return e, nil
	}
	return ExecutorFromHost(identity)
}
