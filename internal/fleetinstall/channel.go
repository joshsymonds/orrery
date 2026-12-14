package fleetinstall

import (
	"context"
	"errors"
	"fmt"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetinventory"
	"github.com/joshsymonds/orrery/internal/fleettransport"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
)

type channel struct {
	*fleettransport.OwnerService
	binding
	continuity func() func() bool
}

// Probe results are usable only within one live controller session, just
// like measurements taken for status and handoff.
func (c *channel) Peer() (fleet.Authority, bool) {
	if !c.continuity()() {
		return fleet.Authority{}, false
	}
	return c.binding.Peer()
}

func (c *channel) Command(ctx context.Context, call hostexec.CommandCall) ([]byte, error) {
	current := c.continuity()
	if !current() {
		return nil, errors.New("controller authentication lost")
	}
	out, err := c.binding.Command(ctx, call)
	if err != nil {
		return nil, err
	}
	if !current() {
		return nil, errors.New("controller authentication changed")
	}
	return out, nil
}

type binding struct {
	probe fleetinventory.Connection
	host  fleet.Authority
}

func (c binding) Peer() (fleet.Authority, bool) {
	peer, ok := c.probe.Peer()
	if !ok || !fleetinventory.SameBinding(c.host, peer) {
		return fleet.Authority{}, false
	}
	return peer, true
}

func (c binding) Command(ctx context.Context, call hostexec.CommandCall) ([]byte, error) {
	if _, ok := c.Peer(); !ok {
		return nil, errors.New("probe binding revoked")
	}
	out, err := c.probe.Command(ctx, call)
	if _, ok := c.Peer(); !ok {
		return nil, errors.New("probe binding changed")
	}
	if err != nil {
		return nil, fmt.Errorf("probe owner: %w", err)
	}
	return out, nil
}

type remoteChannel struct {
	binding
	fleettransport.SSHOwner
}

// BindSSH attaches owner reads and destination custody to an already
// authorized probe binding. The executor uses the same private SSH alias.
func BindSSH(
	ep fleetinventory.Endpoint,
	probe fleetinventory.Connection,
	cfg fleettransport.ExecutorConfig,
) (fleetinventory.Endpoint, fleettransport.ExecutorConfig, error) {
	if ep.Host.LaunchedClass != "" && cfg.SpotPin == nil || ep.Local || ep.SSHHost == "" || cfg.SSHExecutable == "" ||
		cfg.LocalSession != nil ||
		Missing(probe) ||
		ep.Host.Controller ||
		!ep.Host.Worker {
		return fleetinventory.Endpoint{}, fleettransport.ExecutorConfig{}, errors.New("missing authorized SSH owner")
	}
	checked := binding{probe, ep.Host.Snapshot()}
	if _, ok := checked.Peer(); !ok {
		return fleetinventory.Endpoint{}, fleettransport.ExecutorConfig{}, errors.New("unauthenticated SSH owner")
	}
	remote := &remoteChannel{
		checked,
		fleettransport.SSHOwner{
			SpotPin:           cfg.SpotPin,
			Host:              ep.SSHHost,
			Executable:        cfg.SSHExecutable,
			AuthenticatedPeer: checked.Peer,
		},
	}
	ep.Channel = remote
	cfg.BootstrapBusy = remote
	cfg.Owner = nil
	return ep, cfg, nil
}

// BindOwner couples bootstrap protection and local handoff to the same service.
// SSH sessions still use the sealed remote bootstrap and destination socket.
func (d Destination) BindOwner(
	ctx context.Context,
	cfg fleettransport.ExecutorConfig,
) (fleettransport.ExecutorConfig, error) {
	service, ok := d.Owner.(*channel)
	if !ok || cfg.LocalSession != nil {
		return fleettransport.ExecutorConfig{}, errors.New("missing installed owner")
	}
	if _, _, _, err := d.Status(ctx); err != nil {
		return fleettransport.ExecutorConfig{}, err
	}
	cfg.Owner = service
	cfg.BootstrapBusy = service
	return cfg, nil
}

// StageExecution binds a delivery to the same owner that acquired bootstrap custody.
func (d Destination) StageExecution(
	ctx context.Context,
	fence *wire.Fence,
) (fleettransport.Execution, fleettransport.Access, error) {
	service, ok := d.Owner.(*channel)
	if !ok {
		return fleettransport.Execution{}, fleettransport.Access{}, errors.New("missing recovered service")
	}
	execution, access, err := service.StageExecution(ctx, fence)
	if err != nil {
		return fleettransport.Execution{}, fleettransport.Access{}, fmt.Errorf("verify staging: %w", err)
	}
	return execution, access, nil
}
