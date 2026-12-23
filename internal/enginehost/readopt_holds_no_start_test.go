package enginehost

import (
	"context"
	"errors"
	"maps"
	"os"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/holderhost"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/waittest"
)

// withheldKinds returns the kinds of work that would end, kill or clear a holder, which the controller must not hand to b while it holds
// a session whose holder withholds its answer.
func withheldKinds() []string {
	return []string{"stop", "kill", "clear"}
}

// withheldState is what the test reads of a withheld session before a restart reconciles it, and again after: the engine rows of its
// ids, the Works of each withheldKinds kind handed to b, and the unfinished text rows the store holds.
type withheldState struct {
	rows       map[string]store.EngineRow
	deliveries map[string]int
	texts      int
}

// snapshotWithheld reads the withheldState of ids on rig. The reason a wait records (see AwaitingHolderReason) is left out of the rows, since
// a session that waits records it, and nothing else about its row changes.
func snapshotWithheld(t *testing.T, rig unreachableRig, ids ...string) withheldState {
	t.Helper()
	rows := engineRowsOf(t, rig.s, ids...)
	for id, row := range rows {
		if IsAwaitingHolderReason(row.Reason) {
			row.Reason = ""
			rows[id] = row
		}
	}
	state := withheldState{
		rows:       rows,
		deliveries: make(map[string]int, len(withheldKinds())),
		texts:      countRows(t, rig.path, "engine_text"),
	}
	for _, kind := range withheldKinds() {
		state.deliveries[kind] = rig.fleet.Deliveries(t, "b", kind)
	}
	return state
}

// requireUnchangedWithheld fails unless after holds the rows, the work handed to b and the unfinished text that before does.
func requireUnchangedWithheld(t *testing.T, before, after withheldState) {
	t.Helper()
	requireRows(t, before.rows, after.rows)
	if !maps.Equal(before.deliveries, after.deliveries) {
		t.Fatalf("work handed to b changed: before %v, after %v", before.deliveries, after.deliveries)
	}
	if before.texts != after.texts {
		t.Fatalf("unfinished text rows = %d, want the %d before", after.texts, before.texts)
	}
}

// withholdHolder stops the holder of session id on b. The holder keeps its session lock and cannot answer its attach until the test
// resumes it, so each attempt of b's follow of it waits, and gives up on the agent's attach clock. The holder is resumed when the test
// ends, before the cleanups that stop the holders of b run, unless the test has ended it already. It returns the holder's pid.
func withholdHolder(t *testing.T, rig unreachableRig, id string) int {
	t.Helper()
	pid := holderPids(t, holderDir(t, rig.fleet.StateDirs["b"], id)).Holder
	if err := syscall.Kill(pid, syscall.SIGSTOP); err != nil {
		t.Fatalf("stop the holder %d of %s: %v", pid, id, err)
	}
	t.Cleanup(func() {
		if err := syscall.Kill(pid, syscall.SIGCONT); err != nil && !errors.Is(err, syscall.ESRCH) {
			t.Errorf("resume the holder %d of %s: %v", pid, id, err)
		}
	})
	return pid
}

// withholdOnRestart withholds the holder of session id, and restarts b's agent, so that b's follow of the session makes its attach
// attempts again. The follow the first controller started stays attached to the holder, and a re-adoption that reuses it makes no
// attempt, so the follow must start over for the withheld holder to be waited on. The timers the clock still holds are fired first,
// while no attempt is under way, so the restarted follow's first attempt is the only timer set on b's attach clock. It returns the
// holder's pid.
func withholdOnRestart(t *testing.T, rig unreachableRig, id string) int {
	t.Helper()
	rig.fleet.AdvanceAttachClock(t, "b", holder.AttachTimeout)
	rig.fleet.StopAgent(t, "b")
	rig.fleet.WaitReach(t, "b", false)
	pid := withholdHolder(t, rig, id)
	rig.fleet.RestartAgent(t, "b")
	return pid
}

