package enginehost

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"sync"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

const decisionSuffix = "/decision"

const proofPriority = `Owner (2026-12-11): "Intelligence over deterministic decision making, with my priorities explicitly provided." `

// The grouped request names the primary receiver. A sibling cancels
// through its own obligation, linked to the same manifest.
func cancellationSource(owner proof.Ownership) string {
	if !proto.Equal(owner.Request.GetRequest().Receiver, owner.Receiver) && owner.Obligation != nil {
		return owner.Obligation.Id
	}
	return owner.Request.Id
}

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
	var retired bool
	defer h.afterDetach(ctx, &retired)
	defer h.lockChange(consumer.Scope.Change)()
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
				FromId:   cancellationSource(owner),
				ToId:     owner.Request.GetRequest().GetExecution().ManifestId,
				Receiver: consumer,
				Relation: "detached",
			},
		}
		// The last receiver retires the run, so a retained attempt is cleaned before that commit.
		if len(driver.work.Owners) == 1 {
			if cleanErr := driver.cleanBefore(ctx, "detach", driver.reports()); cleanErr != nil {
				return cleanErr
			}
		}
		event, eventErr := driver.event(ctx, rec)
		if eventErr != nil {
			return eventErr
		}
		if err = h.Services.Ownership.DetachConsumer(ctx, event, consumer); err != nil {
			return fmt.Errorf("detach receiver: %w", err)
		}
		h.finishCheck(fence)
		if len(driver.work.Owners) == 1 {
			retired = true
			h.drivers.Lock()
			if running := h.active[fence]; running != nil {
				running.cancel()
			}
			h.drivers.Unlock()
		}
		return nil
	}
	return proof.ErrForbidden
}

// UnstartableMergeError identifies a selected member missing on exact rediscovery,
// with incomplete coverage and no attempt or placement to reconcile.
type UnstartableMergeError struct {
	Member string
	Gaps   []string
}

func (e *UnstartableMergeError) Error() string {
	return fmt.Sprintf(
		"reviewed proof cannot execute %s or establish its exclusion (%s)",
		e.Member,
		strings.Join(e.Gaps, ", "),
	)
}

// retireUnstartable detaches a missing member only on a measured reader exclusion.
// An uncovered merge instead returns the refusal for branch reconciliation.
// Its membership stays attached until the runner retires the activation.
func (driver *runDriver) retireUnstartable(ctx context.Context, startErr error) error {
	if !errors.Is(startErr, errExpectedMemberMissing) || !errors.Is(startErr, proof.ErrInvalid) {
		return startErr
	}
	owner, ok, err := driver.unstartable(ctx)
	if err != nil {
		return errors.Join(startErr, err)
	}
	if !ok {
		return startErr
	}
	stage := driver.auth.Access.Stage
	actual := driver.work.Source.Inputs.Actual
	member := owner.Members[0]
	if !stage.ExcludesReader(actual, owner.Receiver, member) {
		if gaps := proof.InputGaps(actual); stage.Stage == store.TakeMainKind && len(gaps) > 0 {
			return errors.Join(startErr, &UnstartableMergeError{Member: member, Gaps: gaps})
		}
		return startErr
	}
	if detachErr := driver.host.Detach(ctx, driver.auth, driver.work.Fence, owner.Receiver); detachErr != nil {
		return errors.Join(startErr, fmt.Errorf("retire unstartable member: %w", detachErr))
	}
	return nil
}

// proofPlacementReader is the store's checkpoint lookup. The coordinator needs it to confirm that nothing was placed.
type proofPlacementReader interface {
	SavedPlacement(context.Context, proof.Fence) (ProofPlacement, error)
}

