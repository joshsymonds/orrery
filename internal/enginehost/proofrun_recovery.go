package enginehost

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
)

const decisionSuffix = "/decision"

const proofPriority = `Owner (2026-12-11): "Intelligence over deterministic decision making, with my priorities explicitly provided." `

// Detach cancels one membership and stops the driver when the last owner leaves.
func (h *ProofCoordinator) Detach(
	ctx context.Context,
	auth proof.RunAuthority,
	fence proof.Fence,
	consumer *v1.ProofRecord_Consumer,
) error {
	key, err := proof.RunConsumerKey(consumer)
	if err != nil {
		return fmt.Errorf("detach consumer: %w", err)
	}
	driver := runDriver{host: h, auth: auth, work: proof.RunWork{Fence: fence}}
	h.writes.Lock()
	defer h.writes.Unlock()
	if refreshErr := driver.refresh(ctx); refreshErr != nil {
		return refreshErr
	}
	for _, owner := range driver.work.Owners {
		if !proto.Equal(consumer, owner.Receiver) {
			continue
		}
		rec := driver.record(
			"detach-"+signalIdentity(fence.WorkID, fmt.Sprint(fence.Generation), key),
			"Receiver cancelled this membership",
			consumer,
		)
		rec.Payload = &v1.ProofRecord_Link_{
			Link: &v1.ProofRecord_Link{
				FromId:   owner.Request.Id,
				ToId:     owner.Request.GetRequest().GetExecution().ManifestId,
				Receiver: consumer,
				Relation: "detached",
			},
		}
		event, eventErr := driver.event(ctx, rec)
		if eventErr != nil {
			return eventErr
		}
		if err = h.Services.Ownership.DetachConsumer(ctx, event, consumer); err != nil {
			return fmt.Errorf("detach receiver: %w", err)
		}
		if len(driver.work.Owners) == 1 {
			h.drivers.Lock()
			if cancel := h.active[fence]; cancel != nil {
				cancel()
			}
			h.drivers.Unlock()
		}
		return nil
	}
	return proof.ErrForbidden
}

func (driver *runDriver) decide(
	ctx context.Context,
	req *proof.Record,
	citations ...*proof.Record,
) (*proof.Record, error) {
	j := proof.Judgment{Request: proto.CloneOf(req)}
	for _, rec := range citations {
		j.Citations = append(j.Citations, proto.CloneOf(rec))
	}
	answer, err := driver.host.Services.Model.Decide(ctx, j)
	if err != nil {
		return nil, fmt.Errorf("judge %s: %w", req.Id, err)
	}
	if answer.GetDecision().GetRequestRecordId() != req.Id || answer.RequestId != req.RequestId ||
		answer.Reason == "" ||
		!proto.Equal(req.Scope, answer.Scope) ||
		len(answer.SupersedesIds) > 0 {
		return nil, proof.ErrInvalid
	}
	rec := proto.CloneOf(answer)
	rec.Actor = req.Actor
	rec.Id = req.Id + decisionSuffix
	return rec, nil
}

func (driver *runDriver) recover(ctx context.Context, cause string) error {
	work := driver.work
	if work.Attempt == nil {
		return proof.ErrStale
	}
	rec := &v1.ProofRecord_Recovery{
		AttemptId:      work.Attempt.AttemptId,
		Generation:     work.Generation,
		Consumers:      work.Attempt.Consumers,
		ObservationIds: driver.reports(),
		Interruption:   cause,
	}
	id := "recover-" + signalIdentity(work.Source.RequestID, work.State, cause, fmt.Sprint(rec.ObservationIds))
	req := driver.record(
		id,
		proofPriority+fmt.Sprintf(
			"Choose resume, lost, cancel or replace. Unresolved members %q. Preserve retained evidence and explain uncertainty. %s",
			work.Remaining,
			recoveryHistory(work),
		),
		work.Source.Inputs.Receiver,
	)
	req.Payload = &v1.ProofRecord_Request_{
		Request: &v1.ProofRecord_Request{
			Receiver:  work.Source.Inputs.Receiver,
			Operation: &v1.ProofRecord_Request_Recovery{Recovery: rec},
		},
	}
	cites := slices.Clone(work.Observations)
	for _, owner := range work.Owners {
		cites = append(cites, owner.Request, owner.Obligation, owner.Expectation)
	}
	choice, err := driver.decide(ctx, req, cites...)
	if err != nil {
		return err
	}
	action := choice.GetDecision().GetRecovery()
	if action.GetPriorAttemptId() != rec.AttemptId || action.ExpectedGeneration != rec.Generation {
		return proof.ErrStale
	}
	result := driver.result(choice)
	result.GetResult().Operation = &v1.ProofRecord_Result_Recovery{
		Recovery: &v1.ProofRecord_Recovered{PriorAttemptId: rec.AttemptId, ObservationIds: rec.ObservationIds},
	}
	records := []*proof.Record{req, choice, result}
	if action.Action == recoveryReplace {
		if len(work.Remaining) == 0 {
			return proof.ErrConflict
		}
		next := work.Source
		next.RequestID = req.Id + "/replacement"
		next.Execution = proto.CloneOf(next.Execution)
		next.Execution.Generation++
		next.Execution.Members = slices.Clone(work.Remaining)
		records = append(records, driver.execution(next))
	}
	driver.host.writes.Lock()
	event, err := driver.event(ctx, records...)
	var updated proof.RunWork
	if err == nil {
		updated, err = driver.host.Services.Ownership.Recover(ctx, event, action)
	}
	driver.host.writes.Unlock()
	if err != nil {
		return fmt.Errorf("recover proof: %w", err)
	}
	switch action.Action {
	case recoveryReplace:
		return driver.host.drive(ctx, driver.auth, updated.Fence)
	case "cancel":
		return fmt.Errorf(
			"proof work returned to planner (%s): %s: %w",
			rec.AttemptId,
			action.Instructions,
			proof.ErrUnavailable,
		)
	case "resume":
		driver.work = updated
		return driver.observe(ctx)
	default:
		return nil
	}
}

