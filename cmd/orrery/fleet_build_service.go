package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"

	"github.com/joshsymonds/orrery/internal/fleetinstall"
	"github.com/joshsymonds/orrery/internal/fleetinventory"
	ft "github.com/joshsymonds/orrery/internal/fleettransport"
)

// Each stream captures the recovered owner. Never follow a replacement
// registration in the middle of production or delivery.
func (h workerHost) buildExchange(state WorkerState, services WorkerServices) fleetinstall.BuildExchange {
	fixed := services.Fixed
	return func(ctx context.Context, call fleetinstall.BuildCall) (fleetinstall.BuildReply, error) {
		var empty fleetinstall.BuildReply
		owner := h.ready.Load()
		site, ok := fixed.local.Site.(fleetinstall.Site)
		req := call.Request
		if owner == nil || !ok || !fixed.peer.Binding.Matches(req.Scope.Builder) {
			return empty, errWorkerRecord
		}
		current := func(ctx context.Context) (fleetinstall.FixedBinding, error) {
			if h.ready.Load() != owner {
				return fleetinstall.FixedBinding{}, errWorkerRecord
			}
			return fixed.peer.Current(ctx)
		}
		occurrence := func(ctx context.Context, id string) (fleetinstall.SiteWork, fleetinstall.Limits, error) {
			var stored fleetinstall.SiteWork
			name := workerSiteName(id)
			if err := readWorkerRecord(state.StateDir, name, &stored); err != nil {
				return stored, fleetinstall.Limits{}, err
			}
			route := stored.Candidate.Route
			if call.Operation != "read" && req.Route != route {
				return stored, fleetinstall.Limits{}, errWorkerRecord
			}
			work, err := site.Read(ctx, id, route)
			if err != nil {
				return work, fleetinstall.Limits{}, fmt.Errorf("read build site: %w", err)
			}
			return work, work.BuildLimits, nil
		}
		install := fleetinstall.BuildInstallation{
			Root: state.StateDir, Runtime: h.releaseReader(state.StateDir), Current: current,
			Occurrence: occurrence, Evidence: owner.Authority.BuildEvidence,
			Authority: owner.Authority.Site, Restrictions: site,
			Exchange: buildDelivery(owner, req, services.Receive),
		}
		service, err := install.Open(req.Scope)
		if err != nil {
			return empty, fmt.Errorf("open build service: %w", err)
		}
		return service.Handle(ctx, call)
	}
}

// Keep the destination's independent verification and publication protocol
// even when the selected owner and builder share a machine.
func localBuildTransfer(
	ctx context.Context,
	in ft.Execution,
	receive fleetinstall.ReceiveTools,
	send func(io.ReadWriter) error,
) error {
	source, dest := net.Pipe()
	done := make(chan error, 1)
	go func() {
		err := receive(ctx, in, dest)
		done <- errors.Join(err, dest.Close())
	}()
	err := send(source)
	return errors.Join(err, source.Close(), <-done)
}

func buildDelivery(
	owner *fleetinstall.Destination,
	req fleetinstall.BuildRequest,
	receive fleetinstall.ReceiveTools,
) fleetinstall.ExportStream {
	return func(ctx context.Context, in ft.Execution, endpoint ft.Endpoint, send func(io.ReadWriter) error) error {
		if !fleetinventory.SameBinding(endpoint.Worker, req.Scope.Builder.Worker) {
			return errWorkerRecord
		}
		active, _, err := owner.StageExecution(ctx, req.Fence)
		if err != nil || active.Route != in.Route {
			return errWorkerRecord
		}
		if transferErr := localBuildTransfer(ctx, active, receive, send); transferErr != nil {
			return transferErr
		}
		_, _, err = owner.StageExecution(ctx, req.Fence)
		if err != nil {
			return fmt.Errorf("check delivery owner: %w", err)
		}
		return nil
	}
}
