package fleettransport

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"os"
	"slices"

	"golang.org/x/sys/unix"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/clock"
	"github.com/joshsymonds/orrery/internal/fleet"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
)

// OwnerConnection binds one verified session image to a destination-owned
// supervisor. Recheck the endpoint and exact current grant independently at
// the destination. Neither the image digest nor possession of fd 4 suffices.
type OwnerConnection struct {
	Endpoint Endpoint
	Fence    *wire.Fence
	Grant    Grant
}

// OwnerHandoff supplies only an already connected descriptor (caller closes)
// for the pinned helper on existing local or SSH reach. No listening address,
// project command or forwarded credentials. Disconnect detaches one subscriber.
type OwnerHandoff interface {
	ConnectOwner(context.Context, OwnerConnection) (*os.File, error)
}

// OwnerFactory runs at the destination only. Recover one NewWorker per
// protected root before handing out sessions. The owner, not the session,
// provides WorkerAuthority, scope and busy custody across reconnects.
type OwnerFactory func(context.Context, WorkerConfig) (OwnerHandoff, error)

// RecoverableController adds the private restart index, not a launch path.
type RecoverableController interface {
	Controller
	Pending(context.Context) ([]Key, error)
}

var _ RecoverableController = (*JournalController)(nil)

// DestinationAuthority is assembled by the trusted destination service. Lookup
// reads the independently authorized occurrence and transfer pin, NOT a Prepare
// message or the worker's own checkpoint. Site supplies local bindings (in
// particular runner, offline export, cache domain, devices and disclosure cap).
// Sample measures this installation, not what the caller expects to find.
type DestinationAuthority struct {
	// SpotHandoff accepts one private read or export subscription from the installed binary.
	SpotHandoff  func(context.Context, bool, *os.File)
	SpotReleased context.CancelFunc
	// Continuity captures the authenticated link for a single authorization.
	Continuity func() func() bool
	service    *OwnerService
	Evidence   EvidenceSource
	Clock      clock.Clock
	Journal    fleet.Journal
	Site       Authority
	Lookup     func(context.Context, Key) (Intent, error)
	Sample     func(context.Context) (WorkerIdentity, error)
}

// Identify obtains fresh, locally measured installation and machine pins.
func (a *DestinationAuthority) Identify(ctx context.Context) (WorkerIdentity, error) {
	if a == nil || a.Clock == nil || a.Site == nil || (a.Evidence == nil && (a.Journal == nil || a.Lookup == nil)) ||
		a.Sample == nil ||
		ctx.Err() != nil {
		return WorkerIdentity{}, errWorkerAuthority
	}
	id, err := a.Sample(ctx)
	if err != nil || id.Observation.Host == "" {
		return WorkerIdentity{}, errWorkerAuthority
	}
	id.AsOf = a.Clock.Now()
	return id, nil
}

// Authorize rechecks the current lease, local policy and exact transfer pin.
func (a *DestinationAuthority) Authorize(ctx context.Context, frame *wire.Frame) (Policy, error) {
	if checkFrame(frame) != nil || !workerRequest(frame) {
		return Policy{}, errWorkerAuthority
	}
	access, _, err := a.current(ctx, frame)
	return access.Policy, err
}

func (a *DestinationAuthority) readEvidence(ctx context.Context, fence *wire.Fence) (OwnerEvidence, error) {
	key := ownerKey(fence)
	var err error
	var evidence OwnerEvidence
	if a.Evidence != nil {
		evidence, err = a.Evidence(ctx, key)
	} else {
		evidence.Intent, err = a.Lookup(ctx, key)
	}
	intent := evidence.Intent
	if err != nil || !proto.Equal(intent.Plan.Fence, fence) || !linkedSourceGrant(intent.Grant) ||
		!supportedRequest(intent.Grant.Request) || !matchesGrant(intent.Grant, fence) {
		return OwnerEvidence{}, errWorkerAuthority
	}
	return evidence, nil
}

