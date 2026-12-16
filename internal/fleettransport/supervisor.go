package fleettransport

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"syscall"

	"golang.org/x/sys/unix"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/joshsymonds/orrery/internal/clock"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
	"github.com/joshsymonds/orrery/internal/holder"
)

// Destination holds the local ownership table shared by all sessions.
type Destination struct {
	WorkerConfig
	mu       sync.Mutex
	attempts map[Key]*ownedAttempt
}

// NewSupervisor constructs the destination owner, not a connection handler.
// The default journal and busy marker are local to this private root.
func NewSupervisor(cfg WorkerConfig) *Destination {
	if cfg.Clock == nil {
		cfg.Clock = clock.System{}
	}
	if cfg.State == nil {
		cfg.State = ownershipFiles{root: cfg.PrivateRoot}
	}
	if cfg.Busy == nil {
		cfg.Busy = &gateBusy{root: cfg.PrivateRoot}
	}
	return &Destination{WorkerConfig: cfg, attempts: make(map[Key]*ownedAttempt)}
}

// mu serializes admission, start, cancellation and disposal. Installation,
// provisioning, waiting, sealing and link I/O must not hold it. Only the
// supervisor goroutine owns those transitions; the directory lock fences late workers.
type ownedAttempt struct {
	*Destination
	key      Key
	mu       sync.Mutex
	owner    Ownership
	revision uint64
	lock     *os.File
	spool    Spool
	readers  int
	cancel   context.CancelFunc
	done     chan struct{} // closed after the last drive transition, including interrupted observation
	fault    error
}

func (s *Destination) attempt(key Key) *ownedAttempt {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.attempts[key] == nil {
		s.attempts[key] = &ownedAttempt{Destination: s, key: key}
	}
	return s.attempts[key]
}

func (s *Destination) prepareRoot() error {
	if !filepath.IsAbs(s.PrivateRoot) || filepath.Clean(s.PrivateRoot) != s.PrivateRoot || s.Authority == nil ||
		s.Runtime == nil ||
		s.Installer == nil ||
		s.Egress == nil ||
		s.Tools == nil {
		return errWorkerAuthority
	}
	if err := holder.PrepareDir(s.PrivateRoot); err != nil {
		return errResidue
	}
	return nil
}

func (s *Destination) authorize(ctx context.Context, request *wire.Frame, manifest *wire.Manifest) (Policy, error) {
	id, err := identifyWorker(ctx, s.Authority)
	if err != nil || !proto.Equal(request.Fence.Machine, id.Observation.Machine) {
		return Policy{}, errWorkerAuthority
	}
	if manifest != nil &&
		(!proto.Equal(manifest.GetPins().GetRunner(), id.Runner) || (manifest.OriginOnly || len(manifest.SiteInputIds) > 0) && !proto.Equal(manifest.Origin, request.Fence.Machine)) {
		return Policy{}, errWorkerAuthority
	}
	if expiry := manifest.GetLeaseExpires(); expiry != nil &&
		(request.GetPrepare() != nil || request.GetLaunch() != nil || request.GetUpload() != nil) &&
		(!expiry.IsValid() || !s.Clock.Now().Before(expiry.AsTime())) {
		return Policy{}, errWorkerAuthority
	}
	policy, err := s.Authority.Authorize(ctx, request)
	if err != nil {
		return Policy{}, errWorkerAuthority
	}
	return policy, nil
}

// Recover reattaches to durable attempts without repeating launch.
func (s *Destination) Recover(ctx context.Context) error {
	if err := s.prepareRoot(); err != nil {
		return err
	}
	keys, err := s.State.List(ctx)
	if err != nil {
		return errResidue
	}
	for _, key := range keys {
		a := s.attempt(key)
		a.mu.Lock()
		err = a.reopen(ctx)
		a.mu.Unlock()
		if err != nil {
			return errResidue
		}
	}
	return nil
}

// Handle validates and serializes one request independently of the reply link.
func (s *Destination) Handle(ctx context.Context, request *wire.Frame, send func(*wire.Frame) error) error {
	if err := checkFrame(request); err != nil {
		return err
	}
	if !workerRequest(request) || proto.Size(request) > MaxFrameBytes || send == nil {
		return ErrFrame
	}
	request = proto.CloneOf(request)
	reply := workerReply{fence: request.Fence, send: send}
	if _, err := s.authorize(ctx, request, request.GetPrepare()); err != nil {
		return reply.refuse(wire.Reason_REASON_AUTHORITY)
	}
	if err := s.prepareRoot(); err != nil {
		return reply.refuse(wire.Reason_REASON_UNRESOLVED)
	}
	// Custody requests hold this root's shared activity custody until their
	// reply is delivered, so no exclusion is decided between the check and the
	// delivery. Inspect and Cancel are never gated: an interrupt must stay possible.
	if custodyRequest(request) {
		release, err := shareActivity(s.PrivateRoot)
		if err != nil {
			return reply.refuse(wire.Reason_REASON_UNRESOLVED)
		}
		defer release()
	}
	attempt := s.attempt(ownerKey(request.Fence))
	attempt.mu.Lock()
	if err := attempt.reopen(ctx); err != nil || attempt.fault != nil {
		attempt.mu.Unlock()
		return reply.refuse(wire.Reason_REASON_UNRESOLVED)
	}
	if attempt.revision != 0 && !proto.Equal(request.Fence, attempt.owner.Plan.Fence) {
		attempt.mu.Unlock()
		return reply.refuse(wire.Reason_REASON_STALE)
	}
	if request.GetCollect() != nil || request.GetResume() != nil {
		return attempt.stream(ctx, request, reply)
	}
	err := attempt.apply(ctx, request)
	recorded := attempt.owner
	attempt.mu.Unlock()
	return reply.respond(request, recorded, err)
}

