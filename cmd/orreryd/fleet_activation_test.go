package main

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleetinstall"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/store"
)

// stopRecordingSessions stands in for the manager of sessions. The regression stops a step, which stops its session through
// Stop, and the other methods are never reached.
type stopRecordingSessions struct {
	mu      sync.Mutex
	stopped []string
}

func (s *stopRecordingSessions) StartStep(context.Context, enginehost.StepSession) error {
	return errors.New("stopRecordingSessions: StartStep is not used")
}

func (s *stopRecordingSessions) Interrupt(context.Context, string) error {
	return errors.New("stopRecordingSessions: Interrupt is not used")
}

func (s *stopRecordingSessions) Continue(context.Context, string, enginehost.StepPrompt) error {
	return errors.New("stopRecordingSessions: Continue is not used")
}

func (s *stopRecordingSessions) Release(context.Context, string) error {
	return errors.New("stopRecordingSessions: Release is not used")
}

// Stop records the id of the session it stops.
func (s *stopRecordingSessions) Stop(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stopped = append(s.stopped, id)
	return nil
}

func (s *stopRecordingSessions) stoppedIDs() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.stopped)
}

// TestFleetActivationStepsUseSuppliedWriterAndSessions checks that the activated fleet's steps consume the writer and the
// sessions the daemon supplies at construction. Stopping an open step stops its session through the sessions and stores
// the step's end through the writer, so both ports reach a stored end.
func TestFleetActivationStepsUseSuppliedWriterAndSessions(t *testing.T) {
	ctx := t.Context()
	h := productionFixture(t)
	stagingCheck(t, os.Mkdir(filepath.Join(h.State, "fleet"), 0700))
	writer := enginehost.NewWriter(enginehost.WriterConfig{Applier: h.state.Store})
	runCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	done := make(chan struct{})
	go func() {
		defer close(done)
		writer.Run(runCtx)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	sessions := &stopRecordingSessions{}
	const id = "supplied-port-step"
	stamp := time.Unix(1_800_000_000, 0)
	if err := h.state.Store.ApplyEngine(ctx, []store.EngineOp{store.StepAdd{
		ID: id, Agent: "implementer", Prompt: "synthetic step " + id, Workspace: "/supplied/synthetic-repo",
		Revision: "supplied-revision", ReadOnly: true,
	}}, stamp); err != nil {
		t.Fatalf("add the open step: %v", err)
	}
	logger := slog.New(slog.DiscardHandler)
	ports := fleetPorts{writer: writer, sessions: sessions}
	open := func(call context.Context, s ControllerState, conn ProductionConnections) (ControllerServices, error) {
		return productionController(call, s, conn, h.executable)
	}
	daemon := newSessionHost(logger)
	c, err := activateFleet(ctx, daemon, open, h.state, h.connections, fleetStartupRuled(logger, ports))
	stagingCheck(t, err)
	defer c.Close()
	if err := c.Steps.Stop(ctx, id); err != nil {
		t.Fatalf("stop the open step through the activated fleet's steps: %v", err)
	}
	if got := sessions.stoppedIDs(); !slices.Equal(got, []string{id}) {
		t.Fatalf("sessions stopped %q, want the step's session %q through the supplied sessions", got, id)
	}
	row, err := c.Steps.Status(ctx, id)
	if err != nil || row.End == "" {
		t.Fatalf("step %s after stop: end=%q err=%v, want its end stored through the supplied writer", id, row.End, err)
	}
}

// TestFleetR9_ActivationTakesInjectedRuntime checks that the test seam of the daemon's fleet opener hands its release to
// the controller, which then verifies that release and not the installed profile's. The state is one that is not legacy,
// so the controller reads the release before anything else, and the injected failure is what the opener returns.
func TestFleetR9_ActivationTakesInjectedRuntime(t *testing.T) {
	h := productionFixture(t)
	failed := errors.New("injected release")
	opts := options{fleetRuntime: &fleetRuntimeSeam{
		executable: h.executable,
		release: func(context.Context) (fleetinstall.RuntimeRelease, error) {
			return fleetinstall.RuntimeRelease{}, failed
		},
	}}
	_, err := controllerOpenerOf(opts)(t.Context(), h.state, ProductionConnections{})
	if !errors.Is(err, failed) {
		t.Fatalf("opener with an injected release = %v, want the injected release's failure", err)
	}
}

func TestFleetR9_Activation(t *testing.T) {
	t.Run("refuses missing inputs before construction", testActivationRefusals)
	t.Run("regular setup publishes once", testActivationRegular)
}

func testActivationRefusals(t *testing.T) {
	ctx := t.Context()
	h := productionFixture(t)
	valid := h.state
	cases := []struct {
		name   string
		daemon bool
		state  func(*ControllerState)
		ruled  func(*enginehost.RuledControllerConfig)
		broker bool
	}{
		{name: "nil daemon", daemon: false},
		{name: "nil store", daemon: true, state: func(s *ControllerState) { s.Store = nil }},
		{name: "nil clock", daemon: true, state: func(s *ControllerState) { s.Clock = nil }},
		{name: "relative state dir", daemon: true, state: func(s *ControllerState) { s.StateDir = "relative" }},
		{name: "nil getenv", daemon: true, state: func(s *ControllerState) { s.Getenv = nil }},
		{name: "nil host resolver", daemon: true, state: func(s *ControllerState) { s.Hosts = nil }},
		{name: "nil relay", daemon: true, state: func(s *ControllerState) { s.Relay = nil }},
		{name: "foreign broker store", daemon: true, ruled: func(r *enginehost.RuledControllerConfig) {
			r.Broker.Store = new(store.Store)
		}},
		{name: "foreign broker clock", daemon: true, ruled: func(r *enginehost.RuledControllerConfig) {
			r.Broker.Clock = valid.Clock
		}},
		{name: "legacy broker already published", daemon: true, broker: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			state := valid
			if c.state != nil {
				c.state(&state)
			}
			ruled := enginehost.RuledControllerConfig{}
			if c.ruled != nil {
				c.ruled(&ruled)
			}
			var daemon *sessionHost
			if c.daemon {
				daemon = newSessionHost(slog.New(slog.DiscardHandler))
			}
			if daemon != nil && c.broker {
				daemon.broker = new(grants.Broker)
			}
			opened := false
			open := func(call context.Context, s ControllerState, conn ProductionConnections) (ControllerServices, error) {
				opened = true
				return NewProductionController(call, s, conn)
			}
			out, err := activateFleet(ctx, daemon, open, state, h.connections, ruled)
			if err == nil || out != nil || opened {
				t.Fatalf("accepted %s: err=%v opened=%v", c.name, err, opened)
			}
			if daemon != nil && (daemon.fixedController != nil || daemon.fixedPeers != nil) {
				t.Fatalf("published fleet ports after refusing %s", c.name)
			}
		})
	}
}

