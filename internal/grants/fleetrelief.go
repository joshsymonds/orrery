package grants

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/joshsymonds/orrery/internal/fleet"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// FleetRunReader reads the live adapter's ownership and restart authority, not
// the judge's projection or the requester's opinion of its own safety.
type FleetRunReader func(context.Context, string) (fleet.RunningAttempt, error)

// SameFleetAttempt compares identities by value, including after decoding a snapshot.
func SameFleetAttempt(a, b fleet.AttemptFence) bool {
	return a.RequestID != "" && a.RequestID == b.RequestID && a.GrantID != "" && a.GrantID == b.GrantID &&
		a.AttemptID != "" && a.AttemptID == b.AttemptID && a.LeaseID != "" && a.LeaseID == b.LeaseID &&
		a.HolderID != "" && a.HolderID == b.HolderID && a.Machine.GetMachineId() != "" &&
		a.Machine.GetIncarnation() != "" && proto.Equal(a.Machine, b.Machine)
}

// FleetSelection is the queue's exact candidate, with its fresh hard check.
// The resource names come from the bound profile, not the action.
type FleetSelection struct {
	Target    fleet.RequestVersion
	Project   string
	Placement fleet.Placement
	Resources []string
	Hard      fleet.Check
}

func (s FleetSelection) matches(scope fleet.HoldScope) bool {
	return (scope.Project == "" || scope.Project == s.Project) &&
		(scope.RequestID == "" || scope.RequestID == s.Target.RequestID) &&
		(scope.Machine == nil || proto.Equal(scope.Machine, s.Placement.Destination)) &&
		(scope.Member == nil || slices.Contains(s.Placement.Members, *scope.Member)) &&
		(scope.DeviceID == "" || slices.Contains(s.Placement.DeviceIDs, scope.DeviceID)) &&
		(scope.Resource == "" || slices.Contains(s.Resources, scope.Resource))
}

// CheckHolds is an additional veto at reservation and use, never a grant. Only
// the exceptions of this particular admission decision travel to BeforeStart.
func (s FleetSelection) CheckHolds(state store.FleetRestore, actions []fleet.Action) error {
	if !s.Hard.Satisfied || s.Target.RequestID == "" || s.Target.Revision <= 0 || s.Target.Sequence <= 0 {
		return fmt.Errorf("fleet selection is not bound and feasible: %w", fleet.ErrStaleRuling)
	}
	return s.checkScopes(state, actions)
}

func (s FleetSelection) checkScopes(state store.FleetRestore, actions []fleet.Action) error {
	for _, member := range s.Placement.Members {
		for _, hold := range state.OperatorHolds {
			if (hold.Host == "" || hold.Host == member.Host) && hold.Member == member.Name {
				return fmt.Errorf("operator holds %s on %s: %w", member.Name, member.Host, fleet.ErrStaleRuling)
			}
		}
	}
	for _, hold := range state.Holds {
		if s.matches(hold.Scope) && !s.excepted(hold.ID, actions) {
			return fmt.Errorf("active Warden hold %s: %w", hold.ID, fleet.ErrStaleRuling)
		}
	}
	return nil
}

func (s FleetSelection) excepted(id string, actions []fleet.Action) bool {
	return slices.ContainsFunc(actions, func(action fleet.Action) bool {
		return action.Kind == fleet.Exception && action.HoldID == id && action.Target != nil &&
			*action.Target == s.Target && strings.TrimSpace(action.Reason) != ""
	})
}

func validReliefScope(scope *fleet.HoldScope) bool {
	if scope == nil || (scope.Machine != nil && (scope.Machine.MachineId == "" || scope.Machine.Incarnation == "")) {
		return false
	}
	if m := scope.Member; m != nil && (m.Host == "" || m.Name == "" || m.Pool == "") {
		return false
	}
	narrow := scope.Project != "" || scope.RequestID != "" || scope.Machine != nil || scope.Member != nil ||
		scope.Resource != "" || scope.DeviceID != ""
	return scope.Fleet != narrow
}

