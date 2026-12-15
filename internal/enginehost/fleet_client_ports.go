package enginehost

import (
	"context"
	"fmt"

	"github.com/joshsymonds/orrery/internal/fleet"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hostrelay"
)

// FleetClientPorts is an optional controller construction dependency.
// Authorize independently resolves process, checkout and policy against
// current node observations. It receives no caller-supplied route.
type FleetClientPorts struct {
	Controller string
	Consume    hostrelay.ConsumeClient
	Authorize  func(context.Context, hostrelay.ClientAssertion, *v1.AcquireRequest) (FleetInputs, error)
	Authority  fleet.ClientAuthority
	Custody    grants.ClientCustody
}

// Admit verifies the selectors before handing work to the single ruled
// broker. It neither reserves capacity nor starts an execution.
func (p FleetClientPorts) Admit(
	ctx context.Context,
	host string,
	msg *v1.AcquireRequest,
	afterStop bool,
) (fleet.ClientAdmission, FleetInputs, error) {
	var empty fleet.ClientAdmission
	if !p.available(host) || ctx.Err() != nil {
		return empty, FleetInputs{}, fleet.ErrRulingsUnavailable
	}
	request, err := hostrelay.SelectClient(msg, afterStop)
	if err != nil {
		return empty, FleetInputs{}, fmt.Errorf("select client: %w", err)
	}
	assertion, err := p.Consume(ctx)
	peer := assertion.Peer
	if err != nil || assertion.Connection == "" || assertion.ID == "" || assertion.Request != request ||
		peer.Host != host || peer.PID != int(msg.GetClientPid()) {
		return empty, FleetInputs{}, ErrFleetRoute
	}
	in, err := p.Authorize(ctx, assertion, msg)
	c := in.Checkout
	lease := fleet.ClientLease{Process: peer, Directory: c.Directory, Work: request.Work}
	if err != nil || !lease.Valid() || !matchesClientOrigin(in, peer) || ctx.Err() != nil {
		return empty, FleetInputs{}, ErrFleetRoute
	}
	return fleet.ClientAdmission{Lease: lease, Connection: assertion.Connection, Assertion: assertion.ID,
		GrantID: request.GrantID, AfterStop: afterStop}, in, nil
}

func (p FleetClientPorts) available(host string) bool {
	return p.Controller != "" && host != "" && host != p.Controller && p.Consume != nil && p.Authorize != nil &&
		p.Authority.Complete() && p.Custody.Complete()
}

func matchesClientOrigin(in FleetInputs, peer fleet.ClientProcess) bool {
	checkout := in.Checkout
	return checkout.Host == peer.Host && checkout.PID == peer.PID && checkout.Start == peer.Start &&
		checkout.BootID == peer.BootID && in.Origin.GetMachineId() == peer.MachineID &&
		in.Origin.GetIncarnation() == peer.Incarnation
}

// A partial installation cannot fall back to an unauthenticated lookup.
func (p *ShellPools) configureClients(rules *grants.RulingConfig, controller string) {
	if p.Clients == nil {
		return
	}
	if p.Clients.Controller != controller {
		p.Clients = &FleetClientPorts{}
		return
	}
	rules.ClientAuthority, rules.ClientCustody = p.Clients.Authority, p.Clients.Custody
}
