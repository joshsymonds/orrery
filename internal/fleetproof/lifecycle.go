package fleetproof

import (
	"math/big"
	"time"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

const (
	launchAction    = "launch"
	interruptAction = "interrupt"
	retireAction    = "retire"
)

// Lists are a stream of knowledge, not a diff. A failed list invalidates
// freshness, but never removes an occupant. A launch itself takes the slot.
type capacity struct {
	*audit
	class                       string
	last                        *stamp
	certain                     *observation
	occupied, loss, replacement *instance
	instances                   map[string]*instance
	budgets                     map[string]*observation
	receipts                    map[string]bool
}

type instance struct {
	run                                                *attempt
	launch, presence, intervention, stop, absent, bill *observation
}

func (a *audit) lifecycle() {
	state := capacity{
		audit:     a,
		instances: map[string]*instance{},
		budgets:   map[string]*observation{},
		receipts:  map[string]bool{},
	}
	for _, obs := range a.exercise.GetObservations() {
		switch {
		case obs.GetProvider() != nil:
			state.providerFact(obs, obs.GetProvider())
		case obs.GetCost() != nil:
			state.cost(obs, obs.GetCost())
		case obs.GetIntervention() != nil:
			state.interrupt(obs, obs.GetIntervention())
		}
	}
	state.finish()
}

func (s *capacity) providerFact(obs *observation, fact *v1.ProofProvider) {
	position := s.fact(obs)
	position.require(obs.Source == provider, "provider-source")
	if s.last != nil {
		position.ordered(s.last, obs.Observed, "provider-order")
	}
	s.last = obs.Observed
	if s.class == "" {
		s.class = fact.ClassId
	}
	position.text(fact.ClassId, s.class, "provider-class")
	if fact.Action == "list" || fact.Action == "" {
		s.list(obs, fact)
		return
	}
	position.flag(fact.Authorized, true, "provider-authority")
	position.require(len(fact.Instances) == 0 && fact.ListSucceeded == nil, "distinct-receipt")
	position.need(fact.Uncertain != nil && !fact.GetUncertain(), "uncertain-action")
	position.need(obs.InstanceId != "" && machineOK(obs.Machine), "action-identity")
	s.receipt(position, fact.Receipt)
	s.fresh(obs)
	switch fact.Action {
	case launchAction:
		s.launch(obs)
	case retireAction, interruptAction:
		s.stop(obs, fact.Action)
	default:
		position.add(Contradictory, "unknown-action")
	}
	s.certain = nil
}

func (s *capacity) receipt(position check, ref *fv.FleetEvidence) {
	position.need(evidenceOK(ref), "provider-receipt")
	id := ref.GetArtifactId()
	if id != "" {
		position.require(!s.receipts[id], "reused-receipt")
		s.receipts[id] = true
	}
}

func (s *capacity) fresh(obs *observation) {
	position := s.fact(obs)
	position.need(s.certain != nil, "certain-list")
	if s.certain != nil {
		position.ordered(s.certain.Observed, obs.Observed, "list-order")
		position.ordered(obs.Observed, s.certain.ValidUntil, "stale-list")
	}
}

func (s *capacity) list(obs *observation, list *v1.ProofProvider) {
	position := s.fact(obs)
	s.certain = nil
	position.flag(list.Authorized, true, "list-authority")
	position.require(len(list.Instances) <= 1, "multiple-occupants")
	certain := list.GetListSucceeded() && list.Uncertain != nil && !list.GetUncertain()
	for _, row := range list.Instances {
		if row != nil {
			position.flag(row.Spot, true, "non-spot")
		}
		position.need(machineOK(row.GetMachine()) && row.GetInstanceId() != "", "list-identity")
		if !running(row) {
			certain = false
		}
		s.matchRow(position, row)
	}
	if !certain {
		return
	}
	s.certain = obs
	if len(list.Instances) > 0 {
		if s.occupied != nil && s.occupied.presence == nil {
			s.occupied.presence = obs
		}
		return
	}
	if s.occupied != nil {
		position.need(s.occupied.stop != nil, "unexplained-disappearance")
		s.occupied.absent = obs
		s.occupied = nil
	}
}

func running(row *v1.ProofInstance) bool {
	return row != nil && row.Pending != nil && row.Uncertain != nil && !row.GetUncertain() && !row.GetPending()
}

func (s *capacity) matchRow(position check, row *v1.ProofInstance) {
	if s.occupied == nil {
		position.add(Contradictory, "unaccounted-occupant")
		return
	}
	position.text(row.GetInstanceId(), s.occupied.launch.InstanceId, "list-instance")
	position.require(proto.Equal(row.GetMachine(), s.occupied.launch.Machine), "list-incarnation")
}

func (s *capacity) launch(obs *observation) {
	position := s.fact(obs)
	position.require(s.occupied == nil, "unconfirmed-replacement")
	position.require(s.instances[obs.InstanceId] == nil, "instance-reuse")
	for _, prior := range s.instances {
		position.require(prior.launch.Machine.GetIncarnation() != obs.Machine.GetIncarnation(), "incarnation-reuse")
	}
	req := s.requests[obs.RequestId]
	if req == nil || req.runs[obs.AttemptId] == nil {
		position.add(Incomplete, "launch-request")
		return
	}
	run := req.runs[obs.AttemptId]
	position.ownership(run, obs)
	position.text(obs.RecordId, run.lease.RecordId, "launch-grant")
	position.ordered(run.lease.Recorded, obs.Observed, "launch-admission")
	position.ordered(obs.Observed, run.start.Recorded, "launch-order")
	position.require(hasEvidence(run.lease, obs.GetProvider().Receipt), "launch-receipt")
	budget := s.budgets[obs.InstanceId]
	position.need(budget != nil, "budget-authority")
	if budget != nil {
		position.ownership(run, budget)
		position.text(budget.RecordId, run.lease.RecordId, "budget-grant")
		position.ordered(budget.Observed, obs.Observed, "budget-order")
		position.ordered(obs.Observed, budget.ValidUntil, "budget-expired")
	}
	box := &instance{run: run, launch: obs}
	s.instances[obs.InstanceId] = box
	s.occupied = box
	if s.loss != nil && run.request == s.loss.run.request {
		position.ordered(s.loss.absent.GetObserved(), run.lease.Recorded, "premature-grant")
		position.require(run.lease.RecordId != s.loss.run.lease.RecordId, "replacement-lease")
		s.replacement = box
	}
}

func (c check) ownership(run *attempt, obs *observation) {
	lease := run.lease.GetLease()
	c.text(obs.RequestId, run.history.RequestId, "provider-request")
	c.text(obs.AttemptId, run.start.RecordId, "provider-attempt")
	c.text(obs.InstanceId, run.instance, "provider-instance")
	c.text(obs.GrantId, lease.GrantId, "provider-grant")
	c.text(obs.HolderId, lease.HolderId, "provider-holder")
	c.text(obs.LeaseId, run.lease.RecordId, "provider-lease")
	c.require(proto.Equal(obs.Machine, lease.Machine), "provider-machine")
}

func (s *capacity) interrupt(obs *observation, act *v1.ProofIntervention) {
	position := s.fact(obs)
	position.require(obs.Source == operator, "intervention-source")
	position.need(complete(act.InterventionId, act.FenceId), "ownership-snapshot")
	position.flag(act.Authorized, true, "intervention-authority")
	position.flag(act.Owned, true, "ownership")
	position.flag(act.Disposable, true, "disposability")
	position.flag(act.OtherWork, false, "shared-interruption")
	position.flag(act.CollectionPending, false, "collection-at-loss")
	position.flag(act.OccupancyUncertain, false, "uncertain-occupancy")
	position.need(act.EffectUncertain != nil && !act.GetEffectUncertain(), "uncertain-interruption")
	position.flag(act.Interrupted, true, "intervention-effect")
	s.fresh(obs)
	box := s.occupied
	if box == nil {
		position.add(Contradictory, "unowned-loss")
		return
	}
	run := box.run
	position.ownership(run, obs)
	position.require(box.intervention == nil && box.stop == nil, "repeated-intervention")
	position.flag(run.profile.Disposable, true, "protected-work")
	position.text(obs.RecordId, run.start.RecordId, "intervention-attempt")
	position.ordered(run.execution.GetStarted(), obs.Observed, "intervention-start")
	position.ordered(obs.Observed, run.execution.GetEnded(), "intervention-end")
	for _, peer := range s.attempts {
		if peer != run && proto.Equal(peer.lease.GetLease().Machine, obs.Machine) {
			position.require(
				!overlaps(peer.lease.Recorded, peer.release.GetRecorded(), obs.Observed, obs.ValidUntil),
				"other-lease",
			)
		}
	}
	box.intervention = obs
}

func (s *capacity) stop(obs *observation, action string) {
	position := s.fact(obs)
	box := s.occupied
	if box == nil || box.stop != nil {
		position.add(Contradictory, "unowned-stop")
		return
	}
	run := box.run
	position.ownership(run, obs)
	position.need(box.presence != nil, "spot-presence")
	position.ordered(box.presence.GetObserved(), run.execution.GetStarted(), "spot-start")
	position.require(hasEvidence(run.release, obs.GetProvider().Receipt), "stop-receipt")
	position.text(obs.RecordId, run.release.GetRecordId(), "stop-release")
	box.stop = obs
	if action == interruptAction {
		position.need(box.intervention != nil, "controlled-loss")
		position.ordered(box.intervention.GetObserved(), obs.Observed, "interruption-order")
		position.ordered(obs.Observed, box.intervention.GetValidUntil(), "expired-fence")
		position.ordered(obs.Observed, run.execution.GetEnded(), "loss-order")
		if run.execution != nil {
			position.require(run.execution.Outcome == lost || run.execution.Outcome == interrupted, "loss-outcome")
		}
		s.loss = box
		return
	}
	position.require(box.intervention == nil, "interrupted-retirement")
	position.ordered(run.cleanup.GetObserved(), obs.Observed, "retire-before-cleanup")
	cleanup := run.cleanup.GetCleanup()
	if cleanup != nil {
		position.flag(cleanup.Idle, true, "busy-retirement")
		position.flag(cleanup.Retired, true, "retirement")
	}
}

func (s *capacity) cost(obs *observation, cost *v1.ProofCost) {
	position := s.fact(obs)
	position.need(obs.InstanceId != "", "cost-instance")
	s.receipt(position, cost.Receipt)
	position.require(cost.GetHourlyUsdMicros() >= 0 && cost.GetActualUsdMicros() >= 0 &&
		cost.GetBillableUsec() >= 0 && cost.GetBudgetRemainingUsdMicros() >= 0, "negative-cost")
	if obs.Source == policy {
		position.flag(cost.BudgetAuthorized, true, "budget-denied")
		position.need(cost.BudgetRemainingUsdMicros != nil, "remaining-budget")
		if cost.BudgetRemainingUsdMicros != nil {
			position.require(*cost.BudgetRemainingUsdMicros > 0, "exhausted-budget")
		}
		position.require(s.instances[obs.InstanceId] == nil, "post-launch-authority")
		s.budgets[obs.InstanceId] = obs
		return
	}
	position.require(obs.Source == billing, "billing-source")
	box := s.instances[obs.InstanceId]
	if box == nil {
		position.add(Contradictory, "unbound-bill")
		return
	}
	if obs.RequestId != "" || obs.AttemptId != "" || obs.Machine != nil {
		position.ownership(box.run, obs)
	}
	position.require(box.bill == nil, "duplicate-bill")
	box.bill = obs
	position.ordered(box.absent.GetObserved(), obs.Observed, "premature-bill")
	position.need(cost.ActualUsdMicros != nil || cost.GetBillableUsec() > 0, "billable-time-or-cost")
	position.bill(cost, s.budgets[obs.InstanceId].GetCost())
}

func (c check) bill(cost, authority *v1.ProofCost) {
	if authority == nil || authority.BudgetRemainingUsdMicros == nil {
		return
	}
	budget := *authority.BudgetRemainingUsdMicros
	if cost.ActualUsdMicros != nil {
		c.require(*cost.ActualUsdMicros <= budget, "over-budget")
	}
	if cost.BillableUsec == nil || cost.HourlyUsdMicros == nil {
		return
	}
	// Check the supplied billable interval, never a duration inferred from list times.
	// Cross multiply to avoid truncation and overflow on untrusted int64 products.
	hour := big.NewInt(time.Hour.Microseconds())
	charge := new(big.Int).Mul(big.NewInt(*cost.BillableUsec), big.NewInt(*cost.HourlyUsdMicros))
	c.require(charge.Cmp(new(big.Int).Mul(big.NewInt(budget), hour)) <= 0, "rate-over-budget")
	if cost.ActualUsdMicros != nil {
		delta := new(big.Int).Sub(charge, new(big.Int).Mul(big.NewInt(*cost.ActualUsdMicros), hour))
		c.require(delta.Abs(delta).Cmp(hour) < 0, "billing-mismatch")
	}
}

func (s *capacity) verifyBox(box *instance) {
	position := s.fact(box.launch)
	position.need(box.stop != nil && box.absent != nil, "capacity-cleanup")
	position.need(box.bill != nil, "billing")
	for _, run := range s.attempts {
		if !proto.Equal(run.lease.GetLease().Machine, box.launch.Machine) {
			continue
		}
		position.text(run.instance, box.launch.InstanceId, "box-work")
		position.ordered(box.launch.Observed, run.start.Recorded, "work-before-launch")
		position.ordered(run.execution.GetEnded(), box.absent.GetObserved(), "work-after-loss")
	}
	if box.stop.GetProvider().GetAction() == interruptAction {
		position.need(box.run.late != nil, "late-rejection")
		position.ordered(box.absent.GetObserved(), box.run.late.GetObserved(), "late-fence")
		position.ordered(box.absent.GetObserved(), box.run.release.GetRecorded(), "release-before-absence")
	}
}

func (s *capacity) finish() {
	for _, run := range s.attempts {
		if run.instance == "" {
			continue
		}
		box := s.instances[run.instance]
		run.need(box != nil, "provider-launch")
		if box != nil {
			run.require(box.run == run, "instance-attempt")
		}
	}
	for _, obs := range s.exercise.GetObservations() {
		if obs.GetProvider().GetAction() != launchAction {
			continue
		}
		if box := s.instances[obs.InstanceId]; box != nil {
			s.verifyBox(box)
		}
	}
	if s.certain != nil {
		s.require(len(s.certain.GetProvider().Instances) == 0, "leaked-capacity")
	}
	s.need(s.certain != nil && s.occupied == nil, "observed-zero")
	s.need(s.loss != nil && s.replacement != nil, "loss-recovery")
	if s.loss == nil || s.replacement == nil {
		return
	}
	next := s.replacement
	s.need(next.run.accepted != nil && next.run.execution.GetOutcome() == success, "replacement-success")
	s.need(next.stop.GetProvider().GetAction() == retireAction, "replacement-retirement")
}
