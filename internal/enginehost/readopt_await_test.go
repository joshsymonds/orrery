package enginehost

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/waittest"
)

// withholdAllOnRestart withholds the holders of ids on b, and restarts b's agent, as withholdOnRestart does for one holder. ids names every
// session whose follow b still runs, so each redelivered follow makes one first attempt, and none of them can be answered. The attach clock
// moves only once every first attempt has set its bound, and each follow sets its next timer only after it has reported its wait. So each
// session waits for its holder once withholdAllOnRestart returns, and the clock stands still. It returns the pid of each holder by id, and
// the time every wait began.
func withholdAllOnRestart(t *testing.T, rig unreachableRig, ids ...string) (map[string]int, time.Time) {
	t.Helper()
	rig.fleet.StopAgent(t, "b")
	rig.fleet.WaitReach(t, "b", false)
	pids := make(map[string]int, len(ids))
	for _, id := range ids {
		pids[id] = withholdHolder(t, rig, id)
	}
	rig.fleet.RestartAgent(t, "b", ids...)
	since := rig.fleet.AttachClockNow(t, "b")
	rig.fleet.AwaitAttachWaits(t, "b", holder.AttachTimeout, len(ids), nil)
	rig.fleet.AdvanceAttachClock(t, "b", holder.AttachTimeout)
	rig.fleet.AwaitAttachWaits(t, "b", holder.AttachTimeout, 2*len(ids), nil)
	return pids, since
}

// answerBeforeReconcile resumes the withheld holder pid of session id, and returns once its follow has reported that it attached. No
// manager runs yet, so the follow is read as a controller reads it, and left to the next one. The clock moves once, past the wait before
// each follow's next attempt. It must not move again while a holder that answers may have an attempt open: the originally withheld sessions
// share the clock, so a move made for a withheld holder would expire that attempt too, and its session would wait as a withheld one does.
func answerBeforeReconcile(t *testing.T, rig unreachableRig, id string, pid int) {
	t.Helper()
	if err := syscall.Kill(pid, syscall.SIGCONT); err != nil {
		t.Fatalf("resume the holder %d of %s: %v", pid, id, err)
	}
	rig.fleet.AdvanceAttachClock(t, "b", holder.AttachTimeout)
	row := engineRowsOf(t, rig.s, id)[id]
	process, _, err := rig.fleet.Holders["b"].Reattach(t.Context(), id, row.ReplayFrom, holder.WireVersion)
	if err != nil {
		t.Fatalf("read the follow of %s: %v", id, err)
	}
	for {
		wait, changed := processWait(process)
		if !wait.Waiting {
			break
		}
		<-changed
	}
	if err := process.Detach(); err != nil {
		t.Fatalf("leave the follow of %s: %v", id, err)
	}
}

// heldAdoption returns the re-adoption of session id that m holds as waiting for its holder's answer, and fails when there is none.
func heldAdoption(t *testing.T, m *Manager, id string) *adoption {
	t.Helper()
	ado := m.attachWaitOf(id)
	if ado == nil {
		t.Fatalf("no re-adoption of %s waits for its holder's answer", id)
	}
	return ado
}

// requireReadopted waits until the held re-adoption ado has ended, and fails unless its session is then live on m with no reason left on
// its row.
func requireReadopted(t *testing.T, rig unreachableRig, m *Manager, ado *adoption) {
	t.Helper()
	<-ado.left
	if !slices.Contains(m.Live(), ado.id) {
		t.Fatalf("session %s is not live once its holder has answered", ado.id)
	}
	if row := engineRowsOf(t, rig.s, ado.id)[ado.id]; row.Reason != "" {
		t.Fatalf("reason of %s once its holder has answered = %q, want none", ado.id, row.Reason)
	}
}

