package enginehost

import (
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/store"
)

// watchEpoch is the clock reading at which every watch in these tests starts.
func watchEpoch() time.Time { return time.Date(2026, time.November, 11, 12, 0, 0, 0, time.UTC) }

// watchToolID is the id of the main-conversation tool call these tests open and close.
const watchToolID = "a"

// watchAt is the clock reading d after watchEpoch.
func watchAt(d time.Duration) time.Time { return watchEpoch().Add(d) }

// watchNewAt returns a watch for a step that started at watchEpoch with the given model-time limit.
func watchNewAt(limit time.Duration) *stepWatch { return newStepWatch(watchEpoch(), limit) }

// watchWantDue asserts that a trip of kind want is due at d and returns it.
func watchWantDue(t *testing.T, w *stepWatch, d time.Duration, want watchTripKind) watchTrip {
	t.Helper()
	trip, ok := w.due(watchAt(d))
	if !ok {
		t.Fatalf("at %s: no trip due, want %s", d, want)
	}
	if trip.Kind != want {
		t.Fatalf("at %s: %s trip due, want %s", d, trip.Kind, want)
	}
	if trip.Why == "" {
		t.Fatalf("at %s: %s trip has no Why", d, trip.Kind)
	}
	return trip
}

// watchWantQuiet asserts that no trip is due at d.
func watchWantQuiet(t *testing.T, w *stepWatch, d time.Duration) {
	t.Helper()
	if trip, ok := w.due(watchAt(d)); ok {
		t.Fatalf("at %s: %s trip due, want none", d, trip.Kind)
	}
}

// watchApply applies verdict to trip at d and returns the action.
func watchApply(w *stepWatch, d time.Duration, trip watchTrip, verdict string) watchAction {
	return w.apply(watchAt(d), trip, verdict, "doing "+string(trip.Kind))
}

// watchNudgeLands applies verdict to trip at d, asserts that it calls for a nudge, and lands that nudge at d, as the run
// does once its interrupt lands.
func watchNudgeLands(t *testing.T, w *stepWatch, d time.Duration, trip watchTrip, verdict string) {
	t.Helper()
	if got := watchApply(w, d, trip, verdict); got != (watchAction{Kind: watchActNudge}) {
		t.Fatalf("%s trip judged %s at %s: got %+v, want a nudge", trip.Kind, verdict, d, got)
	}
	w.nudged(watchAt(d), trip, verdict, "doing "+string(trip.Kind))
}

// watchPeriodicChecks answers each periodic check due after from and before until with a progressing verdict.
func watchPeriodicChecks(t *testing.T, w *stepWatch, from, until time.Duration) {
	t.Helper()
	for d := from + 5*time.Minute; d < until; d += 5 * time.Minute {
		trip := watchWantDue(t, w, d, watchTripPeriodic)
		watchApply(w, d, trip, watchVerdictProgressing)
	}
}

// watchStart starts a turn at d.
func watchStart(w *stepWatch, d time.Duration) {
	w.event(watchAt(d), session.Started{})
}

// watchEnd ends the running turn at d.
func watchEndTurn(w *stepWatch, d time.Duration) {
	w.event(watchAt(d), session.TurnEnded{})
}

// watchOpen opens the main-conversation tool call at d.
func watchOpen(w *stepWatch, d time.Duration) {
	w.event(watchAt(d), session.ToolCallStarted{ToolUseID: watchToolID, Name: "Bash"})
}

// watchClose closes the main-conversation tool call at d with its tool result.
func watchClose(w *stepWatch, d time.Duration) {
	w.event(watchAt(d), session.Block{Kind: session.BlockToolResult, Role: "user", ToolUseID: watchToolID})
}

// watchInterrupt models a nudge's interrupt at d: the running turn ends a second later and the nudge's turn begins a
// second after that.
func watchInterrupt(w *stepWatch, d time.Duration) {
	watchEndTurn(w, d+time.Second)
	watchStart(w, d+2*time.Second)
}

// watchNotice reports an informational notice at d, which is an event that resets the silence count.
func watchNotice(w *stepWatch, d time.Duration) {
	w.event(watchAt(d), session.Notice{Kind: session.NoticeInformational, Text: "note"})
}