func (a *DestinationAuthority) current(ctx context.Context, frame *wire.Frame) (Access, Grant, error) {
	current := a.linkCheck()
	id, err := identifyWorker(ctx, a)
	if err != nil || !completeFence(frame.Fence) {
		return Access{}, Grant{}, errWorkerAuthority
	}
	key := ownerKey(frame.Fence)
	evidence, err := a.readEvidence(ctx, frame.Fence)
	if err != nil {
		return Access{}, Grant{}, err
	}
	intent := evidence.Intent
	access, err := a.Site.Current(ctx, intent.Grant, intent.Route)
	if err != nil || !a.localAdmitted(id, access, evidence) || !a.preinstallLive(access, current) {
		return Access{}, Grant{}, errWorkerAuthority
	}
	if current != nil {
		evidence, err = a.recheckEvidence(ctx, access, evidence, current)
		if err != nil {
			return Access{}, Grant{}, err
		}
	}
	session := exchange{
		key:      key,
		Intent:   intent,
		reviewed: access.Policy.Reviewed,
		JournalController: NewController(ControllerConfig{
			Journal: a.Journal, Hooks: Hooks{Clock: a.Clock}, Checker: fleet.Constraints{},
		}),
	}
	if !session.workerGrant(ctx, frame, access, evidence) || ctx.Err() != nil || current != nil && !current() {
		return Access{}, Grant{}, errWorkerAuthority
	}
	// Every gate above has passed for the rechecked evidence. Only then does the
	// policy carry the grant and approved revision it verified, for Install.
	if access.Policy.Reviewed != nil {
		access.Policy.reviewedInstall = verifiedInstallOf(evidence.Intent.Grant, evidence.ReviewedRevision)
	} else if access.Reviewed != nil {
		// Pre-install reviewed work: the Site's permission is what Install must reproduce.
		permission := *access.Reviewed
		access.Policy.ReviewedPermission = &permission
		access.Policy.reviewedInstall = verifiedInstallOf(evidence.Intent.Grant, evidence.ReviewedRevision)
	}
	return access, intent.Grant, nil
}

// localAdmitted checks the Site's current access against this worker, the fresh
// route and local policy, then against the evidence. Reviewed work is admitted
// on every frame, reattach included, only by localPolicy's reviewed gate, which
// needs the Site's approved binding and its exact permission to reproduce the
// transferred descriptor. A descriptor or permission alone is never admitted.
func (a *DestinationAuthority) localAdmitted(id WorkerIdentity, access Access, evidence OwnerEvidence) bool {
	intent := evidence.Intent
	if !localBinding(id, access, intent) || !freshRoute(access, a.Clock.Now()) || !localPolicy(intent, access) {
		return false
	}
	return a.matchesEvidence(access, evidence)
}

func (a *DestinationAuthority) linkCheck() func() bool {
	if a.Continuity == nil {
		return nil
	}
	return a.Continuity()
}

func (a *DestinationAuthority) matchesEvidence(access Access, evidence OwnerEvidence) bool {
	if !approvedPairMatches(evidence.Intent, access, evidence) {
		return false
	}
	if a.Evidence == nil {
		return true
	}
	intent := evidence.Intent
	digest, err := (OwnerConnection{access.Endpoint, intent.Plan.Fence, intent.Grant}).digest()
	return err == nil && digest == evidence.Binding &&
		(a.service == nil || a.service.matchesInstallation(access, intent.Grant))
}

// Local policy and measurement can block across a grant change. Use the
// final journal head only if it still describes the same operation.
func (a *DestinationAuthority) recheckEvidence(
	ctx context.Context, access Access, evidence OwnerEvidence, current func() bool,
) (OwnerEvidence, error) {
	intent := evidence.Intent
	latest, err := a.readEvidence(ctx, intent.Plan.Fence)
	if err != nil || latest.Binding != evidence.Binding || !sameDecision(intent, latest.Intent) ||
		!unchangedReviewedPair(evidence, latest) || !approvedPairMatches(latest.Intent, access, latest) {
		return OwnerEvidence{}, errWorkerAuthority
	}
	live, err := identifyWorker(ctx, a)
	if err != nil || !current() || !localBinding(live, access, intent) || !freshRoute(access, a.Clock.Now()) {
		return OwnerEvidence{}, errWorkerAuthority
	}
	return latest, nil
}

