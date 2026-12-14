package proof

import (
	"errors"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

func TestProofStageInterfaces(t *testing.T) {
	zero := uint32(0)
	s := ActivationSpec{Actor: "session", Authority: "pin", Change: "A", Candidate: "tip", Task: "T", Slot: &zero,
		Delivery: []DeliveryMember{{Change: "B", Candidate: "other"}}}
	key := func(spec ActivationSpec) StageKey {
		t.Helper()
		a, err := FreezeActivation(spec)
		if err != nil {
			t.Fatal(err)
		}
		return StageKey{Activation: a, Stage: "green", Gate: "check"}
	}
	base := key(s)
	original := base.Key()
	for _, change := range []func(*ActivationSpec){
		func(v *ActivationSpec) { v.Actor += "2" },
		func(v *ActivationSpec) { v.Authority += "2" },
		func(v *ActivationSpec) { v.Original.Version++ },
		func(v *ActivationSpec) { v.Effective.Plan++ },
		func(v *ActivationSpec) { v.Authorized.Version++ },
		func(v *ActivationSpec) { v.Change += "2" },
		func(v *ActivationSpec) { v.Task += "2" },
		func(v *ActivationSpec) { v.TaskVersion++ },
		func(v *ActivationSpec) { v.Try++ },
		func(v *ActivationSpec) { v.Generation++ },
		func(v *ActivationSpec) { v.AgreementBase = "a" },
		func(v *ActivationSpec) { v.ExecutionBase = "a" },
		func(v *ActivationSpec) { v.TargetRef = "ref" },
		func(v *ActivationSpec) { v.Candidate += "2" },
		func(v *ActivationSpec) { v.Provisional = true },
		func(v *ActivationSpec) { v.ResolutionDigest = "r" },
		func(v *ActivationSpec) { v.InputDigest = "i" },
		func(v *ActivationSpec) { v.PolicyDigest = "p" },
	} {
		variant := s
		change(&variant)
		if key(variant).Key() == original {
			t.Fatalf("identity collapsed %+v", variant)
		}
	}
	zero++
	if key(s).Key() == original {
		t.Fatal("slot collapsed")
	}
	zero--
	s.Delivery[0].Candidate = "new"
	if key(s).Key() == original || base.Key() != original {
		t.Fatal("vector was not frozen")
	}
	next := base
	next.Stage = "release"
	if next.Key() == original {
		t.Fatal("stage collapsed")
	}
	s.Slot = nil
	if _, err := FreezeActivation(s); !errors.Is(err, ErrInvalid) {
		t.Fatal("missing slot accepted")
	}
	s.Task, s.Node = "", "integrate"
	first := key(s)
	s.Attempt++
	second := key(s)
	s.Round++
	if first == second || key(s) == second {
		t.Fatal("node identity collapsed")
	}
	t.Run("absent", absentStages)
	t.Run("progress", func(t *testing.T) { checkStageProgress(t, base) })
	t.Run("policy", stagePolicy)
}

func absentStages(t *testing.T) {
	var svc StageService = UnavailableStages{}
	ctx := t.Context()
	var auth RunAuthority
	key, prepare := svc.PrepareStage(ctx, auth, ActivationSpec{}, StageBinding{})
	_, discover := svc.DiscoverStage(ctx, auth, key, InputRequest{})
	_, materialize := svc.Materialize(ctx, auth, key, "", ResolvedInputs{})
	_, decide := svc.DecideStage(ctx, auth, key, Judgment{})
	_, schedule := svc.ScheduleStage(ctx, auth, key, nil)
	p, revalidate := svc.RevalidateStage(ctx, auth, StageProgress{}, key)
	rows, inspect := svc.InspectDelivery(ctx, auth, key.Activation)
	for _, err := range []error{prepare, discover, materialize, decide, schedule, revalidate, inspect,
		svc.CompleteStage(ctx, auth, p), svc.InvalidateStage(ctx, auth, key.Activation, "")} {
		if !errors.Is(err, ErrUnavailable) {
			t.Fatalf("absent port: %v", err)
		}
	}
	if p.Resolved() || len(rows) != 0 || key.Key() != "" {
		t.Fatal("absent service granted progress")
	}
}

func checkStageProgress(t *testing.T, key StageKey) {
	t.Helper()
	p := StageProgress{Key: key, Obligation: "tests", Revision: 1, RequestID: "req", ApplicationID: "application"}
	for _, d := range []Disposition{"", Requested, Outstanding, Superseded, Settled, Inapplicable} {
		p.Disposition = d
		if p.Resolved() {
			t.Fatalf("implicit credit for %q", d)
		}
	}
	p.DecisionID = "decision"
	if p.Resolved() {
		t.Fatal("unexplained exemption")
	}
	p.Explanation = "outside this phase"
	if !p.Resolved() {
		t.Fatal("missing explained exemption")
	}
	p.Disposition = Settled
	p.VerdictID = "review"
	p.Verdicts = &v1.ProofRecord_Verdicts{Execution: &v1.ProofRecord_Verdict{Outcome: v1.ProofRecord_OUTCOME_FAILED}}
	if p.Resolved() {
		t.Fatal("execution without assertion")
	}
	p.Verdicts.Assertion = &v1.ProofRecord_Verdict{Outcome: v1.ProofRecord_OUTCOME_SUCCEEDED}
	if !p.Resolved() {
		t.Fatal("missing settlement")
	}
}

func stagePolicy(t *testing.T) {
	const binding = `
[[bindings]]
gate="checks"
stage="release"
[bindings.scope]
phases=["published"]
after_release=true
`
	p, err := ParseStagePolicy([]byte("version=1" + binding))
	if err != nil || len(p.Bindings) != 1 || !p.Bindings[0].Scope.AfterRelease {
		t.Fatal(p, err)
	}
	if _, err := ParseStagePolicy([]byte("version=2" + binding)); !errors.Is(err, ErrUnsupportedVersion) {
		t.Fatal(err)
	}
}
