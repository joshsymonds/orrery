package native_test

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"testing"

	"connectrpc.com/connect"

	"github.com/joshsymonds/vada/internal/eval/native"
	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
	rpc "github.com/joshsymonds/vada/internal/gen/vada/engine/v1/enginev1connect"
	"github.com/joshsymonds/vada/internal/protocol"
)

func serveCaller(t *testing.T, handler http.Handler) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "vada-eval")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	socket := filepath.Join(dir, "sessions.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	if err := os.Chmod(socket, 0600); err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: handler}
	go func() {
		if err := server.Serve(listener); !errors.Is(err, http.ErrServerClosed) {
			t.Error(err)
		}
	}()
	t.Cleanup(func() { server.Close() })
	return socket
}

func TestCheckCaller(t *testing.T) {
	for _, tc := range []struct {
		name       string
		generation int64
		change     func(*v1.Placement)
	}{
		{"initial", 0, nil},
		{"moved", 7, nil},
		{"other session", 0, func(p *v1.Placement) { p.Id = stepID }},
		{"wrong generation", 7, func(p *v1.Placement) { p.Generation++ }},
		{"wrong actual", 7, func(p *v1.Placement) { p.ActualGeneration-- }},
		{"starting", 7, func(p *v1.Placement) { p.Phase = "starting" }},
		{"pending", 7, func(p *v1.Placement) { p.Phase = "pending" }},
		{"missing phase", 0, func(p *v1.Placement) { p.Phase = "" }},
		{"working", 0, func(p *v1.Placement) { p.State = "working" }},
		{"stopping", 0, func(p *v1.Placement) { p.State = "stopping" }},
		// An idle stop leaves the turn's state intact. Delivery can resume it.
		{"idle stop", 0, func(p *v1.Placement) { p.State = "done" }},
		{"interrupted", 0, func(p *v1.Placement) { p.State = "interrupted" }},
		{"failed", 0, func(p *v1.Placement) { p.State = "failed" }},
		{"missing state", 0, func(p *v1.Placement) { p.State = "" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := &v1.Placement{
				Id: caller, Generation: tc.generation, ActualGeneration: tc.generation,
				Phase: "placed", State: "stopped", Actual: &v1.SessionLocation{Host: "controller"},
			}
			if tc.change != nil {
				tc.change(p)
			}
			var calls atomic.Int32
			handler := connect.NewUnaryHandler(rpc.SessionPlacementInspectSessionProcedure, func(
				_ context.Context, req *connect.Request[v1.InspectSessionRequest],
			) (*connect.Response[v1.InspectSessionResponse], error) {
				calls.Add(1)
				if req.Msg.Id != caller || req.Header().Get(protocol.HeaderSession) != caller ||
					req.Header().Get(protocol.HeaderGeneration) != strconv.FormatInt(tc.generation, 10) {
					t.Errorf("unexpected inspection of %q with headers %v", req.Msg.Id, req.Header())
				}
				return connect.NewResponse(&v1.InspectSessionResponse{Placement: p}), nil
			})
			cfg := native.Config{Caller: caller, Generation: tc.generation, Host: "sandbox"}
			cfg.Socket = serveCaller(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != rpc.SessionPlacementInspectSessionProcedure {
					t.Errorf("unexpected RPC %s", r.URL.Path)
				}
				handler.ServeHTTP(w, r)
			}))
			err := native.CheckCaller(t.Context(), cfg)
			if (err != nil) != (tc.change != nil) || calls.Load() != 1 {
				t.Fatalf("inspection calls %d, error %v", calls.Load(), err)
			}
		})
	}
}

func TestCheckCallerAdmission(t *testing.T) {
	socket := serveCaller(t, http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected request to %s", r.URL.Path)
	}))
	for _, cfg := range []native.Config{
		{Caller: "invalid"},
		{Caller: "d311beefaaaaaaaaaaaaaaaaaaaaaaaa"},
		{Caller: caller, Generation: -1},
	} {
		cfg.Socket, cfg.Host = socket, "sandbox"
		if err := native.CheckCaller(t.Context(), cfg); err == nil {
			t.Errorf("accepted %+v", cfg)
		}
	}
	if err := os.Chmod(socket, 0660); err != nil {
		t.Fatal(err)
	}
	if err := native.CheckCaller(
		t.Context(),
		native.Config{Socket: socket, Caller: caller, Host: "sandbox"},
	); err == nil {
		t.Error("accepted shared socket")
	}
}

func TestCheckCallerFailures(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
	}{
		{"missing placement", http.StatusOK},
		{"denied", http.StatusForbidden},
		{"redirect", http.StatusTemporaryRedirect},
	} {
		t.Run(tc.name, func(t *testing.T) {
			socket := serveCaller(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != rpc.SessionPlacementInspectSessionProcedure {
					t.Errorf("followed redirect to %s", r.URL.Path)
				}
				w.Header().Set("Content-Type", "application/proto")
				w.Header().Set("Location", "/other")
				w.WriteHeader(tc.status)
			}))
			if err := native.CheckCaller(
				t.Context(),
				native.Config{Socket: socket, Caller: caller, Host: "sandbox"},
			); err == nil {
				t.Fatal("accepted unverified caller")
			}
		})
	}
}
