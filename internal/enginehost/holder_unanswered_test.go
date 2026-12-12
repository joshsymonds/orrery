package enginehost

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/node"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/waittest"
)

// unansweredEpic is the epic the epic cases name, on host b.
const unansweredEpic = "synthetic-repo-0a1b2c3/epic-holder-unanswered"

// unansweredCaller is the session that calls the step of the caller case.
const unansweredCaller = "fedcba9876543210fedcba9876543210"

// unansweredCase is one re-adopted step whose holder withholds its answer. prompt is STALL, which leaves its turn running, or
// BGAGENT, which ends its turn with a background agent listed, so the step is idle with no turn running. epic names the epic
// the step wakes, and caller, when set on a step with no epic, names its caller. loadErr is what the host's load read gives,
// or nil for a load read at 12.5%.
type unansweredCase struct {
	prompt  string
	epic    string
	caller  bool
	loadErr error
}

// wakes reports whether the step of c wakes anyone: its epic, or its caller when it has none. A step with neither keeps only
// its doing line.
func (c unansweredCase) wakes() bool {
	return c.epic != "" || c.caller
}

// unansweredWake is one holder-unanswered wake stored for a step: its trigger id or caller wake id, and its cause.
type unansweredWake struct {
	id, cause string
}

// TestHolderUnansweredWakes covers R5: a re-adopted step whose holder holds its session lock and has not answered its re-attach
// wakes its epic, or its caller, once each silent span of watchSilence has passed since the wait began, turn or no turn. The wake
// names the step, its host and holder session, the wait's start, and the host's load. Between the spans nothing is stored, and no
// monitor is asked and no nudge sent while the holder withholds. Nothing stops or clears the holder, and the step does not end. A
// step with neither shows the wait in its doing line.
func TestHolderUnansweredWakes(t *testing.T) {
	t.Parallel()
	t.Run("re-adopted step with an epic", func(t *testing.T) {
		t.Parallel()
		checkHolderUnanswered(t, unansweredCase{prompt: "STALL", epic: unansweredEpic})
	})
	t.Run("idle step with an epic", func(t *testing.T) {
		t.Parallel()
		checkHolderUnanswered(t, unansweredCase{prompt: "BGAGENT", epic: unansweredEpic})
	})
	t.Run("step with no epic and a caller", func(t *testing.T) {
		t.Parallel()
		checkHolderUnanswered(t, unansweredCase{
			prompt: "STALL", caller: true, loadErr: errors.New("fake host load refused"),
		})
	})
	t.Run("step with neither", func(t *testing.T) {
		t.Parallel()
		checkHolderUnanswered(t, unansweredCase{prompt: "STALL"})
	})
	t.Run("open tool call does not move the span", func(t *testing.T) {
		t.Parallel()
		checkHolderSpanWithOpenCall(t)
	})
}

// checkHolderSpanWithOpenCall checks at the watch that a silent span of a holder's attach wait counts from the wait's start while a
// main-conversation tool call is open, as it does with none. The call opens after the wait began, so it moves no span, and no trip
// is due while the wait lasts. A re-adopted step has no call open during its wait, so this is the watch's own rule.
func checkHolderSpanWithOpenCall(t *testing.T) {
	t.Helper()
	w := newStepWatch(watchEpoch(), watchLoopModelLimit)
	w.event(watchEpoch(), session.Started{})
	w.holderWait(watchEpoch(), hostexec.AttachWait{Waiting: true, Since: watchEpoch()})
	w.event(watchAt(time.Minute), session.ToolCallStarted{ToolUseID: watchToolID, Name: "Bash"})
	if _, passed := w.holderPassed(watchAt(watchSilence - time.Second)); passed {
		t.Fatal("a silent span passed a second before its end, want none")
	}
	span, passed := w.holderPassed(watchAt(watchSilence))
	if !passed || span.spans != 1 || !span.due.Equal(watchAt(watchSilence)) {
		t.Fatalf("silent span at its end = %+v passed %v, want the first span due at %v",
			span, passed, watchAt(watchSilence))
	}
	if _, due := w.due(watchAt(watchSilence)); due {
		t.Fatal("a trip is due while the holder withholds its answer, want none")
	}
	w.holderWoke(span)
	if next, _ := w.next(watchAt(watchSilence)); !next.Equal(watchAt(2 * watchSilence)) {
		t.Fatalf("next moment after the first span's wake = %v, want the second span's end %v",
			next, watchAt(2*watchSilence))
	}
}

