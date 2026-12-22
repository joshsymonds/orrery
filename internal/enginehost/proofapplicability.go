package enginehost

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

// ProofApplicability is installed independently of Serve. Only the host
// supplies identities, the input inspector and the authenticated principal.
type ProofApplicability struct {
	Store       *store.Store
	Resolver    proof.InputResolver
	Model       proof.Responder
	coordinator *ProofCoordinator
}

var _ proof.ApplicationService = ProofApplicability{}

// Apply takes a fresh request and write fence. Discard caller-supplied citations
// and decisions. The responder sees only the authorized immutable chain.
func (p ProofApplicability) Apply(
	ctx context.Context,
	auth proof.RunAuthority,
	app proof.Application,
) (*proof.Record, proof.Receipt, error) {
	result, in, err := p.evaluate(ctx, auth, app)
	if err != nil {
		return nil, proof.Receipt{}, err
	}
	receipt, err := p.commit(ctx, auth, in)
	if err != nil {
		return nil, proof.Receipt{}, fmt.Errorf("apply proof: %w", err)
	}
	return result, receipt, nil
}

type capturedReports struct{}

// The physical reporter just verified the inputs of its own attempt.
// Judge that sealed observation, then recheck live inputs after the model
// wait. The store authenticates the measurement and its receiver on read
// and again on append. A restart, peer or historical citation enters cold.
func (p ProofApplicability) beginAssessment(
	ctx context.Context, auth proof.RunAuthority, input proof.InputRequest, chain proof.ApplicationEvidence,
) error {
	ids, captured := ctx.Value(capturedReports{}).([]string)
	if captured && chain.OwnExecution && chain.Observation.GetId() != "" &&
		slices.Contains(ids, chain.Observation.Id) &&
		len(proof.InputGaps(input.Requested)) == 0 {
		return nil
	}
	return p.verifyInputs(probeFor(ctx, "before-assessment"), auth, input)
}

// evaluate judges the immutable record. Its output is
// provisional until the authorized append validates the entire graph.
func (p ProofApplicability) evaluate(
	ctx context.Context,
	auth proof.RunAuthority,
	app proof.Application,
) (*proof.Record, proof.Append, error) {
	var zero proof.Append
	if p.Store == nil || p.Model == nil || p.Resolver == nil {
		return nil, zero, proof.ErrUnavailable
	}
	req := proto.CloneOf(app.Request)
	in := app.Write
	if req.GetId() == "" || req.RequestId == "" || req.Version != proof.Version || auth.Isolation == "" {
		return nil, zero, proof.ErrInvalid
	}
	chain, err := p.Store.ApplicationEvidence(ctx, auth.Access, in, req)
	if err != nil {
		return nil, zero, fmt.Errorf("resolve application: %w", err)
	}
	input := proof.InputRequest{Receiver: req.GetRequest().Receiver, Requested: chain.Receiver.Manifest.GetManifest()}
	if verifyInputsErr := p.beginAssessment(ctx, auth, input, chain); verifyInputsErr != nil {
		return nil, zero, verifyInputsErr
	}
	answer, err := p.judge(ctx, auth, req, chain)
	if err != nil {
		// A verifier can only correct a rejected return about inputs that still hold.
		if _, rejected := errors.AsType[*TaskAssessmentError](err); rejected {
			if checkErr := p.verifyInputs(probeFor(ctx, "after-refusal"), auth, input); checkErr != nil {
				return nil, zero, checkErr
			}
		}
		return nil, zero, err
	}
	decision := proto.CloneOf(answer)
	if checkDecisionErr := chain.CheckDecision(req, decision); checkDecisionErr != nil {
		return nil, zero, fmt.Errorf("decision: %w", checkDecisionErr)
	}
	if verifyInputsErr := p.verifyInputs(probeFor(ctx, "after-assessment"), auth, input); verifyInputsErr != nil {
		return nil, zero, verifyInputsErr
	}
	result := applicationResult(req, decision, chain)
	in.Records = applicationRecords(req, decision, result, chain.Observation.Id, app.Reassesses)
	return result, in, nil
}

func (p ProofApplicability) commit(
	ctx context.Context,
	auth proof.RunAuthority,
	in proof.Append,
) (proof.Receipt, error) {
	// Other writes may have committed during discovery or judgment. Obtain
	// the current predecessor only for the coordinator's own append. Direct
	// callers retain their explicit fence. The store validates the evidence,
	// receiver and authority again in the write transaction.
	if p.coordinator != nil {
		defer p.coordinator.lockChange(in.Scope.Change)()
		driver := runDriver{host: p.coordinator, auth: auth}
		event, eventErr := driver.event(ctx, in.Records...)
		if eventErr != nil {
			return proof.Receipt{}, eventErr
		}
		in.Previous = event.Write.Previous
	}
	receipt, err := p.Store.AppendAuthorizedProofs(ctx, auth.Access, in)
	if err != nil {
		return proof.Receipt{}, fmt.Errorf("commit application: %w", err)
	}
	return receipt, nil
}

