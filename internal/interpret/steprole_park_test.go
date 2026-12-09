package interpret

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/roles"
	"github.com/joshsymonds/orrery/internal/store"
)

// TestStepRoleUnknownParksAndTells: an agent node at the top level whose step start fails with a role the role file
// does not define parks the node and the epic exactly as an agent that does not resolve does. The refusal is recorded
// as the node's result in the pass that refused it, and the next pass ends the node failed with it. The epic is parked
// with the refusal as its reason, which carries the error's text and so names the defined roles, and nothing is told.
// The refused start is not retried.
func TestStepRoleUnknownParksAndTells(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo, base := nodeRepo(t)
	nodeEpicBranch(t, repo, "b.go")
	s, dbPath := openNodeStore(t)
	createNodeEpic(t, s, repo, base, nodeAgentFlow)
	fakes := newNodeFakes(s)
	fakes.steps.refuse = fmt.Errorf(
		"role %q: %w; the role file defines: %s", "reviewer", roles.ErrNoRole, "implementer, planner",
	)
	runner := runNodes(s, fakes)

	runner.passSettled(ctx)
	refusal := "not run: " + fakes.steps.refuse.Error()
	if run := runAt(t, s, "review"); run.State != store.NodeRunning || run.Result != refusal {
		t.Errorf("node review = %+v, want running with result %q", run, refusal)
	}

	runner.passSettled(ctx)
	reason := "workflow node review failed: " + refusal
	if run := runAt(t, s, "review"); run.State != store.NodeParked || run.Outcome != "failed" ||
		run.Output != refusal {
		t.Errorf("node review = %+v, want parked failed with the refusal", run)
	}
	if got := epicOf(t, s).Parked; got != reason {
		t.Errorf("epic Parked = %q, want %q", got, reason)
	}
	if got := nodeTells(t, dbPath); len(got) != 0 {
		t.Errorf("tells = %q, want none: a refused node is a planner park", got)
	}
	if got := triggerCausesOf(t, s, runEpic); !slices.Contains(got, reason) {
		t.Errorf("trigger causes = %q, want one with cause %q", got, reason)
	}
	if got := len(fakes.steps.calls); got != 1 {
		t.Errorf("step starts = %d, want 1: a refused start is not retried", got)
	}
}
