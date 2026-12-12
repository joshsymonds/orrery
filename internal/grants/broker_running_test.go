package grants

import (
	"context"
	"errors"
	"testing"
)

// TestRulingStopAwaitBrokerRunning checks Running, which says whether a granted run still runs. A run a call holds runs
// until the call ends. A run Restore kept runs until its client reclaims it and that call ends. A grant the broker does
// not hold does not run, and no grant runs once the broker is closed.
func TestRulingStopAwaitBrokerRunning(t *testing.T) {
	t.Run("granted", func(t *testing.T) {
		b := brokerOn(t, openStore(t), nil)
		p := awakePool(t, "p", 1, "m1")
		ctx, cancel := context.WithCancel(t.Context())
		req := request("a", p, 1)
		req.ClientPID = livePID
		c := start(ctx, b, req)
		c.next(t)
		granted := c.next(t).Grant
		if granted == nil {
			t.Fatal("request got no grant")
		}
		if !b.Running(granted.ID) {
			t.Fatalf("Running(%s) = false while its call holds it, want true", granted.ID)
		}
		if b.Running("grant-unknown") {
			t.Fatal("Running(grant-unknown) = true, want false for a grant the broker does not hold")
		}
		cancel()
		if err := c.finish(t); !errors.Is(err, context.Canceled) {
			t.Fatalf("Acquire = %v, want context.Canceled", err)
		}
		if b.Running(granted.ID) {
			t.Fatalf("Running(%s) = true after its call ended, want false", granted.ID)
		}
	})

	t.Run("restored", func(t *testing.T) {
		s := openStore(t)
		p := awakePool(t, "p", 1, "m1")
		before := brokerOn(t, s, nil)
		kept, keptCall := grantTo(t, before, p, "b", livePID)
		closeWithBlockedCalls(t, before, keptCall)

		clients := &pidSet{live: map[int]bool{livePID: true}}
		after := brokerOn(t, s, clients.alive)
		if err := after.Restore(t.Context()); err != nil {
			t.Fatalf("Restore: %v", err)
		}
		if !after.Running(kept.ID) {
			t.Fatalf("Running(%s) = false after Restore kept it, want true", kept.ID)
		}
		reclaimCtx, cancelReclaim := context.WithCancel(t.Context())
		reclaim := start(reclaimCtx, after, Request{Project: "b", ClientPID: livePID, GrantID: kept.ID})
		if reclaimed := reclaim.next(t).Grant; reclaimed == nil || reclaimed.ID != kept.ID {
			t.Fatalf("reclaim got %+v, want grant %s", reclaimed, kept.ID)
		}
		if !after.Running(kept.ID) {
			t.Fatalf("Running(%s) = false while its reclaiming call holds it, want true", kept.ID)
		}
		cancelReclaim()
		if err := reclaim.finish(t); !errors.Is(err, context.Canceled) {
			t.Fatalf("reclaim Acquire = %v, want context.Canceled", err)
		}
		if after.Running(kept.ID) {
			t.Fatalf("Running(%s) = true after its reclaiming call ended, want false", kept.ID)
		}
	})

	t.Run("closed", func(t *testing.T) {
		b := brokerOn(t, openStore(t), nil)
		p := awakePool(t, "p", 1, "m1")
		granted, c := grantTo(t, b, p, "a", livePID)
		b.Close()
		if b.Running(granted.ID) {
			t.Fatalf("Running(%s) = true after Close, want false", granted.ID)
		}
		if err := c.finish(t); !errors.Is(err, ErrClosed) {
			t.Fatalf("Acquire on the closed broker = %v, want ErrClosed", err)
		}
	})
}
