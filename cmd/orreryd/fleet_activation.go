package main

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleet"
	fi "github.com/joshsymonds/orrery/internal/fleetinstall"
	"github.com/joshsymonds/orrery/internal/hostrelay"
)

// controllerOpener builds the controller's services from the daemon's state
// and live connections. Production binds NewProductionController; tests bind
// productionController with a test executable, the only other route in.
type controllerOpener func(context.Context, ControllerState, ProductionConnections) (ControllerServices, error)

// ActivateFleet is the single daemon path that brings fleet services up:
// NewProductionController, then ControllerServices.Configure, then
// OpenFleetRuntime. It must run before the legacy broker is published.
//
// The broker's store, host and clock come from the daemon's state, not from
// ruled. ruled carries only the judge, driver and workers. Steps are left to
// the controller's default, Barrier stays nil outside tests, and the owner
// fills in Configure. Missing daemon inputs refuse before any service is built.
func ActivateFleet(
	ctx context.Context,
	h *sessionHost,
	state ControllerState,
	connections ProductionConnections,
	ruled enginehost.RuledControllerConfig,
) (*enginehost.RuledController, error) {
	return activateFleet(ctx, h, NewProductionController, state, connections, ruled)
}

func activateFleet(
	ctx context.Context,
	h *sessionHost,
	open controllerOpener,
	state ControllerState,
	connections ProductionConnections,
	ruled enginehost.RuledControllerConfig,
) (*enginehost.RuledController, error) {
	if h == nil || open == nil {
		return nil, errors.New("missing daemon or fleet service constructor")
	}
	if h.broker != nil {
		return nil, fleet.ErrRulingsUnavailable
	}
	cfg, err := fleetCutoverInputs(state, ruled)
	if err != nil {
		return nil, err
	}
	services, err := open(ctx, state, connections)
	if err != nil {
		return nil, fmt.Errorf("construct fleet services: %w", err)
	}
	if err := services.Configure(ctx, &cfg); err != nil {
		return nil, fmt.Errorf("configure fleet services: %w", err)
	}
	return h.OpenFleetRuntime(ctx, cfg, fixedPeers(services)...)
}

// fleetCutoverInputs derives the cutover config from the daemon's own values
// and refuses anything it cannot derive. It does not guess a store, clock or
// host, and it does not accept a broker identity that differs from the daemon.
func fleetCutoverInputs(state ControllerState, ruled enginehost.RuledControllerConfig) (enginehost.FleetCutoverConfig, error) {
	switch {
	case state.Store == nil:
		return enginehost.FleetCutoverConfig{}, errors.New("missing daemon store")
	case fi.Missing(state.Clock):
		return enginehost.FleetCutoverConfig{}, errors.New("missing daemon clock")
	case state.Controller == "":
		return enginehost.FleetCutoverConfig{}, errors.New("missing controller host")
	case !filepath.IsAbs(state.StateDir) || state.Getenv == nil:
		return enginehost.FleetCutoverConfig{}, errors.New("missing daemon home")
	case fi.Missing(state.Hosts):
		return enginehost.FleetCutoverConfig{}, errors.New("missing daemon host resolver")
	case state.Relay == nil:
		return enginehost.FleetCutoverConfig{}, errors.New("missing controller relay")
	case ruled.Broker.Store != nil || ruled.Broker.Clock != nil || ruled.Broker.Host != "":
		return enginehost.FleetCutoverConfig{}, errors.New("broker store, clock and host come from the daemon")
	}
	cfg := enginehost.FleetCutoverConfig{StateDir: state.StateDir, Getenv: state.Getenv, Controller: ruled}
	cfg.Controller.Broker.Store = state.Store
	cfg.Controller.Broker.Host = state.Controller
	cfg.Controller.Broker.Clock = state.Clock
	if fi.Missing(cfg.Controller.Driver.Hosts) {
		cfg.Controller.Driver.Hosts = state.Hosts
	}
	return cfg, nil
}

// fixedPeers lists the fixed services' peers in name order, so the daemon
// publishes the same peers on every activation.
func fixedPeers(services ControllerServices) []hostrelay.FixedPeer {
	names := make([]string, 0, len(services.Fixed))
	for name := range services.Fixed {
		names = append(names, name)
	}
	slices.Sort(names)
	peers := make([]hostrelay.FixedPeer, 0, len(names))
	for _, name := range names {
		peers = append(peers, services.Fixed[name].Peer)
	}
	return peers
}
