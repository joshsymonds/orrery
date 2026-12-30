package fleet

import (
	"time"
)

// Resources is an amount of host capacity. Memory and Storage are bytes. Devices counts units by kind, such as "gpu".
type Resources struct {
	MilliCPU int64            `json:"milliCpu,omitempty"`
	Memory   int64            `json:"memory,omitempty"`
	Storage  int64            `json:"storage,omitempty"`
	Devices  map[string]int64 `json:"devices,omitempty"`
}

// Host is an owner-approved member of the fleet. Private inputs still require explicit trust.
type Host struct {
	Membership string `json:"membership,omitempty"`
	// Additional owner bounds on conversational memberships. A missing
	// membership constraint preserves the legacy placement rules.
	ForProject  string `json:"forProject,omitempty"`
	SourceOnly  bool   `json:"sourceOnly,omitempty"`
	Unavailable bool   `json:"unavailable,omitempty"`
	// Pool shares this host budget across all instances of an enrolled type.
	Pool     string    `json:"pool,omitempty"`
	ID       string    `json:"id"`
	Platform string    `json:"platform"`
	Capacity Resources `json:"capacity"`
	// Protected is held back for work outside Vada. Observed unmanaged use is charged to it first.
	// SetupOnly permits temporary checkout space but no explicit storage demand.
	SetupOnly bool      `json:"setupOnly,omitempty"`
	Protected Resources `json:"protected"`
	// Slots bounds simultaneous reservations. Zero leaves only the resource limits.
	Slots        int      `json:"slots,omitempty"`
	Capabilities []string `json:"capabilities,omitempty"`
	Isolation    []string `json:"isolation,omitempty"`
	// Projects records previous grants for migration. It does not restrict public scheduling.
	Projects []string `json:"projects,omitempty"`
	Trust    []string `json:"trust,omitempty"`
	// BytesPerSecond is the measured rate for inputs the host lacks. Zero means unknown: estimates then use the slowest
	// rate measured on any host, and leave transfer time out if there is none.
	BytesPerSecond int64 `json:"bytesPerSecond,omitempty"`
	// MicrosPerHour prices the whole host in millionths of a dollar. BudgetMicros caps what work may spend on it.
	MicrosPerHour int64 `json:"microsPerHour,omitempty"`
	BudgetMicros  int64 `json:"budgetMicros,omitempty"`
	// Transient marks a preauthorized temporary member. It must expire, and when priced it must have a budget.
	Transient bool      `json:"transient,omitempty"`
	ExpiresAt time.Time `json:"expiresAt,omitzero"`
	// InterruptPPM is the chance of losing the host within an hour, in parts per million.
	InterruptPPM int64 `json:"interruptPpm,omitempty"`
}

// Input is an approved immutable input, used here only to estimate transfers.
type Input struct {
	Digest string `json:"digest"`
	Bytes  int64  `json:"bytes"`
}

// Request is one physical execution to place. Its ID is durable: enqueueing the same Request again changes nothing.
// A replacement attempt is a new Request that keeps the original Submitted time, so it keeps its age.
type Request struct {
	ID      string `json:"id"`
	Design  string `json:"design"`
	Project string `json:"project"`
	Title   string `json:"title,omitempty"`
	// Workload names comparable runs. Measured runtimes and peaks are shared under it.
	Workload string `json:"workload,omitempty"`
	Platform string `json:"platform"`
	// SetupStorage accounts for immutable input preparation, independently of declared limits.
	SetupStorage int64     `json:"setupStorage,omitempty"`
	Need         Resources `json:"need"`
	Capabilities []string  `json:"capabilities,omitempty"`
	Trust        []string  `json:"trust,omitempty"`
	Isolation    string    `json:"isolation,omitempty"`
	// Hosts restricts nonportable work to the named hosts. Empty allows any eligible host.
	Hosts []string `json:"hosts,omitempty"`
	// Quiet reserves the whole host from admission through cleanup.
	Quiet  bool    `json:"quiet,omitempty"`
	Inputs []Input `json:"inputs,omitempty"`
	// Expected is the requester's runtime estimate, used until there are measurements. Limit is enforced by the
	// worker over setup and execution. Cleanup is the time allowed after it.
	Expected  time.Duration `json:"expected,omitempty"`
	Limit     time.Duration `json:"limit"`
	Cleanup   time.Duration `json:"cleanup,omitempty"`
	Priority  int           `json:"priority,omitempty"`
	Deadline  time.Time     `json:"deadline,omitzero"`
	Submitted time.Time     `json:"submitted,omitzero"`
	// Budget names the budget a priced host may charge. MaxMicros caps this execution. Zero sets no further cap.
	Budget    string `json:"budget,omitempty"`
	MaxMicros int64  `json:"maxMicros,omitempty"`
	// NonRepeatable work never runs on a host that can be interrupted.
	NonRepeatable bool `json:"nonRepeatable,omitempty"`
}

