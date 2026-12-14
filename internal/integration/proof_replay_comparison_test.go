//go:build proofreplay

package integration_test

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/enginehost"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
)

type replayJudge struct{ t *testing.T }

func (j replayJudge) Review(_ context.Context, in proof.ReviewInput) (*proof.ReviewReturn, error) {
	w := in.Witness
	req := in.Request.GetRequest()
	j.t.Logf(
		"judge input %s %s tests=%v output=%s report=%q",
		w.Instructions,
		w.Expected,
		w.Claim.Tests,
		w.Output.Sha256,
		w.Report,
	)
	state := in.Assertions[0].Observations[0].Observation.GetObservation().Members[0].State
	// Deliberately overclaim a green process with a missing test. The
	// production reviewer must refuse the proposal before it can earn credit.
	if state == traceMissing {
		state = traceOK
	}
	v := &v1.ProofRecord_Verdict{
		Outcome:        state,
		Reason:         "scripted command disposition",
		Members:        []string{"accepted-claim"},
		ExpectationIds: req.GetReview().ExpectationIds,
		ObservationIds: req.GetReview().ObservationIds,
	}
	quote := strings.TrimSpace(w.Report)
	if len(w.Claim.Tests) > 0 {
		quote = "--- PASS: " + w.Claim.Tests[0]
	}
	return &proof.ReviewReturn{
		Finding:  &proof.Finding{Relevant: true, Unweakened: true, Observed: quote},
		Verdicts: []*v1.ProofRecord_Verdicts{{Receiver: req.Receiver, Execution: v, Assertion: proto.CloneOf(v)}},
	}, nil
}

func reviewBatch(
	t *testing.T,
	c CutoverCase,
	req proof.RecipeRequest,
	m *v1.ProofRecord_Member,
	a replayAttempt,
	p reducedCommand,
	o *CutoverObservation,
) int {
	t.Helper()
	var output *v1.ProofRecord_Output
	for _, out := range m.Outputs {
		if out.Kind == "stdout" {
			output = out
		}
	}
	if output == nil || output.Run != req.AttemptID || !filepath.IsLocal(output.Name) {
		t.Fatal("unlinked output")
	}
	data := traceFile(t, filepath.Join(req.Artifacts, output.Name))
	if string(data) != a.Output || traceHash(data) != output.Sha256 {
		t.Fatal("external log mismatch")
	}
	if (a.ExitCode != 0) != (m.State == v1.ProofRecord_OUTCOME_FAILED) {
		t.Fatal("exit mismatch", m.State, a.ExitCode)
	}
	names := p.tests
	if len(names) == 0 {
		names = []string{p.work}
	}
	for _, name := range names {
		for _, delivery := range c.Delivery {
			state := judgeMember(t, req, m, a, data, output, delivery, name, p.work)
			switch state {
			case traceOK:
				addReplayVerdicts(o, []string{name})
			case v1.ProofRecord_OUTCOME_FAILED:
				addReplayVerdicts(o, []string{"!" + name})
			case traceMissing:
				o.Uncovered = append(o.Uncovered, name)
			default:
				t.Fatal("no verdict", state)
			}
			t.Logf("enforced receiver=%s member=%s decision=%s run=%s", delivery.Change, name, state, a.RunID)
		}
	}
	return len(names) * len(c.Delivery)
}