func (driver *runDriver) deliver(ctx context.Context) error {
	var errs []error
	for _, owner := range driver.work.Owners {
		exp := owner.Expectation.GetExpectation()
		if exp == nil {
			errs = append(errs, proof.ErrInvalid)
			continue
		}
		if !slices.Contains(owner.Members, exp.Member) {
			continue
		}
		for _, rec := range driver.work.Observations {
			obs := rec.GetObservation()
			if obs.GetIntegrity() != proofIntact {
				continue
			}
			if obs.AttemptId != driver.work.Attempt.AttemptId ||
				!slices.ContainsFunc(obs.Members, func(m *v1.ProofRecord_Member) bool { return m.Name == exp.Member }) {
				continue
			}
			if err := driver.receive(ctx, owner, rec); err != nil {
				errs = append(errs, fmt.Errorf("receiver %s: %w", owner.Receiver.ConsumerId, err))
			}
		}
	}
	return errors.Join(errs...)
}

func (driver *runDriver) receive(ctx context.Context, owner proof.Ownership, rec *proof.Record) error {
	req, err := driver.applicationRequest(owner, rec)
	if err != nil {
		return err
	}
	applied, err := driver.apply(ctx, req)
	if err != nil {
		return err
	}
	app := applied.GetResult().GetApplicability()
	if applied.GetState() == proofMissing && driver.auth.Access.Stage.Stage == TaskBaseline {
		if !proto.Equal(app.GetReceiver(), owner.Receiver) || applied.RequestId != req.Id ||
			!slices.Equal(app.GetRemainingObligationIds(), []string{owner.Obligation.GetId()}) {
			return proof.ErrIntegrity
		}
		// The first delivery precedes recovery and physical completion. Only
		// the post-completion delivery (also run on resume) can report a gap.
		if driver.work.Completed != nil {
			return &baselineRefusalError{key: driver.auth.Access.Stage, obligation: owner.Receiver.Obligation,
				result: applied.Id, reason: applied.Reason}
		}
		return nil
	}
	if applied.GetState() != proofIntact {
		return nil
	}
	if !proto.Equal(app.GetReceiver(), owner.Receiver) ||
		!slices.Equal(app.GetObservationIds(), []string{rec.Id}) {
		return proof.ErrIntegrity
	}
	return driver.review(ctx, owner, rec, applied)
}

func (driver *runDriver) applicationRequest(owner proof.Ownership, rec *proof.Record) (*proof.Record, error) {
	key, err := proof.RunConsumerKey(owner.Receiver)
	if err != nil {
		return nil, fmt.Errorf("receiving key: %w", err)
	}
	id := "apply-" + signalIdentity(key, rec.Id, owner.Expectation.Id, owner.Request.Id)
	exp := owner.Expectation.GetExpectation()
	app := &v1.ProofRecord_Applicability{
		Source:             driver.work.Source.Inputs.Receiver,
		ObservationId:      rec.Id,
		SourceManifestId:   rec.GetObservation().ManifestId,
		ReceiverManifestId: owner.Request.GetRequest().GetExecution().ManifestId,
		Required: &v1.ProofRecord_Coverage{
			Kind:    "member",
			Basis:   exp.Assertion,
			Members: []string{exp.Member},
		},
	}
	reason := "Judge this member independently for the receiving obligation."
	if driver.auth.Access.Stage.Stage == TaskBaseline {
		reason += " This is the initial pre-fix measurement. Scope.base identifies the agreement. " +
			"Scope.candidate is the task's execution base. Check the observed checkout against that revision. " +
			"Judge whether the observation applies here, independently of whether the assertion already holds."
	}
	req := driver.record(id, reason, owner.Receiver)
	req.Payload = &v1.ProofRecord_Request_{
		Request: &v1.ProofRecord_Request{
			Receiver:  owner.Receiver,
			Operation: &v1.ProofRecord_Request_Applicability{Applicability: app},
		},
	}
	return req, nil
}

