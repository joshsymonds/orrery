package enginehost

import (
	"testing"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/fleet"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

func TestComparisonFleetReproduction(t *testing.T) {
	t.Parallel()
	item := evidence.Item{
		Kind:    evidence.KindTest,
		Capture: []string{"go", "test"},
		Tests:   []string{"extra_test.go"},
		Limit:   42,
	}
	task := store.ChangeTask{Seq: 1, Status: "done", Evidence: item, AdditionalEvidence: []evidence.Item{item}}
	task.Build.Base = "base"
	red := store.NodeCheck{ID: "red", Epic: "change", Path: store.OrdinaryReceiptPath(1, 0, evidence.PhaseRed, 1),
		Revision: "base", Argv: item.Capture, Limit: item.Limit, State: store.NodeEnded}
	epic := store.ChangeRow{ID: red.Epic, Tasks: []store.ChangeTask{task},
		Turns: []store.EpicTurn{{Seq: 1, State: "succeeded", Outcome: store.PlanOutcomeAssigned}}}
	in := FleetInputs{Selection: fleet.Selection{Repository: "repo", CodeCommit: "overlay"}}
	for _, kind := range []string{"integrate", store.TakeMainKind} {
		run := store.NodeRun{ID: "run", Path: "integrate", Kind: kind, Attempt: 1}
		check := store.NodeCheck{ID: store.NodeWorkID(run.ID, 1, "repro T1 evidence 1"), Epic: red.Epic,
			Path: run.Path, Revision: "overlay", Argv: item.Capture, Limit: item.Limit}
		flow := store.EpicFlow{Epic: epic, Runs: []store.NodeRun{run}, Checks: []store.NodeCheck{red}}
		c := gateCourse{run: gateRun{work: managedWork{check: &check}}}
		c.run.work.identifyNode(flow)
		b, err := c.binding(
			in,
			FleetInvocation{ID: check.ID, Repository: "repo", Revision: "overlay", Argv: item.Capture},
		)
		if err != nil || c.run.work.invalid || b.Reproduces.GetWorkId() != red.ID ||
			b.Reproduces.GetKind() != fleetv1.FleetWorkKind_FLEET_WORK_KIND_GATE ||
			b.Keys[0].GetKind() != fleetv1.FleetWorkKind_FLEET_WORK_KIND_REPRODUCTION {
			t.Errorf("%s did not reproduce the original baseline check: %v, %v", kind, b.Reproduces, err)
		}
		flow.Checks = nil
		work := managedWork{check: &check}
		work.identifyNode(flow)
		if !work.invalid {
			t.Errorf("%s accepted missing baseline", kind)
		}
	}
}