func judgeMember(
	t *testing.T,
	req proof.RecipeRequest,
	m *v1.ProofRecord_Member,
	a replayAttempt,
	data []byte,
	output *v1.ProofRecord_Output,
	d proof.DeliveryMember,
	name, work string,
) v1.ProofRecord_Outcome {
	t.Helper()
	scope := &v1.ProofRecord_Scope{Change: d.Change, Repository: d.Repository, Base: d.Base, Candidate: d.Candidate}
	receiver := &v1.ProofRecord_Consumer{
		Scope:       scope,
		ConsumerId:  d.Change + "/" + name,
		Slot:        proto.Uint32(0),
		Requirement: "R8",
		Phase:       "green",
		Obligation:  name,
		Expectation: name,
	}
	claim := &proof.ClaimExpectation{
		Receiver:   receiver,
		ItemDigest: traceHash([]byte(a.Command + name)),
		Conclusion: name,
		Assertion:  name,
	}
	if work == "test" {
		claim.Tests = []string{name}
	}
	spec := proof.ActivationSpec{
		Claim:          claim,
		ClaimBasis:     proof.Direct,
		ExecutionBase:  d.Candidate,
		Candidate:      d.Candidate,
		Solution:       d.Candidate,
		EvidenceDigest: claim.ItemDigest,
		TaskStage:      "task-candidate",
		Witness:        output.Sha256,
	}
	exp := &proof.Record{
		Id: receiver.ConsumerId + "/expect",
		Payload: &v1.ProofRecord_Expectation_{
			Expectation: &v1.ProofRecord_Expectation{
				Consumer:  receiver,
				Member:    m.Name,
				Witness:   m.Witness,
				Assertion: name,
			},
		},
	}
	var exit int32
	_, err := fmt.Sscan(fmt.Sprint(a.ExitCode), &exit)
	traceCheck(t, err)
	obs := &v1.ProofRecord_Observation{
		Integrity:  traceOK,
		ExitCode:   &exit,
		Members:    []*v1.ProofRecord_Member{m},
		AttemptId:  req.AttemptID,
		ManifestId: req.Manifest.Digest,
	}
	run := proof.WitnessRun{
		CommandExit: &exit,
		Expectation: exp,
		Output:      output,
		Report:      data,
		Current:     true,
		Complete:    true,
	}
	run.Observation = &proof.Record{Id: a.RunID, Payload: &v1.ProofRecord_Observation_{Observation: obs}}
	run.Attempt = &proof.Record{
		Id: req.AttemptID,
		Payload: &v1.ProofRecord_Attempt_{
			Attempt: &v1.ProofRecord_Attempt{Run: req.AttemptID, AttemptId: req.AttemptID},
		},
	}
	run.Manifest = &proof.Record{Id: req.Manifest.Digest, Payload: &v1.ProofRecord_Manifest_{Manifest: req.Manifest}}
	rev := &v1.ProofRecord_Review{ExpectationIds: []string{exp.Id}, ObservationIds: []string{a.RunID}}
	request := &proof.Record{
		Actor: "replay-judge",
		Payload: &v1.ProofRecord_Request_{
			Request: &v1.ProofRecord_Request{
				Receiver:  receiver,
				Operation: &v1.ProofRecord_Request_Review{Review: rev},
			},
		},
	}
	pair, err := run.ReviewCommand(t.Context(), replayJudge{t}, request, spec)
	if m.State == traceMissing {
		if !errors.Is(err, proof.ErrUnavailable) || pair != nil {
			t.Fatal("optimistic missing witness credited", err)
		}
		t.Log("scripted optimistic success rejected", err)
		return traceMissing
	}
	traceCheck(t, err)
	if pair.Assertion.Actor != request.Actor || pair.Execution.Outcome != m.State {
		t.Fatal(pair)
	}
	return pair.Assertion.Outcome
}

// The selection port queues work for the daemon batch. Keep the prior
// observation separate from both the model proposal and the process oracle.
type coreHistory struct {
	source proof.ApplicationSide
	prior  proof.RecordedObservation
	link   string
}

type selectionReplay struct {
	proof.UnavailableRuns
	evidence proof.ApplicationEvidence
	t        *testing.T
	filed    map[string]*proof.Record
	calls    int
}

func (s *selectionReplay) ProofPredecessor(context.Context, string, string) (int64, error) {
	return int64(len(s.filed)), nil
}

func (s *selectionReplay) AppendAuthorizedProofs(
	_ context.Context,
	_ proof.Access,
	in proof.Append,
) (proof.Receipt, error) {
	if s.filed[in.WriteID] != nil || len(in.Records) != 3 {
		return proof.Receipt{}, proof.ErrConflict
	}
	s.filed[in.WriteID] = proto.CloneOf(in.Records[2])
	return proof.Receipt{Sequence: int64(len(s.filed))}, nil
}

func (s *selectionReplay) ProofDelivery(_ context.Context, _ proof.RunAuthority, _, id string) (*proof.Record, error) {
	return s.filed[id], nil
}

func (s *selectionReplay) Offer(
	_ context.Context,
	_ proof.RunAuthority,
	sets []proof.MemberSet,
) ([]proof.RunWork, error) {
	if len(sets) != 1 {
		return nil, proof.ErrInvalid
	}
	return []proof.RunWork{{Source: sets[0]}}, nil
}

