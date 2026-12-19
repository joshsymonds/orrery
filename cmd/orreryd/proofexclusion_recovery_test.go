package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/enginehost"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
)

// exclusionGap is the uncertainty an inventory carries when discovery ruled out every member.
const exclusionGap = "incomplete tree or coverage"

// exclusionPlacement stands in for the external edges only: the project inventory
// (Resolve) and the verifier model (Decide). Everything else is the production path.
type exclusionPlacement struct {
	*productionStages
	pin *proof.Pin
	// unknown is set when the inventory carries the uncertainty that makes a reader's exclusion measured.
	unknown bool
	// verdict answers a focused reassessment: "inapplicable" is clean, "uncertain" keeps a doubt.
	verdict string
	// judged counts the selections the model was asked to decide.
	judged int
}

func (f *exclusionPlacement) memberName(consumer *v1.ProofRecord_Consumer) (string, bool) {
	for _, ob := range f.pin.Effective.Obligations {
		if ob.ID != consumer.GetObligation() {
			continue
		}
		for _, w := range ob.Witnesses {
			if w.ID == consumer.GetExpectation() {
				return w.Member, true
			}
		}
	}
	return "", false
}

func (f *exclusionPlacement) DiscoverStage(
	ctx context.Context,
	a proof.RunAuthority,
	_ proof.StageKey,
	in proof.InputRequest,
) (proof.ResolvedInputs, error) {
	return f.Resolve(ctx, a, in)
}

// Resolve returns the sealed inventory of a reader the manifest excludes: no members,
// the candidate and base identities, and the reader itself marked not applicable.
func (f *exclusionPlacement) Resolve(
	_ context.Context,
	_ proof.RunAuthority,
	in proof.InputRequest,
) (proof.ResolvedInputs, error) {
	member, ok := f.memberName(in.Receiver)
	if !ok {
		return proof.ResolvedInputs{}, proof.ErrInvalid
	}
	m := proto.CloneOf(in.Requested)
	m.Tree = "controlled-tree"
	m.Coverage.Gaps = []string{exclusionGap}
	base, candidate := in.Receiver.GetScope().GetBase(), in.Receiver.GetScope().GetCandidate()
	m.SelectionBases = []*v1.ProofRecord_Input{
		exclusionInput("base", base),
		exclusionInput("HEAD", candidate),
		exclusionInput("candidate", candidate),
		exclusionInput(member, "not applicable"),
	}
	// Every other input group must be verified too, or the manifest is missing inputs.
	verified := []*v1.ProofRecord_Input{
		exclusionInput("base", base),
		exclusionInput("candidate", candidate),
		exclusionInput("devenv", candidate),
	}
	m.Environment, m.Config, m.External, m.Toolchain, m.Sources, m.Dependencies = verified, verified, verified, verified, verified, verified
	digest, err := proof.ManifestDigest(m)
	if err != nil {
		return proof.ResolvedInputs{}, err
	}
	m.Digest = digest
	resolved := proof.ResolvedInputs{InputRequest: proof.InputRequest{Receiver: in.Receiver, Requested: m}, Actual: m}
	if f.unknown {
		resolved.Unknowns = []string{exclusionGap}
	}
	return resolved, nil
}

func exclusionInput(name, identity string) *v1.ProofRecord_Input {
	sum := sha256.Sum256([]byte(identity))
	return &v1.ProofRecord_Input{
		Name:       name,
		Identity:   identity,
		Sha256:     fmt.Sprintf("%x", sum),
		Provenance: "reader exclusion",
		State:      v1.ProofRecord_OUTCOME_SUCCEEDED,
	}
}

// Decide runs the first selection and answers a focused reassessment with the verdict.
func (f *exclusionPlacement) Decide(_ context.Context, j proof.Judgment) (*proof.Record, error) {
	sel := j.Request.GetRequest().GetSelection()
	if sel == nil || len(sel.GetObligationIds()) != 1 {
		return nil, proof.ErrUnavailable
	}
	f.judged++
	action, reason := "run", "measured reader must run"
	var doubts []string
	if strings.Contains(j.Request.Reason, "Focused reassessment") {
		action, reason = string(proof.Inapplicable), "measured manifest excludes the reader"
		if f.verdict == "uncertain" {
			doubts = []string{exclusionGap}
		}
	}
	answer := proto.CloneOf(j.Request)
	answer.Reason = reason
	answer.Payload = &v1.ProofRecord_Decision_{
		Decision: &v1.ProofRecord_Decision{
			RequestRecordId: j.Request.Id,
			Operation: &v1.ProofRecord_Decision_Selection{
				Selection: &v1.ProofRecord_SelectionDecision{
					Dispositions: []*v1.ProofRecord_Disposition{{
						ObligationId:  sel.ObligationIds[0],
						Action:        action,
						Reason:        reason,
						Uncertainties: doubts,
					}},
				},
			},
		},
	}
	return answer, nil
}

