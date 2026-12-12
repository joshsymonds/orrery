package build

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store"
)

// stopPending runs Exceptional on the task's run, whose step returns a stop with reason, and waits until the ruling waits
// on the stopped run's end. It returns the channel Exceptional's error arrives on, and the wake that makes the ruling
// read the stopped run again.
func (fx *excFixture) stopPending(reason string) (<-chan error, func()) {
	fx.t.Helper()
	result := make(chan error, 1)
	go func() { result <- fx.runner.Exceptional(context.Background(), excRun(excAllChoices()...)) }()
	fx.awaitStart(result)
	wake := fx.awaitWake(result)
	fx.steps.finish(excDone(`{"choice":"stop","reason":"` + reason + `"}`))
	wake()
	return result, fx.awaitWake(result)
}

// onlyEnd returns the one try a stop ended, once result has returned nil. It fails the test when Exceptional returns an
// error, or when the stop did not end exactly one try.
func (fx *excFixture) onlyEnd(result <-chan error) excEnd {
	fx.t.Helper()
	if err := <-result; err != nil {
		fx.t.Fatalf("Exceptional = %v, want nil", err)
	}
	if len(fx.store.ends) != 1 {
		fx.t.Fatalf("EndTry calls = %d, want 1", len(fx.store.ends))
	}
	return fx.store.ends[0]
}

// TestRulingStopAwaitRunEndedOnItsOwn checks a stop whose run ended on its own as the stop arrived: its holder exited,
// so no stopped row is written. Once the grant has ended, the try ends with the reason, the line that says the run ended
// on its own with its exit, and that run's output.
func TestRulingStopAwaitRunEndedOnItsOwn(t *testing.T) {
	t.Parallel()
	fx := newExcFixture(t)
	const reason = "the run hangs on a fifo nothing writes"
	result, wake := fx.stopPending(reason)
	exit := 0
	fx.store.recordGranted(store.ProcessRun{
		KeyLines: []string{"=== RUN TestFifo"}, Stdout: "waiting on the fifo", Exit: &exit,
		Ended: excNow().Add(time.Minute),
	})
	fx.runs.endGrant()
	wake()
	end := fx.onlyEnd(result)
	want := reason + "\nThe run ended on its own before the stop reached it, with exit 0.\n" +
		"Key lines:\n=== RUN TestFifo\nNewest stdout:\nwaiting on the fifo"
	if end.to.Failure != want || !strings.Contains(end.park, want) {
		t.Errorf("failure %q park %q, want %q: the reason, the line that the run ended on its own, and its output",
			end.to.Failure, end.park, want)
	}
}

// TestRulingStopAwaitNoRowKept checks a stop whose grant ended with no row of any kind for it. The try ends with the
// reason and that no output was kept, and the ruling is released, so a second call for the grant starts a new ruling.
func TestRulingStopAwaitNoRowKept(t *testing.T) {
	t.Parallel()
	fx := newExcFixture(t)
	const reason = "the run hangs on a fifo nothing writes"
	result, wake := fx.stopPending(reason)
	fx.runs.endGrant()
	wake()
	end := fx.onlyEnd(result)
	want := reason + "\nNo output was kept from the stopped run."
	if end.to.Failure != want || !strings.Contains(end.park, want) {
		t.Errorf("failure %q park %q, want %q: the reason and that no output was kept",
			end.to.Failure, end.park, want)
	}
	if _, err := fx.excRule(excRun(excAllChoices()...), excDone(
		`{"choice":"let_run","reason":"it is moving","nextCheckSeconds":60}`,
	)); err != nil {
		t.Fatalf("second Exceptional = %v, want nil", err)
	}
	if decisions := fx.excDecisions(); len(decisions) != 2 || decisions[1].ID != "T3-run-2" {
		t.Errorf("decisions = %+v, want the second ruling recorded as T3-run-2 after the stop's try", decisions)
	}
}

// TestRulingStopAwaitEarlierAttemptNotTaken checks that the grant's only run row, which ended before the stop was asked,
// is not the stopped run. The try ends with no output kept, and not with that row's output.
func TestRulingStopAwaitEarlierAttemptNotTaken(t *testing.T) {
	t.Parallel()
	fx := newExcFixture(t)
	const reason = "the run hangs on a fifo nothing writes"
	exit := 0
	fx.store.recordGranted(store.ProcessRun{
		Stdout: "earlier attempt output", Exit: &exit, Ended: excNow().Add(-time.Minute),
	})
	result, wake := fx.stopPending(reason)
	fx.runs.endGrant()
	wake()
	end := fx.onlyEnd(result)
	want := reason + "\nNo output was kept from the stopped run."
	if end.to.Failure != want {
		t.Errorf("failure %q, want %q: the row that ended before the stop is not the stopped run", end.to.Failure, want)
	}
}

// TestRulingStopAwaitWaitsWhileGrantRuns checks that while the grant still runs and no row exists, the try does not
// end: the wait goes on, and the try ends once the stopped row is recorded.
func TestRulingStopAwaitWaitsWhileGrantRuns(t *testing.T) {
	t.Parallel()
	fx := newExcFixture(t)
	const reason = "the run hangs on a fifo nothing writes"
	result, wake := fx.stopPending(reason)
	wake()
	again := fx.awaitWake(result)
	if len(fx.store.ends) != 0 {
		t.Fatalf("the try ended while the grant still runs and no stopped row exists")
	}
	fx.store.recordStopped(store.ProcessRun{KeyLines: []string{"=== RUN TestFifo"}})
	again()
	end := fx.onlyEnd(result)
	if want := reason + "\nKey lines:\n=== RUN TestFifo"; end.to.Failure != want {
		t.Errorf("failure %q, want %q: the try ends with the stopped row's key lines", end.to.Failure, want)
	}
}