// Silence and periodic counts run only on model time: a turn with no open main-conversation tool call.
func TestWatchSilenceCountsModelTimeOnly(t *testing.T) {
	t.Parallel()
	w := watchNewAt(time.Hour)
	watchStart(w, 0)
	watchOpen(w, time.Minute)
	// Eleven minutes of wall time pass with the call open, and its tool_stuck trip comes at each five minutes of it.
	// Silence must not have accrued, so each trip is the call's, not silent.
	trip := watchWantDue(t, w, 6*time.Minute, watchTripToolStuck)
	watchApply(w, 6*time.Minute, trip, watchVerdictLongCommand)
	trip = watchWantDue(t, w, 11*time.Minute, watchTripToolStuck)
	watchApply(w, 11*time.Minute, trip, watchVerdictLongCommand)
	watchClose(w, 12*time.Minute)
	// Model time resumes at the tool result, so the periodic check is due five minutes after the last verdict, and the
	// silent trip ten minutes after the result.
	watchApply(w, 16*time.Minute, watchWantDue(t, w, 16*time.Minute, watchTripPeriodic), watchVerdictProgressing)
	watchWantDue(t, w, 22*time.Minute, watchTripSilent)
}

// Time between turns is not model time: the overtime limit counts only the two turns' running time.
func TestWatchTimeBetweenTurnsIsNotModelTime(t *testing.T) {
	t.Parallel()
	w := watchNewAt(30 * time.Minute)
	watchStart(w, 0)
	watchEndTurn(w, 10*time.Minute)
	watchStart(w, 60*time.Minute)
	watchNotice(w, 65*time.Minute)
	watchNotice(w, 70*time.Minute)
	// Model time is 10 minutes plus 15 minutes, which is under the 30 minute limit.
	watchApply(w, 75*time.Minute, watchWantDue(t, w, 75*time.Minute, watchTripPeriodic), watchVerdictProgressing)
	// Five more model minutes reach the limit.
	watchWantDue(t, w, 80*time.Minute, watchTripOvertime)
}

// A silent trip at ten minutes of model time that the monitor judges progressing carries the step on: nothing is sent,
// and the next silent trip is ten more minutes of silence on. Its why names the whole silence.
func TestWatchSilentProgressingCarriesOn(t *testing.T) {
	t.Parallel()
	w := watchNewAt(2 * time.Hour)
	watchStart(w, 0)
	watchApply(w, 5*time.Minute, watchWantDue(t, w, 5*time.Minute, watchTripPeriodic), watchVerdictProgressing)
	// Silent wins over the periodic check that is also due at ten minutes.
	silent := watchWantDue(t, w, 10*time.Minute, watchTripSilent)
	if got := watchApply(w, 10*time.Minute, silent, watchVerdictProgressing); got != (watchAction{Kind: watchActNone}) {
		t.Fatalf("silent trip judged progressing: got %+v, want none", got)
	}
	watchApply(w, 15*time.Minute, watchWantDue(t, w, 15*time.Minute, watchTripPeriodic), watchVerdictProgressing)
	watchWantQuiet(t, w, 19*time.Minute)
	silent = watchWantDue(t, w, 20*time.Minute, watchTripSilent)
	if !strings.Contains(silent.Why, "20m0s") {
		t.Fatalf("second silent why = %q, want it to name the twenty minutes of silence", silent.Why)
	}
	if got := watchApply(w, 20*time.Minute, silent, watchVerdictLongCommand); got != (watchAction{Kind: watchActNone}) {
		t.Fatalf("silent trip judged long_command: got %+v, want none", got)
	}
	// An event restarts the silence count from zero.
	watchNotice(w, 21*time.Minute)
	watchApply(w, 25*time.Minute, watchWantDue(t, w, 25*time.Minute, watchTripPeriodic), watchVerdictProgressing)
	watchWantDue(t, w, 31*time.Minute, watchTripSilent)
}

