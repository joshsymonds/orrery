package kinds

import (
	"context"
	"reflect"
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

// pairedEpic is one assignment of two accepted Requirements, in the order acceptance issues it: each Requirement's
// own item, then a supporting control accepted for the assignment.
func pairedEpic() store.ChangeRow {
	epic := assignedEpic()
	greeting, farewell, control := supportItem("greeting"), supportItem("farewell"), supportItem("control")
	for _, item := range []*evidence.Item{&greeting, &farewell, &control} {
		item.Judge = "verifier"
	}
	epic.Requirements = []store.ChangeRequirement{{ID: "R1", Item: greeting}, {ID: "R2", Item: farewell}}
	task := &epic.Tasks[0]
	task.Requirements, task.Evidence = []string{"R1", "R2"}, greeting
	task.AdditionalEvidence = []evidence.Item{farewell, control}
	return epic
}

type claimDeclaration struct{}

func (claimDeclaration) ReadProofBlob(_ context.Context, _, _, _, _ string) (string, []byte, bool, error) {
	return "object", []byte(`version = 1
[[recipes]]
id = "accepted"
argv = ["make", "claims"]
members = [{id = "accepted", selector = "accepted"}]
discovery = [{kind = "claim", argv = ["make", "discover"], format = "claims/v1", required = true}]
[[obligations]]
id = "accepted"
recipe = "accepted"
scope = {required = true, phases = ["red", "green", "claim"]}
witnesses = [{id = "accepted", member = "accepted", assertion = "the accepted claims hold"}]
`), true, nil
}

// pinnedClaims pins the mandatory task claim at every boundary and lets the project move it to the integrated review.
func pinnedClaims(t *testing.T, epic store.ChangeRow) store.ChangeRow {
	t.Helper()
	epic.Repository, epic.Host = "repo", "host"
	pin, err := proof.Resolve(t.Context(), claimDeclaration{}, proof.ResolveRequest{
		Repository: epic.Repository, Host: epic.Host, Base: epic.Base, Authority: "test",
	})
	if err != nil {
		t.Fatal(err)
	}
	policy := "integrated_comparisons = true\nversion = 1\n"
	for _, b := range [][2]string{
		{"task-baseline", "red"}, {"task-witness", "red"}, {"task-candidate", "green"},
		{"release", "claim"}, {"fulfillment", "claim"},
	} {
		policy += "[[bindings]]\nstage = \"" + b[0] + "\"\nscope = {required = true, phases = [\"" + b[1] + "\"]}\n"
	}
	stages, err := proof.PinStages(pin, "object", []byte(policy))
	if err != nil {
		t.Fatal(err)
	}
	resolved, err := stages.Policy(pin)
	if err != nil || !resolved.CanIntegrateClaims(pin) {
		t.Fatalf("fixture: the pinned claims cannot be integrated: %v", err)
	}
	epic.ProofPin, epic.ProofStages = pin, stages
	return epic
}

// A mandatory claim of two Requirements moves to the integrated review with every item still due.
func TestPinnedComparisonsCoverEachRequirement(t *testing.T) {
	t.Parallel()
	epic := pinnedClaims(t, pairedEpic())
	plan := Comparisons(epic)
	if !plan.Required || !reflect.DeepEqual(plan.Tasks, epic.Tasks) {
		t.Fatalf("plan = %+v, want the required two-Requirement assignment", plan)
	}
	tests := plan.tests(nil, epic.Requirements)
	refs := make([]string, 0, len(tests))
	for _, test := range tests {
		refs = append(refs, test.ref)
	}
	if want := []string{"T1 evidence 0", "T1 evidence 1", "T1 evidence 2"}; !slices.Equal(refs, want) {
		t.Errorf("a skip of every Requirement leaves %v, want %v", refs, want)
	}
}

func TestAssignmentSubjects(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		edit func(*store.ChangeRow, *store.ChangeTask)
		want []string
	}{
		"accepted order": {func(*store.ChangeRow, *store.ChangeTask) {}, []string{"R1", "R2", ""}},
		"one Requirement": {func(_ *store.ChangeRow, task *store.ChangeTask) {
			task.Requirements = task.Requirements[:1]
		}, []string{"R1", "R1", "R1"}},
		"one contribution": {func(_ *store.ChangeRow, task *store.ChangeTask) {
			task.Requirements, task.Contributes = nil, []string{"R2"}
		}, []string{"R2", "R2", "R2"}},
		"no link": {func(_ *store.ChangeRow, task *store.ChangeTask) { task.Requirements = nil }, nil},
		"reordered links": {func(_ *store.ChangeRow, task *store.ChangeTask) {
			task.Requirements = []string{"R2", "R1"}
		}, nil},
		"reordered items": {func(_ *store.ChangeRow, task *store.ChangeTask) {
			task.Evidence, task.AdditionalEvidence[0] = task.AdditionalEvidence[0], task.Evidence
		}, nil},
		"control in a Requirement's place": {func(_ *store.ChangeRow, task *store.ChangeTask) {
			items := task.AdditionalEvidence
			items[0], items[1] = items[1], items[0]
		}, nil},
		"missing item": {func(_ *store.ChangeRow, task *store.ChangeTask) { task.AdditionalEvidence = nil }, nil},
		"revised Requirement": {func(epic *store.ChangeRow, _ *store.ChangeTask) {
			epic.Requirements[1].Item.Conclusion = "the farewell names its reader"
		}, nil},
		"withdrawn Requirement": {func(epic *store.ChangeRow, _ *store.ChangeTask) {
			epic.Requirements = epic.Requirements[:1]
		}, nil},
		"repeated link": {func(_ *store.ChangeRow, task *store.ChangeTask) {
			task.Requirements = []string{"R1", "R1"}
			task.AdditionalEvidence[0] = task.Evidence
		}, nil},
		"mixed contribution": {func(_ *store.ChangeRow, task *store.ChangeTask) {
			task.Requirements, task.Contributes = []string{"R1"}, []string{"R2"}
		}, nil},
	} {
		epic := pairedEpic()
		tc.edit(&epic, &epic.Tasks[0])
		got, ok := AssignmentSubjects(epic.Requirements, epic.Tasks[0])
		if !slices.Equal(got, tc.want) || ok != (tc.want != nil) {
			t.Errorf("%s: subjects = %q, %t; want %q", name, got, ok, tc.want)
		}
		if plain := PlainAssignment(epic.Requirements, epic.Tasks[0]); plain != ok {
			t.Errorf("%s: plain assignment = %t, want %t", name, plain, ok)
		}
	}
}
