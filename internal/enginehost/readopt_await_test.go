package enginehost

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/waittest"
)

// attachDriver moves the attach clock of b on while the re-adoptions of its holders wait. Each time a timer is set on that clock, the
// driver moves the clock past holder.AttachTimeout, which fires every timer set so far: each attempt of a follow that gives up reports its
// wait, and each retry wait ends. The driver moves the clock once per timer, so a Reconcile or a resume runs on without the test naming
// each wait. stop ends the driving: it is taken under the lock each move holds, so no move follows it.
type attachDriver struct {
	t    *testing.T
	rig  unreachableRig
	mu   sync.Mutex
	done bool
}

// driveAttachClock starts an attachDriver for rig's agent b.
func driveAttachClock(t *testing.T, rig unreachableRig) *attachDriver {
	t.Helper()
	d := &attachDriver{t: t, rig: rig}
	go d.run()
	return d
}

// run moves the clock for each timer that is set, until stop.
func (d *attachDriver) run() {
	for {
		d.rig.fleet.AwaitAttachTimer(d.t, "b")
		d.mu.Lock()
		if d.done {
			d.mu.Unlock()
			return
		}
		d.rig.fleet.AdvanceAttachClock(d.t, "b", holder.AttachTimeout)
		d.mu.Unlock()
	}
}

// stop ends the driving: no move of the clock follows it.
func (d *attachDriver) stop() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.done = true
}

// reconcileWhileWithheld runs m.Reconcile with the attach clock driven, and returns once Reconcile has returned with nil. Reconcile returns
// only once each withheld holder's re-adoption reports its wait, so the clock must move for each of them. The driving ends once Reconcile
// has returned, so the clock is not moved again.
func reconcileWhileWithheld(t *testing.T, rig unreachableRig, m *Manager) {
	t.Helper()
	driver := driveAttachClock(t, rig)
	reconciled := make(chan error, 1)
	go func() { reconciled <- m.Reconcile(t.Context()) }()
	err := <-reconciled
	driver.stop()
	if err != nil {
		t.Fatalf("Reconcile while the holders withhold their answers: %v", err)
	}
}

// awaitHoldersLive drives the attach clock until each of ids is live on m, once their holders answer, and then ends the driving.
func awaitHoldersLive(t *testing.T, rig unreachableRig, m *Manager, ids ...string) {
	t.Helper()
	driver := driveAttachClock(t, rig)
	waittest.Until(t, nil, "the waiting sessions live once their holders answer", func() bool {
		live := m.Live()
		for _, id := range ids {
			if !slices.Contains(live, id) {
				return false
			}
		}
		return true
	})
	driver.stop()
}

// withholdAllOnRestart withholds the holders of ids on b, and restarts b's agent, as withholdOnRestart does for one holder. It returns the
// pid of each holder by id.
func withholdAllOnRestart(t *testing.T, rig unreachableRig, ids ...string) map[string]int {
	t.Helper()
	rig.fleet.AdvanceAttachClock(t, "b", holder.AttachTimeout)
	rig.fleet.StopAgent(t, "b")
	rig.fleet.WaitReach(t, "b", false)
	pids := make(map[string]int, len(ids))
	for _, id := range ids {
		pids[id] = withholdHolder(t, rig, id)
	}
	rig.fleet.RestartAgent(t, "b", ids...)
	return pids
}

// startIdleSession starts a session on b whose first turn is answered, and ends its manager as a restart does, so the session is idle
// with its holder running. It returns the session's id and directory.
func startIdleSession(t *testing.T, rig unreachableRig) (string, string) {
	t.Helper()
	first := rig.manager(t, nil)
	dir := t.TempDir()
	id := startReplied(t, rig, first, StartRequest{Dir: dir, Prompt: "first", Host: "b"})
	waittest.Until(t, nil, "the first turn of "+id+" ended", func() bool {
		return engineRowsOf(t, rig.s, id)[id].State == "done"
	})
	first.Close()
	return id, dir
}

