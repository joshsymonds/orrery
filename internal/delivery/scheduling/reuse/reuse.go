// Package reuse decides whether a consumer may share one physical execution with others or receive a result that was
// already verified. It records those decisions and keeps the evidence and artifacts they lead to.
//
// The caller owns commands, dispatch, stopping, project policy and receipts. This package owns the versioned equivalence
// key, the atomic choice between a hit, a join and a miss, the subscribers of each attempt, and what is retained.
// Anything missing, undeclared or doubtful makes work private: it runs on its own and is never offered to anyone else.
package reuse

import (
	"context"
	"errors"
	"io"
	"time"
)

// Errors a caller can act on. Test for them with errors.Is.
var (
	// ErrInvalid reports a malformed call. Repeating it cannot succeed.
	ErrInvalid = errors.New("reuse: invalid")
	// ErrConflict reports an identity that already names something different.
	ErrConflict = errors.New("reuse: identity already used with different content")
	// ErrUnknown reports a consumer or attempt the store has never recorded, or has since forgotten.
	ErrUnknown = errors.New("reuse: unknown")
	// ErrPending reports a consumer whose attempt has not completed.
	ErrPending = errors.New("reuse: pending")
	// ErrDetached reports a consumer that withdrew.
	ErrDetached = errors.New("reuse: detached")
	// ErrDenied reports a reader without access. A Policy returns it to refuse a read.
	ErrDenied = errors.New("reuse: denied")
	// ErrStale reports a launch that has been replaced, or a change to an attempt that has already completed.
	ErrStale = errors.New("reuse: stale")
	// ErrExpired reports content that retention has removed.
	ErrExpired = errors.New("reuse: expired")
	// ErrDamaged reports retained content or a record that failed verification.
	ErrDamaged = errors.New("reuse: damaged")
	// ErrCapacity reports a retention bound that nothing can be released to satisfy.
	ErrCapacity = errors.New("reuse: at capacity")
	// ErrBusy reports a store directory another process holds.
	ErrBusy = errors.New("reuse: store in use")
	// ErrUncertain reports a write whose durability is unknown. Every later call returns it until the store is reopened.
	ErrUncertain = errors.New("reuse: durability uncertain, reopen the store")
)

// Mode is what a consumer asked for. The zero value is Fresh.
type Mode int

// Fresh always launches an independent, private attempt. Share permits a join, a hit, and later use by others.
const (
	Fresh Mode = iota
	Share
)

// Class is what the project declares about a process. Only Deterministic work can be shared.
type Class int

// Unclassified is the zero value, so work that nobody declared stays private.
const (
	Unclassified Class = iota
	// Deterministic work has no external effect, and its result depends on nothing outside its declared Inputs.
	Deterministic
	// External work changes something outside its workspace.
	External
	// Health work observes the present state of a host or service.
	Health
	// Sample work is one independent measurement among several.
	Sample
)

// NoEdits is the Edits of a source shipped exactly as committed.
const NoEdits = "none"

// Inputs is everything a result may depend on. All of it is matched. An empty field or a nil collection means the
// caller could not establish it, which keeps the work private. State "none" with an empty, non-nil collection. Unknown
// alone may be nil.
type Inputs struct {
	// Repository identifies the source project.
	Repository string
	// Revision and Tree are full Git object IDs.
	Revision, Tree string
	// Edits is the digest of the declared edits shipped over Revision, or NoEdits.
	Edits string
	// Directory is the working directory relative to the source root, "." for the root itself.
	Directory string
	// Command is the exact, unredacted argument list. It is hashed and never stored.
	Command []string
	// Closure is the digest of the realized dependency manifest.
	Closure string
	// Platform is the system the closure was realized for, such as x86_64-linux.
	Platform string
	// Bindings maps each private binding to its version. Never supply a value.
	Bindings map[string]string
	// External maps each declared input from outside the source to the digest of its content.
	External map[string]string
	// Isolation names the isolation the command ran under.
	Isolation string
	// Limits bounds the execution.
	Limits Limits
	// Outputs lists every artifact the command may leave.
	Outputs []Output
	// Unknown names anything else that could affect the result and could not be pinned. Any entry keeps the work private.
	Unknown []string
}

// Limits is the resource contract of an execution. Every field is required.
type Limits struct {
	Timeout     time.Duration
	MilliCPU    int64
	MemoryBytes int64
	// OutputBytes bounds the evidence text and artifacts of one result together.
	OutputBytes int64
}

// Output is one artifact, by its slash-separated path relative to the output root.
type Output struct {
	Path     string
	Optional bool
}

// Request is one consumer's claim. A repeated Consumer must repeat everything but Attempt.
type Request struct {
	// Consumer is the durable operation ID of whoever asked.
	Consumer string
	// Principal is who the consumer acts for.
	Principal string
	// Attempt is the physical ID to use if this claim launches. Derive it from Consumer so a replay proposes it again.
	Attempt string
	Mode    Mode
	Class   Class
	Inputs  Inputs
	// MaxAge tightens the policy's bound on the age of a completed result. Zero accepts the policy's.
	MaxAge time.Duration
}