// awaitQueuedRead waits until the process of session id has reported the message of text, which was queued while the session waited,
// queued in its running turn. The message was stored queued once already, as the wait queued it, so the report is the second such write.
// The fake claude logs a line before it reports it.
func awaitQueuedRead(t *testing.T, rig unreachableRig, id, text string) {
	t.Helper()
	prompts, err := rig.s.HolderPrompts(t.Context(), id)
	if err != nil {
		t.Fatalf("read the prompts of %s: %v", id, err)
	}
	at := slices.IndexFunc(prompts, func(prompt store.HolderPrompt) bool { return strings.Contains(prompt.Text, text) })
	if at < 0 {
		t.Fatalf("no stored prompt of %s holds %q: %+v", id, text, prompts)
	}
	queued := store.EnginePromptState{ID: id, WriteID: prompts[at].WriteID, State: store.PromptQueued}
	stored := func() int {
		rig.applier.mu.Lock()
		defer rig.applier.mu.Unlock()
		n := 0
		for _, result := range rig.applier.results {
			if result.err == nil && slices.Contains(result.ops, store.EngineOp(queued)) {
				n++
			}
		}
		return n
	}
	for stored() < 2 {
		<-rig.applier.signal
	}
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

// requireWaitRecorded fails unless m holds session id as waiting for its holder's answer since since (see requireWaiting), and the row of id
// records that wait. The row's state is left to requireUnchangedWithheld.
func requireWaitRecorded(
	t *testing.T, rig unreachableRig, m *Manager, id string, since time.Time, step bool,
) {
	t.Helper()
	requireWaiting(t, m, id, step)
	if wait, _ := m.HolderWait(id); !wait.Since.Equal(since) {
		t.Fatalf("wait of %s began at %v, want %v, when its first attempt began", id, wait.Since, since)
	}
	want := AwaitingHolderReason(since)
	waitApplied(t, rig.applier, "the wait of "+id+" recorded on its row", func(op store.EngineOp) bool {
		set, ok := op.(store.EngineSet)
		return ok && set.ID == id && set.Changes.Reason != nil && *set.Changes.Reason == want
	})
	if row := engineRowsOf(t, rig.s, id)[id]; row.Reason != want {
		t.Fatalf("reason of %s while it waits = %q, want %q", id, row.Reason, want)
	}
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
// mid-turn step, an idle session with a stored prompt its holder has not received, and an idle session. Beside them are two idle sessions
// whose holders answer: one whose holder answered after b's restart, and one started on b since. Reconcile returns while the four wait,
// twice, with the other two live, and the waiting sessions are left as they were but for the reason that records each wait. Say, a caller
// event and a cron fire to a waiting session start no holder and are delivered in order once it answers, and Stop ends a waiting session
// and its holder. Released, each waiting session is live.
func checkAwaitingHolders(t *testing.T) {
	t.Helper()
	rig := newUnreachableRig(t)
	engine, engineDir := stallSession(t, rig, rig.manager(t, nil))
	stepDir := stallStep(t, rig, rig.manager(t, nil))
	unapplied, unappliedDir := startUnappliedSession(t, rig)
	idle, _ := startIdleSession(t, rig)
	answered, _ := startIdleSession(t, rig)
	pids, since := withholdAllOnRestart(t, rig, engine, stepA, unapplied, idle, answered)
	answerBeforeReconcile(t, rig, answered, pids[answered])
	delete(pids, answered)
	// The clock stands still from here until the test ends, so no attempt of a holder that answers can expire.
	started, _ := startIdleSession(t, rig)
	free := []string{answered, started}

	second := rig.manager(t, nil)
	obs := &stepObserver{}
	second.ExpectStep(stepA, obs)
	before := snapshotWithheld(t, rig, engine, stepA, unapplied, idle)
	if err := second.Reconcile(t.Context()); err != nil {
		t.Fatalf("Reconcile while the holders withhold their answers: %v", err)
	}
	requireLive := func(when string) {
		t.Helper()
		for _, id := range free {
			if !slices.Contains(second.Live(), id) {
				wait, _ := second.HolderWait(id)
				t.Fatalf("session %s, whose holder does not withhold, is not live after %s: wait %+v, reason %q",
					id, when, wait, engineRowsOf(t, rig.s, id)[id].Reason)
			}
		}
	}
	requireLive("Reconcile")
	if err := second.Reconcile(t.Context()); err != nil {
		t.Fatalf("second Reconcile while the holders withhold their answers: %v", err)
	}

	requireWaitRecorded(t, rig, second, engine, since, false)
	requireWaitRecorded(t, rig, second, unapplied, since, false)
	requireWaitRecorded(t, rig, second, idle, since, false)
	requireWaitRecorded(t, rig, second, stepA, since, true)
	requireUnchangedWithheld(t, before, snapshotWithheld(t, rig, engine, stepA, unapplied, idle))
	for id, pid := range pids {
		requireHolderKept(t, rig, id, pid)
	}
	if got := obs.exited(); len(got) != 0 {
		t.Fatalf("the step's observer was told its process ended while its holder withholds: %q", got)
	}
	requireLive("the second Reconcile")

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

	// Released, each waiting session is live, with its queued messages written once and in order. Each follow has an attempt open that the
	// clock cannot expire, so the holder answers it with no move of the clock.
	held := []*adoption{
		heldAdoption(t, second, engine), heldAdoption(t, second, unapplied), heldAdoption(t, second, stepA),
	}
	for _, id := range []string{engine, unapplied, stepA} {
		if err := syscall.Kill(pids[id], syscall.SIGCONT); err != nil {
			t.Fatalf("resume holder of %s: %v", id, err)
		}
	}
	for _, ado := range held {
		requireReadopted(t, rig, second, ado)
	}
	if !second.StepLive(stepA) {
		t.Fatalf("StepLive of step %s = false once its holder answers, want true", stepA)
	}
	if n := stdinLinesWith(t, stepDir, `"text":"STALL"`); n != 1 {
		t.Fatalf("fake claude read the stalled step's prompt %d times, want once", n)
	}
	awaitQueuedRead(t, rig, engine, "CRON-ENGINE")
	requireStdinOrder(t, engineDir, `"text":"STALL"`, "SAY-ENGINE", "EVENT-ENGINE", "CRON-ENGINE")
	waitHistory(
		t,
		engineOf(second),
		rig.path,
		unapplied,
		"the reply to the message queued behind the unwritten prompt",
		func(h store.EngineHistory) bool {
			return hasBlock(t, h, "fake reply 3")
		},
	)
	requireStdinOrder(t, unappliedDir, "after the wait", "SAY-UNAPPLIED")

	// Each re-adopted session beside them is resumed: an owner's message reaches it and is answered.
	for _, id := range free {
		if err := second.Say(ctx, SayRequest{ID: id, Text: "FREE", PromptID: "say-free"}); err != nil {
			t.Fatalf("Say to re-adopted session %s: %v", id, err)
		}
		waitHistory(
			t,
			engineOf(second),
			rig.path,
			id,
			"the reply to the message to the re-adopted session",
			func(h store.EngineHistory) bool {
				return hasBlock(t, h, "fake reply 2")
			},
		)
	}
}

// checkCloseAwaitingRecordsNothing checks that Close ends a waiting re-adoption with nothing recorded after its wait is recorded: the rows,
// the work handed to b and the unfinished text stay as they were, and the holder keeps running.
func checkCloseAwaitingRecordsNothing(t *testing.T) {
	t.Helper()
	rig := newUnreachableRig(t)
	id, _ := stallSession(t, rig, rig.manager(t, nil))
	pid := withholdOnRestart(t, rig, id)
	since := rig.fleet.AttachClockNow(t, "b")
	second := rig.manager(t, nil)
	reconcileUntilWait(t, rig, second)
	requireWaitRecorded(t, rig, second, id, since, false)
	before := snapshotWithheld(t, rig, id)

	second.Close()
	requireUnchangedWithheld(t, before, snapshotWithheld(t, rig, id))
	requireHolderKept(t, rig, id, pid)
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
