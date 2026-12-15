package main

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetinstall"
	"github.com/joshsymonds/orrery/internal/fleetproof"
	"github.com/joshsymonds/orrery/internal/fleettransport"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// ExercisePorts binds the destination's activity exclusion around the existing
// ProofOperatorFence. The zero value is closed: it refuses every target.
//
// Construction through Fence acquires nothing and calls no effect. Inside the
// operator fence, for the exact target only, the binding:
//
//  1. Acquires exclusion for ProofActivityIdentity(target). A lost reply is
//     recovered by the same identity. A lease for another identity is released
//     and refused.
//  2. Runs the callback. Its read combines the operator's fresh approval and
//     activity with the destination's reading, checked against the held lease.
//     Readiness is not permission: Approved needs an Interrupt decision that is
//     not revoked and matches the operator's approval.
//  3. Releases the lease after the callback returns, even when the context is
//     cancelled. A failed release is joined with the callback's error. It is
//     never silently dropped.
//
// The controller holds only the lease value. Ownership and uncertainty rules
// are documented on fleettransport.ActivityExclusion.
type ExercisePorts struct {
	Exclusion fleettransport.ActivityExclusion
	Operator  enginehost.ProofOperatorFence
	// Now is the clock seam used to judge the destination's reading.
	Now func() time.Time
}

var errExclusionUnavailable = errors.New("activity exclusion unavailable for this target")

// Fence returns the existing ProofOperatorFence with exclusion held around its
// callback. It refuses missing ports and does not touch either of them.
func (p ExercisePorts) Fence() (enginehost.ProofOperatorFence, error) {
	if fleetinstall.Missing(p.Exclusion) || p.Operator == nil || p.Now == nil {
		return nil, fleetproof.ErrUnavailable
	}
	return func(
		ctx context.Context,
		target fleetproof.Intervention,
		callback func(enginehost.ProofOperatorRead) error,
	) error {
		want, ok := enginehost.ProofActivityIdentity(target)
		if !ok || callback == nil {
			return errExclusionUnavailable
		}
		return p.Operator(ctx, target, func(read enginehost.ProofOperatorRead) error {
			lease, err := p.acquire(ctx, want)
			if err != nil {
				return err
			}
			callErr := callback(p.read(lease, read))
			releaseErr := p.Exclusion.Release(context.WithoutCancel(ctx), lease)
			return errors.Join(callErr, releaseErr)
		})
	}, nil
}

// acquire takes the exclusion for exactly want. A lost reply is resolved by
// Recover, which never acquires. Any lease that is not for want is released.
func (p ExercisePorts) acquire(
	ctx context.Context,
	want fleettransport.ActivityIdentity,
) (fleettransport.ActivityLease, error) {
	lease, err := p.Exclusion.Acquire(ctx, want)
	if errors.Is(err, fleettransport.ErrActivityLost) {
		recovered, held, recoverErr := p.Exclusion.Recover(ctx, want)
		if recoverErr != nil || !held {
			return fleettransport.ActivityLease{}, errors.Join(fleettransport.ErrActivityLost, recoverErr)
		}
		lease, err = recovered, nil
	}
	if err != nil {
		return fleettransport.ActivityLease{}, err
	}
	if lease.Identity != want || !lease.Complete() {
		return fleettransport.ActivityLease{}, errors.Join(
			fleettransport.ErrActivityRefused,
			p.Exclusion.Release(context.WithoutCancel(ctx), lease),
		)
	}
	return lease, nil
}

// read refreshes both sources under the held lease. Either source failing, a
// stale or foreign reading, or an incomplete operator view refuses the read.
func (p ExercisePorts) read(
	lease fleettransport.ActivityLease,
	operator enginehost.ProofOperatorRead,
) enginehost.ProofOperatorRead {
	return func(ctx context.Context) (enginehost.ProofInterventionApproval, enginehost.ProofActivity, error) {
		approval, activity, err := operator(ctx)
		if err != nil {
			return enginehost.ProofInterventionApproval{}, enginehost.ProofActivity{}, err
		}
		reading, err := p.Exclusion.Read(ctx, lease)
		if err != nil {
			return enginehost.ProofInterventionApproval{}, enginehost.ProofActivity{},
				fmt.Errorf("activity exclusion read: %w", err)
		}
		if err := reading.Check(lease, p.Now()); err != nil {
			return enginehost.ProofInterventionApproval{}, enginehost.ProofActivity{},
				fmt.Errorf("activity exclusion check: %w", err)
		}
		if !activity.Complete || !activity.CollectionClear {
			return enginehost.ProofInterventionApproval{}, enginehost.ProofActivity{}, fleettransport.ErrActivityRefused
		}
		decision := reading.Decision
		approval.Approved = approval.Approved && decision.Interrupt && !decision.Revoked &&
			decision.ApprovalID == approval.ApprovalID && decision.OperatorID == approval.OperatorID
		approval.Disposable = approval.Disposable && decision.Disposable
		running := make([]fleet.AttemptFence, 0, len(reading.Running))
		for _, id := range reading.Running {
			running = append(running, fleet.AttemptFence{
				RequestID: id.RequestID, GrantID: id.GrantID, AttemptID: id.AttemptID,
				LeaseID: id.LeaseID, HolderID: id.HolderID,
				Machine: &fv.FleetMachine{MachineId: id.MachineID, Incarnation: id.ProviderIncarnation},
			})
		}
		return approval, enginehost.ProofActivity{
			Freshness: fleet.Freshness{
				ObservedAt: reading.ObservedAt, ValidUntil: reading.ValidUntil, Authenticated: reading.Authenticated,
			},
			Running:         running,
			Complete:        reading.Complete,
			CollectionClear: reading.CollectionClear,
		}, nil
	}
}