// Observation is a host's report about itself. Unmanaged is use by processes outside Vada's reservations, and nothing
// that a reservation uses belongs in it. Usage is the measured use of each reservation, by fence: its present CPU use,
// all of it, and its memory and storage. The ledger works out what exceeds a share. Cached lists input digests present on
// the host.
type Observation struct {
	Host      string              `json:"host"`
	Boot      string              `json:"boot"`
	At        time.Time           `json:"at"`
	Unmanaged Resources           `json:"unmanaged"`
	Usage     map[int64]Resources `json:"usage,omitempty"`
	Cached    []string            `json:"cached,omitempty"`
	// Detail describes the unmanaged processes for a contamination report. Keep private data out of it.
	Detail string `json:"detail,omitempty"`
}

// Phase is how far a reservation has progressed. Capacity is held in every phase before a terminal one.
type Phase string

// Reservation phases. Released and Interrupted are terminal.
const (
	Reserved    Phase = "reserved"
	Launched    Phase = "launched"
	Running     Phase = "running"
	Cleaning    Phase = "cleaning"
	Released    Phase = "released"
	Interrupted Phase = "interrupted"
)

// Outcome is the terminal result of one physical execution. An interrupted execution keeps OutcomeUnknown.
type Outcome string

// Execution outcomes.
const (
	OutcomeUnknown   Outcome = "unknown"
	OutcomeSucceeded Outcome = "succeeded"
	OutcomeFailed    Outcome = "failed"
	OutcomeStopped   Outcome = "stopped"
)

// Ticket names one admission of a Request. A later admission has a higher Fence, and the earlier Ticket is refused.
type Ticket struct {
	Request string `json:"request"`
	Fence   int64  `json:"fence"`
}

// Interference is unmanaged activity, loss of the reserved memory, or missing observation during a quiet reservation.
type Interference struct {
	Count  int       `json:"count,omitempty"`
	First  time.Time `json:"first,omitzero"`
	Last   time.Time `json:"last,omitzero"`
	Worst  Resources `json:"worst"`
	Detail string    `json:"detail,omitempty"`
	// Unobserved totals the gaps between observations that were longer than Policy.FreshFor.
	Unobserved time.Duration `json:"unobserved,omitempty"`
}

// Reservation is capacity held for one admission, and afterwards the account of that physical execution.
type Reservation struct {
	OriginalBudget string  `json:"originalBudget,omitempty"`
	Ticket         Ticket  `json:"ticket"`
	Request        Request `json:"request"`
	Host           string  `json:"host"`
	Boot           string  `json:"boot"`
	Phase          Phase   `json:"phase"`
	// Held is the admitted demand. A measured memory or storage peak above it is charged instead.
	Held       Resources `json:"held"`
	Peak       Resources `json:"peak"`
	ReservedAt time.Time `json:"reservedAt,omitzero"`
	// LaunchBy is when an unlaunched reservation returns to the queue.
	LaunchBy   time.Time `json:"launchBy,omitzero"`
	LaunchedAt time.Time `json:"launchedAt,omitzero"`
	StartedAt  time.Time `json:"startedAt,omitzero"`
	FinishedAt time.Time `json:"finishedAt,omitzero"`
	ReleasedAt time.Time `json:"releasedAt,omitzero"`
	// CeilingMicros is committed to budgets while capacity is held. CostMicros replaces it at the end.
	CeilingMicros int64         `json:"ceilingMicros,omitempty"`
	CostMicros    int64         `json:"costMicros,omitempty"`
	Outcome       Outcome       `json:"outcome,omitempty"`
	Receipt       *Receipt      `json:"receipt,omitempty"`
	Interference  *Interference `json:"interference,omitempty"`
	// Why explains the placement, including the reason given for a chosen tradeoff.
	Why string `json:"why,omitempty"`
}