func (b *Broker) reliefHead(ctx context.Context) (store.FleetRestore, error) {
	if !b.Ruled() || b.rulings.Journal == nil {
		return store.FleetRestore{}, fleet.ErrRulingsUnavailable
	}
	select {
	case <-b.done:
		return store.FleetRestore{}, ErrClosed
	default:
	}
	state, err := b.rulings.Journal.RestoreFleet(ctx)
	if err != nil {
		return state, fmt.Errorf("read relief head: %w", err)
	}
	return state, nil
}

// CommitFleetRelief completes the queue's already validated, uncommitted
// transaction. Supply one hard-checked selection per proposed reservation.
// Never dispatch a restored claim: only this transaction's winners may stop.
func (b *Broker) CommitFleetRelief(
	ctx context.Context,
	tx store.FleetCommit,
	current FleetRunReader,
	selections ...FleetSelection,
) error {
	state, err := b.reliefHead(ctx)
	if err != nil {
		return err
	}
	decision := tx.Decision
	if !reliefHeadMatches(state.Generation, tx) {
		return fleet.ErrStaleRuling
	}
	tx.ExpectedGeneration = &state.Generation
	first := len(tx.Claims)
	for index, action := range decision.Batch.Actions {
		if err = b.stageRelief(ctx, state, &tx, action, index, current); err != nil {
			return fmt.Errorf("relief action %d: %w", index, err)
		}
	}
	if checkErr := checkReliefSelections(state, tx, selections); checkErr != nil {
		return checkErr
	}
	if err = b.rulings.Journal.CommitFleet(ctx, tx); err != nil {
		return fmt.Errorf("commit fleet relief: %w", err)
	}
	if len(tx.LiftIDs)+len(tx.Holds) != 0 && b.rulings.Notify != nil {
		b.rulings.Notify(ctx, fleet.Distress)
	}
	var stops []error
	for _, claim := range tx.Claims[first:] {
		stops = append(stops, b.dispatchShed(ctx, claim, current))
	}
	return errors.Join(stops...)
}

func reliefHeadMatches(generation int64, tx store.FleetCommit) bool {
	decision := tx.Decision
	return decision != nil && decision.ID != "" && !decision.Decided.IsZero() &&
		decision.Batch.Snapshot.Generation == generation && (tx.ExpectedGeneration == nil || *tx.ExpectedGeneration == generation)
}

func checkReliefSelections(state store.FleetRestore, tx store.FleetCommit, selections []FleetSelection) error {
	if len(selections) != len(tx.Reserve) {
		return fleet.ErrStaleRuling
	}
	state.Holds = slices.Concat(state.Holds, tx.Holds)
	actions := tx.Decision.Batch.Actions
	for _, selection := range selections {
		if err := selection.CheckHolds(state, actions); err != nil {
			return err
		}
	}
	for _, action := range actions {
		if action.Kind == fleet.Exception && !slices.ContainsFunc(selections, func(s FleetSelection) bool {
			return action.Target != nil && s.Target == *action.Target &&
				slices.ContainsFunc(state.Holds, func(h fleet.WardenHold) bool {
					return h.ID == action.HoldID && s.matches(h.Scope)
				})
		}) {
			return fmt.Errorf("exception needs matching admission: %w", fleet.ErrStaleRuling)
		}
	}
	return nil
}

func stageWardenHold(tx *store.FleetCommit, action fleet.Action, id string) error {
	decision := tx.Decision
	if !validReliefScope(action.Scope) || action.NextLook == nil || !action.NextLook.After(decision.Decided) {
		return fleet.ErrStaleRuling
	}
	tx.Holds = append(tx.Holds, fleet.WardenHold{ID: action.HoldID, DecisionID: decision.ID,
		Scope: *action.Scope, Reason: action.Reason, LookID: id})
	tx.Reasons = append(tx.Reasons, reliefReason(id, action, decision.Decided, *action.NextLook))
	return nil
}