// Any event resets the silence count, not only tool results.
func TestWatchAnyEventResetsSilence(t *testing.T) {
	t.Parallel()
	w := watchNewAt(time.Hour)
	watchStart(w, 0)
	watchNotice(w, 9*time.Minute)
	// The periodic check is due at ten minutes, but silence is one minute since the notice.
	watchApply(w, 10*time.Minute, watchWantDue(t, w, 10*time.Minute, watchTripPeriodic), watchVerdictProgressing)
	watchWantDue(t, w, 19*time.Minute, watchTripSilent)
}

// A tool call open five minutes is stuck. Silence does not accrue while it is open.
func TestWatchToolStuckAtThirtyMinutes(t *testing.T) {
	t.Parallel()
	w := watchNewAt(time.Hour)
	watchStart(w, 0)
	watchOpen(w, 0)
	watchWantQuiet(t, w, 4*time.Minute+59*time.Second)
	trip := watchWantDue(t, w, 5*time.Minute, watchTripToolStuck)
	if trip.ToolUseID != watchToolID {
		t.Fatalf("tool_stuck names call %q, want %q", trip.ToolUseID, watchToolID)
	}
}

// A long_command verdict extends the named call on each of its trips: the call trips again five minutes after each
// verdict, and its time never ends the step.
func TestWatchLongCommandExtendsOnEachTrip(t *testing.T) {
	t.Parallel()
	w := watchNewAt(3 * time.Hour)
	watchStart(w, 0)
	watchOpen(w, 0)
	for _, at := range []time.Duration{5 * time.Minute, 10 * time.Minute, 15 * time.Minute} {
		watchPeriodicChecks(t, w, at-5*time.Minute, at)
		watchWantQuiet(t, w, at-time.Minute)
		trip := watchWantDue(t, w, at, watchTripToolStuck)
		if got := watchApply(w, at, trip, watchVerdictLongCommand); got != (watchAction{Kind: watchActExtend}) {
			t.Fatalf("tool_stuck at %s: got %+v, want extend", at, got)
		}
	}
}

// Overtime wins over tool_stuck and periodic when all three are due.
func TestWatchTripOrderOvertimeFirst(t *testing.T) {
	t.Parallel()
	w := watchNewAt(20 * time.Minute)
	watchStart(w, 0)
	watchNotice(w, 5*time.Minute)
	watchNotice(w, 10*time.Minute)
	watchNotice(w, 15*time.Minute)
	// Twenty minutes of model time have passed when the call opens.
	watchOpen(w, 20*time.Minute)
	watchWantDue(t, w, 50*time.Minute, watchTripOvertime)
}

// Overtime asks the monitor at the step's model-time limit, and a progressing verdict carries the step on: the next
// overtime trip is one more limit of model time on, and its why names the model time used.
func TestWatchOvertimeAsksAtEachLimit(t *testing.T) {
	t.Parallel()
	w := watchNewAt(10 * time.Minute)
	watchStart(w, 0)
	// At nine minutes the only trip is the periodic check, so overtime has not reached its limit yet.
	watchApply(w, 9*time.Minute, watchWantDue(t, w, 9*time.Minute, watchTripPeriodic), watchVerdictProgressing)
	trip := watchWantDue(t, w, 10*time.Minute, watchTripOvertime)
	if got := watchApply(w, 10*time.Minute, trip, watchVerdictProgressing); got != (watchAction{Kind: watchActNone}) {
		t.Fatalf("overtime judged progressing: got %+v, want none", got)
	}
	watchNotice(w, 14*time.Minute)
	watchApply(w, 15*time.Minute, watchWantDue(t, w, 15*time.Minute, watchTripPeriodic), watchVerdictProgressing)
	watchNotice(w, 19*time.Minute)
	watchWantQuiet(t, w, 19*time.Minute+30*time.Second)
	trip = watchWantDue(t, w, 20*time.Minute, watchTripOvertime)
	if !strings.Contains(trip.Why, "20m0s") {
		t.Fatalf("second overtime why = %q, want it to name twenty minutes of model time", trip.Why)
	}
	if got := watchApply(w, 20*time.Minute, trip, watchVerdictLongCommand); got != (watchAction{Kind: watchActNone}) {
		t.Fatalf("overtime judged long_command: got %+v, want none", got)
	}
}