// unstartable verifies a single, never-started membership with no saved placement.
// An unavailable placement reader cannot establish that fact.
func (driver *runDriver) unstartable(ctx context.Context) (proof.Ownership, bool, error) {
	work := driver.work
	stage := driver.auth.Access.Stage.Stage
	if (stage != TaskGate && stage != store.TakeMainKind) || !neverStarted(work) || len(work.Owners) != 1 {
		return proof.Ownership{}, false, nil
	}
	owner := work.Owners[0]
	if len(owner.Members) != 1 || owner.Receiver == nil || work.Source.Inputs.Actual == nil ||
		!slices.Equal(work.Source.Execution.GetMembers(), owner.Members) {
		return proof.Ownership{}, false, nil
	}
	unplaced, err := driver.host.noPlacement(ctx, work.Fence)
	return owner, unplaced, err
}

func (h *ProofCoordinator) noPlacement(ctx context.Context, fence proof.Fence) (bool, error) {
	reader, ok := h.Services.Ownership.(proofPlacementReader)
	if !ok {
		return false, proof.ErrUnavailable
	}
	saved, err := reader.SavedPlacement(ctx, fence)
	if err != nil {
		return false, fmt.Errorf("read placement: %w", err)
	}
	return reflect.ValueOf(saved).IsZero(), nil
}

// neverStarted reports a run that was reserved and never submitted, attempted, completed or observed.
func neverStarted(work proof.RunWork) bool {
	return work.State == "reserved" && work.Attempt == nil && work.PriorAttemptID == "" &&
		work.Completed == nil && len(work.Observations) == 0
}

func (driver *runDriver) decide(
	ctx context.Context,
	req *proof.Record,
	citations ...*proof.Record,
) (*proof.Record, error) {
	return driver.judge(ctx, proof.Judgment{Request: req}, citations...)
}

func (driver *runDriver) judge(
	ctx context.Context,
	j proof.Judgment,
	citations ...*proof.Record,
) (*proof.Record, error) {
	req := j.Request
	j.Request = proto.CloneOf(req)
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
	id := recoveryIdentity(work, cause, rec.ObservationIds)
	next, replaceErr := work.Replacement(id + "/replacement")
	if replaceErr != nil && !errors.Is(replaceErr, proof.ErrConflict) {
		return fmt.Errorf("select replacement consumers: %w", replaceErr)
	}
	req := driver.record(
		id,
		proofPriority+fmt.Sprintf(
			"Unresolved members with live receivers %q. Preserve retained evidence and explain uncertainty. ",
			work.Outstanding(),
		)+priorJudgment(work)+recoveryHistory(work),
		work.Source.Inputs.Receiver,
	)
	req.Payload = &v1.ProofRecord_Request_{
		Request: &v1.ProofRecord_Request{
			Receiver:  work.Source.Inputs.Receiver,
			Operation: &v1.ProofRecord_Request_Recovery{Recovery: rec},
		},
	}
	cites := slices.Clone(work.Observations)
	if work.Judgment != nil {
		cites = append(cites, work.Judgment)
	}
	for _, owner := range work.Owners {
		cites = append(cites, owner.Request, owner.Obligation, owner.Expectation)
	}
	choice, err := driver.judge(ctx, proof.Judgment{Request: req, NoReplacement: replaceErr != nil}, cites...)
	if err != nil {
		return err
	}
	action := choice.GetDecision().GetRecovery()
	if action.GetPriorAttemptId() != rec.AttemptId || action.ExpectedGeneration != rec.Generation {
		return proof.ErrStale
	}
	if action.Action == recoveryReplace && replaceErr != nil {
		return proof.ErrInvalid
	}
	if cleanErr := driver.cleanBefore(ctx, action.Action, rec.ObservationIds); cleanErr != nil {
		return cleanErr
	}
	result := driver.result(choice)
	result.GetResult().Operation = &v1.ProofRecord_Result_Recovery{
		Recovery: &v1.ProofRecord_Recovered{PriorAttemptId: rec.AttemptId, ObservationIds: rec.ObservationIds},
	}
	records := []*proof.Record{req, choice, result}
	if action.Action == recoveryReplace {
		records = append(records, driver.execution(next))
	}
	unlock := driver.host.lockChange(req.Scope.Change)
	event, err := driver.event(ctx, records...)
	var updated proof.RunWork
	if err == nil {
		updated, err = driver.host.Services.Ownership.Recover(ctx, event, action)
	}
	unlock()
	if err != nil {
		return fmt.Errorf("recover proof: %w", err)
	}
	return driver.finishRecovery(ctx, updated, action.Action, rec.AttemptId, action.Instructions)
}

