package main

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/cli"
	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetproof"
	"github.com/joshsymonds/orrery/internal/fleetproof/prooftest/joinedtest"
	"github.com/joshsymonds/orrery/internal/fleettransport"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/hosts"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
)

// Only restoration is expected here. Unexpected work, pricing, provider or
// transport calls fail the test rather than manufacturing an exercise.
type installedSite struct{ enginehost.FleetSite }
type installedWork struct{ enginehost.FleetWorkAuthority }
type installedTransport struct{ enginehost.FleetTransport }
type installedRecovery struct{ enginehost.FleetRecovery }
type installedOwner struct{ fleettransport.OwnerHandoff }
type installedInventory struct{ fleet.InventoryReader }
type installedObserver struct{ enginehost.CapacityObserver }

func (installedTransport) Close() {}
func (installedRecovery) Restore(context.Context, fleettransport.RecoverableController) error {
	return nil
}

func proofRuntime(rig *joinedtest.Rig) enginehost.FleetCutoverConfig {
	clk := heldClock{at: time.Unix(1, 0)}
	return enginehost.FleetCutoverConfig{
		StateDir: filepath.Dir(rig.Dir),
		Getenv:   rig.Getenv,
		Owner:    installedOwner{},
		Controller: enginehost.RuledControllerConfig{
			Broker: grants.Config{Store: rig.Store, Host: "local", Clock: clk},
		},
		Factories: enginehost.FleetFactories{
			Inventory: func(context.Context, enginehost.FleetInstallation, enginehost.FleetProvider) (enginehost.FleetSite, error) {
				return installedSite{}, nil
			},
			Work: func(context.Context, enginehost.FleetInstallation, enginehost.FleetSite) (enginehost.FleetWorkAuthority, error) {
				return installedWork{}, nil
			},
			Transport: func(context.Context, enginehost.FleetAdapters, grants.FleetCompletion) (enginehost.FleetTransport, error) {
				return installedTransport{}, nil
			},
			Completion: func(context.Context, enginehost.FleetAdapters, *grants.Broker) (enginehost.FleetRecovery, error) {
				return installedRecovery{}, nil
			},
			Provider: func(context.Context, enginehost.FleetInstallation) (enginehost.FleetProvider, error) {
				launcher := &enginehost.CapacityLauncher{
					Now:       clk.Now,
					Hosts:     hostexec.Map{},
					LaunchDir: rig.Home,
					Facts:     installedObserver{},
					Authority: enginehost.CapacityAuthority{
						Slot:      "single",
						Class:     fleet.Class{Name: "slot", Launcher: "private", SpotOnly: true, Most: new(1)},
						Inventory: installedInventory{},
					},
					Class: hosts.Class{
						Name:     "slot",
						Launcher: "private",
						Most:     1,
						Limit:    1,
						List:     []string{"list"},
						Launch:   []string{"launch"},
						Retire:   []string{"retire"},
					},
					Guard: func(context.Context, fleet.CapacityOperation, func() error) error {
						panic("unexpected provider effect")
					},
				}
				return enginehost.FleetProvider{
					Launcher: launcher,
					Signals:  enginehost.CapacitySignals{Now: clk.Now},
					Protect:  func(context.Context, *grants.Broker) error { return nil },
				}, nil
			},
		},
	}
}

func TestFleetR9_InstalledProofQueue(t *testing.T) {
	rig := joinedtest.New(t)
	var inside atomic.Bool
	var opens atomic.Int32
	private := enginehost.ProofInstallation{
		Plans: []enginehost.ProofPlan{
			{ExerciseID: rig.Request.ExerciseId, Scenario: rig.Scenario, Program: rig.Program},
		},
		AliasKey:   [32]byte{1},
		Deployment: rig.Mixed,
		Loss:       rig,
		Access: func(_ context.Context, chain []enginehost.ProofProcess, _ []store.GrantRow) (enginehost.ProofAccess, error) {
			if chain[0].PID != os.Getpid() || chain[0].Start <= 0 {
				return enginehost.ProofAccess{}, errors.New("not the session peer")
			}
			return enginehost.ProofAccess{Operator: chain[0], Complete: true, InsideWork: inside.Load()}, nil
		},
		Approve: func(context.Context, fleetproof.Occurrence, *fv.FleetRequest) (enginehost.ProofApproval, error) {
			panic("preflight before cursor")
		},
		Open: func(context.Context, string) (enginehost.ProofCursor, error) {
			opens.Add(1)
			return enginehost.ProofCursor{}, nil
		},
	}
	logger := slog.New(slog.DiscardHandler)
	ctx := t.Context()
	t.Run("missing-loss-authority-keeps-ordinary-command-service", func(t *testing.T) {
		partial := private
		partial.Loss = (*joinedtest.Rig)(nil)
		cfg := proofRuntime(rig)
		BindFleetProof(&cfg, partial)
		host := newSessionHost(logger)
		controller, err := host.OpenFleetRuntime(ctx, cfg)
		if err != nil {
			t.Fatal(err)
		}
		defer controller.Close()
		service := enginehost.ServeConfig{CommandRuns: controller.Commands}
		installFleetProof(&service, rig.Store, rig.Getenv)
		if _, err := service.FleetProofControl.ExerciseFleet(
			ctx,
			connect.NewRequest(rig.Request),
		); connect.CodeOf(
			err,
		) != connect.CodeUnavailable {
			t.Fatal(err)
		}
		if service.CommandRuns != controller.Commands || !controller.Managed.Ruled() ||
			controller.Managed.PoolCommands != controller.Broker {
			t.Fatal("ordinary command service replaced")
		}
		if err := controller.Commands.Resume(ctx); err != nil {
			t.Fatal(err)
		}
	})
	cfg := proofRuntime(rig)
	BindFleetProof(&cfg, private)
	host := newSessionHost(logger)
	controller, err := host.OpenFleetRuntime(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(controller.Close)
	ln, err := enginehost.Listen(protocol.SessionSocketPath(rig.Socket))
	if err != nil {
		t.Fatal(err)
	}
	service := enginehost.ServeConfig{CommandRuns: controller.Commands}
	if err = host.startSessionSocket(ctx, options{}, rig.Store, ln, service, rig.Getenv, logger); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		host.stopServe()
		if err := <-host.serveDone; err != nil {
			t.Error(err)
		}
	})
	client := enginev1connect.NewFleetProofControlClient(
		cli.SessionHTTPClient(protocol.SessionSocketPath(rig.Socket)),
		cli.SessionBaseURL,
	)
	inside.Store(true)
	if _, err = client.ExerciseFleet(
		ctx,
		connect.NewRequest(rig.Request),
	); connect.CodeOf(err) != connect.CodePermissionDenied ||
		opens.Load() != 0 {
		t.Fatal("inside work reached private scenario", err)
	}
	inside.Store(false)
	if _, err = client.ExerciseFleet(
		ctx,
		connect.NewRequest(rig.Request),
	); connect.CodeOf(err) != connect.CodeFailedPrecondition ||
		opens.Load() != 1 {
		t.Fatal("missing snapshots/cursor did not refuse", err)
	}
	state, err := rig.Store.RestoreFleet(ctx)
	if err != nil || len(state.Queue) != 0 || len(state.Grants) != 0 || len(state.Histories) != 0 ||
		rig.Losses.Load() != 0 {
		t.Fatal("exercise had effects", err)
	}
	t.Log(
		"synthetic installation on sessions.sock: real kernel peer; inside-work refusal before private lookup; missing cursor, zero enqueues/grants/history/interventions",
	)
}
