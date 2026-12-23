package stepmcp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
)

// headerSteps answers StepStatus and records the headers of the request it receives.
type headerSteps struct {
	enginev1connect.UnimplementedStepsHandler
	mu     sync.Mutex
	header http.Header
}

func (h *headerSteps) StepStatus(
	_ context.Context,
	req *connect.Request[v1.StepStatusRequest],
) (*connect.Response[v1.StepStatusResponse], error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.header = req.Header().Clone()
	return connect.NewResponse(&v1.StepStatusResponse{Step: &v1.Step{Id: req.Msg.GetId()}}), nil
}

// recordedHeader returns the headers of the last request the handler received, or nil when it received none.
func (h *headerSteps) recordedHeader() http.Header {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.header
}

// envOf returns a getenv that reads vars and reports every other name as unset.
func envOf(vars map[string]string) func(string) string {
	return func(name string) string { return vars[name] }
}

func TestCallerInterceptorStampsStepCallsWithTheirSession(t *testing.T) {
	t.Parallel()
	const tmuxValue = "/tmp/tmux-1000/default,1,0"
	tests := []struct {
		name string
		env  map[string]string
		// want maps each caller header the handler must see to its value. A caller header not named here must be absent.
		want map[string]string
	}{
		{
			name: "orrery session",
			env:  map[string]string{"ORRERY_SESSION": "demo-session"},
			want: map[string]string{"Orrery-Session": "demo-session"},
		},
		{
			name: "orrery session takes precedence over tmux",
			env: map[string]string{
				"ORRERY_SESSION": "demo-session", "TMUX": tmuxValue, "TMUX_PANE": "%3",
			},
			want: map[string]string{"Orrery-Session": "demo-session"},
		},
		{
			name: "tmux and pane without orrery session",
			env:  map[string]string{"TMUX": tmuxValue, "TMUX_PANE": "%3"},
			want: map[string]string{"Orrery-Tmux": tmuxValue, "Orrery-Tmux-Pane": "%3"},
		},
		{
			name: "tmux alone",
			env:  map[string]string{"TMUX": tmuxValue},
		},
		{
			name: "pane alone",
			env:  map[string]string{"TMUX_PANE": "%3"},
		},
		{
			name: "nothing set",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			svc := &headerSteps{}
			path, handler := enginev1connect.NewStepsHandler(svc)
			mux := http.NewServeMux()
			mux.Handle(path, handler)
			srv := httptest.NewServer(mux)
			t.Cleanup(srv.Close)
			client := enginev1connect.NewStepsClient(
				srv.Client(), srv.URL, connect.WithInterceptors(CallerInterceptor(envOf(tc.env))),
			)

			result, err := newTableForTest(t, client).Call(
				context.Background(), "step_status", json.RawMessage(`{"id":"s1"}`),
			)
			if err != nil {
				t.Fatalf("Table.Call(step_status) returned error: %v", err)
			}
			if result.IsError {
				t.Fatalf("Table.Call(step_status) = %+v, want a result without error", result)
			}
			header := svc.recordedHeader()
			if header == nil {
				t.Fatal("StepStatus was not called")
			}
			for _, name := range []string{"Orrery-Session", "Orrery-Tmux", "Orrery-Tmux-Pane"} {
				values := header.Values(name)
				want, wanted := tc.want[name]
				switch {
				case !wanted && len(values) > 0:
					t.Errorf("%s = %q, want no %s header", name, values, name)
				case wanted && !slices.Equal(values, []string{want}):
					t.Errorf("%s = %q, want %q", name, values, want)
				}
			}
		})
	}
}