func (driver *runDriver) finishRecovery(
	ctx context.Context,
	updated proof.RunWork,
	action, attempt, instructions string,
) error {
	switch action {
	case recoveryReplace:
		driver.host.reconcileRetired(ctx)
		return driver.host.drive(ctx, driver.auth, updated.Fence)
	case "cancel":
		driver.host.reconcileRetired(ctx)
		return fmt.Errorf(
			"proof work returned to planner (%s): %s: %w",
			attempt,
			instructions,
			proof.ErrUnavailable,
		)
	case recoveryResume:
		driver.work = updated
		return driver.observe(ctx)
	default:
		return nil
	}
}

// cleanBefore cleans a retained observation before an action other than resume retires the attempt. Resume keeps the
// checkout in use. If cleanup fails, the action is not committed, and the planner judges again on the next pass.
func (driver *runDriver) cleanBefore(ctx context.Context, action string, observed []string) error {
	if action == recoveryResume || len(observed) == 0 {
		return nil
	}
	if err := driver.clean(ctx); err != nil {
		return fmt.Errorf("clean proof before %s: %w", action, err)
	}
	return nil
}

func (driver *runDriver) deliver(ctx context.Context) error {
	// Each receiver takes its own live applicability and review decisions.
	// The coordinator serializes only fenced appends, never the model calls.
	// Receivers waiting in one release review must never wait on each other in sequence.
	_, ok := driver.auth.Access.Authorizer.(*proofService)
	group := releaseGroupOf(ctx)
	if (ok || group != nil) && len(driver.work.Owners) > 1 {
		var wg sync.WaitGroup
		errs := make([]error, len(driver.work.Owners))
		for i, owner := range driver.work.Owners {
			receiving := *driver
			receiving.work.Owners = []proof.Ownership{owner}
			wg.Go(func() {
				// An owner whose delivery returns without reaching the release review can no longer arrive. Its
				// launch returns only after this wait, so a sibling waiting in the review needs it to leave now.
				defer group.leave([]string{owner.Receiver.GetObligation()})
				errs[i] = receiving.deliverOwners(ctx)
			})
		}
		wg.Wait()
		return errors.Join(errs...)
	}
	return driver.deliverOwners(ctx)
}