// resumeWithheld answers the withheld holder pid of session id, which m re-adopts. It resumes the holder, then moves the attach clock of
// b past the wait before the follow's next attempt, which is the only timer set once the follow has reported its wait (see
// reconcileUntilWait). The next attempt attaches the resumed holder. The clock moves once, since an attempt that attaches sets no
// timer to move past, and the test then waits for each change of the wait until the follow reports that it has attached.
func resumeWithheld(t *testing.T, rig unreachableRig, m *Manager, id string, pid int) {
	t.Helper()
	if err := syscall.Kill(pid, syscall.SIGCONT); err != nil {
		t.Fatalf("resume the holder %d: %v", pid, err)
	}
	rig.fleet.AwaitAttachTimer(t, "b")
	rig.fleet.AdvanceAttachClock(t, "b", holder.AttachTimeout)
	for {
		wait, changed := m.HolderWait(id)
		if !wait.Waiting {
			return
		}
		<-changed
	}
}

// reconcileUntilWait runs m.Reconcile, and returns once it has returned with nil. The holder of b is withheld, so Reconcile returns only
// once the re-adoption reports its attach wait. The restarted follow's first attempt is the only timer on b's attach clock, so the clock
// moves past that attempt's bound once, and the attempt gives up and reports its wait. The follow sets the wait before its next attempt
// only after the report, so that wait's timer is set once the report is made, and the test waits for it. Reconcile has then returned or is
// about to, and the clock does not move again.
func reconcileUntilWait(t *testing.T, rig unreachableRig, m *Manager) {
	t.Helper()
	reconciled := make(chan error, 1)
	go func() { reconciled <- m.Reconcile(t.Context()) }()
	rig.fleet.AwaitAttachTimer(t, "b")
	rig.fleet.AdvanceAttachClock(t, "b", holder.AttachTimeout)
	rig.fleet.AwaitAttachTimer(t, "b")
	if err := <-reconciled; err != nil {
		t.Fatalf("Reconcile while the holder withholds its answer: %v", err)
	}
}

// requireHolderKept fails unless the holder pid of session id still runs, and its directory on b is still there, so nothing cleared
// or stopped it.
func requireHolderKept(t *testing.T, rig unreachableRig, id string, pid int) {
	t.Helper()
	if err := syscall.Kill(pid, 0); err != nil {
		t.Fatalf("holder %d of %s is not running: %v", pid, id, err)
	}
	if _, err := os.Lstat(holderDir(t, rig.fleet.StateDirs["b"], id)); err != nil {
		t.Fatalf("holder directory of %s on b: %v", id, err)
	}
}

// requireWaiting fails unless m holds session id as waiting for its holder's answer: its holder's process reports the wait, the
// session is not live, and a step of it, when step is set, is live for its loop.
func requireWaiting(t *testing.T, m *Manager, id string, step bool) {
	t.Helper()
	if wait, _ := m.HolderWait(id); !wait.Waiting {
		t.Fatalf("HolderWait of %s reads no wait while its holder withholds its answer", id)
	}
	if slices.Contains(m.Live(), id) {
		t.Fatalf("session %s is live while its holder withholds its answer", id)
	}
	if step && !m.StepLive(id) {
		t.Fatalf("StepLive of step %s = false while its holder withholds its answer, want true", id)
	}
}

// stallSession starts a session on b whose first turn stalls, waits until its unfinished text is stored, and ends m as a restart does,
// which leaves the session's holder running. It returns the session's id and directory.
func stallSession(t *testing.T, rig unreachableRig, m *Manager) (string, string) {
	t.Helper()
	dir := t.TempDir()
	id, err := m.Start(t.Context(), StartRequest{Dir: dir, Prompt: "STALL", Host: "b"})
	if err != nil {
		t.Fatalf("Start on b: %v", err)
	}
	waitHistory(t, engineOf(m), rig.path, id, "the stalled block's unfinished text", func(h store.EngineHistory) bool {
		return len(h.Unfinished) == 1
	})
	m.Close()
	return id, dir
}

