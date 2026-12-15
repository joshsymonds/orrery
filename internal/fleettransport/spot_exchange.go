package fleettransport

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
)

// ServiceIdentity pins a fixed machine and protocol or an independently
// verified SSH principal and process. Revision rotates with deployment or authorization changes.
type ServiceIdentity struct {
	Principal, Process, Revision string
	Protocol                     string `json:"protocol,omitempty"`
}

// Fixed service roles include the compatible handshake version.
const (
	FixedOwner   = "orrery-owner/1"
	FixedJournal = "orrery-journal/1"
)

// Fixed identifies the service protocol on an authorized tailnet machine.
// Principal is its stable device ID. No process identity is inferred.
func (s ServiceIdentity) Fixed(protocol string) bool {
	return s.Principal != "" && s.Revision != "" && s.Process == "" &&
		s.Protocol == protocol && (protocol == FixedOwner || protocol == FixedJournal)
}

// Valid requires independent SSH pins and excludes fixed protocol identities.
func (s ServiceIdentity) Valid() bool {
	return s.Protocol == "" && s.Principal != "" && s.Process != "" && s.Revision != ""
}

// SpotBinding is private installation data. No field comes from journal traffic.
type SpotBinding struct {
	GrantSHA256        string            `json:"grantSha256,omitempty"`
	Seal               []byte            `json:"seal,omitempty"`
	Approval           string            `json:"approval,omitempty"`
	Fence              *wire.Fence       `json:"fence"`
	Verifier           ed25519.PublicKey `json:"verifier"`
	HostKey            string            `json:"hostKey"`
	Controller         fleet.Authority   `json:"controller"`
	Worker             fleet.Authority   `json:"worker"`
	ControlService     ServiceIdentity   `json:"controlService"`
	DestinationService ServiceIdentity   `json:"destinationService"`
	Origin             *fv.FleetMachine  `json:"origin"`
	Route              fleet.Route       `json:"route"`
	Host               string            `json:"host"`
}

func (b SpotBinding) snapshot() SpotBinding {
	b.Seal = append([]byte(nil), b.Seal...)
	b.Fence = proto.CloneOf(b.Fence)
	b.Verifier = append(ed25519.PublicKey(nil), b.Verifier...)
	b.Controller = b.Controller.Snapshot()
	b.Worker = b.Worker.Snapshot()
	b.Origin = proto.CloneOf(b.Origin)
	return b
}

func (b SpotBinding) agentlessWorker() bool {
	w := b.Worker
	return w.Worker && !w.Controller && !w.OriginPC && w.Name != "" &&
		w.LaunchedClass == b.Route.Class && w.Machine.GetMachineId() != b.Origin.GetMachineId() &&
		w.Machine.GetMachineId() != b.Controller.Machine.GetMachineId() &&
		w.Mapping != "" && w.BootID != "" && w.Machine.GetMachineId() != "" && w.Machine.GetIncarnation() != ""
}

func (b SpotBinding) valid() bool {
	return b.HostKey != "" && len(b.Verifier) == ed25519.PublicKeySize && completeFence(b.Fence) &&
		proto.Equal(b.Worker.Machine, b.Fence.Machine) && b.agentlessWorker() && validController(b.Controller) &&
		b.ControlService.Valid() && b.DestinationService.Valid() && sshBinding.MatchString(b.Host) &&
		b.Origin.GetMachineId() != "" && b.Origin.GetIncarnation() != "" && b.Route.Name != "" && b.Route.Class != ""
}

// SpotProof belongs to one independently authenticated connection. The
// installation closes Revoked on any change, even a transient loss of trust.
type SpotProof struct {
	Current func() (SpotBinding, bool)
	Revoked <-chan struct{}
}

func (p SpotProof) matches(want SpotBinding) bool {
	if p.Current == nil || p.Revoked == nil {
		return false
	}
	got, ok := p.Current()
	select {
	case <-p.Revoked:
		return false
	default:
		return ok && got.HostKey == want.HostKey && got.Verifier.Equal(want.Verifier) &&
			proto.Equal(got.Fence, want.Fence) &&
			got.SameDeployment(want)
	}
}

