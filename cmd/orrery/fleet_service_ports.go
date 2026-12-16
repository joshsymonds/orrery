package main

import (
	"context"
	"errors"
	"fmt"

	"github.com/joshsymonds/orrery/internal/clock"
	"github.com/joshsymonds/orrery/internal/fleetinstall"
	"github.com/joshsymonds/orrery/internal/hostrelay"
)

// WorkerState is local to remote node startup. No service credentials
// or controller-supplied directories enter build or export requests.
type WorkerState struct {
	publication                       *fixedInstallation
	Name, StateDir, Controller, Relay string
	Getenv                            func(string) string
	Clock                             clock.Clock
}

type WorkerSources struct {
	Read  func(context.Context, WorkerState) (hostrelay.FixedPeer, fleetinstall.ServiceReader, fleetinstall.Site, error)
	Open  func(hostrelay.FixedPeer) fleetinstall.OpenController
	Build fleetinstall.ProduceTools
	// Reviewed is nil until an approval producer is installed. The protected
	// Site then answers ordinary work only and reviewed work stays denied.
	Reviewed *fleetinstall.ReviewedSources
}

type WorkerServices struct {
	Fixed   *fixedServices
	Receive fleetinstall.ReceiveTools
	Build   fleetinstall.ProduceTools
}

// NewWorkerServices binds the local site before recovery. The node owns
// opening the link and publishing only the recovered owner.
func NewWorkerServices(ctx context.Context, state WorkerState, sources WorkerSources) (WorkerServices, error) {
	if err := ctx.Err(); err != nil {
		return WorkerServices{}, fmt.Errorf("construct services: %w", err)
	}
	if !state.remote() || sources.Read == nil || sources.Open == nil {
		return WorkerServices{}, errors.New("missing remote worker installation")
	}
	peer, reader, site, err := sources.Read(ctx, state)
	if err != nil {
		return WorkerServices{}, fmt.Errorf("read worker installation: %w", err)
	}
	// Approvals reach the fixed worker only through the protected Site, so the
	// receiver and local services consult the same verified check.
	if sources.Reviewed != nil {
		site.Reviewed = sources.Reviewed
	}
	if peer.Current == nil || !peer.Binding.Valid() || peer.Binding.Worker.Name != state.Name ||
		peer.Binding.Controller.Name != state.Controller {
		return WorkerServices{}, errors.New("missing worker service identity")
	}
	receive, err := fleetinstall.NewReceiver(site)
	if err != nil {
		return WorkerServices{}, fmt.Errorf("bind local restrictions: %w", err)
	}
	measured, err := reader.Bind(ctx, state.Name)
	if err != nil {
		return WorkerServices{}, fmt.Errorf("bind installed worker: %w", err)
	}
	fixed := &fixedServices{
		peer: peer,
		id:   peer.Binding.Journal,
		open: sources.Open(peer),
		local: fleetinstall.LocalServices{
			Root:    state.StateDir,
			Clock:   state.Clock,
			Site:    site,
			Probe:   measured,
			Measure: measured,
		},
	}
	if _, err = fixed.fixedInstallation(); err != nil {
		return WorkerServices{}, fmt.Errorf("wire fixed owner: %w", err)
	}
	if sources.Build == nil {
		sources.Build = func(context.Context, fleetinstall.BuildRequest) (fleetinstall.BuildReceipt, error) {
			return fleetinstall.BuildReceipt{}, errors.New("fixed build service unavailable")
		}
	}
	return WorkerServices{Fixed: fixed, Receive: receive, Build: sources.Build}, nil
}

func (sources WorkerState) remote() bool {
	return sources.Name != "" && sources.Name != sources.Controller && sources.Controller != "" &&
		sources.Relay != "" &&
		sources.StateDir != "" &&
		!fleetinstall.Missing(sources.Clock)
}
