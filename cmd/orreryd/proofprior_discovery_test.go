package main

import (
	"context"
	"errors"
	"maps"
	"slices"
	"sync"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/enginehost"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

// priorEvent is one live applicability discovery or one durable receiving
// review, in the order they happened.
type priorEvent struct {
	pass     int
	receiver string
	commit   bool
}

// priorLog orders applicability discoveries and review commits per receiver.
// A borrowed receiver judged an observation measured for a sibling.
type priorLog struct {
	mu       sync.Mutex
	pass     int
	events   []priorEvent
	borrowed map[string]bool
	errs     []error
}

func (l *priorLog) add(receiver *v1.ProofRecord_Consumer, commit, borrowed bool) {
	key, err := proof.RunConsumerKey(receiver)
	l.mu.Lock()
	defer l.mu.Unlock()
	if err != nil {
		l.errs = append(l.errs, err)
		return
	}
	l.events = append(l.events, priorEvent{pass: l.pass, receiver: key, commit: commit})
	if commit && borrowed {
		l.borrowed[key] = true
	}
}

func (l *priorLog) next() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.pass++
}

func (l *priorLog) borrowedKeys(t *testing.T) []string {
	t.Helper()
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.errs) > 0 {
		t.Fatalf("unkeyed receiver: %v", errors.Join(l.errs...))
	}
	return slices.Sorted(maps.Keys(l.borrowed))
}

// priorTally splits one receiver's discoveries in a pass around its commit.
type priorTally struct{ before, commits, after int }

func (l *priorLog) tally(pass int, key string) priorTally {
	l.mu.Lock()
	defer l.mu.Unlock()
	var got priorTally
	for _, e := range l.events {
		switch {
		case e.pass != pass || e.receiver != key:
		case e.commit:
			got.commits++
		case got.commits == 0:
			got.before++
		default:
			got.after++
		}
	}
	return got
}

// priorDiscovery counts live discoveries made for applicability: the two that
// bracket a judgment and each later check of a stored application.
type priorDiscovery struct {
	inner proof.InputResolver
	log   *priorLog
}

func (d priorDiscovery) Resolve(
	ctx context.Context, auth proof.RunAuthority, in proof.InputRequest,
) (proof.ResolvedInputs, error) {
	d.log.add(in.Receiver, false, false)
	return d.inner.Resolve(ctx, auth, in)
}

// priorCommits records each committed receiving review. With interrupt, a
// borrowed receiver's joint write commits and then reports failure, so the
// next pass must replay the stored application and verdict.
type priorCommits struct {
	*store.Store
	log       *priorLog
	interrupt bool
}

func (l *priorCommits) AppendAuthorizedProofs(
	ctx context.Context, access proof.Access, in proof.Append,
) (proof.Receipt, error) {
	var receiver *v1.ProofRecord_Consumer
	borrowed := false
	for _, rec := range in.Records {
		if app := rec.GetRequest().GetApplicability(); app != nil {
			borrowed = !proto.Equal(app.GetSource(), rec.GetRequest().GetReceiver())
		}
		if review := rec.GetResult().GetReview(); review != nil {
			receiver = review.GetReceiver()
		}
	}
	receipt, err := l.Store.AppendAuthorizedProofs(ctx, access, in)
	if err != nil || receiver == nil {
		return receipt, err
	}
	l.log.add(receiver, true, borrowed)
	if l.interrupt && borrowed {
		return proof.Receipt{}, proof.ErrUnavailable
	}
	return receipt, nil
}

func priorReviewCase(t *testing.T, interrupt bool) (*deliveryCase, *proofStepScript, *priorLog, *priorCommits) {
	t.Helper()
	f := newDeliveryCase(t, false, true)
	f.placement.failAssertion = false
	f.placement.sources = f.inputs("producer")
	f.ship(f.owner.ID, 1, "consumer")
	f.ship(f.peer, 1, "producer")
	script := &proofStepScript{results: map[string]string{}, offerReuse: true}
	f.useJudges(t, script)
	log := &priorLog{pass: 1, borrowed: map[string]bool{}}
	runs := f.stages.host.proofRuns
	app, ok := runs.Services.Application.(enginehost.ProofApplicability)
	if !ok {
		t.Fatalf("expected production applicability, got %T", runs.Services.Application)
	}
	app.Resolver = priorDiscovery{inner: app.Resolver, log: log}
	runs.Services.Application = app
	ledger := &priorCommits{Store: f.st, log: log, interrupt: interrupt}
	runs.Ledger = ledger
	return f, script, log, ledger
}

// A borrowed receiver's joint assessment discovers live inputs before and
// after its judgment, then commits applicability and verdict together. That
// post-judgment discovery is the check for the commit, as it is for a
// receiver of its own measurement. A replay judges nothing, so it must still
// check the stored application against live inputs once before credit.
func TestPriorReviewDiscoveries(t *testing.T) {
	t.Parallel()
	t.Run("fresh", func(t *testing.T) {
		t.Parallel()
		f, script, log, _ := priorReviewCase(t, false)
		if err := f.collector.collect(t.Context()); err != nil {
			t.Fatal(err)
		}
		borrowed := log.borrowedKeys(t)
		if len(borrowed) != 2 || f.placement.launches != 2 ||
			script.starts != (proofStepCounts{selection: 4, assessment: 4}) {
			t.Fatalf("want two measured and two borrowed receivers: borrowed %q, launches %d, starts %+v",
				borrowed, f.placement.launches, script.starts)
		}
		for _, key := range borrowed {
			got := log.tally(1, key)
			if got.before != 2 || got.commits != 1 {
				t.Errorf("%q: %d discoveries around %d joint commits, want 2 and 1", key, got.before, got.commits)
			}
			if got.after != 0 {
				t.Errorf("%q: %d discoveries after its fresh joint commit, want 0", key, got.after)
			}
		}
	})

	t.Run("replay", func(t *testing.T) {
		t.Parallel()
		f, script, log, ledger := priorReviewCase(t, true)
		if err := f.collector.collect(t.Context()); !errors.Is(err, proof.ErrUnavailable) {
			t.Fatalf("want interrupted borrowed reviews, got %v", err)
		}
		borrowed := log.borrowedKeys(t)
		if len(borrowed) != 2 || f.placement.launches != 2 {
			t.Fatalf("want two borrowed receivers interrupted after commit: borrowed %q, launches %d",
				borrowed, f.placement.launches)
		}
		for _, key := range borrowed {
			if got := log.tally(1, key); got != (priorTally{before: 2, commits: 1}) {
				t.Errorf("%q: interrupted pass %+v, want two discoveries then one commit", key, got)
			}
		}
		judged := script.starts
		ledger.interrupt = false
		log.next()
		if err := f.collector.collect(t.Context()); err != nil {
			t.Fatalf("replay: %v", err)
		}
		if script.starts != judged || f.placement.launches != 2 {
			t.Fatalf("replay judged or measured again: starts %+v, launches %d", script.starts, f.placement.launches)
		}
		for _, key := range borrowed {
			if got := log.tally(2, key); got != (priorTally{before: 1}) {
				t.Errorf("%q: replay %+v, want one live check of the stored application and no commit", key, got)
			}
		}
	})
}
