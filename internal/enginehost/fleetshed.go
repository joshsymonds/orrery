package enginehost

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"

	ft "github.com/joshsymonds/orrery/internal/fleettransport"
	"github.com/joshsymonds/orrery/internal/store"

	"github.com/joshsymonds/orrery/internal/fleet"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hostexec"
)

// FleetStopPeer is a dedicated, already connected holder channel (holder.Conn).
// Pin it when registering the run. Never redial by a reusable directory or
// signal a PID on error. Stop waits for the holder's dump-first stop protocol.
type FleetStopPeer interface {
	Session() string
	Stop() error
}

// FleetShedRun binds the authenticated live run to its stop channel and its
// own exit stream. Exit also reports any uncertainty discovered at termination.
type FleetShedRun struct {
	Run  fleet.RunningAttempt
	Peer FleetStopPeer
	Exit func(context.Context) (hostexec.Exit, bool, error)
}

// FleetShed looks up the current registration by grant. Keep stores the exit
// (including the dump) before the managed caller may clear the holder.
type FleetShed struct {
	Lookup func(context.Context, string) (FleetShedRun, error)
	Keep   func(context.Context, fleet.AttemptFence, hostexec.Exit) (*fleetv1.FleetEvidence, error)
}

func (s FleetShed) lookup(ctx context.Context, grant string) (FleetShedRun, error) {
	if s.Lookup == nil || s.Keep == nil {
		return FleetShedRun{}, fleet.ErrRulingsUnavailable
	}
	live, err := s.Lookup(ctx, grant)
	if err != nil {
		return FleetShedRun{}, fmt.Errorf("lookup fleet holder: %w", err)
	}
	fence := live.Run.Use.Attempt
	if live.Peer == nil || live.Exit == nil || live.Peer.Session() != fence.HolderID || fence.GrantID != grant {
		return FleetShedRun{}, fleet.ErrStaleRuling
	}
	return live, nil
}

// Current supplies the broker's pre-claim and post-commit ownership checks.
func (s FleetShed) Current(ctx context.Context, grant string) (fleet.RunningAttempt, error) {
	live, err := s.lookup(ctx, grant)
	return live.Run, err
}

// Stop implements fleet.StopAttempt. Only the winning journal writer calls
// it. A connection failure is unresolved, never permission for another stop.
func (s FleetShed) Stop(ctx context.Context, claim fleet.AttemptClaim) (fleet.StopOutcome, error) {
	live, err := s.lookup(ctx, claim.Attempt.GrantID)
	if err != nil {
		return fleet.StopOutcome{}, err
	}
	if !grants.SameFleetAttempt(claim.Attempt, live.Run.Use.Attempt) || live.Run.Started.IsZero() ||
		!live.Run.Restartable || live.Run.EffectUncertain {
		return fleet.StopOutcome{}, fleet.ErrStaleRuling
	}
	if err = ctx.Err(); err != nil {
		return fleet.StopOutcome{}, fmt.Errorf("before fleet stop: %w", err)
	}
	if err = live.Peer.Stop(); err != nil {
		return fleet.StopOutcome{}, fmt.Errorf("stop fleet holder: %w", err)
	}
	settle := context.WithoutCancel(ctx)
	exit, uncertain, err := live.Exit(settle)
	if err != nil {
		return fleet.StopOutcome{}, fmt.Errorf("read fleet holder exit: %w", err)
	}
	return s.Record(settle, claim, exit, uncertain)
}

// Record also accepts a recovered exit proven to belong to the claimed run.
// A natural exit that raced Stop is a completion, not an interruption.
func (s FleetShed) Record(
	ctx context.Context,
	claim fleet.AttemptClaim,
	exit hostexec.Exit,
	uncertain bool,
) (fleet.StopOutcome, error) {
	if s.Keep == nil {
		return fleet.StopOutcome{}, fleet.ErrRulingsUnavailable
	}
	ref, err := s.Keep(ctx, claim.Attempt, exit)
	if err != nil {
		return fleet.StopOutcome{}, fmt.Errorf("retain fleet stop evidence: %w", err)
	}
	if ref.GetArtifactId() == "" || ref.GetSha256() == "" || ref.GetSizeBytes() < 0 {
		return fleet.StopOutcome{}, fmt.Errorf("missing fleet stop evidence: %w", fleet.ErrRulingsUnavailable)
	}
	result := &fleetv1.FleetResult{AttemptId: claim.Attempt.AttemptID, LeaseId: claim.Attempt.LeaseID,
		Machine: claim.Attempt.Machine, EffectUncertain: uncertain, Explanation: claim.Cause}
	switch exit.Reason {
	case hostexec.ReasonStopped:
		result.Outcome = fleetv1.FleetOutcome_FLEET_OUTCOME_INTERRUPTED
	case hostexec.ReasonExited, hostexec.ReasonLimit:
		result.Outcome = fleetv1.FleetOutcome_FLEET_OUTCOME_FAILED
		if exit.Reason == hostexec.ReasonExited && exit.Code == 0 && exit.Signal == "" {
			result.Outcome = fleetv1.FleetOutcome_FLEET_OUTCOME_SUCCEEDED
		}
	default:
		result.Outcome = fleetv1.FleetOutcome_FLEET_OUTCOME_UNCERTAIN
		result.EffectUncertain = true
	}
	return fleet.StopOutcome{Result: result, Evidence: []*fleetv1.FleetEvidence{ref}}, nil
}

