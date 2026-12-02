package enginehost

import (
	"errors"
	"maps"
	"os"
	"os/exec"
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/fleettest"
	"github.com/joshsymonds/orrery/internal/holderhost"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/waittest"
)

// unreachableRig is a controller whose host b is the relay fleet's host b: an agent that runs b's holders under b's
// environment and the fake claude. The controller runs the fake claude too. The store and the writer outlive the managers
// a test starts over them, as a restarted orreryd's store does.
type unreachableRig struct {
	s      *store.Store
	path   string
	writer *Writer
	// applier applies the writer's batches to s, and signals each one, so a test waits on the store rather than a clock.
	applier *noExitApplier
	// stateA is the state directory of the controller. The state directory of b is fleet.StateDirs["b"].
	stateA string
	fleet  *fleettest.Fleet
}

// newUnreachableRig starts the fleet of host b, and returns the rig over a new store.
func newUnreachableRig(t *testing.T) unreachableRig {
	t.Helper()
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Fatalf("find sh: %v", err)
	}
	fleet := startNodeFleet(t, sh)
	s, path := openStore(t)
	applier := &noExitApplier{store: s, signal: make(chan struct{}, 1)}
	writer := NewWriter(WriterConfig{Applier: applier})
	startRun(t, writer)
	return unreachableRig{
		s: s, path: path, writer: writer, applier: applier, stateA: holderRoot(t), fleet: fleet,
	}
}

// manager returns a controller manager over the rig's store that names b as its other host, and whose notices go to
// notifier, or nowhere when notifier is nil. Its Close runs at the end of the test.
func (r unreachableRig) manager(t *testing.T, notifier NoticeSink) *Manager {
	t.Helper()
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Fatalf("find sh: %v", err)
	}
	m := NewManager(Config{
		Shell:    sh,
		Claude:   fakeClaudePath(t),
		Environ:  []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir()},
		StateDir: r.stateA,
		HostName: "a",
		Hosts:    map[string]holderhost.Host{"b": r.fleet.Holders["b"]},
		Writer:   r.writer,
		Now:      fixedClock,
		Store:    r.s,
		Notifier: notifier,
	})
	t.Cleanup(m.Close)
	return m
}

// startReplied starts a session as req describes on m, and waits until its first reply is stored.
func startReplied(t *testing.T, rig unreachableRig, m *Manager, req StartRequest) string {
	t.Helper()
	id, err := m.Start(t.Context(), req)
	if err != nil {
		t.Fatalf("Start on %q: %v", req.Host, err)
	}
	waitHistory(t, engineOf(m), rig.path, id, "the first reply block", func(h store.EngineHistory) bool {
		return hasBlock(t, h, "fake reply 1")
	})
	return id
}

// engineRowsOf returns the engine rows of ids, by id, and fails the test when one cannot be read.
func engineRowsOf(t *testing.T, s *store.Store, ids ...string) map[string]store.EngineRow {
	t.Helper()
	rows := make(map[string]store.EngineRow, len(ids))
	for _, id := range ids {
		row, err := s.EngineSession(t.Context(), id)
		if err != nil {
			t.Fatalf("engine row %s: %v", id, err)
		}
		rows[id] = row
	}
	return rows
}

// requireRows checks that the rows read after are the rows read before, each unchanged.
func requireRows(t *testing.T, before, after map[string]store.EngineRow) {
	t.Helper()
	if !maps.Equal(before, after) {
		t.Fatalf("engine rows changed:\nbefore %+v\nafter  %+v", before, after)
	}
}