func (s *selectionReplay) Check(
	_ context.Context,
	_ proof.RunAuthority,
	actor, id string,
	c *v1.ProofRecord_Consumer,
) error {
	result := s.filed[id]
	if result.GetActor() != actor || result.GetState() != traceOK ||
		!proto.Equal(result.GetResult().GetApplicability().GetReceiver(), c) {
		return proof.ErrForbidden
	}
	return nil
}

func (s *selectionReplay) Apply(
	_ context.Context,
	_ proof.RunAuthority,
	app proof.Application,
) (*proof.Record, proof.Receipt, error) {
	req := app.Request
	in := req.GetRequest()
	s.calls++
	diffs := s.evidence.Differences()
	fields := make([]string, 0, len(diffs))
	for _, diff := range diffs {
		fields = append(fields, diff.Name)
	}
	s.t.Logf("scripted applicability input=%v differences=%v gaps=%v", in.GetApplicability(), fields, s.evidence.Gaps())
	choice := &v1.ProofRecord_ApplicabilityDecision{
		Receiver:      in.Receiver,
		ObservationId: in.GetApplicability().ObservationId,
		Applicable:    traceOK,
		Coverage:      in.GetApplicability().Required,
	}
	d := proto.CloneOf(req)
	d.Reason = "Core test, source, module, imported limit and toolchain unchanged"
	if sourceDigest(s.evidence.Source, "limit/value.go") != sourceDigest(s.evidence.Receiver, "limit/value.go") {
		d.Reason = "Imported limit changed. Run TestCore again."
		choice.Applicable = v1.ProofRecord_OUTCOME_FAILED
		choice.Coverage = &v1.ProofRecord_Coverage{Gaps: []string{d.Reason}}
	}
	s.t.Logf("scripted applicability decision=%v reason=%s", choice, d.Reason)
	d.Payload = &v1.ProofRecord_Decision_{
		Decision: &v1.ProofRecord_Decision{
			RequestRecordId: req.Id,
			Operation:       &v1.ProofRecord_Decision_Applicability{Applicability: choice},
		},
	}
	if err := s.evidence.CheckDecision(req, d); err != nil {
		return nil, proof.Receipt{}, fmt.Errorf("applicability: %w", err)
	}
	result := proto.CloneOf(req)
	result.Id += "/applied"
	result.State = choice.Applicable
	applied := &v1.ProofRecord_Applied{Receiver: choice.Receiver, Coverage: choice.Coverage}
	if choice.Applicable == traceOK {
		applied.ObservationIds = []string{choice.ObservationId}
	} else {
		applied.RemainingObligationIds = []string{s.evidence.Receiver.Obligation.Id}
	}
	result.Payload = &v1.ProofRecord_Result_{
		Result: &v1.ProofRecord_Result{Operation: &v1.ProofRecord_Result_Applicability{Applicability: applied}},
	}
	s.filed[result.Id] = result
	return result, proof.Receipt{Sequence: int64(len(s.filed))}, nil
}

func (s *selectionReplay) Decide(_ context.Context, j proof.Judgment) (*proof.Record, error) {
	s.calls++
	req := j.Request.GetRequest()
	d := proto.CloneOf(j.Request)
	decision := &v1.ProofRecord_Decision{RequestRecordId: d.Id}
	d.Payload = &v1.ProofRecord_Decision_{Decision: decision}
	if rev := req.GetReview(); rev != nil {
		s.t.Logf("receiving review input=%v source=%s", rev, j.Citations[2].Id)
		v := &v1.ProofRecord_Verdict{
			Reason:         "Independent TestCore pass in verified output",
			Outcome:        traceOK,
			ExpectationIds: rev.ExpectationIds,
			ObservationIds: rev.ObservationIds,
			Members:        []string{"accepted-claim"},
		}
		decision.Operation = &v1.ProofRecord_Decision_Review{
			Review: &v1.ProofRecord_Verdicts{Receiver: req.Receiver, Execution: v, Assertion: proto.CloneOf(v)},
		}
	} else {
		sel := req.GetSelection()
		s.t.Logf("selection input=%v receiver=%s prior=%s", sel, req.Receiver.ConsumerId, s.evidence.Observation.Id)
		choice := &v1.ProofRecord_Disposition{
			ObligationId: sel.ObligationIds[0],
			Action:       "reuse",
			Reason:       "Retry independent Core pass",
			Coverage: &v1.ProofRecord_Coverage{
				Basis:   "prior named test",
				Members: []string{s.evidence.Observation.Id},
			},
		}
		decision.Operation = &v1.ProofRecord_Decision_Selection{
			Selection: &v1.ProofRecord_SelectionDecision{Dispositions: []*v1.ProofRecord_Disposition{choice}},
		}
	}
	return d, nil
}

