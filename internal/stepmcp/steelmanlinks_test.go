package stepmcp

import (
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// TestSteelmanLinksStoredMCPToolsForwardFindingAndRevised checks that design_ask sends the finding it is given to the Ask
// RPC, and that design_dispose sends the revision note it is given to the Dispose RPC.
func TestSteelmanLinksStoredMCPToolsForwardFindingAndRevised(t *testing.T) {
	t.Parallel()
	fake := &recordFake{}
	stage, _ := startRecordServer(t, fake)
	tools, err := stageTools(stage)
	if err != nil {
		t.Fatalf("stageTools: %v", err)
	}

	callTool(t, tools, "design_ask", `{"design":"design-1","text":"Keep the queue?",`+
		`"options":["Keep","Drop"],"recommendation":"Keep","finding":"S2"}`)
	ask, ok := fake.last(t).(*v1.AskRequest)
	if !ok {
		t.Fatalf("last request is %T, want *v1.AskRequest", fake.last(t))
	}
	if got := ask.GetFinding(); got != "S2" {
		t.Fatalf("Ask finding = %q, want S2", got)
	}

	callTool(t, tools, "design_dispose", `{"design":"design-1","item":"S2","disposition":"adopted",`+
		`"maker":"owner_serve","revised":"R2 now names the queue"}`)
	dispose, ok := fake.last(t).(*v1.DisposeRequest)
	if !ok {
		t.Fatalf("last request is %T, want *v1.DisposeRequest", fake.last(t))
	}
	if got := dispose.GetRevised(); got != "R2 now names the queue" {
		t.Fatalf("Dispose revised = %q, want the revision note", got)
	}
}
