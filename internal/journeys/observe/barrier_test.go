package observe

import (
	"context"
	"errors"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/joshsymonds/orrery/internal/journeys"
)

func holdAsync(ctx context.Context, b *Barrier) <-chan error {
	done := make(chan error, 1)
	go func() { done <- b.Hold(ctx) }()
	return done
}

func barrierEvents(l *Log, name string) []journeys.Event {
	var out []journeys.Event
	for _, e := range l.Snapshot() {
		if e.Kind == journeys.Barrier && e.Name == name {
			out = append(out, e)
		}
	}
	return out
}

func TestBarrierHoldsUntilReleased(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		l := New()
		b := NewBarrier(l, "example-git-read")
		done := holdAsync(t.Context(), b)
		held, err := b.Held(t.Context())
		if err != nil || held.Kind != journeys.Barrier || held.Name != "example-git-read" || held.Phase != PhaseHold {
			t.Fatalf("held = %+v, %v", held, err)
		}
		synctest.Wait()
		if len(done) != 0 {
			t.Fatal("hold passed before release")
		}
		b.Release()
		if err = <-done; err != nil {
			t.Fatalf("released hold = %v", err)
		}
		events := barrierEvents(l, "example-git-read")
		if len(events) < 2 || events[0].ID != held.ID || events[1].Phase != PhaseRelease {
			t.Fatalf("barrier events = %+v; want the hold, then its release", events)
		}
	})
}

// A release that lands before the participant arrives still lets it through, and a second release is harmless. Held
// waits for an actual arrival rather than matching the release.
func TestBarrierReleasedEarlyPassesLaterHold(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		l := New()
		b := NewBarrier(l, "example-start")
		b.Release()
		b.Release()
		arrived := make(chan awaited, 1)
		go func() {
			event, err := b.Held(t.Context())
			arrived <- awaited{event, err}
		}()
		synctest.Wait()
		if len(arrived) != 0 {
			t.Fatal("held returned before any participant arrived")
		}
		if err := b.Hold(t.Context()); err != nil {
			t.Fatalf("hold after release = %v", err)
		}
		got := <-arrived
		if got.err != nil || got.event.Phase != PhaseHold || got.event.Name != "example-start" {
			t.Fatalf("held = %+v, %v", got.event, got.err)
		}
	})
}

func TestBarriersReleaseOnlyTheirOwnName(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		l := New()
		first := NewBarrier(l, "example-first")
		second := NewBarrier(l, "example-second")
		done := holdAsync(t.Context(), second)
		if _, err := second.Held(t.Context()); err != nil {
			t.Fatal(err)
		}
		first.Release()
		synctest.Wait()
		if len(done) != 0 {
			t.Fatal("another barrier's release passed this hold")
		}
		second.Release()
		if err := <-done; err != nil {
			t.Fatalf("released hold = %v", err)
		}
	})
}

// An interrupted hold stays recorded without a release, and both an abandoned hold and an unmet arrival report the
// cancellation and the barrier, so a verdict can tell an unmet barrier from a product failure.
func TestBarrierCancellationNamesTheBarrier(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		l := New()
		held := NewBarrier(l, "example-held")
		unmet := NewBarrier(l, "example-unmet")
		ctx, cancel := context.WithCancel(t.Context())
		done := holdAsync(ctx, held)
		if _, err := held.Held(t.Context()); err != nil {
			t.Fatal(err)
		}
		arrived := make(chan error, 1)
		go func() {
			_, err := unmet.Held(ctx)
			arrived <- err
		}()
		synctest.Wait()
		cancel()
		for name, err := range map[string]error{"example-held": <-done, "example-unmet": <-arrived} {
			if !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), name) {
				t.Errorf("%s: err = %v; want context.Canceled naming the barrier", name, err)
			}
		}
		events := barrierEvents(l, "example-held")
		if len(events) == 0 || events[0].Phase != PhaseHold {
			t.Fatalf("interrupted hold not recorded: %+v", events)
		}
		for _, e := range events {
			if e.Phase == PhaseRelease {
				t.Fatalf("cancelled hold recorded a release: %+v", e)
			}
		}
		if events := barrierEvents(l, "example-unmet"); len(events) != 0 {
			t.Fatalf("unmet barrier recorded events: %+v", events)
		}
	})
}