// A progressing or long_command verdict on each trip kind carries the step on: its action is none, or extend for a
// stuck call, and the backstop that tripped counts afresh, so the same trip is not due again at the next check.
func TestWatchCarryOnVerdictRestartsTheTrippedBackstop(t *testing.T) {
	t.Parallel()
	kinds := []struct {
		kind  watchTripKind
		limit time.Duration
		at    time.Duration
		open  bool
		carry watchActionKind
	}{
		{kind: watchTripOvertime, limit: 4 * time.Minute, at: 4 * time.Minute, carry: watchActNone},
		{kind: watchTripToolStuck, limit: time.Hour, at: 5 * time.Minute, open: true, carry: watchActExtend},
		{kind: watchTripSilent, limit: time.Hour, at: 10 * time.Minute, carry: watchActNone},
	}
	for _, k := range kinds {
		for _, verdict := range []string{watchVerdictProgressing, watchVerdictLongCommand} {
			t.Run(string(k.kind)+" "+verdict, func(t *testing.T) {
				t.Parallel()
				w := watchNewAt(k.limit)
				watchStart(w, 0)
				if k.open {
					watchOpen(w, 0)
				}
				watchPeriodicChecks(t, w, 0, k.at)
				trip := watchWantDue(t, w, k.at, k.kind)
				if got := watchApply(w, k.at, trip, verdict); got != (watchAction{Kind: k.carry}) {
					t.Fatalf("got %+v, want %s", got, k.carry)
				}
				watchWantQuiet(t, w, k.at+stepCheckRetry)
			})
		}
	}
}

// A looping or wedged verdict on any trip nudges the step. The nudge is open once it lands, and the next looping or
// wedged verdict ends the step with that verdict.
func TestWatchLoopingOrWedgedNudgesThenEnds(t *testing.T) {
	t.Parallel()
	kinds := []struct {
		kind  watchTripKind
		limit time.Duration
		at    time.Duration
		open  bool
	}{
		{kind: watchTripOvertime, limit: 4 * time.Minute, at: 4 * time.Minute},
		{kind: watchTripToolStuck, limit: 2 * time.Hour, at: 5 * time.Minute, open: true},
		{kind: watchTripSilent, limit: time.Hour, at: 10 * time.Minute},
		{kind: watchTripPeriodic, limit: time.Hour, at: 5 * time.Minute},
	}
	for _, k := range kinds {
		for _, verdict := range []string{watchVerdictLooping, watchVerdictWedged} {
			t.Run(string(k.kind)+" "+verdict, func(t *testing.T) {
				t.Parallel()
				w := watchNewAt(k.limit)
				watchStart(w, 0)
				if k.open {
					watchOpen(w, 0)
				}
				if k.kind == watchTripPeriodic {
					watchNotice(w, k.at-time.Minute)
				}
				watchPeriodicChecks(t, w, 0, k.at)
				watchNudgeLands(t, w, k.at, watchWantDue(t, w, k.at, k.kind), verdict)
				// The nudge's interrupt ends the turn and its text starts the next. Its first trip, by five minutes in, is
				// its periodic check, or overtime for the step whose short limit comes round first.
				watchInterrupt(w, k.at)
				next := k.at + 2*time.Second + watchPeriod
				watchNotice(w, next-time.Second)
				trip, ok := w.due(watchAt(next))
				if !ok {
					t.Fatalf("no trip due at %s after the nudge", next)
				}
				want := watchAction{Kind: watchActEnd, End: watchEnd(verdict)}
				if got := watchApply(w, next, trip, verdict); got != want {
					t.Fatalf("second %s: got %+v, want %+v", verdict, got, want)
				}
			})
		}
	}
}