// SpotSession transfers ownership of one connected, interruptible stdio pair.
type SpotSession struct {
	io.ReadWriteCloser
	Proof SpotProof
}

type spotStream struct {
	session        SpotSession
	live           SpotProof
	service        <-chan struct{}
	binding        SpotBinding
	controllerSide bool
	done           chan struct{}
	once           sync.Once
	err            error
}

func newSpotStream(
	service <-chan struct{},
	binding SpotBinding,
	session SpotSession,
	live SpotProof,
	controllerSide bool,
) *spotStream {
	stream := &spotStream{
		session:        session,
		service:        service,
		live:           live,
		binding:        binding,
		controllerSide: controllerSide,
		done:           make(chan struct{}),
	}
	go func() {
		select {
		case <-stream.done:
			return
		case <-service:
		case <-live.Revoked:
		case <-session.Proof.Revoked:
		}
		stream.interrupt()
	}()
	return stream
}

func (s *spotStream) interrupt() {
	s.once.Do(func() { close(s.done); s.err = s.session.Close() })
}

func (s *spotStream) Close() error {
	s.interrupt()
	return s.err
}

func (s *spotStream) Peer() (fleet.Authority, bool) {
	select {
	case <-s.service:
		return fleet.Authority{}, false
	case <-s.done:
		return fleet.Authority{}, false
	default:
	}
	if !s.session.Proof.matches(s.binding) || (!s.controllerSide && !s.live.matches(s.binding)) {
		s.interrupt()
		return fleet.Authority{}, false
	}
	if s.controllerSide {
		return s.binding.Worker.Snapshot(), true
	}
	return s.binding.Controller.Snapshot(), true
}

func (s *spotStream) Read(data []byte) (int, error) {
	if _, ok := s.Peer(); !ok {
		return 0, errWorkerAuthority
	}
	n, err := s.session.Read(data)
	if _, ok := s.Peer(); !ok || err != nil {
		return 0, errWorkerAuthority
	}
	return n, nil
}

func (s *spotStream) Write(data []byte) (int, error) {
	if _, ok := s.Peer(); !ok {
		return 0, errWorkerAuthority
	}
	n, err := s.session.Write(data)
	if err != nil || n != len(data) {
		return n, errWorkerAuthority
	}
	// Keep SSH alive until the destination has consumed the whole reply.
	if s.controllerSide {
		var ack [1]byte
		if _, err = io.ReadFull(s.session, ack[:]); err != nil || ack[0] != 1 {
			return n, errWorkerAuthority
		}
	}
	if _, ok := s.Peer(); !ok {
		return n, errWorkerAuthority
	}
	return n, nil
}

// SpotSSH opens a dedicated origin-initiated session. Authenticate must
// verify this exact SSH connection independently of its argv and payload.
type SpotSSH struct {
	SpotPin      SSHResolver
	Executable   string
	Binding      SpotBinding
	Authenticate func(context.Context, *os.Process) (SpotProof, error)
}

const remoteOwnerRead = `cd / && exec "$HOME/.local/libexec/orrery-fleet-owner-read"`

type spotPipes struct {
	io.Reader
	io.Writer
	io.Closer
}

// Serve opens a fresh session after each successful read. A lost session
// returns control to the installation for reauthentication.
func (a SpotSSH) Serve(
	ctx context.Context,
	id ServiceIdentity,
	serve func(context.Context, EvidenceStream) error,
) error {
	b := a.Binding.snapshot()
	if !b.valid() || b.ControlService != id || a.Authenticate == nil || serve == nil {
		return errWorkerAuthority
	}
	for ctx.Err() == nil {
		if err := a.serveOne(ctx, b, remoteOwnerRead, serve); err != nil {
			return err
		}
	}
	return fmt.Errorf("serve owner reads: %w", ctx.Err())
}