// A result can already be committed when its acknowledgement is lost.
// Custody of the exact lease still permits recovery, never another start.
func (x *exchange) workerGrant(ctx context.Context, frame *wire.Frame, access Access, evidence OwnerEvidence) bool {
	head, err := x.workerHistory(ctx, evidence)
	if err != nil || !head.owns(x.Grant) {
		return false
	}
	if x.Plan.Manifest.GetTool() == nil {
		// A cold intent permits only inspection for bootstrap protection.
		return frame.GetInspect() != nil && x.workerPins(ctx, evidence) && x.workerLaunch(head, access)
	}
	if !x.workerBoundPlan(access) {
		return false
	}
	if ack := frame.GetAcknowledge(); ack != nil {
		return x.workerDisposition(head, ack)
	}
	if frame.GetCancel() != nil {
		return x.CancelRequested || !head.active(x.Grant)
	}
	if frame.GetPrepare() == nil && frame.GetUpload() == nil && frame.GetLaunch() == nil {
		return true
	}
	return x.workerPins(ctx, evidence) && x.workerLaunch(head, access)
}
func (x *exchange) workerPins(ctx context.Context, evidence OwnerEvidence) bool {
	if x.cfg.Journal != nil {
		return x.pinned(ctx)
	}
	if len(evidence.Pins) == 0 || len(evidence.Pins) != len(x.Grant.Request.Keys) {
		return false
	}
	for _, pin := range evidence.Pins {
		if !proto.Equal(pin, x.Grant.Request.Pins) {
			return false
		}
	}
	return true
}

func (x *exchange) workerLaunch(head journalHead, access Access) bool {
	expires := x.Grant.Lease.GetLease().Expires
	return !x.CancelRequested && head.active(x.Grant) && x.eligible(access.Candidate) &&
		(expires == nil || expires.IsValid() && x.cfg.Clock.Now().Before(expires.AsTime()))
}

// Possession of a receipt digest is not permission to delete its spool.
func (x *exchange) workerDisposition(head journalHead, ack *wire.CollectionAck) bool {
	if ack.GetDiscard() != nil {
		return !head.active(x.Grant) && head.committed.Result == nil &&
			x.Report.Status.GetReceiptSha256() == ack.ReceiptSha256
	}
	return head.committed.Result != nil && ack.GetCommittedResultId() == head.committed.Result.RecordId &&
		x.Staged != nil && ack.ReceiptSha256 == x.Staged.ReceiptSHA256
}

func localBinding(id WorkerIdentity, access Access, intent Intent) bool {
	endpoint := access.Endpoint
	sample := id.Observation
	worker := endpoint.Worker
	return boundWorker(access, intent.Grant, intent.Route, intent.Plan.Fence) && configured(access) &&
		sample.Host == worker.Name && proto.Equal(sample.Machine, worker.Machine) &&
		sample.BootID == endpoint.Observation.BootID && sample.Mapping == endpoint.Observation.Mapping &&
		(worker.BootID == "" || sample.BootID == worker.BootID) &&
		(worker.Mapping == "" || sample.Mapping == worker.Mapping) &&
		proto.Equal(id.Helper, endpoint.Helper) && proto.Equal(id.Runner, access.Policy.Tool.Runner)
}

func localPolicy(in Intent, access Access) bool {
	if in.Plan.Manifest.GetTool() == nil {
		return localPreparationPolicy(in, access)
	}
	return localToolPolicy(in, access)
}

// localPreparationPolicy admits a preparation plan with no descriptor. Ordinary work carries no reviewed
// pair at all. Reviewed work is admitted only through admittedPreparation: the Site's exact permission, the
// approved binding for this grant and attempt, and the build input reproducing this preparation.
func localPreparationPolicy(in Intent, access Access) bool {
	manifest := in.Plan.Manifest
	if manifest.GetReviewed() != nil {
		return false
	}
	reviewed := access.Reviewed != nil || access.Policy.Reviewed != nil || access.Policy.ReviewedPermission != nil
	if reviewed && !admittedPreparation(in, access) {
		return false
	}
	plan, planErr := PreparationPlan(in.Grant, access.Policy.BuildInput)
	return planErr == nil && access.Endpoint.Worker.LaunchedClass == "" && access.Policy.AllowSource != nil &&
		proto.Equal(plan.Fence, in.Plan.Fence) && proto.Equal(plan.Manifest, manifest)
}

