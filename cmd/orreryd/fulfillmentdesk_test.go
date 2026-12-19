package main

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/joshsymonds/orrery/internal/enginehost"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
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

// A read settles only on a finished collection of the delivered combination it asks about.
func TestDeskSettlesOnTheCollectedCombination(t *testing.T) {
	t.Parallel()
	d := newFulfillmentDesk()
	if _, ready, _ := d.look("director", "c", "k.1"); ready {
		t.Fatal("settled before any collection")
	}
	end := d.collecting("c")
	_, ready, wake := d.look("director", "c", "k.1")
	if ready {
		t.Fatal("settled while collecting")
	}
	end("k.1", collectionOutcome{settled: true})
	if !deskWoken(wake) {
		t.Fatal("finishing a collection woke no reader")
	}
	for snapshot, want := range map[string]bool{"k.1": true, "k.2": true, "j.1": false} {
		page, ready, _ := d.look("director", "c", snapshot)
		if ready != want || ready && (page.Gap != "" || len(page.Assessments) != 0) {
			t.Errorf("snapshot %s: ready %t page %+v", snapshot, ready, page)
		}
	}
	if _, ready, _ := d.look("director", "other", "k.1"); ready {
		t.Fatal("another contract settled")
	}

	d.collecting("c")("k.1", collectionOutcome{})
	if _, ready, _ := d.look("director", "c", "k.1"); ready {
		t.Fatal("a requeued collection settled")
	}
	d.collecting("c")("k.3", collectionOutcome{settled: true, gap: "claim R1: recipe exited 2"})
	if page, ready, _ := d.look("director", "c", "k.3"); !ready || page.Gap != "claim R1: recipe exited 2" {
		t.Fatalf("gap: ready %t %+v", ready, page)
	}

	// Overlapping passes settle only when the last ends.
	first, second := d.collecting("c"), d.collecting("c")
	first("k.3", collectionOutcome{settled: true})
	if _, ready, _ := d.look("director", "c", "k.3"); ready {
		t.Fatal("settled while another pass collects")
	}
	second("k.3", collectionOutcome{settled: true})
	if _, ready, _ := d.look("director", "c", "k.3"); !ready {
		t.Fatal("not settled after both passes")
	}
}

// Each answer reaches only the question addressed to the same Director and contract. A refused answer leaves the
// question open, and an accepted one closes it.
func TestDeskDeliversOneAcceptedAnswer(t *testing.T) {
	t.Parallel()
	d := newFulfillmentDesk()
	var delivered []string
	answer := func(raw json.RawMessage) error {
		if string(raw) != `"ok"` {
			return proof.ErrInvalid
		}
		delivered = append(delivered, string(raw))
		return nil
	}
	end := d.collecting("c")
	_, _, wake := d.look("director", "c", "k.1")
	withdraw := d.post("director", "c", deskQuestion("apply-1"), answer)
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
	withdraw = d.post("director", "c", deskQuestion("apply-2"), answer)
	withdraw()
	if !deskWoken(wake) {
		t.Fatal("withdrawing woke no reader")
	}
	if page, _, _ = d.look("director", "c", "k.1"); len(page.Assessments) != 0 {
		t.Fatalf("withdrawn question still outstanding: %+v", page)
	}
	end("k.1", collectionOutcome{settled: true})
}

// A waiting read returns once something is addressed to it. A cancelled read returns its context's error.
func TestDeskOutstandingWakesOnAQuestion(t *testing.T) {
	t.Parallel()
	d := newFulfillmentDesk()
	end := d.collecting("c")
	defer end("k.1", collectionOutcome{settled: true})
	type read struct {
		page enginehost.AssessmentPage
		err  error
	}
	got := make(chan read, 1)
	go func() {
		page, err := d.Outstanding(t.Context(), "director", "c", "k.1")
		got <- read{page, err}
	}()
	withdraw := d.post("director", "c", deskQuestion("apply-1"), func(json.RawMessage) error { return nil })
	defer withdraw()
	r := <-got
	if r.err != nil || len(r.page.Assessments) != 1 {
		t.Fatalf("woken read: %+v %v", r.page, r.err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := d.Outstanding(ctx, "director", "other", "k.1"); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled read: %v", err)
	}
}