// stallStep starts a step on b whose turn stalls, waits until its unfinished text is stored, and ends m as a restart does. It returns the
// step's directory.
func stallStep(t *testing.T, rig unreachableRig, m *Manager) string {
	t.Helper()
	dir := t.TempDir()
	err := m.StartStep(t.Context(), StepSession{
		ID: stepA, Dir: dir, Prompt: "STALL", Agent: inlineAgentName, Agents: inlineAgentsJSON,
		Schema: stepSchema, Host: "b", Observer: &stepObserver{},
		Ops: []store.EngineOp{
			store.StepAdd{ID: stepA, Agent: inlineAgentName, Prompt: "STALL", Schema: stepSchema},
		},
	})
	if err != nil {
		t.Fatalf("StartStep on b: %v", err)
	}
	waitHistory(
		t,
		engineOf(m),
		rig.path,
		stepA,
		"the stalled step's unfinished text",
		func(h store.EngineHistory) bool {
			return len(h.Unfinished) == 1
		},
	)
	m.Close()
	return dir
}

// checkWithheldEngineSession checks a mid-turn engine session whose holder withholds its answer: Reconcile returns with the session, its
// holder and b left as they were, and once the holder answers, the session is live with its turn's prompt written once.
func checkWithheldEngineSession(t *testing.T) {
	t.Helper()
	rig := newUnreachableRig(t)
	id, dir := stallSession(t, rig, rig.manager(t, nil))
	pid := withholdOnRestart(t, rig, id)
	second := rig.manager(t, nil)
	before := snapshotWithheld(t, rig, id)
	reconcileUntilWait(t, rig, second)
	requireUnchangedWithheld(t, before, snapshotWithheld(t, rig, id))
	requireHolderKept(t, rig, id, pid)
	requireWaiting(t, second, id, false)

	resumeWithheld(t, rig, second, id, pid)
	waittest.Until(t, nil, "the session live once its holder answers", func() bool {
		return slices.Contains(second.Live(), id)
	})
	requireEngineRows(t, rig.s, map[string]restartRow{id: {state: "working"}})
	if n := stdinLinesWith(t, dir, `"text":"STALL"`); n != 1 {
		t.Fatalf("fake claude read the stalled prompt %d times, want once", n)
	}
}

// checkWithheldStep checks a mid-turn step whose holder withholds its answer: Reconcile returns with the step, its holder and b left as
// they were, its loop is held live, and once the holder answers the step is live with its observer.
func checkWithheldStep(t *testing.T) {
	t.Helper()
	rig := newUnreachableRig(t)
	dir := stallStep(t, rig, rig.manager(t, nil))
	pid := withholdOnRestart(t, rig, stepA)
	second := rig.manager(t, nil)
	second.ExpectStep(stepA, &stepObserver{})
	before := snapshotWithheld(t, rig, stepA)
	reconcileUntilWait(t, rig, second)
	requireUnchangedWithheld(t, before, snapshotWithheld(t, rig, stepA))
	requireHolderKept(t, rig, stepA, pid)
	requireWaiting(t, second, stepA, true)

	resumeWithheld(t, rig, second, stepA, pid)
	waittest.Until(t, nil, "the step live once its holder answers", func() bool {
		return slices.Contains(second.Live(), stepA)
	})
	if !second.StepLive(stepA) {
		t.Fatalf("StepLive of step %s = false once its holder answers, want true", stepA)
	}
	if n := stdinLinesWith(t, dir, `"text":"STALL"`); n != 1 {
		t.Fatalf("fake claude read the stalled step's prompt %d times, want once", n)
	}
}