// localToolPolicy admits a tool plan whose manifest matches its source, tool and reviewed admission, and whose
// output rules hold.
func localToolPolicy(in Intent, access Access) bool {
	manifest := in.Plan.Manifest
	want, err := sourceManifest(Execution{Binding: in.Binding, Grant: in.Grant}, access)
	if err != nil || manifest == nil || !proto.Equal(want.Outputs, manifest.Outputs) ||
		!proto.Equal(want.Tool, manifest.Tool) || !slices.Equal(want.SiteInputIds, manifest.SiteInputIds) ||
		!matchingTool(access.Policy.Tool, manifest) || access.Policy.AllowSource == nil {
		return false
	}
	if !workerReviewed(in, access) {
		return false
	}
	_, err = outputRules(in.Plan, access.Policy)
	return err == nil
}

// Only a comparison digest and a fenced Inspect cross the private SSH
// bootstrap. The remote service reconstructs the records and endpoint itself.
func (c OwnerConnection) digest() (string, error) {
	endpoint, grant := c.Endpoint, c.Grant
	if !completeFence(c.Fence) || !boundEndpoint(endpoint, c.Fence) || !matchesGrant(grant, c.Fence) {
		return "", errWorkerAuthority
	}
	parts := []string{
		endpoint.Worker.Name,
		endpoint.SSHHost,
		endpoint.Reach.Route.Class,
		endpoint.Reach.Route.Name,
		endpoint.Worker.Mapping,
		endpoint.Worker.BootID,
	}
	for _, msg := range []proto.Message{c.Fence, endpoint.Helper, endpoint.Reach.Origin, grant.Request, grant.Board, grant.Ruling, grant.Lease, grant.Attempt} {
		digest, err := messageDigest(msg)
		if err != nil {
			return "", errWorkerAuthority
		}
		parts = append(parts, digest)
	}
	return outputSHA(fmt.Appendf(nil, "%q", parts)), nil
}

func boundEndpoint(e Endpoint, fence *wire.Fence) bool {
	return validTransport(e) && e.Worker.Worker && !e.Worker.Controller && e.Worker.Name == e.Observation.Host &&
		proto.Equal(e.Worker.Machine, fence.Machine) && proto.Equal(e.Observation.Machine, fence.Machine) &&
		proto.Equal(e.Reach.Destination, fence.Machine)
}

type destinationOwner struct {
	done   <-chan struct{}
	worker *Worker
	auth   *DestinationAuthority
}

// NewOwnerFactory binds the destination service to the private handoff port.
func NewOwnerFactory() OwnerFactory {
	return func(ctx context.Context, cfg WorkerConfig) (OwnerHandoff, error) {
		owner, err := newDestinationOwner(ctx, cfg)
		if err != nil {
			return nil, err
		}
		return owner, nil
	}
}

// Hold a separate lifetime lock: ownership CAS uses the
// root directory's lock itself. Recover before publishing any handoff. ctx is
// the service lifetime; closing it withdraws access, not a request to stop jobs.
func newDestinationOwner(ctx context.Context, cfg WorkerConfig) (*destinationOwner, error) {
	auth, ok := cfg.Authority.(*DestinationAuthority)
	if !ok || auth == nil || privateDirectory(cfg.PrivateRoot, false) != nil {
		return nil, errWorkerAuthority
	}
	root, err := outputRoot(cfg.PrivateRoot, false)
	if err != nil {
		return nil, errWorkerAuthority
	}
	defer root.Close()
	if !root.private() {
		return nil, errWorkerAuthority
	}
	lock, err := directoryAt(root.fd(), "owner", true)
	if err != nil {
		return nil, errResidue
	}
	if !lock.private() || unix.Flock(lock.fd(), unix.LOCK_EX|unix.LOCK_NB) != nil {
		return nil, errors.Join(errResidue, lock.Close())
	}
	if cfg.Spot != nil && !spotSettled(ctx, cfg.PrivateRoot, cfg.Spot.Fence) {
		return nil, errors.Join(errResidue, lock.Close())
	}
	cfg.Clock = auth.Clock
	worker, err := NewWorker(ctx, cfg)
	if err != nil {
		return nil, errors.Join(err, lock.Close())
	}
	owner := &destinationOwner{ctx.Done(), worker, auth}
	listener, err := privateListener(lock)
	if err != nil {
		return nil, errors.Join(err, lock.Close())
	}
	go owner.accept(ctx, listener, lock)
	return owner, nil
}

func ownerInspect(fence *wire.Fence) *wire.Frame {
	return &wire.Frame{Version: ProtocolVersion, Fence: fence, Operation: &wire.Frame_Inspect{Inspect: &wire.Inspect{}}}
}