func coreSide(c CutoverCase, req proof.RecipeRequest) proof.ApplicationSide {
	id := c.ID
	scope := &v1.ProofRecord_Scope{
		Change:     c.Delivery[0].Change,
		Repository: c.Delivery[0].Repository,
		Base:       c.Base,
		Candidate:  c.Candidate,
	}
	receiver := &v1.ProofRecord_Consumer{
		ConsumerId:  id,
		Scope:       scope,
		Requirement: "R8",
		Phase:       "green",
		Obligation:  "TestCore",
		Expectation: "TestCore",
		Slot:        proto.Uint32(0),
	}
	exp := &v1.ProofRecord_Expectation{
		Consumer:  receiver,
		Assertion: "TestCore",
		Member:    "accepted-claim",
		Witness:   "accepted-claim",
	}
	ob := &v1.ProofRecord_Obligation{
		Consumer:       receiver,
		Required:       true,
		Recipe:         "claims",
		ExpectationIds: []string{id + "/expect"},
		Claim:          "TestCore",
	}
	return proof.ApplicationSide{
		Manifest:   &proof.Record{Id: req.Manifest.Digest, Payload: &v1.ProofRecord_Manifest_{Manifest: req.Manifest}},
		Obligation: &proof.Record{Id: id + "/core", Payload: &v1.ProofRecord_Obligation_{Obligation: ob}},
		Declaration: &proof.Record{
			Id: req.Pin.SHA256,
			Payload: &v1.ProofRecord_Declaration_{
				Declaration: &v1.ProofRecord_Declaration{Sha256: req.Pin.SHA256, OriginalToml: req.Pin.Original},
			},
		},
		Expectation: &proof.Record{Id: id + "/expect", Payload: &v1.ProofRecord_Expectation_{Expectation: exp}},
	}
}

func (h *coreHistory) save(c CutoverCase, req proof.RecipeRequest, a replayAttempt, m *v1.ProofRecord_Member) {
	h.source = coreSide(c, req)
	attempt := &v1.ProofRecord_Attempt{
		Run:        req.AttemptID,
		AttemptId:  req.AttemptID,
		ManifestId: req.Manifest.Digest,
		Consumers:  []*v1.ProofRecord_Consumer{h.source.Obligation.GetObligation().Consumer},
	}
	obs := &v1.ProofRecord_Observation{
		AttemptId:  req.AttemptID,
		ManifestId: req.Manifest.Digest,
		Members:    []*v1.ProofRecord_Member{m},
		Coverage:   req.Manifest.Coverage,
		Integrity:  m.State,
		ExitCode:   proto.Int32(0),
	}
	h.prior = proof.RecordedObservation{Manifest: h.source.Manifest,
		Attempt:     &proof.Record{Id: req.AttemptID, Payload: &v1.ProofRecord_Attempt_{Attempt: attempt}},
		Observation: &proof.Record{Id: a.RunID, Payload: &v1.ProofRecord_Observation_{Observation: obs}}}
}

