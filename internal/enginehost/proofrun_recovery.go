package enginehost

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
)

const proofPriority = `Owner (2026-12-11): "Intelligence over deterministic decision making, with my priorities explicitly provided." `

func (h *ProofCoordinator) Detach(ctx context.Context, auth proof.RunAuthority, f proof.Fence, c *v1.ProofRecord_Consumer) error {
	key, err := proof.RunConsumerKey(c)
	if err != nil {
		return fmt.Errorf("detach consumer: %w", err)
	}
	d := runDriver{host: h, auth: auth, work: proof.RunWork{Fence: f}}
	h.writes.Lock()
	defer h.writes.Unlock()
	if err := d.refresh(ctx); err != nil {
		return err
	}
	for _, o := range d.work.Owners {
		if !proto.Equal(c, o.Receiver) {
			continue
		}
		r := d.record("detach-"+signalIdentity(f.WorkID, fmt.Sprint(f.Generation), key), "Receiver cancelled this membership", c)
		r.Payload = &v1.ProofRecord_Link_{Link: &v1.ProofRecord_Link{FromId: o.Request.Id, ToId: o.Request.GetRequest().GetExecution().ManifestId, Receiver: c, Relation: "detached"}}
		e, err := d.event(ctx, r)
		if err != nil {
			return err
		}
		if err := h.Services.Ownership.DetachConsumer(ctx, e, c); err != nil {
			return err
		}
		if len(d.work.Owners) == 1 {
			h.drivers.Lock()
			if cancel := h.active[f]; cancel != nil {
				cancel()
			}
			h.drivers.Unlock()
		}
		return nil
	}
	return proof.ErrForbidden
}

func (d *runDriver) decide(ctx context.Context, req *proof.Record, citations ...*proof.Record) (*proof.Record, error) {
	j := proof.Judgment{Request: proto.CloneOf(req)}
	for _, r := range citations {
		j.Citations = append(j.Citations, proto.CloneOf(r))
	}
	answer, err := d.host.Services.Model.Decide(ctx, j)
	if err != nil {
		return nil, fmt.Errorf("judge %s: %w", req.Id, err)
	}
	if answer.GetDecision().GetRequestRecordId() != req.Id || answer.RequestId != req.RequestId || answer.Reason == "" || !proto.Equal(req.Scope, answer.Scope) || len(answer.SupersedesIds) > 0 {
		return nil, proof.ErrInvalid
	}
	r := proto.CloneOf(answer)
	r.Actor = req.Actor
	r.Id = req.Id + "/decision"
	return r, nil
}

func (d *runDriver) recover(ctx context.Context, cause string) error {
	w := d.work
	if w.Attempt == nil {
		return proof.ErrStale
	}
	rec := &v1.ProofRecord_Recovery{AttemptId: w.Attempt.AttemptId, Generation: w.Generation, Consumers: w.Attempt.Consumers, ObservationIds: d.reports(), Interruption: cause}
	id := "recover-" + signalIdentity(w.Source.RequestID, w.State, cause, fmt.Sprint(rec.ObservationIds))
	req := d.record(id, proofPriority+fmt.Sprintf("Choose resume, lost, cancel or replace. Unresolved members %q. Preserve retained evidence and explain uncertainty.", w.Remaining), w.Source.Inputs.Receiver)
	req.Payload = &v1.ProofRecord_Request_{Request: &v1.ProofRecord_Request{Receiver: w.Source.Inputs.Receiver, Operation: &v1.ProofRecord_Request_Recovery{Recovery: rec}}}
	cites := slices.Clone(w.Observations)
	for _, owner := range w.Owners {
		cites = append(cites, owner.Request, owner.Obligation, owner.Expectation)
	}
	choice, err := d.decide(ctx, req, cites...)
	if err != nil {
		return err
	}
	action := choice.GetDecision().GetRecovery()
	if action.GetPriorAttemptId() != rec.AttemptId || action.ExpectedGeneration != rec.Generation {
		return proof.ErrStale
	}
	result := d.result(choice)
	result.GetResult().Operation = &v1.ProofRecord_Result_Recovery{Recovery: &v1.ProofRecord_Recovered{PriorAttemptId: rec.AttemptId, ObservationIds: rec.ObservationIds}}
	records := []*proof.Record{req, choice, result}
	if action.Action == "replace" {
		if len(w.Remaining) == 0 {
			return proof.ErrConflict
		}
		next := w.Source
		next.RequestID = req.Id + "/replacement"
		next.Execution = proto.CloneOf(next.Execution)
		next.Execution.Generation++
		next.Execution.Members = slices.Clone(w.Remaining)
		records = append(records, d.execution(next))
	}
	d.host.writes.Lock()
	e, err := d.event(ctx, records...)
	var updated proof.RunWork
	if err == nil {
		updated, err = d.host.Services.Ownership.Recover(ctx, e, action)
	}
	d.host.writes.Unlock()
	if err != nil {
		return err
	}
	switch action.Action {
	case "replace":
		return d.host.drive(ctx, d.auth, updated.Fence)
	case "resume":
		d.work = updated
		return d.observe(ctx)
	default:
		return nil
	}
}

