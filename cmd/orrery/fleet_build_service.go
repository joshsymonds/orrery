package main

import (
	"context"
	"fmt"
	"io"
	"sync"

	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"

	"github.com/joshsymonds/orrery/internal/fleetinstall"
	"github.com/joshsymonds/orrery/internal/fleetinventory"
	ft "github.com/joshsymonds/orrery/internal/fleettransport"
	"github.com/joshsymonds/orrery/internal/hostrelay"
)

// Each stream captures the recovered owner. Never follow a replacement
// registration in the middle of production or delivery.
func (h workerHost) buildExchange(state WorkerState, services WorkerServices) fleetinstall.BuildExchange {
	fixed := services.Fixed
	var producing sync.Map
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
			Exchange: buildDelivery(owner, req, call.Stream),
		}
		service, err := install.Open(req.Scope)
		if err != nil {
			return empty, fmt.Errorf("open build service: %w", err)
		}
		// Journal rechecks can reenter passive inventory while this
		// exact owner holds the exclusive production directory.
		service.Writing = func(key string) func() {
			producing.Store(key, owner)
			return func() { producing.CompareAndDelete(key, owner) }
		}
		service.Pending = func(key string) bool {
			active, _ := producing.Load(key)
			return active == owner
		}
		return service.Handle(ctx, call)
	}
}

func buildDelivery(
	owner *fleetinstall.Destination,
	req fleetinstall.BuildRequest,
	stream io.ReadWriter,
) fleetinstall.ExportStream {
	return func(ctx context.Context, in ft.Execution, endpoint ft.Endpoint, send func(io.ReadWriter) error) error {
		if stream == nil || !fleetinventory.SameBinding(endpoint.Worker, req.Scope.Builder.Worker) {
			return errWorkerRecord
		}
		active, _, err := owner.StageExecution(ctx, req.Fence)
		if err != nil || active.Route != in.Route {
			return errWorkerRecord
		}
		if transferErr := send(stream); transferErr != nil {
			return transferErr
		}
		_, _, err = owner.StageExecution(ctx, req.Fence)
		if err != nil {
			return fmt.Errorf("check delivery owner: %w", err)
		}
		return nil
	}
}

// Reconstruct local execution policy from the protected publication, even
// after restart. Raw occurrence reads used by the producer never call this.
func (h workerHost) publication(
	state WorkerState,
	peer hostrelay.FixedPeer,
	service *hostrelay.WorkerService,
) func(context.Context, *fv.FleetRequest, *fleetinstall.SiteWork) error {
	return func(ctx context.Context, req *fv.FleetRequest, site *fleetinstall.SiteWork) error {
		if service.Tools == nil {
			return errWorkerRecord
		}
		reader := h.releaseReader(state.StateDir)
		release, err := reader.Verify(ctx, site.Endpoint.Helper.GetVersion())
		if err != nil {
			return errWorkerRecord
		}
		release.Pins.Policy, release.Pins.Capabilities, err = site.Deployment.Pins()
		if err != nil {
			return errWorkerRecord
		}
		scope, err := fleetinstall.NewBuildScope(req, site.Job.Binding, release, peer.Binding)
		if err != nil {
			return errWorkerRecord
		}
		client := fleetinstall.BuildClient{Builder: peer.Binding, Runtime: reader, Exchange: service.Tools}
		ready, err := client.Read(ctx, scope)
		if err != nil {
			return errWorkerRecord
		}
		if ready.Cold {
			return nil
		}
		return applyPublication(ctx, site, client, ready.Receipt)
	}
}

func applyPublication(
	ctx context.Context,
	site *fleetinstall.SiteWork,
	client fleetinstall.BuildClient,
	receipt *fleetinstall.BuildReceipt,
) error {
	if receipt == nil || receipt.Production.Route != site.Candidate.Route {
		return errWorkerRecord
	}
	digest, err := client.Protected(ctx, receipt.Production)
	if err != nil || receipt.Verify(receipt.Production, site.Job.Binding, digest) != nil {
		return errWorkerRecord
	}
	site.Job.Production = receipt
	site.Job.ClosureSHA256 = receipt.Evidence.ClosureSHA256
	site.Job.BuildDigest = digest
	objects := make([]fleetinstall.ObjectPin, 0, len(site.Job.Scope.Objects)+len(receipt.Evidence.Members))
	for _, pin := range site.Job.Scope.Objects {
		if pin.Use != fleetinstall.ToolMaterial {
			objects = append(objects, pin)
		}
	}
	objects = append(objects, receipt.Evidence.Members...)
	site.Job.Scope.Objects = objects
	return nil
}