// checkWithheldUnappliedPrompt checks a session with a stored prompt its holder has not received: Reconcile returns with the session
// left as it was, the prompt is not written while the holder withholds its answer, and once the holder answers it is written once.
func checkWithheldUnappliedPrompt(t *testing.T) {
	t.Helper()
	rig := newUnreachableRig(t)
	first := rig.manager(t, nil)
	dir := t.TempDir()
	id := startReplied(t, rig, first, StartRequest{Dir: dir, Prompt: "first", Host: "b"})
	first.Close()
	// The prompt is stored, but the holder has not received its write, as a crash before the write leaves it.
	unwritten := store.EnginePrompt{ID: id, Text: "after the wait", WriteID: "unwritten-prompt"}
	if err := rig.s.ApplyEngine(t.Context(), []store.EngineOp{unwritten}, fixedClock()); err != nil {
		t.Fatalf("store unwritten prompt: %v", err)
	}
	pid := withholdOnRestart(t, rig, id)
	second := rig.manager(t, nil)
	before := snapshotWithheld(t, rig, id)
	reconcileUntilWait(t, rig, second)
	requireUnchangedWithheld(t, before, snapshotWithheld(t, rig, id))
	requireHolderKept(t, rig, id, pid)
	requireWaiting(t, second, id, false)
	if n := stdinLinesWith(t, dir, "after the wait"); n != 0 {
		t.Fatalf("fake claude read the unwritten prompt %d times while its holder withheld, want none", n)
	}

	resumeWithheld(t, rig, second, id, pid)
	waittest.Until(t, nil, "the reply to the unwritten prompt", func() bool {
		return hasBlock(t, historyOf(t, rig.path, id), "fake reply 2")
	})
	if n := stdinLinesWith(t, dir, "after the wait"); n != 1 {
		t.Fatalf("fake claude read the unwritten prompt %d times, want once", n)
	}
	requireBlocks(t, rig.path, id, "fake reply 1", "fake reply 2")
}

// checkWithheldCloseRecordsNothing checks that Close ends a re-adoption that waits for its holder's answer with nothing recorded: the
// rows, the work handed to b and the unfinished text stay as they were, and the holder keeps running.
func checkWithheldCloseRecordsNothing(t *testing.T) {
	t.Helper()
	rig := newUnreachableRig(t)
	id, _ := stallSession(t, rig, rig.manager(t, nil))
	pid := withholdOnRestart(t, rig, id)
	second := rig.manager(t, nil)
	reconcileUntilWait(t, rig, second)
	requireWaiting(t, second, id, false)
	before := snapshotWithheld(t, rig, id)

	second.Close()
	requireUnchangedWithheld(t, before, snapshotWithheld(t, rig, id))
	requireHolderKept(t, rig, id, pid)
}

// overrunConsumed moves the consumed offset of session id one byte short of its stored one, so that the last line its holder replays ends
// past it. A re-adoption whose replay reads that line fails with the error of a line that overruns consumed, which no holder's word settles.
func overrunConsumed(t *testing.T, rig unreachableRig, id string) {
	t.Helper()
	row := engineRowsOf(t, rig.s, id)[id]
	short := store.EngineConsumed{ID: id, Consumed: row.Consumed - 1}
	if err := rig.s.ApplyEngine(t.Context(), []store.EngineOp{short}, fixedClock()); err != nil {
		t.Fatalf("move the consumed offset of %s short: %v", id, err)
	}
}

type endedStepObserver struct {
	stepObserver
	manager    *Manager
	liveAtExit chan bool
}

func (o *endedStepObserver) Exited(reason string) {
	o.stepObserver.Exited(reason)
	o.liveAtExit <- o.manager.StepLive(stepA)
}

