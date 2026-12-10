package enginehost

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/fleettest"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/holderhost"
	"github.com/joshsymonds/orrery/internal/store"
)

// reattachRig is a controller whose host b is the fleet's host b, an agent that runs b's holders under b's environment
// and the fake claude. The store and the writer outlive the managers a test starts over them, as a restarted orreryd's
// store does.
type reattachRig struct {
	s      *store.Store
	path   string
	writer *Writer
	// claude is the controller's claude, which does not exist, so no session of the controller can run on it.
	claude string
	// stateA is the state directory of the controller. The state directory of b is fleet.StateDirs["b"].
	stateA string
	fleet  *fleettest.Fleet
}

// newReattachRig starts the fleet of host b, and returns the rig over a new store. The controller's claude does not
// exist, so no session of the controller can run.
func newReattachRig(t *testing.T) reattachRig {
	t.Helper()
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Fatalf("find sh: %v", err)
	}
	fleet := startNodeFleet(t, sh)
	claude := filepath.Join(t.TempDir(), "no-claude")
	if _, err := os.Stat(claude); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the controller's claude %s exists or cannot be checked: %v, want it absent", claude, err)
	}
	s, path := openStore(t)
	writer := NewWriter(WriterConfig{Applier: s})
	startRun(t, writer)
	return reattachRig{s: s, path: path, writer: writer, claude: claude, stateA: holderRoot(t), fleet: fleet}
}

// manager returns a controller manager over the rig's store that names b as its other host. Its Close runs at the end
// of the test.
func (r reattachRig) manager(t *testing.T) *Manager {
	t.Helper()
	return r.managerLogging(t, nil)
}

// managerLogging is manager with its diagnostics sent to logger, or discarded when logger is nil.
func (r reattachRig) managerLogging(t *testing.T, logger *slog.Logger) *Manager {
	t.Helper()
	return r.managerWith(t, logger, nil)
}

// managerNotifying is manager with its owner notices sent to sink.
func (r reattachRig) managerNotifying(t *testing.T, sink NoticeSink) *Manager {
	t.Helper()
	return r.managerWith(t, nil, sink)
}

// managerWith is manager with its diagnostics sent to logger, or discarded when logger is nil, and its owner notices sent to
// sink, or sent nowhere when sink is nil.
func (r reattachRig) managerWith(t *testing.T, logger *slog.Logger, sink NoticeSink) *Manager {
	t.Helper()
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Fatalf("find sh: %v", err)
	}
	m := newHostedManager(t, Config{
		Shell:    sh,
		Claude:   r.claude,
		Environ:  []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir()},
		StateDir: r.stateA,
		HostName: "a",
		Hosts:    map[string]holderhost.Host{"b": r.fleet.Holders["b"]},
		Writer:   r.writer,
		Now:      fixedClock,
		Store:    r.s,
		Logger:   logger,
		Notifier: sink,
	})
	t.Cleanup(m.Close)
	return m
}

// endOnB stops the session id on b at the end of the test, so no holder the test leaves running outlives it. The agent
// serves until the test's cleanups have run, so the stop reaches it.
func (r reattachRig) endOnB(t *testing.T, id string) {
	t.Helper()
	t.Cleanup(func() {
		err := r.fleet.Holders["b"].Stop(context.WithoutCancel(t.Context()), id)
		if err != nil && !errors.Is(err, holder.ErrGone) {
			t.Errorf("stop session %s on b: %v", id, err)
		}
	})
}

// requireBlocks checks that the finished blocks stored for id are exactly texts, each once and in order.
func requireBlocks(t *testing.T, path, id string, texts ...string) {
	t.Helper()
	if got := blockTexts(t, historyOf(t, path, id)); !slices.Equal(got, texts) {
		t.Fatalf("finished blocks of %s = %q, want %q, each once", id, got, texts)
	}
}