func (b *Broker) stageRelief(ctx context.Context, state store.FleetRestore, tx *store.FleetCommit,
	action fleet.Action, index int, current FleetRunReader,
) error {
	switch action.Kind {
	case fleet.Hold, fleet.Lift, fleet.Shed, fleet.Exception:
	default:
		return nil // Handled by the queue or incident driver.
	}
	if strings.TrimSpace(action.HoldID) == "" || strings.TrimSpace(action.Reason) == "" ||
		slices.Contains(tx.LiftIDs, action.HoldID) {
		return fleet.ErrStaleRuling
	}
	holds := slices.Concat(state.Holds, tx.Holds)
	at := slices.IndexFunc(holds, func(h fleet.WardenHold) bool { return h.ID == action.HoldID })
	decision := tx.Decision
	id := fmt.Sprintf("relief/%s/%d", decision.ID, index)
	if (at < 0) != (action.Kind == fleet.Hold) {
		return fleet.ErrStaleRuling
	}
	switch action.Kind {
	case fleet.Hold:
		return stageWardenHold(tx, action, id)
	case fleet.Lift:
		return stageWardenLift(tx, action, id, at < len(state.Holds))
	case fleet.Shed:
		return b.stageShed(ctx, state, tx, holds[at], action, id, current)
	default: // Exception: the selection and hard checks follow staging.
		if action.Target == nil || !slices.ContainsFunc(state.Queue, func(q store.FleetQueueEntry) bool {
			return q.Diagnostic == nil && q.Version == *action.Target
		}) {
			return fleet.ErrStaleRuling
		}
		return nil
	}
}

func stageWardenLift(tx *store.FleetCommit, action fleet.Action, id string, restored bool) error {
	decision := tx.Decision
	if !restored || slices.ContainsFunc(decision.Batch.Actions, func(other fleet.Action) bool {
		return (other.Kind == fleet.Shed || other.Kind == fleet.Exception) && other.HoldID == action.HoldID
	}) {
		return fleet.ErrStaleRuling
	}
	tx.LiftIDs = append(tx.LiftIDs, action.HoldID)
	tx.Reasons = append(tx.Reasons, reliefReason(id, action, decision.Decided, decision.Decided))
	return nil
}

func reliefReason(id string, action fleet.Action, raised, due time.Time) fleet.Reason {
	return fleet.Reason{ID: id, IncidentID: action.HoldID, Lane: fleet.Distress, Raised: raised,
		Due: due, Cause: string(action.Kind), Explanation: action.Reason}
}

// reliefOwner resolves the last lease and attempt, not merely a matching name
// somewhere in history. Release and result both invalidate earlier ownership.
type reliefOwner struct {
	entry                 store.FleetQueueEntry
	grant                 store.GrantRow
	board, lease, attempt *fleetv1.FleetRecord
}

func reliefOwnership(state store.FleetRestore, fence fleet.AttemptFence) (reliefOwner, error) {
	var owner reliefOwner
	for _, entry := range state.Queue {
		if entry.Version.RequestID == fence.RequestID && entry.Diagnostic == nil {
			owner.entry = entry
		}
	}
	for _, grant := range state.Grants {
		if grant.ID == fence.GrantID {
			owner.grant = grant
		}
	}
	for _, history := range state.Histories {
		if history.Request.GetRequestId() != fence.RequestID ||
			int64(len(history.Records)) != owner.entry.Version.Sequence {
			continue
		}
		if err := history.ValidateLinks(); err != nil {
			return owner, fmt.Errorf("invalid relief history: %w", err)
		}
		owner.readHistory(history)
	}
	lease := owner.lease.GetLease()
	actual := fleet.AttemptFence{
		RequestID: owner.entry.Version.RequestID,
		GrantID:   owner.grant.ID,
		LeaseID:   owner.lease.GetRecordId(),
		AttemptID: owner.attempt.GetRecordId(),
		HolderID:  lease.GetHolderId(),
		Machine:   lease.GetMachine(),
	}
	if !SameFleetAttempt(fence, actual) || lease.GetGrantId() != fence.GrantID || lease.GetReleased() {
		return owner, fleet.ErrStaleRuling
	}
	return owner, nil
}

