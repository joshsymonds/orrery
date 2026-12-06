package interpret

import (
	"context"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// startedGateCheck returns the check the fake checks service was asked to run under id, and fails the test when it was
// asked for no such check.
func startedGateCheck(t *testing.T, fakes nodeFakes, id string) store.NodeCheck {
	t.Helper()
	for _, check := range fakes.checks.calls {
		if check.ID == id {
			return check
		}
	}
	t.Fatalf("no check %s was started", id)
	return store.NodeCheck{}
}

// TestProcessRunTestsNodeCheckGateNamed: the check a gate node starts names its gate, and so does the check an
// integrate node starts for its Done gate, so a report of the gate can be matched to the check that ran it.
func TestProcessRunTestsNodeCheckGateNamed(t *testing.T) {
	t.Parallel()
	t.Run("gate node", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		repo, base := nodeRepo(t)
		s := openRunStore(t)
		createNodeEpic(t, s, repo, base, nodeFlow)
		fakes := newNodeFakes(s)
		runNodes(s, fakes).passSettled(ctx)

		// The gate node of nodeFlow runs the gate lint.
		check := startedGateCheck(t, fakes, workID(t, s, "lint", "check"))
		if check.Gate != "lint" {
			t.Errorf("gate of the check of gate node lint = %q, want lint", check.Gate)
		}
	})
	t.Run("integrate node", func(t *testing.T) {
		t.Parallel()
		w := newIntegrateWorld(t)
		w.toGate()

		// The batch's check is its Done gate, which is integrateDoneGate.
		check := startedGateCheck(t, w.fakes, workID(t, w.s, integrateBatch, "done 1"))
		if check.Gate != integrateDoneGate {
			t.Errorf("gate of the check of integrate node %s = %q, want %q", integrateBatch, check.Gate,
				integrateDoneGate)
		}
	})
}