func TestNodeReattachSessionOutlivesControllerRestart(t *testing.T) {
	t.Parallel()
	rig := newReattachRig(t)
	first := rig.manager(t)
	dir := t.TempDir()
	id, err := first.Start(t.Context(), StartRequest{Dir: dir, Prompt: nodePrompt, Host: "b"})
	if err != nil {
		t.Fatalf("Start on b: %v", err)
	}
	rig.endOnB(t, id)
	waitHistory(t, engineOf(first), rig.path, id, "the first reply block", func(h store.EngineHistory) bool {
		return hasBlock(t, h, "fake reply 1")
	})
	pid := fakePID(t, dir)
	waitUntil(t, engineOf(first), "the first turn's end stored as the row's done state", func() bool {
		row, err := rig.s.EngineSession(t.Context(), id)
		return err == nil && row.State == "done"
	})

	first.Close()

	requireProcessRunning(t, pid)
	requireEngineRows(t, rig.s, map[string]restartRow{id: {state: "done"}})

	second := rig.manager(t)
	if err := second.Reconcile(t.Context()); err != nil {
		t.Fatalf("Reconcile of the new controller: %v", err)
	}
	requireProcessRunning(t, pid)
	if !slices.Contains(second.Live(), id) {
		t.Fatalf("session %s is not live after Reconcile: live %v", id, second.Live())
	}
	requireEngineRows(t, rig.s, map[string]restartRow{id: {state: "done"}})

	if err := second.Say(t.Context(), SayRequest{ID: id, Text: "again"}); err != nil {
		t.Fatalf("Say to the re-adopted session on b: %v", err)
	}
	waitHistory(t, engineOf(second), rig.path, id, "the second reply block", func(h store.EngineHistory) bool {
		return hasBlock(t, h, "fake reply 2")
	})
	requireProcessRunning(t, pid)
	requireBlocks(t, rig.path, id, "fake reply 1", "fake reply 2")
}

func TestNodeReattachSessionOutlivesDroppedLink(t *testing.T) {
	t.Parallel()
	rig := newReattachRig(t)
	m := rig.manager(t)
	dir := t.TempDir()
	id, err := m.Start(t.Context(), StartRequest{Dir: dir, Prompt: nodePrompt, Host: "b"})
	if err != nil {
		t.Fatalf("Start on b: %v", err)
	}
	rig.endOnB(t, id)
	waitHistory(t, engineOf(m), rig.path, id, "the first reply block", func(h store.EngineHistory) bool {
		return hasBlock(t, h, "fake reply 1")
	})
	pid := fakePID(t, dir)
	followed := rig.fleet.Deliveries(t, "b", "follow")

	// The Take stream of b drops, and the controller's follow of the session is handed to b again over the new Take.
	rig.fleet.DropTake(t, "b")
	rig.fleet.AwaitDeliveries(t, "b", "follow", followed+1)

	requireProcessRunning(t, pid)
	if err := m.Say(t.Context(), SayRequest{ID: id, Text: "again"}); err != nil {
		t.Fatalf("Say over the re-attached link to b: %v", err)
	}
	waitHistory(t, engineOf(m), rig.path, id, "the second reply block", func(h store.EngineHistory) bool {
		return hasBlock(t, h, "fake reply 2")
	})
	waitUntil(t, engineOf(m), "the second turn's end stored as the row's done state", func() bool {
		row, err := rig.s.EngineSession(t.Context(), id)
		return err == nil && row.State == "done"
	})
	requireProcessRunning(t, pid)
	requireEngineRows(t, rig.s, map[string]restartRow{id: {state: "done"}})
	requireBlocks(t, rig.path, id, "fake reply 1", "fake reply 2")
}