// startUnappliedSession starts an idle session on b whose stored prompt its holder has not received, as checkWithheldUnappliedPrompt
// leaves it. It returns the session's id and directory.
func startUnappliedSession(t *testing.T, rig unreachableRig) (string, string) {
	t.Helper()
	id, dir := startIdleSession(t, rig)
	unwritten := store.EnginePrompt{ID: id, Text: "after the wait", WriteID: "unwritten-prompt"}
	if err := rig.s.ApplyEngine(t.Context(), []store.EngineOp{unwritten}, fixedClock()); err != nil {
		t.Fatalf("store unwritten prompt of %s: %v", id, err)
	}
	return id, dir
}

// requireWaitRecorded fails unless m holds session id as waiting for its holder's answer (see requireWaiting), and the row of id records
// that wait, since the time HolderWait reports it to have begun. The row's state is left to requireUnchangedWithheld.
func requireWaitRecorded(t *testing.T, rig unreachableRig, m *Manager, id string, step bool) {
	t.Helper()
	requireWaiting(t, m, id, step)
	wait, _ := m.HolderWait(id)
	want := AwaitingHolderReason(wait.Since)
	waittest.Until(t, nil, "the wait of "+id+" recorded on its row", func() bool {
		return engineRowsOf(t, rig.s, id)[id].Reason == want
	})
}

// requireHolderPid fails unless the holder of session id on b is the process pid.
func requireHolderPid(t *testing.T, rig unreachableRig, id string, pid int) {
	t.Helper()
	if got := holderPids(t, holderDir(t, rig.fleet.StateDirs["b"], id)).Holder; got != pid {
		t.Fatalf("holder of %s is process %d, want the one withheld, %d: a second holder was started", id, got, pid)
	}
}

// requireStdinOrder fails unless the fake claude read each of texts in dir exactly once, in the order given.
func requireStdinOrder(t *testing.T, dir string, texts ...string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, "fakeclaude.stdin"))
	if err != nil {
		t.Fatalf("read fake stdin log: %v", err)
	}
	lines := slices.Collect(strings.Lines(string(data)))
	last := -1
	for _, text := range texts {
		count, at := 0, -1
		for i, line := range lines {
			if strings.Contains(line, text) {
				count++
				at = i
			}
		}
		if count != 1 || at <= last {
			t.Fatalf("fake claude read %q %d times, at line %d after line %d: want once, in the order given",
				text, count, at, last)
		}
		last = at
	}
}

