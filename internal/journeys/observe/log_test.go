package observe

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/waittest"
)

var _ journeys.Recorder = (*Log)(nil)

type awaited struct {
	event journeys.Event
	err   error
}

// receive waits for an Await outside a synctest bubble. The guard is the only duration and never elapses in a passing
// run.
func receive(t *testing.T, done <-chan awaited, what string) awaited {
	t.Helper()
	guard, stop := waittest.Guard(t)
	defer stop()
	select {
	case got := <-done:
		return got
	case <-guard:
		t.Fatalf("%s never returned", what)
		return awaited{}
	}
}

func awaitAsync(ctx context.Context, l *Log, match func(journeys.Event) bool) <-chan awaited {
	done := make(chan awaited, 1)
	go func() {
		event, err := l.Await(ctx, match)
		done <- awaited{event, err}
	}()
	return done
}

func named(name string) func(journeys.Event) bool {
	return func(e journeys.Event) bool { return e.Name == name }
}

func TestEmitKeepsGivenIDsAndAssignsStableUniqueOnes(t *testing.T) {
	t.Parallel()
	l := New()
	given := l.Emit(journeys.Event{ID: "example-call", Cause: "example-turn", Source: "peer", Kind: journeys.Tool})
	first := l.Emit(journeys.Event{Source: "peer", Kind: journeys.Tool, Cause: given.ID})
	second := l.Emit(journeys.Event{Source: "other", Kind: journeys.Tool})
	if given.ID != "example-call" || given.Cause != "example-turn" || first.Cause != "example-call" {
		t.Fatalf("given identities rewritten: %+v %+v", given, first)
	}
	if first.ID == "" || second.ID == "" || first.ID == second.ID || first.ID == given.ID || second.ID == given.ID {
		t.Fatalf("synthetic ids not unique: %q %q %q", given.ID, first.ID, second.ID)
	}
	want := []string{given.ID, first.ID, second.ID}
	for range 2 {
		snap := l.Snapshot()
		if len(snap) != len(want) {
			t.Fatalf("snapshot holds %d events, want %d", len(snap), len(want))
		}
		for i, e := range snap {
			if e.ID != want[i] {
				t.Fatalf("snapshot[%d].ID = %q, want %q in emission order", i, e.ID, want[i])
			}
		}
	}
}

// Logical offsets come from a driven clock in another process. The log keeps them as given, even when they run
// backwards against its own elapsed offsets, and assigns Elapsed itself from the run's clock.
func TestEmitMeasuresElapsedAtEmitAndKeepsLogicalTime(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		l := New()
		logical := 90 * time.Second
		earlier := 10 * time.Second
		start := l.Emit(journeys.Event{
			Source: "peer", Kind: journeys.Process, Name: "launch", Phase: "start",
			Elapsed: time.Hour, Logical: &logical,
		})
		<-time.After(3 * time.Second) // advances the bubble's fake clock; no wall time passes
		end := l.Emit(journeys.Event{
			Source: "peer", Kind: journeys.Process, Name: "launch", Phase: "end", Outcome: "ok",
			Elapsed: -time.Minute, Logical: &earlier,
		})
		interrupted := l.Emit(journeys.Event{Source: "other", Kind: journeys.Process, Name: "retry", Phase: "start"})

		if start.Elapsed != 0 || end.Elapsed != 3*time.Second || interrupted.Elapsed != 3*time.Second {
			t.Fatalf("elapsed = %v, %v, %v; want 0s, 3s, 3s from the log's clock",
				start.Elapsed, end.Elapsed, interrupted.Elapsed)
		}
		if start.Logical == nil || *start.Logical != 90*time.Second || end.Logical == nil || *end.Logical != earlier {
			t.Fatalf("logical offsets rewritten: %v %v", start.Logical, end.Logical)
		}
		if interrupted.Logical != nil {
			t.Fatalf("absent logical offset became %v", *interrupted.Logical)
		}
		snap := l.Snapshot()
		if len(snap) != 3 || snap[2].ID != interrupted.ID || snap[2].Phase != "start" {
			t.Fatalf("interrupted start missing from snapshot: %+v", snap)
		}
		if snap[0].Elapsed != 0 || snap[1].Elapsed != 3*time.Second ||
			snap[1].Logical == nil || *snap[1].Logical != earlier {
			t.Fatalf("snapshot disagrees with emitted events: %+v", snap)
		}
	})
}

func TestEmitSequencesEachSourceUnderContention(t *testing.T) {
	t.Parallel()
	const sources, writersPerSource, perWriter = 4, 2, 50
	l := New()
	returned := make([][]journeys.Event, sources*writersPerSource)
	var wg sync.WaitGroup
	for w := range returned {
		wg.Go(func() {
			source := fmt.Sprintf("example-source-%d", w%sources)
			for range perWriter {
				returned[w] = append(returned[w], l.Emit(journeys.Event{Source: source, Kind: journeys.Protocol}))
			}
		})
	}
	wg.Wait()

	snap := l.Snapshot()
	if len(snap) != sources*writersPerSource*perWriter {
		t.Fatalf("snapshot holds %d events, want %d", len(snap), sources*writersPerSource*perWriter)
	}
	byID := make(map[string]journeys.Event, len(snap))
	next := make(map[string]uint64, sources)
	for i, e := range snap {
		if e.ID == "" || byID[e.ID].ID != "" {
			t.Fatalf("snapshot[%d] has empty or repeated id %q", i, e.ID)
		}
		byID[e.ID] = e
		next[e.Source]++
		if e.Seq != next[e.Source] {
			t.Fatalf("snapshot[%d] %s seq %d, want %d", i, e.Source, e.Seq, next[e.Source])
		}
		if i > 0 && e.Elapsed < snap[i-1].Elapsed {
			t.Fatalf("elapsed went backwards at %d: %v after %v", i, e.Elapsed, snap[i-1].Elapsed)
		}
	}
	for _, events := range returned {
		for _, e := range events {
			if s := byID[e.ID]; s.Seq != e.Seq || s.Source != e.Source || s.Elapsed != e.Elapsed {
				t.Fatalf("emitted %+v but snapshot recorded %+v", e, s)
			}
		}
	}
}