// TestNodeUnreachableRefusedHostRefusesStartAndSay takes b down, so that its agent refuses every dial. Its live session is
// interrupted by its host's absence, and each session on b reads unreachable once the clock passes OfflineAfter. Nothing
// on b starts or moves while the controller's own host goes on.
func TestNodeUnreachableRefusedHostRefusesStartAndSay(t *testing.T) {
	t.Parallel()
	rig := newUnreachableRig(t)
	m := rig.manager(t, nil)

	liveDir := t.TempDir()
	live := startReplied(t, rig, m, StartRequest{Dir: liveDir, Prompt: nodePrompt, Host: "b"})
	stopped := startReplied(t, rig, m, StartRequest{Dir: t.TempDir(), Prompt: nodePrompt, Host: "b"})
	if err := m.Stop(t.Context(), stopped); err != nil {
		t.Fatalf("Stop of the session on b: %v", err)
	}
	local := startReplied(t, rig, m, StartRequest{Dir: t.TempDir(), Prompt: nodePrompt})
	if err := m.Stop(t.Context(), local); err != nil {
		t.Fatalf("Stop of the session on the controller: %v", err)
	}

	// b's agent stops, and its relay refuses each dial. The live session's link to its holder ends with the host, so the
	// session is stored interrupted by its host's absence.
	rig.fleet.StopAgent(t, "b")
	waitApplied(t, rig.applier, "the live session interrupted by its host's absence", func(op store.EngineOp) bool {
		set, ok := op.(store.EngineSet)
		return ok && set.ID == live && set.Changes.State != nil && *set.Changes.State == stateInterrupted
	})
	before := engineRowsOf(t, rig.s, live, stopped)
	rig.fleet.WaitReach(t, "b", false)

	// The controller's own host completes meanwhile: a Say to its stopped session, and a Start of a new session.
	if err := m.Say(t.Context(), SayRequest{ID: local, Text: "again"}); err != nil {
		t.Fatalf("Say on the controller's own host while b is down: %v", err)
	}
	waitHistory(t, engineOf(m), rig.path, local, "the reply to the Say on the controller",
		func(h store.EngineHistory) bool {
			return hasBlock(t, h, "fake reply 2")
		})
	startReplied(t, rig, m, StartRequest{Dir: t.TempDir(), Prompt: nodePrompt})

	// Now that b reads unreachable, a Say to the stopped session on b is refused before its resume reaches b.
	if err := m.Say(t.Context(), SayRequest{ID: stopped, Text: "again"}); !errors.Is(err, ErrHostUnreachable) {
		t.Fatalf("Say to the stopped session on b = %v, want an error matching ErrHostUnreachable", err)
	}

	// Each session on b reads unreachable, and the controller's own session reads reachable, each on its own host.
	for _, id := range []string{live, stopped} {
		got, err := m.Reach(t.Context(), id)
		if err != nil {
			t.Fatalf("Reach of session %s: %v", id, err)
		}
		if got.Host != "b" || got.Reachable {
			t.Fatalf("Reach of session %s = %+v, want host b unreachable", id, got)
		}
	}
	got, err := m.Reach(t.Context(), local)
	if err != nil {
		t.Fatalf("Reach of the controller's session: %v", err)
	}
	if got.Host != "a" || !got.Reachable {
		t.Fatalf("Reach of the controller's session = %+v, want host a reachable", got)
	}

	// No Start on b succeeds, and nothing is stored for it.
	const refused = "fedcba9876543210fedcba9876543210"
	_, startErr := m.Start(t.Context(), StartRequest{ID: refused, Dir: t.TempDir(), Prompt: nodePrompt, Host: "b"})
	if !errors.Is(startErr, ErrHostUnreachable) {
		t.Fatalf("Start on b while it is unreachable = %v, want an error matching ErrHostUnreachable", startErr)
	}
	if _, err := rig.s.EngineSession(t.Context(), refused); !errors.Is(err, store.ErrNoEngineSession) {
		t.Fatalf("row of the refused Start = %v, want none stored", err)
	}

	// A Say to a session on b fails, and each session stays where it was: its row is unchanged, and no holder of it is on the
	// controller.
	for _, id := range []string{live, stopped} {
		if err := m.Say(t.Context(), SayRequest{ID: id, Text: "again"}); !errors.Is(err, ErrHostUnreachable) {
			t.Fatalf("Say to session %s on b = %v, want an error matching ErrHostUnreachable", id, err)
		}
	}
	requireRows(t, before, engineRowsOf(t, rig.s, live, stopped))
	requireDirGone(t, holderDir(t, rig.stateA, live))
	requireDirGone(t, holderDir(t, rig.stateA, stopped))

	// The live session keeps its process and its holder on b.
	requireProcessRunning(t, fakePID(t, liveDir))
	if _, err := os.Stat(holderDir(t, rig.fleet.StateDirs["b"], live)); err != nil {
		t.Fatalf("holder of the live session on b: %v", err)
	}

	// The controller's own host still starts a session while b is unreachable.
	startReplied(t, rig, m, StartRequest{Dir: t.TempDir(), Prompt: nodePrompt})
}

