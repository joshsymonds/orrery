package enginehost

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/gates"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	"github.com/joshsymonds/orrery/internal/protocol"
)

// commandServedCall is one Start that a fakeServedRunner was called with.
type commandServedCall struct {
	caller string
	argv   []string
	limit  time.Duration
	dir    string
}

// fakeServedRunner is a CommandRunner that records each Start and answers it with id. Stop and Watch are not called by
// the served tests, and answer errors.ErrUnsupported.
type fakeServedRunner struct {
	id    string
	mu    sync.Mutex
	calls []commandServedCall
}

// Start records the call and answers the run's id.
func (f *fakeServedRunner) Start(
	_ context.Context, caller string, argv []string, limit time.Duration, dir string,
) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, commandServedCall{caller: caller, argv: slices.Clone(argv), limit: limit, dir: dir})
	return f.id, nil
}

// Stop answers errors.ErrUnsupported.
func (*fakeServedRunner) Stop(context.Context, string, string) error {
	return errors.ErrUnsupported
}

// Watch answers errors.ErrUnsupported.
func (*fakeServedRunner) Watch(context.Context, string, CommandOffsets, func(CommandEvent) error) error {
	return errors.ErrUnsupported
}

// served returns the calls the runner has been started with, in order.
func (f *fakeServedRunner) served() []commandServedCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

// commandServedRoute is one handler a command run is served through: the session socket's, or the relay's.
type commandServedRoute struct {
	name    string
	handler func(ServeConfig) http.Handler
}

// commandServedRoutes returns the two handlers a command run is served through: the session socket's and the relay's.
func commandServedRoutes() []commandServedRoute {
	return []commandServedRoute{
		{name: "session socket", handler: NewHandler},
		{name: "relay", handler: NewRelayHandler},
	}
}

// commandServedClient serves h over httptest and returns the Commands client that dials it. A non-empty session is sent
// as the Orrery-Session header of each call, as the verb sends the session its environment names. The server closes at
// cleanup.
func commandServedClient(t *testing.T, h http.Handler, session string) enginev1connect.CommandsClient {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	var opts []connect.ClientOption
	if session != "" {
		opts = append(opts, connect.WithInterceptors(connect.UnaryInterceptorFunc(
			func(next connect.UnaryFunc) connect.UnaryFunc {
				return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
					req.Header().Set(protocol.HeaderSession, session)
					return next(ctx, req)
				}
			},
		)))
	}
	return enginev1connect.NewCommandsClient(srv.Client(), srv.URL, opts...)
}

// TestCommandRunStartServedQueuesRunThroughBothHandlers: a RunCommand with an Orrery-Session header reaches the command
// runner with that caller, its argv, its limit and its dir, and answers the run's id, through the session socket's
// handler and through the relay's.
func TestCommandRunStartServedQueuesRunThroughBothHandlers(t *testing.T) {
	t.Parallel()
	for _, route := range commandServedRoutes() {
		t.Run(route.name, func(t *testing.T) {
			t.Parallel()
			runner := &fakeServedRunner{id: "c42"}
			client := commandServedClient(t, route.handler(ServeConfig{CommandRuns: runner}), "step-a")
			resp, err := client.RunCommand(t.Context(), connect.NewRequest(&v1.RunCommandRequest{
				Argv: []string{"bash", "-c", "make check"}, Limit: 90, Dir: "/work/repo",
			}))
			if err != nil {
				t.Fatalf("RunCommand: %v", err)
			}
			if got := resp.Msg.GetId(); got != "c42" {
				t.Errorf("RunCommand id = %q, want c42", got)
			}
			want := []commandServedCall{{
				caller: "step-a",
				argv:   []string{"bash", "-c", "make check"},
				limit:  90 * time.Second,
				dir:    "/work/repo",
			}}
			if got := runner.served(); !reflect.DeepEqual(got, want) {
				t.Errorf("runner Start calls = %+v, want %+v", got, want)
			}
		})
	}
}

// TestCommandRunStartServedRefusesNoCallerThroughBothHandlers: a RunCommand with no Orrery-Session header is refused
// with the no-caller text, through the session socket's handler and through the relay's, and stores nothing.
func TestCommandRunStartServedRefusesNoCallerThroughBothHandlers(t *testing.T) {
	t.Parallel()
	for _, route := range commandServedRoutes() {
		t.Run(route.name, func(t *testing.T) {
			t.Parallel()
			f := newCommandStartFixture(t, stepGatePoolsText(gates.DefaultPool))
			client := commandServedClient(t, route.handler(ServeConfig{CommandRuns: f.runs}), "")
			_, err := client.RunCommand(t.Context(), connect.NewRequest(&v1.RunCommandRequest{
				Argv: []string{"/bin/true"}, Limit: 60, Dir: f.dir,
			}))
			wantConnectError(t, err, connect.CodeInvalidArgument,
				"command run refused: orrery command run must run from a session orrery started, "+
					"whose environment names it")
			commandStartNothingStored(t, f)
		})
	}
}

// TestCommandRunStartServedNilRunsAnswersUnavailable: with no command runs, a RunCommand is answered as unavailable,
// through the session socket's handler and through the relay's.
func TestCommandRunStartServedNilRunsAnswersUnavailable(t *testing.T) {
	t.Parallel()
	for _, route := range commandServedRoutes() {
		t.Run(route.name, func(t *testing.T) {
			t.Parallel()
			client := commandServedClient(t, route.handler(ServeConfig{}), "step-a")
			_, err := client.RunCommand(t.Context(), connect.NewRequest(&v1.RunCommandRequest{
				Argv: []string{"/bin/true"}, Limit: 60, Dir: "/work/repo",
			}))
			wantConnectError(t, err, connect.CodeUnavailable, "command runs unavailable")
		})
	}
}
