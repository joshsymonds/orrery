package enginehost

import (
	"fmt"
	"os"
	"os/exec"
	"slices"
	"sync"
	"testing"
	"time"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/holderhost"
	"github.com/joshsymonds/orrery/internal/waittest"
)

// sessionClock is the clock of a manager whose unanswered notices and idle deadlines a test reads. Now is its time, and AfterFunc arms
// a timer that advance fires once its move reaches the timer's deadline. The clock has no timer of its own.
type sessionClock struct {
	mu     sync.Mutex
	now    time.Time
	timers []*sessionTimer
}

// sessionTimer is a timer the clock has armed: its deadline, the function it calls, and whether it has fired or been stopped.
type sessionTimer struct {
	at    time.Time
	fire  func()
	ended bool
}

// newSessionClock returns a clock at now with no timer armed.
func newSessionClock(now time.Time) *sessionClock {
	return &sessionClock{now: now}
}

// Now returns the clock's time.
func (c *sessionClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// AfterFunc arms a timer of d that calls f, and returns the function that stops it, as time.AfterFunc does.
func (c *sessionClock) AfterFunc(d time.Duration, f func()) func() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	timer := &sessionTimer{at: c.now.Add(d), fire: f}
	c.timers = append(c.timers, timer)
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

// awaitArmed waits until a timer due at deadline is armed and has neither fired nor been stopped. A check that re-arms a timer makes
// it once the check runs, so a test waits for the timer before it reads the clock again.
func (c *sessionClock) awaitArmed(t *testing.T, deadline time.Time) {
	t.Helper()
	waittest.Until(t, nil, "a timer due at "+deadline.Format(time.RFC3339Nano)+" armed", func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		for _, timer := range c.timers {
			if timer.at.Equal(deadline) && !timer.ended {
				return true
			}
		}
		return false
	})
}

// advance moves the clock by d, and fires each timer whose deadline the move reaches, in deadline order, before it returns. A timer
// fires on the test's goroutine, so a notice it sends is recorded once advance returns. The idle deadline it fires hands the check to
// RunIdle, which runs the check on its own goroutine, so a test waits for the check's count before it reads the state the check leaves.
func (c *sessionClock) advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	var due []*sessionTimer
	kept := make([]*sessionTimer, 0, len(c.timers))
	for _, timer := range c.timers {
		switch {
		case timer.ended:
		case timer.at.After(c.now):
			kept = append(kept, timer)
		default:
			timer.ended = true
			due = append(due, timer)
		}
	}
	c.timers = kept
	c.mu.Unlock()
	slices.SortStableFunc(due, func(a, b *sessionTimer) int { return a.at.Compare(b.at) })
	for _, timer := range due {
		timer.fire()
	}
}