// checkWithheldStepEndsWhenHolderEnds checks a mid-turn step whose holder withholds its answer, and whose holder then ends. Its follow
// settles, and the replay of the holder's output overruns the step's consumed offset, so the step is not re-adopted. The step's observer
// is told its process ended, its holder directory is cleared, and no process of the step is left running.
func checkWithheldStepEndsWhenHolderEnds(t *testing.T) {
	t.Helper()
	rig := newUnreachableRig(t)
	stallStep(t, rig, rig.manager(t, nil))
	pid := withholdOnRestart(t, rig, stepA)
	pids := holderPids(t, holderDir(t, rig.fleet.StateDirs["b"], stepA))
	overrunConsumed(t, rig, stepA)
	second := rig.manager(t, nil)
	obs := &endedStepObserver{manager: second, liveAtExit: make(chan bool, 1)}
	second.ExpectStep(stepA, obs)
	reconcileUntilWait(t, rig, second)
	requireWaiting(t, second, stepA, true)

	if err := syscall.Kill(pid, syscall.SIGKILL); err != nil {
		t.Fatalf("kill the withheld holder %d of %s: %v", pid, stepA, err)
	}
	rig.fleet.AwaitAttachTimer(t, "b")
	rig.fleet.AdvanceAttachClock(t, "b", holder.AttachTimeout)
	if <-obs.liveAtExit {
		t.Error("the observer saw a live step when told it had ended")
	}

	if got := obs.exited(); !slices.Equal(got, []string{stepHolderLost}) {
		t.Fatalf("exits handed to the step's observer = %q, want [%q]", got, stepHolderLost)
	}
	if second.StepLive(stepA) {
		t.Fatalf("step %s is live once its holder has ended", stepA)
	}
	if slices.Contains(second.Live(), stepA) {
		t.Fatalf("session %s is live once its holder has ended", stepA)
	}
	requireDirGone(t, holderDir(t, rig.fleet.StateDirs["b"], stepA))
	gateWaitGone(t, pids.Child)
}

// checkWithheldSettleResumes checks a mid-turn engine session whose holder withholds its answer, and whose re-adoption then ends neither
// re-adopted nor drained. The holder answers, and its replay overruns the session's consumed offset, so the re-adoption fails with an
// error no holder's word settles. The session's holder is cleared and its row is settled as a restart settles a running turn: it is
// recorded interrupted, then resumed.
func checkWithheldSettleResumes(t *testing.T, listed bool) {
	t.Helper()
	rig := newUnreachableRig(t)
	id, dir := stallSession(t, rig, rig.manager(t, nil))
	pid := withholdOnRestart(t, rig, id)
	overrunConsumed(t, rig, id)
	sink := &hostBackSink{fakeSink: &fakeSink{}, signal: make(chan struct{}, 1)}
	second := rig.manager(t, sink)
	if listed {
		reconcileUntilWait(t, rig, second)
	} else {
		adoptUnlistedUntilWait(t, rig, second)
	}
	requireWaiting(t, second, id, false)

	// leaveAttachWait signals after the settlement has run its resume queue and sent its notice.
	ado := second.attachWaitOf(id)
	resumeWithheld(t, rig, second, id, pid)
	<-ado.left
	if len(interruptedNotices(sink.got())) == 0 {
		t.Fatalf("no interruption after settlement: row %+v, notices %+v", engineRowsOf(t, rig.s, id)[id], sink.got())
	}
	requireSettledResumed(t, sink, dir)
}

// The watcher starts from stored rows when the host was unavailable for listing.
// If replay fails after the holder answers, it still owns the original directory.
func adoptUnlistedUntilWait(t *testing.T, rig unreachableRig, second *Manager) {
	t.Helper()
	place, err := second.resolveHost("b")
	if err != nil {
		t.Fatal(err)
	}
	adopted := make(chan struct{})
	go func() {
		second.adoptRows(t.Context(), place)
		close(adopted)
	}()
	rig.fleet.AwaitAttachTimer(t, "b")
	rig.fleet.AdvanceAttachClock(t, "b", holder.AttachTimeout)
	rig.fleet.AwaitAttachTimer(t, "b")
	<-adopted
}

// interruptedNotices returns the notices that record a turn interrupted, which are the settled turn's notice and no other. A resumed
// turn's own later notices, such as its end, are not among them.
func interruptedNotices(notices []Notice) []Notice {
	var interrupted []Notice
	for _, notice := range notices {
		if notice.State == stateInterrupted {
			interrupted = append(interrupted, notice)
		}
	}
	return interrupted
}