// inspectLoaded is the status read of a live follow. It is read-only: it never
// reopens, restores, reconciles, saves or takes custody, so an exclusion cannot be
// bypassed by a live follower. It checks the frame and authority once, then
// snapshots the loaded attempt under its lock and replies outside the lock. An
// attempt that is unloaded, faulted, stale, unknown or unverifiable is refused as
// unresolved or stale with no state transition.
func (s *Destination) inspectLoaded(ctx context.Context, request *wire.Frame, send func(*wire.Frame) error) error {
	if err := checkFrame(request); err != nil {
		return err
	}
	if request.GetInspect() == nil || send == nil {
		return ErrFrame
	}
	reply := workerReply{fence: request.Fence, send: send}
	if _, err := s.authorize(ctx, request, nil); err != nil {
		return reply.refuse(wire.Reason_REASON_AUTHORITY)
	}
	attempt := s.loaded(ownerKey(request.Fence))
	if attempt == nil {
		return reply.refuse(wire.Reason_REASON_UNRESOLVED)
	}
	recorded, refused := attempt.liveStatus(request.Fence)
	if refused != wire.Reason_REASON_UNSPECIFIED {
		return reply.refuse(refused)
	}
	return reply.inspect(recorded)
}

// liveStatus snapshots a loaded attempt's recorded ownership for a live status read.
// It takes the attempt's lock only to read: it refuses an unloaded, faulted or
// unknown attempt, a fence other than the loaded one, and an attempt whose lock
// no longer matches its directory, as an ordinary Inspect would. Nothing changes.
func (a *ownedAttempt) liveStatus(fence *wire.Fence) (Ownership, wire.Reason) {
	a.mu.Lock()
	defer a.mu.Unlock()
	switch {
	case a.revision == 0 || a.fault != nil:
		return Ownership{}, wire.Reason_REASON_UNRESOLVED
	case !proto.Equal(fence, a.owner.Plan.Fence):
		return Ownership{}, wire.Reason_REASON_STALE
	case a.owner.Status == nil || a.owner.Status.Phase == wire.Phase_PHASE_UNKNOWN:
		return Ownership{}, wire.Reason_REASON_UNRESOLVED
	case a.owner.Cleanup == nil && !a.matches():
		return Ownership{}, wire.Reason_REASON_UNRESOLVED
	}
	recorded := a.owner
	recorded.Status = proto.CloneOf(recorded.Status)
	return recorded, wire.Reason_REASON_UNSPECIFIED
}

// observe replays a running attempt's redacted output and pulses to one live
// follower. It is read-only: it takes no activity custody, prepares no root,
// loads and restores no state, and changes nothing, so an exclusion cannot turn
// it into an unresolved refusal. It reads only an attempt this destination has
// already loaded; an unloaded or missing attempt is refused, and reopening stays
// with the ordinary Resume and Inspect. Authority and the exact fence are checked
// as for any request. A completion that races the check defers the replay:
// nothing is sent and the cursor stays put, so the caller reads a fresh snapshot.
func (s *Destination) observe(
	ctx context.Context,
	fence *wire.Fence,
	cursor *wire.Cursor,
	reply workerReply,
) (bool, error) {
	request := &wire.Frame{Version: ProtocolVersion, Fence: fence, Operation: &wire.Frame_Resume{Resume: cursor}}
	if checkFrame(request) != nil || cursor.StdoutOffset < 0 || cursor.StderrOffset < 0 || cursor.DiagnosticOffset < 0 {
		return false, reply.refuse(wire.Reason_REASON_INTEGRITY)
	}
	if _, err := s.authorize(ctx, request, nil); err != nil {
		return false, reply.refuse(wire.Reason_REASON_AUTHORITY)
	}
	attempt := s.loaded(ownerKey(fence))
	if attempt == nil {
		return false, reply.refuse(wire.Reason_REASON_UNRESOLVED)
	}
	pin := attempt.pinRunning(fence)
	if pin.deferred {
		return true, nil
	}
	if pin.refuse != wire.Reason_REASON_UNSPECIFIED {
		return false, reply.refuse(pin.refuse)
	}
	defer pin.release()
	if err := pin.spool.Replay(ctx, cursor, replayObserver{workerReply: reply, cursor: cursor}); err != nil {
		return false, errResidue
	}
	return false, nil
}