// A verdict that carries the step on closes the open nudge, so the next looping verdict nudges again instead of ending
// the step.
func TestWatchCarryOnVerdictClosesTheNudge(t *testing.T) {
	t.Parallel()
	w := watchNewAt(time.Hour)
	watchStart(w, 0)
	watchNotice(w, 4*time.Minute)
	watchNudgeLands(t, w, 5*time.Minute, watchWantDue(t, w, 5*time.Minute, watchTripPeriodic), watchVerdictWedged)
	watchInterrupt(w, 5*time.Minute)
	const next = 5*time.Minute + 2*time.Second
	watchNotice(w, next+4*time.Minute)
	watchApply(
		w,
		next+5*time.Minute,
		watchWantDue(t, w, next+5*time.Minute, watchTripPeriodic),
		watchVerdictProgressing,
	)
	if w.nudgeIsOpen() {
		t.Fatal("the nudge is still open after a progressing verdict")
	}
	watchNotice(w, next+9*time.Minute)
	watchNudgeLands(t, w, next+10*time.Minute, watchWantDue(t, w, next+10*time.Minute, watchTripPeriodic),
		watchVerdictLooping)
	if !w.nudgeIsOpen() {
		t.Fatal("the second nudge is not open once it landed")
	}
}

// A nudge apply calls for changes nothing until it lands: a looping verdict whose interrupt failed leaves the next
// looping verdict a nudge too, not an end.
func TestWatchNudgeCountsOnlyOnceLanded(t *testing.T) {
	t.Parallel()
	w := watchNewAt(time.Hour)
	watchStart(w, 0)
	watchNotice(w, 4*time.Minute)
	trip := watchWantDue(t, w, 5*time.Minute, watchTripPeriodic)
	if got := watchApply(w, 5*time.Minute, trip, watchVerdictLooping); got != (watchAction{Kind: watchActNudge}) {
		t.Fatalf("first looping: got %+v, want nudge", got)
	}
	watchNotice(w, 9*time.Minute)
	trip = watchWantDue(t, w, 10*time.Minute, watchTripPeriodic)
	if got := watchApply(w, 10*time.Minute, trip, watchVerdictLooping); got != (watchAction{Kind: watchActNudge}) {
		t.Fatalf("looping after a nudge that never landed: got %+v, want nudge", got)
	}
	if w.nudgeIsOpen() {
		t.Fatal("a nudge is open though none landed")
	}
}

// A failed monitor call asks again after a wait that starts at thirty seconds and doubles with each failure in a row, up
// to ten minutes. No trip is due before the wait has passed, next reports the wait's end, and a verdict ends the waiting.
func TestWatchFailedCallWaitsAndAsksAgain(t *testing.T) {
	t.Parallel()
	w := watchNewAt(24 * time.Hour)
	watchStart(w, 0)
	at := 10 * time.Minute
	trip := watchWantDue(t, w, at, watchTripSilent)
	waits := []time.Duration{
		30 * time.Second, time.Minute, 2 * time.Minute, 4 * time.Minute, 8 * time.Minute, 10 * time.Minute,
		10 * time.Minute,
	}
	for i, wait := range waits {
		w.failed(watchAt(at))
		if moment, ok := w.next(watchAt(at)); !ok || !moment.Equal(watchAt(at+wait)) {
			t.Fatalf("failure %d: next = %v, %v, want the wait's end %v", i+1, moment, ok, watchAt(at+wait))
		}
		watchWantQuiet(t, w, at+wait-time.Second)
		at += wait
		trip = watchWantDue(t, w, at, watchTripSilent)
	}
	if got := watchApply(w, at, trip, watchVerdictProgressing); got != (watchAction{Kind: watchActNone}) {
		t.Fatalf("silent judged progressing after the failures: got %+v, want none", got)
	}
	// A verdict ends the waiting, so the next failure waits thirty seconds again.
	watchNotice(w, at+watchPeriod-time.Second)
	watchWantDue(t, w, at+watchPeriod, watchTripPeriodic)
	w.failed(watchAt(at + watchPeriod))
	watchWantQuiet(t, w, at+watchPeriod+29*time.Second)
	watchWantDue(t, w, at+watchPeriod+30*time.Second, watchTripPeriodic)
}