// The interrupted notice confirms the write. Only the reply confirms a fresh
// child actually consumed the prompt and completed the resumed turn.
func requireSettledResumed(t *testing.T, sink *hostBackSink, dir string) {
	t.Helper()
	notices := interruptedNotices(sink.got())
	if len(notices) != 1 || notices[0].Body != resumedBody {
		t.Fatalf("interrupted notices of the settled turn = %+v, want one resume", notices)
	}
	waitNotice(t, sink, "fake reply 2")
	if starts := fakeStarts(t, dir); len(starts) != 2 || !strings.Contains(starts[1], "--resume session_1") {
		t.Fatalf("want a fresh process resuming the original session, got %q", starts)
	}
	if n := stdinLinesWith(t, dir, resumePrompt); n != 1 {
		t.Fatalf("fake claude read the resume prompt %d times, want once", n)
	}
}

type refuseHolderClear struct{ holderhost.Host }

func (refuseHolderClear) Clear(context.Context, string) error { return errClearRefused }

// A failed clear leaves the stalled child alive. Its holder must not be
// mistaken for a redelivery of the new launch, even on a manual retry.
func TestReadoptRefusedClearLeavesTurnInterrupted(t *testing.T) {
	t.Parallel()
	rig := newUnreachableRig(t)
	id, dir := stallSession(t, rig, rig.manager(t, nil))
	pid := withholdOnRestart(t, rig, id)
	overrunConsumed(t, rig, id)
	sink := &fakeSink{}
	second := rig.manager(t, sink)
	host := second.hosts["b"]
	second.hosts["b"] = refuseHolderClear{host}
	adoptUnlistedUntilWait(t, rig, second)
	ado := second.attachWaitOf(id)
	resumeWithheld(t, rig, second, id, pid)
	<-ado.left
	if notices := interruptedNotices(sink.got()); len(notices) != 1 || notices[0].Body != restartedReason {
		t.Fatalf("after refused clear, want one interruption without resume, got %+v", notices)
	}
	if err := second.Resume(t.Context(), id); err == nil || !strings.Contains(err.Error(), "previous holder") {
		t.Fatalf("resume with stale holder: %v", err)
	}
	if got := mustState(t, rig.s, id); got != stateInterrupted {
		t.Fatalf("state after refused clear = %q, want interrupted", got)
	}
	if n := stdinLinesWith(t, dir, resumePrompt); n != 0 {
		t.Fatalf("old child received %d resume prompts", n)
	}
	if err := host.Clear(t.Context(), id); err != nil {
		t.Fatal(err)
	}
}

// TestReadoptHoldsNoStartWhileHolderWithholds checks that a re-adoption whose holder holds its session lock and withholds its answer
// does not hold up the start. Reconcile returns once the re-adoption reports its attach wait, and while the wait lasts the session, its
// step or its unwritten prompt, and its holder are left as they are, with nothing stopped, killed or cleared. Once the holder answers,
// the session is live and its prompt is written once. Close ends a waiting re-adoption with nothing recorded, and its holder runs on.
func TestReadoptHoldsNoStartWhileHolderWithholds(t *testing.T) {
	t.Parallel()
	t.Run("mid-turn engine session", func(t *testing.T) {
		t.Parallel()
		checkWithheldEngineSession(t)
	})
	t.Run("mid-turn step", func(t *testing.T) {
		t.Parallel()
		checkWithheldStep(t)
	})
	t.Run("stored unapplied prompt", func(t *testing.T) {
		t.Parallel()
		checkWithheldUnappliedPrompt(t)
	})
	t.Run("close while waiting", func(t *testing.T) {
		t.Parallel()
		checkWithheldCloseRecordsNothing(t)
	})
	t.Run("step whose holder ends", func(t *testing.T) {
		t.Parallel()
		checkWithheldStepEndsWhenHolderEnds(t)
	})
	t.Run("settle neither re-adopts nor drains", func(t *testing.T) {
		t.Parallel()
		checkWithheldSettleResumes(t, true)
	})
	t.Run("settle after unlisted start", func(t *testing.T) {
		t.Parallel()
		checkWithheldSettleResumes(t, false)
	})
}

// errClearRefused is the error clearFailingHost's Clear returns.
var errClearRefused = errors.New("clear refused")
