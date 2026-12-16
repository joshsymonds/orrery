// Package fleettransport defines the dormant, private granted-attempt executor.
// Only generated transport Frames cross stdio. All Go configuration, paths,
// observations, callbacks and recovery records below are local to their owner.
package fleettransport

import (
	"context"
	"io"
	"time"

	"github.com/joshsymonds/orrery/internal/clock"
	"github.com/joshsymonds/orrery/internal/fleet"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
)

// Key locates private intent. It is not authority: compare the full Fence
// before every effect, including on reconnect and when names are reused.
type Key struct {
	RequestID string
	AttemptID string
}

// Grant is selected by Warden, not the executor. Records carry both the
// record IDs and typed R1 bodies; check all against the current journal head.
type Grant struct {
	Request                       *fleetv1.FleetRequest
	Board, Ruling, Lease, Attempt *fleetv1.FleetRecord
}

// Execution pairs a grant with the original occurrence and expressly supplied bytes.
type Execution struct {
	Grant   Grant
	Binding fleet.Binding
	Route   fleet.Route
	Source  SourceInputs
	Observe Observer
	// Reviewed is nil for ordinary work. A present binding is used only with
	// the permission the Authority derives for this grant (see Access.Reviewed).
	Reviewed *ReviewedBinding
}

// Controller reads only committed results. Cancel records intent even if
// the link is down. Reconcile never starts work. Settle requires a fresh
// RELEASE ruling, not the original GRANT or a successful process exit.
type Controller interface {
	Execute(context.Context, Execution) (Report, error)
	Cancel(context.Context, Key) (Report, error)
	Reconcile(context.Context, Key, Observer) (Report, error)
	Settle(context.Context, Release) (Report, error)
	ReadReceipt(context.Context, Key) (Report, error)
	ReadResult(context.Context, Key) (Committed, error)
	OpenResult(context.Context, Key, string) (io.ReadCloser, error) // committed artifact ID
}

// Release fences settlement against both the attempt and the observed history.
type Release struct {
	Fence            *wire.Fence
	RulingID         string
	LeaseRecordID    string // new release record supersedes Fence.lease_id
	ExpectedSequence int64
}

// Report is the safe projection for Warden. A missing result, unreachable
// link, unknown effect and verified destruction are independent facts.
type Report struct {
	Fence                                        *wire.Fence
	Status                                       *wire.Status
	Reason                                       wire.Reason
	LinkLost, EffectUncertain, Residue, Released bool
	ResultID                                     string
	Collection                                   *wire.CollectionAck
	Cleanup                                      *wire.CleanupReceipt
	Destroyed                                    *Destruction
}

// Committed links verified content to the exact journal records that made it readable.
type Committed struct {
	Fence            *wire.Fence
	Result, Readings *fleetv1.FleetRecord
	Receipt          *wire.Receipt
}

// Observer receives only checked redacted bytes and scoped observations.
type Observer interface {
	Progress(context.Context, *wire.Fence, *wire.Progress) error
	Pulse(context.Context, *wire.Fence, *fleetv1.FleetReadings) error
}

// ControllerConfig has no placement input or implicit fallback for missing authority.
type ControllerConfig struct {
	Work      WorkObserver
	Stage     StageTools
	Bootstrap SessionBootstrap
	Hooks
	Journal     fleet.Journal
	Binder      fleet.Binder
	Checker     fleet.Checker
	Authority   Authority
	Destruction DestructionVerifier
	State       State[Intent]
	Builder     Builder
	Links       Linker
	Returns     ResultStore
	// Approvals is optional. When set, it supplies the controller's trusted,
	// currently approved identity for an exact local key, and only spot
	// replies may project its proof. Nil projects nothing.
	Approvals ActivityApprovals
}

// Hooks are local synchronization points. A barrier returns on a signal or
// cancellation; it is never a scheduler, a timeout or proof of an effect.
type Hooks struct {
	Clock   clock.Clock
	Barrier func(context.Context, Key, Boundary) error
}

// Boundary names an effect that has not yet occurred.
type Boundary string

// Controller and destination phase barriers.
const (
	BeforeConnect   Boundary = "connect"
	BeforeStage     Boundary = "stage"
	BeforeProvision Boundary = "provision"
	BeforeLaunch    Boundary = "launch"
	BeforeCollect   Boundary = "collect"
	BeforeCommit    Boundary = "commit"
	BeforeAck       Boundary = "ack"
	BeforeCleanup   Boundary = "cleanup"
	BeforeRelease   Boundary = "release"
)

