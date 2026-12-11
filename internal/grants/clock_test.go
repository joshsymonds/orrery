package grants

import (
	"log/slog"
	"testing"

	"github.com/joshsymonds/orrery/internal/clock"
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
	<-host.asks
	stop()
	<-host.withdrawn
	if n := host.outstanding.Load(); n != 0 {
		t.Fatalf("%d asks outstanding after stop, want none", n)
	}
}
