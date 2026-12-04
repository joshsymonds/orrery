package enginehost

import (
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/engine/session"
)

// A main-conversation tool call open four minutes fifty-nine seconds is not stuck: the watch makes no monitor call, and
// the step stays open.
func TestStepWatchToolStuckAtFiveHoldsUnderFiveMinutes(t *testing.T) {
	t.Parallel()
	haiku := &watchLoopHaiku{replies: []watchLoopReply{watchLoopVerdict(watchVerdictLongCommand, "running the suite")}}
	sessions := &stepLoopSessions{}
	f := newWatchLoopFixture(t, haiku, sessions, watchLoopModelLimit)
	f.event(0, session.Started{})
	f.event(0, session.ToolCallStarted{ToolUseID: watchToolID, Name: "Bash"})

	f.tick(t, 4*time.Minute+59*time.Second)
	stepDeadlineSettle(t, f.run)
	if got := haiku.recordedInputs(); len(got) != 0 {
		t.Fatalf("monitor calls at 4m59s = %d, want none", len(got))
	}
	stepDeadlineWantOpen(t, f)
}

// A main-conversation tool call open five minutes trips the watch, and the monitor is asked once: its why names the
// five minutes the call has run.
func TestStepWatchToolStuckAtFiveMakesOneMonitorCall(t *testing.T) {
	t.Parallel()
	haiku := &watchLoopHaiku{replies: []watchLoopReply{watchLoopVerdict(watchVerdictLongCommand, "running the suite")}}
	sessions := &stepLoopSessions{}
	f := newWatchLoopFixture(t, haiku, sessions, watchLoopModelLimit)
	f.event(0, session.Started{})
	f.event(0, session.ToolCallStarted{ToolUseID: watchToolID, Name: "Bash"})

	f.tick(t, 5*time.Minute)
	verdicts := f.waitVerdicts(t, 1)
	watchLoopWantVerdict(t, verdicts[0], watchTripToolStuck, watchVerdictLongCommand, "running the suite", false,
		"extend")
	inputs := haiku.recordedInputs()
	if len(inputs) != 1 {
		t.Fatalf("monitor calls at 5m = %d, want one", len(inputs))
	}
	watchLoopWantContains(t, inputs[0],
		"<why>\nA tool call has run for 5m0s; decide whether it is a long command or stuck.\n</why>")
}

// A long_command verdict on a call open five minutes carries the step on, and the call trips again five minutes after
// the verdict: neither trip ends the step for its time.
func TestStepWatchToolStuckAtFiveEndsNoStep(t *testing.T) {
	t.Parallel()
	haiku := &watchLoopHaiku{replies: []watchLoopReply{
		watchLoopVerdict(watchVerdictLongCommand, "running the suite"),
		watchLoopVerdict(watchVerdictLongCommand, "still running the suite"),
	}}
	sessions := &stepLoopSessions{}
	f := newWatchLoopFixture(t, haiku, sessions, watchLoopModelLimit)
	f.event(0, session.Started{})
	f.event(0, session.ToolCallStarted{ToolUseID: watchToolID, Name: "Bash"})

	f.tick(t, 5*time.Minute)
	verdicts := f.waitVerdicts(t, 1)
	watchLoopWantVerdict(t, verdicts[0], watchTripToolStuck, watchVerdictLongCommand, "running the suite", false,
		"extend")

	f.tick(t, 10*time.Minute)
	verdicts = f.waitVerdicts(t, 2)
	watchLoopWantVerdict(t, verdicts[1], watchTripToolStuck, watchVerdictLongCommand, "still running the suite", false,
		"extend")
	stepDeadlineWantOpen(t, f)
	if got := sessions.interruptedIDs(); len(got) != 0 {
		t.Fatalf("interrupts = %d, want none for a long command", len(got))
	}
	if got := sessions.continuedTexts(); len(got) != 0 {
		t.Fatalf("continues = %q, want none for a long command", got)
	}
}
