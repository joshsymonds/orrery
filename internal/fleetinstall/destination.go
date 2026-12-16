package fleetinstall

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetinventory"
	"github.com/joshsymonds/orrery/internal/fleettransport"
)

// ControllerLink supplies already authenticated exchanges from the managed
// controller. Peer reports current authentication without dialing on a beat.
type ControllerLink interface {
	Peer() (fleet.Authority, bool)
	Exchange(context.Context) (fleettransport.EvidenceStream, error)
}

// WorkerInstallation belongs to the private service, never the project or node relay.
// Probe and Controller must be authenticated independently of any work session.
type WorkerInstallation struct {
	spot       *fleettransport.SpotBinding
	Root       string
	Controller ControllerLink
	Probe      fleetinventory.Connection
	Authority  fleettransport.DestinationAuthority
	Installed  func(context.Context) (fleet.Authority, fleet.ExecutionPins, error)
}

func (w WorkerInstallation) configured() bool {
	return !Missing(w.Authority.Clock) && !Missing(w.Authority.Site) && w.Authority.Sample != nil &&
		!Missing(w.Controller) && !Missing(w.Probe) && w.Installed != nil
}

// Pin freezes the local installation across authentication attempts.
func (w WorkerInstallation) Pin(ctx context.Context) (WorkerInstallation, error) {
	if !w.configured() {
		return WorkerInstallation{}, errors.New("missing private owner installation")
	}
	installed := w.Installed
	host, pins, err := installed(ctx)
	if err != nil {
		return WorkerInstallation{}, fmt.Errorf("pin installation: %w", err)
	}
	host = host.Snapshot()
	pins = snapshotPins(pins)
	w.Installed = func(ctx context.Context) (fleet.Authority, fleet.ExecutionPins, error) {
		current, live, readErr := installed(ctx)
		if readErr != nil || !fleetinventory.SameBinding(host, current) || !samePins(live, pins) {
			return fleet.Authority{}, fleet.ExecutionPins{}, errors.New("fixed installation changed")
		}
		return current, live, nil
	}
	return w, nil
}

func snapshotPins(p fleet.ExecutionPins) fleet.ExecutionPins {
	return fleet.ExecutionPins{Helper: proto.CloneOf(p.Helper), Runner: proto.CloneOf(p.Runner),
		Policy: proto.CloneOf(p.Policy), Capabilities: proto.CloneOf(p.Capabilities)}
}

func samePins(live, pins fleet.ExecutionPins) bool {
	return proto.Equal(live.Capabilities, pins.Capabilities) && proto.Equal(live.Policy, pins.Policy) &&
		proto.Equal(live.Helper, pins.Helper) && proto.Equal(live.Runner, pins.Runner)
}

// Recover starts one owner and publishes only after the local installation,
// authenticated channel and recovered worker all agree.
func (w WorkerInstallation) Recover(ctx context.Context) (Destination, error) {
	auth := w.Authority
	if !w.configured() {
		return Destination{}, errors.New("missing private owner installation")
	}
	controller, ok := w.Controller.Peer()
	if !ok || !controller.Controller || controller.Worker || !fleetinventory.Pinned(controller) {
		return Destination{}, errors.New("unavailable authenticated controller")
	}
	controller = controller.Snapshot()
	auth.Evidence = fleettransport.ControllerSource(controller, w.Controller.Exchange)
	if site, spot := auth.Site.(spotSite); spot {
		auth.Evidence = site.checkedEvidence(auth.Evidence)
	}
	host, pins, err := w.Installed(ctx)
	if err != nil {
		return Destination{}, errors.New("unavailable private owner installation")
	}
	host = host.Snapshot()
	pins = snapshotPins(pins)
	auth.Continuity = func() func() bool { return w.continuity(ctx, controller) }
	auth.Sample = func(call context.Context) (fleettransport.WorkerIdentity, error) {
		same := auth.Continuity()
		if !same() {
			return fleettransport.WorkerIdentity{}, errors.New("controller authentication lost")
		}
		id, measureErr := w.measure(call, host, pins)
		if measureErr != nil {
			return fleettransport.WorkerIdentity{}, measureErr
		}
		if !same() || call.Err() != nil {
			return fleettransport.WorkerIdentity{}, errors.New("controller authentication changed")
		}
		return id, nil
	}
	service, err := fleettransport.StartOwner(
		ctx,
		fleettransport.WorkerConfig{
			Spot:        w.spot,
			PrivateRoot: w.Root,
			Authority:   &auth,
			Proof:       w.activityProof(ctx, controller, host, auth),
		},
		host,
		pins,
	)
	if err != nil {
		return Destination{}, fmt.Errorf("recover owner: %w", err)
	}
	owner := &channel{service, binding{w.Probe, host}, auth.Continuity}
	return Destination{Authority: auth, Installed: w.Installed, Owner: owner}, nil
}

