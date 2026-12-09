package grants

import (
	"context"
	"log/slog"
	"testing"

	"github.com/joshsymonds/orrery/internal/clock"
)

// silentHost is a host whose processes never answer: each ask waits until its context ends, and then fails.
type silentHost struct{}

// ProcessAlive waits until ctx ends, and reports the end as the failed ask.
func (silentHost) ProcessAlive(ctx context.Context, _ int, _ int64) (bool, error) {
	<-ctx.Done()
	return false, ctx.Err()
}

// HolderAlive waits until ctx ends, and reports the end as the failed ask.
func (silentHost) HolderAlive(ctx context.Context, _ string) (bool, error) {
	<-ctx.Done()
	return false, ctx.Err()
}

// TestClockBrokerAskBoundIsReadFromItsClock checks that the bound of an ask of another host's processes is a wait on the
// broker's clock: the ask of a host that never answers stays open until the test's clock passes remoteAskBound, and
// then the grant is kept.
func TestClockBrokerAskBoundIsReadFromItsClock(t *testing.T) {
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
	b := NewBroker(Config{
		Host: testHost, Hosts: map[string]HostProcesses{testHost: silentHost{}}, Environ: commandEnv(),
		Now: fixedNow, Logger: slog.New(slog.DiscardHandler), Clock: driven,
	})
	t.Cleanup(b.Close)

	kept := make(chan bool, 1)
	go func() {
		kept <- b.lastsOf(t.Context(), testHost, 1, 0, "")
	}()
	length, err := drv.AwaitWait(t.Context(), remoteAskBound)
	if err != nil {
		t.Fatalf("AwaitWait: %v", err)
	}
	if length != remoteAskBound {
		t.Fatalf("the ask armed a wait of %v on the clock, want remoteAskBound %v", length, remoteAskBound)
	}
	select {
	case <-kept:
		t.Fatal("the ask of a silent host ended before the clock passed its bound")
	default:
	}
	if err = drv.Advance(remoteAskBound); err != nil {
		t.Fatalf("Advance: %v", err)
	}
	if !<-kept {
		t.Fatal("the ask of a silent host failed and the grant was not kept")
	}
}
