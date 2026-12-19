package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/enginehost"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

func deskWoken(wake <-chan struct{}) bool {
	select {
	case <-wake:
		return true
	default:
		return false
	}
}

func deskQuestion(id string) enginehost.OutstandingAssessment {
	return enginehost.OutstandingAssessment{
		Request: &proof.Record{Id: id, Payload: &v1.ProofRecord_Request_{Request: &v1.ProofRecord_Request{}}},
		Prompt:  "Judge " + id,
		Schema:  `{"type":"object"}`,
	}
}

func deskDelivery(snapshot string) *v1.DeliveryRecord {
	return &v1.DeliveryRecord{Contract: "c", Snapshot: snapshot}
}

// fixedCombination is a delivery that keeps verifying snapshot.
func fixedCombination(snapshot string) enginehost.Combination {
	return func(context.Context) (string, bool, error) { return snapshot, true, nil }
}

func deskNow() time.Time { return routingNow() }

// deskBell records the wakes the desk gives the Director outside a read, and the wakes reads mark finished. It answers a
// waiting question's check with delivery and director.
type deskBell struct {
	mu     sync.Mutex
	raised []string
	marked []string
	// moved makes every wake find its combination moved, as the store does after a decision or a newer combination.
	moved    bool
	delivery *v1.DeliveryRecord
	director string
	readErr  error
}

func (b *deskBell) FulfillmentAssessments(_ context.Context, d *v1.DeliveryRecord, _ time.Time) (string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.moved {
		return "", nil
	}
	event := fmt.Sprintf("delivery:%s:%d", d.GetContract(), len(b.raised)+1)
	b.raised = append(b.raised, event)
	return event, nil
}

func (b *deskBell) FulfillmentServed(
	_ context.Context, _ *v1.DeliveryRecord, director string, _ []string, _ time.Time,
) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.raised) > 0 {
		mark := director + " " + b.raised[len(b.raised)-1]
		if !slices.Contains(b.marked, mark) {
			b.marked = append(b.marked, mark)
		}
	}
	return nil
}

func (*deskBell) CloseFulfillmentAssessment(context.Context, string, string) error { return nil }

func (b *deskBell) MarkCallerEvent(_ context.Context, event, session string, _ time.Time) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.marked = append(b.marked, session+" "+event)
	return nil
}

func (b *deskBell) Delivery(context.Context, *v1.DeliveryGetRequest) (*v1.DeliveryRecord, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.delivery, b.readErr
}

func (b *deskBell) DesignConversation(context.Context, string) (string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.director, nil
}

func (b *deskBell) seen() (raised, marked []string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.raised), slices.Clone(b.marked)
}

func acceptAnswer(json.RawMessage) error { return nil }

// A read settles only on a finished collection of the delivered combination it asks about. Before the boot pass has
// registered what it collects a read with no collection waits; after it, the read is told nothing is collecting.
func TestDeskSettlesOnTheCollectedCombination(t *testing.T) {
	t.Parallel()
	d := newFulfillmentDesk(&deskBell{}, deskNow)
	if _, ready, _ := d.look("director", "c", "k.1"); ready {
		t.Fatal("settled before any collection")
	}
	d.boot()
	if page, ready, _ := d.look("director", "c", "k.1"); !ready || !page.Idle {
		t.Fatalf("after boot with no collection: ready %t %+v", ready, page)
	}
	pass := d.collecting(deskDelivery("k.1"))
	page, ready, wake := d.look("director", "c", "k.1")
	if ready || page.Idle {
		t.Fatalf("settled while collecting: %+v", page)
	}
	pass.end("k.1", collectionOutcome{settled: true})
	if !deskWoken(wake) {
		t.Fatal("finishing a collection woke no reader")
	}
	for snapshot, want := range map[string]bool{"k.1": true, "k.2": true, "j.1": false} {
		page, ready, _ := d.look("director", "c", snapshot)
		if ready != want || ready && (page.Gap != "" || page.Idle || len(page.Assessments) != 0) {
			t.Errorf("snapshot %s: ready %t page %+v", snapshot, ready, page)
		}
	}
	if page, ready, _ := d.look("director", "other", "k.1"); !ready || !page.Idle {
		t.Fatalf("another contract: ready %t %+v", ready, page)
	}

	d.collecting(deskDelivery("k.1")).end("k.1", collectionOutcome{})
	if _, ready, _ := d.look("director", "c", "k.1"); ready {
		t.Fatal("a requeued collection settled")
	}
	gapped := collectionOutcome{settled: true, gap: "claim R1: recipe exited 2"}
	d.collecting(deskDelivery("k.3")).end("k.3", gapped)
	if page, ready, _ := d.look("director", "c", "k.3"); !ready || page.Gap != "claim R1: recipe exited 2" {
		t.Fatalf("gap: ready %t %+v", ready, page)
	}

	// Overlapping passes settle only when the last ends.
	first, second := d.collecting(deskDelivery("k.3")), d.collecting(deskDelivery("k.3"))
	first.end("k.3", collectionOutcome{settled: true})
	if _, ready, _ := d.look("director", "c", "k.3"); ready {
		t.Fatal("settled while another pass collects")
	}
	second.end("k.3", collectionOutcome{settled: true})
	if _, ready, _ := d.look("director", "c", "k.3"); !ready {
		t.Fatal("not settled after both passes")
	}

	// A round the collector has queued keeps a read waiting until it collects.
	queued := d.expect("q")
	if page, ready, _ := d.look("director", "q", "k.1"); ready {
		t.Fatalf("a queued collection read as idle: %+v", page)
	}
	queued()
}