func (d *runDriver) deliver(ctx context.Context) error {
	var errs []error
	for _, o := range d.work.Owners {
		exp := o.Expectation.GetExpectation()
		if exp == nil {
			return proof.ErrInvalid
		}
		if !slices.Contains(o.Members, exp.Member) {
			continue
		}
		for _, r := range d.work.Observations {
			obs := r.GetObservation()
			if obs.AttemptId != d.work.Attempt.AttemptId || !slices.ContainsFunc(obs.Members, func(m *v1.ProofRecord_Member) bool { return m.Name == exp.Member }) {
				continue
			}
			if err := d.receive(ctx, o, r); err != nil {
				errs = append(errs, fmt.Errorf("receiver %s: %w", o.Receiver.ConsumerId, err))
			}
		}
	}
	return errors.Join(errs...)
}

func (d *runDriver) receive(ctx context.Context, o proof.Ownership, r *proof.Record) error {
	key, err := proof.RunConsumerKey(o.Receiver)
	if err != nil {
		return fmt.Errorf("receiving key: %w", err)
	}
	id := "apply-" + signalIdentity(key, r.Id, o.Expectation.Id, o.Request.Id)
	exp := o.Expectation.GetExpectation()
	app := &v1.ProofRecord_Applicability{Source: d.work.Source.Inputs.Receiver, ObservationId: r.Id, SourceManifestId: r.GetObservation().ManifestId, ReceiverManifestId: o.Request.GetRequest().GetExecution().ManifestId, Required: &v1.ProofRecord_Coverage{Kind: "member", Basis: exp.Assertion, Members: []string{exp.Member}}}
	req := d.record(id, "Judge this member independently for the receiving obligation.", o.Receiver)
	req.Payload = &v1.ProofRecord_Request_{Request: &v1.ProofRecord_Request{Receiver: o.Receiver, Operation: &v1.ProofRecord_Request_Applicability{Applicability: app}}}
	applied, err := d.apply(ctx, req)
	if err != nil || applied.GetState() != proofIntact {
		return err
	}
	if !proto.Equal(applied.GetResult().GetApplicability().GetReceiver(), o.Receiver) || !slices.Equal(applied.GetResult().GetApplicability().ObservationIds, []string{r.Id}) {
		return proof.ErrIntegrity
	}
	return d.review(ctx, o, r, applied)
}

func (d *runDriver) apply(ctx context.Context, req *proof.Record) (*proof.Record, error) {
	d.host.writes.Lock()
	defer d.host.writes.Unlock()
	prior, err := d.host.Ledger.ProofDelivery(ctx, d.auth, req.Scope.Change, req.Id)
	if err != nil || prior != nil {
		return prior, err
	}
	e, err := d.event(ctx, req)
	if err != nil {
		return nil, err
	}
	result, _, err := d.host.Services.Application.Apply(ctx, d.auth, proof.Application{Judgment: proof.Judgment{Request: req}, Write: e.Write})
	return result, err
}

func (d *runDriver) review(ctx context.Context, o proof.Ownership, obs, applied *proof.Record) error {
	exp := o.Expectation.GetExpectation()
	req := d.record(applied.Id+"/review", proofPriority+"Judge execution and assertion separately for this receiver. Cite the member, expectation and observation.", o.Receiver)
	prior, err := d.host.Ledger.ProofDelivery(ctx, d.auth, req.Scope.Change, req.Id)
	if err != nil || prior != nil {
		return err
	}
	review := &v1.ProofRecord_Review{ObservationIds: []string{obs.Id}, ExpectationIds: []string{o.Expectation.Id}, ApplicabilityId: applied.Id, Assertion: exp.Assertion}
	req.Payload = &v1.ProofRecord_Request_{Request: &v1.ProofRecord_Request{Receiver: o.Receiver, Operation: &v1.ProofRecord_Request_Review{Review: review}}}
	choice, err := d.decide(ctx, req, o.Obligation, o.Expectation, obs, applied)
	if err != nil {
		return err
	}
	pair := choice.GetDecision().GetReview()
	if !proto.Equal(pair.GetReceiver(), o.Receiver) {
		return proof.ErrForbidden
	}
	for _, v := range []*v1.ProofRecord_Verdict{pair.Execution, pair.Assertion} {
		if v.GetReason() == "" || !slices.Equal(v.ObservationIds, review.ObservationIds) || !slices.Equal(v.ExpectationIds, review.ExpectationIds) || !slices.Equal(v.Members, []string{exp.Member}) {
			return proof.ErrInvalid
		}
		v.Actor = req.Actor
	}
	result := d.result(choice)
	result.GetResult().Operation = &v1.ProofRecord_Result_Review{Review: pair}
	d.host.writes.Lock()
	defer d.host.writes.Unlock()
	e, err := d.event(ctx, req, choice, result)
	if err != nil {
		return err
	}
	_, err = d.host.Ledger.AppendAuthorizedProofs(ctx, d.auth.Access, e.Write)
	return err
}