func (o *reliefOwner) readHistory(history fleet.History) {
	for _, record := range history.Records {
		switch {
		case record.GetBoard() != nil:
			o.board = record
		case record.GetLease() != nil:
			o.lease, o.attempt = record, nil
		case record.GetAttempt() != nil:
			o.attempt = record
		case record.GetResult() != nil:
			o.attempt = nil
		}
	}
}

func (o *reliefOwner) selection() FleetSelection {
	lease := o.lease.GetLease()
	placement := fleet.Placement{Destination: lease.Machine, DeviceIDs: lease.DeviceIds}
	for _, member := range o.grant.Members {
		placement.Members = append(
			placement.Members,
			fleet.Member{Host: member.Host, Pool: member.Pool, Name: member.Member},
		)
	}
	return FleetSelection{
		Target:    o.entry.Version,
		Project:   o.grant.Project,
		Placement: placement,
		Resources: lease.Resources,
	}
}

func liveShed(ctx context.Context, current FleetRunReader, victim fleet.AttemptFence) error {
	run, err := current(ctx, victim.GrantID)
	if err != nil {
		return fmt.Errorf("read current fleet run: %w", err)
	}
	if !SameFleetAttempt(run.Use.Attempt, victim) || !run.Restartable || run.EffectUncertain || run.Started.IsZero() {
		return fmt.Errorf("no current restartable attempt %s: %w", victim.AttemptID, fleet.ErrStaleRuling)
	}
	return nil
}

func (b *Broker) stageShed(ctx context.Context, state store.FleetRestore, tx *store.FleetCommit,
	hold fleet.WardenHold, action fleet.Action, id string, current FleetRunReader,
) error {
	if action.Victim == nil || current == nil || b.rulings.Stop == nil {
		return fleet.ErrRulingsUnavailable
	}
	victim := *action.Victim
	owner, err := reliefOwnership(state, victim)
	if err != nil {
		return err
	}
	if !owner.selection().matches(hold.Scope) ||
		slices.ContainsFunc(slices.Concat(state.Claims, tx.Claims), func(c fleet.AttemptClaim) bool {
			return c.Attempt.AttemptID == victim.AttemptID
		}) {
		return fleet.ErrStaleRuling
	}
	ref := tx.Decision.Batch.Snapshot
	seen, err := b.rulings.Journal.ReadFleetSnapshot(ctx, ref.ID)
	if err != nil {
		return fmt.Errorf("read shed snapshot: %w", err)
	}
	if seen.Snapshot != ref || !slices.ContainsFunc(seen.Running, func(run fleet.RunningAttempt) bool {
		return SameFleetAttempt(run.Use.Attempt, victim) && run.Restartable && !run.EffectUncertain
	}) {
		return fleet.ErrStaleRuling
	}
	if liveErr := liveShed(ctx, current, victim); liveErr != nil {
		return liveErr
	}
	tx.Claims = append(
		tx.Claims,
		fleet.AttemptClaim{ID: id, Cause: action.Reason, Attempt: victim, Claimed: tx.Decision.Decided},
	)
	return nil
}

func (b *Broker) dispatchShed(ctx context.Context, claim fleet.AttemptClaim, current FleetRunReader) error {
	state, err := b.reliefHead(ctx)
	if err != nil {
		return err
	}
	owner, err := unresolvedOwner(state, claim)
	if err != nil {
		return err
	}
	if expires := owner.lease.GetLease().Expires; expires != nil &&
		(!expires.IsValid() || !expires.AsTime().After(b.now())) {
		return fleet.ErrStaleRuling
	}
	if liveErr := liveShed(ctx, current, claim.Attempt); liveErr != nil {
		return liveErr
	}
	outcome, err := b.rulings.Stop(ctx, claim)
	if err != nil {
		return fmt.Errorf("reconcile unresolved fleet claim %s: %w", claim.ID, err)
	}
	if _, managed := managedLease(state, claim.Attempt.LeaseID); managed {
		after, readErr := b.reliefHead(context.WithoutCancel(ctx))
		if readErr != nil {
			return readErr
		}
		if !slices.ContainsFunc(after.Finishes, func(f store.FleetFinish) bool {
			return f.ClaimID == claim.ID && f.AttemptID == claim.Attempt.AttemptID
		}) {
			return fleet.ErrRulingsUnavailable
		}
		return nil
	}
	return b.ResolveFleetClaim(context.WithoutCancel(ctx), claim, outcome)
}

