package fleettransport

import (
	"context"
	"errors"
	"time"
)

// Activity exclusion is the private agreement between the controller's exact
// operator transaction and an agentless destination. It is carried only on the
// existing restricted, authenticated owner control (SSHOwner.call) and signed
// owner reads (SpotSigner.ServeOwnerRead). It opens no listener, runs no
// arbitrary remote command, adds no credential and is not a public API.
//
// Order, for one exact attempt:
//
//  1. The controller takes its capacity lock and store fence (existing).
//  2. Acquire asks the destination to hold exclusion for exactly one identity.
//  3. Read, under the existing ProofOperatorFence callback, returns the
//     destination's independent owner activity and collection state together
//     with the controller's current operator decision. Check validates it
//     against the held lease. Nothing is cleared from a snapshot alone.
//  4. The single durable reservation and single issue happen inside that
//     callback (existing). No second effect path exists.
//  5. Release ends exclusion for the held lease after the callback returns.
//
// Ownership: the destination holds exclusion, not the controller. The
// controller holds only the ActivityLease value. Exclusion never expires on
// its own, because an expiry would let a disposable attempt's collection race
// an interrupt. When an acknowledgement, a connection or a controller process
// lifetime becomes uncertain, the destination keeps the exclusion it holds.
// The controller may only Recover the lease for the exact identity and must
// not treat a lost reply as released. Only an applied Release for the exact
// lease, or the operator's revocation carried to the destination as a
// Release, ends it. Until one of those, no effect may be claimed.
//
// Implementations are supplied by the destination and approval tasks. This
// file defines the closed vocabulary only.

var (
	// ErrActivityRefused means the destination declined, or does not hold the
	// exact identity or lease asked for.
	ErrActivityRefused = errors.New("activity exclusion refused")
	// ErrActivityLost means a reply, a connection or a lease is uncertain. The
	// destination still holds any exclusion it granted. Recover before acting.
	ErrActivityLost = errors.New("activity exclusion uncertain")
	// ErrActivityStale means a reading's generation, connection or boot no
	// longer matches the lease the controller holds.
	ErrActivityStale = errors.New("activity exclusion stale")
)

// ActivityIdentity is the exact target the controller asks the destination to
// exclude. Every field is required; the zero identity is never valid.
type ActivityIdentity struct {
	ExerciseID, RequestID, GrantID, LeaseID, HolderID, AttemptID string
	// MachineID and ProviderIncarnation name the machine and its provider
	// incarnation. InstanceID is the provider instance. OperationID is the
	// controller's operation key for this intervention.
	MachineID, ProviderIncarnation, InstanceID, OperationID string
}

// Complete reports whether every identity field is present.
func (id ActivityIdentity) Complete() bool {
	for _, field := range []string{
		id.ExerciseID, id.RequestID, id.GrantID, id.LeaseID, id.HolderID, id.AttemptID,
		id.MachineID, id.ProviderIncarnation, id.InstanceID, id.OperationID,
	} {
		if field == "" {
			return false
		}
	}
	return true
}

// ActivityLease is the destination's answer for one identity. BootID names
// the destination boot that holds it. Generation and Connection name the
// destination's exclusion generation and the owner-route connection that
// acquired it. A reading must match all three to be used.
type ActivityLease struct {
	Identity   ActivityIdentity
	BootID     string
	Generation uint64
	Connection uint64
}

// Complete reports whether the lease names its identity, boot, generation and
// connection. A zero lease is never current.
func (l ActivityLease) Complete() bool {
	return l.Identity.Complete() && l.BootID != "" && l.Generation != 0 && l.Connection != 0
}

// ActivityDecision is the authenticated current operator decision, read on the
// controller side. Readiness and permission to interrupt are separate: Ready
// alone never authorizes an interrupt.
type ActivityDecision struct {
	OperatorID, ApprovalID string
	// Ready is a readiness approval: the attempt may be prepared and read.
	Ready bool
	// Interrupt is the separate explicit permission to interrupt the attempt.
	Interrupt  bool
	Disposable bool
	// Revoked is set by the operator's revocation. A revoked decision is
	// carried to the destination as a Release for the affected lease.
	Revoked bool
	// Generation advances on every decision change, including revocation.
	Generation uint64
}

// ActivityReading is one independent read under a held lease: the destination's
// owner activity and collection state, plus the controller's current decision.
type ActivityReading struct {
	BootID     string
	Generation uint64
	Connection uint64

	ObservedAt, ValidUntil time.Time
	Authenticated          bool

	Running         []ActivityIdentity
	Complete        bool
	CollectionClear bool

	Decision ActivityDecision
}

// ActivityExclusion is the destination side of the agreement. Each method is
// one exact operation on the existing owner route. Acquire and Recover return
// only a lease for the identity asked for, and Read returns only a reading
// taken under a lease the caller holds.
type ActivityExclusion interface {
	// Acquire asks for exclusion of exactly want. ErrActivityLost means the
	// reply was not received; the destination may already hold it.
	Acquire(ctx context.Context, want ActivityIdentity) (ActivityLease, error)
	// Read returns the destination's independent state under lease.
	Read(ctx context.Context, lease ActivityLease) (ActivityReading, error)
	// Release ends exclusion for exactly lease. Releasing a lease the
	// destination no longer holds is refused, not silently ignored.
	Release(ctx context.Context, lease ActivityLease) error
	// Recover reports the lease the destination still holds for want after a
	// lost reply, connection or controller restart. It returns false when none
	// is held. It never acquires.
	Recover(ctx context.Context, want ActivityIdentity) (ActivityLease, bool, error)
}

// Check validates a reading against the lease the controller holds. It is
// closed: the reading must be authenticated, inside its validity window at
// now, and taken under the same boot, generation and connection as the lease.
func (r ActivityReading) Check(lease ActivityLease, now time.Time) error {
	switch {
	case !lease.Complete():
		return ErrActivityRefused
	case !r.Authenticated || r.ObservedAt.IsZero() || now.Before(r.ObservedAt) || !now.Before(r.ValidUntil):
		return ErrActivityStale
	case r.BootID != lease.BootID || r.Generation != lease.Generation || r.Connection != lease.Connection:
		return ErrActivityStale
	}
	return nil
}
