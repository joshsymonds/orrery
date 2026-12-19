package main

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"strings"
	"sync"
	"testing"
	"time"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// Each contract collects in its own lane. A contract whose Director has not answered holds up only its own lane, and a
// wake for a contract already collecting joins its next round instead of starting a second one beside it.
func TestCollectionRunsOneLanePerContract(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	desk := newFulfillmentDesk(&deskBell{}, deskNow)
	c := newFulfillmentCollector(&productionStages{assessments: desk})
	type round struct {
		contract string
		changes  map[string]bool
		full     bool
	}
	started := make(chan round, 4)
	silent := make(chan struct{})
	var mu sync.Mutex
	rounds := map[string]int{}
	c.collectRound = func(ctx context.Context, contract string, work *fulfillmentLane) error {
		mu.Lock()
		rounds[contract]++
		first := rounds[contract] == 1
		mu.Unlock()
		started <- round{contract, maps.Clone(work.changes), work.full}
		if contract == "a" && first {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-silent:
			}
		}
		return nil
	}
	a := c.dispatch(ctx, "a", map[string]bool{"x": true})
	if r := <-started; r.contract != "a" || !r.changes["x"] || r.full {
		t.Fatalf("first round %+v", r)
	}
	b := c.dispatch(ctx, "b", nil)
	if r := <-started; r.contract != "b" || !r.full {
		t.Fatalf("second contract %+v", r)
	}
	if err := <-b; err != nil {
		t.Fatalf("contract b waited on contract a: %v", err)
	}
	again := c.dispatch(ctx, "a", map[string]bool{"y": false})
	more := c.dispatch(ctx, "a", map[string]bool{"z": true})
	// The queued rounds keep a read of a from being told nothing collects it.
	desk.boot()
	if page, ready, _ := desk.look("director", "a", "k.1"); ready {
		t.Fatalf("a contract with a queued round read as %+v", page)
	}
	close(silent)
	if err := errors.Join(<-a, <-again, <-more); err != nil {
		t.Fatal(err)
	}
	if r := <-started; r.contract != "a" || len(r.changes) != 2 || r.changes["y"] || !r.changes["z"] || r.full {
		t.Fatalf("joined round %+v", r)
	}
	mu.Lock()
	defer mu.Unlock()
	if rounds["a"] != 2 || rounds["b"] != 1 {
		t.Fatalf("rounds %v", rounds)
	}
}

// failingReads fails the collector's reads while list or read is set, and records the Director's ready wakes and gaps.
type failingReads struct {
	*store.Store
	mu         sync.Mutex
	list, read error
	ready      []time.Time
	readyErr   error
	gaps       []string
	gapErr     error
}

func (f *failingReads) PendingFulfillments(ctx context.Context, changes ...string) ([]string, error) {
	f.mu.Lock()
	err := f.list
	f.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return f.Store.PendingFulfillments(ctx, changes...)
}

func (f *failingReads) Delivery(ctx context.Context, req *v1.DeliveryGetRequest) (*v1.DeliveryRecord, error) {
	f.mu.Lock()
	err := f.read
	f.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return f.Store.Delivery(ctx, req)
}

func (f *failingReads) FulfillmentReady(ctx context.Context, d *v1.DeliveryRecord, at time.Time) error {
	f.mu.Lock()
	f.ready = append(f.ready, at)
	err := f.readyErr
	f.mu.Unlock()
	if err != nil {
		return err
	}
	return f.Store.FulfillmentReady(ctx, d, at)
}

func (f *failingReads) FulfillmentGap(ctx context.Context, d *v1.DeliveryRecord, reason string, at time.Time) error {
	f.mu.Lock()
	f.gaps = append(f.gaps, reason)
	err := f.gapErr
	f.mu.Unlock()
	if err != nil {
		return err
	}
	return f.Store.FulfillmentGap(ctx, d, reason, at)
}

