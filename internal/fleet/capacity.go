package fleet

import (
	"context"
	"errors"
	"time"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// ErrCapacityUnavailable is a closed gate, never evidence of an empty slot.
var ErrCapacityUnavailable = errors.New("fleet capacity control unavailable")

// CapacitySlot is the controller's stable key for one protected provider limit.
// All projects, class aliases, launch paths and generations sharing it use one key.
type CapacitySlot string

// CapacityAction is Warden's decision, not permission to run a request.
type CapacityAction string

// Capacity actions have no zero-value default. Replace requires proven vacancy.
const (
	CapacityLaunch    CapacityAction = "launch"
	CapacityReuse     CapacityAction = "reuse"
	CapacityDrain     CapacityAction = "drain"
	CapacityReconcile CapacityAction = "reconcile"
	CapacityReplace   CapacityAction = "replace"
	CapacityRetire    CapacityAction = "retire"
	CapacityWait      CapacityAction = "wait"
)

// CapacityIdentity survives alias changes. Name is only a routing hint. A
// reservation has a generation before it has a provider ID or verified boot.
type CapacityIdentity struct {
	Generation int64
	LaunchID   string // owning launch operation
	ProviderID string
	Region     string `yaml:"region,omitempty"`
	Machine    *fleetv1.FleetMachine
	Name       string
}

// CapacityBoard pins the exact slot head shown to Warden. Board generation
// distinguishes successive steps even at the same revision.
type CapacityBoard struct {
	Slot       CapacitySlot
	Revision   int64
	BoardID    string
	Generation uint64
}

// CapacityRuling can outlive all contributing requests, including on idle retire.
type CapacityRuling struct {
	Board      CapacityBoard
	RulingID   string
	WakeIDs    []string
	RequestIDs []string
	Action     CapacityAction
	Target     CapacityIdentity
	Reason     string
	NextLook   *CapacityLook
}

// CapacityLook is superseded by identity, not by comparing wall times.
type CapacityLook struct {
	LookID, RulingID, Reason string
	Due                      time.Time
}

// CapacityWake stays pending until durably consumed by a current ruling.
type CapacityWake struct {
	WakeID, LookID, OperationID, Reason string
	At                                  time.Time
}

// CapacityOperation is reserved before I/O. Holder and session are stable
// reattachment keys, not authority to reissue a missing command.
type CapacityOperation struct {
	Slot                  CapacitySlot
	Class, Launcher       string
	OperationID, RulingID string
	HolderID, SessionID   string
	Revision              int64 // reservation revision
	Action                CapacityAction
	Target                CapacityIdentity
}

// CapacityPresence is the strength of the observation, not a computed policy.
type CapacityPresence string

// Only covered absence can discharge a possible effect; zero means unknown too.
const (
	CapacityUnknown CapacityPresence = "unknown"
	CapacityPresent CapacityPresence = "present"
	CapacityAbsent  CapacityPresence = "covered-absence"
)

// CapacityPermission reports an independent provider guard decision. Neither
// price nor remaining budget implies authorization.
type CapacityPermission string

// Unspecified permission, denial and independent shutdown all block dispatch.
const (
	CapacityAuthorized CapacityPermission = "authorized"
	CapacityDenied     CapacityPermission = "denied"
)

// CapacityObservation comes from the private controller adapter, never a step.
// Provider carries all occupants (including external), freshness, list quality,
// budget and optional billable facts. Coverage identifies the operation and
// revision whose possible in-flight effects have been resolved, not list time.
type CapacityObservation struct {
	// Occupants holds independently observed provider coordinates until
	// affirmative destruction, including external occupants across restart.
	Occupants         []string `yaml:"occupants,omitempty"`
	Slot              CapacitySlot
	Provider          Provider
	Target            CapacityIdentity
	Presence          CapacityPresence
	CoveredOperation  string
	ThroughRevision   int64
	Permission        CapacityPermission
	AuthorizedActions []CapacityAction
	DenialReason      string
	SafetyShutdown    bool
	SerializedGuard   bool
	OwnershipVerified bool
}

// CapacityReceipt is immutable, redacted adapter evidence. An acknowledgement
// is not a presence observation; an uncertain effect still occupies the slot.
type CapacityReceipt struct {
	ReceiptID, OperationID string
	Target                 CapacityIdentity
	At                     time.Time
	ExitStatus             *int32
	EffectUncertain        bool
	Summary                string
	Evidence               []*fleetv1.FleetEvidence
}

// CollectionState distinguishes a durable result from delivered output.
type CollectionState string

// Unspecified collection cannot establish that an owner has finished.
const (
	CollectionPending  CollectionState = "pending"
	CollectionComplete CollectionState = "complete"
)

// CapacityUse retains independent lease, work, holder and collection fences.
// Partial identities (including legacy use) are unresolved, not idle.
type CapacityUse struct {
	Target                      CapacityIdentity
	RequestID, LeaseID, GrantID string
	AttemptID, ResultID, WakeID string
	HolderID, SessionID         string
	Released, HolderResolved    bool
	Collection                  CollectionState
	EffectUncertain             bool
}

// CapacitySnapshot is the restart state after one ordered event. Only a current
// verified reuse may open placement. Absence of a target never proves vacancy.
type CapacitySnapshot struct {
	// Intervention holds a separate disposable claim until covered absence.
	Intervention    string `yaml:"intervention,omitempty"`
	Slot            CapacitySlot
	Revision        int64
	BoardID         string
	BoardGeneration uint64
	RulingID        string
	Action          CapacityAction
	Class, Launcher string
	Target          CapacityIdentity
	Fenced          []CapacityIdentity
	Pending         *CapacityOperation
	EffectUncertain bool
	Draining        bool
	PlacementOpen   bool
	Observation     *CapacityObservation
	Uses            []CapacityUse
	NextLook        *CapacityLook
	Wakes           []CapacityWake
	Reason          string
}

// CapacityEntry projects only newly created identities into unique indexes.
// Accounts link each affected attempt to its result and wake in the R1 batch.
type CapacityEntry struct {
	// InterventionDigest binds the unique EntryID to the exact approved attempt.
	InterventionDigest string `yaml:"intervention_digest,omitempty"`
	EntryID            string
	Recorded           time.Time
	Ruling             *CapacityRuling
	Intent             *CapacityOperation
	Receipt            *CapacityReceipt
	Accounts           []CapacityUse
	After              CapacitySnapshot
}

// CapacityOccupancy is a fresh read of durable usage, including outstanding R1
// work and non-gone legacy hosts, not just the last cached capacity snapshot.
type CapacityOccupancy struct {
	Complete   bool
	Uses       []CapacityUse
	Unresolved []CapacityReservation
}

// CapacityReservation charges even an unbound legacy launch to its class.
type CapacityReservation struct {
	Class, Name, State  string
	HolderID, SessionID string
}

// CapacityBarrierState is sampled under the broker placement lock. Closed
// remains in force after unlocking, across ordinary list refreshes.
type CapacityBarrierState struct {
	Slot      CapacitySlot
	Revision  int64
	Target    CapacityIdentity
	Closed    bool
	Occupancy CapacityOccupancy
}

// CapacityHistory is ordered by revision, starting at one. Reclaim includes
// unresolved occupancy even when no capacity event has been written yet.
type CapacityHistory struct {
	Slot      CapacitySlot
	Entries   []CapacityEntry
	Occupancy CapacityOccupancy
}

// CapacityCommit compares the slot and request heads and rechecks occupancy
// inside the same write. Effects additionally require a closed broker barrier
// with a complete inventory. No missing check can establish idle or vacancy.
type CapacityCommit struct {
	ExpectedRevision int64
	Entry            CapacityEntry
	Requests         []Append
	Occupancy        CapacityOccupancy
	Barrier          *CapacityBarrierState
}

// CapacityCommitResult distinguishes a newly won reservation from redelivery.
// Only the inserting caller can proceed to the guarded provider callback.
type CapacityCommitResult struct {
	Snapshot CapacitySnapshot
	Inserted bool
}

// CapacityJournal is separate from the request Journal. CommitCapacity is
// all-or-nothing, including fences, accounts and wakes. An identical redelivery
// returns its recorded snapshot without dispatch rights; conflicts fail closed.
// Reads and reclaim (in slot order) never issue, release or replay work.
type CapacityJournal interface {
	ReadCapacity(context.Context, CapacitySlot) (CapacityHistory, error)
	ReclaimCapacity(context.Context) ([]CapacityHistory, error)
	CommitCapacity(context.Context, CapacityCommit) (CapacityCommitResult, error)
}
