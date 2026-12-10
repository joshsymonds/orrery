// Package waittest waits in tests for work another goroutine or process does. It is imported only by tests. The guard is
// the one duration a test may hold: it fires GuardReserve before the test binary's own timeout, so a wait that never
// ends fails with what it waited on, and it never elapses in a passing run.
package waittest

import (
	"sync"
	"testing"
	"time"
)

// poll is how often Until checks its condition.
const poll = 5 * time.Millisecond

// Until polls ok until it holds. It has no deadline of its own: the work runs at the machine's pace, and the test
// binary's timeout ends a wait that never ends. It fails tb at once, naming what never happened, when ended closes
// while ok still does not hold: ended closing means the producer whose work ok waits for has ended, so ok can no
// longer come true, and waiting on would turn the failure into a hang. A nil ended never closes.
func Until(tb testing.TB, ended <-chan struct{}, what string, ok func() bool) {
	tb.Helper()
	ticker := time.NewTicker(poll)
	defer ticker.Stop()
	for !ok() {
		select {
		case <-ended:
			if ok() {
				return
			}
			tb.Fatalf("%s never happened: what would do it ended first", what)
		case <-ticker.C:
		}
	}
}

// UntilIdle polls ok until it holds, as Until does, and fails tb at once, naming what never happened, when finished
// reports that the work ok waits for has all finished while ok still does not hold. It suits producers whose end is a
// state to check rather than a channel that closes. A nil finished never reports so.
func UntilIdle(tb testing.TB, finished func() bool, what string, ok func() bool) {
	tb.Helper()
	ticker := time.NewTicker(poll)
	defer ticker.Stop()
	for !ok() {
		if finished != nil && finished() {
			if ok() {
				return
			}
			tb.Fatalf("%s never happened: the work that would do it finished first", what)
		}
		<-ticker.C
	}
}

// Closed returns a channel that closes once done delivers a value, and the channel the value is passed on to. It lets
// a wait select on the end of a call whose result arrives on done without taking that result from the test.
func Closed[T any](done <-chan T) (ended <-chan struct{}, result <-chan T) {
	endedCh := make(chan struct{})
	resultCh := make(chan T, 1)
	go func() {
		v := <-done
		close(endedCh)
		resultCh <- v
	}()
	return endedCh, resultCh
}

// Any returns a channel that closes once any of chans closes: a wait whose work several producers can each end
// selects on it. A nil channel never closes.
func Any(chans ...<-chan struct{}) <-chan struct{} {
	anyEnded := make(chan struct{})
	var once sync.Once
	for _, ch := range chans {
		if ch == nil {
			continue
		}
		go func() {
			<-ch
			once.Do(func() { close(anyEnded) })
		}()
	}
	return anyEnded
}

// All returns a channel that closes once every one of chans has closed: a wait for work any of several producers can
// still do selects on it. With no channels it never closes.
func All(chans ...<-chan struct{}) <-chan struct{} {
	allEnded := make(chan struct{})
	if len(chans) == 0 {
		return allEnded
	}
	go func() {
		for _, ch := range chans {
			<-ch
		}
		close(allEnded)
	}()
	return allEnded
}

// Deadliner is a test that may know when the test binary's timeout ends it. *testing.T satisfies it.
type Deadliner interface {
	Deadline() (deadline time.Time, ok bool)
}

// GuardReserve is how long before the test binary's own timeout the guard fires. A release takes seconds on an idle
// machine and more than two minutes at a load of nine times the cores, so a fixed bound of the test's own could end a
// passing run; the guard leaves the timeout's margin instead.
const GuardReserve = 30 * time.Second

// Guard returns the channel of a timer that fires GuardReserve before t's deadline, or at once when less than
// GuardReserve remains, and the stop of that timer. A test selects on the channel in a wait that may never end, so the
// wait fails with what it waited on before the binary's timeout panics. A test with no deadline gets a nil channel,
// which never receives, and a stop that does nothing.
func Guard(t Deadliner) (<-chan time.Time, func()) {
	deadline, ok := t.Deadline()
	if !ok {
		return nil, func() {}
	}
	timer := time.NewTimer(guardDelay(deadline, time.Now()))
	return timer.C, func() { timer.Stop() }
}

// guardDelay is how long after now the guard for deadline fires: the time left before the deadline less GuardReserve,
// or none when that is already past.
func guardDelay(deadline, now time.Time) time.Duration {
	return max(deadline.Sub(now)-GuardReserve, 0)
}
