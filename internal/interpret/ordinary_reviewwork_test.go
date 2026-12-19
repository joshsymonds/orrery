package interpret

import (
	"context"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/store"
)

type specialistFlow struct {
	Store
	flow store.EpicFlow
}

func (s specialistFlow) EpicFlow(context.Context, string) (store.EpicFlow, error) {
	return s.flow, nil
}

// The specialist and the independent reviewer must see identical evidence even with other checks at the same tip.
func TestOrdinaryIntegrateSpecialistEvidence(t *testing.T) {
	run := store.NodeRun{
		ID:       "passed",
		Path:     "integrate",
		Kind:     "integrate",
		State:    store.NodeEnded,
		Outcome:  "passed",
		Attempt:  1,
		Revision: "tip",
		Result:   `{"verification":{"step":"planner","turn":1,"gates":[{"gate":"check","run":true,"reason":"CLI changed"}]}}`,
	}
	check := store.NodeCheck{
		ID: store.NodeWorkID(
			run.ID,
			run.Attempt,
			"done 1",
		),
		Epic:     "c",
		Path:     run.Path,
		Revision: run.Revision,
		Gate:     "check",
		State:    store.NodeEnded,
		Stdout:   "candidate cost",
	}
	base := check
	base.ID, base.Path, base.Revision, base.Stdout = "base-cost", "cost", "base", "baseline cost"
	other := check
	other.ID, other.Stdout = "unrelated", "wrong cost"
	flow := store.EpicFlow{
		Epic: store.ChangeRow{ID: "c", Base: "base", StoredBase: "tip", DoneGates: []string{"check"}},
		Runs: []store.NodeRun{run}, Checks: []store.NodeCheck{check, base, other},
	}
	r := Runner{store: specialistFlow{flow: flow}}
	done, cost, err := r.doneGateChecks(t.Context(), "c", "tip")
	if err != nil {
		t.Fatal(err)
	}
	release, err := kinds.OrdinaryGateChecks(flow)
	if err != nil {
		t.Fatal(err)
	}
	got := ReviewGateOutput(done, cost)
	if got != ReviewGateOutput(release, ReviewBaseChecks(flow)) || !strings.Contains(got, check.Stdout) ||
		!strings.Contains(got, base.Stdout) || strings.Contains(got, other.Stdout) {
		t.Fatalf("specialist did not receive the release evidence: %s", got)
	}
	if _, _, err := r.doneGateChecks(t.Context(), "c", "base"); err == nil {
		t.Fatal("specialist accepted stale output after the integrated candidate moved")
	}
	flow.Runs[0].Outcome = "failed"
	if _, _, err := r.doneGateChecks(t.Context(), "c", "tip"); err == nil {
		t.Fatal("specialist accepted output without a passing integration")
	}
}