// checkAwaitingHolders checks four sessions on b whose holders hold their locks and withhold their answers: a mid-turn engine session, a
// mid-turn step, an idle session with a stored prompt its holder has not received, and an idle session, beside an idle session whose holder
// is not withheld. Reconcile returns while they wait, twice, and the waiting sessions are left as they were but for the reason that records
// each wait. Say, a caller event and a cron fire to a waiting session start no holder and are delivered in order once it answers, and Stop
// ends a waiting session and its holder. Released, each waiting session is live.
func checkAwaitingHolders(t *testing.T) {
	t.Helper()
	rig := newUnreachableRig(t)
	engine, engineDir := stallSession(t, rig, rig.manager(t, nil))
	stepDir := stallStep(t, rig, rig.manager(t, nil))
	unapplied, unappliedDir := startUnappliedSession(t, rig)
	idle, _ := startIdleSession(t, rig)
	free, _ := startIdleSession(t, rig)
	pids := withholdAllOnRestart(t, rig, engine, stepA, unapplied, idle)

	second := rig.manager(t, nil)
	obs := &stepObserver{}
	second.ExpectStep(stepA, obs)
	before := snapshotWithheld(t, rig, engine, stepA, unapplied, idle)
	reconcileWhileWithheld(t, rig, second)
	if err := second.Reconcile(t.Context()); err != nil {
		t.Fatalf("second Reconcile while the holders withhold their answers: %v", err)
	}

	requireWaitRecorded(t, rig, second, engine, false)
	requireWaitRecorded(t, rig, second, unapplied, false)
	requireWaitRecorded(t, rig, second, idle, false)
	requireWaitRecorded(t, rig, second, stepA, true)
	requireUnchangedWithheld(t, before, snapshotWithheld(t, rig, engine, stepA, unapplied, idle))
	for id, pid := range pids {
		requireHolderKept(t, rig, id, pid)
	}
	if got := obs.exited(); len(got) != 0 {
		t.Fatalf("the step's observer was told its process ended while its holder withholds: %q", got)
	}
	if !slices.Contains(second.Live(), free) {
		wait, _ := second.HolderWait(free)
		t.Fatalf("session %s, whose holder does not withhold, is not live after Reconcile: wait %+v, reason %q",
			free, wait, engineRowsOf(t, rig.s, free)[free].Reason)
	}

	// A caller event and a cron fire, and an owner's Say, to each waiting session: each stores its text, starts no holder, and records no
	// failure, while the holder withholds.
	launches := rig.fleet.Deliveries(t, "b", "launch")
	ctx := t.Context()
	if err := second.Say(ctx, SayRequest{ID: engine, Text: "SAY-ENGINE", PromptID: "say-engine"}); err != nil {
		t.Fatalf("Say to waiting session %s: %v", engine, err)
	}
	event := DeliverRequest{ID: engine, Text: "EVENT-ENGINE", PromptID: "event-engine"}
	if err := second.Deliver(ctx, event); err != nil {
		t.Fatalf("Deliver to waiting session %s: %v", engine, err)
	}
	if err := second.DeliverCron(
		ctx,
		DeliverRequest{ID: engine, Text: "CRON-ENGINE", PromptID: "cron-engine"},
	); err != nil {
		t.Fatalf("DeliverCron to waiting session %s: %v", engine, err)
	}
	if err := second.Say(ctx, SayRequest{ID: unapplied, Text: "SAY-UNAPPLIED", PromptID: "say-unapplied"}); err != nil {
		t.Fatalf("Say to waiting session %s: %v", unapplied, err)
	}
	if got := rig.fleet.Deliveries(t, "b", "launch"); got != launches {
		t.Fatalf("launches handed to b = %d while the sessions wait, want the %d before", got, launches)
	}
	requireHolderPid(t, rig, engine, pids[engine])
	requireHolderPid(t, rig, unapplied, pids[unapplied])
	if n := stdinLinesWith(t, engineDir, "SAY-ENGINE"); n != 0 {
		t.Fatalf("fake claude read the queued message %d times while its holder withholds, want none", n)
	}
	requireUnchangedWithheld(t, before, snapshotWithheld(t, rig, engine, stepA, unapplied, idle))

	// Stop ends a waiting session and its holder, as Stop ends a live one, and leaves nothing behind.
	idlePids := holderPids(t, holderDir(t, rig.fleet.StateDirs["b"], idle))
	if err := second.Stop(ctx, idle); err != nil {
		t.Fatalf("Stop of waiting session %s: %v", idle, err)
	}
	waitHolderEnded(t, idlePids)
	requireDirGone(t, holderDir(t, rig.fleet.StateDirs["b"], idle))
	if slices.Contains(second.Live(), idle) {
		t.Fatalf("session %s is live after Stop", idle)
	}
	if wait, _ := second.HolderWait(idle); wait.Waiting {
		t.Fatalf("HolderWait of %s still reports a wait after Stop", idle)
	}
	if row := engineRowsOf(t, rig.s, idle)[idle]; row.State != stateStopped || row.Reason != "" {
		t.Fatalf("row of %s after Stop = state %q reason %q, want stopped with no reason", idle, row.State, row.Reason)
	}

	// Released, each waiting session is live, with its queued messages written once and in order.
	for _, id := range []string{engine, unapplied, stepA} {
		if err := syscall.Kill(pids[id], syscall.SIGCONT); err != nil {
			t.Fatalf("resume holder of %s: %v", id, err)
		}
	}
	awaitHoldersLive(t, rig, second, engine, unapplied, stepA)
	waittest.Until(t, nil, "the wait reasons of the released sessions cleared", func() bool {
		rows := engineRowsOf(t, rig.s, engine, unapplied, stepA)
		return rows[engine].Reason == "" && rows[unapplied].Reason == "" && rows[stepA].Reason == ""
	})
	if !second.StepLive(stepA) {
		t.Fatalf("StepLive of step %s = false once its holder answers, want true", stepA)
	}
	if n := stdinLinesWith(t, stepDir, `"text":"STALL"`); n != 1 {
		t.Fatalf("fake claude read the stalled step's prompt %d times, want once", n)
	}
	requireStdinOrder(t, engineDir, `"text":"STALL"`, "SAY-ENGINE", "EVENT-ENGINE", "CRON-ENGINE")
	requireStdinOrder(t, unappliedDir, "after the wait", "SAY-UNAPPLIED")

	// The re-adopted session beside them is resumed: an owner's message reaches it and is answered.
	if err := second.Say(ctx, SayRequest{ID: free, Text: "FREE", PromptID: "say-free"}); err != nil {
		t.Fatalf("Say to re-adopted session %s: %v", free, err)
	}
	waitHistory(
		t,
		engineOf(second),
		rig.path,
		free,
		"the reply to the message to the re-adopted session",
		func(h store.EngineHistory) bool {
			return hasBlock(t, h, "fake reply 2")
		},
	)
}

