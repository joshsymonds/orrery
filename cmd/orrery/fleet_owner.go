package main

import (
	"context"
	"errors"
	"log/slog"
	"sync/atomic"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetagent"
	"github.com/joshsymonds/orrery/internal/fleetinstall"
)

// The remote node can advertise only a fixed local service. Neither form
// of node supplies the controller journal or any transport credentials.
func (cfg nodeConfig) nodeOwner(ctx context.Context, name string, logger *slog.Logger) fleetagent.Executor {
	if cfg.controllerForm() {
		return nil
	}
	if f := cfg.fixed; f != nil {
		if cfg.installation != nil || f.peer.Current != nil && f.peer.Binding.Controller.Name != cfg.controller {
			return nil
		}
		worker, err := f.fixedInstallation()
		if err != nil {
			logger.WarnContext(ctx, "fixed worker unavailable", "error", err)
			return nil
		}
		cfg.installation = worker
	}
	if cfg.installation == nil || cfg.installation.Installed == nil {
		return nil
	}
	installation := *cfg.installation
	installed := installation.Installed
	installation.Installed = func(ctx context.Context) (fleet.Authority, fleet.ExecutionPins, error) {
		host, pins, err := installed(ctx)
		if err != nil || host.Name != name || host.Controller || !host.Worker || host.LaunchedClass != "" {
			return fleet.Authority{}, fleet.ExecutionPins{}, errors.New("missing fixed local worker")
		}
		return host, pins, nil
	}
	pinned, err := installation.Pin(ctx)
	if err != nil {
		logger.WarnContext(ctx, "fixed worker unavailable", "error", err)
		return nil
	}
	ready := new(atomic.Pointer[fleetinstall.Destination])
	if cfg.fixed != nil && cfg.fixed.ready != nil {
		ready = cfg.fixed.ready
	}
	return (&fixedRecovery{worker: pinned, ready: ready}).start(ctx, logger)
}
