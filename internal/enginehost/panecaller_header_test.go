package enginehost

import (
	"context"
	"path/filepath"
	"testing"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
)

// TestPaneCallerLocalSocketStampsControllerHost has a pane call the session socket of the controller ctl with a forged
// Orrery-Host. The socket names this controller, so the call's caller is the pane on ctl.
func TestPaneCallerLocalSocketStampsControllerHost(t *testing.T) {
	t.Parallel()
	sock := filepath.Join(t.TempDir(), "sessions.sock")
	ln, err := Listen(sock)
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	callers := make(chan store.Caller, 1)
	record := connect.UnaryInterceptorFunc(func(next connect.UnaryFunc) connect.UnaryFunc {
		return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
			caller, _ := callerOf(req.Header())
			callers <- caller
			return next(ctx, req)
		}
	})
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- ServeWith(ctx, ln, ServeConfig{
			CallerHost: "ctl", Options: []connect.HandlerOption{connect.WithInterceptors(record)},
		})
	}()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("ServeWith after cleanup: %v", err)
		}
	})

	req := connect.NewRequest(&v1.StepStatusRequest{})
	req.Header().Set(protocol.HeaderTmux, "/tmp/tmux-1000/orrery,4242,0")
	req.Header().Set(protocol.HeaderTmuxPane, "%3")
	req.Header().Set(protocol.HeaderHost, "b")
	client := enginev1connect.NewStepsClient(unixHTTPClient(t, sock), "http://engine.invalid")
	if _, err := client.StepStatus(t.Context(), req); connect.CodeOf(err) != connect.CodeUnavailable {
		t.Fatalf("StepStatus with no steps served = %v, want unavailable", err)
	}
	want := store.Caller{Server: "-S /tmp/tmux-1000/orrery", Pane: "%3", Host: "ctl"}
	if got := <-callers; got != want {
		t.Fatalf("caller = %+v, want %+v", got, want)
	}
}
