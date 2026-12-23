package kinds

import (
	"errors"
	"fmt"
	"slices"

	"github.com/joshsymonds/orrery/internal/evidence"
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

// ComparisonPlan is the list of contributions due at independent review.
// Required means that these comparisons also fulfill project bindings.
type ComparisonPlan struct {
	Tasks    []store.ChangeTask
	Required bool
}

// Comparisons resolves the pinned policy once for the whole assignment.
func Comparisons(epic store.ChangeRow) ComparisonPlan {
	var plan ComparisonPlan
	if !epic.DirectAssignment() {
		return plan
	}
	if epic.ProofStages != nil {
		policy, err := epic.ProofStages.Policy(epic.ProofPin)
		if err != nil {
			return plan
		}
		plan.Required = policy.CanIntegrateClaims(epic.ProofPin) && epic.WriterUpgrade == nil
		if policy.HasTaskEvidence() && !plan.Required {
			return plan
		}
	}
	if epic.WriterUpgrade != nil {
		policy, err := epic.WriterUpgrade.Policy.Policy(epic.ProofPin)
		if err != nil || policy.HasTaskEvidence() {
			return plan
		}
	}
	for _, task := range epic.Tasks {
		if task.Status == taskDone && plan.includes(epic.Requirements, task) {
			plan.Tasks = append(plan.Tasks, task)
		}
	}
	return plan
}

func (plan ComparisonPlan) includes(requirements []store.ChangeRequirement, task store.ChangeTask) bool {
	if plan.Required {
		return PlainAssignment(requirements, task)
	}
	return len(task.AdditionalEvidence) > 0 && task.OrdinaryCaptures()
}

// PlainAssignment describes the contribution whose evidence can be
// remeasured entirely from the engine's original command receipts, each
// for a known subject among the accepted requirements.
func PlainAssignment(requirements []store.ChangeRequirement, task store.ChangeTask) bool {
	if _, known := AssignmentSubjects(requirements, task); !known ||
		!task.DirectAssignment() || !task.OrdinaryCaptures() {
		return false
	}
	for _, item := range slices.Concat([]evidence.Item{task.Evidence}, task.AdditionalEvidence) {
		if item.Judge != "verifier" || item.AfterRelease ||
			len(item.Artifacts)+len(item.Supplied)+len(item.Sources) != 0 ||
			(item.Kind != evidence.KindTest && item.Kind != evidence.KindCapture) {
			return false
		}
	}
	return true
}

// AssignmentSubjects names the accepted Requirement each evidence position of
// task proves. A single link is the subject of every position. Acceptance
// issues several Requirements in order, each with its own item, before the
// supporting evidence, which proves none of them alone and has the subject "".
// It reports false when a link or its item no longer matches the agreement,
// because a receipt could then answer for another claim.
func AssignmentSubjects(requirements []store.ChangeRequirement, task store.ChangeTask) ([]string, bool) {
	subjects := make([]string, 1+len(task.AdditionalEvidence))
	links := slices.Concat(task.Requirements, task.Contributes)
	if len(links) == 1 {
		for pos := range subjects {
			subjects[pos] = links[0]
		}
		return subjects, true
	}
	if len(links) == 0 || len(task.Contributes) != 0 || len(links) > len(subjects) {
		return nil, false
	}
	for pos, id := range links {
		accepted, found := firstMatch(requirements, func(r store.ChangeRequirement) bool { return r.ID == id })
		item, _ := evidenceAt(task, pos)
		if !found || slices.Contains(links[:pos], id) || !evidence.Current(accepted.Item, item) {
			return nil, false
		}
		subjects[pos] = id
	}
	return subjects, true
}

// Subjects names what each evidence position of task proves under the
// agreement the integration was read with.
func (w IntegrationWitness) Subjects(task store.ChangeTask) ([]string, bool) {
	return AssignmentSubjects(w.requirements, task)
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

// tests shares a selected reproduction across its consumers. Only the
// independent task duty survives a skip of the matching requirement.
func (plan ComparisonPlan) tests(tests []reproduction, requirements []store.ChangeRequirement) []reproduction {
	for _, test := range taskTests(plan.Tasks) {
		if !plan.Required && requiredTest(requirements, test.item) ||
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