func (o *destinationOwner) check(ctx context.Context, fence *wire.Fence, digest string, local bool) error {
	select {
	case <-o.done:
		return errWorkerAuthority
	default:
	}
	access, grant, err := o.auth.current(ctx, ownerInspect(fence))
	if err != nil || access.Endpoint.Local != local {
		return errWorkerAuthority
	}
	if service := o.auth.service; service != nil && !service.busy.bootstrapHeld(fence) {
		return errWorkerAuthority
	}
	want, err := (OwnerConnection{access.Endpoint, fence, grant}).digest()
	if err != nil || want != digest {
		return errWorkerAuthority
	}
	return nil
}

func (o *destinationOwner) ConnectOwner(ctx context.Context, binding OwnerConnection) (*os.File, error) {
	digest, err := binding.digest()
	if err != nil || !binding.Endpoint.Local || o.check(ctx, binding.Fence, digest, true) != nil {
		return nil, errWorkerAuthority
	}
	pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return nil, errRoute
	}
	owner := os.NewFile(uintptr(pair[0]), "owner")
	go o.serve(ctx, owner, proto.CloneOf(binding.Fence), digest, true)
	return os.NewFile(uintptr(pair[1]), "session"), nil
}

// A subscription can be waiting for progress with no pending read or write.
// Observe peer hangup independently so a quiet job doesn't retain subscribers.
func watchHangup(fd int32, cancel context.CancelFunc, done chan<- struct{}) {
	defer close(done)
	defer cancel()
	watch := []unix.PollFd{{Fd: fd, Events: unix.POLLRDHUP}}
	for {
		if _, err := unix.Poll(watch, -1); !errors.Is(err, unix.EINTR) {
			return
		}
	}
}

func (o *destinationOwner) serve(ctx context.Context, file *os.File, fence *wire.Fence, digest string, local bool) {
	defer file.Close()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	fd := int(file.Fd())
	if fd < 0 || fd > math.MaxInt32 {
		return
	}
	done, closed := make(chan struct{}), make(chan struct{})
	go watchHangup(int32(fd), cancel, done)
	go func() {
		defer close(closed)
		select {
		case <-o.done:
			cancel()
		case <-ctx.Done():
		}
		if unix.Shutdown(fd, unix.SHUT_RDWR) != nil {
			cancel()
		}
	}()
	// Join before close: even a late shutdown must not touch a reused fd.
	defer func() { cancel(); <-closed; <-done }()
	o.handshake(ctx, file, fence, digest, local)
}

// A control request ends here. Only a fenced Inspect can begin a work session.
func (o *destinationOwner) remoteSession(ctx context.Context, file *os.File) (*wire.Fence, string) {
	var prefix [4]byte
	if _, err := io.ReadFull(file, prefix[:]); err != nil {
		return nil, ""
	}
	if mode := string(prefix[:]); mode == "RDS1" || mode == "EXP1" {
		if o.auth.service != nil && o.auth.service.session != "" && o.auth.SpotHandoff != nil && sameHandler(file) {
			o.auth.SpotHandoff(ctx, mode == "EXP1", file)
		}
		return nil, ""
	}
	if string(prefix[:]) == ownerPrefix {
		if o.auth.service != nil {
			o.auth.service.control(ctx, file)
		}
		return nil, ""
	}
	request, err := ReadFrame(io.MultiReader(bytes.NewReader(prefix[:]), file))
	var pin [64]byte
	if err != nil || request.GetInspect() == nil {
		return nil, ""
	}
	if _, err = io.ReadFull(file, pin[:]); err != nil {
		return nil, ""
	}
	return request.Fence, string(pin[:])
}

func (o *destinationOwner) handshake(ctx context.Context, file *os.File, fence *wire.Fence, digest string, local bool) {
	if !local {
		fence, digest = o.remoteSession(ctx, file)
		if fence == nil {
			return
		}
	}
	hello, err := ReadFrame(file)
	if err != nil || hello.GetHello() == nil || o.check(ctx, fence, digest, local) != nil {
		return
	}
	id, err := identifyWorker(ctx, o.auth)
	if err != nil || !local && !verifiedSSHPeer(int(file.Fd()), id.Helper.Sha256) {
		return
	}
	ready := workerReady(id, hello.GetHello().Challenge)
	if WriteFrame(file, &wire.Frame{Version: ProtocolVersion, Operation: &wire.Frame_Ready{Ready: ready}}) != nil {
		return
	}
	s := NewStdio(o.auth, &subscription{Destination: o.worker.destination, changes: o.worker.changes})
	s.fence = fence
	if s.serveRequests(ctx, file, file, ready) != nil {
		return
	}
}