// The monitor is told of each nudge that landed: when, the trip and verdict that called for it and its doing line, and
// what a looping or wedged verdict does now.
func TestWatchNudgeLogNamesEarlierNudges(t *testing.T) {
	t.Parallel()
	w := watchNewAt(time.Hour)
	if got := w.nudgeLog(watchAt(0)); !strings.Contains(got, "not been nudged") ||
		!strings.Contains(got, "nudges it") {
		t.Fatalf("log of a step never nudged = %q, want it to say so and that a looping verdict nudges", got)
	}
	watchStart(w, 0)
	watchNotice(w, 4*time.Minute)
	trip := watchWantDue(t, w, 5*time.Minute, watchTripPeriodic)
	watchApply(w, 5*time.Minute, trip, watchVerdictLooping)
	w.nudged(watchAt(5*time.Minute), trip, watchVerdictLooping, "rerunning the grep")
	got := w.nudgeLog(watchAt(17 * time.Minute))
	for _, want := range []string{"12m0s ago", "periodic trip judged looping", `"rerunning the grep"`, "ends it"} {
		if !strings.Contains(got, want) {
			t.Fatalf("nudge log %q is missing %q", got, want)
		}
	}
}

// A trip whose turn ended during its monitor call acts as none, and so does a tool_stuck whose call closed.
func TestWatchStaleTripActsNone(t *testing.T) {
	t.Parallel()
	none := watchAction{Kind: watchActNone}
	t.Run("turn ended and a new turn began", func(t *testing.T) {
		t.Parallel()
		w := watchNewAt(time.Hour)
		watchStart(w, 0)
		trip := watchWantDue(t, w, 5*time.Minute, watchTripPeriodic)
		watchEndTurn(w, 6*time.Minute)
		watchStart(w, 7*time.Minute)
		if got := watchApply(w, 7*time.Minute, trip, watchVerdictLooping); got != none {
			t.Fatalf("stale periodic: got %+v, want none", got)
		}
		watchWantDue(t, w, 12*time.Minute, watchTripPeriodic)
	})
	t.Run("tool call closed during the monitor call", func(t *testing.T) {
		t.Parallel()
		w := watchNewAt(time.Hour)
		watchStart(w, 0)
		watchOpen(w, 0)
		trip := watchWantDue(t, w, 5*time.Minute, watchTripToolStuck)
		watchClose(w, 6*time.Minute)
		if got := watchApply(w, 6*time.Minute, trip, watchVerdictLongCommand); got != none {
			t.Fatalf("closed call: got %+v, want none", got)
		}
	})
}

// A trip is not due again while its monitor call is pending, and the periodic count restarts at apply.
func TestWatchPendingTripBlocksDue(t *testing.T) {
	t.Parallel()
	w := watchNewAt(time.Hour)
	watchStart(w, 0)
	watchNotice(w, 5*time.Minute)
	trip := watchWantDue(t, w, 5*time.Minute, watchTripPeriodic)
	watchWantQuiet(t, w, 6*time.Minute)
	watchApply(w, 6*time.Minute, trip, watchVerdictProgressing)
	watchNotice(w, 10*time.Minute)
	watchWantQuiet(t, w, 10*time.Minute)
	watchWantDue(t, w, 11*time.Minute, watchTripPeriodic)
}

