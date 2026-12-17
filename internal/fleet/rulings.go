package fleet

import (
	"context"
	"errors"
	"time"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// Unavailable is not disabled. A selected but incomplete controller must not
// fall through to local execution. A stale answer needs a new snapshot.
var (
	ErrRulingsUnavailable = errors.New("fleet rulings unavailable")
	ErrStaleRuling        = errors.New("stale fleet ruling")
)

// Intake is the result of binding one occurrence. Exactly one arm is set.
// A failure has an identity and age but no pins, argv or execution authority.
type Intake struct {
	Request    *fleetv1.FleetRequest
	Diagnostic *DiagnosticIntake
}

// DiagnosticIntake is display-only and cannot participate in a lease.
type DiagnosticIntake struct {
	RequestID string
	Arrived   time.Time
	Keys      []*fleetv1.FleetWorkKey
	Findings  []Diagnostic
}

// RequestVersion fences queue changes independently of appends to R1 history.
// Sequence is zero for diagnostics. Revision begins at one.
type RequestVersion struct {
	RequestID string `json:"requestId"`
	Revision  int64  `json:"revision"`
	Sequence  int64  `json:"sequence"`
}

// SnapshotRef identifies the board seen by the judge, not the latest board.
type SnapshotRef struct {
	ID           string `json:"id"`
	Generation   int64  `json:"generation"`
	FactsVersion string `json:"factsVersion"`
}

// Member names an exact host-scoped pool member, never a pool preference.
type Member struct {
	Host string `json:"host"`
	Pool string `json:"pool"`
	Name string `json:"name"`
}

// Placement is a public selector into private inventory. RouteID identifies
// the executable adapter within the snapshot; no command or address travels
// with it. The holder is an opaque identity, not a path supplied by a judge.
type Placement struct {
	Destination *fleetv1.FleetMachine `json:"destination"`
	RouteID     string                `json:"routeId"`
	DeviceIDs   []string              `json:"deviceIds"`
	Members     []Member              `json:"members"`
	HolderID    string                `json:"holderId"`
}

// AttemptFence resolves to one R1 attempt and lease, including ownership
// even when a machine name, process id or holder name has been reused.
type AttemptFence struct {
	RequestID string                `json:"requestId"`
	AttemptID string                `json:"attemptId"`
	LeaseID   string                `json:"leaseId"`
	GrantID   string                `json:"grantId"`
	HolderID  string                `json:"holderId"`
	Machine   *fleetv1.FleetMachine `json:"machine"`
}

// Use is the committed selection carried all the way to the start boundary.
type Use struct {
	Snapshot   SnapshotRef
	DecisionID string
	Version    RequestVersion
	Attempt    AttemptFence
	Placement  Placement
}

// FreshInventory returns private, authenticated facts and the exact route
// candidates to check. Read again at application and before starting; never
// reconstruct authority from the model-facing projection.
type FreshInventory func(context.Context, Binding, time.Time) (InventoryVersion, error)

// InventoryVersion binds candidate routes to the same observed private facts.
type InventoryVersion struct {
	// Addresses holds private runner endpoints by route ID. Never expose these on the board.
	Addresses map[string]string
	Version   string
	Inventory Inventory
	Routes    map[string]Candidate
}

// WaitingRequest is a redacted projection, not a serialized Binding.
type WaitingRequest struct {
	Version                                RequestVersion
	Project, Kind, State                   string
	Keys                                   []*fleetv1.FleetWorkKey
	Origin                                 *fleetv1.FleetMachine
	Arrived                                time.Time
	Age, DecisionLatency                   time.Duration
	PriorAttemptID, LastDecisionID, Reason string
	Minimum, Estimate                      Dimensions
	Exclusive                              Exclusive
	Eligible                               []EligiblePlacement
	Findings                               []Diagnostic
}

// EligiblePlacement keeps hard capacities separate from advisory free amounts.
type EligiblePlacement struct {
	Placement    Placement
	Route        Route
	Usable, Free Dimensions
	Heaps        []Heap
	Devices      []Device
	Freshness    Freshness
}

// RunningAttempt identifies current ownership and any uncertainty about retry authority.
type RunningAttempt struct {
	Use                          Use
	Started                      time.Time
	Minimum, Estimate            Dimensions
	Restartable, EffectUncertain bool
	Process                      ProcessEvidence
}

// BoardPage uses the same immutable reference on every page. Totals cover
// all sections, including those not returned on this page.
type BoardPage struct {
	Snapshot      SnapshotRef
	AsOf          time.Time
	Totals        BoardCounts
	Next          string
	Waiting       []WaitingRequest
	Running       []RunningAttempt
	Leases        []LeaseView
	OperatorHolds []PoolHold
	Holds         []WardenHold
	Reasons       []Reason
	Signals       []Signal
}

// BoardCounts gives exact snapshot totals independently of the presentation limit.
type BoardCounts struct {
	Waiting, Running, Leases, OperatorHolds, Holds, Reasons, Signals int
}

// LeaseView includes reservations even when no process has reported yet.
type LeaseView struct {
	RequestID, LeaseID string
	Lease              *fleetv1.FleetLease
	Members            []Member
	Minimum            Dimensions
}

// PageRequest continues a snapshot using its opaque cursor, never a live offset.
type PageRequest struct {
	Snapshot SnapshotRef
	Cursor   string
	Limit    int
}

// PageReader is the only queue capability a judge needs for detail reads.
type PageReader interface {
	FleetPage(context.Context, PageRequest) (BoardPage, error)
}

// Judge proposes a batch without reserving or starting work.
type Judge func(context.Context, BoardPage, PageReader) (Batch, error)

// ActionKind has no default action; unknown values cannot authorize work.
type ActionKind string

// Actions supported by the ruling protocol, not necessarily by a given driver.
const (
	Admit     ActionKind = "admit"
	Defer     ActionKind = "defer"
	Decline   ActionKind = "decline"
	Hold      ActionKind = "hold"
	Exception ActionKind = "exception"
	Lift      ActionKind = "lift"
	Shed      ActionKind = "shed"
	Look      ActionKind = "look"
	Reconcile ActionKind = "reconcile"
)

// Batch is ordered. Acknowledgement covers only enumerated reason IDs.
// The broker supplies the durable decision identity and commit timestamp.
type Batch struct {
	Snapshot SnapshotRef `json:"snapshot"`
	Actions  []Action    `json:"actions"`
	Ack      []string    `json:"ack"`
}

// Action names the exact request for admit/defer/decline or exception, the
// Warden hold for exception/lift/shed, and the exact victim for shed. Decline
// requires a remedy. Holds, deferrals and looks require a future check.
type Action struct {
	Kind      ActionKind      `json:"kind"`
	Reason    string          `json:"reason"`
	Target    *RequestVersion `json:"target,omitempty"`
	Placement *Placement      `json:"placement,omitempty"`
	Remedy    string          `json:"remedy,omitempty"`
	HoldID    string          `json:"holdId,omitempty"`
	Scope     *HoldScope      `json:"scope,omitempty"`
	Victim    *AttemptFence   `json:"victim,omitempty"`
	NextLook  *time.Time      `json:"nextLook,omitempty"`
}

// HoldScope selects the fleet explicitly or narrows a hold to named resources or work.
type HoldScope struct {
	Fleet     bool                  `json:"fleet"`
	Project   string                `json:"project,omitempty"`
	RequestID string                `json:"requestId,omitempty"`
	Machine   *fleetv1.FleetMachine `json:"machine,omitempty"`
	DeviceID  string                `json:"deviceId,omitempty"`
	Member    *Member               `json:"member,omitempty"`
	Resource  string                `json:"resource,omitempty"`
}

// WardenHold retains the decision and follow-up independently of operator holds.
type WardenHold struct {
	ID, DecisionID, Reason, LookID string
	Scope                          HoldScope
}

// Effects reports committed uses only. A changed fact is a reason to return
// to Warden, never permission to compute a replacement placement.
type Effects struct {
	DecisionID string
	Uses       []Use
	Changed    []Diagnostic
}

// RulingQueue is the controller's single cross-project queue. Acquire owns
// stream lifetime; Cancel also addresses detached waiting occurrences.
type RulingQueue interface {
	PageReader
	Snapshot(context.Context, int) (BoardPage, error)
	Apply(context.Context, Batch) (Effects, error)
	Cancel(context.Context, RequestVersion, string) error
	BeforeStart(context.Context, Use) error
}

// Signal identifies the destination, not the process observer. Nil readings
// are missing, not zero. Counter deltas require the same boot and incarnation.
type Signal struct {
	Destination    *fleetv1.FleetMachine
	BootID         string
	Observed       time.Time
	Pressure       Pressure
	OOMCount       *uint64
	NetworkBytes   *uint64
	Missing, Reset []string
	Successful     []PassingWindow
	Processes      []ProcessEvidence
}

// Pressure reports utilization fractions and occupied memory, never hardware totals.
type Pressure struct {
	CPUFraction, IOFraction, GPUFraction *float64
	MemoryBytes, VRAMBytes               *int64
}

// PassingWindow describes observed successful runs, not an eviction threshold.
type PassingWindow struct {
	Source, Confidence string
	Start, End         time.Time
	Runs               int
	Low, High          Pressure
	Missing            []string
}

// ProcessEvidence relates process progress and stall observations to one attempt.
type ProcessEvidence struct {
	Attempt                AttemptFence
	Observed, LastProgress time.Time
	Progress, Stall        string
	Evidence               []*fleetv1.FleetEvidence
}

// Lane separates arrival batching from distress coalescing.
type Lane string

// Arrival and Distress have independent incident identities and delivery schedules.
const (
	Arrival  Lane = "arrival"
	Distress Lane = "distress"
)

// Reason IDs deduplicate one event, not a whole incident. Due equals Raised
// for immediate delivery; a follow-up gets its own ID even on an empty fleet.
type Reason struct {
	ID, IncidentID     string
	Lane               Lane
	Raised, Due        time.Time
	Cause, Explanation string
	Request            *RequestVersion
	Signal             *Signal
	Handoff            *Handoff
}

// Handoff transfers recovery judgment, not ownership of the running process.
type Handoff struct {
	RulingID, Reason string
	Process          ProcessEvidence
	NextLook         time.Time
}

// Incidents persists inputs before notifying the independent driver. Pending
// includes future looks, so recovery can also arm the next clock callback.
type Incidents interface {
	Observe(context.Context, Signal) error
	Raise(context.Context, Reason) error
	Pending(context.Context) ([]Reason, error)
}

// Watchdog is optional and separate from existing process stop controls.
// Handoff leaves the process running. The taskless judge can raise a direct
// fleet incident rather than sending the process through a task planner.
type Watchdog interface {
	CurrentAttempt(context.Context, string) (AttemptFence, error)
	Handoff(context.Context, Handoff) error
	Raise(context.Context, Reason) error
}

// StopAttempt is called only after winning the durable claim. It collects
// dump evidence before escalation. An error is not proof of no effect.
type StopAttempt func(context.Context, AttemptClaim) (StopOutcome, error)

// AttemptClaim fences competing stop and completion paths before any external effect.
type AttemptClaim struct {
	ID, Cause string
	Attempt   AttemptFence
	Claimed   time.Time
}

// StopOutcome supplies the R1 result and dump references for a claimed stop.
type StopOutcome struct {
	Result   *fleetv1.FleetResult
	Evidence []*fleetv1.FleetEvidence
}