// Current also resolves a committed grant which finished before the caller
// could subscribe. Only an active restartable subscription is shed-eligible.
func (d *fleetDispatch) Current(ctx context.Context, grant string) (fleet.RunningAttempt, error) {
	state, err := d.restore(ctx)
	if err != nil {
		return fleet.RunningAttempt{}, fmt.Errorf("restore managed owner: %w", err)
	}
	for _, history := range state.Histories {
		for _, record := range history.Records {
			attempt := record.GetAttempt()
			if attempt == nil || attempt.GrantId != grant {
				continue
			}
			ownerFence := fleet.AttemptFence{
				RequestID: history.Request.RequestId,
				AttemptID: record.RecordId,
				GrantID:   grant,
				LeaseID:   attempt.LeaseId,
				HolderID:  attempt.HolderId,
				Machine:   attempt.Machine,
			}
			use := grants.RestoredUse(state, ownerFence)
			if _, err = transportGrant(history, use); err != nil {
				return fleet.RunningAttempt{}, err
			}
			run := fleet.RunningAttempt{Use: use, Started: record.GetRecorded().AsTime()}
			owner, _ := store.FleetOwner(history)
			d.mu.Lock()
			sub := d.active[transportKey(ownerFence)]
			run.Restartable = sub != nil && sub.stop == nil && sub.restartable && sameFence(owner, ownerFence)
			d.mu.Unlock()
			return run, nil
		}
	}
	return fleet.RunningAttempt{}, grants.ErrNoGrant
}

// Stop consumes only a winning durable claim. The destination owns dump
// capture and termination. Do not synthesize a stop if a natural exit won.
func (d *fleetDispatch) Stop(ctx context.Context, claim fleet.AttemptClaim) (fleet.StopOutcome, error) {
	ownerFence := claim.Attempt
	state, err := d.restore(ctx)
	if err != nil {
		return fleet.StopOutcome{}, fmt.Errorf("check managed claim: %w", err)
	}
	for _, c := range state.Claims {
		if c.ID != "" && c.ID == claim.ID && c.Cause == claim.Cause && sameFence(c.Attempt, ownerFence) {
			committed, stopErr := d.stopClaim(ctx, ownerFence)
			if stopErr != nil {
				return fleet.StopOutcome{}, stopErr
			}
			return fleet.StopOutcome{Result: committed.Result.GetResult(), Evidence: committed.Result.Evidence}, nil
		}
	}
	return fleet.StopOutcome{}, fleet.ErrStaleRuling
}

// The broker claims a watchdog or operator stop before sending its event.
// Resolve that claim for this live delivery, never create a competing claim.
func (d *fleetDispatch) stopGranted(ctx context.Context, owner fleet.AttemptFence) error {
	state, err := d.restore(ctx)
	if err != nil {
		return fmt.Errorf("read granted stop: %w", err)
	}
	for _, claim := range state.Claims {
		if sameFence(claim.Attempt, owner) {
			_, err = d.Stop(ctx, claim)
			return err
		}
	}
	return fleet.ErrStaleRuling
}

// A user cancellation is an explicit end request. Losing an observer or
// shutting down the daemon is not, and neither path calls Cancel.
func (d *fleetDispatch) Cancel(ctx context.Context, key ft.Key) (ft.Report, error) {
	report, err := d.ReadReceipt(ctx, key)
	if err != nil || report.Fence == nil {
		return ft.Report{}, errors.Join(err, fleet.ErrStaleRuling)
	}
	current, err := d.Current(ctx, report.Fence.GrantId)
	ownerFence := current.Use.Attempt
	if err != nil || transportKey(ownerFence) != key || !matchingFence(report.Fence, ownerFence) {
		return ft.Report{}, fleet.ErrStaleRuling
	}
	if report.ResultID != "" {
		return report, nil
	}
	claim := fleet.AttemptClaim{
		ID:      rand.Text(),
		Attempt: ownerFence,
		Claimed: d.ports.Clock.Now(),
		Cause:   "command cancelled",
	}
	if err = d.end.ClaimFleetEnd(ctx, claim); err != nil {
		return ft.Report{}, fmt.Errorf("claim managed stop: %w", err)
	}
	if _, err = d.Stop(ctx, claim); err != nil {
		return ft.Report{}, err
	}
	report, err = d.ReadReceipt(ctx, key)
	if err != nil {
		return ft.Report{}, fmt.Errorf("read cancelled attempt: %w", err)
	}
	return report, nil
}

func (d *fleetDispatch) stopClaim(
	ctx context.Context,
	ownerFence fleet.AttemptFence,
) (commit ft.Committed, stopErr error) {
	key := transportKey(ownerFence)
	report, err := d.ReadReceipt(ctx, key)
	if err != nil || !matchingFence(report.Fence, ownerFence) {
		return ft.Committed{}, fleet.ErrStaleRuling
	}
	if report.ResultID != "" {
		return d.result(ctx, ownerFence, report, nil)
	}
	owner, err := d.Current(ctx, ownerFence.GrantID)
	if err != nil || !sameFence(owner.Use.Attempt, ownerFence) {
		return ft.Committed{}, fleet.ErrStaleRuling
	}
	if _, err = d.grant(ctx, owner.Use); err != nil {
		return ft.Committed{}, err
	}
	// Drain the old subscriber before reopening its private import lock.
	d.mu.Lock()
	sub := d.active[key]
	if sub != nil {
		if sub.stop != nil {
			d.mu.Unlock()
			return ft.Committed{}, fleet.ErrStaleRuling
		}
		sub.stop = make(chan stopReturn, 1)
		defer func() { sub.stop <- stopReturn{commit, stopErr} }()
		sub.cancel()
	}
	d.mu.Unlock()
	if sub != nil {
		select {
		case <-ctx.Done():
			return ft.Committed{}, fmt.Errorf("detach observer: %w", ctx.Err())
		case <-sub.drained:
		}
	}
	report, err = d.RecoverableController.Cancel(ctx, key)
	return d.result(ctx, ownerFence, report, err)
}