func TestCollectionReturnsInnerTimeoutAsGap(t *testing.T) {
	t.Parallel()
	f := newDeliveryCase(t, false, false)
	f.shipBoth(t)
	contract, actor := f.director(t)
	writes := &failingReads{Store: f.st}
	f.collector.store = writes
	for _, inner := range []error{context.DeadlineExceeded, context.Canceled} {
		writes.readyErr = fmt.Errorf("attention: %w", inner)
		if err := f.collector.collect(t.Context(), f.peer); !errors.Is(err, inner) {
			t.Fatalf("lost inner error: %v", err)
		}
		snapshot, _, err := f.combination(contract)(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		page, ready, _ := f.stages.assessments.look(actor, contract, snapshot)
		if !ready || !strings.Contains(page.Gap, writes.readyErr.Error()) {
			t.Errorf("Director waiting after %v: ready %t, gap %q", inner, ready, page.Gap)
		}
	}
}

func TestCollectionRetriesFailedAttentionWrite(t *testing.T) {
	t.Parallel()
	f := newDeliveryCase(t, false, false)
	f.shipBoth(t)
	writes := &failingReads{Store: f.st, readyErr: errors.New("write ready"), gapErr: errors.New("write gap")}
	f.collector.store = writes
	var later []func()
	f.collector.later = func(fn func()) { later = append(later, fn) }
	changes := map[string]bool{f.peer: true, f.owner.ID: false}
	err := f.collector.pass(t.Context(), changes)
	if !errors.Is(err, writes.readyErr) || !errors.Is(err, writes.gapErr) || len(later) != 1 {
		t.Fatalf("failed attention: %v, retries %d", err, len(later))
	}
	select {
	case wake := <-f.collector.wake:
		t.Fatalf("immediate retry %v", wake)
	default:
	}
	writes.readyErr, writes.gapErr = nil, nil
	later[0]()
	wake := f.takeWake(t)
	if !maps.Equal(wake, changes) {
		t.Fatalf("retry %v, want %v", wake, changes)
	}
	if err = f.collector.pass(t.Context(), wake); err != nil || len(writes.ready) != 2 ||
		len(later) != 1 || f.placement.launches != 2 {
		t.Fatalf("recovery: %v, ready %v, retries %d, launches %d", err, writes.ready, len(later), f.placement.launches)
	}
}

func (f *failingReads) fail(list, read error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.list, f.read = list, read
}

// A wake whose reads fail is not consumed: the same changes come back on the controller's clock and collect.
func TestCollectionRequeuesAfterAFailedRead(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	f := newDeliveryCase(t, false, false)
	f.placement.sources = f.inputs("producer")
	f.ship(f.owner.ID, 1, "consumer")
	f.ship(f.peer, 1, "producer")
	f.takeWake(t)
	reads := &failingReads{Store: f.st}
	f.collector.store = reads
	var later []func()
	f.collector.later = func(fn func()) { later = append(later, fn) }

	for name, failure := range map[string][2]error{
		"list":     {errors.New("list: connection reset"), nil},
		"delivery": {nil, errors.New("delivery: connection reset")},
	} {
		reads.fail(failure[0], failure[1])
		later = nil
		err := f.collector.collect(ctx, f.peer)
		if err == nil || !strings.Contains(err.Error(), "connection reset") || len(later) != 1 {
			t.Fatalf("%s: %v, %d retries", name, err, len(later))
		}
		select {
		case queued := <-f.collector.wake:
			t.Fatalf("%s: retried at once for %v", name, queued)
		default:
		}
		later[0]()
		if wake := f.takeWake(t); !wake[f.peer] {
			t.Fatalf("%s: requeued %v", name, wake)
		}
	}
	reads.fail(nil, nil)
	if err := f.collector.collect(ctx, f.peer); err != nil || f.placement.launches != 2 {
		t.Fatalf("after the reads recovered: %v, launches %d", err, f.placement.launches)
	}
}

// The ready wake belongs to a collection that settled with nothing outstanding and asked the Director nothing. A pass
// that asked the Director gave it its wake already, at the first question, and a repeat of a settled pass gives the same
// words again, which wakes no one. The wake is stamped on the controller's clock.
func TestOrdinaryReadyOnlyAfterAQuietSettledPass(t *testing.T) {
	t.Parallel()
	f := newDeliveryCase(t, false, false)
	f.shipBoth(t)
	script := &proofStepScript{results: map[string]string{}}
	judge := f.useDirector(t, script)
	reads := &failingReads{Store: f.st}
	f.collector.store = reads
	director := f.direct(t.Context(), judge)
	if err := f.collector.collect(t.Context(), f.peer); err != nil {
		t.Fatal(err)
	}
	if run := <-director; run.err != nil || len(run.answered) != 2 {
		t.Fatalf("Director: %+v", run)
	}
	if len(reads.ready) != 0 {
		t.Fatalf("a pass that asked the Director also gave the ready wake: %v", reads.ready)
	}
	select {
	case <-judge.asked:
	default:
	}
	f.collectWithoutQuestions(t, judge)
	if len(reads.ready) != 1 || !reads.ready[0].Equal(f.stages.host.fleetNow()) || len(reads.gaps) != 0 {
		t.Fatalf("settled pass: ready %v gaps %v", reads.ready, reads.gaps)
	}

	// A ready wake that cannot be written is a gap, reported with the pass's own outcome.
	reads.readyErr = errors.New("attention write failed")
	err := f.collector.collect(t.Context(), f.peer)
	if err == nil || !strings.Contains(err.Error(), "attention write failed") || len(reads.gaps) != 1 ||
		!strings.Contains(reads.gaps[0], "attention write failed") {
		t.Fatalf("failed ready wake: %v, gaps %v", err, reads.gaps)
	}
}