func (driver *runDriver) apply(ctx context.Context, req *proof.Record) (*proof.Record, error) {
	driver.host.writes.Lock()
	defer driver.host.writes.Unlock()
	prior, err := driver.host.Ledger.ProofDelivery(ctx, driver.auth, req.Scope.Change, req.Id)
	if !errors.Is(err, sql.ErrNoRows) && (err != nil || prior != nil) {
		if err != nil {
			return nil, fmt.Errorf("read application: %w", err)
		}
		return prior, nil
	}
	event, err := driver.event(ctx, req)
	if err != nil {
		return nil, err
	}
	result, _, err := driver.host.Services.Application.Apply(
		ctx,
		driver.auth,
		proof.Application{Judgment: proof.Judgment{Request: req}, Write: event.Write},
	)
	if err != nil {
		return nil, fmt.Errorf("apply report: %w", err)
	}
	return result, nil
}

func (driver *runDriver) review(ctx context.Context, owner proof.Ownership, obs, applied *proof.Record) error {
	exp := owner.Expectation.GetExpectation()
	req := driver.record(
		applied.Id+"/review",
		proofPriority+"Judge execution and assertion separately for this receiver. Cite the member, expectation and observation.",
		owner.Receiver,
	)
	prior, err := driver.host.Ledger.ProofDelivery(ctx, driver.auth, req.Scope.Change, req.Id)
	if !errors.Is(err, sql.ErrNoRows) && (err != nil || prior != nil) {
		if err != nil {
			return fmt.Errorf("read verdict: %w", err)
		}
		return driver.stageVerdict(ctx, owner, req.Id, applied.Id, prior)
	}
	if checkErr := driver.checkApplication(ctx, owner, applied.Id); checkErr != nil {
		return checkErr
	}
	review := &v1.ProofRecord_Review{
		ObservationIds:  []string{obs.Id},
		ExpectationIds:  []string{owner.Expectation.Id},
		ApplicabilityId: applied.Id,
		Assertion:       exp.Assertion,
	}
	req.Payload = &v1.ProofRecord_Request_{
		Request: &v1.ProofRecord_Request{
			Receiver:  owner.Receiver,
			Operation: &v1.ProofRecord_Request_Review{Review: review},
		},
	}
	choice, err := driver.reviewDecision(ctx, req, owner.Obligation, owner.Expectation, obs, applied)
	if err != nil {
		return err
	}
	pair := choice.GetDecision().GetReview()
	if !proto.Equal(pair.GetReceiver(), owner.Receiver) {
		return proof.ErrForbidden
	}
	for _, verdict := range []*v1.ProofRecord_Verdict{pair.Execution, pair.Assertion} {
		if verdict.GetReason() == "" || verdict.Outcome == v1.ProofRecord_OUTCOME_UNSPECIFIED ||
			!slices.Equal(verdict.ObservationIds, review.ObservationIds) ||
			!slices.Equal(verdict.ExpectationIds, review.ExpectationIds) ||
			!slices.Equal(verdict.Members, []string{exp.Member}) {
			return proof.ErrInvalid
		}
		verdict.Actor = req.Actor
	}
	result := driver.result(choice)
	result.GetResult().Operation = &v1.ProofRecord_Result_Review{Review: pair}
	return driver.fileReview(ctx, owner, req, choice, result)
}

func (driver *runDriver) fileReview(
	ctx context.Context,
	owner proof.Ownership,
	req, choice, result *proof.Record,
) error {
	driver.host.writes.Lock()
	defer driver.host.writes.Unlock()
	if driver.work.WorkID != "" {
		// A detach may have committed while the model was reviewing.
		current := *driver
		if refreshErr := current.refresh(ctx); refreshErr != nil {
			return refreshErr
		}
		if !slices.ContainsFunc(current.work.Owners, func(live proof.Ownership) bool {
			return proto.Equal(live.Receiver, owner.Receiver) && live.Request.Id == owner.Request.Id
		}) {
			return nil
		}
	}
	event, err := driver.event(ctx, req, choice, result)
	if err != nil {
		return err
	}
	if checkErr := driver.checkApplication(ctx, owner, req.GetRequest().GetReview().ApplicabilityId); checkErr != nil {
		return checkErr
	}
	_, err = driver.host.Ledger.AppendAuthorizedProofs(ctx, driver.auth.Access, event.Write)
	if err != nil {
		return fmt.Errorf("file verdict: %w", err)
	}
	return driver.stageVerdict(ctx, owner, req.Id, req.GetRequest().GetReview().ApplicabilityId, result)
}