func (driver *runDriver) deliverOwners(ctx context.Context) error {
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
			if obs.GetIntegrity() != proofIntact ||
				obs.Coverage.GetKind() == proof.MemberReport && !slices.Contains(obs.Coverage.Members, exp.Member) {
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

var errReceiverDetached = errors.New("receiver detached during assessment")

func (driver *runDriver) receive(ctx context.Context, owner proof.Ownership, rec *proof.Record) error {
	req, err := driver.applicationRequest(owner, rec)
	if err != nil {
		return err
	}
	applied, assessed, err := driver.assess(ctx, owner, req)
	if errors.Is(err, errReceiverDetached) {
		return nil
	}
	if err != nil {
		return err
	}
	application := applied.GetResult().GetApplicability()
	if !proto.Equal(application.GetReceiver(), owner.Receiver) {
		return proof.ErrIntegrity
	}
	if applied.GetState() != proofIntact {
		if applied.RequestId != req.Id ||
			!slices.Equal(application.RemainingObligationIds, []string{owner.Obligation.GetId()}) {
			return proof.ErrIntegrity
		}
		if !driver.refusalDue(owner.Expectation.GetExpectation().GetMember()) {
			return nil
		}
		// A caller without a durable stage still consumes the delivery
		// error directly. Bound tasks read the final revision after all
		// replacements have had an opportunity to supply a verdict.
		key := driver.auth.Access.Stage
		if key.Stage == TaskBaseline && (key.Key() == "" || driver.work.WorkID == "") {
			return &baselineRefusalError{
				key:        key,
				obligation: owner.Receiver.Obligation,
				result:     applied.Id,
				reason:     applied.Reason,
			}
		}
		return driver.recordReceiver(ctx, proof.StageProgress{
			Obligation: owner.Receiver.Obligation, Disposition: proof.Outstanding,
			RequestID: req.Id, DecisionID: applied.GetResult().DecisionId, ApplicationID: applied.Id,
			Explanation: applied.Reason,
		})
	}
	if !slices.Equal(application.ObservationIds, []string{rec.Id}) {
		return proof.ErrIntegrity
	}
	return driver.review(ctx, owner, rec, applied, assessed)
}

// Completion redelivers every report. A replacement only delivers remaining
// members, so record a bound sibling's refusal before it leaves the group.
func (driver *runDriver) refusalDue(member string) bool {
	if driver.work.Completed != nil {
		return true
	}
	return driver.work.WorkID != "" && driver.auth.Access.Stage.Key() != "" &&
		len(driver.work.Remaining) > 0 && !slices.Contains(driver.work.Remaining, member)
}

func (driver *runDriver) applicationRequest(owner proof.Ownership, rec *proof.Record) (*proof.Record, error) {
	key, err := proof.RunConsumerKey(owner.Receiver)
	if err != nil {
		return nil, fmt.Errorf("receiving key: %w", err)
	}
	id := "apply-" + signalIdentity(key, rec.Id, owner.Expectation.Id, owner.Request.Id)
	exp := owner.Expectation.GetExpectation()
	source := driver.work.Source.Inputs.Receiver
	// Each original consumer of a grouped attempt has its own expectation.
	// A late subscriber instead needs the actual producing consumer.
	if slices.ContainsFunc(
		driver.work.Attempt.GetConsumers(),
		func(c *v1.ProofRecord_Consumer) bool { return proto.Equal(c, owner.Receiver) },
	) {
		source = owner.Receiver
	}
	app := &v1.ProofRecord_Applicability{
		Source:             source,
		ObservationId:      rec.Id,
		SourceManifestId:   rec.GetObservation().ManifestId,
		ReceiverManifestId: owner.Request.GetRequest().GetExecution().ManifestId,
		Required: &v1.ProofRecord_Coverage{
			Kind:    "member",
			Basis:   exp.Assertion,
			Members: []string{exp.Member},
		},
	}
	req := driver.record(id, "Judge this member independently for the receiving obligation.", owner.Receiver)
	req.Payload = &v1.ProofRecord_Request_{
		Request: &v1.ProofRecord_Request{
			Receiver:  owner.Receiver,
			Operation: &v1.ProofRecord_Request_Applicability{Applicability: app},
		},
	}
	return req, nil
}

func (driver *runDriver) priorApplication(ctx context.Context, req *proof.Record) (*proof.Record, error) {
	prior, err := driver.host.Ledger.ProofDelivery(ctx, driver.auth, req.Scope.Change, req.Id)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	if err != nil {
		return nil, fmt.Errorf("read application: %w", err)
	}
	return prior, nil
}

// The old request omitted the distinction between the agreement base and the
// tree selected for this task. Keep its receipt and key a new assessment by
// the actual question. Replaying that question cannot get a different answer.
func (driver *runDriver) baselineRequest(req *proof.Record, previous string) error {
	var spec proof.ActivationSpec
	if err := json.Unmarshal([]byte(driver.auth.Access.Stage.Activation.Identity()), &spec); err != nil {
		return fmt.Errorf("baseline identity: %w", err)
	}
	req.Reason += fmt.Sprintf(
		" Stage %s. Agreement base %s is the policy and comparison anchor. Execution base %s is the selected pre-implementation tree (scope candidate). Check the measured tree, command, inputs and output against that task. Reported coverage identifies a physical attempt. Required coverage identifies the member and assertion. Judge whether this observation faithfully records the starting condition. A missing test or package can document absence but cannot prove a defect or fulfillment. Explain the actual failure or absence. Leave unrelated, incomplete or ambiguous measurements outstanding. Independent witness and solution review follow implementation.",
		TaskBaseline,
		spec.AgreementBase,
		spec.ExecutionBase,
	)
	if previous != "" {
		req.Reason += " Reassess " + previous + " with this lifecycle context. Preserve the prior finding and explain any disagreement."
	}
	req.Id = "apply-" + signalIdentity(req.Id, req.Reason)
	req.RequestId = req.Id
	return nil
}

type observationAssessor interface {
	AssessProof(context.Context, proof.Judgment, *proof.Record) (*proof.Record, *v1.ProofRecord_Verdicts, error)
}

func (driver *runDriver) canAssessTogether(app ProofApplicability) bool {
	stage := driver.auth.Access.Stage
	if stage.Key() == "" {
		return false
	}
	responder := driver.host.Services.Model
	if responder != nil && reflect.ValueOf(responder).Comparable() && app.Model == responder {
		return true
	}
	if logger := driver.host.Logger; logger != nil {
		logger.Debug("separate evidence judgments", "stage", stage.Stage, "reason", "no shared assessor")
	}
	return false
}

// pendingReview keeps the two answers from one model call together until
// they can be validated and written in one transaction. No result here is
// durable yet. A previously committed application has no pending answer.
type pendingReview struct {
	records []*proof.Record
	pair    *v1.ProofRecord_Verdicts
}

func (driver *runDriver) assess(
	ctx context.Context,
	owner proof.Ownership,
	req *proof.Record,
) (*proof.Record, *pendingReview, error) {
	prior, err := driver.priorApplication(ctx, req)
	if err != nil || prior.GetState() == proofIntact {
		return prior, nil, err
	}
	var previous string
	if driver.auth.Access.Stage.Stage == TaskBaseline && driver.auth.Access.Stage.Key() != "" {
		if prior != nil {
			previous = prior.Id
		}
		if requestErr := driver.baselineRequest(req, previous); requestErr != nil {
			return nil, nil, requestErr
		}
		prior, err = driver.priorApplication(ctx, req)
	}
	if err != nil || prior != nil {
		return prior, nil, err
	}

	application := proof.Application{Judgment: proof.Judgment{Request: req}, Reassesses: previous}
	return driver.assessFresh(ctx, owner, req, application)
}

func (driver *runDriver) assessFresh(
	ctx context.Context,
	owner proof.Ownership,
	req *proof.Record,
	application proof.Application,
) (*proof.Record, *pendingReview, error) {
	service := driver.host.Services.Application
	app, installed := service.(ProofApplicability)
	if driver.integratedRelease() {
		// The integrated release review is the release's mandatory review. No other judge may settle its claims.
		if !installed {
			return nil, nil, fmt.Errorf("integrated release review needs the applicability service: %w",
				proof.ErrUnavailable)
		}
		application.Write = proof.Append{Scope: req.Scope, Actor: req.Actor, Version: proof.Version, WriteID: req.Id}
		return driver.jointAssessment(ctx, app, releaseAssessor{driver}, owner, application)
	}
	model, ok := driver.host.Services.Model.(observationAssessor)
	command := commandStage(driver.auth.Access.Stage.Stage)
	if installed && ok && driver.canAssessTogether(app) && (!command || ownReport(req.GetRequest())) {
		if command {
			driver.explainRejection(ctx, req, commandReview(req, owner.Expectation))
		}
		// The predecessor is only needed at commit, after model and discovery waits.
		application.Write = proof.Append{Scope: req.Scope, Actor: req.Actor, Version: proof.Version, WriteID: req.Id}
		return driver.jointAssessment(ctx, app, model, owner, application)
	}
	event, err := driver.event(ctx, req)
	if err != nil {
		return nil, nil, err
	}
	application.Write = event.Write
	result, _, err := service.Apply(ctx, driver.auth, application)
	if err != nil {
		return nil, nil, fmt.Errorf("apply report: %w", err)
	}
	return result, nil, nil
}

func (driver *runDriver) jointAssessment(ctx context.Context, app ProofApplicability, model observationAssessor,
	owner proof.Ownership, application proof.Application) (*proof.Record, *pendingReview, error) {
	var pair *v1.ProofRecord_Verdicts
	app.Model = proof.RespondFunc(func(ctx context.Context, j proof.Judgment) (*proof.Record, error) {
		j.Stage = driver.auth.Access.Stage
		decision, verdicts, err := model.AssessProof(ctx, j, proto.CloneOf(owner.Expectation))
		if rejected := driver.rejectedReview(commandReview(j.Request, owner.Expectation), err); rejected != nil {
			// The verifier can only correct a return about inputs that still hold.
			in := proof.InputRequest{
				Receiver:  j.Request.GetRequest().GetReceiver(),
				Requested: j.Citations[len(j.Citations)-1].GetManifest(),
			}
			if checkErr := app.verifyInputs(ctx, driver.auth, in); checkErr != nil {
				return nil, checkErr
			}
			return nil, rejected
		}
		if err != nil {
			return nil, fmt.Errorf("assess observation: %w", err)
		}
		if decision.GetDecision().GetApplicability().GetApplicable() != proofIntact {
			return decision, nil
		}
		if verdicts == nil {
			return nil, proof.ErrInvalid
		}
		pair = proto.CloneOf(verdicts)
		return decision, nil
	})

	result, in, err := app.evaluate(ctx, driver.auth, application)
	if err != nil {
		return nil, nil, fmt.Errorf("assess report: %w", err)
	}
	if pair != nil {
		return result, &pendingReview{records: in.Records, pair: pair}, nil
	}
	// Refused coverage has no review. Keep the reasons and outstanding
	// obligations so a later reassessment can cite this refusal.
	defer driver.host.lockChange(in.Scope.Change)()
	if err = driver.appendAssessment(ctx, owner, nil, in.Records); err != nil {
		return nil, nil, fmt.Errorf("record coverage refusal: %w", err)
	}
	return result, nil, nil
}

func (driver *runDriver) review(
	ctx context.Context,
	owner proof.Ownership,
	obs, applied *proof.Record,
	pending *pendingReview,
) error {
	exp := owner.Expectation.GetExpectation()
	req := driver.record(
		applied.Id+"/review",
		proofPriority+"Judge execution and assertion separately for this receiver. Cite the member, expectation and observation.",
		owner.Receiver,
	)
	var assessed *v1.ProofRecord_Verdicts
	var records []*proof.Record
	if pending != nil {
		assessed = pending.pair
		records = pending.records
		req.Reason += " Answered together with applicability decision " + applied.GetResult().GetDecisionId() + "."
	} else {
		prior, err := driver.host.Ledger.ProofDelivery(ctx, driver.auth, req.Scope.Change, req.Id)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("read verdict: %w", err)
		}
		if err == nil && prior != nil {
			return driver.stageVerdict(ctx, owner, req.Id, applied.Id, prior)
		}
		if checkErr := driver.checkApplication(ctx, owner, applied.Id); checkErr != nil {
			return checkErr
		}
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
	choice, err := driver.reviewDecision(ctx, req, assessed, owner.Obligation, owner.Expectation, obs, applied)
	if err != nil {
		return driver.reviewError(ctx, owner, applied.Id, err)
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
	return driver.fileReview(ctx, owner, req, choice, result, records)
}

func (driver *runDriver) reviewError(ctx context.Context, owner proof.Ownership, id string, err error) error {
	if _, rejected := errors.AsType[*TaskAssessmentError](err); rejected {
		if checkErr := driver.checkApplication(ctx, owner, id); checkErr != nil {
			return checkErr
		}
	}
	return err
}

func (driver *runDriver) fileReview(
	ctx context.Context,
	owner proof.Ownership,
	req, choice, result *proof.Record,
	records []*proof.Record,
) error {
	// Inspect inputs outside the write lock. A concurrent detach can invalidate
	// this application while the model is answering. Discard the answer only
	// after the locked ownership refresh confirms that membership is gone.
	// A separate reviewer must recheck the committed application after
	// answering. A joint assessment just completed its post-model check.
	var checkErr error
	if len(records) == 0 {
		checkErr = driver.checkApplication(ctx, owner, req.GetRequest().GetReview().ApplicabilityId)
	}
	defer driver.host.lockChange(req.Scope.Change)()
	err := driver.appendAssessment(ctx, owner, checkErr, append(records, req, choice, result))
	if errors.Is(err, errReceiverDetached) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("file verdict: %w", err)
	}
	return driver.stageVerdict(ctx, owner, req.Id, req.GetRequest().GetReview().ApplicabilityId, result)
}

// The caller holds the change lock. Refresh even for a refusal so that a
// detached receiver cannot interrupt delivery to the remaining owners.
func (driver *runDriver) appendAssessment(
	ctx context.Context, owner proof.Ownership, checkErr error, records []*proof.Record,
) error {
	if driver.work.WorkID != "" {
		// A detach may have committed while the model was reviewing.
		current := *driver
		if refreshErr := current.refresh(ctx); refreshErr != nil {
			return refreshErr
		}
		if !slices.ContainsFunc(current.work.Owners, func(live proof.Ownership) bool {
			return proto.Equal(live.Receiver, owner.Receiver) && live.Request.Id == owner.Request.Id
		}) {
			return errReceiverDetached
		}
	}
	if checkErr != nil {
		return checkErr
	}
	event, err := driver.event(ctx, records...)
	if err != nil {
		return err
	}
	_, err = driver.host.Ledger.AppendAuthorizedProofs(ctx, driver.auth.Access, event.Write)
	if err != nil {
		return fmt.Errorf("append assessment: %w", err)
	}
	return nil
}

// A restart may find a durable review without its progress pointer.
func (driver *runDriver) stageVerdict(
	ctx context.Context,
	owner proof.Ownership,
	request, application string,
	result *proof.Record,
) error {
	if !proto.Equal(result.GetResult().GetReview().GetReceiver(), owner.Receiver) {
		return proof.ErrIntegrity
	}
	return driver.recordReceiver(ctx, proof.StageProgress{
		Obligation:    owner.Receiver.Obligation,
		Disposition:   proof.Settled,
		RequestID:     request,
		DecisionID:    result.GetResult().DecisionId,
		ApplicationID: application,
		VerdictID:     result.Id,
		Explanation:   result.Reason,
	})
}

func (driver *runDriver) recordReceiver(ctx context.Context, progress proof.StageProgress) error {
	progress.Key = driver.auth.Access.Stage
	if progress.Key.Key() == "" || driver.work.WorkID == "" {
		// Unbound consumers inspect their own application receipts directly.
		return nil
	}
	ledger, ok := driver.host.Ledger.(interface {
		RecordProofReceiver(context.Context, proof.RunAuthority, proof.StageProgress) error
	})
	if !ok {
		return proof.ErrUnavailable
	}
	if err := ledger.RecordProofReceiver(ctx, driver.auth, progress); err != nil {
		return fmt.Errorf("record proof receiver: %w", err)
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
	assessed *v1.ProofRecord_Verdicts,
	citations ...*proof.Record,
) (*proof.Record, error) {
	if assessed != nil {
		choice := reviewChoice(req, assessed)
		choice.Uncertainties = assessed.GetAssertion().GetUncertainties()
		return choice, nil
	}
	stage := driver.auth.Access.Stage.Stage
	if !commandStage(stage) {
		if driver.integratedRelease() {
			// A release application is only ever committed with its integrated verdict. A separate review here
			// would settle a release claim without the integrated review.
			return nil, fmt.Errorf("release verdict %s outside the integrated review: %w", req.Id, proof.ErrUnavailable)
		}
		return driver.decide(ctx, req, citations...)
	}
	reviewer, ok := driver.host.Services.Model.(taskCommandReviewer)
	if !ok {
		return nil, proof.ErrUnavailable
	}
	driver.explainRejection(ctx, req, req)
	pair, err := reviewer.ReviewTaskCommand(ctx, driver.auth, req)
	if rejected := driver.rejectedReview(req, err); rejected != nil {
		return nil, rejected
	}
	if err != nil {
		return nil, fmt.Errorf("review %s: %w", stage, err)
	}
	return reviewChoice(req, pair), nil
}

// explainRejection tells the request about to be asked why the last return for the same review was rejected.
func (driver *runDriver) explainRejection(ctx context.Context, asked, review *proof.Record) {
	previous, found := ctx.Value(taskAssessmentKey{}).(*TaskAssessmentError)
	if !found || !previous.matches(driver.auth.Access.Stage.Stage, review) {
		return
	}
	asked.Reason += fmt.Sprintf(" The previous proposal for this observation failed assessment: %q. "+
		"Reassess the cited report. Correct the return or explain a failure, conflict or missing evidence. "+
		"Keep all unresolved doubts explicit.", previous.Issue)
}

// rejectedReview is the correction a Task's command review needs, or nil for any other result.
func (driver *runDriver) rejectedReview(review *proof.Record, err error) error {
	stage := driver.auth.Access.Stage.Stage
	issue := rejectedAssessment(err)
	if issue == "" || !commandStage(stage) {
		return nil
	}
	return &TaskAssessmentError{Stage: stage, Request: review.Id,
		Observations: review.GetRequest().GetReview().GetObservationIds(), Issue: issue}
}

func rejectedAssessment(err error) string {
	if issue, ok := errors.AsType[*proof.CommandAssessmentError](err); ok {
		return issue.Error()
	}
	if step, failed := errors.AsType[*WitnessStepError](err); failed && step.End == stepLoopEndChecksFailed {
		return step.Error()
	}
	return ""
}

func reviewChoice(req *proof.Record, pair *v1.ProofRecord_Verdicts) *proof.Record {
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
	return choice
}

// recoveryIdentity names one judgment. The first judgment on an attempt keeps the identity it always had. A judgment
// after a committed resume or lost names that judgment, so the same cause, state and observations file as a new
// request instead of colliding with the earlier one. The earlier ledger is never rewritten.
func recoveryIdentity(work proof.RunWork, cause string, observed []string) string {
	parts := []string{work.Source.RequestID, work.State, cause, fmt.Sprint(observed)}
	if work.Judgment != nil {
		parts = append(parts, work.Judgment.Id)
	}
	return "recover-" + signalIdentity(parts...)
}

// priorJudgment tells the model what it committed earlier on this attempt, in its own words. Nothing is added when no
// judgment has been committed, so a first judgment's request is unchanged.
func priorJudgment(work proof.RunWork) string {
	prior := work.Judgment
	if prior == nil {
		return ""
	}
	return fmt.Sprintf(
		"Earlier judgment %s on this attempt committed %s: %s ",
		prior.Id,
		prior.GetDecision().GetRecovery().GetAction(),
		prior.Reason,
	)
}

func observedValue[T int32 | bool](value *T) string {
	if value == nil {
		return "unreported"
	}
	return fmt.Sprint(*value)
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
		fmt.Fprintf(
			&b,
			"\n%s attempt %s %s exit=%s timeout=%s truncated=%t",
			record.Id,
			o.GetAttemptId(),
			o.GetIntegrity(),
			observedValue(o.ExitCode),
			observedValue(o.TimedOut),
			o.Truncated,
		)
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

func (h *ProofCoordinator) reconcileRetired(ctx context.Context) {
	if h.sweepRetired == nil {
		return
	}
	if err := h.sweepRetired(context.WithoutCancel(ctx)); err != nil {
		logger := h.Logger
		if logger == nil {
			logger = slog.Default()
		}
		logger.WarnContext(ctx, "retired capture reconciliation pending", "err", err)
	}
}

func (h *ProofCoordinator) afterDetach(ctx context.Context, retired *bool) {
	if *retired {
		h.reconcileRetired(ctx)
	}
}
