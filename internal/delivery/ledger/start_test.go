package ledger_test

import (
	"context"
	"errors"
	"testing"

	"github.com/joshsymonds/orrery/internal/delivery"
	"github.com/joshsymonds/orrery/internal/delivery/ledger"
)

func owner(obs delivery.Observation) delivery.Attempt {
	return delivery.Attempt{ID:obs.Attempt,Producer:obs.Producer}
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
	if err := delivery.Collect(ctx, peer, sibling, owner(obs), measure); !errors.Is(err, delivery.ErrStarted) || launches != 1 {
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