// Grant is a project's current terms for one request. The zero value refuses sharing.
type Grant struct {
	// Approved admits this exact process to sharing.
	Approved bool
	// Boundary names the trust boundary. Results never cross it.
	Boundary string
	// Version identifies the policy that approved it. A new version matches no earlier result.
	Version string
	// MaxAge bounds the age of a completed result. Zero permits joining live work only.
	MaxAge time.Duration
}

// Access is one proposed read of a result.
type Access struct {
	// Principal is the reader. Consumer is the subscription being read.
	Principal, Consumer string
	// Attempt is the execution, and Origin the principal whose claim launched it.
	Attempt, Origin string
	// Boundary is empty for private work.
	Boundary string
}

// Policy is the caller's live project policy. The store calls it without holding a lock and never caches an answer.
type Policy interface {
	// Approve returns the terms in force now. An error fails the claim, which can be repeated.
	Approve(ctx context.Context, r Request) (Grant, error)
	// Authorize returns nil to permit the read and ErrDenied to refuse it.
	Authorize(ctx context.Context, a Access) error
}

// Kind is how a claim is served.
type Kind string

// Run launches a new attempt, Join subscribes to a live one, and Hit subscribes to a completed one.
const (
	Run  Kind = "run"
	Join Kind = "join"
	Hit  Kind = "hit"
)

// Decision is the durable answer to a claim.
type Decision struct {
	Kind    Kind
	Attempt string
	// Launch is the current dispatch fence within Attempt.
	Launch int
	// Key is the equivalence key, empty for private work.
	Key string
	// Reason explains a Run: why it is private, or why nothing could serve it.
	Reason string
	// Replayed marks an answer recorded earlier. Reconcile Attempt by ID before dispatching a replayed Run.
	Replayed bool
}

// Outcome is how an attempt ended.
type Outcome string

// Only Passed can be offered to a later claim.
const (
	Passed Outcome = "passed"
	Failed Outcome = "failed"
	// Stopped is an execution that was canceled or ran out of time.
	Stopped Outcome = "stopped"
	// Uncertain is an execution whose effects or result could not be established.
	Uncertain Outcome = "uncertain"
	// Incomplete is an execution that exited successfully without a required output. Only the store assigns it.
	Incomplete Outcome = "incomplete"
)

// Evidence is the original record of the execution. Supply only text that is already redacted.
type Evidence struct {
	// Observation and Execution are the caller's identities for the record and the process.
	Observation string `json:"observation"`
	Execution   string `json:"execution"`
	Host        string `json:"host"`
	// Started and Ended come from the worker's receipt.
	Started  time.Time `json:"started"`
	Ended    time.Time `json:"ended"`
	ExitCode int       `json:"exitCode"`
	// Truncated and Redacted describe Text.
	Truncated bool `json:"truncated"`
	Redacted  bool `json:"redacted"`
	// Limitation records any doubt, such as interference on the host. It keeps the result from later claims.
	Limitation string `json:"limitation"`
	Text       string `json:"-"`
}

// Artifact is one retained file.
type Artifact struct {
	Path string `json:"path"`
	// Digest is "sha256:" followed by the hexadecimal digest the worker reported.
	Digest     string `json:"digest"`
	Size       int64  `json:"size"`
	Executable bool   `json:"executable"`
}

// Upload is an artifact with its content. The store closes what Open returns.
type Upload struct {
	Artifact

	Open func() (io.ReadCloser, error)
}

// Result is the terminal receipt of one launch.
type Result struct {
	Attempt string
	Launch  int
	Outcome Outcome
	// Realized is what the worker verified it ran with. Shared work requires it to match the claim.
	Realized  Inputs
	Evidence  Evidence
	Artifacts []Upload
}

// Reader is a principal reading the result of a consumer.
type Reader struct {
	Consumer, Principal string
}

// Receipt is what a consumer is given. It says how the result was obtained and never whether to accept it.
type Receipt struct {
	Consumer string
	// Kind distinguishes the consumer's own Run from a Join or a Hit.
	Kind    Kind
	Attempt string
	Launch  int
	Key     string
	Outcome Outcome
	// Withheld says why the result is not offered to later claims.
	Withheld  string
	Evidence  Evidence
	Artifacts []Artifact
	// Claimed is when this consumer was served, and Recorded when the result was.
	Claimed, Recorded time.Time
	// Expired marks a receipt whose text and artifacts retention has removed.
	Expired bool
}

// Live is an attempt that has not completed.
type Live struct {
	Attempt string
	Launch  int
	// Consumers are the subscribers that have not detached, in the order they claimed.
	Consumers []string
	// Draining admits no more subscribers.
	Draining bool
	// Stop asks the caller to stop the execution, because its last subscriber detached.
	Stop bool
}
