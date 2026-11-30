package stepmcp

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
)

// steelmanLinksFake is a Stage handler that records the Ask and Dispose requests it receives, in arrival order, and
// answers each with an empty reply. Every other RPC stays unimplemented.
type steelmanLinksFake struct {
	enginev1connect.UnimplementedStageHandler

	mu       sync.Mutex
	asks     []*v1.AskRequest
	disposes []*v1.DisposeRequest
}

func (f *steelmanLinksFake) Ask(
	_ context.Context, req *connect.Request[v1.AskRequest],
) (*connect.Response[v1.AskResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asks = append(f.asks, req.Msg)
	return connect.NewResponse(&v1.AskResponse{}), nil
}

func (f *steelmanLinksFake) Dispose(
	_ context.Context, req *connect.Request[v1.DisposeRequest],
) (*connect.Response[v1.DisposeResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.disposes = append(f.disposes, req.Msg)
	return connect.NewResponse(&v1.DisposeResponse{}), nil
}

// lastAsk returns the Ask request the fake received last, and fails the test when it received none.
func (f *steelmanLinksFake) lastAsk(t *testing.T) *v1.AskRequest {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.asks) == 0 {
		t.Fatal("no Ask request arrived")
	}
	return f.asks[len(f.asks)-1]
}

// lastDispose returns the Dispose request the fake received last, and fails the test when it received none.
func (f *steelmanLinksFake) lastDispose(t *testing.T) *v1.DisposeRequest {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.disposes) == 0 {
		t.Fatal("no Dispose request arrived")
	}
	return f.disposes[len(f.disposes)-1]
}

// steelmanLinksStage serves a steelmanLinksFake over HTTP and returns it with the Stage client that dials it. The server
// stops at cleanup.
func steelmanLinksStage(t *testing.T) (*steelmanLinksFake, enginev1connect.StageClient) {
	t.Helper()
	fake := &steelmanLinksFake{}
	mux := http.NewServeMux()
	path, handler := enginev1connect.NewStageHandler(fake)
	mux.Handle(path, handler)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return fake, enginev1connect.NewStageClient(srv.Client(), srv.URL)
}

// TestSteelmanLinksStoredMCPToolsForwardFindingAndRevised checks that design_ask sends the finding it is given to the Ask
// RPC, and that design_dispose sends the revision note it is given to the Dispose RPC.
func TestSteelmanLinksStoredMCPToolsForwardFindingAndRevised(t *testing.T) {
	t.Parallel()
	fake, stage := steelmanLinksStage(t)
	tools, err := stageTools(stage)
	if err != nil {
		t.Fatalf("stageTools: %v", err)
	}

	callTool(t, tools, "design_ask", `{"design":"design-1","text":"Keep the queue?",`+
		`"options":["Keep","Drop"],"recommendation":"Keep","finding":"S2"}`)
	if got := fake.lastAsk(t).GetFinding(); got != "S2" {
		t.Fatalf("Ask finding = %q, want S2", got)
	}

	callTool(t, tools, "design_dispose", `{"design":"design-1","item":"S2","disposition":"adopted",`+
		`"maker":"owner_serve","revised":"R2 now names the queue"}`)
	if got := fake.lastDispose(t).GetRevised(); got != "R2 now names the queue" {
		t.Fatalf("Dispose revised = %q, want the revision note", got)
	}
}