// activityProof is the exclusion proof for a spot-bound worker. It exists only
// for a spot site whose binding names this host, and it reads the checked
// evidence for the binding's exact fence only while the same controller holds
// and the host keeps its identity, both before and after the read. A proof that
// is incomplete or differs from the one already read for its key is refused.
// Fixed workers, ordinary sites and missing authority get no intent.
func (w WorkerInstallation) activityProof(
	ctx context.Context,
	controller, host fleet.Authority,
	auth fleettransport.DestinationAuthority,
) fleettransport.ProofIntent {
	_, spot := auth.Site.(spotSite)
	if !spot || w.spot == nil || w.spot.Fence == nil || auth.Evidence == nil ||
		!fleetinventory.SameBinding(host, w.spot.Worker) {
		return nil
	}
	evidence := w.boundEvidence(ctx, controller, host, auth.Evidence)
	return consistentProof(fleettransport.ProofFromEvidence(evidence))
}

// boundEvidence reads the checked evidence only for the binding's exact fence
// and key, and only while the same controller and host identity hold both
// before and after the read.
func (w WorkerInstallation) boundEvidence(
	ctx context.Context,
	controller, host fleet.Authority,
	evidence fleettransport.EvidenceSource,
) fleettransport.EvidenceSource {
	fence := w.spot.Fence
	same := w.continuity(ctx, controller)
	current := func(call context.Context) bool {
		now, _, err := w.Installed(call)
		return err == nil && same() && fleetinventory.SameBinding(host, now)
	}
	return func(call context.Context, key fleettransport.Key) (fleettransport.OwnerEvidence, error) {
		if !current(call) || key.RequestID != fence.GetRequestId() || key.AttemptID != fence.GetAttemptId() {
			return fleettransport.OwnerEvidence{}, fleettransport.ErrActivityRefused
		}
		read, err := evidence(call, key)
		if err != nil || !current(call) || !proto.Equal(read.Intent.Plan.Fence, fence) {
			return fleettransport.OwnerEvidence{}, fleettransport.ErrActivityRefused
		}
		return read, nil
	}
}

// consistentProof refuses a proof that differs from the one already read for
// the same attempt, so a changed approval never replaces an earlier reading.
func consistentProof(read fleettransport.ProofIntent) fleettransport.ProofIntent {
	var mu sync.Mutex
	seen := map[fleettransport.Key]fleettransport.ActivityProof{}
	return func(call context.Context, key fleettransport.Key) (fleettransport.ActivityProof, error) {
		proof, err := read(call, key)
		if err != nil {
			return fleettransport.ActivityProof{}, fleettransport.ErrActivityRefused
		}
		mu.Lock()
		defer mu.Unlock()
		if prior, known := seen[key]; known && prior != proof {
			return fleettransport.ActivityProof{}, fleettransport.ErrActivityRefused
		}
		seen[key] = proof
		return proof, nil
	}
}

func (w WorkerInstallation) continuity(ctx context.Context, controller fleet.Authority) func() bool {
	current := func() bool {
		peer, connected := w.Controller.Peer()
		return ctx.Err() == nil && connected && fleetinventory.SameBinding(controller, peer)
	}
	if link, tracked := w.Controller.(interface{ Continuity() func() bool }); tracked {
		same := link.Continuity()
		return func() bool { return current() && same() }
	}
	return current
}

func (w WorkerInstallation) measure(
	ctx context.Context,
	host fleet.Authority,
	pins fleet.ExecutionPins,
) (fleettransport.WorkerIdentity, error) {
	valid := func() bool {
		current, live, err := w.Installed(ctx)
		peer, ok := w.Probe.Peer()
		return err == nil && ok && fleetinventory.SameBinding(host, current) &&
			fleetinventory.SameBinding(host, peer) &&
			samePins(live, pins)
	}
	if !valid() {
		return fleettransport.WorkerIdentity{}, errors.New("owner binding changed")
	}
	id, err := w.Authority.Sample(ctx)
	if err != nil {
		return fleettransport.WorkerIdentity{}, fmt.Errorf("measure worker: %w", err)
	}
	if !valid() {
		return fleettransport.WorkerIdentity{}, errors.New("owner binding changed")
	}
	return id, nil
}