// Authority re-reads private facts for exactly this candidate, never picks
// another one. Recheck freshness, reach, identity and origin on every dial.
type Authority interface {
	Current(context.Context, Grant, fleet.Route) (Access, error)
}

// Access is a point-in-time answer for one grant, not durable authorization.
type Access struct {
	ReleaseCommit string
	OpenExport    func(func(io.ReadWriter) error) error
	Candidate     fleet.Candidate
	Endpoint      Endpoint
	Policy        Policy
	// Reviewed is derived by the Authority from independent approval facts.
	// It is nil unless this grant may use reviewed material.
	Reviewed *ReviewedPermission
}

// Policy is independently supplied at each end. AllowSource covers every
// use of bytes (including edits, inputs and Git metadata). Guarded output
// must satisfy both the manifest and the local cap, including local-only data.
type Policy struct {
	// Approve runs once after durable creation and before bootstrap custody.
	Approve func(context.Context, Intent) error
	// ApprovalDigest reopens the original job on fixed journal reads only.
	ApprovalDigest func(context.Context, *wire.Fence, fleet.Route) (string, error)
	// BuildInput pins a preparation route through publication under its grant.
	BuildInput  string
	Cold        bool
	AllowSource func(context.Context, Material) error
	Outputs     fleet.Outputs
	Tool        ToolConfig
	SiteInputs  map[string]LocalInput // opaque ID -> private origin binding
	Devices     map[string][]string   // selected device incarnation -> local device nodes
	Redactions  [][]byte
	// Reviewed is the approved binding of this attempt; nil means ordinary work.
	Reviewed *ReviewedBinding
	// ReviewedPermission must match Reviewed independently of the manifest.
	ReviewedPermission *ReviewedPermission
	// ReviewedOutputs is the local ceiling of the released rule for this exact selection. Nil means no reviewed rule.
	ReviewedOutputs []ReviewedOutput
	// reviewedInstall is the in-memory input Authorize verified for this grant.
	// It is only ever set by DestinationAuthority after every gate, never from a
	// frame or manifest, and it is never persisted or serialized.
	reviewedInstall *verifiedReviewedInstall
}

// LocalInput maps a protected local file to an approved in-sandbox target.
type LocalInput struct {
	Path, Target, SHA256 string
}

// DestructionVerifier is independent of the link, helper and workload.
type DestructionVerifier interface {
	VerifyDestroyed(context.Context, *fleetv1.FleetMachine) (Destruction, error)
}

// Destruction requires independent, authenticated positive evidence for this incarnation.
type Destruction struct {
	Machine   *fleetv1.FleetMachine
	Freshness fleet.Freshness
	Evidence  *fleetv1.FleetEvidence
}

// State belongs to one side only. Save is durable compare-and-swap, with
// expected revision zero for create. List includes unresolved predecessors;
// never overwrite a different fence. Retain terminal tombstones across restart.
type State[T any] interface {
	Load(context.Context, Key) (T, uint64, error)
	Save(ctx context.Context, key Key, expected uint64, next T) (uint64, error)
	List(context.Context) ([]Key, error)
}

// Intent precedes even bootstrap. Reopen by key, then reread the journal;
// neither an unacknowledged append nor a missing reply authorizes a replay.
type Intent struct {
	Plan            Plan
	Binding         fleet.Binding
	Route           fleet.Route
	Grant           Grant
	CancelRequested bool
	Cursor          *wire.Cursor
	Staged          *Staged
	Report          Report
}

// Plan is immutable after preparation. Its manifest is the transferable
// subset; all paths used to find the actual bytes stay local.
type Plan struct {
	Fence    *wire.Fence
	Manifest *wire.Manifest
}

// SourceInputs contains only caller-supplied material. Deletions have no
// bytes; edit order and identities come from Binding.Selection.Edits.
type SourceInputs struct {
	Gate            *wire.Gate // absent on historical executions
	BaseCommit      string
	Edits, Portable []FileData
}

// FileData supplies one regular file relative to the selected tree.
type FileData struct {
	Path string
	Mode uint32
	Data []byte
}

// Material qualifies content for a private disclosure check before transfer.
type Material struct {
	Use    MaterialUse
	Object fleet.SnapshotObject // OID and commit absent for explicit data
}

// MaterialUse distinguishes grants to read the same content for different purposes.
type MaterialUse string

// Source disclosure domains.
const (
	Code        MaterialUse = "code"
	Comparison  MaterialUse = "comparison"
	WorkingEdit MaterialUse = "edit"
	Portable    MaterialUse = "portable"
)