// checkHolderUnanswered runs the step of c on b, withholds its holder, re-adopts it, and ticks its clock through the silent spans of
// its holder's wait. It checks each clause of R5 at each moment: the wakes stored, the doing line, the holder kept, the step open, no
// monitor call, and the watch counting afresh once the holder answers.
func checkHolderUnanswered(t *testing.T, c unansweredCase) {
	t.Helper()
	rig := newUnreachableRig(t)
	ctx := t.Context()
	dir := t.TempDir()
	if c.epic != "" {
		created := fixedClock()
		if err := rig.s.CreateEpic(ctx, store.ChangeRow{
			ID: c.epic, Repository: t.TempDir(), Host: "b", Created: created, Changed: created,
		}); err != nil {
			t.Fatalf("CreateEpic: %v", err)
		}
	}
	add := store.StepAdd{
		ID: stepA, Agent: inlineAgentName, Prompt: c.prompt, Schema: stepSchema, Workspace: dir, Host: "b",
		Epic: c.epic, ModelLimit: watchLoopModelLimit,
	}
	if c.caller {
		caller := store.EngineAdd{ID: unansweredCaller, Dir: dir, State: "idle"}
		if err := rig.s.ApplyEngine(ctx, []store.EngineOp{caller}, fixedClock()); err != nil {
			t.Fatalf("store the caller: %v", err)
		}
		add.Caller = store.EpicCaller{Session: unansweredCaller}
	}
	first := rig.manager(t, nil)
	if err := first.StartStep(ctx, StepSession{
		ID: stepA, Dir: dir, Prompt: c.prompt, Agent: inlineAgentName, Agents: inlineAgentsJSON, Schema: stepSchema,
		Host: "b", Observer: &stepObserver{}, Ops: []store.EngineOp{add},
	}); err != nil {
		t.Fatalf("StartStep on b: %v", err)
	}
	if c.prompt == "BGAGENT" {
		waitIdle(t, rig, stepA)
	} else {
		waitHistory(
			t,
			engineOf(first),
			rig.path,
			stepA,
			"the stalled step's unfinished text",
			func(h store.EngineHistory) bool {
				return len(h.Unfinished) == 1
			},
		)
	}
	first.Close()

	pid := withholdOnRestart(t, rig, stepA)
	// The attach clock stands still until reconcileUntilWait moves it, so the first attempt of the re-adoption starts at this reading,
	// and that attempt's wait reports it as its start. The step's run is built lead before that, so its watch has counted lead of
	// silence by the time the wait is read: a watch that let the wait's silence trip would trip at its first check.
	since := rig.fleet.AttachClockNow(t, "b")
	const lead = 15 * time.Minute
	clock := &watchLoopClock{at: since.Add(-lead)}
	timers := &stepDeadlineTimers{}
	second := rig.manager(t, nil)
	steps := unansweredSteps(t, rig, second, clock, timers, c.loadErr)
	if err := steps.Readopt(ctx, second); err != nil {
		t.Fatalf("Readopt: %v", err)
	}
	reconcileUntilWait(t, rig, second)
	wait, _ := second.HolderWait(stepA)
	if !wait.Waiting || !second.StepLive(stepA) {
		t.Fatalf("holder wait %+v with step live %v, want the holder waiting for its step",
			wait, second.StepLive(stepA))
	}
	if !wait.Since.Equal(since) {
		t.Fatalf("attach wait since %v, want the first attempt's %v", wait.Since, since)
	}
	clock.set(since.Sub(watchEpoch()))
	if err := steps.Reconcile(ctx); err != nil {
		t.Fatalf("Reconcile of the steps: %v", err)
	}
	run := unansweredRun(t, steps, stepA)
	stepDeadlineWantArmed(t, run, timers, watchSilence)
	modelAtWait := run.watch.modelTime()
	requireHolderKept(t, rig, stepA, pid)

	// The first span passes: its wake is stored once, and nothing else is.
	first10 := since.Add(watchSilence)
	unansweredTick(t, clock, timers, run, first10)
	wantHolderWakes(t, rig, c, since, first10)
	wantOpenAndQuiet(t, rig, since)
	stepDeadlineWantArmed(t, run, timers, watchSilence)

	// A check within the span after the first wake adds no wake, and arms the time left before the next span ends.
	unansweredTick(t, clock, timers, run, since.Add(15*time.Minute))
	wantHolderWakes(t, rig, c, since, first10)
	wantOpenAndQuiet(t, rig, since)
	stepDeadlineWantArmed(t, run, timers, 5*time.Minute)

	// The second span passes, and a further wake is stored for it.
	first20 := since.Add(2 * watchSilence)
	unansweredTick(t, clock, timers, run, first20)
	wantHolderWakes(t, rig, c, since, first10, first20)
	wantOpenAndQuiet(t, rig, since)
	requireHolderKept(t, rig, stepA, pid)

	// The holder answers: the wait ends with no further wake, the wait is no model time, and the watch counts from the answer.
	resumeWithheld(t, rig, second, stepA, pid)
	// The loop takes the answer with no event to hand it, so it re-arms on its own. A turn that runs is due its periodic check, which
	// counts from the answer and not from the wait's start, and an idle step has no deadline at all. Until then the loop still arms
	// the holder's span.
	waittest.Until(t, nil, "the loop to re-arm once its holder answers", func() bool {
		deadline, armed := timers.armedDuration()
		if c.prompt == "STALL" {
			return armed && deadline == watchPeriod
		}
		return !armed
	})
	if got := run.watch.modelTime(); got != modelAtWait {
		t.Fatalf("model time after the holder answered = %v, want the %v read at the wait: the wait is no model time",
			got, modelAtWait)
	}
	wantHolderWakes(t, rig, c, since, first10, first20)
	requireNoMonitorVerdict(t, rig)
	if row := stepRowOf(t, steps, stepA); row.End != "" {
		t.Fatalf("End = %q after the holder answered, want the step open", row.End)
	}
	requireHolderKept(t, rig, stepA, pid)
}

