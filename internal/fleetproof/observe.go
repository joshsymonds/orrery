package fleetproof

import (
	"context"
	"slices"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/joshsymonds/orrery/internal/fleet"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

func (run *exerciseRun) gap(code string) {
	if !slices.Contains(run.evidence.GapCodes, code) {
		run.evidence.GapCodes = append(run.evidence.GapCodes, code)
	}
}

func (run *exerciseRun) collect(ctx context.Context) error {
	var reconciled *v1.ProofObservation
	more := true
	for {
		fresh := run.snapshot(ctx)
		if run.target != nil && !run.interventionSettled {
			fact, err := run.Disposable.LookupIntervention(ctx, *run.target)
			run.recordInterruption(fact, err)
			if run.interventionSettled {
				reconciled = run.seen[fact.ObservationId]
			}
		}
		if !more { // The final snapshot is read-only.
			break
		}
		if fresh && !run.recovery {
			if err := run.measured(ctx); err != nil {
				return err
			}
			if err := run.loss(ctx); err != nil {
				return err
			}
		}
		more = run.next(ctx)
		if ctx.Err() != nil {
			return ErrUnpublished
		}
	}
	run.finish(ctx, reconciled)
	return nil
}

func (run *exerciseRun) finish(ctx context.Context, reconciled *v1.ProofObservation) {
	for _, work := range run.order {
		if work.uncertain {
			run.gap("submission-uncertain")
		}
		if work.history == nil {
			run.gap("history-missing")
			continue
		}
		run.evidence.Histories = append(run.evidence.Histories, work.history)
	}
	if run.feedback == "" {
		run.gap("feedback-missing")
	}
	if !run.interventionSettled || (reconciled != nil && !run.orderInterruption(reconciled)) {
		run.gap("loss-unconfirmed")
	}
	if !run.current(ctx) {
		run.gap("deployment-changed")
	}
}

func (run *exerciseRun) snapshot(ctx context.Context) bool {
	facts, err := run.Observer.Observe(ctx, run.evidence.ExerciseId)
	fresh := err == nil
	if !fresh {
		run.gap("observation-read-failed")
	}
	for _, fact := range facts {
		if !run.observe(fact) {
			fresh = false
		}
	}
	for _, work := range run.order {
		if work.WorkloadID == run.Program.Repeat && run.feedback == "" {
			continue
		}
		if !run.readHistory(ctx, work) {
			fresh = false
		}
	}
	return fresh
}

func (run *exerciseRun) observe(fact *v1.ProofObservation) bool {
	if fact.GetObservationId() == "" || fact.Provenance != run.Provenance || fact.Source == 0 ||
		!fact.Observed.IsValid() {
		run.gap("invalid-observation")
		return false
	}
	if seen := run.seen[fact.ObservationId]; seen != nil {
		if proto.Equal(fact, seen) {
			return true
		}
		run.gap("observation-conflict")
		return false
	}
	owned := proto.CloneOf(fact)
	run.seen[fact.ObservationId] = owned
	run.evidence.Observations = append(run.evidence.Observations, owned)
	return true
}

func (run *exerciseRun) readHistory(ctx context.Context, work *job) bool {
	if work.uncertain {
		found, err := run.Admission.Reconcile(ctx, work.Occurrence)
		if err != nil || !work.matches(found) {
			return false
		}
		work.uncertain = false
	}
	journal, err := run.Observer.ReadFleetHistory(ctx, work.RequestID)
	if err != nil {
		run.gap("history-read-failed")
		return false
	}
	if !work.matches(journal.Request) || journal.ValidateLinks() != nil || !extends(work.history, journal) {
		run.gap("history-conflict")
		return false
	}
	request := proto.CloneOf(journal.Request)
	history := &v1.ProofHistory{
		WorkloadId: work.WorkloadID,
		QueueId:    run.QueueID,
		RequestId:  request.RequestId,
		Arrived:    request.Arrived,
		Keys:       request.Keys,
		Reproduces: request.Reproduces,
		Origin:     request.Origin,
		OriginOnly: proto.Bool(
			request.OriginOnly,
		),
		Pins:             request.Pins,
		Minimum:          request.Minimum,
		Estimate:         request.Estimate,
		InvocationSha256: work.profile.InvocationSha256,
		Source:           v1.ProofSource_PROOF_SOURCE_JOURNAL,
		Observed:         timestamppb.New(run.Now()),
	}
	for _, record := range journal.Records {
		history.Records = append(history.Records, proto.CloneOf(record))
	}
	if work.WorkloadID == run.Program.Repeat {
		history.PreviousRequestId = run.jobs[run.Program.Compatible].RequestID
		history.FeedbackId = run.feedback
	}
	work.history = history
	return true
}

// The ordinary requester may update advisory estimates, not pins or floors.
func (work *job) matches(found *fv.FleetRequest) bool {
	if found == nil {
		return false
	}
	want := proto.CloneOf(work.request)
	if !work.arrival.IsZero() {
		want.Arrived = timestamppb.New(work.arrival)
	}
	want.Estimate = found.Estimate
	return proto.Equal(want, found)
}

func extends(previous *v1.ProofHistory, journal fleet.History) bool {
	if previous == nil {
		return true
	}
	return len(previous.Records) <= len(journal.Records) && proto.Equal(previous.Estimate, journal.Request.Estimate) &&
		slices.EqualFunc(
			previous.Records,
			journal.Records[:len(previous.Records)],
			func(left, right *fv.FleetRecord) bool {
				return proto.Equal(left, right)
			},
		)
}

func (run *exerciseRun) accepted(history *v1.ProofHistory, feedback string) bool {
	var result string
	for _, record := range history.Records {
		if record.RecordId == feedback {
			result = record.GetFeedback().GetResultId()
		}
	}
	for _, fact := range slices.Backward(run.evidence.Observations) {
		acceptance := fact.GetAcceptance()
		if fact.Source == v1.ProofSource_PROOF_SOURCE_ORIGIN && fact.RequestId == history.RequestId &&
			acceptance.GetResultId() == result && result != "" {
			return acceptance.GetAccepted() && acceptance.Late != nil && !*acceptance.Late &&
				acceptance.EffectUncertain != nil && !*acceptance.EffectUncertain
		}
	}
	return false
}

func (run *exerciseRun) loss(ctx context.Context) error {
	if run.target != nil {
		return nil
	}
	work := run.jobs[run.Program.Loss]
	target := run.candidate(work)
	if target == nil || !run.rechecked(ctx, work) {
		return nil
	}
	if err := run.intent(".loss", target); err != nil {
		return err
	}
	run.target = target
	fact, err := run.Disposable.Interrupt(ctx, *target)
	run.recordInterruption(fact, err)
	return nil
}

// A candidate is not authority. This merely identifies a live journal attempt
// in the most recent list; the operator must independently fence the effect.
func (run *exerciseRun) candidate(work *job) *Intervention {
	var attempt, lease *fv.FleetRecord
	for _, record := range work.history.GetRecords() {
		switch {
		case record.GetLease() != nil:
			lease, attempt = record, nil
		case record.GetAttempt() != nil:
			attempt = record
		case record.GetResult() != nil:
			attempt = nil
		}
	}
	if attempt == nil || !lease.GetLease().Expires.IsValid() || !run.Now().Before(lease.GetLease().Expires.AsTime()) {
		return nil
	}
	owner := attempt.GetAttempt()
	for _, fact := range slices.Backward(run.evidence.Observations) {
		if !providerList(fact) {
			continue
		}
		if !singleSpot(fact, owner.Machine, run.Now()) {
			return nil
		}
		return &Intervention{
			Occurrence:     work.Occurrence,
			InterventionID: "loss-" + fingerprint([]byte(work.ExerciseID)),
			FenceID:        fact.ObservationId,
			LeaseID:        owner.LeaseId,
			GrantID:        owner.GrantId,
			HolderID:       owner.HolderId,
			AttemptID:      attempt.RecordId,
			Machine:        proto.CloneOf(owner.Machine),
			InstanceID:     fact.GetProvider().Instances[0].InstanceId,
		}
	}
	return nil
}

func providerList(fact *v1.ProofObservation) bool {
	return fact.GetSource() == provider && fact.GetProvider().GetAction() == "list"
}

func singleSpot(fact *v1.ProofObservation, machine *fv.FleetMachine, now time.Time) bool {
	list := fact.GetProvider()
	if !list.GetListSucceeded() || list.Uncertain == nil || *list.Uncertain || len(list.Instances) != 1 ||
		!fact.ValidUntil.IsValid() || now.Before(fact.Observed.AsTime()) || !now.Before(fact.ValidUntil.AsTime()) {
		return false
	}
	instance := list.Instances[0]
	return instance.GetInstanceId() != "" && instance.GetSpot() && instance.Pending != nil && !*instance.Pending &&
		instance.Uncertain != nil && !*instance.Uncertain && proto.Equal(machine, instance.Machine)
}

func (run *exerciseRun) recordInterruption(fact *v1.ProofObservation, err error) {
	target := run.target
	if fact == nil {
		return
	}
	operation := fact.GetIntervention()
	if !run.observe(fact) || err != nil {
		return
	}
	if fact.Source != v1.ProofSource_PROOF_SOURCE_OPERATOR ||
		operation.GetInterventionId() != target.InterventionID || operation.FenceId != target.FenceID ||
		fact.RequestId != target.RequestID || fact.AttemptId != target.AttemptID || fact.InstanceId != target.InstanceID ||
		fact.LeaseId != target.LeaseID || fact.HolderId != target.HolderID || fact.GrantId != target.GrantID ||
		!proto.Equal(fact.Machine, target.Machine) {
		return
	}
	run.interventionSettled = confirmedLoss(operation)
}

// Lookup time is not effect time. Wait for the final snapshot so recovery can
// supply the original list even after the operator has confirmed the loss.
func (run *exerciseRun) orderInterruption(report *v1.ProofObservation) bool {
	fence := run.seen[run.target.FenceID]
	if !providerList(fence) || !singleSpot(fence, run.target.Machine, report.Observed.AsTime()) ||
		fence.GetProvider().Instances[0].InstanceId != run.target.InstanceID {
		return false
	}
	// Both pointers are the owned, deduplicated observations from observe.
	// Move only the report; even conflicting provider facts retain their order.
	facts := run.evidence.Observations
	from := slices.Index(facts, report)
	facts = slices.Delete(facts, from, from+1)
	run.evidence.Observations = slices.Insert(facts, slices.Index(facts, fence)+1, report)
	return true
}

func confirmedLoss(op *v1.ProofIntervention) bool {
	return op.GetInterrupted() && op.GetAuthorized() && op.GetOwned() && op.GetDisposable() &&
		op.OtherWork != nil && !*op.OtherWork && op.CollectionPending != nil && !*op.CollectionPending &&
		op.OccupancyUncertain != nil && !*op.OccupancyUncertain && op.EffectUncertain != nil && !*op.EffectUncertain
}

func (run *exerciseRun) next(ctx context.Context) bool {
	more, err := run.Next(ctx, run.evidence.ExerciseId)
	if err != nil {
		run.gap("collection-stopped")
		return false
	}
	return more
}
