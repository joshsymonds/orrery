package fleethost_test

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/fleetctl"
	"github.com/joshsymonds/orrery/internal/fleethost"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/holder"
)

// endWatchClock is a holder.Clock whose timers the test fires. Each After hands its timer to waiting, so the test knows the
// end watch is waiting on it before the test fires it.
type endWatchClock struct {
	waiting chan chan time.Time
}

// After returns a timer that the test fires, and hands it to waiting.
func (c *endWatchClock) After(time.Duration) <-chan time.Time {
	fired := make(chan time.Time, 1)
	c.waiting <- fired
	return fired
}

// clockTimers returns how many timers clock has set that have not fired.
func clockTimers(clock *readyClock) int {
	clock.mu.Lock()
	defer clock.mu.Unlock()
	return len(clock.timers)
}

// TestResultWakesOwnerNoOfflineGiveUp checks that a host op on a host with no open Take, which reads offline, is not given up:
// it waits however long the host stays away, well past CallTimeout, and it sets no timer of its own while it waits. It
// completes with the host's answer once a Take opens and the host answers.
func TestResultWakesOwnerNoOfflineGiveUp(t *testing.T) {
	t.Parallel()
	clock := newReadyClock()
	keeper := newReadyKeeper(t, clock)
	reportHeartbeat(t, keeper, fleetctl.ProtocolVersion)
	clock.drain()
	host := fleethost.New(fleethost.Config{Name: readyHost, Keeper: keeper, Clock: clock})
	answers := startGit(t.Context(), host)
	<-clock.queued

	for range 10 {
		clock.advance(fleetctl.CallTimeout + time.Second)
		select {
		case answer := <-answers:
			t.Fatalf("git ended with %v while the host has no Take, want it to wait for the host", answer.err)
		default:
		}
	}
	if n := clockTimers(clock); n != 0 {
		t.Fatalf("the op set %d timers while it waited, want none", n)
	}

	works, cancelTake, takeDone := openReadyTake(t, keeper)
	work := receiveGitWork(t, works, answers)
	reportResult(t, keeper, &fleetv1.Result{Id: work.GetId(), Ok: true,
		Answer: &fleetv1.Result_Git{Git: &fleetv1.GitAnswer{Started: true, Stdout: []byte("ok\n")}}})
	if answer := <-answers; answer.err != nil || string(answer.stdout) != "ok\n" {
		t.Fatalf("git = %q, %v, want the stdout the host answered", answer.stdout, answer.err)
	}
	endReadyTake(t, cancelTake, takeDone)
}

// receiveGitWork returns the next Work the Take sends, and fails the test when the git call answers first, since the call then
// ended without its Work being sent.
func receiveGitWork(t *testing.T, works <-chan *fleetv1.Work, answers <-chan gitAnswer) *fleetv1.Work {
	t.Helper()
	select {
	case work := <-works:
		if work.GetGit() == nil {
			t.Fatalf("the Take sent %v, want the git Work", work)
		}
		return work
	case answer := <-answers:
		t.Fatalf("git answered %q, %v before the host took it", answer.stdout, answer.err)
	}
	return nil
}

// TestNodeAnswersOnceEndWatchSurvivesHostRestart checks that the end watch of a holder keeps waiting while its host restarts:
// an end Work the Keeper fails, whether with a Keeper error or with a withdrawn Result, is asked again rather than taken as the
// host having left, and the holder's end is then reported once the host answers. The linked process ends with the holder's exit
// record, and never with a NoExitRecordError that says the host left.
func TestNodeAnswersOnceEndWatchSurvivesHostRestart(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	const id = "survives"
	startHolder(t, f, id)

	clock := &endWatchClock{waiting: make(chan chan time.Time, 1)}
	host := fleethost.New(fleethost.Config{Name: hostName, Keeper: f.keeper, Clock: clock})
	asks := 0
	f.keeper.reply = func(work *fleetv1.Work) (*fleetv1.Result, error) {
		end, isEnd := work.GetKind().(*fleetv1.Work_End)
		if !isEnd {
			return nil, fmt.Errorf("the end watch asked a work of kind %T", work.GetKind())
		}
		asks++
		switch asks {
		case 1:
			return nil, errors.New("the call ended before the end was answered")
		case 2:
			// The result_code a withdrawn Work settles with.
			return &fleetv1.Result{
				Detail:     "the host's take ended",
				ResultCode: fleetv1.ResultCode_RESULT_CODE_UNAVAILABLE,
			}, nil
		}
		return f.keeper.end(end.End.GetSession()), nil
	}

	process, _, err := host.Reattach(t.Context(), id, 0, holder.WireVersion)
	if err != nil {
		t.Fatalf("Reattach: %v", err)
	}
	waited := make(chan error, 1)
	go func() { waited <- process.Wait() }()

	for range 2 {
		select {
		case fire := <-clock.waiting:
			fire <- time.Time{}
		case err = <-waited:
			t.Fatalf("Wait ended with %v while the end was unanswered, want the end watch to keep waiting", err)
		}
	}

	if err = f.local.Stop(t.Context(), id); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	err = <-waited
	var noExit *holder.NoExitRecordError
	if errors.As(err, &noExit) {
		t.Fatalf("Wait = %v: the holder's end was reported as a missing exit record, want the holder's exit", err)
	}
	if asks != 3 {
		t.Fatalf("the end Work was asked %d times, want 3: the failed ones, then the one the holder's end answers",
			asks)
	}
}