// SourceConfig keeps Git access and independent request validation on the controller.
type SourceConfig struct {
	Binder    fleet.Binder
	Snapshots fleet.Snapshotter
}

// Builder revalidates the binding and returns only the authorized transfer set.
type Builder interface {
	Build(context.Context, Execution, Access) (Plan, Blobs, error)
}

// Blobs opens only manifest-approved content by digest. Caller closes each
// reader and the collection. Upload spools belong to the supervisor instead.
type Blobs interface {
	Open(context.Context, string) (io.ReadCloser, error)
	Close() error
}

// Installer verifies and materializes the entire set before yielding a runnable tree.
type Installer interface {
	Install(context.Context, Workspace, Blobs) (Installed, error)
}

// Workspace is issued only after the supervisor has fenced a fresh owned
// root and acquired busy protection. No directory is selected by the peer.
type Workspace struct {
	Plan   Plan
	Root   string
	Policy Policy
	// Reviewed is the permission the Authority derived independently for this
	// grant. Reviewed material is installed only when it attests the descriptor.
	Reviewed *ReviewedPermission
}

// Installed names only verified local bindings under supervisor custody.
type Installed struct {
	Workspace                 Workspace
	Tree, Home, Temp, Reports string
	Inputs                    []LocalInput
	TreeSHA256                string
	// Reviewed is the private stream layout under Reports for reviewed work only.
	Reviewed *ReviewedLayout
	// ReviewerRoot holds the verified canonical reviewed source, and RequestFile
	// the approved private request. Both are empty for ordinary work.
	ReviewerRoot, RequestFile string
}

// ToolConfig is trusted local provisioning information, never a project
// recipe. Cache sharing requires the project, trust domain, entry and pins.
type ToolConfig struct {
	// ReceiptView is local authority and cannot be imported with a job.
	ReceiptView                      string `json:"-"`
	Entry, LockSHA256, ClosureSHA256 string
	Runner                           *fleetv1.FleetComponent
	Project, TrustDomain, CacheRoot  string
	Provisioner, LockedSource        string
	Environment                      map[string]string
}

// Tools provisions or verifies the pinned closure outside project execution.
type Tools interface {
	Resolve(context.Context, Installed) (Environment, error)
}

// Environment describes the measured tool and explicit sandbox bindings.
type Environment struct {
	ClosureSHA256 string
	Mounts        []string
	Cache         string
	Variables     map[string]string
}

// Scope is reserved and persisted before Start. A name or PID alone never
// proves ownership. Inspect must also work without the original Go handle.
type Scope struct {
	Fence           *wire.Fence
	ID, Incarnation string
}

// Runtime owns a single launch per scope and all its descendants until drained.
type Runtime interface {
	Reserve(context.Context, *wire.Fence) (Scope, error)
	Start(context.Context, Scope, Installed, Environment, Streams) error
	Inspect(context.Context, Scope) (Observation, error)
	Wait(context.Context, Scope) (Observation, error)
	Stop(context.Context, Scope) error
}

// Observation separates actual command exit from failure to inspect the scope.
type Observation struct {
	TimedOut bool
	Scope    Scope
	State    ScopeState
	Empty    bool // includes descendants
	Result   *fleetv1.FleetResult
	Readings *fleetv1.FleetReadings
}

// ScopeState distinguishes an unobserved process from one known never to have run.
type ScopeState uint8

// ScopeUnknown is the safe zero value; it does not authorize a launch.
const (
	ScopeUnknown ScopeState = iota
	ScopeNotStarted
	ScopeLive
	ScopeExited
)

// Streams is the only sink for untrusted bytes. Runtime drains both pipes
// before Wait returns. No writer may forward raw diagnostics to a link.
type Streams struct {
	Stdout, Stderr, Diagnostic io.Writer
	Pulse                      func(context.Context, *fleetv1.FleetReadings) error
}

// Egress opens or resumes a private destination spool. Finish seals after
// the scope drains. Close drops handles; only fenced Cleanup removes data.
type Egress interface {
	Open(context.Context, Workspace, string) (Spool, error) // supervisor-owned spool root
}

// Spool retains redacted streams and sealed output across client disconnects.
type Spool interface {
	Streams() Streams
	Replay(context.Context, *wire.Cursor, Observer) error
	Finish(context.Context, Installed, Observation) (*wire.Receipt, error)
	Collect(context.Context, *wire.Collect, func(*wire.Chunk) error) error
	Close() error
}

