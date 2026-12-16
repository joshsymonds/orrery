package enginehost

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleettransport"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

// Construction may not call through any of the effect ports. Only restoration
// and local shutdown have implementations in this fixture.
type cutoverSite struct{ FleetSite }
type cutoverWork struct{ FleetWorkAuthority }
type cutoverOwner struct{ fleettransport.OwnerHandoff }
type cutoverProof struct{ FleetProofAdapter }

type cutoverTransport struct {
	FleetTransport
	closes int
}

func (transport *cutoverTransport) Close() { transport.closes++ }

type cutoverRecovery struct {
	FleetRecovery
	broker    *grants.Broker
	transport *cutoverTransport
	order     []string
	failure   error
}

func (r *cutoverRecovery) Restore(ctx context.Context, executor fleettransport.RecoverableController) error {
	if executor != r.transport {
		return errors.New("different recovery executor")
	}
	if _, err := r.broker.Snapshot(ctx, 1); err != nil {
		return err
	}
	r.order = append(r.order, "attempts")
	return r.failure
}

func cutoverFixture(t *testing.T) (FleetCutoverConfig, *cutoverRecovery) {
	t.Helper()
	lab := newControllerLab(t)
	db, err := store.Open(t.Context(), lab.path, storetest.NoSync())
	if err != nil {
		t.Fatal(err)
	}
	lab.cfg.Broker.Store = db
	r := &cutoverRecovery{transport: &cutoverTransport{}}
	factories := FleetFactories{
		Provider: func(context.Context, FleetInstallation) (FleetProvider, error) {
			return FleetProvider{Protect: func(_ context.Context, broker *grants.Broker) error {
				if broker != r.broker {
					t.Fatal("slot uses another broker")
				}
				r.order = append(r.order, "slot")
				return nil
			}}, nil
		},
		Inventory: func(context.Context, FleetInstallation, FleetProvider) (FleetSite, error) {
			return &cutoverSite{}, nil
		},
		Work: func(context.Context, FleetInstallation, FleetSite) (FleetWorkAuthority, error) {
			return &cutoverWork{}, nil
		},
		Completion: func(_ context.Context, ports FleetAdapters, broker *grants.Broker) (FleetRecovery, error) {
			if ports.Store != db || ports.Hooks.Clock != lab.clk || !broker.Ruled() {
				t.Fatal("completion bypassed controller dependencies")
			}
			r.broker = broker
			return r, nil
		},
		Transport: func(_ context.Context, _ FleetAdapters, end grants.FleetCompletion) (FleetTransport, error) {
			if end != r {
				t.Fatal("independent end writer")
			}
			return r.transport, nil
		},
		Proof: func(_ context.Context, _ FleetAdapters, commands *CommandRuns, recovery FleetRecovery) (FleetProofAdapter, error) {
			ingress := ingressOf(commands.cfg.Pools)
			if recovery != r || ingress == nil || ingress.PoolCommands != r.broker || ingress.Transport != r.transport {
				t.Fatal("proof outside ordinary admission")
			}
			r.order = append(r.order, "proof")
			return &cutoverProof{}, nil
		},
	}
	return FleetCutoverConfig{Controller: lab.cfg, Owner: &cutoverOwner{}, Factories: factories}, r
}

