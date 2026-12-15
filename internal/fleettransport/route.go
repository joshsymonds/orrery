package fleettransport

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"io"
	"os"
	"os/exec"
	"slices"
	"sync"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
)

// ErrLinkLost conveys no information about the worker, command or cleanup.
var ErrLinkLost = errors.New("private attempt link lost")

var errRoute = errors.New("private worker route unavailable")

type workerRoutes struct{ config LinkConfig }

// CheckedRoutes wraps a session opener with the same authority checks before
// and after the handshake. A failed recheck never exposes the live session.
type CheckedRoutes[L Link] struct {
	workerRoutes
	Owner OwnerHandoff
	open  func(context.Context, Access, OwnerConnection, OwnerHandoff) (L, error)
}

var _ Linker = CheckedRoutes[Link]{}

// NewLinker uses only the exact endpoint returned by the private authority.
func NewLinker(config LinkConfig) CheckedRoutes[Link] {
	r := workerRoutes{config}
	return CheckedRoutes[Link]{
		workerRoutes: r,
		open: func(ctx context.Context, access Access, binding OwnerConnection, owner OwnerHandoff) (Link, error) {
			link, err := r.start(ctx, binding, owner)
			if err != nil {
				return nil, err
			}
			if err = link.identify(ctx, access); err != nil {
				return nil, errors.Join(err, link.Close())
			}
			return link, nil
		},
	}
}

// Connect performs no command or staging operation.
func (r CheckedRoutes[L]) Connect(ctx context.Context, grant Grant, route fleet.Route, plan Plan) (L, error) {
	var none L
	fence := plan.Fence
	if !completeFence(fence) || !matchesPlan(grant, plan) {
		return none, errRoute
	}
	access, err := r.current(ctx, grant, route, fence)
	if err != nil {
		return none, err
	}
	access.Endpoint.Helper = proto.CloneOf(access.Endpoint.Helper)
	access.Policy.Tool.Runner = proto.CloneOf(access.Policy.Tool.Runner)
	// Intent already exists. Never release ownership on an ambiguous dial.
	if err = r.config.Bootstrap.Ensure(ctx, fence, access.Endpoint); err != nil {
		return none, errRoute
	}
	link, err := r.open(ctx, access, OwnerConnection{access.Endpoint, fence, grant}, r.Owner)
	if err != nil {
		return none, err
	}
	// Bootstrap and identification may have outlived the observation.
	now, err := r.current(ctx, grant, route, fence)
	if err != nil || !sameEndpoint(access.Endpoint, now.Endpoint) ||
		!proto.Equal(access.Policy.Tool.Runner, now.Policy.Tool.Runner) {
		return none, errors.Join(errRoute, link.Close())
	}
	return link, nil
}

func matchesPlan(grant Grant, p Plan) bool {
	m := p.Manifest
	digest, err := ManifestSHA256(m)
	return err == nil && digest == p.Fence.ManifestSha256 && m != nil &&
		proto.Equal(m.Origin, grant.Request.GetOrigin()) && m.OriginOnly == grant.Request.GetOriginOnly() &&
		proto.Equal(m.Pins, grant.Request.GetPins()) && (len(m.SiteInputIds) == 0 || m.OriginOnly)
}

func (r workerRoutes) Cleanup(ctx context.Context, grant Grant, route fleet.Route, fence *wire.Fence) error {
	access, err := r.current(ctx, grant, route, fence)
	if err != nil {
		return err
	}
	if err = r.config.Bootstrap.Cleanup(ctx, fence, access.Endpoint); err != nil {
		return errRoute
	}
	return nil
}

func (r workerRoutes) current(ctx context.Context, grant Grant, route fleet.Route, fence *wire.Fence) (Access, error) {
	if ctx.Err() != nil || r.config.Authority == nil || r.config.Clock == nil || r.config.Bootstrap == nil ||
		!completeFence(fence) || !matchesGrant(grant, fence) {
		return Access{}, errRoute
	}
	access, err := r.config.Authority.Current(ctx, grant, route)
	if err != nil || !boundWorker(access, grant, route, fence) || !configured(access) ||
		!freshRoute(access, r.config.Clock.Now()) {
		return Access{}, errRoute
	}
	return access, nil
}