// livePin is the outcome of pinning a running attempt for one live replay.
type livePin struct {
	spool    Spool
	release  func()
	deferred bool
	refuse   wire.Reason
}

// loaded returns the attempt this destination already holds for key, without
// creating one. Nil means nothing is loaded for it, so a live observation has
// nothing to read and must not load or restore it.
func (s *Destination) loaded(key Key) *ownedAttempt {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.attempts[key]
}

// pinRunning checks under the attempt's lock that this loaded attempt is still
// running, with no receipt, collection or cleanup, and pins its spool for one
// replay. It never reopens: a revision of zero means nothing was loaded, and is
// refused. The pin keeps cleanup from disposing the spool while the replay runs
// outside the lock, as it does for a Resume.
func (a *ownedAttempt) pinRunning(fence *wire.Fence) livePin {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.revision == 0 || a.fault != nil {
		return livePin{refuse: wire.Reason_REASON_UNRESOLVED}
	}
	if !proto.Equal(fence, a.owner.Plan.Fence) {
		return livePin{refuse: wire.Reason_REASON_STALE}
	}
	recorded := a.owner
	if recorded.Status == nil {
		return livePin{refuse: wire.Reason_REASON_UNRESOLVED}
	}
	if recorded.Status.Phase != wire.Phase_PHASE_RUNNING ||
		recorded.Receipt != nil || recorded.Collection != nil || recorded.Cleanup != nil {
		return livePin{deferred: true}
	}
	if a.spool == nil || !a.matches() {
		return livePin{refuse: wire.Reason_REASON_UNRESOLVED}
	}
	a.readers++
	return livePin{spool: a.spool, release: func() { a.mu.Lock(); a.readers--; a.mu.Unlock() }}
}

// replayObserver sends a live follower's progress and pulses. The cursor moves
// only over progress the follower has been sent, and never for an unknown channel.
type replayObserver struct {
	workerReply
	cursor *wire.Cursor
}

func (o replayObserver) Progress(ctx context.Context, fence *wire.Fence, p *wire.Progress) error {
	if p == nil {
		return ErrFrame
	}
	var offset *int64
	switch p.Channel {
	case wire.Channel_CHANNEL_STDOUT:
		offset = &o.cursor.StdoutOffset
	case wire.Channel_CHANNEL_STDERR:
		offset = &o.cursor.StderrOffset
	case wire.Channel_CHANNEL_DIAGNOSTIC:
		offset = &o.cursor.DiagnosticOffset
	default:
		return ErrFrame
	}
	if err := o.workerReply.Progress(ctx, fence, p); err != nil {
		return err
	}
	*offset = p.Offset + int64(len(p.Redacted))
	return nil
}

// custodyRequest reports whether request admits, stages, streams, acknowledges or
// disposes of an attempt, the effects an activity exclusion must refuse.
func custodyRequest(request *wire.Frame) bool {
	return request.GetPrepare() != nil || request.GetUpload() != nil || request.GetLaunch() != nil ||
		request.GetCollect() != nil || request.GetResume() != nil ||
		request.GetAcknowledge() != nil || request.GetCleanup() != nil
}

func (receipt workerReply) respond(request *wire.Frame, recorded Ownership, err error) error {
	switch {
	case errors.Is(err, errWorkerAuthority):
		return receipt.refuse(wire.Reason_REASON_AUTHORITY)
	case errors.Is(err, ErrFrame):
		return receipt.refuse(wire.Reason_REASON_INTEGRITY)
	case err != nil:
		return receipt.refuse(wire.Reason_REASON_UNRESOLVED)
	case request.GetUpload() != nil:
		return nil
	case request.GetAcknowledge() != nil:
		return receipt.collected(recorded.Collection)
	case request.GetCleanup() != nil:
		return receipt.cleaned(recorded.Cleanup)
	case recorded.Status == nil:
		return receipt.status(&wire.Status{Phase: wire.Phase_PHASE_NOT_STARTED})
	case request.GetInspect() != nil:
		return receipt.inspect(recorded)
	default:
		return receipt.status(recorded.Status)
	}
}

func (a *ownedAttempt) apply(ctx context.Context, request *wire.Frame) error {
	if a.revision == 0 {
		if request.GetInspect() != nil {
			return nil
		}
		if request.GetCancel() != nil || request.GetCleanup() != nil {
			return a.closeUnprepared(context.WithoutCancel(ctx), request)
		}
		if request.GetPrepare() == nil {
			return ErrFrame
		}
		return a.create(context.WithoutCancel(ctx), request)
	}
	if a.owner.Cleanup == nil && !a.matches() {
		return errResidue
	}
	policy, err := a.authorize(ctx, request, a.owner.Plan.Manifest)
	if err != nil {
		return err
	}
	return a.command(context.WithoutCancel(ctx), request, policy)
}