func TestEveryBoundaryCopiesPayloadsAndOffsets(t *testing.T) {
	t.Parallel()
	const body = "example-output"
	l := New()
	data := []byte(body)
	logical := 5 * time.Second
	got := l.Emit(journeys.Event{Source: "peer", Kind: journeys.Command, Name: "out", Data: data, Logical: &logical})
	if string(got.Data) != body || got.Logical == &logical || got.Logical == nil || *got.Logical != logical {
		t.Fatalf("emit returned %q %v", got.Data, got.Logical)
	}
	data[0], logical = 'X', time.Hour
	got.Data[1], *got.Logical = 'Y', 2*time.Hour
	snap := l.Snapshot()
	snap[0].Data[2], *snap[0].Logical = 'Z', 3*time.Hour
	waited, err := l.Await(t.Context(), func(e journeys.Event) bool {
		e.Data[3], *e.Logical = 'W', 4*time.Hour
		return true
	})
	if err != nil {
		t.Fatal(err)
	}
	waited.Data[4], *waited.Logical = 'V', 5*time.Hour

	final := l.Snapshot()[0]
	if string(final.Data) != body || *final.Logical != 5*time.Second {
		t.Fatalf("recorded event mutated through a returned copy: %q %v", final.Data, *final.Logical)
	}
}

func TestAwaitReturnsFirstRecordedMatch(t *testing.T) {
	t.Parallel()
	l := New()
	first := l.Emit(journeys.Event{Source: "peer", Name: "ready", Outcome: "first"})
	l.Emit(journeys.Event{Source: "peer", Name: "noise"})
	l.Emit(journeys.Event{Source: "peer", Name: "ready", Outcome: "second"})
	got, err := l.Await(t.Context(), named("ready"))
	if err != nil || got.ID != first.ID || got.Outcome != "first" {
		t.Fatalf("await = %+v, %v; want the first recorded match %q", got, err, first.ID)
	}
}

func TestAwaitBlocksUntilAFutureMatch(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		l := New()
		done := awaitAsync(t.Context(), l, named("ready"))
		synctest.Wait()
		if len(done) != 0 {
			t.Fatal("await returned before any event")
		}
		l.Emit(journeys.Event{Source: "peer", Name: "noise"})
		synctest.Wait()
		if len(done) != 0 {
			t.Fatal("await returned on a non-matching event")
		}
		want := l.Emit(journeys.Event{Source: "peer", Name: "ready"})
		got := <-done
		if got.err != nil || got.event.ID != want.ID {
			t.Fatalf("await = %+v, %v; want %q", got.event, got.err, want.ID)
		}
	})
}

// The bubble fails if the cancelled wait leaves any goroutine behind.
func TestAwaitEndsWithItsContext(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		l := New()
		ctx, cancel := context.WithCancel(t.Context())
		done := awaitAsync(ctx, l, named("ready"))
		l.Emit(journeys.Event{Source: "peer", Name: "noise"})
		synctest.Wait()
		cancel()
		if got := <-done; !errors.Is(got.err, context.Canceled) {
			t.Fatalf("cancelled await = %+v, %v; want context.Canceled", got.event, got.err)
		}
	})
}

// A predicate that records or reads the log must not deadlock against the wait that calls it.
func TestAwaitCallsPredicateOutsideTheLock(t *testing.T) {
	t.Parallel()
	l := New()
	l.Emit(journeys.Event{Source: "peer", Name: "earlier"})
	marked := false
	done := awaitAsync(t.Context(), l, func(e journeys.Event) bool {
		if !marked {
			marked = true
			l.Emit(journeys.Event{Source: "predicate", Name: "marker"})
		}
		_ = l.Snapshot()
		return e.Name == "ready"
	})
	marker := awaitAsync(t.Context(), l, named("marker"))
	if got := receive(t, marker, "marker from the predicate"); got.err != nil {
		t.Fatal(got.err)
	}
	want := l.Emit(journeys.Event{Source: "peer", Name: "ready"})
	if got := receive(t, done, "await with a re-entrant predicate"); got.err != nil || got.event.ID != want.ID {
		t.Fatalf("await = %+v, %v; want %q", got.event, got.err, want.ID)
	}
}

// Each round races the match against the waiters' registration. A lost wake-up or a single-waiter signal hangs a
// round until the guard fails it.
func TestAwaitWakesEveryWaiterRacingTheMatch(t *testing.T) {
	t.Parallel()
	const rounds, waiters = 100, 4
	for round := range rounds {
		l := New()
		dones := make([]<-chan awaited, waiters)
		for i := range dones {
			dones[i] = awaitAsync(t.Context(), l, named("ready"))
		}
		go l.Emit(journeys.Event{Source: "peer", Name: "ready"})
		got := make([]awaited, waiters)
		for i, done := range dones {
			got[i] = receive(t, done, fmt.Sprintf("round %d waiter %d", round, i))
		}
		snap := l.Snapshot()
		if len(snap) != 1 {
			t.Fatalf("round %d recorded %d events, want 1", round, len(snap))
		}
		for i, g := range got {
			if g.err != nil || g.event.ID != snap[0].ID {
				t.Fatalf("round %d waiter %d: %+v, %v; want %q", round, i, g.event, g.err, snap[0].ID)
			}
		}
	}
}