func matchesGrant(grant Grant, fence *wire.Fence) bool {
	attempt := grant.Attempt.GetAttempt()
	return grant.Request.GetRequestId() == fence.RequestId && grant.Attempt.GetRecordId() == fence.AttemptId &&
		grant.Board.GetRecordId() == fence.BoardId && grant.Board.GetBoard().GetGeneration() == fence.GetBoardGeneration() &&
		grant.Ruling.GetRecordId() == fence.RulingId && grant.Lease.GetRecordId() == fence.LeaseId &&
		attempt.GetLeaseId() == fence.LeaseId && attempt.GetGrantId() == fence.GrantId &&
		attempt.GetHolderId() == fence.HolderId && proto.Equal(attempt.GetMachine(), fence.Machine)
}

func boundWorker(access Access, grant Grant, route fleet.Route, fence *wire.Fence) bool {
	endpoint, candidate := access.Endpoint, access.Candidate
	return endpoint.Worker.Worker && !endpoint.Worker.Controller && endpoint.Worker.Name != "" &&
		endpoint.Worker.Name == endpoint.Observation.Host &&
		proto.Equal(endpoint.Worker.Machine, fence.Machine) &&
		proto.Equal(endpoint.Observation.Machine, fence.Machine) &&
		proto.Equal(candidate.Destination, fence.Machine) &&
		proto.Equal(endpoint.Reach.Destination, fence.Machine) &&
		validOrigin(candidate, endpoint, grant, route) &&
		validPins(access, grant) &&
		validTransport(endpoint)
}

// Cross-check the adapter's endpoint against private bindings, not just
// a profile route or an authenticated discovery with a familiar name.
func configured(access Access) bool {
	inv, endpoint := access.Candidate.Inventory, access.Endpoint
	origin := inv.Facts.Origin
	if origin.Host == "" || !slices.ContainsFunc(inv.Routes, func(binding fleet.Reach) bool {
		return binding.Route == endpoint.Reach.Route && proto.Equal(binding.Origin, endpoint.Reach.Origin) &&
			proto.Equal(binding.Destination, endpoint.Reach.Destination)
	}) {
		return false
	}
	isOrigin := func(host fleet.Authority) bool { return host.OriginPC && host.LaunchedClass == "" }
	isWorker := func(host fleet.Authority) bool { return host.Worker && !host.Controller }
	return uniqueBinding(inv.Hosts, origin, isOrigin) && uniqueBinding(inv.Hosts, endpoint.Observation, isWorker)
}

func uniqueBinding(hosts []fleet.Authority, sample fleet.Observation, allowed func(fleet.Authority) bool) bool {
	found := false
	for _, host := range hosts {
		if host.Name != sample.Host && host.Machine.GetMachineId() != sample.Machine.GetMachineId() {
			continue
		}
		if found || host.Name != sample.Host || !proto.Equal(host.Machine, sample.Machine) || !allowed(host) {
			return false
		}
		found = true
	}
	return found
}

func validTransport(endpoint Endpoint) bool {
	if endpoint.Local {
		return endpoint.SSHHost == ""
	}
	return sshBinding.MatchString(endpoint.SSHHost)
}

func validOrigin(candidate fleet.Candidate, endpoint Endpoint, grant Grant, route fleet.Route) bool {
	origin := grant.Request.Origin
	return origin.GetMachineId() != "" && origin.GetIncarnation() != "" && proto.Equal(candidate.Origin, origin) &&
		proto.Equal(endpoint.Reach.Origin, origin) && route.Name != "" && route.Class != "" &&
		candidate.Route == route && endpoint.Reach.Route == route && slices.Contains(candidate.Profile.Routes, route) &&
		(candidate.Profile.Locality == fleet.LocalityPortable ||
			candidate.Profile.Locality == fleet.LocalityOrigin && grant.Request.OriginOnly) &&
		(!grant.Request.OriginOnly || proto.Equal(origin, candidate.Destination))
}

func validPins(access Access, grant Grant) bool {
	h, runner := access.Endpoint.Helper, access.Policy.Tool.Runner
	return h.GetVersion() != "" && validSHA256(h.GetSha256()) && runner.GetVersion() != "" &&
		validSHA256(runner.GetSha256()) && proto.Equal(runner, grant.Request.GetPins().GetRunner())
}

