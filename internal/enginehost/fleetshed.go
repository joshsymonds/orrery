package enginehost

import (
	"context"
	"fmt"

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
