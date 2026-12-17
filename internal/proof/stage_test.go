package proof

import (
	"crypto/sha256"
	"errors"
	"fmt"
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

func TestReviewedReaderExclusion(t *testing.T) {
	input := func(name, value string) *v1.ProofRecord_Input {
		return &v1.ProofRecord_Input{
			Name:       name,
			Identity:   value,
			Sha256:     fmt.Sprintf("%x", sha256.Sum256([]byte(value))),
			Provenance: "discovery",
			State:      verified,
		}
	}
	group := []*v1.ProofRecord_Input{input("inventory", "complete")}
	m := &v1.ProofRecord_Manifest{
		Recipe:            "reader",
		Directory:         ".",
		Argv:              []string{"reader"},
		Tree:              "tree",
		DeclarationSha256: group[0].Sha256,
		Coverage:          &v1.ProofRecord_Coverage{Kind: "changed", Basis: "base"},
		SelectionBases: []*v1.ProofRecord_Input{
			input("base", "base"),
			input("candidate", "tip"),
			input("HEAD", "tip"),
			input("lint", "not applicable"),
		},
		Environment:  group,
		External:     group,
		Dependencies: group,
		Sources:      group,
		Config:       group,
		Toolchain:    group,
	}
	c := &v1.ProofRecord_Consumer{
		Scope:      &v1.ProofRecord_Scope{Base: "base", Candidate: "tip", Change: "change", Repository: "repo"},
		Phase:      "changed",
		Obligation: "lint",
	}
	key, err := FreezeActivation(
		ActivationSpec{
			Actor:             "session",
			Authority:         "pin",
			Change:            "change",
			Repository:        "repo",
			Candidate:         "tip",
			AgreementBase:     "base",
			Node:              "release",
			DeclarationDigest: m.DeclarationSha256,
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	sel := &v1.ProofRecord_Selection{ManifestIds: []string{"measurement"}, ObligationIds: []string{"o"}}
	choice := &v1.ProofRecord_Disposition{
		Action:       string(Inapplicable),
		State:        v1.ProofRecord_OUTCOME_NOT_APPLICABLE,
		ObligationId: "o",
		Reason:       "unchanged reader",
	}
	x := &ReaderExclusion{
		Member:   "lint",
		Manifest: &Record{Id: "measurement", Payload: &v1.ProofRecord_Manifest_{Manifest: m}},
		Request: &Record{
			Id: "request",
			Payload: &v1.ProofRecord_Request_{
				Request: &v1.ProofRecord_Request{
					Receiver:  c,
					Operation: &v1.ProofRecord_Request_Selection{Selection: sel},
				},
			},
		},
		Decision: &Record{
			Id:     "decision",
			Reason: choice.Reason,
			Payload: &v1.ProofRecord_Decision_{
				Decision: &v1.ProofRecord_Decision{
					RequestRecordId: "request",
					Operation: &v1.ProofRecord_Decision_Selection{
						Selection: &v1.ProofRecord_SelectionDecision{
							Dispositions: []*v1.ProofRecord_Disposition{choice},
						},
					},
				},
			},
		},
	}
	p := StageProgress{
		Key:         StageKey{Activation: key, Stage: "release"},
		Obligation:  "lint",
		Revision:    1,
		Disposition: Inapplicable,
		Explanation: choice.Reason,
		RequestID:   "request",
		DecisionID:  "decision",
		Exclusion:   x,
	}
	scope := Scope{Required: true, Phases: []string{"changed"}}
	check := func(want bool) {
		t.Helper()
		m.Digest, err = ManifestDigest(m)
		if err != nil || p.AllowsExclusion(scope) != want {
			t.Fatalf("want %v, err %v", want, err)
		}
	}
	check(true)
	moved, err := FreezeActivation(ActivationSpec{
		Actor: "session", Authority: "pin", Change: "change", Repository: "repo", Candidate: "tip",
		AgreementBase: "base", ExecutionBase: "advanced", Node: "release", DeclarationDigest: m.DeclarationSha256,
	})
	if err != nil {
		t.Fatal(err)
	}
	p.Key.Activation = moved
	check(false)
	m.Coverage.Basis = "advanced"
	check(false)
	m.SelectionBases[0] = input("base", "advanced")
	check(true)
	c.Scope.Base = "advanced"
	check(false)
	c.Scope.Base = "base"
	scope.Always = true
	check(false)
	scope.Always = false
	scope.Fresh = true
	check(false)
	scope.Fresh = false
	c.Scope.Candidate = "other"
	check(false)
	c.Scope.Candidate = "tip"
	m.Coverage.Members = []string{"lint"}
	check(false)
	m.Coverage.Members = nil
	sel.ManifestIds = []string{"other"}
	check(false)
	sel.ManifestIds = []string{"measurement"}
	m.SelectionBases = m.SelectionBases[:3]
	check(false)
}

func TestFrozenActivationKey(t *testing.T) {
	a, err := FreezeActivation(ActivationSpec{Actor: "a", Authority: "pin", Change: "A", Candidate: "tip", Node: "n"})
	if err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf("activation-v1-%x", sha256.Sum256([]byte(a.Identity())))
	if a.Key() != want || (Activation{}).Key() != "" {
		t.Fatal("activation identity changed")
	}
	if n := testing.AllocsPerRun(10, func() {
		if a.Key() != want {
			t.Fatal("unstable key")
		}
	}); n != 0 {
		t.Fatalf("reading frozen key allocated %v times", n)
	}
}
