package fleetinstall

import (
	"context"
	"errors"
	"fmt"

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
	host, pins, err := w.Installed(ctx)
	if err != nil {
		return Destination{}, errors.New("unavailable private owner installation")
	}
	host = host.Snapshot()
	auth.Sample = func(ctx context.Context) (fleettransport.WorkerIdentity, error) {
		peer, connected := w.Controller.Peer()
		if !connected || !fleetinventory.SameBinding(controller, peer) {
			return fleettransport.WorkerIdentity{}, errors.New("controller authentication lost")
		}
		return w.measure(ctx, host, pins)
	}
	service, err := fleettransport.StartOwner(
		ctx,
		fleettransport.WorkerConfig{PrivateRoot: w.Root, Authority: &auth},
		host,
		pins,
	)
	if err != nil {
		return Destination{}, fmt.Errorf("recover owner: %w", err)
	}
	return Destination{Authority: auth, Installed: w.Installed, Owner: &channel{service, binding{w.Probe, host}}}, nil
}

func (w WorkerInstallation) measure(
	ctx context.Context,
	host fleet.Authority,
	pins fleet.ExecutionPins,
) (fleettransport.WorkerIdentity, error) {
	current, live, err := w.Installed(ctx)
	peer, ok := w.Probe.Peer()
	if err != nil || !ok || !fleetinventory.SameBinding(host, current) || !fleetinventory.SameBinding(host, peer) ||
		!proto.Equal(live.Capabilities, pins.Capabilities) || !proto.Equal(live.Policy, pins.Policy) ||
		!proto.Equal(live.Helper, pins.Helper) || !proto.Equal(live.Runner, pins.Runner) {
		return fleettransport.WorkerIdentity{}, errors.New("owner binding changed")
	}
	id, err := w.Authority.Sample(ctx)
	if err != nil {
		return fleettransport.WorkerIdentity{}, fmt.Errorf("measure worker: %w", err)
	}
	return id, nil
}