// TestFleetR9_CutoverCarriesReviewedPorts proves the config's reviewed ports reach the adapters every consumer copies, and that
// the copied callbacks are the composition's own, not zero values or a rebuilt set.
func TestFleetR9_CutoverCarriesReviewedPorts(t *testing.T) {
	cfg, _ := cutoverFixture(t)
	sentinel := errors.New("composition reviewed source")
	cfg.Reviewed = ReviewedPorts{Reopen: func(context.Context, ReviewedSelector) (ReviewedReservation, error) {
		return ReviewedReservation{}, sentinel
	}}
	var carried ReviewedPorts
	completion := cfg.Factories.Completion
	cfg.Factories.Completion = func(ctx context.Context, ports FleetAdapters, broker *grants.Broker) (FleetRecovery, error) {
		carried = ports.Reviewed
		return completion(ctx, ports, broker)
	}
	controller, err := OpenFleetCutover(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer controller.Close()
	if carried.Reopen == nil {
		t.Fatal("reviewed ports were not carried to the fleet adapters")
	}
	if _, err = carried.Reopen(t.Context(), ReviewedSelector{}); !errors.Is(err, sentinel) {
		t.Fatalf("carried reviewed ports are not the configured ones: %v", err)
	}
}

func TestFleetR9_CutoverPorts(t *testing.T) {
	t.Run("incomplete-authority", func(t *testing.T) {
		cfg, recovery := cutoverFixture(t)
		cfg.Factories.Inventory = func(context.Context, FleetInstallation, FleetProvider) (FleetSite, error) {
			return (*cutoverSite)(nil), nil
		}
		withoutOwner := cfg
		withoutOwner.Owner = nil
		withoutOwner.Factories.Inventory = func(context.Context, FleetInstallation, FleetProvider) (FleetSite, error) {
			return nil, errors.New("consulted site without owner handoff")
		}
		for _, input := range []FleetCutoverConfig{{}, withoutOwner, cfg} {
			controller, err := OpenFleetCutover(t.Context(), input)
			if controller != nil || !errors.Is(err, fleet.ErrRulingsUnavailable) || recovery.broker != nil {
				t.Fatalf("controller=%p broker=%p err=%v", controller, recovery.broker, err)
			}
		}
	})
	t.Run("no-partial-executor", func(t *testing.T) {
		cfg, recovery := cutoverFixture(t)
		recovery.failure = errors.New("unreadable intent")
		controller, err := OpenFleetCutover(t.Context(), cfg)
		if controller != nil || !errors.Is(err, recovery.failure) || recovery.transport.closes != 1 ||
			!slices.Equal(recovery.order, []string{"slot", "attempts"}) {
			t.Fatalf("open=%p err=%v %v closes=%d", controller, err, recovery.order, recovery.transport.closes)
		}
		if _, err = recovery.broker.Snapshot(t.Context(), 1); !errors.Is(err, grants.ErrClosed) {
			t.Fatalf("failed restore left broker available: %v", err)
		}
	})
	t.Run("failed-transport-factory", func(t *testing.T) {
		cfg, recovery := cutoverFixture(t)
		failure := errors.New("executor state unavailable")
		cfg.Factories.Transport = func(context.Context, FleetAdapters, grants.FleetCompletion) (FleetTransport, error) {
			return recovery.transport, failure
		}
		controller, err := OpenFleetCutover(t.Context(), cfg)
		if controller != nil || !errors.Is(err, failure) || recovery.transport.closes != 1 || len(recovery.order) != 0 {
			t.Fatalf("open=%p err=%v %v closes=%d", controller, err, recovery.order, recovery.transport.closes)
		}
	})
	t.Run("without-proof-authority", func(t *testing.T) {
		cfg, _ := cutoverFixture(t)
		cfg.Factories.Proof = nil
		controller, err := OpenFleetCutover(t.Context(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		defer controller.Close()
		service := ServeConfig{CommandRuns: controller.Commands}
		InstallFleetProof(&service, t.TempDir())
		proof, ok := service.FleetProofControl.(installedProof)
		if !ok || proof.execution != nil || controller.Commands.cfg.Pools != controller.Managed {
			t.Fatal("missing proof authority changed admission or exposed control")
		}
	})
	t.Run("ordinary-command-pool", func(t *testing.T) {
		cfg, recovery := cutoverFixture(t)
		controller, err := OpenFleetCutover(t.Context(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			controller.Close()
			if recovery.transport.closes != 1 {
				t.Fatalf("transport closes=%d", recovery.transport.closes)
			}
		})
		queue := controller.Commands.queueOf(1, grants.Request{})
		if !FleetRuled(queue) || ingressOf(queue) != controller.Managed ||
			controller.Shell.PoolCommands != recovery.broker {
			t.Fatal("command queue lost the shared managed ingress or shell broker")
		}
		service := ServeConfig{CommandRuns: controller.Commands}
		InstallFleetProof(&service, t.TempDir())
		proof, ok := service.FleetProofControl.(installedProof)
		if !ok || proof.execution == nil || proof.execution != queue.PoolCommands ||
			proof.journal != cfg.Controller.Broker.Store ||
			!slices.Equal(recovery.order, []string{"slot", "attempts", "proof"}) {
			t.Fatalf("proof lost ordinary execution or journal; restore order=%v", recovery.order)
		}
	})
}
