package server

import (
	"context"
	"errors"
	"log/slog"
	"slices"

	"connectrpc.com/connect"
)

// internalLogger is the Connect interceptor that logs the cause of each internal error a handler answers with. The
// caller sees only the internal server error message the contract fixes (docs/reference.md), so the cause is kept
// for serve's own log, where a failure such as a tmux listing that fails can be found. withInternalLog mounts it.
type internalLogger struct {
	logger *slog.Logger
}

// withInternalLog returns cfg's handler options with the internalLogger that logs to cfg's Logger after them. A nil
// Logger discards.
func withInternalLog(cfg Config) []connect.HandlerOption {
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	return append(slices.Clone(cfg.HandlerOptions), connect.WithInterceptors(internalLogger{logger: logger}))
}

// WrapUnary logs the cause of an internal error the unary handler next answers with, and passes its answer on.
func (l internalLogger) WrapUnary(next connect.UnaryFunc) connect.UnaryFunc {
	return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
		resp, err := next(ctx, req)
		l.log(ctx, req.Spec().Procedure, err)
		return resp, err
	}
}

// WrapStreamingClient passes a client stream on unchanged: serve only handles streams.
func (internalLogger) WrapStreamingClient(next connect.StreamingClientFunc) connect.StreamingClientFunc {
	return next
}

// WrapStreamingHandler logs the cause of an internal error the streaming handler next ends with, and passes it on.
func (l internalLogger) WrapStreamingHandler(next connect.StreamingHandlerFunc) connect.StreamingHandlerFunc {
	return func(ctx context.Context, conn connect.StreamingHandlerConn) error {
		err := next(ctx, conn)
		l.log(ctx, conn.Spec().Procedure, err)
		return err
	}
}

// log logs the cause behind err when err is an internal error that carries one. Any other error is the caller's to
// read in full, and logs nothing.
func (l internalLogger) log(ctx context.Context, procedure string, err error) {
	if connect.CodeOf(err) != connect.CodeInternal {
		return
	}
	var route routeError
	if !errors.As(err, &route) || route.cause == nil {
		return
	}
	l.logger.ErrorContext(ctx, "internal error", "procedure", procedure, "err", route.cause)
}