func TestNodeReattachEndedSessionIsDrainedAfterRestart(t *testing.T) {
	t.Parallel()
	rig := newReattachRig(t)
	first := rig.manager(t)
	dir := t.TempDir()
	id, err := first.Start(t.Context(), StartRequest{Dir: dir, Prompt: nodePrompt, Host: "b"})
	if err != nil {
		t.Fatalf("Start on b: %v", err)
	}
	waitHistory(t, engineOf(first), rig.path, id, "the first reply block", func(h store.EngineHistory) bool {
		return hasBlock(t, h, "fake reply 1")
	})
	pid := fakePID(t, dir)

	first.Close()
	requireProcessRunning(t, pid)
	// The session's holder on b ends while no controller attaches to it.
	if err := rig.fleet.Holders["b"].Stop(t.Context(), id); err != nil {
		t.Fatalf("Stop of the session on b: %v", err)
	}
	requireGone(t, pid)

	// A drain that failed would log a warning, and the holder would be cleared all the same, so the warnings are checked.
	var warnings bytes.Buffer
	warn := slog.New(slog.NewTextHandler(&warnings, &slog.HandlerOptions{Level: slog.LevelWarn}))
	second := rig.managerLogging(t, warn)
	if err := second.Reconcile(t.Context()); err != nil {
		t.Fatalf("Reconcile of the new controller: %v", err)
	}
	// The session's follow settles with its holder's end once it is taken, and the session is drained when that settlement
	// reaches its pump, which can be after Reconcile returns. So the drain is waited for, and the warnings are checked after it.
	holderPath := holderDir(t, rig.fleet.StateDirs["b"], id)
	drained := "the ended session drained: its row done, not live, and its holder directory gone"
	waitUntil(t, engineOf(second), drained, func() bool {
		row, err := rig.s.EngineSession(t.Context(), id)
		if err != nil || row.State != "done" || slices.Contains(second.Live(), id) {
			return false
		}
		_, statErr := os.Lstat(holderPath)
		return errors.Is(statErr, os.ErrNotExist)
	})
	if got := warnings.String(); got != "" {
		t.Fatalf("Reconcile of the ended session logged warnings:\n%s", got)
	}
	requireEngineRows(t, rig.s, map[string]restartRow{id: {state: "done"}})
	requireBlocks(t, rig.path, id, "fake reply 1")
}

func TestNodeReattachUnreachableHostLeavesSessionAlone(t *testing.T) {
	t.Parallel()
	rig := newReattachRig(t)
	first := rig.manager(t)
	dir := t.TempDir()
	id, err := first.Start(t.Context(), StartRequest{Dir: dir, Prompt: "STALL", Host: "b"})
	if err != nil {
		t.Fatalf("Start on b: %v", err)
	}
	rig.endOnB(t, id)
	waitHistory(
		t,
		engineOf(first),
		rig.path,
		id,
		"the stalled block's unfinished text",
		func(h store.EngineHistory) bool {
			return len(h.Unfinished) == 1
		},
	)
	pid := fakePID(t, dir)

	first.Close()
	requireProcessRunning(t, pid)

	// The controller restarts while b cannot be reached, so its holders cannot be listed.
	rig.fleet.StopAgent(t, "b")
	rig.fleet.WaitReach(t, "b", false)
	down := rig.manager(t)
	if err := down.Reconcile(t.Context()); err != nil {
		t.Fatalf("Reconcile while b is unreachable: %v", err)
	}
	// down watches b's reach, and would re-adopt the session as soon as b reads reachable, racing the next controller for the
	// one follow the session has. It is closed here, as the controller it stands for has stopped.
	down.Close()
	requireProcessRunning(t, pid)
	requireEngineRows(t, rig.s, map[string]restartRow{id: {state: "working"}})
	if n := countRows(t, rig.path, "engine_text"); n != 1 {
		t.Fatalf("unfinished text rows while b is unreachable = %d, want the stalled block's 1", n)
	}

	// b is reachable again, so the next controller re-adopts the session.
	rig.fleet.RestartAgent(t, "b")
	up := rig.manager(t)
	if err := up.Reconcile(t.Context()); err != nil {
		t.Fatalf("Reconcile once b is reachable: %v", err)
	}
	requireProcessRunning(t, pid)
	if !slices.Contains(up.Live(), id) {
		t.Fatalf("session %s is not live after Reconcile once b is reachable: live %v", id, up.Live())
	}
	requireEngineRows(t, rig.s, map[string]restartRow{id: {state: "working"}})
}