func (a SpotSSH) serveOne(
	ctx context.Context,
	binding SpotBinding,
	command string,
	serve func(context.Context, EvidenceStream) error,
) error {
	if a.SpotPin == nil {
		return errWorkerAuthority
	}
	resolve := func(ctx context.Context, host string, worker fleet.Authority) (SSHKey, error) {
		pin, err := a.SpotPin(ctx, host, worker)
		if err != nil || pin.Key != binding.HostKey {
			return SSHKey{}, errWorkerAuthority
		}
		return pin, nil
	}
	routes := workerRoutes{config: LinkConfig{SSHExecutable: a.Executable, SpotPin: resolve}}
	cmd, err := routes.ssh(ctx, binding.Host, binding.Worker)
	if err != nil {
		return err
	}
	link, err := cmd.start(ctx, command, nil)
	if err != nil {
		return err
	}
	var process *os.Process
	if link.cmd != nil {
		process = link.cmd.Process
	} else {
		if cmd.request.Session != binding.SessionID() {
			return errors.Join(errWorkerAuthority, link.Close())
		}
		ctx = context.WithValue(ctx, authenticatedOrigin{}, binding.Snapshot())
	}
	proof, err := a.Authenticate(ctx, process)
	if err != nil || !proof.matches(binding) {
		return errors.Join(errWorkerAuthority, link.Close())
	}
	stream := newSpotStream(
		ctx.Done(),
		binding,
		SpotSession{spotPipes{link.out, link.in, link}, proof},
		SpotProof{},
		true,
	)
	err = serve(ctx, stream)
	return errors.Join(err, stream.Close())
}

// SpotDestination accepts only independently authenticated stdio handed
// off by the installed owner-read command on existing reach.
type SpotDestination struct {
	Released context.CancelFunc
	Handoff  func(context.Context, bool, *os.File)
	Binding  SpotBinding
	Live     SpotProof
	Accept   func(context.Context) (SpotSession, error)
}

// SpotController is the destination's passive controller link.
type SpotController[S EvidenceStream] struct {
	stream      func(SpotSession) S
	destination SpotDestination
	done        <-chan struct{}
}

// Open binds the link to the destination service lifetime.
func (d SpotDestination) Open(ctx context.Context, id ServiceIdentity) (*SpotController[EvidenceStream], error) {
	d.Binding = d.Binding.snapshot()
	if !d.Binding.valid() || id != d.Binding.ControlService || d.Accept == nil || ctx.Err() != nil ||
		!d.Live.matches(d.Binding) {
		return nil, errWorkerAuthority
	}
	done := ctx.Done()
	return &SpotController[EvidenceStream]{
		destination: d,
		done:        done,
		stream: func(session SpotSession) EvidenceStream {
			return newSpotStream(done, d.Binding, session, d.Live, false)
		},
	}, nil
}

// Peer checks live service authentication without dialing.
func (l *SpotController[S]) Peer() (fleet.Authority, bool) {
	select {
	case <-l.done:
		return fleet.Authority{}, false
	default:
	}
	d := l.destination
	if !d.Live.matches(d.Binding) {
		return fleet.Authority{}, false
	}
	return d.Binding.Controller.Snapshot(), true
}

// Exchange takes ownership of one fresh, authenticated handoff.
func (l *SpotController[S]) Exchange(ctx context.Context) (S, error) {
	var zero S
	if _, ok := l.Peer(); !ok || ctx.Err() != nil {
		return zero, errWorkerAuthority
	}
	destination := l.destination
	wait, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		select {
		case <-l.done:
		case <-destination.Live.Revoked:
		case <-wait.Done():
			return
		}
		cancel()
	}()
	session, err := destination.Accept(wait)
	if session.ReadWriteCloser == nil {
		return zero, errWorkerAuthority
	}
	if _, ok := l.Peer(); err != nil || !ok || wait.Err() != nil || !session.Proof.matches(destination.Binding) {
		return zero, errors.Join(errWorkerAuthority, session.Close())
	}
	return l.stream(session), nil
}