// unansweredManager returns a controller manager over the rig's store that names b as its other host. Its clock is clock, and its
// notices go to sink. Its Close runs at the end of the test.
func (r unreachableRig) unansweredManager(t *testing.T, clock *sessionClock, sink NoticeSink) *Manager {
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
// held by SIGSTOP, and the clock of second is the controller's clock, which starts at since, the start of the wait. The re-adopted
// session is held as waiting while its holder withholds, not live, so it arms no idle deadline of its own; RunIdle runs the idle checks
// a test hands it (see handIdleCheck).
type unansweredWait struct {
	rig    unreachableRig
	id     string
	pid    int
	clock  *sessionClock
	sink   *fakeSink
	second *Manager
	since  time.Time
}

// unansweredLate is how far the second controller's clock has moved past the wait's start when the wait is reported. A notice armed from
// the clock's time rather than the wait's Since falls due later than the test checks.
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
	clock := newSessionClock(since)
	clock.advance(unansweredLate)
	sink := &fakeSink{}
	second := rig.unansweredManager(t, clock, sink)
	runIdleDeadlines(t, second)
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

// requireWaitingKept fails unless m still holds session id as waiting since since, and not live, no Stop of b is stored for the idle
// check to have sent, and the holder pid of id still runs.
func requireWaitingKept(t *testing.T, rig unreachableRig, m *Manager, id string, pid int, since time.Time) {
	t.Helper()
	requireWaiting(t, m, id, false)
	if wait, _ := m.HolderWait(id); !wait.Waiting || !wait.Since.Equal(since) {
		t.Fatalf("HolderWait of %s = %+v, want waiting since %v", id, wait, since)
	}
	if stops := rig.fleet.Queued(t, "b", fleetv1.WorkKind_WORK_KIND_STOP); len(stops) != 0 {
		t.Fatalf("stop work of b = %+v, want none: the idle check stopped a session that waits", stops)
	}
	requireHolderKept(t, rig, id, pid)
}

// handIdleCheck hands m an idle deadline, as a session's idle timer does at its deadline, so RunIdle runs an idle check, and waits until
// that check has run. A session that waits for its holder's answer is held, not live, and arms no idle deadline of its own, so the test
// hands the check the clock's later deadlines would.
func handIdleCheck(t *testing.T, m *Manager, what string) {
	t.Helper()
	checks := idleChecksRun(m)
	m.idleDeadline()
	waittest.Until(t, nil, what, func() bool {
		return idleChecksRun(m) > checks
	})
}

// checkUnansweredTold checks that the owner is told once, when the holder has not answered for unansweredAfter from the wait's start, and
// that no further notice follows for the same wait. The session is idle while it waits, and the idle checks run past the notice and
// past the idle timeout from the wait's start, and none of them stops it.
func checkUnansweredTold(t *testing.T) {
	t.Helper()
	w := startUnansweredWait(t)
	w.clock.awaitArmed(t, w.since.Add(unansweredAfter))
	// The clock is at unansweredLate past the wait's start, so the notice is due in unansweredAfter - unansweredLate from here.
	w.clock.advance(unansweredAfter - unansweredLate - time.Second)
	requireNotices(t, w.sink, w.id)

	w.clock.advance(time.Second)
	requireNotices(t, w.sink, w.id, unansweredWords(w.id, w.since))

	// One span past the notice moves the clock past the idle timeout from the wait's start, and a later timer of the clock fires in the
	// same advance. An idle check then runs on RunIdle, and the count it leaves is waited for.
	laterFired := false
	w.clock.AfterFunc(unansweredAfter, func() { laterFired = true })
	w.clock.advance(2 * unansweredAfter)
	if !laterFired {
		t.Fatal("the later timer of the clock did not fire in the advance past the notice")
	}
	handIdleCheck(t, w.second, "the idle check of the waiting session")
	requireNotices(t, w.sink, w.id, unansweredWords(w.id, w.since))
	requireWaitingKept(t, w.rig, w.second, w.id, w.pid, w.since)

	// One idle timeout later an idle check runs again, with no second notice.
	w.clock.advance(defaultIdleAfter)
	handIdleCheck(t, w.second, "the next idle check of the waiting session")
	requireNotices(t, w.sink, w.id, unansweredWords(w.id, w.since))
	requireWaitingKept(t, w.rig, w.second, w.id, w.pid, w.since)
	if wait, _ := w.second.HolderWait(w.id); !wait.Waiting {
		t.Fatalf("HolderWait of %s reads no wait after its notice, while its holder withholds its answer", w.id)
	}
}

// checkUnansweredAnsweredFirst checks that a holder which answers before the notice is due sends no notice, even once the clock has
// passed the time the notice would have been due.
func checkUnansweredAnsweredFirst(t *testing.T) {
	t.Helper()
	w := startUnansweredWait(t)
	w.clock.awaitArmed(t, w.since.Add(unansweredAfter))
	w.clock.advance(time.Minute)
	requireNotices(t, w.sink, w.id)

	resumeWithheld(t, w.rig, w.second, w.id, w.pid)
	// The clock passes the notice's time, and stays before the idle deadline, so no idle check runs against the answered wait.
	w.clock.advance(unansweredAfter - unansweredLate)
	requireNotices(t, w.sink, w.id)
}

// TestSessionUnansweredTold checks that an engine session whose holder holds its session lock and withholds its answer after a restart
// tells the owner once, at unansweredAfter from the wait's start, and that a holder that answers first tells the owner nothing. The
// session is idle, so its replay from is its consumed offset. While it waits it is held, not live, and the idle check leaves it alone.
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