// exclusionScheduler records offers and never launches work: no worker runs here.
type exclusionScheduler struct{ offered int }

func (s *exclusionScheduler) Offer(context.Context, proof.RunAuthority, []proof.MemberSet) ([]proof.RunWork, error) {
	s.offered++
	return nil, nil
}

func (*exclusionScheduler) Detach(context.Context, proof.RunAuthority, proof.Fence, *v1.ProofRecord_Consumer) error {
	return proof.ErrUnavailable
}

func (*exclusionScheduler) Resume(context.Context, proof.RunAuthority) error {
	return proof.ErrUnavailable
}

// exclusionStage is one release stage of a real store, with the production driver.
type exclusionStage struct {
	p         *productionStages
	pin       *proof.Pin
	a         proof.RunAuthority
	spec      proof.ActivationSpec
	binding   proof.StageBinding
	key       proof.StageKey
	placement *exclusionPlacement
	sched     *exclusionScheduler
	driver    enginehost.ProofStageDriver
}

func newExclusionStage(t *testing.T) *exclusionStage {
	t.Helper()
	ctx := t.Context()
	p, pin, stages, policy := productionFixture(t)
	row := activationChange(t, p, pin, stages)
	req := selectProductionHead(t, p, row, row.Base, row.Base, row.StoredBase)
	plan, err := p.ResolveRelease(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	var binding proof.StageBinding
	for _, b := range policy.Bindings {
		if b.Stage == "release" {
			binding = b
		}
	}
	a := plan.Authority
	key, err := p.PrepareStage(ctx, a, plan.Spec, binding)
	if err != nil {
		t.Fatal(err)
	}
	a.Access.Stage = key
	placement := &exclusionPlacement{productionStages: p, pin: pin, verdict: "inapplicable"}
	sched := &exclusionScheduler{}
	runs := enginehost.NewProofCoordinator(p.st, p.host.captures, p.check, placement, placement)
	return &exclusionStage{
		p:         p,
		pin:       pin,
		a:         a,
		spec:      plan.Spec,
		binding:   binding,
		key:       key,
		placement: placement,
		sched:     sched,
		driver:    enginehost.ProofStageDriver{StageService: placement, Runs: runs, Scheduler: sched},
	}
}

// pass runs the release binding's inventory once, as production does, for the due obligation.
func (s *exclusionStage) pass(ctx context.Context) error {
	return s.driver.RunBinding(ctx, s.a, s.spec, s.binding, *s.pin, "", []string{"whole-lint"}, nil)
}

// selectionID is the saved run selection for the reader, as the production driver names it.
func (s *exclusionStage) selectionID() string {
	return s.key.Key() + "/whole-lint/execute/select"
}

func (s *exclusionStage) obligationScope(t *testing.T) proof.Scope {
	t.Helper()
	for _, ob := range s.pin.Effective.Obligations {
		if ob.ID == "whole-lint" {
			return ob.Scope
		}
	}
	t.Fatal("whole-lint obligation missing from the pinned declaration")
	return proof.Scope{}
}

// TestRecoveredExclusionDecisionPassesStoreValidation drives a run saved before the reader was
// known to be excluded through the production rejudgement, into the real store's
// graph validation, CompleteStage and inspection.
func TestRecoveredExclusionDecisionPassesStoreValidation(t *testing.T) {
	ctx := t.Context()
	s := newExclusionStage(t)

	// The earlier build saw no uncertainty, so the reader ran and its selection was saved.
	if err := s.pass(ctx); err != nil {
		t.Fatalf("earlier run pass: %v", err)
	}
	if s.sched.offered != 1 {
		t.Fatalf("earlier pass offered %d runs, want 1", s.sched.offered)
	}
	prior, err := s.p.st.ProofDelivery(ctx, s.a, s.spec.Change, s.selectionID())
	if err != nil || prior == nil || prior.GetResult().GetSelection().GetDispositions()[0].GetAction() != "run" {
		t.Fatalf("earlier run selection not saved: %v %v", prior, err)
	}
	if s.placement.judged != 0 {
		t.Fatalf("first mandatory measurement needed %d model selections, want none", s.placement.judged)
	}
	priorBefore := proto.CloneOf(prior)

	// The same reader is now measured as excluded. The saved run is rejudged, not restored.
	s.placement.unknown = true
	if err = s.pass(ctx); err != nil {
		t.Fatalf("rejudgement did not settle: %v", err)
	}
	if s.sched.offered != 1 {
		t.Fatalf("excluded reader offered again: %d offers", s.sched.offered)
	}
	// Only the focused reassessment needs judgment.
	if s.placement.judged != 1 {
		t.Fatalf("judged %d selections, want one focused reassessment", s.placement.judged)
	}

	rows, err := s.p.InspectDelivery(ctx, s.a, s.key.Activation)
	if err != nil {
		t.Fatalf("inspect: %v", err)
	}
	var progress *proof.StageProgress
	for i := range rows {
		if rows[i].Obligation == "whole-lint" {
			progress = &rows[i]
		}
	}
	if progress == nil || progress.Disposition != proof.Inapplicable || progress.Exclusion == nil {
		t.Fatalf("inspection lacks the exclusion: %+v", progress)
	}
	if progress.RequestID != s.selectionID()+"/exclusion" ||
		progress.DecisionID != s.selectionID()+"/exclusion/decision" {
		t.Fatalf("exclusion linked to %q and %q", progress.RequestID, progress.DecisionID)
	}
	ex := progress.Exclusion
	if !progress.Key.Activation.ExcludesReader(
		ex.Manifest.GetManifest(),
		ex.Request.GetRequest().GetReceiver(),
		ex.Member,
	) {
		t.Fatal("inspected exclusion does not exclude the reader")
	}
	if !progress.AllowsExclusion(s.obligationScope(t), s.binding.Scope) {
		t.Fatal("inspected exclusion is not allowed for the binding")
	}

	after, err := s.p.st.ProofDelivery(ctx, s.a, s.spec.Change, s.selectionID())
	if err != nil || !proto.Equal(after, priorBefore) {
		t.Fatalf("prior run selection changed: %v", err)
	}
	fresh, err := s.p.st.ProofDelivery(ctx, s.a, s.spec.Change, s.selectionID()+"/exclusion")
	if err != nil || fresh == nil || fresh.Id != s.selectionID()+"/exclusion/decision/result" ||
		fresh.RequestId != s.selectionID()+"/exclusion" || len(fresh.SupersedesIds) != 0 {
		t.Fatalf("recovered decision not linked to its own request: %v %v", fresh, err)
	}
}

// An exclusion the verifier leaves uncertain is refused: nothing is filed or credited,
// and the store refuses to complete the stage for it.
func TestUnresolvedRecoveredExclusionIsRefused(t *testing.T) {
	ctx := t.Context()
	s := newExclusionStage(t)
	if err := s.pass(ctx); err != nil {
		t.Fatalf("earlier run pass: %v", err)
	}
	prior, err := s.p.st.ProofDelivery(ctx, s.a, s.spec.Change, s.selectionID())
	if err != nil || prior == nil {
		t.Fatalf("earlier run selection not saved: %v", err)
	}
	if s.placement.judged != 0 {
		t.Fatalf("first mandatory measurement needed %d model selections, want none", s.placement.judged)
	}
	priorBefore := proto.CloneOf(prior)

	s.placement.unknown = true
	s.placement.verdict = "uncertain"
	if err = s.pass(ctx); !errors.Is(err, proof.ErrOutstanding) {
		t.Fatalf("unresolved exclusion not surfaced as outstanding: %v", err)
	}
	if s.sched.offered != 1 {
		t.Fatalf("unresolved exclusion offered a run: %d offers", s.sched.offered)
	}
	// The focused reassessment and its follow-up both require judgment.
	if s.placement.judged != 2 {
		t.Fatalf("judged %d selections, want two focused reassessments", s.placement.judged)
	}
	if filed, _ := s.p.st.ProofDelivery(ctx, s.a, s.spec.Change, s.selectionID()+"/exclusion"); filed != nil {
		t.Fatalf("unresolved exclusion filed: %v", filed)
	}

	progress := proof.StageProgress{
		Key:         s.key,
		Obligation:  "whole-lint",
		Revision:    1,
		Disposition: proof.Inapplicable,
		Explanation: "measured manifest excludes the reader",
		RequestID:   s.selectionID() + "/exclusion",
		DecisionID:  s.selectionID() + "/exclusion/decision",
	}
	if err = s.p.CompleteStage(ctx, s.a, progress); !errors.Is(err, proof.ErrStale) {
		t.Fatalf("store completed an exclusion with no filed decision: %v", err)
	}
	rows, err := s.p.InspectDelivery(ctx, s.a, s.key.Activation)
	if err != nil {
		t.Fatalf("inspect: %v", err)
	}
	for _, row := range rows {
		if row.Obligation == "whole-lint" && row.Disposition == proof.Inapplicable {
			t.Fatalf("unresolved exclusion inspected as inapplicable: %+v", row)
		}
	}
	after, err := s.p.st.ProofDelivery(ctx, s.a, s.spec.Change, s.selectionID())
	if err != nil || !proto.Equal(after, priorBefore) {
		t.Fatalf("prior run selection changed: %v", err)
	}
}
