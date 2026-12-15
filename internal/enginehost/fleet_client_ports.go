package enginehost

import (
	"context"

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
	if p.Controller == "" || host == "" || host == p.Controller || p.Consume == nil || p.Authorize == nil ||
		!p.Authority.Complete() || !p.Custody.Complete() || ctx.Err() != nil {
		return empty, FleetInputs{}, fleet.ErrRulingsUnavailable
	}
	request, err := hostrelay.SelectClient(msg, afterStop)
	if err != nil {
		return empty, FleetInputs{}, err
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
	if err != nil || !lease.Valid() || c.Host != host || c.PID != peer.PID || c.Start != peer.Start || c.BootID != peer.BootID ||
		in.Origin.GetMachineId() != peer.MachineID || in.Origin.GetIncarnation() != peer.Incarnation ||
		ctx.Err() != nil {
		return empty, FleetInputs{}, ErrFleetRoute
	}
	return fleet.ClientAdmission{Lease: lease, Connection: assertion.Connection, Assertion: assertion.ID,
		GrantID: request.GrantID, AfterStop: afterStop}, in, nil
}