func applicationRecords(req, decision, result *proof.Record, observation, previous string) []*proof.Record {
	records := []*proof.Record{req, decision, result}
	link := func(suffix, relation, target string) {
		entry := &proof.Record{
			Version: proof.Version,
			Id:      req.Id + suffix,
			Actor:   req.Actor,
			Scope:   req.Scope,
			State:   result.State,
			Reason:  result.Reason,
		}
		entry.Payload = &v1.ProofRecord_Link_{Link: &v1.ProofRecord_Link{
			FromId: result.Id, ToId: target, Receiver: req.GetRequest().Receiver, Relation: relation,
		}}
		records = append(records, entry)
	}
	if result.State == v1.ProofRecord_OUTCOME_SUCCEEDED {
		link("/citation", "applies", observation)
	}
	if previous != "" {
		link("/reassessment", "reassesses", previous)
	}
	return records
}

// Check re-inspects live inputs and fences use of a receiving result after restart.
func (p ProofApplicability) Check(
	ctx context.Context,
	auth proof.RunAuthority,
	actor, id string,
	consumer *v1.ProofRecord_Consumer,
) error {
	if p.Store == nil || p.Resolver == nil {
		return proof.ErrUnavailable
	}
	if auth.Fresh && auth.Access.Stage.Key() == "" || auth.Isolation == "" {
		return proof.ErrForbidden
	}
	input, err := p.Store.AppliedInputs(ctx, auth.Access, actor, id, consumer)
	if err != nil {
		return fmt.Errorf("resolve applied inputs: %w", err)
	}
	if verifyInputsErr := p.verifyInputs(probeFor(ctx, "consume"), auth, input); verifyInputsErr != nil {
		return verifyInputsErr
	}
	if checkProofApplicationErr := p.Store.CheckProofApplication(
		ctx,
		auth.Access,
		actor,
		id,
		consumer,
	); checkProofApplicationErr != nil {
		return fmt.Errorf("consume application: %w", checkProofApplicationErr)
	}
	return nil
}

func (p ProofApplicability) verifyInputs(
	ctx context.Context,
	auth proof.RunAuthority,
	input proof.InputRequest,
) error {
	want := input.Requested
	inputs, err := p.Resolver.Resolve(
		ctx,
		auth,
		input,
	)
	if err != nil {
		return fmt.Errorf("resolve receiver: %w", err)
	}
	if !proto.Equal(inputs.Actual, want) || !slices.Equal(inputs.Unknowns, proof.InputGaps(want)) {
		return proof.ErrStale
	}
	return nil
}

func applicationResult(req, decision *proof.Record, chain proof.ApplicationEvidence) *proof.Record {
	choice := decision.GetDecision().GetApplicability()
	if choice.Coverage == nil {
		choice.Coverage = new(v1.ProofRecord_Coverage)
	}
	choice.Differences = chain.Differences()
	applied := &v1.ProofRecord_Applied{Receiver: choice.Receiver, Coverage: choice.Coverage}
	if choice.Applicable == v1.ProofRecord_OUTCOME_SUCCEEDED {
		applied.ObservationIds = []string{chain.Observation.Id}
	} else {
		choice.Coverage.Gaps = append(choice.Coverage.Gaps, req.Uncertainties...)
		applied.RemainingObligationIds = []string{chain.Receiver.Obligation.Id}
	}
	decision.Actor = req.Actor
	decision.State = choice.Applicable
	decision.SupersedesIds = nil
	result := &proof.Record{
		Version:       proof.Version,
		Id:            req.Id + "/applied",
		RequestId:     req.RequestId,
		Scope:         req.Scope,
		Actor:         req.Actor,
		Reason:        decision.Reason,
		Uncertainties: decision.Uncertainties,
		State:         choice.Applicable,
	}
	result.Payload = &v1.ProofRecord_Result_{
		Result: &v1.ProofRecord_Result{
			DecisionId: decision.Id,
			Operation:  &v1.ProofRecord_Result_Applicability{Applicability: applied},
		},
	}
	return result
}

func (p ProofApplicability) judge(
	ctx context.Context,
	auth proof.RunAuthority,
	req *proof.Record,
	chain proof.ApplicationEvidence,
) (*proof.Record, error) {
	req.Reason += ` Owner (2026-12-11): "Intelligence over deterministic decision making, with my priorities explicitly provided." Judge this receiving claim and witness against the measured source. Explain all relevant differences and demonstrate equivalence in coverage basis or leave work outstanding. Unresolved inputs and fresh policy require new execution.`
	req.Uncertainties = append(req.Uncertainties, chain.Gaps()...)
	if auth.Fresh && !chain.OwnExecution {
		req.Uncertainties = append(req.Uncertainties, "fresh invocation required")
	}
	citations := chain.Citations()
	for i, consumer := range citations {
		citations[i] = proto.CloneOf(consumer)
	}
	answer, err := p.Model.Decide(ctx, proof.Judgment{Request: proto.CloneOf(req), Citations: citations})
	if err != nil {
		return nil, fmt.Errorf("judge applicability: %w", err)
	}
	return answer, nil
}