// RecoverSpot runs inside the private destination bootstrap. Session supplies
// the controller-generated verifier over the pinned bootstrap, independently
// of the one-read stdio handoffs. Never import a verifier from a read.
func RecoverSpot(
	ctx context.Context,
	local LocalServices,
	session fleettransport.SpotDestination,
) (Destination, error) {
	binding := session.Binding.Snapshot()
	if !binding.Valid() || Missing(local.Measure) {
		return Destination{}, errSpot
	}
	host, _, err := local.Measure.Installed(ctx)
	if err != nil || !fleetinventory.SameBinding(host, binding.Worker) {
		return Destination{}, errSpot
	}
	local.Controller, err = SpotController(session)(ctx, binding.ControlService)
	if err != nil {
		return Destination{}, err
	}
	worker, err := local.Worker()
	if err != nil {
		return Destination{}, err
	}
	worker.spot = &binding
	worker.Authority.SpotHandoff = session.Handoff
	worker.Authority.SpotReleased = session.Released
	worker, err = worker.Pin(ctx)
	if err != nil {
		return Destination{}, err
	}
	return worker.Recover(ctx)
}

// BootstrapSpot is the private service's owner-bootstrap handler. Its context
// belongs to the service, independent of this short-lived SSH subscription.
// Live comes from the private installation, never from the read command.
func BootstrapSpot(
	ctx context.Context,
	local LocalServices,
	session fleettransport.SpotDestination,
	in io.Reader,
	out io.Writer,
) (Destination, error) {
	var setup fleettransport.SpotBootstrap
	decoder := json.NewDecoder(io.LimitReader(in, fleettransport.MaxFrameBytes))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&setup) != nil || setup.Session == "" {
		return Destination{}, errSpot
	}
	session.Binding = session.Binding.Snapshot()
	if len(session.Binding.Verifier) != 0 && !session.Binding.Verifier.Equal(setup.Verifier) {
		return Destination{}, errSpot
	}
	session.Binding.Verifier = setup.Verifier
	if session.Binding.SessionID() != setup.Session {
		return Destination{}, errSpot
	}
	destination, err := RecoverSpot(ctx, local, session)
	if err != nil {
		return Destination{}, err
	}
	if n, writeErr := out.Write([]byte{1}); writeErr != nil || n != 1 {
		return destination, errSpot
	}
	return destination, nil
}

// ReceiveSpotExport delays the final receipt until the same recovered owner
// has independently confirmed that the staging grant and custody still hold.
func (d Destination) ReceiveSpotExport(
	ctx context.Context,
	binding fleettransport.SpotBinding,
	stream io.ReadWriter,
) error {
	if !binding.Valid() || Missing(stream) || Missing(d.Authority.Site) {
		return errSpot
	}
	execution, access, err := d.StageExecution(ctx, binding.Fence)
	if err != nil || execution.Route != binding.Route ||
		!proto.Equal(execution.Grant.Request.GetOrigin(), binding.Origin) ||
		!spotEndpointMatches(access.Endpoint, binding) {
		return errSpot
	}
	cfg, err := receiveExport(ctx, d.Authority.Site, execution, stream)
	if err != nil {
		return err
	}
	current, live, err := d.StageExecution(ctx, binding.Fence)
	if err != nil || current.Route != binding.Route || !proto.Equal(current.Grant.Request, execution.Grant.Request) ||
		!spotEndpointMatches(live.Endpoint, binding) ||
		!sameSpotTool(cfg, live.Policy.Tool) {
		return errSpot
	}
	return sendReply(stream, cfg, false)
}

func sameSpotTool(cfg, live fleettransport.ToolConfig) bool {
	return sameTool(cfg, live) && cfg.CacheRoot == live.CacheRoot && cfg.Provisioner == live.Provisioner
}

func spotEndpointMatches(ep fleettransport.Endpoint, b fleettransport.SpotBinding) bool {
	return fleetinventory.SameBinding(ep.Worker, b.Worker) && ep.SSHHost == b.Host
}