// The socket lives under the locked, mode-0700 owner directory, outside all
// mounts. /proc/self/fd pins the directory and avoids Unix path length limits.
func privateListener(lock outputDir) (*net.UnixListener, error) {
	path := fmt.Sprintf("/proc/self/fd/%d/session", lock.fd())
	if status, err := lock.stat("session"); err == nil {
		if status.Mode&unix.S_IFMT != unix.S_IFSOCK || unix.Unlinkat(lock.fd(), "session", 0) != nil {
			return nil, errResidue
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, errResidue
	}
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, errRoute
	}
	return listener, nil
}

func (o *destinationOwner) accept(ctx context.Context, listener *net.UnixListener, lock outputDir) {
	defer lock.Close()
	closed := make(chan error, 1)
	context.AfterFunc(ctx, func() { closed <- listener.Close() })
	for {
		conn, err := listener.AcceptUnix()
		if err != nil {
			break
		}
		file, err := conn.File()
		closeErr := conn.Close()
		if err != nil {
			continue
		}
		if closeErr != nil {
			if file.Close() != nil {
				break
			}
			continue
		}
		go o.serve(ctx, file, nil, "", false)
	}
	// Keep the lock through unlink, even on accept failure. A stale socket
	// after a close failure is reclaimed only by the next lock owner.
	if err := <-closed; err != nil {
		return
	}
}

func sameHandler(file *os.File) bool {
	peer, err := unix.GetsockoptUcred(int(file.Fd()), unix.SOL_SOCKET, unix.SO_PEERCRED)
	if err != nil || int(peer.Uid) != os.Geteuid() || peer.Pid <= 0 {
		return false
	}
	self, err := os.Stat("/proc/self/exe")
	other, peerErr := os.Stat(fmt.Sprintf("/proc/%d/exe", peer.Pid))
	return err == nil && peerErr == nil && os.SameFile(self, other)
}

// SO_PEERCRED names the bootstrap which execs the image in place. Verify
// *after* Hello so that it is the running sealed image, not Python, we hash.
func verifiedSSHPeer(fd int, digest string) bool {
	peer, err := unix.GetsockoptUcred(fd, unix.SOL_SOCKET, unix.SO_PEERCRED)
	if err != nil || int(peer.Uid) != os.Geteuid() || peer.Pid <= 0 {
		return false
	}
	image, err := os.Open(fmt.Sprintf("/proc/%d/exe", peer.Pid))
	if err != nil {
		return false
	}
	defer image.Close()
	seals, err := unix.FcntlInt(image.Fd(), unix.F_GET_SEALS, 0)
	const required = unix.F_SEAL_WRITE | unix.F_SEAL_GROW | unix.F_SEAL_SHRINK | unix.F_SEAL_SEAL
	if err != nil || seals&required != required {
		return false
	}
	hash := sha256.New()
	_, err = io.Copy(hash, image)
	return err == nil && hex.EncodeToString(hash.Sum(nil)) == digest
}

func (x *exchange) workerHistory(ctx context.Context, evidence OwnerEvidence) (journalHead, error) {
	var head journalHead
	var err error
	if x.cfg.Journal != nil {
		head, err = x.history(ctx)
	} else {
		h := evidence.History
		if h.ValidateLinks() != nil || !proto.Equal(h.Request, x.Grant.Request) {
			return journalHead{}, errWorkerAuthority
		}
		head, err = x.scan(h.Records)
	}
	return head, err
}

// SpotOutputs checks the exact output vector before provisioning, using the
// same path, alias and delivery checks as the collection spool.
func SpotOutputs(plan Plan, binding fleet.Binding, candidate fleet.Candidate) bool {
	expected := sourceOutputs(Execution{Binding: binding}, Access{Candidate: candidate})
	if !proto.Equal(plan.Manifest.GetOutputs(), expected) {
		return false
	}
	_, err := outputRules(plan, Policy{Outputs: candidate.Profile.Outputs})
	return err == nil
}
