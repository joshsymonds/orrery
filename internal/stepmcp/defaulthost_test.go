package stepmcp

import (
	"context"
	"sync"
	"testing"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
)

// defaultHostNamed is the synthetic host a test names in a tool call. Each tool passes the host on unchanged.
const defaultHostNamed = "synthetic-host-a"

// defaultHostSteps is the Steps service of the default-host tests. It records each StartStep request.
type defaultHostSteps struct {
	enginev1connect.StepsClient

	mu     sync.Mutex
	starts []*v1.StartStepRequest
}

func (s *defaultHostSteps) StartStep(
	_ context.Context,
	req *connect.Request[v1.StartStepRequest],
) (*connect.Response[v1.StartStepResponse], error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.starts = append(s.starts, req.Msg)
	return connect.NewResponse(&v1.StartStepResponse{Id: "s1"}), nil
}

// TestDefaultHostStepStartToolSendsHost checks that step_start sends the host it is given as StartStepRequest.Host, and
// sends an empty host when none is given.
func TestDefaultHostStepStartToolSendsHost(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		args string
		want string
	}{
		{
			name: "named",
			args: `{"prompt":"check the change","workspace":"synthetic-workspace","host":"` + defaultHostNamed + `"}`,
			want: defaultHostNamed,
		},
		{name: "omitted", args: `{"prompt":"check the change","workspace":"synthetic-workspace"}`, want: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			steps := &defaultHostSteps{}
			p := newPeer(t, steps)
			outcome := p.tool("step_start", tc.args)
			if outcome.isError {
				t.Fatalf("step_start refused: %s", outcome.text)
			}
			if len(steps.starts) != 1 {
				t.Fatalf("StartStep calls = %d, want 1", len(steps.starts))
			}
			if host := steps.starts[0].GetHost(); host != tc.want {
				t.Errorf("StartStep host = %q, want %q", host, tc.want)
			}
		})
	}
}
