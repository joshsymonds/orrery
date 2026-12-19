package enginehost

import (
	"os"
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/proof"
)

// Exercise the simplest valid ordinary agreement under the project's own declarations.
func TestOrdinaryPolicyWithProjectStages(t *testing.T) {
	r, bindings := ordinaryFixture(t)
	if !ordinaryCovered(r, bindings) {
		t.Fatal("control failed")
	}
	files := ordinaryFixtureBlobs{}
	for _, path := range []string{proof.DeclarationPath, proof.StagePolicyPath} {
		b, err := os.ReadFile("../../" + path)
		if err != nil {
			t.Fatal(err)
		}
		files[path] = string(b)
	}
	pin, err := proof.Resolve(t.Context(), files, proof.ResolveRequest{
		Repository: "repo", Host: "host", Base: "base", Authority: "reviewed execution contract " + r.ID,
	})
	if err != nil || pin == nil {
		t.Fatalf("resolve: %v", err)
	}
	stages, err := proof.PinStages(pin, "blob "+proof.StagePolicyPath, []byte(files[proof.StagePolicyPath]))
	if err != nil {
		t.Fatal(err)
	}
	policy, err := stages.Policy(pin)
	if err != nil {
		t.Fatal(err)
	}
	r.ProofPin, r.ProofStages = pin, stages
	t.Logf("pinned %d obligations, %d bindings", len(pin.Effective.Obligations), len(policy.Bindings))
	if err := ValidateDeliveryPolicy(r); err != nil {
		t.Fatal(err)
	}
	for _, stage := range []string{"task-gate", TaskBaseline, TaskWitness, TaskCandidate, "integrate", "round"} {
		missing := slices.DeleteFunc(
			slices.Clone(policy.Bindings),
			func(b proof.StageBinding) bool { return b.Stage == stage },
		)
		if ordinaryCovered(r, missing) {
			t.Errorf("accepted dangling binding without %s", stage)
		}
	}
	for _, stage := range []string{"release", "fulfillment"} {
		incomplete := slices.Clone(policy.Bindings)
		i := ordinaryBinding(t, incomplete, stage)
		incomplete[i].Scope.Phases = []string{"claim", "check-changed"}
		if ordinaryCovered(r, incomplete) {
			t.Errorf("accepted missing coverage at %s", stage)
		}
	}
}