// waitIdle waits until the step's turn end is stored with its background agent listed, and its session has consumed every line its
// holder holds: its replay begins where its consumed offset ends, and no turn runs.
func waitIdle(t *testing.T, rig unreachableRig, id string) {
	t.Helper()
	what := "the idle step's turn end with its background agent listed, and every line consumed"
	waittest.Until(t, nil, what, func() bool {
		turn, found, err := rig.s.StepTurn(t.Context(), id)
		if err != nil {
			t.Fatalf("read turn end of step %s: %v", id, err)
		}
		row := engineRowsOf(t, rig.s, id)[id]
		return found && turn.Awaited && row.ReplayFrom == row.Consumed
	})
}

// unansweredLoad returns the HostLoad of the test's Steps: a load of 12.5% of the host's CPUs and memory at 40%, or loadErr when it
// is set.
func unansweredLoad(loadErr error) func(context.Context, string) (node.Load, error) {
	return func(context.Context, string) (node.Load, error) {
		if loadErr != nil {
			return node.Load{}, loadErr
		}
		return node.Load{LoadPercent: 12.5, MemoryPercent: 40}, nil
	}
}

// unansweredSteps returns a Steps over rig's store that runs its re-adopted steps through sessions, with the test's clock and
// deadline timers, and whose host load is unansweredLoad(loadErr). Its Close runs at the end of the test.
func unansweredSteps(
	t *testing.T,
	rig unreachableRig,
	sessions stepSessions,
	clock *watchLoopClock,
	timers *stepDeadlineTimers,
	loadErr error,
) *Steps {
	t.Helper()
	steps := NewSteps(StepsConfig{
		Sessions:     sessions,
		Store:        rig.s,
		Writer:       rig.writer,
		Worktrees:    t.TempDir(),
		Environ:      []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir()},
		Logger:       slog.New(slog.DiscardHandler),
		Now:          clock.now,
		NewTimer:     timers.newTimer,
		GateStateDir: holderRoot(t),
		GateScope:    fakeSystemdRunPath(t),
		Host:         "a",
		Hosts:        hostexec.Map{"a": hostexec.NewLocal(), "b": hostexec.NewLocal()},
		HostLoad:     unansweredLoad(loadErr),
	})
	t.Cleanup(steps.Close)
	return steps
}

// unansweredRun returns the loop of step id in steps, which the test reads its deadline and its watch through.
func unansweredRun(t *testing.T, steps *Steps, id string) *stepRun {
	t.Helper()
	steps.mu.Lock()
	defer steps.mu.Unlock()
	run := steps.runs[id]
	if run == nil {
		t.Fatalf("no loop runs step %s", id)
	}
	return run
}

// unansweredTick moves the step's clock to at and fires its armed deadline there, as the timer of that moment would. It returns once
// the run has handled the check and armed its next deadline.
func unansweredTick(t *testing.T, clock *watchLoopClock, timers *stepDeadlineTimers, run *stepRun, at time.Time) {
	t.Helper()
	clock.set(at.Sub(watchEpoch()))
	stepDeadlineSettle(t, run)
	if !timers.fire(clock.now()) {
		t.Fatalf("no deadline armed for %v", at)
	}
	stepDeadlineSettle(t, run)
}