// BindSpotGrant commits the complete journal grant, including the request and
// lease contents that cannot be inferred from the fence identifiers.
func BindSpotGrant(binding *SpotBinding, grant Grant) error {
	if binding.Fence == nil || !matchesGrant(grant, binding.Fence) {
		return errWorkerAuthority
	}
	var parts []byte
	for _, message := range []proto.Message{grant.Request, grant.Board, grant.Ruling, grant.Lease, grant.Attempt} {
		digest, err := messageDigest(message)
		if err != nil {
			return err
		}
		parts = append(parts, digest...)
	}
	digest := outputSHA(parts)
	if binding.Approval != "" && binding.GrantSHA256 != digest {
		return errWorkerAuthority
	}
	binding.GrantSHA256 = digest
	return nil
}

func (b SpotBinding) matches(in Intent) bool {
	return (b.Approval == "" || BindSpotGrant(&b, in.Grant) == nil) && proto.Equal(b.Fence, in.Plan.Fence) &&
		proto.Equal(b.Origin, in.Grant.Request.Origin) &&
		b.Route == in.Route &&
		proto.Equal(b.Worker.Machine, in.Plan.Fence.Machine)
}

func (s *spotStream) permits(endpoint Endpoint, in Intent) bool {
	return s == nil || s.controllerSide && s.binding.Host == endpoint.SSHHost && s.binding.matches(in)
}

// SpotSigner stays in the controller service. Only Binding crosses the
// authenticated origin connection during private owner bootstrap.
type SpotSigner struct {
	binding SpotBinding
	key     ed25519.PrivateKey
}

// NewSpotSigner creates a fresh controller session for one complete fence.
func NewSpotSigner(binding SpotBinding) (*SpotSigner, error) {
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	binding.Verifier = pub
	if err != nil || !binding.valid() {
		return nil, errWorkerAuthority
	}
	binding.Seal = nil
	if binding.Approval != "" {
		binding.Seal = ed25519.Sign(key, binding.approvalMessage())
	}
	return &SpotSigner{binding.snapshot(), key}, nil
}

func (b SpotBinding) approvalMessage() []byte {
	b.Seal = nil
	return []byte("orrery-spot-approval/1 " + b.SessionID())
}

// SignedApproval checks the controller commitment under the bootstrap verifier.
// Every live journal response additionally authenticates the entire session.
func (b SpotBinding) SignedApproval() bool {
	return b.valid() && b.Approval != "" && validSHA256(b.GrantSHA256) &&
		ed25519.Verify(b.Verifier, b.approvalMessage(), b.Seal)
}

// Binding returns only the public bootstrap data.
func (s *SpotSigner) Binding() SpotBinding { return s.binding.snapshot() }

// ServeOwnerRead signs only a journal read authorized for the bootstrapped
// connection, never arbitrary data supplied by an origin.
func (s *SpotSigner) ServeOwnerRead(ctx context.Context, controller *JournalController, stream EvidenceStream) error {
	spot, ok := stream.(*spotStream)
	if !ok || !spot.controllerSide || !spot.session.Proof.matches(s.binding) {
		if stream == nil {
			return errWorkerAuthority
		}
		return errors.Join(errWorkerAuthority, stream.Close())
	}
	return controller.serveOwnerRead(ctx, stream, s)
}

func (b SpotBinding) transcript(reply evidenceReply) ([]byte, error) {
	reply.Signature = nil
	data, err := json.Marshal([]any{"orrery-spot-read-v1", b, reply})
	if err != nil {
		return nil, errWorkerAuthority
	}
	return data, nil
}

func (b SpotBinding) verifies(reply evidenceReply) bool {
	data, err := b.transcript(reply)
	return err == nil && ed25519.Verify(b.Verifier, data, reply.Signature)
}

// Snapshot freezes the private binding before handing it to another service.
func (b SpotBinding) Snapshot() SpotBinding { return b.snapshot() }

