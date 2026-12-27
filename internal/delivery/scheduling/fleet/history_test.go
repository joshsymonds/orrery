package fleet_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/delivery/scheduling/fleet"
)

// Count allocations, excluding the size of Storage.Load's single record copy.
func TestHistoryWorkOnUnchangedQueue(t *testing.T) {
	y := newYard(t)
	ctx := t.Context()
	q := job("waiting", size(1, 1, 1))
	y.enqueue(q)
	closed := map[string]bool{}
	placement := func() float64 {
		return testing.AllocsPerRun(5, func() {
			_, err := y.Active(ctx)
			y.must(err)
			pending, err := y.Pending(ctx, closed)
			y.must(err)
			if len(pending.Settled) != 0 {
				t.Fatal("returned a closed account")
			}
			_, ok, err := y.Lookup(ctx, q.ID)
			y.must(err)
			if ok {
				t.Fatal("queued request has a reservation")
			}
		})
	}
	baseline := placement()
	measure := func() float64 {
		return testing.AllocsPerRun(5, func() { y.must(y.Enqueue(ctx, q)) })
	}
	empty := measure()
	version, data, err := y.storage.Load(ctx)
	y.must(err)
	var record map[string]json.RawMessage
	y.must(json.Unmarshal(data, &record))
	accounts := make(map[string]fleet.Reservation)
	for i := range 1000 {
		id := fmt.Sprintf("old-%d", i)
		closed[id] = true
		accounts[id] = fleet.Reservation{Request: job(id, size(1, 1, 0)), Phase: fleet.Released}
	}
	record["settled"], err = json.Marshal(accounts)
	y.must(err)
	data, err = json.Marshal(record)
	y.must(err)
	y.must(y.storage.Save(ctx, version+1, data))
	retained := measure()
	withHistory := placement()
	if got := len(y.snapshot().Settled); got != len(accounts) {
		t.Fatalf("retained %d settled accounts, want %d", got, len(accounts))
	}
	t.Logf("allocations for active, pending and miss: empty %.0f, retained %.0f", baseline, withHistory)
	if withHistory > baseline+50 {
		t.Fatal("placement reprocessed retained history")
	}
	t.Logf("allocations per repeated enqueue: empty %.0f, retained %.0f", empty, retained)
	if retained > empty+50 {
		t.Fatal("unchanged enqueue reprocessed retained history")
	}
}

func TestHistoryAcrossWriters(t *testing.T) {
	y := newYard(t)
	ctx := t.Context()
	y.join(hostA())
	y.enqueue(job("first", size(1, 1, 0)))
	r := admitted(t, y.round(), "first")
	y.launch(r)
	other := fleet.New(y.storage, y.policy, y.clock.now)
	live, ok, err := other.Lookup(ctx, "first")
	y.must(err)
	if !ok || live.Ticket != r.Ticket || live.Phase == fleet.Reserved {
		t.Fatalf("wrong live account: %+v", live)
	}
	_, err = other.Snapshot(ctx)
	y.must(err)
	y.finish(r, time.Second)
	settled, ok, err := other.Lookup(ctx, "first")
	y.must(err)
	if !ok || settled.Phase != fleet.Released || settled.Receipt == nil {
		t.Fatalf("lost receipt: %+v", settled)
	}
	y.must(other.Enqueue(ctx, job("second", size(1, 1, 0))))
	snap := y.snapshot()
	if len(snap.Settled) != 1 || snap.Settled[0].Ticket != r.Ticket || len(snap.Queue) != 1 {
		t.Fatalf("lost update: %+v", snap)
	}

	closed := map[string]bool{}
	for range 2 {
		pending, err := other.Pending(ctx, closed)
		y.must(err)
		if len(pending.Settled) != 1 || pending.Settled[0].Ticket != r.Ticket {
			t.Fatal("unfinished closure must retry")
		}
	}
	closed["first"] = true
	n, err := y.Prune(ctx, settled.ReleasedAt.Add(time.Second))
	y.must(err)
	pending, err := other.Pending(ctx, closed)
	y.must(err)
	if n != 1 || len(closed) != 0 || len(pending.Settled) != 0 {
		t.Fatal("pruned account survived")
	}
}

type rejectSave struct{ fleet.Storage }

func (rejectSave) Save(context.Context, int64, []byte) error { return errors.ErrUnsupported }

func TestHistoryRecoveredStartIsCommittedOnlyOnSave(t *testing.T) {
	y := newYard(t)
	ctx := t.Context()
	y.join(hostA())
	y.enqueue(job("lost", size(1, 1, 0)))
	r := admitted(t, y.round(), "lost")
	_, err := y.Launch(ctx, r.Ticket, r.Boot)
	y.must(err)
	_, err = y.Interrupt(ctx, r.Host, r.Boot)
	y.must(err)
	reader := fleet.New(rejectSave{y.storage}, y.policy, y.clock.now)
	at := y.clock.now()
	_, err = reader.Acknowledge(ctx, r.Ticket, at)
	wantErr(t, "rejected recovery", err, errors.ErrUnsupported)
	check := func(started time.Time) {
		t.Helper()
		got, ok, err := reader.Lookup(ctx, "lost")
		y.must(err)
		if !ok || got.Phase != fleet.Interrupted || !got.StartedAt.Equal(started) {
			t.Fatalf("want start %v, got %+v", started, got)
		}
	}
	check(time.Time{})
	_, err = y.Acknowledge(ctx, r.Ticket, at)
	y.must(err)
	check(at)
}