func testActivationRegular(t *testing.T) {
	ctx := t.Context()
	h := productionFixture(t)
	stagingCheck(t, os.Mkdir(filepath.Join(h.State, "fleet"), 0700))
	open := func(call context.Context, s ControllerState, conn ProductionConnections) (ControllerServices, error) {
		return productionController(call, s, conn, h.executable)
	}
	daemon := newSessionHost(slog.New(slog.DiscardHandler))
	c, err := activateFleet(ctx, daemon, open, h.state, h.connections, enginehost.RuledControllerConfig{})
	stagingCheck(t, err)
	defer c.Close()
	if daemon.broker == nil || daemon.fixedController != c || shellConfig(daemon).Pools != c.Shell ||
		daemon.pools != c.Managed || daemon.steps != c.Steps || daemon.fleetWarden != c.Fleet ||
		!enginehost.FleetRuled(daemon.pools) || len(daemon.fixedPeers) != 1 {
		t.Fatal("daemon published inconsistent fleet ports")
	}
	if _, err := activateFleet(
		ctx,
		daemon,
		open,
		h.state,
		h.connections,
		enginehost.RuledControllerConfig{},
	); err == nil {
		t.Fatal("second activation accepted after the broker was published")
	}
	t.Logf("activated fleet ports once with %d fixed peer(s); second activation refused", len(daemon.fixedPeers))
}