// recent keeps the last forty blocks and notices, oldest first, each with its age and its text cut to 300 bytes.
func TestWatchRecentWindowAndCuts(t *testing.T) {
	t.Parallel()
	t.Run("window", func(t *testing.T) {
		t.Parallel()
		w := watchNewAt(time.Hour)
		for i := range 45 {
			w.event(
				watchAt(time.Duration(i)*time.Second),
				session.Block{Kind: session.BlockText, Text: fmt.Sprintf("text %d", i)},
			)
		}
		lines := strings.Split(w.recent(watchAt(50*time.Second)), "\n")
		if len(lines) != 40 {
			t.Fatalf("recent has %d lines, want 40", len(lines))
		}
		if lines[0] != "45s ago text: text 5" {
			t.Fatalf("first line %q, want %q", lines[0], "45s ago text: text 5")
		}
		if lines[39] != "6s ago text: text 44" {
			t.Fatalf("last line %q, want %q", lines[39], "6s ago text: text 44")
		}
	})
	t.Run("cut at 300 bytes", func(t *testing.T) {
		t.Parallel()
		w := watchNewAt(time.Hour)
		w.event(watchAt(0), session.Block{Kind: session.BlockText, Text: strings.Repeat("a", 400)})
		want := "0s ago text: " + strings.Repeat("a", 300)
		if got := w.recent(watchAt(0)); got != want {
			t.Fatalf("cut line %q, want %q", got, want)
		}
	})
	t.Run("cut never splits a rune", func(t *testing.T) {
		t.Parallel()
		w := watchNewAt(time.Hour)
		// The é is two bytes at 299 and 300, so a 300 byte cut would split it; the cut backs off to 299.
		w.event(watchAt(0), session.Block{Kind: session.BlockText, Text: strings.Repeat("a", 299) + "é"})
		want := "0s ago text: " + strings.Repeat("a", 299)
		if got := w.recent(watchAt(0)); got != want {
			t.Fatalf("cut line %q, want %q", got, want)
		}
	})
}

// recent labels every kind of block and notice it keeps.
func TestWatchRecentLabels(t *testing.T) {
	t.Parallel()
	w := watchNewAt(time.Hour)
	w.event(watchAt(0), session.Block{Kind: session.BlockThinking, Text: "hmm"})
	w.event(watchAt(0), session.Block{Kind: session.BlockToolCall, Name: "Bash", Input: []byte(`{"command":"ls"}`)})
	w.event(watchAt(0), session.Block{Kind: session.BlockToolResult, Content: []byte("out")})
	w.event(watchAt(0), session.Block{Kind: session.BlockToolResult, Content: []byte("boom"), IsError: true})
	w.event(watchAt(0), session.Notice{Kind: session.NoticeAPIRetry, Text: "retrying"})
	want := strings.Join([]string{
		"0s ago thinking: hmm",
		`0s ago call Bash: {"command":"ls"}`,
		"0s ago result: out",
		"0s ago error result: boom",
		"0s ago notice api_retry: retrying",
	}, "\n")
	if got := w.recent(watchAt(0)); got != want {
		t.Fatalf("recent:\n%s\nwant:\n%s", got, want)
	}
}

// seed keeps the blocks a re-adopted step's session stored as recent lines at their stored times, labeled as live
// events are, and live events after it follow them in the same window.
func TestWatchSeedKeepsStoredBlocksAsRecent(t *testing.T) {
	t.Parallel()
	w := watchNewAt(time.Hour)
	w.seed(nil, nil)
	if got := w.recent(watchAt(0)); got != "" {
		t.Fatalf("recent after an empty seed = %q, want none", got)
	}
	w.seed([]store.StepBlock{
		{At: watchAt(0), Block: store.EngineBlock{Kind: string(session.BlockThinking), Text: "hmm"}},
		{At: watchAt(time.Second), Block: store.EngineBlock{
			Kind: string(session.BlockToolCall), Name: "Bash", Input: `{"command":"ls"}`,
		}},
		{At: watchAt(2 * time.Second), Block: store.EngineBlock{
			Kind: string(session.BlockToolResult), Content: "boom", IsError: true,
		}},
	}, nil)
	w.event(watchAt(3*time.Second), session.Block{Kind: session.BlockText, Text: "after the restart"})
	want := strings.Join([]string{
		"10s ago thinking: hmm",
		`9s ago call Bash: {"command":"ls"}`,
		"8s ago error result: boom",
		"7s ago text: after the restart",
	}, "\n")
	if got := w.recent(watchAt(10 * time.Second)); got != want {
		t.Fatalf("recent:\n%s\nwant:\n%s", got, want)
	}

	many := make([]store.StepBlock, watchRecentLen+5)
	for i := range many {
		many[i] = store.StepBlock{At: watchAt(0), Block: store.EngineBlock{Kind: "text", Text: fmt.Sprint(i)}}
	}
	w = watchNewAt(time.Hour)
	w.seed(many, nil)
	if n := strings.Count(w.recent(watchAt(0)), "\n") + 1; n != watchRecentLen {
		t.Fatalf("seeded recent has %d lines, want the window of %d", n, watchRecentLen)
	}
}