// Receipt is the worker's terminal account of one physical execution. Setup and Runtime are measured by the worker.
type Receipt struct {
	FinalSampleLost bool          `json:"finalSampleLost,omitempty"`
	Ticket          Ticket        `json:"ticket"`
	Boot            string        `json:"boot"`
	At              time.Time     `json:"at"`
	Outcome         Outcome       `json:"outcome"`
	Setup           time.Duration `json:"setup,omitempty"`
	Runtime         time.Duration `json:"runtime,omitempty"`
	CPUTime         time.Duration `json:"cpuTime,omitempty"`
	Peak            Resources     `json:"peak"`
	TransferBytes   int64         `json:"transferBytes,omitempty"`
}

// Grant permits one start. First is false when the same Ticket was already granted: reconcile with the worker by
// Ticket before sending anything.
type Grant struct {
	Reservation Reservation `json:"reservation"`
	First       bool        `json:"first"`
}

// ReasonCode classifies why a Request cannot use a host now.
type ReasonCode string

// Reason codes. The first group cannot change without a new enrollment, budget or request.
const (
	ReasonPlatform      ReasonCode = "platform"
	ReasonProject       ReasonCode = "project"
	ReasonTrust         ReasonCode = "trust"
	ReasonCapability    ReasonCode = "capability"
	ReasonIsolation     ReasonCode = "isolation"
	ReasonPinned        ReasonCode = "pinned"
	ReasonTooLarge      ReasonCode = "too_large"
	ReasonInterruptible ReasonCode = "interruptible"
	ReasonLifetime      ReasonCode = "lifetime"
	ReasonBudget        ReasonCode = "budget"
	ReasonHostBudget    ReasonCode = "host_budget"

	ReasonPlacementOff ReasonCode = "placement_off"
	ReasonUnobserved   ReasonCode = "unobserved"
	ReasonStale        ReasonCode = "stale"
	ReasonRebooted     ReasonCode = "rebooted"
	ReasonReserved     ReasonCode = "reserved"
	ReasonDraining     ReasonCode = "draining"
	ReasonCommitted    ReasonCode = "budget_committed"
	ReasonCapacity     ReasonCode = "capacity"
	ReasonSlots        ReasonCode = "slots"
	ReasonQuiet        ReasonCode = "quiet"
	ReasonNoise        ReasonCode = "noise"
	ReasonHeld         ReasonCode = "held"
	ReasonDeclined     ReasonCode = "declined"
	ReasonLaunchBy     ReasonCode = "launch_expired"
)

// Reason explains one refusal. Host is empty when it applies to the whole fleet.
type Reason struct {
	Code   ReasonCode `json:"code"`
	Host   string     `json:"host,omitempty"`
	Detail string     `json:"detail,omitempty"`
}

// Action is what a round decided for a queued Request.
type Action string

// Round actions.
const (
	// ActionStart admitted the Request. Its Ticket is in the Decision.
	ActionStart Action = "start"
	// ActionOffered leaves the Request in an open Offer.
	ActionOffered Action = "offered"
	// ActionWait keeps the Request queued until capacity, a host or a budget changes.
	ActionWait Action = "wait"
	// ActionBlocked keeps the Request queued although no enrolled host could ever run it as things stand.
	ActionBlocked Action = "blocked"
)

