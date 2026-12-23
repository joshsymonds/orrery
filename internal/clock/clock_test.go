package clock_test

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/clock"
)

// testStart is the time a test's driven clock begins at.
func testStart() time.Time {
	return time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
}

// childEnv marks a re-executed test binary as the child of TestClockDrivenAcrossProcesses.
const childEnv = "ORRERY_CLOCK_TEST_CHILD"

// childEnded is the line the child prints once its wait ends.
const childEnded = "CHILD ENDED"

// newDriver returns a Driver whose clock begins at start, in a directory owned by the test.
func newDriver(t *testing.T) *clock.Driver {
	t.Helper()
	drv, err := clock.NewDriver(t.TempDir(), testStart())
	if err != nil {
		t.Fatalf("NewDriver: %v", err)
	}
	return drv
}

// openDriven opens the driven clock of drv in this process, closed at cleanup.
func openDriven(t *testing.T, drv *clock.Driver) *clock.Driven {
	t.Helper()
	d, err := clock.OpenDriven(drv.Path())
	if err != nil {
		t.Fatalf("OpenDriven: %v", err)
	}
	t.Cleanup(func() {
		if err := d.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	return d
}

// advance advances drv by d, failing the test when it cannot.
func advance(t *testing.T, drv *clock.Driver, d time.Duration) {
	t.Helper()
	if err := drv.Advance(d); err != nil {
		t.Fatalf("Advance(%v): %v", d, err)
	}
}

// awaitWait returns once drv sees a wait of at least atLeast armed, and returns its length.
func awaitWait(t *testing.T, drv *clock.Driver, atLeast time.Duration) time.Duration {
	t.Helper()
	n, err := drv.AwaitWait(context.Background(), atLeast)
	if err != nil {
		t.Fatalf("AwaitWait(%v): %v", atLeast, err)
	}
	return n
}

func TestClockSystemIsTheWallClock(t *testing.T) {
	t.Parallel()
	var sys clock.System
	before := time.Now()
	got := sys.Now()
	after := time.Now()
	if got.Before(before) || got.After(after) {
		t.Fatalf("System.Now() = %v, want a time between %v and %v", got, before, after)
	}
	if sys.After(time.Hour) == nil {
		t.Fatal("System.After returned no channel")
	}
	stop := sys.AfterFunc(time.Hour, func() { t.Error("stopped System.AfterFunc ran") })
	if !stop() {
		t.Error("stop of an armed System.AfterFunc reported false")
	}
	if stop() {
		t.Error("second stop of a System.AfterFunc reported true")
	}
}

func TestClockFromEnvUnsetIsSystem(t *testing.T) {
	t.Parallel()
	getenv := func(key string) string {
		if key != clock.Env {
			t.Errorf("FromEnv read %q, want %q", key, clock.Env)
		}
		return ""
	}
	c, err := clock.FromEnv(getenv)
	if err != nil {
		t.Fatalf("FromEnv: %v", err)
	}
	if _, ok := c.(clock.System); !ok {
		t.Fatalf("FromEnv with %s unset returned %T, want clock.System", clock.Env, c)
	}
}

func TestClockFromEnvMissingFileIsAnError(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "no-such-clock")
	_, err := clock.FromEnv(func(string) string { return path })
	if err == nil {
		t.Fatalf("FromEnv naming a missing file returned no error")
	}
	if !strings.Contains(err.Error(), path) {
		t.Fatalf("FromEnv error %q does not name the file %s", err, path)
	}
}

func TestClockDrivenAfterWaitsUntilAdvanced(t *testing.T) {
	t.Parallel()
	drv := newDriver(t)
	d := openDriven(t, drv)
	if got := d.Now(); !got.Equal(testStart()) {
		t.Fatalf("Driven.Now() = %v, want %v", got, testStart())
	}

	ch := d.After(time.Hour)
	n := awaitWait(t, drv, time.Hour)
	if n != time.Hour {
		t.Fatalf("AwaitWait length = %v, want 1h", n)
	}
	select {
	case got := <-ch:
		t.Fatalf("After fired at %v before the clock was advanced", got)
	default:
	}
	t.Logf("wait of %v still open while the driver held the clock at %v", n, drv.Now())

	advance(t, drv, 30*time.Minute)
	select {
	case got := <-ch:
		t.Fatalf("After fired at %v before its deadline", got)
	default:
	}
	t.Logf("wait still open after Advance to %v, short of its deadline", d.Now())

	advance(t, drv, 30*time.Minute)
	got := <-ch
	if want := testStart().Add(time.Hour); !got.Equal(want) {
		t.Fatalf("After delivered %v, want %v", got, want)
	}
	if now := d.Now(); !now.Equal(got) {
		t.Fatalf("Driven.Now() = %v after the wait ended, want %v", now, got)
	}
	t.Logf("wait ended after Advance, delivering %v", got)
}

func TestClockDrivenAfterFuncFiresOnceAndStops(t *testing.T) {
	t.Parallel()
	drv := newDriver(t)
	d := openDriven(t, drv)
	fired := make(chan string, 4)

	once := d.AfterFunc(30*time.Minute, func() { fired <- "once" })
	stopped := d.AfterFunc(time.Hour, func() { fired <- "stopped" })
	sentinel := d.AfterFunc(2*time.Hour, func() { fired <- "sentinel" })
	awaitWait(t, drv, 2*time.Hour)

	if !stopped() {
		t.Fatal("stop of an armed AfterFunc reported false")
	}
	t.Logf("wait still open while the clock was held at %v; its stop reported true before it ended", drv.Now())

	advance(t, drv, 30*time.Minute)
	if got := <-fired; got != "once" {
		t.Fatalf("first fired call = %q, want %q", got, "once")
	}
	if once() {
		t.Fatal("stop of an AfterFunc that already fired reported true")
	}
	t.Logf("wait ended after Advance: its callback ran once")

	advance(t, drv, 90*time.Minute)
	if got := <-fired; got != "sentinel" {
		t.Fatalf("after the stopped wait's deadline, fired call = %q, want %q", got, "sentinel")
	}
	select {
	case got := <-fired:
		t.Fatalf("a second callback ran: %q", got)
	default:
	}
	if sentinel() {
		t.Fatal("stop of the sentinel that fired reported true")
	}
}

func TestClockWithTimeoutEndsWhenAdvanced(t *testing.T) {
	t.Parallel()
	drv := newDriver(t)
	d := openDriven(t, drv)

	canceled, cancelNow := clock.WithTimeout(context.Background(), d, 2*time.Hour)
	cancelNow()
	if err := canceled.Err(); err != context.Canceled {
		t.Fatalf("context after its cancel has Err %v, want %v", err, context.Canceled)
	}

	ctx, cancel := clock.WithTimeout(context.Background(), d, time.Hour)
	defer cancel()
	if n := awaitWait(t, drv, time.Hour); n != time.Hour {
		t.Fatalf("AwaitWait length = %v, want 1h", n)
	}
	if err := ctx.Err(); err != nil {
		t.Fatalf("context ended before the clock advanced: %v", err)
	}
	t.Logf("wait still open while the clock was held at %v: context Err is nil", drv.Now())

	advance(t, drv, time.Hour)
	<-ctx.Done()
	if cause := context.Cause(ctx); !errors.Is(cause, context.DeadlineExceeded) {
		t.Fatalf("context cause = %v, want %v", cause, context.DeadlineExceeded)
	}
	t.Logf("wait ended after Advance: context done with cause %v", context.Cause(ctx))
}

func TestClockDriverAwaitWaitSeesAnArmedWait(t *testing.T) {
	t.Parallel()
	drv := newDriver(t)
	d := openDriven(t, drv)

	// A wait armed before the call counts.
	early := d.After(3 * time.Hour)
	if n := awaitWait(t, drv, 2*time.Hour); n != 3*time.Hour {
		t.Fatalf("AwaitWait for an armed wait returned %v, want 3h", n)
	}
	t.Logf("wait of 3h still open while the driver held the clock at %v", drv.Now())

	// A call waiting before any matching wait is armed returns the first that is long enough.
	type result struct {
		n   time.Duration
		err error
	}
	results := make(chan result, 1)
	go func() {
		n, err := drv.AwaitWait(context.Background(), 10*time.Hour)
		results <- result{n, err}
	}()
	hour := d.After(time.Hour)
	late := d.After(11 * time.Hour)
	res := <-results
	if res.err != nil {
		t.Fatalf("AwaitWait for a later wait: %v", res.err)
	}
	if res.n != 11*time.Hour {
		t.Fatalf("AwaitWait for at least 10h returned %v, want 11h", res.n)
	}

	// Canceled before a matching wait is armed, AwaitWait returns the context's error.
	canceled, cancelNow := context.WithCancel(context.Background())
	cancelNow()
	if _, err := drv.AwaitWait(canceled, 100*time.Hour); !errors.Is(err, context.Canceled) {
		t.Fatalf("AwaitWait with a canceled context returned %v, want %v", err, context.Canceled)
	}

	advance(t, drv, 3*time.Hour)
	<-early
	<-hour
	select {
	case <-late:
		t.Fatal("the 11h wait ended before its deadline")
	default:
	}
	t.Logf("the 11h wait still open at 3h while the clock was held at %v", drv.Now())

	advance(t, drv, 8*time.Hour)
	<-late
	t.Logf("the 11h wait ended after Advance to %v", drv.Now())
}

func TestClockDriverAwaitWaitOfMatchesExactLength(t *testing.T) {
	t.Parallel()
	drv := newDriver(t)
	d := openDriven(t, drv)

	// A 60s wait armed first does not satisfy a call for exactly 15s: with only the 60s wait armed, the call ends with
	// its context.
	long := d.After(time.Minute)
	canceled, cancelNow := context.WithCancel(context.Background())
	cancelNow()
	if err := drv.AwaitWaitOf(canceled, 15*time.Second); !errors.Is(err, context.Canceled) {
		t.Fatalf("AwaitWaitOf(15s) with only a 60s wait armed returned %v, want %v", err, context.Canceled)
	}

	// A 15s wait armed after the call starts satisfies it.
	awaited := make(chan error, 1)
	go func() { awaited <- drv.AwaitWaitOf(context.Background(), 15*time.Second) }()
	short := d.After(15 * time.Second)
	if err := <-awaited; err != nil {
		t.Fatalf("AwaitWaitOf(15s) for a later 15s wait: %v", err)
	}
	t.Logf("AwaitWaitOf(15s) returned once the 15s wait was armed, with the 60s wait still open at %v", drv.Now())

	advance(t, drv, 15*time.Second)
	<-short
	select {
	case <-long:
		t.Fatal("the 60s wait ended before its deadline")
	default:
	}
	advance(t, drv, 45*time.Second)
	<-long
}

// A wait stays counted once it ends, so the count tells a process that armed its next wait from one still busy with
// what the last one started.
func TestClockDriverAwaitWaitsOfCountsEveryArmedWait(t *testing.T) {
	t.Parallel()
	drv := newDriver(t)
	d := openDriven(t, drv)
	first := d.After(10 * time.Second)
	d.After(time.Minute)
	advance(t, drv, 10*time.Second)
	<-first

	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	if err := drv.AwaitWaitsOf(canceled, 10*time.Second, 2); !errors.Is(err, context.Canceled) {
		t.Fatalf("one ended 10s wait satisfied a call for two: %v", err)
	}
	awaited := make(chan error, 1)
	go func() { awaited <- drv.AwaitWaitsOf(t.Context(), 10*time.Second, 2) }()
	d.After(10 * time.Second)
	if err := <-awaited; err != nil {
		t.Fatalf("second 10s wait: %v", err)
	}
}

func TestClockDriverFollowAdvancesWithTheWallClock(t *testing.T) {
	t.Parallel()
	drv := newDriver(t)
	d := openDriven(t, drv)

	ctx, cancel := context.WithCancel(context.Background())
	followed := make(chan error, 1)
	go func() { followed <- drv.Follow(ctx) }()

	// A wait armed while the driver follows ends once about its delay of wall time has passed.
	<-d.After(200 * time.Millisecond)
	t.Logf("the 200ms wait ended while the driver followed the wall clock, at %v", drv.Now())

	cancel()
	if err := <-followed; err != nil {
		t.Fatalf("Follow ended with %v, want nil once its context ends", err)
	}
	// Follow returns only after its last advance. A wait armed after the return, with the clock where Follow left it,
	// does not end, and the clock still reads what Follow left.
	atEnd := drv.Now()
	select {
	case got := <-d.After(time.Millisecond):
		t.Fatalf("a wait armed after Follow returned ended at %v with no advance", got)
	default:
	}
	if now := drv.Now(); !now.Equal(atEnd) {
		t.Fatalf("the clock moved from %v to %v after Follow returned", atEnd, now)
	}
}

// TestClockDrivenAcrossProcesses runs the test binary again as a child that opens the clock through FromEnv and
// waits. The parent ends that wait only by advancing the clock.
func TestClockDrivenAcrossProcesses(t *testing.T) {
	if os.Getenv(childEnv) == "1" {
		runCrossProcessChild(t)
		return
	}
	drv := newDriver(t)

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestClockDrivenAcrossProcesses$")
	cmd.Env = append(os.Environ(), drv.Env(), childEnv+"=1")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("StdoutPipe: %v", err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("start child: %v", err)
	}

	// The reader ends the await when the child's output ends, so a child that exits unarmed fails the test
	// instead of leaving it waiting.
	lines := make(chan string, 16)
	awaitCtx, cancelAwait := context.WithCancel(context.Background())
	defer cancelAwait()
	go func() {
		defer close(lines)
		defer cancelAwait()
		scanner := bufio.NewScanner(stdout)
		for scanner.Scan() {
			lines <- scanner.Text()
		}
	}()

	n, err := drv.AwaitWait(awaitCtx, time.Hour)
	if err != nil {
		t.Fatalf("the child did not arm a wait: %v", err)
	}
	if n != time.Hour {
		t.Fatalf("the child's wait is %v, want 1h", n)
	}
	select {
	case line, ok := <-lines:
		if !ok {
			t.Fatal("the child exited before its wait ended")
		}
		if line == childEnded {
			t.Fatal("the child's wait ended before the parent advanced the clock")
		}
	default:
	}
	t.Logf("child's wait still open while the driver held the clock at %v", drv.Now())

	advance(t, drv, time.Hour)
	ended := false
	for line := range lines {
		if line == childEnded {
			ended = true
		}
	}
	if err := cmd.Wait(); err != nil {
		t.Fatalf("child: %v\n%s", err, stderr.String())
	}
	if !ended {
		t.Fatalf("the child exited without ending its wait")
	}
	t.Logf("child's wait ended after the parent advanced the clock")
}

// runCrossProcessChild is the child of TestClockDrivenAcrossProcesses: it opens the clock the parent names through
// FromEnv, waits an hour on it, and reports when the wait ends.
func runCrossProcessChild(t *testing.T) {
	t.Helper()
	c, err := clock.FromEnv(os.Getenv)
	if err != nil {
		t.Fatalf("FromEnv: %v", err)
	}
	if d, ok := c.(*clock.Driven); ok {
		t.Cleanup(func() {
			if err := d.Close(); err != nil {
				t.Errorf("Close: %v", err)
			}
		})
	}
	<-c.After(time.Hour)
	fmt.Println(childEnded)
}