func (h *coreHistory) selectCore(t *testing.T, c CutoverCase, req proof.RecipeRequest) (bool, int) {
	t.Helper()
	if h.link == "" || h.link != h.prior.Observation.GetId() {
		t.Fatal("no verified partial source")
	}
	receiver := coreSide(c, req)
	e := proof.ApplicationEvidence{
		Source:      h.source,
		Receiver:    receiver,
		Attempt:     h.prior.Attempt,
		Observation: h.prior.Observation,
	}
	checkClosure(t, e, c.ID == "dependency")
	s := &selectionReplay{t: t, evidence: e, filed: map[string]*proof.Record{}}
	driver := enginehost.ProofStageDriver{
		Runs: &enginehost.ProofCoordinator{
			Ledger:   s,
			Services: enginehost.ProofRunServices{Model: s, Application: s},
		},
		Scheduler: s,
	}
	consumer := receiver.Obligation.GetObligation().Consumer
	activation, err := proof.FreezeActivation(
		proof.ActivationSpec{
			Actor:       "writer",
			Authority:   req.Pin.SHA256,
			Change:      consumer.Scope.Change,
			Node:        c.ID,
			Candidate:   c.Candidate,
			Delivery:    c.Delivery,
			InputDigest: req.Manifest.Digest,
		},
	)
	traceCheck(t, err)
	key := proof.StageKey{Activation: activation, Stage: "integration", Gate: "claims"}
	if c.ID == "main-advance" {
		key.Stage = "release"
	}
	set := proof.MemberSet{
		RequestID: c.ID + "/request",
		Inputs: proof.ResolvedInputs{
			InputRequest: proof.InputRequest{Receiver: consumer, Requested: req.Manifest},
			Actual:       req.Manifest,
			Unknowns:     proof.InputGaps(req.Manifest),
		},
		Execution: &v1.ProofRecord_Execution{
			ManifestId: req.Manifest.Digest,
			Members:    []string{"accepted-claim"},
			Consumers:  []*v1.ProofRecord_Consumer{consumer},
			Generation: 1,
		},
	}
	inventory := enginehost.StageInventory{
		Binding: proof.StageBinding{Stage: key.Stage, Gate: key.Gate, Scope: proof.Scope{Phases: []string{"green"}}},
		Members: []enginehost.StageMember{
			{
				Set:         set,
				Obligation:  receiver.Obligation,
				Expectation: receiver.Expectation,
				Prior:       []proof.RecordedObservation{h.prior},
			},
		},
	}
	auth := proof.RunAuthority{Access: proof.Access{Principal: proof.Principal{ID: "writer", Kind: "session"}}}
	outcomes, err := driver.Drive(t.Context(), auth, key, inventory)
	traceCheck(t, err)
	out := outcomes[0]
	selected := s.filed[set.RequestID+"/select"].GetResult().GetSelection()
	if (out.Gap != "") != (c.ID == "dependency") || len(selected.GetDispositions()) != 1 ||
		!proto.Equal(selected.Dispositions[0], out.Choice) {
		t.Fatal(out)
	}
	reuse := out.Choice.Action == "reuse"
	if reuse != (c.ID != "dependency") || len(out.Work) != len(selected.Batches) || reuse != (len(out.Work) == 0) {
		t.Fatal("invalid reuse", out)
	}
	if reuse && out.Review.GetResult().GetReview().GetAssertion().GetOutcome() != traceOK {
		t.Fatal("unreviewed reuse")
	}
	t.Logf(
		"stage=%s candidate=%s enforced decision=%v retained=%t source=%s fresh offers=%d",
		key.Stage,
		c.Candidate,
		out.Choice,
		reuse,
		h.link,
		len(out.Work),
	)
	return reuse, s.calls
}

func sourceDigest(side proof.ApplicationSide, name string) string {
	for _, in := range side.Manifest.GetManifest().Sources {
		if in.Name == name {
			return in.Sha256
		}
	}
	return ""
}

func checkClosure(t *testing.T, e proof.ApplicationEvidence, changed bool) {
	t.Helper()
	a, b := e.Source.Manifest.GetManifest(), e.Receiver.Manifest.GetManifest()
	for _, name := range []string{"go.mod", "core/value.go", "core/value_test.go", "limit/value.go"} {
		left, right := sourceDigest(e.Source, name), sourceDigest(e.Receiver, name)
		if left == "" || right == "" || (left != right) != (changed && name == "limit/value.go") {
			t.Fatal("unexpected input difference", name)
		}
		t.Logf("independent closure %s %s -> %s", name, left, right)
	}
	if freezeReplay(a.Toolchain) != freezeReplay(b.Toolchain) ||
		freezeReplay(a.Environment) != freezeReplay(b.Environment) ||
		a.DeclarationSha256 != b.DeclarationSha256 {
		t.Fatal("runtime drift")
	}
}