// holderWakesOf returns the holder-unanswered wakes stored for the step of c: the triggers of its epic, or the caller wakes of
// the step. A step with neither stores none.
func holderWakesOf(t *testing.T, rig unreachableRig, c unansweredCase) []unansweredWake {
	t.Helper()
	var wakes []unansweredWake
	switch {
	case c.epic != "":
		triggers, err := rig.s.TurnTriggers(t.Context(), c.epic, 0)
		if err != nil {
			t.Fatalf("list triggers of epic %s: %v", c.epic, err)
		}
		for _, trigger := range triggers {
			if !strings.HasPrefix(trigger.ID, "holder-unanswered:") {
				continue
			}
			if trigger.State != "pending" {
				t.Fatalf("trigger %s of epic %s is %q, want pending", trigger.ID, c.epic, trigger.State)
			}
			wakes = append(wakes, unansweredWake{id: trigger.ID, cause: trigger.Cause})
		}
	case c.caller:
		all, err := rig.s.CallerWakes(t.Context())
		if err != nil {
			t.Fatalf("list caller wakes: %v", err)
		}
		for _, wake := range all {
			if wake.Step.ID == stepA && strings.HasPrefix(wake.Event, "holder-unanswered:") {
				wakes = append(wakes, unansweredWake{id: wake.Event, cause: wake.Cause})
			}
		}
	}
	return wakes
}

// wantHolderWakes asserts that the holder-unanswered wakes stored for the step of c are one per span passed, in order, each due at
// the moment in due, and that each names the step, its host and holder session, the wait's start and the host's load. A step with
// neither stores none, so the wakes are not checked for it. Every step stores one holder verdict per span passed, whether or not it
// has a wake, so the verdicts stored are counted against due for each.
func wantHolderWakes(t *testing.T, rig unreachableRig, c unansweredCase, since time.Time, due ...time.Time) {
	t.Helper()
	row, err := rig.s.Step(t.Context(), stepA)
	if err != nil {
		t.Fatalf("read step %s: %v", stepA, err)
	}
	if n := countVerdicts(row.Verdicts, holderWaitKind); n != len(due) {
		t.Fatalf("holder verdicts = %d, want %d: one per span passed", n, len(due))
	}
	if !c.wakes() {
		return
	}
	var wantIDs []string
	for _, at := range due {
		wantIDs = append(wantIDs, fmt.Sprintf("holder-unanswered:%s:%d", stepA, at.Unix()))
	}
	got := holderWakesOf(t, rig, c)
	ids := make([]string, 0, len(got))
	for _, wake := range got {
		ids = append(ids, wake.id)
	}
	if !slices.Equal(ids, wantIDs) {
		t.Fatalf("holder wakes = %q, want %q", ids, wantIDs)
	}
	load := "12.5% of its CPUs, memory 40.0%"
	if c.loadErr != nil {
		load = "could not be read: " + c.loadErr.Error()
	}
	for _, wake := range got {
		watchLoopWantContains(t, wake.cause,
			"step "+stepA+" on host b",
			"its holder session "+stepA+" holds its session lock and has not answered its re-attach, since "+
				since.UTC().Format(time.RFC3339)+".",
			"The host's load: "+load+".",
		)
	}
}

// wantOpenAndQuiet asserts what holds while the step's holder withholds its answer: its doing line shows the wait since since, the
// step has not ended, and the monitor was asked nothing and no nudge was sent.
func wantOpenAndQuiet(t *testing.T, rig unreachableRig, since time.Time) {
	t.Helper()
	row, err := rig.s.Step(t.Context(), stepA)
	if err != nil {
		t.Fatalf("read step %s: %v", stepA, err)
	}
	want := "waiting since " + since.UTC().Format(time.RFC3339) + " for its holder to answer its re-attach"
	if row.Doing != want {
		t.Fatalf("doing = %q, want %q", row.Doing, want)
	}
	if row.End != "" {
		t.Fatalf("End = %q while the holder withholds its answer, want the step open", row.End)
	}
	requireNoMonitorVerdict(t, rig)
}

// requireNoMonitorVerdict fails unless the step holds no verdict of the monitor. A monitor call, and a nudge after one, store a
// verdict, so a holder's wait that let the watch trip would show here.
func requireNoMonitorVerdict(t *testing.T, rig unreachableRig) {
	t.Helper()
	row, err := rig.s.Step(t.Context(), stepA)
	if err != nil {
		t.Fatalf("read step %s: %v", stepA, err)
	}
	if n := countVerdicts(row.Verdicts, watchLoopKind); n != 0 {
		t.Fatalf("monitor verdicts = %d on a step whose holder withholds its answer, want none: %+v", n, row.Verdicts)
	}
}

// countVerdicts returns how many of verdicts are of kind.
func countVerdicts(verdicts []store.StepVerdict, kind string) int {
	n := 0
	for _, verdict := range verdicts {
		if verdict.Kind == kind {
			n++
		}
	}
	return n
}
