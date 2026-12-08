package enginehost

import (
	"fmt"
	"os"
	"os/exec"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/holderhost"
	"github.com/joshsymonds/orrery/internal/waittest"
)

// unansweredClock is the clock of a manager whose unanswered notices a test reads. Now is its time, and AfterFunc arms a timer that advance
// starts once its move reaches the timer's deadline. The clock has no timer of its own.
type unansweredClock struct {
	mu     sync.Mutex
	now    time.Time
	timers []*unansweredTimer
	// armed receives a signal, without blocking, at each AfterFunc, so awaitArmed looks again.
	armed chan struct{}
}

// unansweredTimer is a timer the clock has armed: its deadline, the function it calls, and whether it has fired or been stopped.
type unansweredTimer struct {
	at    time.Time
	fire  func()
	ended bool
}

// newUnansweredClock returns a clock at now with no timer armed.
func newUnansweredClock(now time.Time) *unansweredClock {
	return &unansweredClock{now: now, armed: make(chan struct{}, 1)}
}

// Now returns the clock's time.
func (c *unansweredClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// AfterFunc arms a timer of d that calls f, and returns the function that stops it, as time.AfterFunc does.
func (c *unansweredClock) AfterFunc(d time.Duration, f func()) func() bool {
	c.mu.Lock()
	timer := &unansweredTimer{at: c.now.Add(d), fire: f}
	c.timers = append(c.timers, timer)
	c.mu.Unlock()
	select {
	case c.armed <- struct{}{}:
	default:
	}
	return func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		if timer.ended {
			return false
		}
		timer.ended = true
		return true
	}
}

// awaitArmed waits until a timer due at deadline is armed and has neither fired nor been stopped. It waits on the clock's signal, not on
// time.
func (c *unansweredClock) awaitArmed(deadline time.Time) {
	for {
		c.mu.Lock()
		for _, timer := range c.timers {
			if timer.at.Equal(deadline) && !timer.ended {
				c.mu.Unlock()
				return
			}
		}
		c.mu.Unlock()
		<-c.armed
	}
}

// advance moves the clock by d, and starts each timer whose deadline the move reaches, on a goroutine of its own, as time.AfterFunc does.
// It does not wait for them: the manager's idle deadline blocks until a check runs, which these tests never run, so waiting for it would
// hang.
func (c *unansweredClock) advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	var due []func()
	kept := make([]*unansweredTimer, 0, len(c.timers))
	for _, timer := range c.timers {
		switch {
		case timer.ended:
		case timer.at.After(c.now):
			kept = append(kept, timer)
		default:
			timer.ended = true
			due = append(due, timer.fire)
		}
	}
	c.timers = kept
	c.mu.Unlock()
	for _, fire := range due {
		go fire()
	}
}

// unansweredManager returns a controller manager over the rig's store that names b as its other host. Its clock is clock, and its
// notices go to sink. Its Close runs at the end of the test.
func (r unreachableRig) unansweredManager(t *testing.T, clock *unansweredClock, sink NoticeSink) *Manager {
	t.Helper()
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Fatalf("find sh: %v", err)
	}
	m := newHostedManager(t, Config{
		Shell:     sh,
		Claude:    fakeClaudePath(t),
		Environ:   []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir()},
		StateDir:  r.stateA,
		HostName:  "a",
		Hosts:     map[string]holderhost.Host{"b": r.fleet.Holders["b"]},
		Writer:    r.writer,
		Now:       clock.Now,
		Store:     r.s,
		Notifier:  sink,
		AfterFunc: clock.AfterFunc,
	})
	t.Cleanup(m.Close)
	return m
}

// unansweredWait is an idle engine session on b whose holder withholds its answer once a second controller re-adopts it. Its holder is
// held by SIGSTOP, and the clock of second is the controller's clock, which starts at since, the start of the wait.
type unansweredWait struct {
	rig    unreachableRig
	id     string
	pid    int
	clock  *unansweredClock
	sink   *fakeSink
	second *Manager
	since  time.Time
}

// unansweredLate is how far the second controller's clock has moved past the wait's start when the wait is reported, so that a notice
// armed from the clock's time rather than the wait's Since falls due later than the test checks.
const unansweredLate = 3 * time.Minute

