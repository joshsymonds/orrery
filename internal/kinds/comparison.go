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

// The stages that bind an assessment of a task's own evidence, as enginehost names them.
var taskEvidenceStages = []string{"task-baseline", "task-witness", "task-candidate"}

// reproduction is a test to run on the overlay: ref names its work and its action item, and item is what it runs. ref
// is a Requirement's id, or a task's evidence position (comparisonRef).
type reproduction struct {
	ref  string
	item evidence.Item
}

// ComparisonTasks returns the done tasks of a Change its Director assigned directly whose supplementary evidence is
// compared on the integrated candidate: each holds evidence beyond its primary item, all of it captured by the engine.
// It returns nil when the Change's pinned policy, or a writer policy adopted since, binds an assessment of task
// evidence, which governs instead, and when either policy cannot be read.
func ComparisonTasks(epic store.ChangeRow) []store.ChangeTask {
	if !slices.ContainsFunc(epic.Turns, store.EpicTurn.Assigned) {
		return nil
	}
	var tasks []store.ChangeTask
	for _, task := range epic.Tasks {
		if task.Status == taskDone && len(task.AdditionalEvidence) > 0 && task.OrdinaryCaptures() {
			tasks = append(tasks, task)
		}
	}
	if len(tasks) == 0 || assessesTasks(epic) {
		return nil
	}
	return tasks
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
		return err != nil || slices.ContainsFunc(policy.Bindings, func(binding proof.StageBinding) bool {
			return slices.Contains(taskEvidenceStages, binding.Stage)
		})
	})
}

// ComparisonWitness returns the reproduction of the evidence of task at pos, 0 for its primary item and then its
// supplementary items in order, that the current passed integration or merge ran on the base with the candidate's tests.
// An item that repeats a selected test returns that test's check. ErrComparisonSkipped is a test the selection skipped.
// Any other error is an item that is not a stored test of an eligible task, or a reproduction that did not complete.
func ComparisonWitness(rows Rows, task store.ChangeTask, pos int) (store.NodeCheck, error) {
	run, choice := ordinaryIntegration(rows)
	if choice == nil {
		return store.NodeCheck{}, errors.New("no current integration for the comparison")
	}
	ref := comparisonRef(task.Seq, pos)
	tasks := ComparisonTasks(rows.Epic)
	stored, found := firstMatch(tasks, func(row store.ChangeTask) bool {
		return row.Seq == task.Seq && row.Generation == task.Generation
	})
	if !found {
		return store.NodeCheck{}, fmt.Errorf("T%d is not a delivered task to compare", task.Seq)
	}
	item, held := evidenceAt(stored, pos)
	given, named := evidenceAt(task, pos)
	if !held || !named || !evidence.Current(given, item) || !reproducible(item) {
		return store.NodeCheck{}, fmt.Errorf("%s is not a current test item", ref)
	}
	check, err := comparisonCheck(rows, run, choice, tasks, item)
	if err != nil {
		return store.NodeCheck{}, fmt.Errorf("%s on %s: %w", ref, run.Revision, err)
	}
	if check.Epic != rows.Epic.ID || check.Path != run.Path || !completedReproduction(check, item) {
		return store.NodeCheck{}, fmt.Errorf("no completed reproduction for %s on %s", ref, run.Revision)
	}
	return check, nil
}

// comparisonCheck returns the check of run that ran the test item names: a selected Requirement's reproduction, or the
// one a task of tasks holds the item for.
func comparisonCheck(
	rows Rows, run store.NodeRun, choice *Verification, tasks []store.ChangeTask, item evidence.Item,
) (store.NodeCheck, error) {
	repeats := func(test reproduction) bool { return sameTest(test.item, item) }
	if test, ok := firstMatch(choice.reproductionTests(rows.Epic.Requirements), repeats); ok {
		check, _, _ := reproCheck(rows.Checks, run, test.ref)
		return check, nil
	}
	if requiredTest(rows.Epic.Requirements, item) {
		return store.NodeCheck{}, ErrComparisonSkipped
	}
	for _, test := range taskTests(tasks) {
		if !repeats(test) {
			continue
		}
		if check, _, ok := reproCheck(rows.Checks, run, test.ref); ok {
			return check, nil
		}
	}
	return store.NodeCheck{}, errors.New("no reproduction ran")
}

// supplementaryTests returns the tests that run beside the Requirements' reproductions for the candidate of run: each
// distinct test of the comparison tasks whose work the candidate holds. A test that a Requirement names is
// left to that Requirement's own choice, run or skipped.
func supplementaryTests(run store.NodeRun, rows Rows) []reproduction {
	tasks := ComparisonTasks(rows.Epic)
	if len(tasks) == 0 {
		return nil
	}
	landed := slices.Concat(landedRuns(rows), []store.NodeRun{run}, failedChain(run, rows))
	tasks = slices.DeleteFunc(tasks, func(task store.ChangeTask) bool { return !landedTask(task, landed) })
	var tests []reproduction
	for _, test := range taskTests(tasks) {
		if requiredTest(rows.Epic.Requirements, test.item) ||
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
				tests = append(tests, reproduction{ref: comparisonRef(task.Seq, pos), item: item})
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
	for _, task := range epic.Tasks {
		for pos := range 1 + len(task.AdditionalEvidence) {
			if comparisonRef(task.Seq, pos) == ref {
				item, _ := evidenceAt(task, pos)
				return item, nil
			}
		}
	}
	return evidence.Item{}, fmt.Errorf("reproduction %q of epic %s names no stored evidence", ref, epic.ID)
}

// comparisonRef names the evidence of task seq at pos. A Requirement's id is R<n>, so the two never meet.
func comparisonRef(seq int64, pos int) string {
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
