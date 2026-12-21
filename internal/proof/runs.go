package proof

import (
	"context"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

// RunConsumerKey preserves present primary slot zero and the entire receiving scope.
func RunConsumerKey(c *v1.ProofRecord_Consumer) (string, error) {
	if c.GetScope().GetRepository() == "" || c.Slot == nil {
		return "", ErrInvalid
	}
	return ConsumerKey(c)
}

// RunAuthority comes from the host, never from a model answer.
type RunAuthority struct {
	Access      Access
	Isolation   string
	Fresh       bool
	Independent bool
	// FreshnessID identifies this authorized invocation when fresh work is required.
	FreshnessID string
}

// InputRequest pairs the intended manifest with its receiving proof slot.
type InputRequest struct {
	Receiver  *v1.ProofRecord_Consumer
	Requested *v1.ProofRecord_Manifest
}

// ResolvedInputs keeps verified physical inputs and unresolved facts beside the request.
type ResolvedInputs struct {
	InputRequest
	Actual   *v1.ProofRecord_Manifest
	Unknowns []string
}

// EquivalenceKey is a lookup hint for verified inputs, never authority to grant credit.
type EquivalenceKey struct {
	Isolation, Digest, FreshnessID string
}

// Key excludes unresolved inputs and requires an invocation identity for fresh work.
func (r ResolvedInputs) Key(auth RunAuthority) (EquivalenceKey, error) {
	if _, err := RunConsumerKey(r.Receiver); err != nil {
		return EquivalenceKey{}, err
	}
	if auth.Isolation == "" || r.Requested == nil || (auth.Fresh && auth.FreshnessID == "") {
		return EquivalenceKey{}, ErrInvalid
	}
	if len(r.Unknowns) > 0 || r.Actual.GetDigest() == "" {
		return EquivalenceKey{}, ErrUnavailable
	}
	return EquivalenceKey{auth.Isolation, r.Actual.GetDigest(), auth.FreshnessID}, nil
}

// InputResolver verifies actual identities and reports every unresolved input.
type InputResolver interface {
	Resolve(context.Context, RunAuthority, InputRequest) (ResolvedInputs, error)
}

// MemberSet is independently schedulable. RequestID names the immutable request record.
type MemberSet struct {
	RequestID string
	Inputs    ResolvedInputs
	Execution *v1.ProofRecord_Execution
}

// Fence identifies one generation of a logical work item.
type Fence struct {
	WorkID     string
	Generation int64
}

// Ownership lists members still needed by one attached receiver.
type Ownership struct {
	Request, Expectation, Obligation *Record
	Receiver                         *v1.ProofRecord_Consumer
	Members                          []string
}

// RunWork keeps the original source even after its last consumer detaches.
type RunWork struct {
	// OriginalConsumers identifies a pre-fix replacement checkpoint.
	OriginalConsumers []*v1.ProofRecord_Consumer

	PriorAttemptID string
	State          string
	WardenRequest  string
	WardenGrant    string
	WardenAttempt  string
	WardenResult   string
	Remaining      []string
	Completed      *v1.ProofRecord_Executed
	Fence
	Source       MemberSet
	Attempt      *v1.ProofRecord_Attempt
	Owners       []Ownership
	Observations []*Record
	// Judgment is the committed recovery decision (resume or lost) that the latest such judgment on this generation
	// filed, nil when there is none. Its identity is the predecessor of the next judgment.
	Judgment *Record
}

// Coordinator schedules independent sets and reconciles live work after restart.
type Coordinator interface {
	Offer(context.Context, RunAuthority, []MemberSet) ([]RunWork, error)
	Detach(context.Context, RunAuthority, Fence, *v1.ProofRecord_Consumer) error
	Resume(context.Context, RunAuthority) error
}

// RunEvent commits the trusted append and ownership mutation atomically.
// WriteID is the stable event identity. Fence is the expected generation.
type RunEvent struct {
	Authority RunAuthority
	Fence     Fence
	Write     Append
}

// Reservation distinguishes the creator from consumers joining existing work.
type Reservation struct {
	Work    RunWork
	Created bool
}

// OwnershipStore commits each event and its generation check in one transaction.
type OwnershipStore interface {
	ReserveOrJoin(context.Context, RunEvent, MemberSet) (Reservation, error)
	Start(context.Context, RunEvent, *v1.ProofRecord_Attempt) error
	Retain(context.Context, RunEvent, string, *v1.ProofRecord_Observation) error
	Complete(context.Context, RunEvent, *v1.ProofRecord_Executed) error
	DetachConsumer(context.Context, RunEvent, *v1.ProofRecord_Consumer) error
	Recoverable(context.Context, RunAuthority) ([]RunWork, error)
	RecoverableRun(context.Context, RunAuthority, Fence) (RunWork, error)
	Recover(context.Context, RunEvent, *v1.ProofRecord_RecoveryDecision) (RunWork, error)
}

// PhysicalExecutor returns Warden identity at launch and streams independently
// completed observation records. Observe can reattach after a restart.
type PhysicalExecutor interface {
	Launch(context.Context, RunAuthority, RunWork) (*v1.ProofRecord_Attempt, error)
	Observe(context.Context, RunAuthority, RunWork, func(*Record) error) (*v1.ProofRecord_Executed, error)
	// Clean removes the physical holder and checkout of an attempt whose observation is retained. It never runs the
	// command. A failure leaves the cleanup owed, and a later Clean retries it. A finished cleanup is recorded, so a
	// repeat does no I/O.
	Clean(context.Context, RunAuthority, RunWork) error
}

// Judgment supplies an R1 request and the exact authorized records it cites.
type Judgment struct {
	// Exclusion explains a measured exclusion the receiver may judge.
	Exclusion string
	// CommandExit is the authenticated inner exit for task command reviews only.
	CommandExit *int32
	// NoReplacement excludes a physical retry when no outstanding launch can be registered.
	NoReplacement bool
	// Stage is the controller's receiving stage, independent of the observation's origin.
	Stage     StageKey
	Request   *Record
	Citations []*Record
}

// Responder returns the matching R1 decision with reasons, uncertainties and citations.
type Responder interface {
	Decide(context.Context, Judgment) (*Record, error)
}

// RespondFunc allows deterministic model responses without a live model.
type RespondFunc func(context.Context, Judgment) (*Record, error)

// Decide calls the injected responder when present.
func (f RespondFunc) Decide(ctx context.Context, j Judgment) (*Record, error) {
	if f == nil {
		return nil, ErrUnavailable
	}
	return f(ctx, j)
}

// Application binds a receiving decision to its original evidence and trusted append.
type Application struct {
	Judgment
	Reassesses string // Prior receiving result, preserved as history.
	Decision   *Record
	Write      Append
}

// ApplicationService commits and validates receiving results.
type ApplicationService interface {
	// Check verifies the consuming actor's authority for the applied result ID
	// and exact receiver, including its slot. It re-resolves live receiving
	// inputs before allowing use. Only nil permits consumption.
	Check(
		ctx context.Context,
		auth RunAuthority,
		actor, appliedResultID string,
		receiver *v1.ProofRecord_Consumer,
	) error

	// Apply rechecks authority and returns the committed R1 result and receipt.
	Apply(context.Context, RunAuthority, Application) (*Record, Receipt, error)
}

// UnavailableRuns is an inert dependency for staged implementations.
type UnavailableRuns struct{}

var _ InputResolver = UnavailableRuns{}

// Resolve cannot certify inputs.
func (UnavailableRuns) Resolve(context.Context, RunAuthority, InputRequest) (ResolvedInputs, error) {
	return ResolvedInputs{}, ErrUnavailable
}

var _ Coordinator = UnavailableRuns{}

// Offer leaves all sets unscheduled.
func (UnavailableRuns) Offer(context.Context, RunAuthority, []MemberSet) ([]RunWork, error) {
	return nil, ErrUnavailable
}

// Detach leaves membership intact.
func (UnavailableRuns) Detach(context.Context, RunAuthority, Fence, *v1.ProofRecord_Consumer) error {
	return ErrUnavailable
}

// Resume starts no recovery workers.
func (UnavailableRuns) Resume(context.Context, RunAuthority) error { return ErrUnavailable }

var _ OwnershipStore = UnavailableRuns{}

// ReserveOrJoin creates no reservation or membership.
func (UnavailableRuns) ReserveOrJoin(context.Context, RunEvent, MemberSet) (Reservation, error) {
	return Reservation{}, ErrUnavailable
}

// Start binds no physical attempt.
func (UnavailableRuns) Start(context.Context, RunEvent, *v1.ProofRecord_Attempt) error {
	return ErrUnavailable
}

// Retain stores no observation.
func (UnavailableRuns) Retain(context.Context, RunEvent, string, *v1.ProofRecord_Observation) error {
	return ErrUnavailable
}

// Complete leaves the current generation unchanged.
func (UnavailableRuns) Complete(context.Context, RunEvent, *v1.ProofRecord_Executed) error {
	return ErrUnavailable
}

// DetachConsumer writes no detachment event.
func (UnavailableRuns) DetachConsumer(context.Context, RunEvent, *v1.ProofRecord_Consumer) error {
	return ErrUnavailable
}

// Recoverable cannot establish whether work remains.
func (UnavailableRuns) Recoverable(context.Context, RunAuthority) ([]RunWork, error) {
	return nil, ErrUnavailable
}

// Recover applies no recovery decision.
func (UnavailableRuns) Recover(context.Context, RunEvent, *v1.ProofRecord_RecoveryDecision) (RunWork, error) {
	return RunWork{}, ErrUnavailable
}

var _ PhysicalExecutor = UnavailableRuns{}

// Launch submits no Warden request.
func (UnavailableRuns) Launch(context.Context, RunAuthority, RunWork) (*v1.ProofRecord_Attempt, error) {
	return nil, ErrUnavailable
}

// Observe invokes no output callback.
func (UnavailableRuns) Observe(
	context.Context,
	RunAuthority,
	RunWork,
	func(*Record) error,
) (*v1.ProofRecord_Executed, error) {
	return nil, ErrUnavailable
}

// Clean removes nothing.
func (UnavailableRuns) Clean(context.Context, RunAuthority, RunWork) error {
	return ErrUnavailable
}

var _ Responder = UnavailableRuns{}

// Decide produces no model judgment.
func (UnavailableRuns) Decide(context.Context, Judgment) (*Record, error) { return nil, ErrUnavailable }

var _ ApplicationService = UnavailableRuns{}

// Check grants no credit.
func (UnavailableRuns) Check(context.Context, RunAuthority, string, string, *v1.ProofRecord_Consumer) error {
	return ErrUnavailable
}

// Apply issues no result or receipt.
func (UnavailableRuns) Apply(context.Context, RunAuthority, Application) (*Record, Receipt, error) {
	return nil, Receipt{}, ErrUnavailable
}

// RecoverableRun has no live ownership.
func (UnavailableRuns) RecoverableRun(context.Context, RunAuthority, Fence) (RunWork, error) {
	return RunWork{}, ErrUnavailable
}
