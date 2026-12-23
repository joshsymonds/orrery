package enginehost

import (
	"context"
	"testing"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// TestStepByPartStatusRPCKeepsFullStep checks that the StepStatus RPC still answers the whole step: the stored result
// and each check's detail. The state-only object is made by the tool, not by this RPC.
func TestStepByPartStatusRPCKeepsFullStep(t *testing.T) {
	t.Parallel()
	row := fullStepRow()
	row.Checks = []store.StepCheck{{
		Round: 1, Name: "clean", OK: false, Detail: "invented-detail",
	}}
	fake := &fakeStepCommands{row: row}
	path, stop := startServerWithSteps(t, nil, fake)
	client := newStepClient(t, path)

	status, err := client.StepStatus(context.Background(), connect.NewRequest(&v1.StepStatusRequest{Id: "s1"}))
	if err != nil {
		t.Fatalf("StepStatus: %v", err)
	}
	if err := stop(); err != nil {
		t.Fatalf("Serve: %v", err)
	}

	step := status.Msg.GetStep()
	if got := step.GetResult(); got != row.Result {
		t.Errorf("StepStatus result = %q, want the stored result %q", got, row.Result)
	} else {
		t.Logf("StepStatus RPC returns the full step: result = %s", got)
	}
	checks := step.GetChecks()
	if len(checks) != 1 {
		t.Fatalf("StepStatus checks = %d, want 1", len(checks))
	}
	check := checks[0]
	if got := check.GetDetail(); got != "invented-detail" {
		t.Errorf("check detail = %q, want invented-detail", got)
	} else {
		t.Logf("check detail = %s", got)
	}
}