// startUnansweredWait starts a session on b, lets its turn end, and stops the first controller, so the session is idle and its replay
// from its consumed offset. Its holder is then withheld across a restart of b, and a second controller re-adopts it, which waits on the
// holder's answer. The wait starts at the attach clock's time when b's follow first attempts to attach the holder, and the second
// controller's clock is unansweredLate past that when it starts.
func startUnansweredWait(t *testing.T) unansweredWait {
	t.Helper()
	rig := newUnreachableRig(t)
	first := rig.manager(t, nil)
	id := startReplied(t, rig, first, StartRequest{Dir: t.TempDir(), Prompt: nodePrompt, Host: "b"})
	waitUntil(t, engineOf(first), "the first turn's end stored as the row's done state", func() bool {
		row, err := rig.s.EngineSession(t.Context(), id)
		return err == nil && row.State == "done"
	})
	first.Close()
	row := engineRowsOf(t, rig.s, id)[id]
	if row.ReplayFrom != row.Consumed {
		t.Fatalf("session %s has replay from %d and consumed %d, want equal: it is not idle",
			id, row.ReplayFrom, row.Consumed)
	}

	pid := withholdOnRestart(t, rig, id)
	since := rig.fleet.AttachClockNow(t, "b")
	clock := newUnansweredClock(since)
	clock.advance(unansweredLate)
	sink := &fakeSink{}
	second := rig.unansweredManager(t, clock, sink)
	reconcileUntilWait(t, rig, second)
	wait, _ := second.HolderWait(id)
	if !wait.Waiting || !wait.Since.Equal(since) {
		t.Fatalf("HolderWait of %s = %+v, want waiting since %v", id, wait, since)
	}
	return unansweredWait{rig: rig, id: id, pid: pid, clock: clock, sink: sink, second: second, since: since}
}

// unansweredWords is the owner's notice of session id, whose holder has not answered since since.
func unansweredWords(id string, since time.Time) string {
	return fmt.Sprintf(
		"Session %s on host b: its holder holds its session lock and has not answered since %s. Stop ends it.",
		id, since.UTC().Format(time.RFC3339))
}

// noticesOf returns the notices sink has received.
func noticesOf(sink *fakeSink) []Notice {
	sink.mu.Lock()
	defer sink.mu.Unlock()
	return slices.Clone(sink.notices)
}

// requireNotices fails unless sink holds one notice for session id with each of bodies, in order, and no other notice.
func requireNotices(t *testing.T, sink *fakeSink, id string, bodies ...string) {
	t.Helper()
	notices := noticesOf(sink)
	if len(notices) != len(bodies) {
		t.Fatalf("owner notices = %d, want %d: %+v", len(notices), len(bodies), notices)
	}
	for i, notice := range notices {
		if notice.Session != id || notice.Body != bodies[i] {
			t.Fatalf("owner notice %d = session %q body %q, want session %q body %q",
				i, notice.Session, notice.Body, id, bodies[i])
		}
	}
}

// awaitNotices waits until sink holds as many notices as bodies, and then requires them (see requireNotices). The notice of a due timer is
// sent on the timer's goroutine, so the wait is for the notice itself.
func awaitNotices(t *testing.T, sink *fakeSink, id string, bodies ...string) {
	t.Helper()
	waittest.Until(t, nil, "the owner's notice of the unanswered wait", func() bool {
		return len(noticesOf(sink)) >= len(bodies)
	})
	requireNotices(t, sink, id, bodies...)
}

// checkUnansweredTold checks that the owner is told once, when the holder has not answered for unansweredAfter from the wait's start, and
// that no further notice follows for the same wait.
func checkUnansweredTold(t *testing.T) {
	t.Helper()
	w := startUnansweredWait(t)
	w.clock.awaitArmed(w.since.Add(unansweredAfter))
	// The clock is at unansweredLate past the wait's start, so the notice is due in unansweredAfter - unansweredLate from here.
	w.clock.advance(unansweredAfter - unansweredLate - time.Second)
	requireNotices(t, w.sink, w.id)

	w.clock.advance(time.Second)
	awaitNotices(t, w.sink, w.id, unansweredWords(w.id, w.since))

	w.clock.advance(2 * unansweredAfter)
	requireNotices(t, w.sink, w.id, unansweredWords(w.id, w.since))
	if wait, _ := w.second.HolderWait(w.id); !wait.Waiting {
		t.Fatalf("HolderWait of %s reads no wait after its notice, while its holder withholds its answer", w.id)
	}
}

// checkUnansweredAnsweredFirst checks that a holder which answers before the notice is due sends no notice, even once the clock has
// passed the time the notice would have been due.
func checkUnansweredAnsweredFirst(t *testing.T) {
	t.Helper()
	w := startUnansweredWait(t)
	w.clock.awaitArmed(w.since.Add(unansweredAfter))
	w.clock.advance(time.Minute)
	requireNotices(t, w.sink, w.id)

	resumeWithheld(t, w.rig, w.second, w.id, w.pid)
	w.clock.advance(unansweredAfter)
	requireNotices(t, w.sink, w.id)
}

// TestSessionUnansweredTold checks that an engine session whose holder holds its session lock and withholds its answer after a restart
// tells the owner once, at unansweredAfter from the wait's start, and that a holder that answers first tells the owner nothing. The
// session is idle, so its replay from is its consumed offset.
func TestSessionUnansweredTold(t *testing.T) {
	t.Parallel()
	t.Run("idle session told once at ten minutes", func(t *testing.T) {
		t.Parallel()
		checkUnansweredTold(t)
	})
	t.Run("holder answers first is not told", func(t *testing.T) {
		t.Parallel()
		checkUnansweredAnsweredFirst(t)
	})
}