func (a *ownedAttempt) command(ctx context.Context, request *wire.Frame, policy Policy) error {
	switch {
	case request.GetPrepare() != nil:
		return nil
	case request.GetUpload() != nil:
		if a.owner.Status.Phase != wire.Phase_PHASE_STAGING {
			return ErrFrame
		}
		uploads, err := uploadsFor(a.owner)
		if err != nil {
			return err
		}
		return uploads.put(request.GetUpload())
	case request.GetLaunch() != nil:
		if a.owner.Status.Phase == wire.Phase_PHASE_STAGING {
			if err := a.phase(ctx, wire.Phase_PHASE_PROVISIONING); err != nil {
				return err
			}
			a.drive(ctx, a.workspace(policy), true)
		}
	case request.GetCancel() != nil:
		return a.stop(ctx, policy)
	case request.GetAcknowledge() != nil:
		return a.ack(ctx, request)
	case request.GetCleanup() != nil:
		return a.dispose(ctx)
	case request.GetInspect() != nil && a.owner.Status.Phase == wire.Phase_PHASE_UNKNOWN && a.done == nil:
		return a.reconcile(ctx, policy)
	}
	return nil
}

func (a *ownedAttempt) barrier(ctx context.Context, b Boundary) error {
	if a.Barrier != nil {
		return a.Barrier(ctx, a.key, b)
	}
	if ctx.Err() != nil {
		return errResidue
	}
	return nil
}

func (a *ownedAttempt) save(ctx context.Context, next Ownership) error {
	rev, err := a.State.Save(ctx, a.key, a.revision, next)
	if err != nil || rev <= a.revision {
		// Even a failed Save may have committed. Never write through an
		// ambiguous revision or repeat an effect after a lost response.
		a.fault = errResidue
		return errResidue
	}
	a.owner = next
	a.revision = rev
	return nil
}

func (a *ownedAttempt) next(phase wire.Phase) Ownership {
	recorded := a.owner
	recorded.Status = proto.CloneOf(recorded.Status)
	recorded.Status.Phase = phase
	return recorded
}
func (a *ownedAttempt) phase(ctx context.Context, phase wire.Phase) error {
	return a.save(ctx, a.next(phase))
}

func (a *ownedAttempt) dir() string { return filepath.Join(a.PrivateRoot, "attempt-"+a.owner.Owner) }

// Absence on Inspect is only a snapshot. Win the same revision-zero CAS as
// Prepare before attesting that no work exists or can start for this fence.
func (a *ownedAttempt) closeUnprepared(ctx context.Context, request *wire.Frame) error {
	if err := a.barrier(ctx, BeforeCleanup); err != nil {
		return err
	}
	recorded := Ownership{
		Plan:   Plan{Fence: request.Fence},
		Status: &wire.Status{Phase: wire.Phase_PHASE_CLEANED, CancelRequested: request.GetCancel() != nil},
	}
	recorded.Cleanup = a.cleanupReceipt(recorded)
	id, err := noWorkID(recorded)
	if err != nil {
		return err
	}
	recorded.Owner, recorded.Cleanup.CleanupId = id, id
	return a.save(ctx, recorded)
}

func (a *ownedAttempt) create(ctx context.Context, request *wire.Frame) error {
	var nonce [32]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return errResidue
	}
	token := fmt.Sprintf("%x", nonce)
	dir := filepath.Join(a.PrivateRoot, "attempt-"+token)
	recorded := Ownership{
		Owner:     token,
		Root:      filepath.Join(dir, "work"),
		SpoolRoot: filepath.Join(dir, "return"),
		Plan:      Plan{Fence: request.Fence, Manifest: request.GetPrepare()},
		Status:    &wire.Status{Phase: wire.Phase_PHASE_NOT_STARTED},
	}
	uploads, err := uploadsFor(recorded)
	if err != nil {
		return err
	}
	if opErr := a.save(ctx, recorded); opErr != nil {
		return opErr
	}
	if opErr := os.Mkdir(dir, 0o700); opErr != nil {
		return errResidue
	}
	if opErr := a.takeLock(); opErr != nil {
		return opErr
	}
	recorded.BusyID = directoryID(a.lock)
	if !validSHA256(recorded.BusyID) {
		return errResidue
	}
	if opErr := a.save(ctx, recorded); opErr != nil {
		return opErr
	}
	if opErr := a.stage(ctx, uploads); opErr != nil {
		return errors.Join(opErr, a.dispose(ctx))
	}
	return a.phase(ctx, wire.Phase_PHASE_STAGING)
}

func (a *ownedAttempt) stage(ctx context.Context, uploads uploadSet) error {
	recorded := a.owner
	if err := a.Busy.Acquire(ctx, recorded.Plan.Fence, recorded.BusyID); err != nil {
		return errResidue
	}
	if err := a.barrier(ctx, BeforeStage); err != nil || !a.matches() {
		return errResidue
	}
	for _, path := range []string{recorded.Root, recorded.SpoolRoot, uploads.root} {
		if err := os.Mkdir(path, 0o700); err != nil {
			return errResidue
		}
	}
	return nil
}

