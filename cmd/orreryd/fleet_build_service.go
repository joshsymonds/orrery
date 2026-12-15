package main

import (
	"context"
	"fmt"
	"io"
	"path/filepath"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	fi "github.com/joshsymonds/orrery/internal/fleetinstall"
	"github.com/joshsymonds/orrery/internal/fleetinventory"
	ft "github.com/joshsymonds/orrery/internal/fleettransport"
	"github.com/joshsymonds/orrery/internal/hostrelay"
)

// fixedTools follows only the fixed peer named in the approved occurrence.
// Other destinations need their own independently authenticated restrictions.
type fixedTools struct {
	root  string
	peer  hostrelay.FixedPeer
	owner hostrelay.WorkerClient
}

func (t fixedTools) authorize(ctx context.Context, request fi.BuildRequest) (ft.Grant, error) {
	in, err := ft.ManagedIntent(t.root)(ctx, request.Fence)
	if err != nil || in.CancelRequested || !in.Report.Residue || in.Route != request.Route {
		return ft.Grant{}, fleet.ErrStaleRuling
	}
	plan, err := ft.PreparationPlan(in.Grant, request.Scope.BindingSHA256)
	if err != nil || !proto.Equal(plan.Manifest, in.Plan.Manifest) || !proto.Equal(plan.Fence, request.Fence) {
		return ft.Grant{}, fleet.ErrStaleRuling
	}
	return in.Grant, nil
}

func (t fixedTools) Current(ctx context.Context, grant ft.Grant, route fleet.Route) (ft.Access, error) {
	fence, err := ft.DeliveryFence(ctx, t.root, grant, route)
	if err != nil || !proto.Equal(fence.Machine, t.peer.Binding.Worker.Machine) {
		return ft.Access{}, fleet.ErrStaleRuling
	}
	limits, err := t.owner.Restrictions(ctx, fence)
	if err != nil || limits.Entry != grant.Request.Pins.GetToolEntry() ||
		limits.LockSHA256 != grant.Request.Pins.GetLockSha256() {
		return ft.Access{}, fleet.ErrStaleRuling
	}
	return ft.Access{
		Candidate: fleet.Candidate{Route: route},
		Endpoint:  ft.Endpoint{Worker: t.peer.Binding.Worker},
		Policy: ft.Policy{
			Tool: ft.ToolConfig{
				Entry:         limits.Entry,
				LockSHA256:    limits.LockSHA256,
				ClosureSHA256: limits.ClosureSHA256,
				Project:       limits.Project,
				TrustDomain:   limits.TrustDomain,
			},
			Outputs: limits.Outputs,
		},
	}, nil
}

func (t fixedTools) exchange(
	ctx context.Context,
	in ft.Execution,
	ep ft.Endpoint,
	send func(io.ReadWriter) error,
) error {
	fence, err := ft.DeliveryFence(ctx, t.root, in.Grant, in.Route)
	if err != nil || !fleetinventory.SameBinding(ep.Worker, t.peer.Binding.Worker) ||
		!proto.Equal(fence.Machine, ep.Worker.Machine) {
		return fleet.ErrStaleRuling
	}
	if err := t.owner.Export(ctx, fence, send); err != nil {
		return fmt.Errorf("fixed delivery: %w", err)
	}
	return nil
}

func (p *productionReaders) fixedTools(
	ctx context.Context,
	state ControllerState,
	fixed FixedService,
) (fi.DeploymentPorts, error) {
	if !p.runtime.HasBootstrap(ctx, p.accepted.Runtime.Commit) {
		return fi.DeploymentPorts{}, errTools
	}
	tools := fixedTools{filepath.Join(state.StateDir, "fleet"), fixed.Peer, state.Relay.Worker(fixed.Peer)}
	return fi.DeploymentPorts{
		Builder:      fixed.Peer.Binding,
		Current:      fixed.Peer.Current,
		Authorize:    tools.authorize,
		Restrictions: tools,
		Exchange:     tools.exchange,
	}, nil
}
