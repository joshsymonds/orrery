package interpret

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/evidence"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

// passClean passes the world once and fails the test when the pass logs anything.
func (w conflictWorld) passClean() {
	w.t.Helper()
	if logged := w.pass(); logged != "" {
		w.t.Fatalf("pass logged: %s", logged)
	}
}

// The release ledger also tracks the owner's amendment. Its baseline starts without a verdict.
type releaseAmendmentLedger struct {
	*releaseLedger
	baseline enginehost.TaskProofRequest
	key      proof.StageKey
}

func (l *releaseAmendmentLedger) ResolveTaskProof(
	_ context.Context, req enginehost.TaskProofRequest,
) (*enginehost.TaskProofPlan, error) {
	if !reflect.DeepEqual(req, l.baseline) {
		return nil, proof.ErrStale
	}
	return &enginehost.TaskProofPlan{
		Spec:        proof.ActivationSpec{Actor: "director", Authority: "reviewed", DeclarationDigest: l.declaration},
		Binding:     proof.StageBinding{Stage: enginehost.TaskBaseline},
		Obligations: []string{"regression"},
	}, nil
}

func (l *releaseAmendmentLedger) PrepareStage(
	ctx context.Context, auth proof.RunAuthority, spec proof.ActivationSpec, binding proof.StageBinding,
) (proof.StageKey, error) {
	key, err := l.releaseLedger.PrepareStage(ctx, auth, spec, binding)
	if key.Stage == enginehost.TaskBaseline {
		l.key = key
	}
	return key, err
}

// A release sent back to planning waits on the amendment. Once the failed baseline is reviewed,
// the running release and its plan must let R1 change and capture green at the integrated tip.
func TestAmendmentAppliesWhileTheReleaseReplans(t *testing.T) {
	t.Parallel()
	w := newReplanWorld(t, nodeRequirements()...)
	w.pass()
	w.block("candidate")
	w.requireReplanned(w.report("candidate"))

	item := amendedTestItem("cmd/quiet_test.go")
	amended := amendR1(t, w.s, item)
	ledger := &releaseAmendmentLedger{releaseLedger: w.ledger, baseline: enginehost.TaskProofRequest{
		Change: runEpic, Requirement: "R1", Amendment: amended.Seq, Amender: store.AmenderOwner,
		Base: amended.Base, Candidate: amended.Base, Run: amended.RedRun, Stage: enginehost.TaskBaseline, Item: item,
	}}
	w.runner.proofStages = enginehost.NewProofStages(ledger)
	w.passClean()
	want := []evidenceCall{{
		id: amended.RedRun, epic: runEpic, item: "R1", revision: amended.Base, phase: evidence.PhaseRed, spec: item,
	}}
	if got := w.fakes.evidence.calls; !reflect.DeepEqual(got, want) {
		t.Fatalf("evidence calls = %+v, want %+v", got, want)
	}
	judge(t, w.s, amended.RedRun, 1, evidence.VerdictFails)
	if err := w.runner.passAmendment(t.Context(), w.flowOf(runEpic).Epic, amended); !errors.Is(err, proof.ErrMissingProgress) {
		t.Fatalf("failed red without baseline assessment = %v, want missing proof", err)
	}
	if stored := firstAmendment(t, w.s); stored.State != store.AmendmentChecking ||
		!reflect.DeepEqual(r1Item(t, w.s), amended.Prior) {
		t.Fatalf("amendment without baseline proof = %+v, want checking with R1 unchanged", stored)
	}

	ledger.rows = append(ledger.rows, proof.StageProgress{
		Key: ledger.key, Obligation: "regression", Revision: 1, Disposition: proof.Settled,
		RequestID: "request", ApplicationID: "application", VerdictID: "review",
		Verdicts: &v1.ProofRecord_Verdicts{
			Receiver: &v1.ProofRecord_Consumer{
				Scope:      &v1.ProofRecord_Scope{Change: runEpic, Candidate: amended.Base},
				Obligation: "regression", Requirement: "R1", Phase: evidence.PhaseRed,
			},
			Execution: &v1.ProofRecord_Verdict{Outcome: v1.ProofRecord_OUTCOME_FAILED},
			Assertion: &v1.ProofRecord_Verdict{Outcome: v1.ProofRecord_OUTCOME_SUCCEEDED},
		},
	})
	w.passClean()

	if stored := firstAmendment(t, w.s); stored.State != store.AmendmentCapturing || stored.StoredBase != w.tip {
		t.Errorf("amendment while the release replans = %s at %q, want its item applied and capturing at the "+
			"stored base %s", stored.State, stored.StoredBase, w.tip)
	}
	if got := r1Item(t, w.s); !reflect.DeepEqual(got, item) {
		t.Errorf("R1 item = %+v, want the new item %+v", got, item)
	}
	if run := runAt(t, w.s, releaseNodePath); run.State != store.NodeRunning {
		t.Errorf("release run = %+v, want it still running under its replan", run)
	}
	if plan := runAt(t, w.s, replanPlanPath); plan.State != store.NodeRunning {
		t.Errorf("replan plan = %+v, want it running", plan)
	}
}