// Valid includes the session verifier and complete journal fence.
func (b SpotBinding) Valid() bool { return b.valid() }

// SameDeployment compares the independent service and route pins. The
// controller supplies the ephemeral verifier separately during bootstrap.
func (b SpotBinding) SameDeployment(peer SpotBinding) bool {
	return b.GrantSHA256 == peer.GrantSHA256 && b.Approval == peer.Approval &&
		b.ControlService == peer.ControlService &&
		b.DestinationService == peer.DestinationService && sameOwner(b.Controller, peer.Controller) &&
		sameOwner(b.Worker, peer.Worker) && proto.Equal(b.Origin, peer.Origin) &&
		b.Route == peer.Route &&
		b.Host == peer.Host
}

// ServeSession is the controller end of an authenticated origin handoff.
// The service supplies a connection-specific proof independently of stdio.
func (s *SpotSigner) ServeSession(ctx context.Context, controller *JournalController, session SpotSession) error {
	if session.ReadWriteCloser == nil {
		return errWorkerAuthority
	}
	if !session.Proof.matches(s.binding) {
		return errors.Join(errWorkerAuthority, session.Close())
	}
	return s.ServeOwnerRead(ctx, controller, newSpotStream(ctx.Done(), s.binding, session, SpotProof{}, true))
}

// SessionID commits to all verification inputs, including the fresh public
// key. Owner control can thus distinguish a previous bootstrap on this host.
func (b SpotBinding) SessionID() string {
	data, err := json.Marshal([]any{"orrery-spot-session-v1", b})
	if err != nil || !b.valid() {
		return ""
	}
	return outputSHA(data)
}

// SpotBootstrap carries only the verifier and commitment to the authorized session.
type SpotBootstrap struct {
	Session  string            `json:"session"`
	Verifier ed25519.PublicKey `json:"verifier"`
}

const remoteSpotBootstrap = `cd / && exec "$HOME/.local/libexec/orrery-fleet-owner-bootstrap"`

// Bootstrap sends only public installation data. The private service
// acknowledges after independently checking its bootstrap and recovering.
func (a SpotSSH) Bootstrap(ctx context.Context) error {
	b := a.Binding.snapshot()
	if !b.valid() || a.Authenticate == nil {
		return errWorkerAuthority
	}
	return a.serveOne(ctx, b, remoteSpotBootstrap, func(_ context.Context, stream EvidenceStream) error {
		if json.NewEncoder(stream).Encode(SpotBootstrap{b.SessionID(), b.Verifier}) != nil {
			return errWorkerAuthority
		}
		return nil
	})
}

// RelaySpotRead joins one origin-initiated SSH read to one authenticated
// controller connection. Only the controller signs. The origin acknowledges
// the controller after the worker accepts the complete signed answer.
func RelaySpotRead(ctx context.Context, worker EvidenceStream, control SpotSession) (result error) {
	if control.ReadWriteCloser == nil {
		return errWorkerAuthority
	}
	spot, ok := worker.(*spotStream)
	if !ok || !spot.controllerSide || !control.Proof.matches(spot.binding) {
		return errors.Join(errWorkerAuthority, control.Close())
	}
	upstream := newSpotStream(ctx.Done(), spot.binding, control, spot.session.Proof, false)
	defer closeEvidence(ctx, upstream, &result)()
	defer closeEvidence(ctx, worker, &result)()
	var request evidenceRequest
	if json.NewDecoder(io.LimitReader(worker, MaxFrameBytes)).Decode(&request) != nil ||
		request.Request != spot.binding.Fence.RequestId || request.Attempt != spot.binding.Fence.AttemptId ||
		json.NewEncoder(upstream).Encode(request) != nil {
		return errWorkerAuthority
	}
	var reply evidenceReply
	if json.NewDecoder(upstream).Decode(&reply) != nil || !spot.binding.verifies(reply) ||
		json.NewEncoder(worker).Encode(reply) != nil {
		return errWorkerAuthority
	}
	if _, err := upstream.Write([]byte{1}); err != nil {
		return errWorkerAuthority
	}
	return nil
}

