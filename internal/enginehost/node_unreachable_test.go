package enginehost

import (
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/fleetctl"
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
	m := newHostedManager(t, Config{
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

// TestNodeUnreachableQueuedHostCompletesOnReturn takes b down, so that its agent refuses every dial. Each session on b reads
// unreachable once the clock passes OfflineAfter, and stays live. Nothing on b is refused: a Say and a Start on b queue their
// work in b's inbox, and each completes once b returns. The controller's own host goes on meanwhile.
func TestNodeUnreachableQueuedHostCompletesOnReturn(t *testing.T) {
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

	// b's agent stops, and its relay refuses each dial. Its holders keep running, so each session on b stays live: the end
	// watch of a holder waits for b rather than taking b as having left.
	rig.fleet.StopAgent(t, "b")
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

	// A Say to each session on b and a Start on b are queued for b, not refused: each waits for b to answer.
	const queued = "fedcba9876543210fedcba9876543210"
	says := make(chan error, 2)
	for _, id := range []string{live, stopped} {
		go func() { says <- m.Say(t.Context(), SayRequest{ID: id, Text: "again"}) }()
	}
	starts := make(chan error, 1)
	go func() {
		_, err := m.Start(t.Context(), StartRequest{ID: queued, Dir: t.TempDir(), Prompt: nodePrompt, Host: "b"})
		starts <- err
	}()
	select {
	case err := <-says:
		t.Fatalf("a Say on b returned %v while b is down, want it queued for b", err)
	case err := <-starts:
		t.Fatalf("a Start on b returned %v while b is down, want it queued for b", err)
	default:
	}

	// b returns, and each queued call completes with its host's answer.
	rig.fleet.RestartAgent(t, "b")
	for range 2 {
		if err := <-says; err != nil {
			t.Fatalf("a Say on b after its return: %v", err)
		}
	}
	if err := <-starts; err != nil {
		t.Fatalf("a Start on b after its return: %v", err)
	}
	waitHistory(t, engineOf(m), rig.path, queued, "the first reply block of the Start on b",
		func(h store.EngineHistory) bool {
			return hasBlock(t, h, "fake reply 1")
		})
	for _, id := range []string{live, stopped, queued} {
		row, err := rig.s.EngineSession(t.Context(), id)
		if err != nil {
			t.Fatalf("engine row %s: %v", id, err)
		}
		if row.Host != "b" {
			t.Fatalf("row of session %s names host %q, want it to stay on b", id, row.Host)
		}
	}

	// The live session keeps its process and its holder on b, and none of them is on the controller.
	requireProcessRunning(t, fakePID(t, liveDir))
	if _, err := os.Stat(holderDir(t, rig.fleet.StateDirs["b"], live)); err != nil {
		t.Fatalf("holder of the live session on b: %v", err)
	}
	requireDirGone(t, holderDir(t, rig.stateA, live))
	requireDirGone(t, holderDir(t, rig.stateA, stopped))

	// The controller's own host still starts a session while b is up.
	startReplied(t, rig, m, StartRequest{Dir: t.TempDir(), Prompt: nodePrompt})
}

// TestNodeUnreachableControllerStartedWhileDownReAdopts starts a controller while b is unreachable. It leaves b's sessions and
// the row of a host this controller does not run sessions on unsettled and unresumed. It adopts the completed turn offline.
// The stalled turn needs replay from b. When b returns, each line is stored once.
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
	waitUntil(t, engineOf(first), "the completed turn stored at its replay boundary", func() bool {
		row, err := rig.s.EngineSession(t.Context(), done)
		return err == nil && row.State == "done" && row.ReplayFrom == row.Consumed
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
	t.Run("offline-adoption-order", func(t *testing.T) {
		t.Parallel()

		// The host watch takes each session lock before adopting its row. Hold both
		// through the first observation regardless of which row it reads first.
		func() {
			defer down.unlockSession(done, down.lockSession(done))
			defer down.unlockSession(stalled, down.lockSession(stalled))
			if err := down.Reconcile(t.Context()); err != nil {
				t.Fatalf("Reconcile while b is unreachable: %v", err)
			}
			live := down.Live()
			if len(live) != 0 {
				t.Fatalf("sessions live before adoption: %v, want none", live)
			}
			t.Logf("pre-adoption Live=%v", live)
		}()

		// Only the finished turn can go live without replay from b. The stalled
		// turn's follow must wait for its unfinished output before registering.
		if row := before[stalled]; row.ReplayFrom >= row.Consumed {
			t.Fatalf("stalled turn needs replay, got offsets %d..%d", row.ReplayFrom, row.Consumed)
		}
		waittest.Until(t, nil, "completed turn live and stalled turn awaiting replay offline", func() bool {
			return slices.Contains(down.Live(), done) && down.awaitingAttach(stalled)
		})
		live := down.Live()
		if !slices.Equal(live, []string{done}) || down.awaitingAttach(unknown) {
			t.Fatalf("offline Live=%v, want only %s and no adoption of %s", live, done, unknown)
		}
		requireRows(t, before, engineRowsOf(t, rig.s, ids...))
		requireProcessRunning(t, donePID)
		requireProcessRunning(t, stallPID)
		if got := sink.got(); len(got) != 0 {
			t.Fatalf("notices while b is unreachable = %+v, want none", got)
		}
		resumes := stdinLinesWith(t, stallDir, resumePrompt)
		if resumes != 0 {
			t.Fatalf("the stalled session was resumed while b is unreachable: %d resume prompts", resumes)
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
		t.Logf("offline-adoption Live=%v, awaiting replay=[%s], excluded host c session %s", live, stalled, unknown)
		t.Logf("no resume (prompts=%d)", resumes)

		// When b returns, the stalled session can finish replay and go live.
		rig.fleet.RestartAgent(t, "b")
		rig.fleet.WaitReach(t, "b", true)
		waittest.Until(t, nil, "both sessions live after b returns", func() bool {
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
	})
}

// absenceSession is a session on b that the tests of b's absence keep: its id, the directory it runs in and the pid
// of its fake claude.
type absenceSession struct {
	id  string
	dir string
	pid int
}

// absenceIDs returns the session ids of sessions, in order.
func absenceIDs(sessions ...absenceSession) []string {
	ids := make([]string, 0, len(sessions))
	for _, s := range sessions {
		ids = append(ids, s.id)
	}
	return ids
}

// startAbsenceSession starts a session on b in a new directory, waits until its first reply block is stored, and
// returns it.
func startAbsenceSession(t *testing.T, rig unreachableRig, m *Manager) absenceSession {
	t.Helper()
	dir := t.TempDir()
	id := startReplied(t, rig, m, StartRequest{Dir: dir, Prompt: nodePrompt, Host: "b"})
	return absenceSession{id: id, dir: dir, pid: fakePID(t, dir)}
}

// waitDone waits until each session in ids reads done, so that each has ended its turn and its row is settled before
// a test takes b away.
func waitDone(t *testing.T, rig unreachableRig, m *Manager, ids ...string) {
	t.Helper()
	for _, id := range ids {
		waitUntil(t, engineOf(m), "session "+id+" done", func() bool {
			row, err := rig.s.EngineSession(t.Context(), id)
			return err == nil && row.State == "done"
		})
	}
}

// requireKept checks that each session is still live on m, that its fake claude is the process it started, and that no
// resume prompt was sent to it, so none was relaunched or resumed.
func requireKept(t *testing.T, m *Manager, sessions ...absenceSession) {
	t.Helper()
	live := m.Live()
	for _, s := range sessions {
		if !slices.Contains(live, s.id) {
			t.Fatalf("session %s is not live: live %v", s.id, live)
		}
		if pid := fakePID(t, s.dir); pid != s.pid {
			t.Fatalf("fake claude of session %s runs as pid %d, want its first pid %d: relaunched", s.id, pid, s.pid)
		}
		requireProcessRunning(t, s.pid)
		if n := stdinLinesWith(t, s.dir, resumePrompt); n != 0 {
			t.Fatalf("session %s was resumed: %d resume prompts sent", s.id, n)
		}
	}
}

// requireReachOnB checks that each session reads its host b with reachability want, as the owner's Reach reads it.
func requireReachOnB(t *testing.T, m *Manager, want bool, sessions ...absenceSession) {
	t.Helper()
	for _, s := range sessions {
		got, err := m.Reach(t.Context(), s.id)
		if err != nil {
			t.Fatalf("Reach of session %s: %v", s.id, err)
		}
		if got.Host != "b" || got.Reachable != want {
			t.Fatalf("Reach of session %s = %+v, want host b reachable %t", s.id, got, want)
		}
	}
}

// sayAgain sends the session s a Say, and waits until its next reply block is stored.
func sayAgain(t *testing.T, rig unreachableRig, m *Manager, s absenceSession) {
	t.Helper()
	if err := m.Say(t.Context(), SayRequest{ID: s.id, Text: "again"}); err != nil {
		t.Fatalf("Say to session %s on b: %v", s.id, err)
	}
	waitHistory(t, engineOf(m), rig.path, s.id, "the next reply block", func(h store.EngineHistory) bool {
		return hasBlock(t, h, "fake reply 2")
	})
}

// TestAbsenceEndsNothingNodeStops stops b's agent with two sessions live on b. Their holders keep running, so no row
// of a session changes and no session is failed, interrupted, lost or relaunched, while b is down and once it is back.
// After b returns, a Say to each session gets its next reply block, so its output goes on from where the controller
// had it.
func TestAbsenceEndsNothingNodeStops(t *testing.T) {
	t.Parallel()
	rig := newUnreachableRig(t)
	m := rig.manager(t, nil)
	sessions := []absenceSession{startAbsenceSession(t, rig, m), startAbsenceSession(t, rig, m)}
	ids := absenceIDs(sessions...)
	waitDone(t, rig, m, ids...)
	before := engineRowsOf(t, rig.s, ids...)

	rig.fleet.StopAgent(t, "b")
	rig.fleet.WaitReach(t, "b", false)
	requireRows(t, before, engineRowsOf(t, rig.s, ids...))
	requireKept(t, m, sessions...)

	rig.fleet.RestartAgent(t, "b")
	requireRows(t, before, engineRowsOf(t, rig.s, ids...))
	requireKept(t, m, sessions...)
	for _, s := range sessions {
		sayAgain(t, rig, m, s)
		requireBlocks(t, rig.path, s.id, "fake reply 1", "fake reply 2")
	}
}

// TestAbsenceEndsNothingTakeDrops drops the Take stream of b between the first turn and the next of each of two
// sessions on b. Each session stays as it was, and once the controller has handed each session's follow to b again,
// a Say to it gets its next reply block.
func TestAbsenceEndsNothingTakeDrops(t *testing.T) {
	t.Parallel()
	rig := newUnreachableRig(t)
	m := rig.manager(t, nil)
	sessions := []absenceSession{startAbsenceSession(t, rig, m), startAbsenceSession(t, rig, m)}
	ids := absenceIDs(sessions...)
	waitDone(t, rig, m, ids...)
	before := engineRowsOf(t, rig.s, ids...)

	rig.fleet.DropTake(t, "b")
	for _, s := range sessions {
		rig.fleet.AwaitFollowDeliveries(t, "b", s.id, 2)
	}
	requireRows(t, before, engineRowsOf(t, rig.s, ids...))
	requireKept(t, m, sessions...)
	for _, s := range sessions {
		sayAgain(t, rig, m, s)
		requireBlocks(t, rig.path, s.id, "fake reply 1", "fake reply 2")
	}
}

// TestAbsenceEndsNothingOfflineSpan stops b's agent and moves the clock ten times past OfflineAfter, so b reads
// unreachable and stays so. The rows and the processes of the sessions on b are as they were, and nothing is
// relaunched. Once b is back, each session answers its next Say.
func TestAbsenceEndsNothingOfflineSpan(t *testing.T) {
	t.Parallel()
	rig := newUnreachableRig(t)
	m := rig.manager(t, nil)
	sessions := []absenceSession{startAbsenceSession(t, rig, m), startAbsenceSession(t, rig, m)}
	ids := absenceIDs(sessions...)
	waitDone(t, rig, m, ids...)
	before := engineRowsOf(t, rig.s, ids...)

	rig.fleet.StopAgent(t, "b")
	rig.fleet.AdvanceClock(10 * fleetctl.OfflineAfter)
	rig.fleet.WaitReach(t, "b", false)
	requireReachOnB(t, m, false, sessions...)
	requireRows(t, before, engineRowsOf(t, rig.s, ids...))
	requireKept(t, m, sessions...)

	rig.fleet.RestartAgent(t, "b")
	requireRows(t, before, engineRowsOf(t, rig.s, ids...))
	requireKept(t, m, sessions...)
	for _, s := range sessions {
		sayAgain(t, rig, m, s)
		requireBlocks(t, rig.path, s.id, "fake reply 1", "fake reply 2")
	}
}

// spoolHoldsResult reports whether the holder spool in dir holds a complete line whose type is "result", the result line
// of a turn. The holder appends the child's stdout to the stdout-* segments of dir as it reads it, whether or not the
// node that started it is up. Segment names are zero-padded, so their name order is the order of the bytes, and a line
// that a segment boundary splits is read whole. The last element of the split is the bytes after the last newline, which
// may be a line still being written, so it is not checked.
func spoolHoldsResult(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	var spool []byte
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), "stdout-") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			return false
		}
		spool = append(spool, data...)
	}
	lines := strings.Split(string(spool), "\n")
	for _, line := range lines[:len(lines)-1] {
		if strings.Contains(line, `"type":"result"`) {
			return true
		}
	}
	return false
}

// TestAbsenceEndsNothingStepReturn stops b's agent while a step on b is held in its turn, and releases the turn while
// b is down. The step's return reaches b's holder spool during the absence, and the observer has none of it until b is
// back. Once b is back the return is handed to the observer once, and a later follow of the step, after b's agent
// stops and returns again, does not hand it over a second time.
func TestAbsenceEndsNothingStepReturn(t *testing.T) {
	t.Parallel()
	rig := newUnreachableRig(t)
	m := rig.manager(t, nil)
	dir := t.TempDir()
	obs := &stepObserver{}
	// READDONE holds its turn until fakeclaude.release exists in the step's directory, then returns done.
	if err := m.StartStep(t.Context(), StepSession{
		ID: stepA, Dir: dir, Prompt: "READDONE", Agent: inlineAgentName, Agents: inlineAgentsJSON,
		Schema: stepSchema, Host: "b", Observer: obs,
	}); err != nil {
		t.Fatalf("StartStep on b: %v", err)
	}
	rig.fleet.AwaitFollowDeliveries(t, "b", stepA, 1)

	rig.fleet.StopAgent(t, "b")
	rig.fleet.WaitReach(t, "b", false)
	if err := os.WriteFile(filepath.Join(dir, "fakeclaude.release"), nil, 0o600); err != nil {
		t.Fatalf("write fakeclaude.release: %v", err)
	}
	// The fake's result is in b's holder spool while b's agent is still stopped, and no return has been handed over.
	spool := holderDir(t, rig.fleet.StateDirs["b"], stepA)
	waitUntil(t, engineOf(m), "the step's result line in its holder spool on b", func() bool {
		return spoolHoldsResult(spool)
	})
	if n := obs.returned(); n != 0 {
		t.Fatalf("turn ends handed to the step's observer while b is down = %d, want 0", n)
	}

	rig.fleet.RestartAgent(t, "b")
	waitReturns(t, engineOf(m), obs, 1)

	// b's agent stops and returns again, so the step's follow is handed to it once more. Release then returns only once the
	// step's pump has taken every byte that follow pushed and has handed over each turn end, so the count read after it is
	// final: a return handed over twice would show here.
	delivered := rig.fleet.FollowDeliveries(t, "b", stepA)
	rig.fleet.StopAgent(t, "b")
	rig.fleet.WaitReach(t, "b", false)
	rig.fleet.RestartAgent(t, "b")
	rig.fleet.AwaitFollowDeliveries(t, "b", stepA, delivered+1)
	if err := m.Release(t.Context(), stepA); err != nil {
		t.Fatalf("Release of step %s: %v", stepA, err)
	}
	if n := obs.returned(); n != 1 {
		t.Fatalf("turn ends handed to the step's observer = %d, want 1", n)
	}
}

// TestAbsenceEndsNothingShownOffline stops b's agent with two sessions live on b. While b is down, each session reads
// unreachable on its host b, and once b is back each reads reachable again, with no row changed.
func TestAbsenceEndsNothingShownOffline(t *testing.T) {
	t.Parallel()
	rig := newUnreachableRig(t)
	m := rig.manager(t, nil)
	sessions := []absenceSession{startAbsenceSession(t, rig, m), startAbsenceSession(t, rig, m)}
	ids := absenceIDs(sessions...)
	waitDone(t, rig, m, ids...)
	before := engineRowsOf(t, rig.s, ids...)

	rig.fleet.StopAgent(t, "b")
	rig.fleet.WaitReach(t, "b", false)
	requireReachOnB(t, m, false, sessions...)
	requireRows(t, before, engineRowsOf(t, rig.s, ids...))
	requireKept(t, m, sessions...)

	rig.fleet.RestartAgent(t, "b")
	requireReachOnB(t, m, true, sessions...)
	requireRows(t, before, engineRowsOf(t, rig.s, ids...))
	requireKept(t, m, sessions...)
}