// seed keeps the stored monitor verdicts whose nudge landed as the nudges the monitor is shown, each at the second it was
// stored, and leaves out every other verdict.
func TestWatchSeedKeepsStoredNudges(t *testing.T) {
	t.Parallel()
	w := watchNewAt(time.Hour)
	at := watchAt(0).Unix()
	w.seed(nil, []store.StepVerdict{
		{At: at, Kind: watchLoopKind, Trip: "periodic", Verdict: "progressing", Detail: "reading", Action: "none"},
		{At: at + 60, Kind: watchLoopKind, Trip: "silent", Verdict: "wedged", Detail: "stuck on the grep",
			Action: "nudge"},
		{At: at + 90, Kind: "judge", Verdict: "unmet", Detail: "no test", Action: "continue"},
		{
			At:      at + 120,
			Kind:    watchLoopKind,
			Trip:    "tool_stuck",
			Verdict: "looping",
			Detail:  "rerunning",
			Action:  "none",
		},
	})
	got := w.nudgeLog(watchAt(10 * time.Minute))
	if strings.Count(got, " ago: ") != 1 {
		t.Fatalf("nudge log %q, want the one landed nudge", got)
	}
	for _, want := range []string{"9m0s ago", "silent trip judged wedged", `"stuck on the grep"`} {
		if !strings.Contains(got, want) {
			t.Fatalf("nudge log %q is missing %q", got, want)
		}
	}
}

// event and due run on different goroutines, and a race between them must neither race nor lose the window.
func TestWatchEventRacesDue(t *testing.T) {
	t.Parallel()
	w := watchNewAt(time.Hour)
	watchStart(w, 0)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 1; i <= 500; i++ {
			watchNotice(w, time.Duration(i)*time.Second)
		}
	}()
	go func() {
		defer wg.Done()
		for i := 1; i <= 500; i++ {
			d := time.Duration(i) * time.Second
			if trip, ok := w.due(watchAt(d)); ok {
				w.apply(watchAt(d), trip, watchVerdictProgressing, watchLoopDoing)
			}
		}
	}()
	wg.Wait()
	if n := strings.Count(w.recent(watchAt(500*time.Second)), "\n"); n != 39 {
		t.Fatalf("recent holds %d line breaks, want 39 (40 lines)", n)
	}
}

// A nudge on a stuck tool call quiets the watch until the interrupted turn ends and the next begins, so the same call
// does not trip again on the next tick. The nudge restarts the call's five minutes, which run out before the turn ends.
func TestWatchNudgeQuietsUntilNextTurn(t *testing.T) {
	t.Parallel()
	w := watchNewAt(2 * time.Hour)
	watchStart(w, 0)
	watchOpen(w, 0)
	watchNudgeLands(t, w, 5*time.Minute, watchWantDue(t, w, 5*time.Minute, watchTripToolStuck), watchVerdictLooping)
	watchWantQuiet(t, w, 5*time.Minute+5*time.Second)
	watchWantQuiet(t, w, 9*time.Minute)
	watchEndTurn(w, 9*time.Minute+time.Second)
	watchStart(w, 9*time.Minute+2*time.Second)
	watchWantDue(t, w, 14*time.Minute+2*time.Second, watchTripPeriodic)
}

// A stale apply still restarts the periodic count, so no periodic check follows it on the next tick.
func TestWatchStaleApplyRestartsPeriodic(t *testing.T) {
	t.Parallel()
	w := watchNewAt(2 * time.Hour)
	watchStart(w, 0)
	watchOpen(w, 0)
	trip := watchWantDue(t, w, 5*time.Minute, watchTripToolStuck)
	watchClose(w, 6*time.Minute)
	if got := watchApply(w, 6*time.Minute, trip, watchVerdictLongCommand); got.Kind != watchActNone {
		t.Fatalf("closed call: got %+v, want none", got)
	}
	watchWantQuiet(t, w, 6*time.Minute+5*time.Second)
	watchWantDue(t, w, 11*time.Minute, watchTripPeriodic)
}
