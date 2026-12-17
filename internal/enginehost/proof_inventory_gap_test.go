package enginehost

import (
	"errors"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
)

// A new, unattached merge knows that it cannot discharge this required
// reader before admitting any of the otherwise runnable members.
func TestMergeInventoryGap(t *testing.T) {
	t.Parallel()
	const member = "script-reader"
	f := newRetireFixture(t, member)
	auth := retireAuth(takeMainStage)
	in := &f.work.Source.Inputs
	in.Actual.Coverage.Gaps = []string{"uncovered path: scripts/example"}
	seal(t, in.Actual)
	m := StageMember{
		Set: f.work.Source,
		Expectation: &proof.Record{
			Payload: &v1.ProofRecord_Expectation_{Expectation: &v1.ProofRecord_Expectation{Member: member}},
		},
		Obligation: &proof.Record{
			Payload: &v1.ProofRecord_Obligation_{Obligation: &v1.ProofRecord_Obligation{Required: true}},
		},
	}
	inv := StageInventory{Members: []StageMember{m}}
	d := ProofStageDriver{Runs: retireHost(f, f, f)}
	err := d.driveInventory(t.Context(), auth, auth.Access.Stage, proof.ActivationSpec{}, inv, nil)
	if gap, ok := errors.AsType[*UnstartableMergeError](err); !ok || gap.Member != member || f.launches != 0 {
		t.Fatalf("want early refusal before execution, got %v, launches %d", err, f.launches)
	}
}

func TestMergeGapDoesNotRefuseMeasuredWork(t *testing.T) {
	t.Parallel()
	const member = "script-reader"
	work := unstartableWork(t, member)
	m, c := work.Source.Inputs.Actual, work.Source.Inputs.Receiver
	key := retireAuth(takeMainStage).Access.Stage
	if !key.ExcludesReader(m, c, member) || key.BlockedReader(m, c, member) != nil {
		t.Fatal("valid reader exclusion refused")
	}
	m.Coverage.Gaps = []string{"uncovered path: scripts/example"}
	seal(t, m)
	if key.BlockedReader(m, c, "other-member") != nil || key.BlockedReader(m, c, "unknown") != nil {
		t.Fatal("inferred exclusion without a measured non-reader")
	}
	if retireAuth(TaskGate).Access.Stage.BlockedReader(m, c, member) != nil {
		t.Fatal("writer was treated as a merge")
	}
	m.Tree = "tampered"
	if key.BlockedReader(m, c, member) != nil {
		t.Fatal("trusted a corrupt manifest")
	}
}
