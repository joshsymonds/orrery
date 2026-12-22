package interpret

import (
	"reflect"
	"testing"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/store"
)

const supportTestFile = "internal/a/support_test.go"

// assignSupported records a Director assignment of one task that holds R1's test and support, builds both test files
// and accepts the task.
func (w *integrateWorld) assignSupported(support evidence.Item) {
	w.t.Helper()
	built := w.commit(w.commit(w.base, reproTestFile, "one\n"), supportTestFile, "two\n")
	w.pass()
	turn, err := w.s.ClaimTurn(w.t.Context(), runEpic, runClock())
	if err != nil {
		w.t.Fatal(err)
	}
	task := runTask("assigned", reproTestFile)
	task.Files = append(task.Files, supportTestFile)
	task.Evidence = reproRequirements()[0].Item
	task.AdditionalEvidence = []evidence.Item{support}
	if err = w.s.CompleteTurn(w.t.Context(), runEpic, turn.Seq, store.PlannerTurnResult{
		Decisions: []string{},
		Tasks:     []store.EpicTaskInput{task},
		Outline:   "assigned",
		Outcome:   store.PlanOutcomeAssigned,
	}, runClock()); err != nil {
		w.t.Fatal(err)
	}
	w.pass()
	w.accept(1, w.base, built)
	w.pass()
}

// requireWitness fails unless the evidence of the one comparison task reads the outputs of the run at path in order.
func (w *integrateWorld) requireWitness(path string, outputs ...string) {
	w.t.Helper()
	flow, err := w.s.EpicFlow(w.t.Context(), runEpic)
	if err != nil {
		w.t.Fatal(err)
	}
	witness, err := kinds.OrdinaryWitness(flowRows(flow))
	if err != nil {
		w.t.Fatal(err)
	}
	tasks := witness.Tasks
	if len(tasks) != 1 {
		w.t.Fatalf("comparison tasks = %+v, want T1", tasks)
	}
	for pos, output := range outputs {
		got, witnessErr := witness.ComparisonWitness(tasks[0], pos)
		if witnessErr != nil || got.Stderr != output || got.Path != path {
			w.t.Errorf("%s position %d = %+v, %v; want the output %q", path, pos, got, witnessErr, output)
		}
	}
}

// TestSupplementaryReproductionUsesItsOwnOverlay: a directly assigned task's supporting test runs on an overlay that
// takes only its own test file from the candidate, at the epic's base for the batch and at the incoming base for a merge.
func TestSupplementaryReproductionUsesItsOwnOverlay(t *testing.T) {
	t.Parallel()
	world := newReproWorld(t)
	w := takeWorld{integrateWorld: world, origin: mergeRemote(t, world.repo)}
	w.mergeIdentity()
	w.runner.stateDir = t.TempDir()
	support := reproRequirements()[0].Item
	support.Capture, support.Tests, support.Limit = []string{"scripts/support"}, []string{supportTestFile}, 30
	w.assignSupported(support)

	reproduced := func(path, base, files string) {
		t.Helper()
		w.endGate(path, 0, "")
		ran := len(w.fakes.checks.calls)
		w.pass()
		if got := len(w.fakes.checks.calls) - ran; got != 2 {
			t.Fatalf("%s ran %d checks, want R1's and the supporting test's", path, got)
		}
		check := w.fakes.checks.calls[ran+1]
		want := store.NodeCheck{
			ID: workID(t, w.s, path, "repro T1 evidence 1"), Epic: runEpic, Path: path, Revision: check.Revision,
			Argv: support.Capture, Limit: support.Limit,
		}
		if !reflect.DeepEqual(check, want) {
			t.Errorf("supporting check = %+v, want %+v", check, want)
		}
		if parent := w.git("rev-parse", check.Revision+"^"); parent != base {
			t.Errorf("overlay parent = %s, want %s", parent, base)
		}
		if got := w.git("ls-tree", "-r", "--name-only", check.Revision); got != files {
			t.Errorf("overlay files = %q, want %q", got, files)
		}
		nodeEndCheck(t, w.s, workID(t, w.s, path, "repro R1"), 1, "primary at "+path)
		nodeEndCheck(t, w.s, check.ID, 1, "supporting at "+path)
		w.pass()
		w.requireWitness(path, "primary at "+path, "supporting at "+path)
	}
	reproduced(reproBuiltBatch, w.base, "README\n"+supportTestFile)
	origin := mergeOriginCommit(t, w.origin, "main.go")
	w.ask()
	w.pass()
	reproduced(takePath, origin, "README\n"+supportTestFile+"\nmain.go")
}
