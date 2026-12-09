package stepmcp

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
)

// callToolSteps is the Steps service of the Table.Call test of step_check. It records each ReadStepCheck request and
// answers one failed gate check with a slice of three lines.
type callToolSteps struct {
	enginev1connect.StepsClient

	mu    sync.Mutex
	reads []*v1.ReadStepCheckRequest
}

func (s *callToolSteps) ReadStepCheck(
	_ context.Context,
	req *connect.Request[v1.ReadStepCheckRequest],
) (*connect.Response[v1.ReadStepCheckResponse], error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reads = append(s.reads, req.Msg)
	return connect.NewResponse(&v1.ReadStepCheckResponse{
		Name: "gate", Round: 4, Ok: false, Detail: "gate exited 1", FirstLine: 98, Total: 100, Kept: true,
		Output: "--- FAIL: TestThing (0.00s)\n    thing_test.go:9: got 2, want 3\nFAIL\texample.test/thing",
	}), nil
}

// TestCallStepToolRunsStepCheck checks that Table.Call runs step_check as the MCP server does, sending its arguments
// to ReadStepCheck and returning the tool's text, and refuses a name no tool has.
func TestCallStepToolRunsStepCheck(t *testing.T) {
	t.Parallel()
	steps := &callToolSteps{}
	result, err := newTableForTest(t, steps).Call(t.Context(), "step_check",
		json.RawMessage(`{"id":"s1","check":"gate","match":"FAIL","lines":3}`))
	if err != nil {
		t.Fatalf("Table.Call step_check: %v", err)
	}
	if result.IsError || len(result.Content) != 1 {
		t.Fatalf("step_check result = %+v, want one text block and no error", result)
	}
	want := "gate round 4: failed\ngate exited 1\n[output lines 98-100 of 100 from the kept log]\n" +
		"--- FAIL: TestThing (0.00s)\n    thing_test.go:9: got 2, want 3\nFAIL\texample.test/thing"
	if got := result.Content[0].Text; got != want {
		t.Errorf("step_check text =\n%s\nwant\n%s", got, want)
	}
	if len(steps.reads) != 1 || steps.reads[0].GetId() != "s1" || steps.reads[0].GetCheck() != "gate" ||
		steps.reads[0].GetMatch() != "FAIL" || steps.reads[0].GetLines() != 3 {
		t.Errorf("ReadStepCheck requests = %v, want one for check gate of s1 matching FAIL, 3 lines", steps.reads)
	}

	_, err = newTableForTest(t, steps).Call(t.Context(), "no_such_tool", json.RawMessage(`{}`))
	if !errors.Is(err, ErrUnknownTool) {
		t.Errorf("Table.Call of no_such_tool error = %v, want ErrUnknownTool", err)
	}
}
