package grants

import (
	"log/slog"
	"testing"
	"testing/synctest"
	"time"

	"github.com/joshsymonds/orrery/internal/clock"
	"github.com/joshsymonds/orrery/internal/waittest"
)

// TestClockBrokerRemoteWatchWaitsOnItsClock checks that the watch of a grant on another host arms its wait on the
// broker's clock: while the test holds the clock still, the host is asked nothing, and once the test advances the clock
// by remotePoll, the host receives the watch's one ask. The host never answers, so stopping the watch withdraws the ask.
func TestClockBrokerRemoteWatchWaitsOnItsClock(t *testing.T) {
	t.Parallel()
	drv, err := clock.NewDriver(t.TempDir(), fixedNow())
	if err != nil {
		t.Fatalf("NewDriver: %v", err)
	}
	driven, err := clock.OpenDriven(drv.Path())
	if err != nil {
		t.Fatalf("OpenDriven: %v", err)
	}
	t.Cleanup(func() {
		if closeErr := driven.Close(); closeErr != nil {
			t.Errorf("close driven clock: %v", closeErr)
		}
	})
	const other = "other"
	host := newQuietHost()
	b := NewBroker(Config{
		Host: testHost, Hosts: map[string]HostProcesses{other: host}, Environ: commandEnv(),
		Now: fixedNow, Logger: slog.New(slog.DiscardHandler), Clock: driven,
	})
	t.Cleanup(b.Close)

	entry := &waiter{req: Request{Host: other, ClientHost: other, ClientPID: 1}}
	_, stop := b.clientWatchOf(t.Context(), entry)
	t.Cleanup(stop)
	if err = drv.AwaitWaitOf(t.Context(), remotePoll); err != nil {
		t.Fatalf("AwaitWaitOf: %v", err)
	}
	select {
	case <-host.asks:
		t.Fatal("the host was asked before the clock passed remotePoll")
	default:
	}
	if err = drv.Advance(remotePoll); err != nil {
		t.Fatalf("Advance: %v", err)
	}
	guard, stopGuard := waittest.Guard(t)
	defer stopGuard()
	select {
	case <-host.asks:
	case <-guard:
		t.Fatal("no host ask after advancing the driven clock by remotePoll")
	}
	stop()
	select {
	case <-host.withdrawn:
	case <-guard:
		t.Fatal("stopping the watch did not withdraw the host ask")
	}
	if n := host.outstanding.Load(); n != 0 {
		t.Fatalf("%d asks outstanding after stop, want none", n)
	}
}

// TestRemoteWatchArmsBeforeReturning holds AfterFunc between announcing the wait and setting its deadline. A caller
// that can advance the clock in that gap moves the first poll a whole interval past the intended deadline.
func TestRemoteWatchArmsBeforeReturning(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		clk := newWatchClock()
		host := newQuietHost()
		announced := make(chan struct{})
		release := make(chan struct{})
		arm := func(d time.Duration, f func()) func() bool {
			close(announced)
			<-release
			return clk.AfterFunc(d, f)
		}
		started := make(chan func(), 1)
		go func() {
			_, stop, _ := remoteClientWatch(t.Context(), slog.New(slog.DiscardHandler), arm, host, controllerPID, 777)
			started <- stop
		}()
		<-announced
		synctest.Wait()
		if len(started) != 0 {
			t.Error("watch returned before its first poll had a deadline")
		}
		close(release)
		stop := <-started
		defer stop()

		clk.advance(remotePoll - time.Nanosecond)
		synctest.Wait()
		if n := host.outstanding.Load(); n != 0 {
			t.Fatalf("%d asks before remotePoll, want none", n)
		}
		clk.advance(time.Nanosecond)
		synctest.Wait()
		if n := host.outstanding.Load(); n != 1 {
			t.Fatalf("%d asks at remotePoll, want one", n)
		}
	})
}