// Authorizes checks the complete public bootstrap fence before opening
// an export connection. The destination still reads its own signed evidence.
func (b SpotBinding) Authorizes(in Execution) bool {
	return b.SignedApproval() && BindSpotGrant(&b, in.Grant) == nil && b.Route == in.Route &&
		proto.Equal(b.Origin, in.Grant.Request.GetOrigin()) &&
		in.Binding.RequestID == b.Fence.RequestId
}

// InstallSpotRelease runs on the authenticated origin. The receiver has a
// fixed file list and does not extract caller-selected names. A recovered
// owner excludes publication for its entire lifetime.
func (a SpotSSH) InstallSpotRelease(ctx context.Context, payload io.Reader, ready bool) (fleet.OwnerStatus, error) {
	var status fleet.OwnerStatus
	binding := a.Binding
	if a.SpotPin == nil || payload == nil || !binding.installable(ready) {
		return status, errWorkerAuthority
	}
	resolve := func(ctx context.Context, host string, worker fleet.Authority) (SSHKey, error) {
		pin, err := a.SpotPin(ctx, host, worker)
		if err != nil || pin.Key != binding.HostKey || pin.Session != binding.SessionID() {
			return SSHKey{}, errWorkerAuthority
		}
		return pin, nil
	}
	routes := workerRoutes{config: LinkConfig{SSHExecutable: a.Executable, SpotPin: resolve}}
	cmd, err := routes.ssh(ctx, binding.Host, binding.Worker)
	if err != nil {
		return status, err
	}
	command := remoteInstall
	if ready {
		command += " ready"
	}
	out, runErr := cmd.output(ctx, command, payload)
	if runErr != nil {
		return status, errWorkerAuthority
	}
	if _, err = resolve(ctx, binding.Host, binding.Worker); err != nil {
		return status, err
	}
	if ready {
		owner := SSHOwner{AuthenticatedPeer: func() (fleet.Authority, bool) { return binding.Worker, true }}
		return owner.response(binding.Worker, out)
	}
	if string(out) != "installed\n" {
		return status, errWorkerAuthority
	}
	return status, nil
}

func (b SpotBinding) installable(ready bool) bool {
	if ready {
		return b.agentlessWorker() && b.HostKey != "" && b.Fence == nil && len(b.Verifier) == 0
	}
	return b.valid()
}

// WriteSpotReadiness uses the same measured status envelope as owner control.
func WriteSpotReadiness(out io.Writer, status fleet.OwnerStatus) error {
	if !status.Recovered || json.NewEncoder(out).Encode(statusReply(status)) != nil {
		return errWorkerAuthority
	}
	return nil
}