// TestFleetPrivateRootEnsuredPrivate checks that the start creates the fleet's private root under the state directory,
// mode 0700, before the managed executor binds it, and that an existing root is never chmodded: an insecure root is left
// as it is, so the executor's own check refuses it.
func TestFleetPrivateRootEnsuredPrivate(t *testing.T) {
	state := t.TempDir()
	if err := os.Chmod(state, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := ensureFleetPrivateRoot(state); err != nil {
		t.Fatalf("ensure the private root of a new state directory: %v", err)
	}
	root := filepath.Join(state, "fleet")
	info, err := os.Stat(root)
	if err != nil || !info.IsDir() || info.Mode().Perm() != 0o700 {
		t.Fatalf("private root %s = %v, %v; want a 0700 directory", root, info, err)
	}

	insecure := t.TempDir()
	if err := os.Chmod(insecure, 0o700); err != nil {
		t.Fatal(err)
	}
	existing := filepath.Join(insecure, "fleet")
	if err := os.Mkdir(existing, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := ensureFleetPrivateRoot(insecure); err != nil {
		t.Fatalf("ensure over an existing root: %v", err)
	}
	info, err = os.Stat(existing)
	if err != nil || info.Mode().Perm() != 0o755 {
		t.Fatalf("existing root %s mode = %v, %v; want it left at 0755", existing, info, err)
	}
}

// TestFleetEvidenceBindsLate checks that the activated warden's captures and gatherers, which startEvidence builds after the
// fleet is activated, are reached through lateEvidence safely: a ruling that asks before they are bound is refused with an
// error and calls no nil runner, and once they are bound a ruling reaches the captures.
func TestFleetEvidenceBindsLate(t *testing.T) {
	ctx := t.Context()
	var late lateEvidence
	if err := late.Cancel(ctx, "capture-1", "reason"); !errors.Is(err, errEvidenceUnbound) {
		t.Fatalf("cancel before binding = %v, want the unbound refusal", err)
	}
	if err := late.Ask(ctx, "epic-1", []string{"brief-1"}, "question"); !errors.Is(err, errEvidenceUnbound) {
		t.Fatalf("ask before binding = %v, want the unbound refusal", err)
	}
	captures := enginehost.NewCaptures(enginehost.CapturesConfig{})
	late.bind(captures, nil)
	if err := late.Cancel(ctx, "capture-1", "reason"); !errors.Is(err, enginehost.ErrCaptureNotUnderWay) {
		t.Fatalf("cancel after binding = %v, want the bound captures' answer", err)
	}
	if err := late.Ask(ctx, "epic-1", []string{"brief-1"}, "question"); !errors.Is(err, errEvidenceUnbound) {
		t.Fatalf("ask with unbound gatherers = %v, want the unbound refusal", err)
	}
}

// TestFleetWardenHasDaemonHome checks that the activated warden is built with the daemon's controller, host resolver,
// environment and a home under the state directory, so its steps can start. Without a home every warden step is refused.
func TestFleetWardenHasDaemonHome(t *testing.T) {
	h := productionFixture(t)
	cfg, err := fleetCutoverInputs(h.state, fleetStartupRuled(slog.New(slog.DiscardHandler), fleetPorts{}))
	if err != nil {
		t.Fatalf("cutover inputs: %v", err)
	}
	watch := cfg.Controller.Watchdog
	if watch.Home == nil {
		t.Fatal("activated warden has no home, so every warden step would be refused")
	}
	if watch.Controller != h.state.Controller {
		t.Fatalf("warden controller = %q, want the daemon's controller %q", watch.Controller, h.state.Controller)
	}
	if watch.Hosts == nil || watch.Getenv == nil {
		t.Fatalf(
			"warden hosts=%v getenv=%v, want the daemon's host resolver and environment",
			watch.Hosts != nil,
			watch.Getenv != nil,
		)
	}
}