// ResultStore is controller-private. Receiving or sealing is not publishing.
// Open verifies bytes against committed evidence. Reclaim must exclude
// committed or possibly committing sets, including after a lost append reply.
type ResultStore interface {
	Begin(context.Context, Plan, Policy, Observer) (Import, error) // observer sees only verified progress
	Open(context.Context, Committed, string) (io.ReadCloser, error)
	Reclaim(context.Context, *wire.Fence, fleet.Journal) error
}

// Import resumes at durable offsets; Seal validates the complete set before staging.
type Import interface {
	Observer
	Cursor() *wire.Cursor
	Accept(context.Context, *wire.Receipt) error
	WriteChunk(context.Context, *wire.Chunk) error
	Seal(context.Context) (Staged, error)
	Close() error
}

// Staged is immutable, not a publication token or a caller-writable location.
type Staged struct {
	Fence         *wire.Fence
	Receipt       *wire.Receipt
	ReceiptSHA256 string
	Evidence      []*fleetv1.FleetEvidence
}

// Endpoint and Bootstrap are private. Only a worker already reachable via
// this exact local or SSH binding is eligible. No command text from a peer.
type Endpoint struct {
	Reach       fleet.Reach
	Worker      fleet.Authority
	Observation fleet.Observation
	Local       bool
	SSHHost     string
	Helper      *fleetv1.FleetComponent
}

// LinkConfig uses pinned private executables, never commands from the tree.
type LinkConfig struct {
	SpotPin SSHResolver
	Hooks
	Authority                       Authority
	Bootstrap                       Bootstrap
	SSHExecutable, HelperExecutable string
}

// Bootstrap owns installation and recovery of temporary helper resources.
type Bootstrap interface {
	Ensure(context.Context, *wire.Fence, Endpoint) error
	Cleanup(context.Context, *wire.Fence, Endpoint) error
}

// Linker checks the bound endpoint anew even for cleanup or reattachment.
type Linker interface {
	Connect(context.Context, Grant, fleet.Route, Plan) (Link, error)
	Cleanup(context.Context, Grant, fleet.Route, *wire.Fence) error // owned bootstrap only
}

// Link is returned after authenticated preflight. One reader and one writer
// may run concurrently. Close unblocks both and reaps only the link helper.
type Link interface {
	Send(context.Context, *wire.Frame) error
	Receive(context.Context) (*wire.Frame, error)
	Close() error
}

// WorkerAuthority independently verifies this worker, its existing grant
// and permissible operation. A matching frame alone grants no rights.
type WorkerAuthority interface {
	Identify(context.Context) (WorkerIdentity, error)
	Authorize(context.Context, *wire.Frame) (Policy, error)
}

// WorkerConfig belongs to a destination process independent of any stdio client.
type WorkerConfig struct {
	Spot *SpotBinding
	Hooks
	PrivateRoot string
	Authority   WorkerAuthority
	State       State[Ownership]
	Busy        Busy
	Installer   Installer
	Tools       Tools
	Runtime     Runtime
	Egress      Egress
	// Proof is optional and supplied only by the trusted installation. Without
	// it, or when it cannot prove an attempt, the destination offers no
	// activity exclusion and startup proceeds unchanged.
	Proof ProofIntent
}

// Ownership lives outside the transient root. Owner and BusyID name durable
// local resources, never client-supplied deletion targets.
type Ownership struct {
	Plan                           Plan
	Owner, Root, SpoolRoot, BusyID string
	Status                         *wire.Status
	Scope                          Scope
	Receipt                        *wire.Receipt
	Collection                     *wire.CollectionAck
	Cleanup                        *wire.CleanupReceipt
}

// Busy protects the destination continuously through staging, work and collection.
type Busy interface {
	Acquire(context.Context, *wire.Fence, string) error // acquire or verify the same persistent marker
	Release(context.Context, *wire.Fence, string) error
}

// Stdio owns a session, not the supervisor lifetime. Handle may stream
// replies. Disconnect ends the subscription, not an accepted attempt.
type Stdio interface {
	Serve(context.Context, io.Reader, io.Writer) error
}

// Supervisor serializes effects by fence and recovers ownership before accepting work.
type Supervisor interface {
	Handle(context.Context, *wire.Frame, func(*wire.Frame) error) error
	Recover(context.Context) error
}

// WorkerIdentity is sampled afresh during preflight, not from the request.
type WorkerIdentity struct {
	Observation    fleet.Observation
	Helper, Runner *fleetv1.FleetComponent
	AsOf           time.Time
}