func directoryID(file *os.File) string {
	info, err := file.Stat()
	if err != nil {
		return ""
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return ""
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%s:%d:%d", file.Name(), stat.Dev, stat.Ino))))
}

func (a *ownedAttempt) takeLock() error {
	file, err := os.OpenFile(a.dir(), os.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
	if err != nil {
		return errResidue
	}
	if opErr := unix.Flock(
		int(file.Fd()),
		unix.LOCK_EX|unix.LOCK_NB,
	); opErr != nil ||
		(a.owner.BusyID != "" && directoryID(file) != a.owner.BusyID) {
		return errors.Join(errResidue, file.Close())
	}
	a.lock = file
	return nil
}

func (a *ownedAttempt) matches() bool {
	if a.lock == nil || a.fault != nil {
		return false
	}
	current, err := os.Lstat(a.dir())
	held, statErr := a.lock.Stat()
	return err == nil && statErr == nil && os.SameFile(current, held) && directoryID(a.lock) == a.owner.BusyID
}

func (a *ownedAttempt) reopen(ctx context.Context) error {
	if a.revision != 0 {
		return nil
	}
	recorded, revision, err := a.State.Load(ctx, a.key)
	if errors.Is(err, os.ErrNotExist) || err == nil && revision == 0 {
		return nil
	}
	if err != nil || !validSHA256(recorded.Owner) || recorded.Status == nil || ownerKey(recorded.Plan.Fence) != a.key {
		return errResidue
	}
	if recorded.Plan.Manifest == nil {
		if !validCheckpoint(recorded) {
			return errResidue
		}
		a.owner, a.revision = recorded, revision
		return nil
	}
	a.owner = recorded
	return a.restore(ctx, revision)
}

func (a *ownedAttempt) restore(ctx context.Context, revision uint64) error {
	recorded := a.owner
	if recorded.Root != filepath.Join(a.dir(), "work") || recorded.SpoolRoot != filepath.Join(a.dir(), "return") {
		return errResidue
	}
	prepare := &wire.Frame{
		Version:   ProtocolVersion,
		Fence:     recorded.Plan.Fence,
		Operation: &wire.Frame_Prepare{Prepare: recorded.Plan.Manifest},
	}
	if checkFrame(prepare) != nil || (recorded.Scope.ID != "" && !scopeBound(recorded.Scope, recorded.Plan.Fence)) {
		return errResidue
	}
	if !validCheckpoint(recorded) {
		return errResidue
	}
	if recorded.Cleanup != nil {
		a.revision = revision
		return nil
	}
	inspect := &wire.Frame{
		Version:   ProtocolVersion,
		Fence:     recorded.Plan.Fence,
		Operation: &wire.Frame_Inspect{Inspect: &wire.Inspect{}},
	}
	policy, err := a.authorize(ctx, inspect, recorded.Plan.Manifest)
	if err != nil {
		return err
	}
	return a.reattach(context.WithoutCancel(ctx), policy, revision)
}

func (a *ownedAttempt) reattach(ctx context.Context, policy Policy, revision uint64) error {
	recorded := a.owner
	if _, err := os.Lstat(
		a.dir(),
	); errors.Is(err, os.ErrNotExist) &&
		(recorded.Status.Phase == wire.Phase_PHASE_CLEANING || recorded.BusyID == "") {
		if !a.disposable() || !a.drained(ctx) {
			return errResidue
		}
		a.revision = revision
		return a.release(ctx)
	}
	if !validSHA256(recorded.BusyID) || a.takeLock() != nil {
		return errResidue
	}
	// Re-read after taking the lock: another owner could have advanced
	// between List, Load and our successful flock.
	_, current, err := a.State.Load(ctx, a.key)
	if err != nil || current != revision || a.Busy.Acquire(ctx, recorded.Plan.Fence, recorded.BusyID) != nil {
		return errors.Join(errResidue, a.lock.Close())
	}
	a.revision = revision
	return a.reconcile(ctx, policy)
}

// workspace carries the Authority's permission as an independent copy. The
// permission comes only from the policy, never from the manifest, and the
// installer and attestation still refuse anything that does not match.
func (a *ownedAttempt) workspace(policy Policy) Workspace {
	ws := Workspace{Plan: a.owner.Plan, Root: a.owner.Root, Policy: policy}
	if policy.ReviewedPermission != nil {
		permission := *policy.ReviewedPermission
		ws.Reviewed = &permission
	}
	return ws
}

func (a *ownedAttempt) reconcile(ctx context.Context, policy Policy) error {
	recorded := a.owner
	if recorded.Status.Phase == wire.Phase_PHASE_STAGING && !recorded.Status.CancelRequested {
		return nil
	}
	if recorded.Scope.ID == "" {
		return a.dispose(ctx)
	}
	obs, err := a.observe(ctx)
	if err != nil {
		return a.phase(ctx, wire.Phase_PHASE_UNKNOWN)
	}
	if obs.State == ScopeNotStarted && obs.Empty {
		return a.dispose(ctx)
	}
	if recorded.Collection != nil {
		return a.dispose(ctx)
	}
	return a.resumeScope(ctx, policy, obs)
}

func (a *ownedAttempt) resumeScope(ctx context.Context, policy Policy, obs Observation) error {
	recorded := a.owner
	// Every reconcile verifies the restart against the original approval, before
	// the receipt branches, even when a spool is already open. The drive uses the
	// rebuilt binding in both cases.
	ws, err := a.restartWorkspace(ctx, policy)
	if err != nil {
		return a.phase(ctx, wire.Phase_PHASE_UNKNOWN)
	}
	if a.spool == nil {
		a.spool, err = a.Egress.Open(ctx, ws, recorded.SpoolRoot)
		if err != nil {
			return a.phase(ctx, wire.Phase_PHASE_UNKNOWN)
		}
	}
	if recorded.Receipt != nil && obs.State == ScopeExited && obs.Empty {
		return a.phase(ctx, wire.Phase_PHASE_AWAITING_ACK)
	}
	if recorded.Receipt != nil {
		return a.phase(ctx, wire.Phase_PHASE_UNKNOWN)
	}
	if recorded.Status.CancelRequested && !obs.Empty && a.stopScope(ctx, policy) != nil {
		return a.phase(ctx, wire.Phase_PHASE_UNKNOWN)
	}
	if obs.State == ScopeLive {
		if phaseErr := a.phase(ctx, wire.Phase_PHASE_RUNNING); phaseErr != nil {
			return phaseErr
		}
	}
	a.drive(ctx, ws, false)
	return nil
}

func scopeBound(scope Scope, fence *wire.Fence) bool {
	return scope.ID != "" && scope.Incarnation != "" && proto.Equal(scope.Fence, fence)
}
func sameScope(first, second Scope) bool {
	return first.ID == second.ID && first.Incarnation == second.Incarnation && scopeBound(first, second.Fence)
}
func (a *ownedAttempt) observe(ctx context.Context) (Observation, error) {
	scope := a.owner.Scope
	obs, err := a.Runtime.Inspect(ctx, scope)
	if err != nil || !sameScope(obs.Scope, scope) || obs.State == ScopeUnknown ||
		!scopeBound(scope, a.owner.Plan.Fence) {
		return Observation{}, errResidue
	}
	return obs, nil
}

func (a *ownedAttempt) drive(ctx context.Context, ws Workspace, launch bool) {
	work, cancel := context.WithCancel(ctx)
	a.cancel = cancel
	a.done = make(chan struct{})
	go func() {
		defer cancel()
		err := a.run(work, ws, launch)
		a.mu.Lock()
		defer a.mu.Unlock()
		defer close(a.done)
		a.done = nil
		a.cancel = nil
		if err != nil && a.fault == nil && a.matches() {
			if failure := a.interrupted(ctx); failure != nil {
				a.fault = failure
			}
		}
	}()
}

func (a *ownedAttempt) interrupted(ctx context.Context) error {
	if a.owner.Scope.ID == "" {
		return a.dispose(ctx)
	}
	obs, err := a.observe(ctx)
	if err == nil && obs.Empty && obs.State == ScopeNotStarted {
		return a.dispose(ctx)
	}
	return a.phase(ctx, wire.Phase_PHASE_UNKNOWN)
}

type localBindings struct {
	Tree       string `json:"tree"`
	Home       string `json:"home"`
	Temp       string `json:"temp"`
	Reports    string `json:"reports"`
	TreeSHA256 string `json:"treeSha256"`
	// ReviewedDigest is the comparison digest of the approval a reviewed install
	// launched under. It is never authority: restart only compares against it.
	ReviewedDigest string `json:"reviewedDigest,omitempty"`
}

// readInstalled reads the private installed checkpoint beside the attempt's work
// root. It must name the installed tree exactly, or the checkpoint is residue.
func readInstalled(ws Workspace) (localBindings, error) {
	var saved localBindings
	data, err := os.ReadFile(filepath.Join(filepath.Dir(ws.Root), "installed"))
	if err != nil || json.Unmarshal(data, &saved) != nil ||
		saved.TreeSHA256 != ws.Plan.Manifest.InstalledTreeSha256 {
		return localBindings{}, errResidue
	}
	return saved, nil
}

func (a *ownedAttempt) run(ctx context.Context, ws Workspace, launch bool) error {
	if !launch {
		saved, err := readInstalled(ws)
		if err != nil {
			return err
		}
		return a.wait(context.WithoutCancel(ctx), restoredInstall(ws, saved))
	}
	a.mu.Lock()
	recorded := a.owner
	a.mu.Unlock()
	uploads, err := uploadsFor(recorded)
	if err != nil || uploads.verify(ctx) != nil {
		return ErrFrame
	}
	installed, err := a.Installer.Install(ctx, ws, uploads)
	if err != nil || installed.TreeSHA256 != ws.Plan.Manifest.InstalledTreeSha256 {
		return ErrFrame
	}
	if provisionErr := a.provision(ctx, installed); provisionErr != nil {
		return provisionErr
	}
	return a.wait(context.WithoutCancel(ctx), installed)
}

func (a *ownedAttempt) provision(ctx context.Context, installed Installed) error {
	if err := a.barrier(ctx, BeforeProvision); err != nil {
		return err
	}
	env, err := a.Tools.Resolve(ctx, installed)
	if err != nil || env.ClosureSHA256 != installed.Workspace.Plan.Manifest.Tool.GetClosureSha256() {
		return ErrFrame
	}
	if opErr := a.barrier(ctx, BeforeLaunch); opErr != nil {
		return opErr
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	recorded := a.owner
	if !a.matches() || recorded.Status.CancelRequested || ctx.Err() != nil {
		return errResidue
	}
	// Keep the local bindings for recovery, never policy, credentials or
	// provisioning environment. No launch can precede this durable checkpoint.
	digest, digestErr := installedEvidenceDigest(installed)
	if digestErr != nil {
		return errResidue
	}
	bindings := localBindings{
		Tree:           installed.Tree,
		Home:           installed.Home,
		Temp:           installed.Temp,
		Reports:        installed.Reports,
		TreeSHA256:     installed.TreeSHA256,
		ReviewedDigest: digest,
	}
	if opErr := publishPrivate(a.lock, filepath.Join(a.dir(), "installed"), bindings); opErr != nil {
		return opErr
	}
	a.spool, err = a.Egress.Open(ctx, installed.Workspace, recorded.SpoolRoot)
	if err != nil {
		return errResidue
	}
	return a.start(ctx, installed, env)
}

func (a *ownedAttempt) start(ctx context.Context, installed Installed, env Environment) error {
	recorded := a.owner
	var err error
	frame := &wire.Frame{
		Version:   ProtocolVersion,
		Fence:     recorded.Plan.Fence,
		Operation: &wire.Frame_Launch{Launch: &wire.Launch{}},
	}
	policy, err := a.authorize(ctx, frame, recorded.Plan.Manifest)
	if err != nil {
		return err
	}
	launch, err := a.admitLaunch(installed, policy)
	if err != nil {
		return err
	}
	recorded.Scope, err = a.Runtime.Reserve(ctx, recorded.Plan.Fence)
	if err != nil || !scopeBound(recorded.Scope, recorded.Plan.Fence) {
		return errResidue
	}
	if opErr := a.save(ctx, recorded); opErr != nil {
		return opErr
	}
	if opErr := launch(context.WithoutCancel(ctx), recorded.Scope, env); opErr != nil {
		obs, inspectErr := a.observe(ctx)
		if inspectErr != nil || obs.State == ScopeNotStarted {
			return errResidue
		}
	}
	return a.phase(ctx, wire.Phase_PHASE_RUNNING)
}

func (a *ownedAttempt) wait(ctx context.Context, installed Installed) error {
	a.mu.Lock()
	scope := a.owner.Scope
	spool := a.spool
	a.mu.Unlock()
	obs, err := a.Runtime.Wait(ctx, scope)
	if err != nil || !sameScope(obs.Scope, scope) || obs.State != ScopeExited || !obs.Empty {
		return errResidue
	}
	a.mu.Lock()
	if !a.matches() {
		a.mu.Unlock()
		return errResidue
	}
	err = a.phase(ctx, wire.Phase_PHASE_COLLECTING)
	a.mu.Unlock()
	if err != nil {
		return err
	}
	if opErr := a.barrier(ctx, BeforeCollect); opErr != nil {
		return opErr
	}
	a.mu.Lock()
	current := a.matches()
	a.mu.Unlock()
	if !current {
		return errResidue
	}
	receipt, err := spool.Finish(ctx, installed, obs)
	if err != nil || !boundReceipt(installed.Workspace.Plan, receipt) {
		return errResidue
	}
	digest, err := ReceiptSHA256(scope.Fence, receipt)
	if err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.matches() {
		return errResidue
	}
	recorded := a.next(wire.Phase_PHASE_AWAITING_ACK)
	recorded.Receipt = receipt
	recorded.Status.ReceiptSha256 = digest
	recorded.Status.Available = &wire.Cursor{
		StdoutOffset:     receipt.Stdout.GetSizeBytes(),
		StderrOffset:     receipt.Stderr.GetSizeBytes(),
		DiagnosticOffset: receipt.Diagnostic.GetSizeBytes(),
	}
	return a.save(ctx, recorded)
}

func boundReceipt(plan Plan, receipt *wire.Receipt) bool {
	request := plan.Fence
	result := receipt.GetResult()
	return result.GetAttemptId() == request.AttemptId && result.LeaseId == request.LeaseId &&
		proto.Equal(result.Machine, request.Machine) &&
		receipt.GetReadings().GetAttemptId() == request.AttemptId &&
		proto.Equal(receipt.Readings.Machine, request.Machine) &&
		receipt.InstalledTreeSha256 == plan.Manifest.InstalledTreeSha256 &&
		receipt.ClosureSha256 == plan.Manifest.Tool.GetClosureSha256() &&
		proto.Equal(receipt.Base, plan.Manifest.Comparison.GetBase())
}

// Only a current local policy intersected with the original output rules
// may request a dump. A raw Stop or a cancelled subscription never does so.
func (a *ownedAttempt) stopScope(ctx context.Context, policy Policy) error {
	scope := a.owner.Scope
	runtime, ok := a.Runtime.(*ScopeRuntime)
	if !ok {
		if err := a.Runtime.Stop(ctx, scope); err != nil {
			return errResidue
		}
		return nil
	}
	rules, err := outputRules(a.owner.Plan, policy)
	if err != nil {
		return errWorkerAuthority
	}
	spool := a.spool
	if wrapper, wrapped := spool.(notifyingSpool); wrapped {
		spool = wrapper.Spool
	}
	guard, ok := spool.(*guardedSpool)
	dump := ok && guard.armDump(rules)
	return runtime.stopOwned(ctx, scope, dump)
}

func (a *ownedAttempt) stop(ctx context.Context, policy Policy) error {
	recorded := a.owner
	if recorded.Cleanup != nil || recorded.Receipt != nil {
		return nil
	}
	if !recorded.Status.CancelRequested {
		recorded = a.next(recorded.Status.Phase)
		recorded.Status.CancelRequested = true
		if err := a.save(ctx, recorded); err != nil {
			return err
		}
	}
	if a.done == nil {
		// A lost Wait ended observation, not the scope. Reattach to drain
		// the matching process even when no other session is inspecting it.
		return a.reconcile(ctx, policy)
	}
	if recorded.Scope.ID == "" {
		a.cancel()
		return nil
	}
	obs, err := a.observe(ctx)
	if err != nil {
		return a.phase(ctx, wire.Phase_PHASE_UNKNOWN)
	}
	if !obs.Empty && a.stopScope(ctx, policy) != nil {
		return a.phase(ctx, wire.Phase_PHASE_UNKNOWN)
	}
	return nil
}

func (a *ownedAttempt) ack(ctx context.Context, frame *wire.Frame) error {
	ack := frame.GetAcknowledge()
	if !validDisposition(ack, a.owner) {
		return ErrFrame
	}
	if a.owner.Collection != nil {
		if !proto.Equal(ack, a.owner.Collection) {
			return ErrFrame
		}
		return nil
	}
	if a.owner.Status.Phase != wire.Phase_PHASE_AWAITING_ACK {
		return errResidue
	}
	if err := a.barrier(ctx, BeforeAck); err != nil {
		return err
	}
	if _, err := a.authorize(ctx, frame, a.owner.Plan.Manifest); err != nil {
		return err
	}
	if !a.matches() {
		return errResidue
	}
	recorded := a.next(wire.Phase_PHASE_COLLECTED)
	recorded.Collection = ack
	return a.save(ctx, recorded)
}

// A driver stops writing before publishing the sealed receipt. Only the
// durable collection disposition then authorizes removal of that return.
func (a *ownedAttempt) disposable() bool {
	if a.owner.Receipt != nil {
		return a.owner.Collection != nil
	}
	return a.done == nil
}

func (a *ownedAttempt) dispose(ctx context.Context) error {
	if a.owner.Cleanup != nil {
		return nil
	}
	if !a.matches() || a.readers != 0 || !a.disposable() {
		return errResidue
	}
	if err := a.barrier(ctx, BeforeCleanup); err != nil {
		return err
	}
	if !a.matches() || !a.drained(ctx) {
		return errResidue
	}
	if err := a.phase(ctx, wire.Phase_PHASE_CLEANING); err != nil {
		return err
	}
	if a.spool != nil {
		if err := a.spool.Close(); err != nil {
			return errResidue
		}
		a.spool = nil
	}
	if !a.matches() || os.RemoveAll(a.dir()) != nil {
		return errResidue
	}
	if err := a.lock.Close(); err != nil {
		return errResidue
	}
	a.lock = nil
	return a.release(ctx)
}

func (a *ownedAttempt) release(ctx context.Context) error {
	recorded := a.next(wire.Phase_PHASE_CLEANED)
	if _, err := os.Lstat(a.dir()); !errors.Is(err, os.ErrNotExist) {
		return errResidue
	}
	if recorded.BusyID != "" && a.Busy.Release(ctx, recorded.Plan.Fence, recorded.BusyID) != nil {
		return errResidue
	}
	recorded.Cleanup = a.cleanupReceipt(recorded)
	return a.save(ctx, recorded)
}

func (a *ownedAttempt) cleanupReceipt(recorded Ownership) *wire.CleanupReceipt {
	return &wire.CleanupReceipt{
		CleanupId:        recorded.Owner,
		Collection:       recorded.Collection,
		ScopeEmpty:       true,
		WorkspaceRemoved: true,
		SpoolRemoved:     true,
		BusyReleased:     true,
		Completed:        timestamppb.New(a.Clock.Now()),
	}
}

func (a *ownedAttempt) drained(ctx context.Context) bool {
	if a.owner.Scope.ID == "" {
		return true
	}
	obs, err := a.observe(ctx)
	if err != nil || !obs.Empty {
		return false
	}
	return obs.State == ScopeNotStarted && a.owner.Receipt == nil ||
		obs.State == ScopeExited && a.owner.Collection != nil
}
