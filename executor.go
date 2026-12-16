package sdk

// executor.go — the plugin-side handle to the host's rows of the one method-table service
// (D-PROTO-1, D-PROTO-13). Executor embeds spec/exec.Executor (the venue and store rows) and keeps
// the host client it dials, so a plugin can also reach the rows another key owns through core's
// relay (D-ROLE-3) with the Resolve/Validate/Call/Migrate helpers in relay.go.

import (
	"context"
	"errors"

	"github.com/opencharly/spec/exec"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/transport"
)

// Executor is the plugin-side handle to the host's rows over the reverse channel. An
// out-of-process deploy/step/builder plugin runs shell/SSH ops on the real venue and reaches the
// stores by calling these; the plugin never holds the executor itself.
type Executor struct {
	*exec.Executor
	client pb.CharlyClient
}

// ExecutorFromInvoke dials the host's Charly service using the broker id the host passed with the
// call. Errors if this plugin was not served over go-plugin (no broker) or the id is 0 (no host
// service attached — a call the host ran in-proc).
func ExecutorFromInvoke(brokerID uint32, identity string) (*Executor, error) {
	if transport.ServedBroker == nil {
		return nil, errors.New("sdk: no go-plugin broker (plugin not served over go-plugin)")
	}
	if brokerID == 0 {
		return nil, errors.New("sdk: no host service attached (executor_broker_id=0)")
	}
	conn, err := transport.ServedBroker.Dial(brokerID)
	if err != nil {
		return nil, err
	}
	client := pb.NewCharlyClient(conn)
	return &Executor{Executor: exec.NewInProcExecutor(client, identity), client: client}, nil
}

// NewInProcExecutor wraps an in-proc pb.CharlyClient (no socket) as an *Executor — the
// IN-PROCESS twin of the broker path in ExecutorFromInvoke.
func NewInProcExecutor(client pb.CharlyClient, identity string) *Executor {
	return &Executor{Executor: exec.NewInProcExecutor(client, identity), client: client}
}

// executorCtxKey keys the in-proc *Executor carried on the call context.
type executorCtxKey struct{}

// ContextWithExecutor returns ctx carrying an in-proc *Executor. The host's in-proc dispatch calls
// this before invoking a compiled-in plugin so the plugin's ExecutorForInvoke can reach the host
// rows without a broker.
func ContextWithExecutor(ctx context.Context, e *Executor) context.Context {
	return context.WithValue(ctx, executorCtxKey{}, e)
}

// ExecutorFromContext returns the in-proc *Executor carried on ctx, if any. The public
// counterpart to ContextWithExecutor.
func ExecutorFromContext(ctx context.Context) (*Executor, bool) {
	e, ok := ctx.Value(executorCtxKey{}).(*Executor)
	return e, ok && e != nil
}

// ExecutorForInvoke resolves the host executor for a plugin's call, transport-invisibly:
// an IN-PROC compiled-in plugin gets it from the context; an OUT-OF-PROCESS plugin falls back to
// the go-plugin broker id the host passed.
func ExecutorForInvoke(ctx context.Context, brokerID uint32, identity string) (*Executor, error) {
	if e, ok := ExecutorFromContext(ctx); ok {
		return e, nil
	}
	return ExecutorFromInvoke(brokerID, identity)
}
