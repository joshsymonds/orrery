package enginehost

import (
	"context"
	"strings"
	"testing"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

type writerPolicyService struct{ proof.UnavailableStages }

func (writerPolicyService) CheckStagePolicy(_ context.Context, p proof.StagePolicy) error {
	if len(p.Bindings) != 1 || p.Bindings[0].Stage != TaskGate {
		return proof.ErrInvalid
	}
	return nil
}

func TestUpgradeProofAfterTakeMain(t *testing.T) {
	ctx := t.Context()
	f := newDeliveryFixture(t, false)
	change := f.proposal.Proposed.Changes[0]
	begin := f.plan(t)
	if _, err := f.owner.Decide(ctx, connect.NewRequest(begin)); err != nil {
		t.Fatal(err)
	}
	if record := f.prepare(t); record.State != "active" {
		t.Fatal(record.Judgment)
	}
	st := f.store
	old, err := st.Epic(ctx, change.Id)
	if err != nil {
		t.Fatal(err)
	}
	service := &epicService{epics: st, delivery: st, stages: writerPolicyService{}}
	upgrade := func(base string) error {
		_, e := service.UpgradeProofEpic(
			ctx,
			connect.NewRequest(
				&v1.UpgradeProofEpicRequest{Id: change.Id, Base: base, Reason: "use reviewed writer policy"},
			),
		)
		return e
	}
	if upgrade(old.Base) == nil {
		t.Fatal("missing policy accepted")
	}
	base := stepGitTestCommit(
		t,
		old.Repository,
		map[string]string{
			proof.DeclarationPath: projectProof,
			proof.StagePolicyPath: strings.Replace(
				archiveStages,
				`stage="task"`,
				"stage=\"task-gate\"\ngate=\"check\"",
				1,
			),
		},
	)
	merge := stepGitTestCommit(t, old.Repository, map[string]string{"candidate": "work"})
	if err = st.TakeMain(ctx, old.ID, "bring in policy", store.Maker{By: store.MakerOwner}, fixedClock()); err != nil {
		t.Fatal(err)
	}
	node := store.NodeRun{
		Path: store.TakeMainPath(1),
		ID:   "upgrade-take",
		Node: store.TakeMainKind,
		Kind: store.TakeMainKind,
	}
	if err = st.StartNodes(ctx, old.ID, []store.NodeRun{node}, nil, fixedClock()); err != nil {
		t.Fatal(err)
	}
	if err = st.EndTakeMain(
		ctx,
		old.ID,
		store.TakeMainEnd{Path: node.Path, Outcome: "passed", From: old.StoredBase, Merge: merge, Origin: base},
		fixedClock(),
	); err != nil {
		t.Fatal(err)
	}
	if upgrade(old.Base) == nil || upgrade(merge) == nil {
		t.Fatal("wrong origin accepted")
	}
	stepGitTestWrite(t, old.Repository, proof.StagePolicyPath, "invalid checkout")
	if err = upgrade(base); err != nil {
		t.Fatal(err)
	}
	got, err := st.Epic(ctx, old.ID)
	if err != nil || got.WriterUpgrade == nil || got.WriterUpgrade.AgreementBase != old.Base ||
		got.ProofPin.Base != base ||
		got.StoredBase != merge ||
		got.ProofStages != nil {
		t.Fatalf("wrong authority after merge %v %v", got.WriterUpgrade, err)
	}
}