// checkCloseAwaitingRecordsNothing checks that Close ends a waiting re-adoption with nothing recorded after its wait is recorded: the rows,
// the work handed to b and the unfinished text stay as they were, and the holder keeps running.
func checkCloseAwaitingRecordsNothing(t *testing.T) {
	t.Helper()
	rig := newUnreachableRig(t)
	id, _ := stallSession(t, rig, rig.manager(t, nil))
	pids := withholdAllOnRestart(t, rig, id)
	second := rig.manager(t, nil)
	reconcileWhileWithheld(t, rig, second)
	requireWaitRecorded(t, rig, second, id, false)
	before := snapshotWithheld(t, rig, id)

	second.Close()
	requireUnchangedWithheld(t, before, snapshotWithheld(t, rig, id))
	requireHolderKept(t, rig, id, pids[id])
}

// checkStaleWaitReasonCleared checks that a session whose row keeps the reason an earlier manager stored for a wait, and that re-adopts
// with no wait to report, loses that reason once it is live: the wait it names is over, so the session lists no wait.
func checkStaleWaitReasonCleared(t *testing.T) {
	t.Helper()
	rig := newUnreachableRig(t)
	id, _ := startIdleSession(t, rig)
	stale := AwaitingHolderReason(time.Date(2026, 12, 7, 9, 30, 0, 0, time.UTC))
	if err := rig.s.ApplyEngine(t.Context(), []store.EngineOp{
		store.EngineSet{ID: id, Changes: store.EngineChanges{Reason: &stale}},
	}, fixedClock()); err != nil {
		t.Fatalf("store the reason of an earlier wait on %s: %v", id, err)
	}
	m := rig.manager(t, nil)
	if err := m.Reconcile(t.Context()); err != nil {
		t.Fatalf("Reconcile of a session whose holder answers: %v", err)
	}
	// The holder was not withheld, so the re-adoption neither waits nor is held: Reconcile returns once it has registered the session and
	// cleared the reason.
	if !slices.Contains(m.Live(), id) {
		t.Fatalf("session %s is not live once Reconcile returns, though its holder answers", id)
	}
	if row := engineRowsOf(t, rig.s, id)[id]; row.Reason != "" {
		t.Fatalf("reason of %s after it re-adopts without a wait = %q, want none", id, row.Reason)
	}
}

// TestReadoptAwaitsLateHolder checks a session whose re-adoption waits for its holder's answer: its wait is recorded on its row, Say,
// caller events and cron fires queue behind the holder without starting another, Stop ends it, and Close records nothing for it.
func TestReadoptAwaitsLateHolder(t *testing.T) {
	t.Parallel()
	t.Run("sessions wait for their holders", func(t *testing.T) {
		t.Parallel()
		checkAwaitingHolders(t)
	})
	t.Run("close while waiting records nothing", func(t *testing.T) {
		t.Parallel()
		checkCloseAwaitingRecordsNothing(t)
	})
	t.Run("a stale wait reason is cleared on re-adoption", func(t *testing.T) {
		t.Parallel()
		checkStaleWaitReasonCleared(t)
	})
}