// Decision explains one Request in a round.
type Decision struct {
	Request string        `json:"request"`
	Action  Action        `json:"action"`
	Host    string        `json:"host,omitempty"`
	Fence   int64         `json:"fence,omitempty"`
	Reasons []Reason      `json:"reasons,omitempty"`
	Waited  time.Duration `json:"waited"`
	Aged    bool          `json:"aged,omitempty"`
	// Earliest estimates the start of waiting work, on EarliestHost. Zero means there is no estimate.
	Earliest     time.Time `json:"earliest,omitzero"`
	EarliestHost string    `json:"earliestHost,omitempty"`
	// Late reports that the pessimistic estimate misses the deadline.
	Late bool `json:"late,omitempty"`
}

// Round is the committed result of Schedule.
type Round struct {
	PolicyExpired bool          `json:"policyExpired,omitempty"`
	Epoch         int64         `json:"epoch"`
	At            time.Time     `json:"at"`
	Decisions     []Decision    `json:"decisions"`
	Admitted      []Reservation `json:"admitted,omitempty"`
	// Offer is a genuine tradeoff left open. Everything the options agree on is already admitted.
	Offer *Offer `json:"offer,omitempty"`
	// NextWake is when time alone can change the result. Zero means only an event can.
	NextWake time.Time `json:"nextWake,omitzero"`
	// Truncated reports that the search bound was reached. The result is still feasible.
	Truncated bool `json:"truncated,omitempty"`
}

// Placement is one start within an Option.
type Placement struct {
	Request string `json:"request"`
	Host    string `json:"host"`
	// Carry the planner's evidence through a durable choice.
	Why       string `json:"why,omitempty"`
	Displaced string `json:"displaced,omitempty"`
}

// Metrics are estimates over the contested part of the queue. They are predictions, not measurements.
type Metrics struct {
	Started       int           `json:"started"`
	CeilingMicros int64         `json:"ceilingMicros"`
	Late          int           `json:"late"`
	TotalWait     time.Duration `json:"totalWait"`
}

// Option is one complete feasible plan for an Offer.
type Option struct {
	ID      string      `json:"id"`
	Summary string      `json:"summary"`
	Start   []Placement `json:"start,omitempty"`
	Wait    []string    `json:"wait,omitempty"`
	Metrics Metrics     `json:"metrics"`
}

// Contender is what a chooser needs to know about one contested Request.
type Contender struct {
	Request  string        `json:"request"`
	Design   string        `json:"design"`
	Title    string        `json:"title,omitempty"`
	Priority int           `json:"priority"`
	Waited   time.Duration `json:"waited"`
	Deadline time.Time     `json:"deadline,omitzero"`
	Need     Resources     `json:"need"`
	Quiet    bool          `json:"quiet,omitempty"`
	Expected time.Duration `json:"expected"`
	High     time.Duration `json:"high"`
	Samples  int           `json:"samples"`
}

// HostBrief is the bounded view of a host within an Offer.
type HostBrief struct {
	Light         bool      `json:"light,omitempty"`
	Host          string    `json:"host"`
	Free          Resources `json:"free"`
	MicrosPerHour int64     `json:"microsPerHour,omitempty"`
	InterruptPPM  int64     `json:"interruptPpm,omitempty"`
}

// Offer is a bounded choice between feasible plans. Pass its ID and an Option ID to Choose. Without an answer by
// DecideBy, the next round applies Default.
type Offer struct {
	ID         string      `json:"id"`
	Epoch      int64       `json:"epoch"`
	Default    string      `json:"default"`
	DecideBy   time.Time   `json:"decideBy"`
	Options    []Option    `json:"options"`
	Contenders []Contender `json:"contenders"`
	Hosts      []HostBrief `json:"hosts"`
}

// Choice answers an Offer. Reason is retained with the placements it causes.
type Choice struct {
	Offer  string `json:"offer"`
	Option string `json:"option"`
	Reason string `json:"reason,omitempty"`
}