// A restart may find a durable review without its progress pointer.
func (driver *runDriver) stageVerdict(
	ctx context.Context,
	owner proof.Ownership,
	request, application string,
	result *proof.Record,
) error {
	key := driver.auth.Access.Stage
	if key.Key() == "" || driver.work.WorkID == "" {
		return nil
	}
	stages, ok := driver.host.Ledger.(proof.StageCompletion)
	if !ok {
		return proof.ErrUnavailable
	}
	if !proto.Equal(result.GetResult().GetReview().GetReceiver(), owner.Receiver) {
		return proof.ErrIntegrity
	}
	progress := proof.StageProgress{
		Key:           key,
		Obligation:    owner.Receiver.Obligation,
		Revision:      1,
		Disposition:   proof.Settled,
		RequestID:     request,
		DecisionID:    result.GetResult().DecisionId,
		ApplicationID: application,
		VerdictID:     result.Id,
		Explanation:   result.Reason,
	}
	if err := stages.CompleteStage(ctx, driver.auth, progress); err != nil {
		return fmt.Errorf("record stage review: %w", err)
	}
	return nil
}

func (driver *runDriver) checkApplication(ctx context.Context, owner proof.Ownership, id string) error {
	actor := driver.auth.Access.Principal.ID
	if err := driver.host.Services.Application.Check(ctx, driver.auth, actor, id, owner.Receiver); err != nil {
		return fmt.Errorf("check application %s: %w", id, err)
	}
	return nil
}

type taskCommandReviewer interface {
	ReviewTaskCommand(context.Context, proof.RunAuthority, *proof.Record) (*v1.ProofRecord_Verdicts, error)
}

func (driver *runDriver) reviewDecision(
	ctx context.Context,
	req *proof.Record,
	citations ...*proof.Record,
) (*proof.Record, error) {
	stage := driver.auth.Access.Stage.Stage
	if stage != TaskWitness && stage != TaskCandidate {
		return driver.decide(ctx, req, citations...)
	}
	reviewer, ok := driver.host.Services.Model.(taskCommandReviewer)
	if !ok {
		return nil, proof.ErrUnavailable
	}
	pair, err := reviewer.ReviewTaskCommand(ctx, driver.auth, req)
	if err != nil {
		return nil, fmt.Errorf("review %s: %w", stage, err)
	}
	choice := proto.CloneOf(req)
	choice.Id += decisionSuffix
	choice.Reason = pair.GetAssertion().GetReason()
	choice.State = pair.GetAssertion().GetOutcome()
	choice.Payload = &v1.ProofRecord_Decision_{
		Decision: &v1.ProofRecord_Decision{
			RequestRecordId: req.Id,
			Operation:       &v1.ProofRecord_Decision_Review{Review: pair},
		},
	}
	return choice, nil
}

// Keep recovery local to this run. Observation IDs in the recovery operation
// itself refer only to the current attempt.
func recoveryHistory(work proof.RunWork) string {
	var b strings.Builder
	fmt.Fprintf(
		&b,
		"Generation %d on %s, %d attached consumers.",
		work.Generation,
		work.Attempt.GetHost(),
		len(work.Owners),
	)
	seen := make(map[string]string)
	for _, record := range work.Observations {
		o := record.GetObservation()
		fmt.Fprintf(&b, "\n%s attempt %s %s", record.Id, o.GetAttemptId(), o.GetIntegrity())
		for _, m := range o.GetMembers() {
			if m.State != v1.ProofRecord_OUTCOME_SUCCEEDED {
				key := fmt.Sprintf("%q %s %q", m.Name, m.State, m.Reason)
				if prev, ok := seen[key]; ok {
					fmt.Fprintf(&b, " %s as in %s", m.Name, prev)
				} else {
					seen[key] = record.Id
					fmt.Fprintf(&b, " %s=%s %.180q", m.Name, m.State, m.Reason)
				}
				diagnosticRefs(&b, m.Outputs)
			}
		}
		diagnosticRefs(&b, o.GetOutputs())
	}
	return b.String()
}

func diagnosticRefs(b *strings.Builder, outputs []*v1.ProofRecord_Output) {
	for _, out := range outputs {
		if out.Name == commandStderr || out.Kind == commandStderr {
			fmt.Fprintf(b, " %s/%s/%s %s", out.Run, out.Kind, out.Name, out.Integrity)
		}
	}
}
