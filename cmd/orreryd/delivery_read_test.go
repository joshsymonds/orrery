package main

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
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
	if err := f.st.RecordRelease(ctx, f.owner.ID, store.ReleaseRun{
		Attempt:  1,
		Position: 1,
		Part:     store.ReleasePartAfterRelease,
		Step:     "R1",
		Head:     "consumer",
		Passed:   true,
		Evidence: "retained release assertion",
		Reason:   "consumer read producer",
		At:       routingNow(),
	}); err != nil {
		t.Fatal(err)
	}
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
	checkSingleApplication(t, f, reader, counter)
}

func checkSingleApplication(t *testing.T, f *deliveryCase, reader *store.Store, counter *deliveryReads) {
	t.Helper()
	ctx := t.Context()
	d, err := f.st.Delivery(ctx, &v1.DeliveryGetRequest{Change: f.peer})
	if err != nil {
		t.Fatal(err)
	}
	actor, err := f.st.DesignConversation(ctx, d.Design)
	if err != nil {
		t.Fatal(err)
	}
	inputs, err := f.st.FulfillmentInputs(ctx, d, actor)
	if err != nil {
		t.Fatal(err)
	}
	group, err := f.collector.member(ctx, d, f.peer, actor, inputs)
	if err != nil || len(group) != 1 {
		t.Fatalf("receivers %d: %v", len(group), err)
	}
	r := group[0]
	if err := r.inspect(ctx, f.stages); err != nil || len(r.rows) != 2 {
		t.Fatalf("rows %d: %v", len(r.rows), err)
	}
	counter.mu.Lock()
	counter.queries = nil
	counter.mu.Unlock()
	row := r.rows[0]
	if err := reader.CheckProofApplication(
		ctx,
		r.auth.Access,
		actor,
		row.ApplicationID,
		row.Verdicts.Receiver,
	); err != nil {
		t.Fatal(err)
	}
	counter.mu.Lock()
	all := slices.Contains(counter.queries, "DeliveryDetachments")
	counter.mu.Unlock()
	if all {
		t.Error("a single applicability check projected the whole delivery")
	}

	var citations []string
	for _, item := range d.Requirements[0].Evidence {
		if item.Applicable && (item.Phase == "interaction" || item.Phase == store.ReleasePartAfterRelease) {
			citations = append(citations, item.Run)
		}
	}
	judgeInteraction(t, f.st, f.owner.ID, citations, "holds", "fulfilled")
	if err := reader.CheckProofApplication(
		ctx,
		r.auth.Access,
		actor,
		row.ApplicationID,
		row.Verdicts.Receiver,
	); !errors.Is(
		err,
		proof.ErrStale,
	) {
		t.Fatalf("expected fulfillment to fence the registered receiver: %v", err)
	}
}
