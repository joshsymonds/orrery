package kinds

import (
	"errors"
	"fmt"
	"slices"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

// ErrComparisonSkipped reports that the recorded selection skipped the test an item repeats, so it has no output.
var ErrComparisonSkipped = errors.New("the recorded selection skipped this test")

// reproduction is a test to run on the overlay: ref names its work and its action item, and item is what it runs. ref
// is a Requirement's id, or a task's evidence position (ComparisonRef).
type reproduction struct {
	ref  string
	item evidence.Item
}

// ComparisonTasks returns the completed assignments due at independent
// acceptance. A pinned policy can explicitly move a plain claim here.
func ComparisonTasks(epic store.ChangeRow) []store.ChangeTask {
	if !slices.ContainsFunc(epic.Turns, store.EpicTurn.Assigned) {
		return nil
	}
	var tasks []store.ChangeTask
	assessed := assessesTasks(epic)
	for _, task := range epic.Tasks {
		if task.Status != taskDone || !task.OrdinaryCaptures() {
			continue
		}
		if !assessed && len(task.AdditionalEvidence) > 0 || assessed && IntegratedClaim(epic, task) {
			tasks = append(tasks, task)
		}
	}
	return tasks
}

// IntegratedClaim reports whether this assignment's reviewed binding
// delegates the plain command receipts to integrated acceptance. Other
// assessments still run at their original boundaries.
func IntegratedClaim(epic store.ChangeRow, task store.ChangeTask) bool {
	if epic.ProofStages == nil || epic.WriterUpgrade != nil || !task.OrdinaryCaptures() ||
		!slices.ContainsFunc(epic.Turns, store.EpicTurn.Assigned) || task.Turn != 1 ||
		len(task.Requirements)+len(task.Contributes) != 1 {
		return false
	}
	for _, item := range slices.Concat([]evidence.Item{task.Evidence}, task.AdditionalEvidence) {
		if item.Judge != "verifier" || item.AfterRelease || len(item.Artifacts)+len(item.Supplied)+len(item.Sources) != 0 ||
			(item.Kind != evidence.KindTest && item.Kind != evidence.KindCapture) {
			return false
		}
	}
	policy, err := epic.ProofStages.Policy(epic.ProofPin)
	return err == nil && policy.CanIntegrateClaims(epic.ProofPin)
}

// assessesTasks reports whether a policy of epic binds a task evidence stage, or cannot be read to say it does not.
func assessesTasks(epic store.ChangeRow) bool {
	var pins []proof.StagePin
	if epic.ProofStages != nil {
		pins = append(pins, *epic.ProofStages)
	}
	if epic.WriterUpgrade != nil {
		pins = append(pins, epic.WriterUpgrade.Policy)
	}
	return slices.ContainsFunc(pins, func(pin proof.StagePin) bool {
		policy, err := pin.Policy(epic.ProofPin)
		return err != nil || policy.HasTaskEvidence()
	})
}

// ComparisonWitness finds the same completed overlay printed in the brief.
// The selected tests and their receipts were resolved together at the passed integration.
func (w IntegrationWitness) ComparisonWitness(task store.ChangeTask, pos int) (store.NodeCheck, error) {
	stored, found := firstMatch(w.Tasks, func(row store.ChangeTask) bool {
		return row.Seq == task.Seq && row.Generation == task.Generation
	})
	item, held := evidenceAt(stored, pos)
	given, named := evidenceAt(task, pos)
	if !found || !held || !named || !evidence.Current(given, item) || !reproducible(item) {
		return store.NodeCheck{}, fmt.Errorf("%s is not a current test item", ComparisonRef(task.Seq, pos))
	}
	for _, result := range w.results {
		if sameTest(result.item, item) {
			return result.check, nil
		}
	}
	if requiredTest(w.requirements, item) {
		return store.NodeCheck{}, ErrComparisonSkipped
	}
	return store.NodeCheck{}, fmt.Errorf("no completed reproduction for %s", ComparisonRef(task.Seq, pos))
}

func integratedTasks(run store.NodeRun, rows Rows, tasks []store.ChangeTask) []store.ChangeTask {
	if len(tasks) == 0 {
		return nil
	}
	landed := slices.Concat(landedRuns(rows), []store.NodeRun{run}, failedChain(run, rows))
	return slices.DeleteFunc(tasks, func(task store.ChangeTask) bool { return !landedTask(task, landed) })
}

// supplementaryTests returns the tests that run beside the Requirements' reproductions for the candidate of run: each
// distinct test of the comparison tasks whose work the candidate holds. A test that a Requirement names is
// left to that Requirement's own choice, run or skipped.
func supplementaryTests(tasks []store.ChangeTask, requirements []store.ChangeRequirement) []reproduction {
	var tests []reproduction
	for _, test := range taskTests(tasks) {
		if requiredTest(requirements, test.item) ||
			slices.ContainsFunc(tests, func(prior reproduction) bool { return sameTest(prior.item, test.item) }) {
			continue
		}
		tests = append(tests, test)
	}
	return tests
}

// requiredTest reports whether a Requirement names the test of item, so the selection alone decides whether it runs.
func requiredTest(requirements []store.ChangeRequirement, item evidence.Item) bool {
	return slices.ContainsFunc(testRequirements(requirements), func(requirement store.ChangeRequirement) bool {
		return sameTest(requirement.Item, item)
	})
}

// taskTests returns the test items of tasks, in task and then position order.
func taskTests(tasks []store.ChangeTask) []reproduction {
	var tests []reproduction
	for _, task := range tasks {
		for pos := range 1 + len(task.AdditionalEvidence) {
			if item, _ := evidenceAt(task, pos); reproducible(item) {
				tests = append(tests, reproduction{ref: ComparisonRef(task.Seq, pos), item: item})
			}
		}
	}
	return tests
}

// ReproductionItem returns the evidence item that ref, an item of an ActRepro action, names in epic.
func ReproductionItem(epic store.ChangeRow, ref string) (evidence.Item, error) {
	for _, requirement := range epic.Requirements {
		if requirement.ID == ref {
			return requirement.Item, nil
		}
	}
	for _, test := range taskTests(epic.Tasks) {
		if test.ref == ref {
			return test.item, nil
		}
	}
	return evidence.Item{}, fmt.Errorf("reproduction %q of epic %s names no stored evidence", ref, epic.ID)
}

// ComparisonRef names the evidence of task seq at pos. A Requirement's id is R<n>, so the two never meet.
func ComparisonRef(seq int64, pos int) string {
	return fmt.Sprintf("T%d evidence %d", seq, pos)
}

// evidenceAt returns the item of task at pos, its primary item at 0, and whether it holds one there.
func evidenceAt(task store.ChangeTask, pos int) (evidence.Item, bool) {
	switch {
	case pos == 0:
		return task.Evidence, true
	case pos < 0 || pos > len(task.AdditionalEvidence):
		return evidence.Item{}, false
	}
	return task.AdditionalEvidence[pos-1], true
}

// reproducible reports whether item is a test due before release, which runs on the base with the candidate's tests.
func reproducible(item evidence.Item) bool {
	return item.Kind == evidence.KindTest && !item.AfterRelease
}

// sameTest reports whether two items run the same command with the same test files and limit, so one run serves both.
func sameTest(a, b evidence.Item) bool {
	return slices.Equal(a.Capture, b.Capture) && slices.Equal(a.Tests, b.Tests) && a.Limit == b.Limit
}
