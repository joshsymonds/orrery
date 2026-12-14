package fleettransport

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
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
	Controller, Worker                 fleet.Authority
	ControlService, DestinationService ServiceIdentity
	Origin                             *fv.FleetMachine
	Route                              fleet.Route
	Host                               string
}

func (b SpotBinding) snapshot() SpotBinding {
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
	return b.agentlessWorker() && validController(b.Controller) &&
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
		return ok && got.ControlService == want.ControlService && got.DestinationService == want.DestinationService &&
			sameOwner(got.Controller, want.Controller) && sameOwner(got.Worker, want.Worker) &&
			proto.Equal(got.Origin, want.Origin) && got.Route == want.Route && got.Host == want.Host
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
		if err := a.serveOne(ctx, b, serve); err != nil {
			return err
		}
	}
	return fmt.Errorf("serve owner reads: %w", ctx.Err())
}

func (a SpotSSH) serveOne(
	ctx context.Context,
	binding SpotBinding,
	serve func(context.Context, EvidenceStream) error,
) error {
	routes := workerRoutes{config: LinkConfig{SSHExecutable: a.Executable}}
	cmd, err := routes.ssh(ctx, binding.Host)
	if err != nil {
		return err
	}
	cmd.Args[len(cmd.Args)-1] = remoteOwnerRead
	link, err := openSession(cmd, nil)
	closeErr := cmd.ExtraFiles[0].Close()
	if err != nil {
		return errors.Join(err, closeErr)
	}
	if closeErr != nil {
		return errors.Join(closeErr, link.Close())
	}
	proof, err := a.Authenticate(ctx, cmd.Process)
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
	Binding SpotBinding
	Live    SpotProof
	Accept  func(context.Context) (SpotSession, error)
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

func (b SpotBinding) matches(in Intent) bool {
	return proto.Equal(b.Origin, in.Grant.Request.Origin) && b.Route == in.Route &&
		proto.Equal(b.Worker.Machine, in.Plan.Fence.Machine)
}

func (s *spotStream) permits(endpoint Endpoint, in Intent) bool {
	return s == nil || s.controllerSide && s.binding.Host == endpoint.SSHHost && s.binding.matches(in)
}