// Queued is a waiting Request with its latest placement history.
type Queued struct {
	Request Request `json:"request"`
	// LastAction and LastReasons describe the last round that kept this request
	// queued. Leave elapsed time and forecasts out of the durable explanation.
	LastAction  Action   `json:"lastAction,omitempty"`
	LastReasons []Reason `json:"lastReasons,omitempty"`
	// Voided counts admissions that ended before launch. LastVoid explains the latest.
	Voided   int      `json:"voided,omitempty"`
	LastVoid []Reason `json:"lastVoid,omitempty"`
	// ContestedAt is when the Request first entered an Offer. It bounds how long choices can delay it.
	ContestedAt time.Time `json:"contestedAt,omitzero"`
	// Declined lists hosts a choice passed over, until DeclinedUntil.
	Declined      []string  `json:"declined,omitempty"`
	DeclinedUntil time.Time `json:"declinedUntil,omitzero"`
	DeclinedWhy   string    `json:"declinedWhy,omitempty"`
}

// HostStatus is a host with its current accounts.
type HostStatus struct {
	Owner    OwnerPolicy `json:"owner,omitzero"`
	Host     Host        `json:"host"`
	Boot     string      `json:"boot,omitempty"`
	SeenAt   time.Time   `json:"seenAt,omitzero"`
	Fresh    bool        `json:"fresh"`
	Draining bool        `json:"draining,omitempty"`
	DrainBy  time.Time   `json:"drainBy,omitzero"`
	// Drained reports a draining host that holds no reservations.
	Drained   bool      `json:"drained,omitempty"`
	Unmanaged Resources `json:"unmanaged"`
	Held      Resources `json:"held"`
	// OverrunMilliCPU is what running work was last seen to use beyond its share. Free leaves it out.
	OverrunMilliCPU int64     `json:"overrunMilliCpu,omitempty"`
	Free            Resources `json:"free"`
	// CommittedMicros covers held reservations. SpentMicros covers settled ones.
	CommittedMicros int64 `json:"committedMicros,omitempty"`
	SpentMicros     int64 `json:"spentMicros,omitempty"`
}

// BudgetStatus is one named budget.
type BudgetStatus struct {
	ID              string `json:"id"`
	LimitMicros     int64  `json:"limitMicros"`
	CommittedMicros int64  `json:"committedMicros"`
	SpentMicros     int64  `json:"spentMicros"`
}

// Totals account for every physical launch once. They survive Prune.
type Totals struct {
	Launches    int `json:"launches"`
	Succeeded   int `json:"succeeded"`
	Failed      int `json:"failed"`
	Stopped     int `json:"stopped"`
	Interrupted int `json:"interrupted"`
	// Unknown counts receipts that could not establish an outcome.
	Unknown       int           `json:"unknown"`
	Contaminated  int           `json:"contaminated"`
	CostMicros    int64         `json:"costMicros"`
	TransferBytes int64         `json:"transferBytes"`
	QueueTime     time.Duration `json:"queueTime"`
	SetupTime     time.Duration `json:"setupTime"`
	RunTime       time.Duration `json:"runTime"`
	CPUTime       time.Duration `json:"cpuTime"`
}

// Snapshot is a consistent read of the ledger.
type Snapshot struct {
	PrivateHosts  map[string]PrivateHost  `json:"privateHosts,omitempty"`
	ProjectLimits map[string]ProjectLimit `json:"projectLimits,omitempty"`
	// projectHeld includes unanswered starts that are no longer in Live.
	projectHeld map[string]int64
	// pinDemand keeps the planner's measured demand by request ID for local probe decisions.
	pinDemand map[string]Resources
	// PolicyDeadline includes elapsed reservations until reconciliation, even when idle.
	PolicyDeadline time.Time      `json:"policyDeadline,omitzero"`
	Version        int64          `json:"version"`
	Epoch          int64          `json:"epoch"`
	At             time.Time      `json:"at"`
	PlacementOff   bool           `json:"placementOff,omitempty"`
	Hosts          []HostStatus   `json:"hosts"`
	Queue          []Queued       `json:"queue"`
	Live           []Reservation  `json:"live"`
	Settled        []Reservation  `json:"settled"`
	Budgets        []BudgetStatus `json:"budgets"`
	Offer          *Offer         `json:"offer,omitempty"`
	Totals         Totals         `json:"totals"`
}