// TestNodeUnreachableControllerStartedWhileDownReAdopts starts a controller while b is unreachable. It leaves b's sessions and
// the row of a host this controller does not run sessions on unsettled and unresumed. When b returns, it re-adopts b's sessions
// at their stored offsets, and each line is stored once.
func TestNodeUnreachableControllerStartedWhileDownReAdopts(t *testing.T) {
	t.Parallel()
	rig := newUnreachableRig(t)
	first := rig.manager(t, nil)
	doneDir, stallDir := t.TempDir(), t.TempDir()
	done := startReplied(t, rig, first, StartRequest{Dir: doneDir, Prompt: nodePrompt, Host: "b"})
	stalled, err := first.Start(t.Context(), StartRequest{Dir: stallDir, Prompt: "STALL", Host: "b"})
	if err != nil {
		t.Fatalf("Start of the stalled session on b: %v", err)
	}
	waitHistory(t, engineOf(first), rig.path, stalled, "the stalled block's unfinished text",
		func(h store.EngineHistory) bool {
			return len(h.Unfinished) == 1
		})
	donePID, stallPID := fakePID(t, doneDir), fakePID(t, stallDir)
	first.Close()
	requireProcessRunning(t, donePID)
	requireProcessRunning(t, stallPID)

	// b goes down while no controller runs. A row also names a host this controller does not run sessions on.
	rig.fleet.StopAgent(t, "b")
	rig.fleet.WaitReach(t, "b", false)
	const unknown = "00112233445566778899aabbccddeeff"
	if err := rig.writer.Commit(t.Context(), unknown, store.EngineAdd{
		ID: unknown, Dir: t.TempDir(), State: "working", Kind: store.KindEngine, Host: "c",
	}); err != nil {
		t.Fatalf("store the row of host c: %v", err)
	}
	ids := []string{done, stalled, unknown}
	before := engineRowsOf(t, rig.s, ids...)

	sink := &fakeSink{}
	down := rig.manager(t, sink)
	if err := down.Reconcile(t.Context()); err != nil {
		t.Fatalf("Reconcile while b is unreachable: %v", err)
	}
	requireRows(t, before, engineRowsOf(t, rig.s, ids...))
	requireProcessRunning(t, donePID)
	requireProcessRunning(t, stallPID)
	if live := down.Live(); len(live) != 0 {
		t.Fatalf("sessions live while b is unreachable: %v, want none", live)
	}
	if got := sink.got(); len(got) != 0 {
		t.Fatalf("notices while b is unreachable = %+v, want none", got)
	}
	if n := stdinLinesWith(t, stallDir, resumePrompt); n != 0 {
		t.Fatalf("the stalled session was resumed while b is unreachable: %d resume prompts", n)
	}
	if n := countRows(t, rig.path, "engine_text"); n != 1 {
		t.Fatalf("unfinished text rows while b is unreachable = %d, want the stalled block's 1", n)
	}
	reach, err := down.Reach(t.Context(), done)
	if err != nil {
		t.Fatalf("Reach of session %s while b is unreachable: %v", done, err)
	}
	if reach.Host != "b" || reach.Reachable {
		t.Fatalf("Reach of session %s while b is unreachable = %+v, want host b unreachable", done, reach)
	}
	reach, err = down.Reach(t.Context(), unknown)
	if err != nil {
		t.Fatalf("Reach of the row of host c: %v", err)
	}
	if reach.Host != "c" || reach.Reachable {
		t.Fatalf("Reach of the row of host c = %+v, want host c unreachable", reach)
	}

	// b returns. Its first report after the silence is its return, and the controller re-adopts b's sessions on its own.
	rig.fleet.RestartAgent(t, "b")
	waittest.Until(t, nil, "the controller re-adopts the sessions on b", func() bool {
		live := down.Live()
		return slices.Contains(live, done) && slices.Contains(live, stalled)
	})
	requireProcessRunning(t, donePID)
	requireProcessRunning(t, stallPID)
	requireRows(t, before, engineRowsOf(t, rig.s, ids...))
	if got := sink.got(); len(got) != 0 {
		t.Fatalf("notices after the re-adoption = %+v, want none", got)
	}
	if n := stdinLinesWith(t, stallDir, resumePrompt); n != 0 {
		t.Fatalf("the stalled session was resumed after the re-adoption: %d resume prompts", n)
	}

	// The re-adopted session answers, and its earlier reply is not stored again.
	if err := down.Say(t.Context(), SayRequest{ID: done, Text: "again"}); err != nil {
		t.Fatalf("Say to the re-adopted session on b: %v", err)
	}
	waitHistory(t, engineOf(down), rig.path, done, "the second reply block", func(h store.EngineHistory) bool {
		return hasBlock(t, h, "fake reply 2")
	})
	requireBlocks(t, rig.path, done, "fake reply 1", "fake reply 2")
	if n := countRows(t, rig.path, "engine_text"); n != 1 {
		t.Fatalf("unfinished text rows after the re-adoption = %d, want the stalled block's 1", n)
	}
}
