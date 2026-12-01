package stepmcp

import (
	"context"
	"encoding/json"
	"sync"
	"testing"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
)

// steelmanFake is a Stage client that records each Steelman request and answers it with an empty reply. design_steelman
// calls no other Stage method, so the embedded client, which is nil, serves none.
type steelmanFake struct {
	enginev1connect.StageClient

	mu       sync.Mutex
	requests []*v1.SteelmanRequest
}

// Steelman records the request it is given.
func (f *steelmanFake) Steelman(
	_ context.Context, req *connect.Request[v1.SteelmanRequest],
) (*connect.Response[v1.SteelmanResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = append(f.requests, req.Msg)
	return connect.NewResponse(&v1.SteelmanResponse{}), nil
}

// last returns the request the fake received last, and fails the test when it received none.
func (f *steelmanFake) last(t *testing.T) *v1.SteelmanRequest {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.requests) == 0 {
		t.Fatal("no Steelman request arrived")
	}
	return f.requests[len(f.requests)-1]
}

// TestDesignSteelmanToolSteelmanNoBudget checks that design_steelman forwards fresh and its delta to Steelman, and that
// its input schema holds no skipClosure, reason or maker, since passes have no budget and no skipped closure. A call
// that still names skipClosure is refused as an unknown argument.
func TestDesignSteelmanToolSteelmanNoBudget(t *testing.T) {
	t.Parallel()
	fake := &steelmanFake{}
	tools, err := stageTools(fake)
	if err != nil {
		t.Fatalf("stageTools: %v", err)
	}
	var steelman Tool
	for _, tool := range tools {
		if tool.Name == "design_steelman" {
			steelman = tool
		}
	}
	if steelman.Name == "" {
		t.Fatal("stage tools hold no design_steelman")
	}

	var schema struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal(steelman.InputSchema, &schema); err != nil {
		t.Fatalf("decode design_steelman's schema: %v", err)
	}
	for _, gone := range []string{"skipClosure", "reason", "maker"} {
		if _, ok := schema.Properties[gone]; ok {
			t.Errorf("design_steelman's schema still names %s", gone)
		}
	}
	if _, ok := schema.Properties["fresh"]; !ok {
		t.Error("design_steelman's schema does not name fresh")
	}

	callTool(t, tools, "design_steelman", `{"design":"design-1","fresh":true}`)
	if got := fake.last(t); got.GetDesign() != "design-1" || !got.GetFresh() || got.GetDelta() != "" {
		t.Fatalf("Steelman request = %v, want design-1 with fresh set and no delta", got)
	}

	callTool(t, tools, "design_steelman", `{"design":"design-1","delta":"R1 now names the queue."}`)
	if got := fake.last(t); got.GetFresh() || got.GetDelta() != "R1 now names the queue." {
		t.Fatalf("Steelman request = %v, want the delta forwarded and fresh unset", got)
	}

	_, err = steelman.Handler(t.Context(), Call{
		Arguments: json.RawMessage(`{"design":"design-1","skipClosure":true}`),
	})
	if err == nil {
		t.Fatal("design_steelman accepted skipClosure, want it refused as an unknown argument")
	}
}