// Each answer reaches only the question addressed to the same Director and contract. A refused answer leaves the
// question open, and an accepted one closes it.
func TestDeskDeliversOneAcceptedAnswer(t *testing.T) {
	t.Parallel()
	d := newFulfillmentDesk(&deskBell{}, deskNow)
	var delivered []string
	answer := func(raw json.RawMessage) error {
		if string(raw) != `"ok"` {
			return proof.ErrInvalid
		}
		delivered = append(delivered, string(raw))
		return nil
	}
	pass := d.collecting(deskDelivery("k.1"))
	_, _, wake := d.look("director", "c", "k.1")
	withdraw := d.post(t.Context(), "director", "c", deskQuestion("apply-1"), answer)
	if !deskWoken(wake) {
		t.Fatal("posting woke no reader")
	}
	page, ready, _ := d.look("director", "c", "k.1")
	if !ready || len(page.Assessments) != 1 || page.Assessments[0].Request.GetId() != "apply-1" {
		t.Fatalf("outstanding: ready %t %+v", ready, page)
	}
	if _, ready, _ = d.look("someone", "c", "k.1"); ready {
		t.Fatal("another session sees the Director's question")
	}
	for name, try := range map[string][3]string{
		"other director": {"someone", "c", "apply-1"},
		"other contract": {"director", "d", "apply-1"},
		"other request":  {"director", "c", "apply-2"},
	} {
		if err := d.Answer(t.Context(), try[0], try[1], try[2], json.RawMessage(`"ok"`)); !errors.Is(
			err, proof.ErrNotFound) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := d.Answer(t.Context(), "director", "c", "apply-1", json.RawMessage(`"bad"`)); !errors.Is(
		err, proof.ErrInvalid) {
		t.Fatalf("malformed answer: %v", err)
	}
	if page, _, _ = d.look("director", "c", "k.1"); len(page.Assessments) != 1 || len(delivered) != 0 {
		t.Fatalf("a refused answer closed the question: %+v %v", page, delivered)
	}
	if err := d.Answer(t.Context(), "director", "c", "apply-1", json.RawMessage(`"ok"`)); err != nil {
		t.Fatal(err)
	}
	if err := d.Answer(t.Context(), "director", "c", "apply-1", json.RawMessage(`"ok"`)); !errors.Is(
		err, proof.ErrNotFound) {
		t.Fatalf("answered twice: %v", err)
	}
	if page, ready, _ = d.look("director", "c", "k.1"); ready || len(page.Assessments) != 0 ||
		len(delivered) != 1 {
		t.Fatalf("after the answer: ready %t %+v %v", ready, page, delivered)
	}
	withdraw()

	_, _, wake = d.look("director", "c", "k.1")
	withdraw = d.post(t.Context(), "director", "c", deskQuestion("apply-2"), answer)
	withdraw()
	if !deskWoken(wake) {
		t.Fatal("withdrawing woke no reader")
	}
	if page, _, _ = d.look("director", "c", "k.1"); len(page.Assessments) != 0 {
		t.Fatalf("withdrawn question still outstanding: %+v", page)
	}
	pass.end("k.1", collectionOutcome{settled: true})
}

// A waiting read returns once something is addressed to it. A cancelled read returns its context's error.
func TestDeskOutstandingWakesOnAQuestion(t *testing.T) {
	t.Parallel()
	d := newFulfillmentDesk(&deskBell{}, deskNow)
	pass := d.collecting(deskDelivery("k.1"))
	defer pass.end("k.1", collectionOutcome{settled: true})
	type read struct {
		page enginehost.AssessmentPage
		err  error
	}
	got := make(chan read, 1)
	go func() {
		page, err := d.Outstanding(t.Context(), "director", "c", fixedCombination("k.1"))
		got <- read{page, err}
	}()
	withdraw := d.post(t.Context(), "director", "c", deskQuestion("apply-1"), acceptAnswer)
	defer withdraw()
	r := <-got
	if r.err != nil || len(r.page.Assessments) != 1 {
		t.Fatalf("woken read: %+v %v", r.page, r.err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := d.Outstanding(ctx, "director", "other", fixedCombination("k.1")); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled read: %v", err)
	}
}

// presentRead starts a read of contract c by director that is in progress before it returns. The read's first look
// at the delivered combination waits for release, which gives the combination or fails it.
func presentRead(
	t *testing.T, d *fulfillmentDesk, director string,
) (release chan<- error, result <-chan error, page *enginehost.AssessmentPage) {
	t.Helper()
	entered := make(chan struct{})
	gate := make(chan error, 1)
	done := make(chan error, 1)
	page = new(enginehost.AssessmentPage)
	var first atomic.Bool
	current := func(ctx context.Context) (string, bool, error) {
		if first.CompareAndSwap(false, true) {
			close(entered)
			select {
			case <-ctx.Done():
				return "", false, ctx.Err()
			case err := <-gate:
				if err != nil {
					return "", false, err
				}
			}
		}
		return "k.1", true, nil
	}
	go func() {
		got, err := d.Outstanding(t.Context(), director, "c", current)
		*page = got
		done <- err
	}()
	<-entered
	return gate, done, page
}

// The Director is woken outside a read only for a question no read can return: none is in progress when it is posted,
// or the read in progress leaves without returning it. A read that returns a question marks the wake raised for it
// finished, so a wake raised while the Director is in its turn, between one answer and its next read, is never sent.
func TestDeskWakesTheDirectorOnlyWhenNoReadIsPresent(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	bell := &deskBell{}
	d := newFulfillmentDesk(bell, deskNow)
	pass := d.collecting(deskDelivery("k.1"))
	defer pass.end("k.1", collectionOutcome{settled: true})
	read := func(want ...string) {
		t.Helper()
		page, err := d.Outstanding(ctx, "director", "c", fixedCombination("k.1"))
		got := make([]string, 0, len(page.Assessments))
		for _, a := range page.Assessments {
			got = append(got, a.Request.GetId())
		}
		if err != nil || !slices.Equal(got, want) {
			t.Fatalf("read %v, want %v: %v", got, want, err)
		}
		for _, id := range got {
			if err = d.Answer(ctx, "director", "c", id, json.RawMessage(`{}`)); err != nil {
				t.Fatal(err)
			}
		}
	}
	expect := func(step string, raised, marked []string) {
		t.Helper()
		gotRaised, gotMarked := bell.seen()
		if !slices.Equal(gotRaised, raised) || !slices.Equal(gotMarked, marked) {
			t.Fatalf("%s: raised %v marked %v, want %v and %v", step, gotRaised, gotMarked, raised, marked)
		}
	}

	// The first question finds no read: the Director's one wake for the combination.
	defer d.post(t.Context(), "director", "c", deskQuestion("apply-1"), acceptAnswer)()
	if err := d.summon(ctx, "director", "c"); err != nil {
		t.Fatal(err)
	}
	expect("first question", []string{"delivery:c:1"}, nil)
	read("apply-1")
	expect("first read", []string{"delivery:c:1"}, []string{"director delivery:c:1"})
	if err := d.summon(ctx, "director", "c"); err != nil {
		t.Fatal(err)
	}
	expect("a returned question", []string{"delivery:c:1"}, []string{"director delivery:c:1"})

	// A read in progress returns the next question itself.
	release, result, page := presentRead(t, d, "director")
	defer d.post(t.Context(), "director", "c", deskQuestion("apply-2"), acceptAnswer)()
	if err := d.summon(ctx, "director", "c"); err != nil {
		t.Fatal(err)
	}
	expect("question during a read", []string{"delivery:c:1"}, []string{"director delivery:c:1"})
	release <- nil
	if err := <-result; err != nil || len(page.Assessments) != 1 {
		t.Fatalf("present read: %+v %v", page, err)
	}
	if err := d.Answer(ctx, "director", "c", "apply-2", json.RawMessage(`{}`)); err != nil {
		t.Fatal(err)
	}

	// Posted between the Director's answer and its next read: a wake is raised, and the next read marks it. A read
	// by another session does not stand in for the Director's.
	releaseOther, other, _ := presentRead(t, d, "someone")
	defer d.post(t.Context(), "director", "c", deskQuestion("apply-3"), acceptAnswer)()
	if err := d.summon(ctx, "director", "c"); err != nil {
		t.Fatal(err)
	}
	expect("question between reads", []string{"delivery:c:1", "delivery:c:2"}, []string{"director delivery:c:1"})
	read("apply-3")
	expect("read after the wake", []string{"delivery:c:1", "delivery:c:2"},
		[]string{"director delivery:c:1", "director delivery:c:2"})
	releaseOther <- nil
	pass.end("k.1", collectionOutcome{settled: true})
	if err := <-other; err != nil {
		t.Fatal(err)
	}
	pass = d.collecting(deskDelivery("k.1"))
	defer pass.end("k.1", collectionOutcome{settled: true})

	// A read in progress that leaves without returning the question raises the wake as it leaves.
	release, result, _ = presentRead(t, d, "director")
	defer d.post(t.Context(), "director", "c", deskQuestion("apply-4"), acceptAnswer)()
	if err := d.summon(ctx, "director", "c"); err != nil {
		t.Fatal(err)
	}
	expect("question during a failing read", []string{"delivery:c:1", "delivery:c:2"},
		[]string{"director delivery:c:1", "director delivery:c:2"})
	release <- errors.New("delivery read failed")
	if err := <-result; err == nil {
		t.Fatal("a failed combination read returned a page")
	}
	expect("the read left", []string{"delivery:c:1", "delivery:c:2", "delivery:c:3"},
		[]string{"director delivery:c:1", "director delivery:c:2"})
}

// A read waits on the delivery's current combination, read again at each change, so a read parked on a combination
// that moved settles with the collection of the new one. A delivery that stops verifying ends the read.
func TestDeskReadFollowsTheDeliveredCombination(t *testing.T) {
	t.Parallel()
	d := newFulfillmentDesk(&deskBell{}, deskNow)
	var snapshot atomic.Value
	snapshot.Store("k.1")
	var verifying atomic.Bool
	verifying.Store(true)
	entered := make(chan struct{})
	var first sync.Once
	current := func(ctx context.Context) (string, bool, error) {
		first.Do(func() { close(entered) })
		value, _ := snapshot.Load().(string)
		return value, verifying.Load(), ctx.Err()
	}
	collecting := d.collecting(deskDelivery("k.1"))
	type read struct {
		page enginehost.AssessmentPage
		err  error
	}
	got := make(chan read, 1)
	go func() {
		page, err := d.Outstanding(t.Context(), "director", "c", current)
		got <- read{page, err}
	}()
	<-entered
	collecting.end("k.1", collectionOutcome{})
	snapshot.Store("j.1")
	d.collecting(deskDelivery("j.1")).end("j.1", collectionOutcome{settled: true})
	r := <-got
	if r.err != nil || r.page.Idle || r.page.Closed || r.page.Gap != "" || len(r.page.Assessments) != 0 {
		t.Fatalf("moved combination: %+v %v", r.page, r.err)
	}

	waiting := d.collecting(deskDelivery("j.1"))
	defer waiting.end("j.1", collectionOutcome{settled: true})
	parked := make(chan struct{})
	var once sync.Once
	go func() {
		page, err := d.Outstanding(t.Context(), "director", "c", func(context.Context) (string, bool, error) {
			once.Do(func() { close(parked) })
			return "j.1", verifying.Load(), nil
		})
		got <- read{page, err}
	}()
	<-parked
	verifying.Store(false)
	d.Refresh()
	if r = <-got; r.err != nil || !r.page.Closed {
		t.Fatalf("closed delivery: %+v %v", r.page, r.err)
	}
}

// A wake that finds the delivered combination moved raises nothing. The summon returns errAssessmentStale and tells every
// waiting question to check. A read that leaves such a question behind still returns what it found.
func TestDeskSummonFindsTheCombinationMoved(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	bell := &deskBell{moved: true}
	d := newFulfillmentDesk(bell, deskNow)
	pass := d.collecting(deskDelivery("k.1"))
	defer pass.end("k.1", collectionOutcome{settled: true})
	stirred := d.stirred()
	defer d.post(t.Context(), "director", "c", deskQuestion("apply-1"), acceptAnswer)()
	if err := d.summon(ctx, "director", "c"); !errors.Is(err, errAssessmentStale) || !errors.Is(err, proof.ErrStale) {
		t.Fatalf("summon over a moved combination: %v", err)
	}
	if !deskWoken(stirred) {
		t.Fatal("a moved combination told no waiting question to check")
	}
	page, err := d.Outstanding(ctx, "director", "c", func(context.Context) (string, bool, error) {
		return "k.1", false, nil
	})
	if err != nil || !page.Closed {
		t.Fatalf("a read leaving a question of a moved combination: %+v %v", page, err)
	}
	if raised, _ := bell.seen(); len(raised) != 0 {
		t.Fatalf("woke the Director for a moved combination: %v", raised)
	}
}

// A waiting question is still current only while the delivery verifies the combination it was asked of and its
// Director is the Design's working conversation. Evidence committed during collection changes neither.
func TestDeskQuestionChecksItIsStillCurrent(t *testing.T) {
	t.Parallel()
	request := &proof.Record{Id: "apply-1", Actor: "director", Scope: &v1.ProofRecord_Scope{
		Design: "design", DeliverySnapshot: "k.1",
		Effective: &v1.ProofRecord_Agreement{Contract: "c", Version: 2, Plan: 3},
	}}
	delivery := func(state string, version, plan int64, snapshot string) *v1.DeliveryRecord {
		return &v1.DeliveryRecord{
			Contract: "c", Design: "design", State: state, Version: version,
			Plan: &v1.DeliveryPlan{Revision: plan}, Snapshot: snapshot,
		}
	}
	for name, c := range map[string]struct {
		delivery *v1.DeliveryRecord
		director string
		stale    bool
	}{
		"unchanged":          {delivery(store.PhaseVerifying, 2, 3, "k.1"), "director", false},
		"evidence committed": {delivery(store.PhaseVerifying, 2, 3, "k.4"), "director", false},
		"stopped verifying":  {delivery("needs_work", 2, 3, "k.1"), "director", true},
		"revised agreement":  {delivery(store.PhaseVerifying, 3, 3, "k.1"), "director", true},
		"revised plan":       {delivery(store.PhaseVerifying, 2, 4, "k.1"), "director", true},
		"shipped again":      {delivery(store.PhaseVerifying, 2, 3, "j.1"), "director", true},
		"replaced Director":  {delivery(store.PhaseVerifying, 2, 3, "k.1"), "successor", true},
	} {
		d := newFulfillmentDesk(&deskBell{delivery: c.delivery, director: c.director}, deskNow)
		err := d.current(t.Context(), "director", request)
		if stale := errors.Is(err, errAssessmentStale); stale != c.stale || !c.stale && err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	failed := errors.New("read failed")
	d := newFulfillmentDesk(&deskBell{readErr: failed, director: "director"}, deskNow)
	err := d.current(t.Context(), "director", request)
	if !errors.Is(err, failed) || errors.Is(err, errAssessmentStale) {
		t.Fatalf("a failed read: %v", err)
	}
}

// Questions are told to check on Refresh, and when the Design's working Director reads while a question on the same
// contract waits on another Director. A read by the Director a question is addressed to, or of another contract, does
// not stir it.
func TestDeskStirsWaitingQuestions(t *testing.T) {
	t.Parallel()
	d := newFulfillmentDesk(&deskBell{}, deskNow)
	defer d.post(t.Context(), "director", "c", deskQuestion("apply-1"), acceptAnswer)()
	stirred := d.stirred()
	d.look("director", "c", "k.1")
	d.look("successor", "other", "k.1")
	if deskWoken(stirred) {
		t.Fatal("a read by the addressed Director or of another contract stirred the question")
	}
	d.look("successor", "c", "k.1")
	if !deskWoken(stirred) {
		t.Fatal("a read by another Director left the question waiting on the replaced one")
	}
	stirred = d.stirred()
	d.Refresh()
	if !deskWoken(stirred) {
		t.Fatal("Refresh stirred no question")
	}
}

func TestDeskRejectsCanceledAnswer(t *testing.T) {
	t.Parallel()
	d := newFulfillmentDesk(&deskBell{}, deskNow)
	var accepted bool
	withdraw := d.post(
		t.Context(),
		"director",
		"c",
		deskQuestion("apply-1"),
		func(json.RawMessage) error { accepted = true; return nil },
	)
	defer withdraw()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := d.Answer(ctx, "director", "c", "apply-1", nil); !errors.Is(err, context.Canceled) || accepted {
		t.Fatalf("canceled answer accepted=%t, err=%v", accepted, err)
	}
	if err := d.Answer(t.Context(), "director", "c", "apply-1", nil); err != nil || !accepted {
		t.Fatalf("valid answer accepted=%t, err=%v", accepted, err)
	}
}
