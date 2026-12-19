package ledger_test

import (
	"context"
	"errors"
	"testing"

	"github.com/joshsymonds/orrery/internal/delivery"
	"github.com/joshsymonds/orrery/internal/delivery/ledger"
)

func owner(obs delivery.Observation) delivery.Attempt {
	return delivery.Attempt{ID: obs.Attempt, Producer: obs.Producer}
}

func TestInterruptedCollection(t *testing.T) {
	path, db, obs, c, sibling := fixture(t)
	ctx := t.Context()
	one := labelCapture{ledger.New(db)}
	requireOK(t, one.Bind(ctx, c, pin(0)))
	requireOK(t, one.Bind(ctx, sibling, pin(0)))
	launches := 0
	measure := func(context.Context, delivery.Measurement) (delivery.Observation, error) {
		launches++
		return delivery.Observation{}, context.Canceled
	}
	if err := delivery.Collect(ctx, one, c, owner(obs), measure); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	requireOK(t, db.Close())
	peer := labelCapture{ledger.New(connect(t, path))}
	if err := delivery.Collect(
		ctx,
		peer,
		sibling,
		owner(obs),
		measure,
	); !errors.Is(err, delivery.ErrStarted) ||
		launches != 1 {
		t.Fatalf("restarted without reconciling, launches %d, err %v", launches, err)
	}
	if a := read(t, peer, sibling, 0); a.Started == nil || *a.Started != owner(obs) || a.Observation != nil {
		t.Fatalf("lost attempt after reconnect: %+v", a)
	}
	requireOK(t, delivery.Complete(ctx, peer, obs))
	requireOK(t, delivery.Collect(ctx, peer, sibling, owner(obs), measure))
	if launches != 1 {
		t.Fatal("reran after recovery")
	}
}

// Two admitted receivers that both read the empty measurement must not
// both run it. The winner is durable even before it returns bytes.
func TestSimultaneousStarts(t *testing.T) {
	path, db, obs, claim, _ := fixture(t)
	ctx := t.Context()
	l := ledger.New(db)
	peer := ledger.New(connect(t, path))
	requireOK(t, l.Bind(ctx, claim, pin(0)))
	requests := []delivery.Attempt{owner(obs), {ID: "another", Producer: "peer"}}
	start := make(chan struct{})
	results := make(chan error, 2)
	for i, client := range []*ledger.Ledger{l, peer} {
		go func() {
			<-start
			results <- client.Start(ctx, claim, 1, requests[i])
		}()
	}
	close(start)
	first, second := <-results, <-results
	if second == nil {
		first, second = second, first
	}
	if first != nil || !errors.Is(second, delivery.ErrStarted) {
		t.Fatalf("competing reservations: %v and %v", first, second)
	}
	got := read(t, peer, claim, 1)
	if got.Started == nil || (*got.Started != requests[0] && *got.Started != requests[1]) {
		t.Fatalf("missing winner: %+v", got)
	}
	obs.Attempt, obs.Producer = got.Started.ID, got.Started.Producer
	for _, mutate := range []func(*delivery.Observation){
		func(o *delivery.Observation) { o.Attempt = "unreserved" },
		func(o *delivery.Observation) { o.Producer = "other" },
		func(o *delivery.Observation) { o.Inputs = "different" },
	} {
		wrong := obs
		mutate(&wrong)
		if err := peer.Record(ctx, wrong); !errors.Is(err, delivery.ErrStale) {
			t.Fatalf("wrong receipt %+v: %v", wrong, err)
		}
	}
	requireOK(t, peer.Record(ctx, obs))
}