const remoteInstall = `cd / && exec python3 -I -S -c '
import fcntl, hashlib, os, stat, sys, tempfile
from pathlib import Path
os.umask(0o077)
home = Path.home()
root = home / ".local/state/orrery/fleet-owner"
handlers = home / ".local/libexec"
for path in (root, root / "owner", handlers):
    path.mkdir(parents=True, exist_ok=True)
    st = path.lstat()
    if path.resolve() != path or not stat.S_ISDIR(st.st_mode) or st.st_uid != os.geteuid() or st.st_mode & (0o022 if path == handlers else 0o077):
        raise ValueError()
lock = os.open(root / "owner", os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW)
fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
stream = sys.stdin.buffer
def receive():
    size, digest = stream.readline().split()
    data = stream.read(int(size))
    if len(data) != int(size) or hashlib.sha256(data).hexdigest().encode() != digest:
        raise ValueError()
    return data
def publish(path, data, mode):
    with tempfile.NamedTemporaryFile(dir=path.parent, delete=False) as f:
        f.write(data)
        f.flush()
        os.fchmod(f.fileno(), mode)
        os.fsync(f.fileno())
    os.replace(f.name, path)
runtime = root / "runtime"
paths = ("bin/orrery-fleet-worker", "libexec/orrery/bwrap", "share/orrery/commit", "share/orrery/fleet-runtime")
if runtime.exists():
    for path in paths:
        file = runtime / path
        if file.resolve() != file or file.read_bytes() != receive():
            raise ValueError()
else:
    stage = Path(tempfile.mkdtemp(dir=root))
    for path in paths:
        (stage / path).parent.mkdir(parents=True, exist_ok=True)
        publish(stage / path, receive(), 0o400 if path.startswith("share") else 0o500)
    for directory, _, _ in os.walk(stage, topdown=False):
        os.chmod(directory, 0o500)
    os.rename(stage, runtime)
image = receive()
bootstrap = handlers / "orrery-fleet-owner-bootstrap"
reader = handlers / "orrery-fleet-owner-read"
if not bootstrap.exists():
    publish(bootstrap, image, 0o500)
if bootstrap.resolve() != bootstrap or bootstrap.read_bytes() != image:
    raise ValueError()
if not reader.exists():
    os.link(bootstrap, reader)
if reader.resolve() != reader or not reader.samefile(bootstrap):
    raise ValueError()
record = receive()
if stream.read(1):
    raise ValueError()
publish(root / "installation", record, 0o600)
if len(sys.argv) == 2:
    os.execv(bootstrap, [bootstrap, "ready"])
print("installed")
'`

// SendSpotExport opens only the export handler for this bootstrap session.
// The archive protocol carries its own receipt, unlike individual signed reads.
func (a SpotSSH) SendSpotExport(ctx context.Context, send func(io.ReadWriter) error) error {
	binding := a.Binding.snapshot()
	if !binding.valid() || send == nil || a.Authenticate == nil {
		return errWorkerAuthority
	}
	return a.serveOne(
		ctx,
		binding,
		remoteSpotBootstrap+" export",
		func(_ context.Context, stream EvidenceStream) error {
			s, ok := stream.(*spotStream)
			if !ok {
				return errWorkerAuthority
			}
			writer := spotExport{s}
			if _, err := io.WriteString(writer, binding.SessionID()); err != nil {
				return errWorkerAuthority
			}
			return send(writer)
		},
	)
}

type spotExport struct{ *spotStream }

func (s spotExport) Write(data []byte) (int, error) {
	if _, ok := s.Peer(); !ok {
		return 0, errWorkerAuthority
	}
	n, err := s.session.Write(data)
	if err != nil || n != len(data) {
		return n, errWorkerAuthority
	}
	return n, nil
}

type authenticatedOrigin struct{}

// OriginSession is available only after the authenticated origin confirms
// the pinned SSH handshake on this exact stream.
func OriginSession(ctx context.Context) (SpotBinding, bool) {
	b, ok := ctx.Value(authenticatedOrigin{}).(SpotBinding)
	return b, ok && b.SignedApproval()
}

// SpotIntent reopens a private attempt selected from the live lease. Its
// manifest fence is unknown until the executor has saved the first plan.
func SpotIntent(ctx context.Context, root string, owner fleet.AttemptFence) (Intent, error) {
	if ctx.Err() != nil || owner.RequestID == "" || owner.AttemptID == "" || privateDirectory(root, false) != nil {
		return Intent{}, errWorkerAuthority
	}
	key := Key{RequestID: owner.RequestID, AttemptID: owner.AttemptID}
	in, rev, err := (intentFiles{root}).Load(ctx, key)
	if errors.Is(err, os.ErrNotExist) {
		return Intent{}, os.ErrNotExist
	}
	if err != nil || rev == 0 || !validIntentKey(key, in) || !proto.Equal(in.Plan.Fence.Machine, owner.Machine) ||
		in.Plan.Fence.LeaseId != owner.LeaseID || !MatchesGrant(in.Plan.Fence, in.Grant) {
		return Intent{}, errWorkerAuthority
	}
	return in, nil
}