func freshRoute(access Access, now time.Time) bool {
	fresh := func(sample fleet.Freshness) bool {
		return sample.Authenticated && !sample.ObservedAt.IsZero() && !now.Before(sample.ObservedAt) &&
			now.Before(sample.ValidUntil)
	}
	origin := access.Candidate.Inventory.Facts.Origin
	return fresh(access.Endpoint.Observation.Freshness) && fresh(origin.Freshness) &&
		proto.Equal(origin.Machine, access.Candidate.Origin)
}

func sameEndpoint(access, b Endpoint) bool {
	return access.Local == b.Local && access.SSHHost == b.SSHHost && access.Worker.Name == b.Worker.Name &&
		proto.Equal(access.Helper, b.Helper)
}

type sessionLink struct {
	current   func(context.Context) bool
	cmd       *exec.Cmd
	in        io.WriteCloser
	out       io.ReadCloser
	fence     *wire.Fence
	closeOnce sync.Once
	closeErr  error
}

func (l *sessionLink) identify(ctx context.Context, access Access) error {
	challenge := make([]byte, sha256.Size)
	rand.Read(challenge)
	hello := &wire.Frame{
		Version:   ProtocolVersion,
		Operation: &wire.Frame_Hello{Hello: &wire.Hello{Challenge: challenge}},
	}
	if err := l.transfer(ctx, func() error { return WriteFrame(l.in, hello) }); err != nil {
		return err
	}
	frame, err := l.read(ctx)
	if err != nil {
		return err
	}
	ready := frame.GetReady()
	if !bytes.Equal(challenge, ready.GetChallenge()) || !proto.Equal(ready.Machine, l.fence.Machine) ||
		!proto.Equal(ready.Helper, access.Endpoint.Helper) || !proto.Equal(ready.Runner, access.Policy.Tool.Runner) {
		return errRoute
	}
	return nil
}

func (l *sessionLink) Send(ctx context.Context, frame *wire.Frame) error {
	if !proto.Equal(l.fence, frame.GetFence()) || !requestFrame(frame) {
		return errors.Join(ErrFrame, l.Close())
	}
	return l.transfer(ctx, func() error { return WriteFrame(l.in, frame) })
}

func requestFrame(frame *wire.Frame) bool {
	switch frame.Operation.(type) {
	case *wire.Frame_Prepare, *wire.Frame_Upload, *wire.Frame_Launch, *wire.Frame_Inspect, *wire.Frame_Resume,
		*wire.Frame_Cancel, *wire.Frame_Collect, *wire.Frame_Acknowledge, *wire.Frame_Cleanup:
		return true
	default:
		return false
	}
}

func (l *sessionLink) Receive(ctx context.Context) (*wire.Frame, error) {
	frame, err := l.read(ctx)
	if err != nil {
		return nil, err
	}
	if !proto.Equal(l.fence, frame.Fence) || requestFrame(frame) {
		return nil, errors.Join(ErrFrame, l.Close())
	}
	return frame, nil
}

func (l *sessionLink) read(ctx context.Context) (*wire.Frame, error) {
	var frame *wire.Frame
	err := l.transfer(ctx, func() error {
		var err error
		frame, err = ReadFrame(l.out)
		return err
	})
	return frame, err
}

func (l *sessionLink) transfer(ctx context.Context, op func() error) error {
	stop := context.AfterFunc(ctx, l.interrupt)
	defer stop()
	valid := func() bool { return ctx.Err() == nil && (l.current == nil || l.current(ctx)) }
	if !valid() || op() != nil || !valid() {
		return errors.Join(ErrLinkLost, ctx.Err(), l.Close())
	}
	return nil
}

func (l *sessionLink) interrupt() { l.closeOnce.Do(l.reap) }

func (l *sessionLink) Close() error {
	l.interrupt()
	return l.closeErr
}

func (l *sessionLink) reap() {
	if l.cmd == nil {
		l.closeErr = l.in.Close()
		return
	}
	// No exit code of ssh or the session process is a workload result.
	if errors.Join(l.in.Close(), l.out.Close()) != nil {
		l.closeErr = ErrLinkLost
	}
	if err := l.cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
		l.closeErr = ErrLinkLost
	}
	var exit *exec.ExitError
	if err := l.cmd.Wait(); err != nil && !errors.As(err, &exit) {
		l.closeErr = ErrLinkLost
	}
}
