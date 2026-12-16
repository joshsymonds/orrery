package main

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleet"
	ft "github.com/joshsymonds/orrery/internal/fleettransport"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hostexec"
)

type startupHost struct {
	hostexec.Host
	calls *atomic.Int32
}

func (h startupHost) Command(context.Context, hostexec.CommandCall) ([]byte, error) {
	h.calls.Add(1)
	return nil, errors.New("unexpected startup command")
}

type startupRecovery struct {
	enginehost.FleetRecovery
	observe func(string)
}

func (r startupRecovery) Restore(ctx context.Context, c ft.RecoverableController) error {
	r.observe("attempts")
	if err := r.FleetRecovery.Restore(ctx, c); err != nil {
		return err
	}
	r.observe("restored")
	return nil
}

func (r startupRecovery) CloseRecovery() {
	if closer, ok := r.FleetRecovery.(interface{ CloseRecovery() }); ok {
		closer.CloseRecovery()
	}
}

func TestFleetR9_StartupOrder(t *testing.T) {
	h := productionFixture(t)
	var calls atomic.Int32
	hosts, ok := h.state.Hosts.(hostexec.Map)
	if !ok {
		t.Fatal("missing fixture hosts")
	}
	for name, host := range hosts {
		hosts[name] = startupHost{host, &calls}
	}
	if err := os.MkdirAll(filepath.Join(h.State, "fleet"), 0700); err != nil {
		t.Fatal(err)
	}
	run := func(t *testing.T, name string) *grants.Broker {
		t.Helper()
		ctx := t.Context()
		host := newSessionHost(slog.New(slog.DiscardHandler))
		host.controllerHosts = h.state.Hosts
		install, err := productionController(ctx, h.state, h.connections, h.executable)
		install = awaitControllerSettled(t, install)
		if err != nil {
			t.Fatal(err)
		}
		cfg := enginehost.FleetCutoverConfig{StateDir: h.State, Getenv: h.Getenv}
		cfg.Controller.Broker = grants.Config{Store: h.Store, Host: h.state.Controller, Clock: h.state.Clock}
		var effects atomic.Int32
		cfg.Barrier = func(context.Context, ft.Key, ft.Boundary) error {
			effects.Add(1)
			return errors.New("unexpected startup execution")
		}
		if err = install.Configure(ctx, &cfg); err != nil {
			t.Fatal(err)
		}
		var prior, bound *grants.Broker
		if name == "existing-broker" {
			prior = grants.NewBroker(cfg.Controller.Broker)
			defer prior.Close()
			host.broker = prior
		}
		var order []string
		private := func(stage string) {
			if host.broker != prior || host.fixedController != nil || len(host.fixedPeers) != 0 {
				t.Fatalf("published during %s", stage)
			}
			order = append(order, stage)
		}
		factories := cfg.Factories
		cfg.Factories.Provider = func(
			ctx context.Context, in enginehost.FleetInstallation,
		) (enginehost.FleetProvider, error) {
			private("prepare")
			p, err := factories.Provider(ctx, in)
			if err != nil {
				return p, err
			}
			if p.Launcher != nil {
				t.Fatal("unexpected provider launcher")
			}
			protect := p.Protect
			p.Protect = func(ctx context.Context, b *grants.Broker) error {
				if b != bound {
					t.Fatalf("protect broker=%p bound=%p", b, bound)
				}
				if _, err := b.CurrentAttempt(ctx, ""); !errors.Is(err, grants.ErrNotRunning) {
					t.Fatalf("broker not restored: %v", err)
				}
				private("broker-restored")
				if err := protect(ctx, b); err != nil {
					return err
				}
				private("slot-protected")
				return nil
			}
			return p, nil
		}
		if name == "failed-restore" {
			bad := filepath.Join(install.PrivateRoot, "intent-incomplete")
			if err := os.WriteFile(bad, []byte("{"), 0600); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := os.Remove(bad); err != nil {
					t.Error(err)
				}
			})
		}
		cfg.Factories.Completion = func(
			ctx context.Context, a enginehost.FleetAdapters, b *grants.Broker,
		) (enginehost.FleetRecovery, error) {
			private("bind")
			bound = b
			if _, err := b.CurrentAttempt(ctx, ""); !errors.Is(err, fleet.ErrRulingsUnavailable) {
				t.Fatalf("already restored: %v", err)
			}
			r, err := factories.Completion(ctx, a, b)
			if err != nil {
				return nil, err
			}
			return startupRecovery{r, private}, nil
		}
		c, err := host.OpenFleetRuntime(ctx, cfg, install.Fixed["lab"].Peer)
		defer func() {
			if bound != nil {
				if _, err := bound.CurrentAttempt(ctx, ""); !errors.Is(err, grants.ErrClosed) {
					t.Errorf("broker %p after shutdown: %v", bound, err)
				}
			}
			slots, err := h.Store.ReclaimCapacity(ctx)
			if err != nil {
				t.Fatal(err)
			}
			state, err := h.Store.RestoreFleet(ctx)
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("startup provider commands=%d capacity histories=%d execution effects=%d grants=%d claims=%d",
				calls.Load(), len(slots), effects.Load(), len(state.Grants), len(state.Claims))
			if calls.Load() != 0 || len(slots) != 0 || effects.Load() != 0 ||
				len(state.Grants) != 0 || len(state.Claims) != 0 || h.reads != 0 || h.proofs != 0 {
				t.Error("unexpected startup effects")
			}
		}()
		if c != nil {
			defer c.Close()
		}
		want := []string{"prepare", "bind", "broker-restored", "slot-protected", "attempts", "restored", "published"}
		switch name {
		case "existing-broker":
			want = nil
			if !errors.Is(err, fleet.ErrRulingsUnavailable) || c != nil ||
				host.broker != prior || host.fixedController != nil || len(host.fixedPeers) != 0 {
				t.Fatalf("existing=%p host=%p controller=%p err=%v", prior, host.broker, c, err)
			}
		case "failed-restore":
			want = want[:len(want)-2]
			if err == nil || !strings.Contains(err.Error(), "list private attempts") || c != nil ||
				host.broker != nil || host.fixedController != nil || len(host.fixedPeers) != 0 {
				t.Fatalf("failed restore published broker=%p controller=%p err=%v", host.broker, c, err)
			}
		default:
			if err != nil {
				t.Fatal(err)
			}
			if bound == nil || !bound.Ruled() || host.broker != bound || host.fixedController != c ||
				c.Broker != bound {
				t.Fatalf("bound=%p host=%p controller broker=%p", bound, host.broker, c.Broker)
			}
			if !c.Managed.Ruled() || c.Managed.PoolCommands != bound || c.Shell.PoolCommands != bound {
				t.Fatal("managed or shell pool does not share the ruled broker")
			}
			if len(host.fixedPeers) != 1 {
				t.Fatalf("published peers=%d", len(host.fixedPeers))
			}
			// CommandRuns keeps its pool private. Compare identity without submitting work.
			pools := reflect.ValueOf(c.Commands).Elem().FieldByName("cfg").FieldByName("Pools")
			if !pools.Elem().Equal(reflect.ValueOf(c.Managed)) {
				t.Fatal("ordinary commands bypass managed ingress")
			}
			if err := c.Commands.Resume(ctx); err != nil {
				t.Fatal(err)
			}
			order = append(order, "published")
			t.Logf("ruled broker=%p ordinary command ingress=%p state=%s", bound, c.Managed, h.State)
		}
		if !slices.Equal(order, want) {
			t.Fatalf("restore order=%v want %v", order, want)
		}
		t.Logf("restore order=%v existing=%p bound=%p published=%p", order, prior, bound, host.broker)
		return bound
	}
	t.Run("fresh", func(t *testing.T) { run(t, "fresh") })
	t.Run("existing-broker", func(t *testing.T) { run(t, "existing-broker") })
	t.Run("failed-restore", func(t *testing.T) { run(t, "failed-restore") })
	t.Run("restart", func(t *testing.T) {
		first := run(t, "fresh")
		second := run(t, "restart")
		if first == second {
			t.Fatal("restart reused closed broker")
		}
		t.Logf("shutdown broker=%p reconstructed broker=%p", first, second)
	})
}