// ClaimFleetEnd is the competing side of the shed fence. Watchdog, cancellation,
// loss and completion must win this write before dispatch or settlement. A
// duplicate, even from the same caller, confers no new authority to act.
func (b *Broker) ClaimFleetEnd(ctx context.Context, claim fleet.AttemptClaim) error {
	if claim.ID == "" || claim.Cause == "" || claim.Claimed.IsZero() {
		return fleet.ErrRulingsUnavailable
	}
	state, err := b.reliefHead(ctx)
	if err != nil {
		return err
	}
	if _, err = reliefOwnership(state, claim.Attempt); err != nil {
		return err
	}
	if slices.ContainsFunc(state.Claims, func(c fleet.AttemptClaim) bool {
		return c.Attempt.AttemptID == claim.Attempt.AttemptID
	}) {
		return fleet.ErrStaleRuling
	}
	tx := store.FleetCommit{ExpectedGeneration: &state.Generation, Claims: []fleet.AttemptClaim{claim}}
	if err = b.rulings.Journal.CommitFleet(ctx, tx); err != nil {
		return fmt.Errorf("claim fleet end: %w", err)
	}
	return nil
}

// ResolveFleetClaim also handles recovery. Supply an observed terminal record
// from the exact attempt. No stop, process lookup by name or launch occurs here.
func (b *Broker) ResolveFleetClaim(ctx context.Context, claim fleet.AttemptClaim, outcome fleet.StopOutcome) error {
	state, err := b.reliefHead(ctx)
	if err != nil {
		return err
	}
	owner, err := unresolvedOwner(state, claim)
	if err != nil {
		return err
	}
	if _, managed := managedLease(
		state,
		claim.Attempt.LeaseID,
	); managed ||
		clientLease(state, claim.Attempt.LeaseID).Valid() {
		// Only the verified receipt may finish this claim, never an
		// independent stop reply or a local stream observation.
		return fleet.ErrStaleRuling
	}
	result := outcome.Result
	if !matchesClaimResult(claim.Attempt, result) {
		return fleet.ErrStaleRuling
	}
	now := b.now()
	tx := owner.finish(claim, outcome, now)
	if b.rulings.joined &&
		(result.EffectUncertain || result.Outcome == fleetv1.FleetOutcome_FLEET_OUTCOME_UNCERTAIN || result.Outcome == fleetv1.FleetOutcome_FLEET_OUTCOME_LOST) {
		tx.Changes[0].State = store.FleetUncertain
	}
	tx.ExpectedGeneration = &state.Generation
	if isShedClaim(state, claim) {
		if resultErr := stageShedResult(&tx, claim, outcome, now); resultErr != nil {
			return resultErr
		}
	}
	if err = b.finishOwned(ctx, tx); err != nil {
		return fmt.Errorf("finish fleet claim %s: %w", claim.ID, err)
	}
	if len(tx.Reoffers) != 0 && b.rulings.Notify != nil {
		b.rulings.Notify(ctx, fleet.Arrival)
	}
	return nil
}

func matchesClaimResult(owner fleet.AttemptFence, result *fleetv1.FleetResult) bool {
	return result.GetAttemptId() == owner.AttemptID && result.GetLeaseId() == owner.LeaseID &&
		proto.Equal(result.GetMachine(), owner.Machine) &&
		result.GetOutcome() != fleetv1.FleetOutcome_FLEET_OUTCOME_UNSPECIFIED
}

func unresolvedOwner(state store.FleetRestore, claim fleet.AttemptClaim) (reliefOwner, error) {
	if !slices.ContainsFunc(state.Claims, func(c fleet.AttemptClaim) bool {
		return c.ID == claim.ID && c.Cause == claim.Cause && SameFleetAttempt(c.Attempt, claim.Attempt)
	}) || slices.ContainsFunc(state.Finishes, func(f store.FleetFinish) bool { return f.ClaimID == claim.ID }) {
		return reliefOwner{}, fleet.ErrStaleRuling
	}
	return reliefOwnership(state, claim.Attempt)
}

