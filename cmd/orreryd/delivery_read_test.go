package main

import (
	"context"
	"slices"
	"sync"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

type deliveryReads struct {
	mu      sync.Mutex
	queries []string
}

func (d *deliveryReads) Read(c store.Call) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.queries = append(d.queries, c.Queries...)
}
func (*deliveryReads) Statement(context.Context, string) error  { return nil }
func (*deliveryReads) Commit(context.Context, store.Call) error { return nil }

func TestDeliveryObservationReads(t *testing.T) {
	f := newDeliveryCase(t, true, false)
	ctx := t.Context()
	f.placement.sources = f.inputs("producer")
	f.ship(f.owner.ID, 1, "consumer")
	f.ship(f.peer, 1, "producer")
	if err := f.collector.collect(ctx); err != nil || f.placement.launches != 2 {
		t.Fatalf("expected two physical observations: %d %v", f.placement.launches, err)
	}
	path, err := store.Path(f.stages.getenv)
	if err != nil {
		t.Fatal(err)
	}
	counter := new(deliveryReads)
	reader, err := store.Open(ctx, path, store.WithCallObserver(counter))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := reader.Close(); err != nil {
			t.Error(err)
		}
	}()
	for range 2 {
		counter.mu.Lock()
		counter.queries = nil
		counter.mu.Unlock()
		d, err := reader.Delivery(ctx, &v1.DeliveryGetRequest{Change: f.peer})
		if err != nil {
			t.Fatal(err)
		}
		var settled []string
		for _, p := range d.Requirements[0].Evidence {
			if p.Applicable && p.Phase == "interaction" && p.Verdict == "holds" {
				settled = append(settled, p.Run)
			}
		}
		if len(settled) != 2 || settled[0] == settled[1] {
			t.Fatal("missing independent observations", settled)
		}
		counter.mu.Lock()
		q := slices.Clone(counter.queries)
		counter.mu.Unlock()
		counts := map[string]int{}
		for _, name := range q {
			counts[name]++
		}
		// One source pin and one per delivery member, one cancellation
		// inventory, and a separate physical check for each observation.
		for name, want := range map[string]int{
			"GetProofPin": 3, "DeliveryDetachments": 1, "GetEvidenceRun": 2,
		} {
			if got := counts[name]; got != want {
				t.Errorf("%s: got %d reads, want %d", name, got, want)
			}
		}
	}
}