func stageShedResult(tx *store.FleetCommit, claim fleet.AttemptClaim, outcome fleet.StopOutcome, now time.Time) error {
	if !slices.ContainsFunc(outcome.Evidence, func(ref *fleetv1.FleetEvidence) bool {
		return ref.GetArtifactId() != "" && ref.GetSha256() != "" && ref.GetSizeBytes() >= 0
	}) {
		return fmt.Errorf("shed %s lacks exit evidence: %w", claim.ID, fleet.ErrRulingsUnavailable)
	}
	if outcome.Result.Outcome != fleetv1.FleetOutcome_FLEET_OUTCOME_INTERRUPTED || outcome.Result.EffectUncertain {
		return nil
	}
	tx.Changes[0].State = "waiting"
	next := tx.Changes[0].Expected
	next.Revision++
	next.Sequence += int64(len(tx.Appends[0].Records))
	tx.Reoffers = []store.FleetReoffer{
		{AttemptID: claim.Attempt.AttemptID, ResultID: tx.Finishes[0].ResultID, Revision: next.Revision},
	}
	tx.Reasons = []fleet.Reason{{ID: claim.ID + "/reoffer", IncidentID: claim.Attempt.RequestID, Lane: fleet.Arrival,
		Raised: now, Due: now, Cause: "reoffer", Explanation: claim.Cause, Request: &next}}
	return nil
}

func isShedClaim(state store.FleetRestore, claim fleet.AttemptClaim) bool {
	for _, decision := range state.Decisions {
		for index, action := range decision.Batch.Actions {
			if action.Kind == fleet.Shed && action.Victim != nil && SameFleetAttempt(*action.Victim, claim.Attempt) &&
				claim.ID == fmt.Sprintf("relief/%s/%d", decision.ID, index) {
				return true
			}
		}
	}
	return false
}

func (o *reliefOwner) finish(claim fleet.AttemptClaim, outcome fleet.StopOutcome, now time.Time) store.FleetCommit {
	victim := claim.Attempt
	recorded := timestamppb.New(now)
	result := &fleetv1.FleetRecord{RequestId: victim.RequestID, RecordId: claim.ID + "/result", Recorded: recorded,
		Evidence: outcome.Evidence, Body: &fleetv1.FleetRecord_Result{Result: outcome.Result}}
	ruling := &fleetv1.FleetRecord{RequestId: victim.RequestID, RecordId: claim.ID + "/release", Recorded: recorded,
		Body: &fleetv1.FleetRecord_Ruling{Ruling: &fleetv1.FleetRuling{
			BoardId:         o.board.RecordId,
			BoardGeneration: o.board.GetBoard().Generation,
			Decision:        fleetv1.FleetDecision_FLEET_DECISION_RELEASE,
			Explanation:     claim.Cause,
		}}}
	lease := proto.CloneOf(o.lease.GetLease())
	lease.RulingId, lease.Released = ruling.RecordId, true
	release := &fleetv1.FleetRecord{RequestId: victim.RequestID, RecordId: claim.ID + "/released", Recorded: recorded,
		SupersedesRecordId: victim.LeaseID, Body: &fleetv1.FleetRecord_Lease{Lease: lease}}
	return store.FleetCommit{
		Appends: []fleet.Append{{RequestID: victim.RequestID, ExpectedSequence: o.entry.Version.Sequence,
			Records: []*fleetv1.FleetRecord{result, ruling, release}}},
		Finishes: []store.FleetFinish{{AttemptID: victim.AttemptID, ClaimID: claim.ID, ResultID: result.RecordId}},
		Changes: []store.FleetChange{
			{Expected: o.entry.Version, State: "finished", PreviousAttemptID: victim.AttemptID},
		},
		Release: []fleet.AttemptFence{victim},
	}
}
