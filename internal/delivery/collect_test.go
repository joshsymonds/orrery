package delivery

import (
	"context"
	"errors"
	"testing"
)

type captureLog struct {
	Ledger
	stored Assessment
	writes int
}

func (*captureLog) ReadCapture(_ context.Context, o Observation) (string, error) {
	if o.Artifact == "unavailable" {
		return "", ErrMissing
	}
	return "capture", nil
}

func (l *captureLog) Read(context.Context, string, string, int64) (Assessment, error) {
	return l.stored, nil
}
func (*captureLog) Start(context.Context, Claim, int64, Attempt) error { return nil }

func (l *captureLog) Record(_ context.Context, obs Observation) error {
	l.writes++
	l.stored.Observation = &obs
	return nil
}

func TestCollect(t *testing.T) {
	ctx := t.Context()
	key := Measurement{Delivery: "cli", Candidate: "candidate", Recipe: "greet", Inputs: "manifest", Sample: "original"}
	claim := Claim{
		Authors: []string{"engineer"}, Reviewers: []string{"reviewer"},
		Measurement: key,
		ID:          "text",
		Agreement:   "accepted",
		Assertion:   "says hello",
		Target:      "main",
	}
	l := &captureLog{stored: Assessment{Claim: claim, Revision: 1}}
	launches := 0
	result := Observation{Measurement: key, Attempt: "one", Producer: "writer", Artifact: Digest("capture")}
	measure := func(context.Context, Measurement) (Observation, error) {
		launches++
		return result, nil
	}
	result.Inputs = "changed at launch"
	if err := Collect(
		ctx,
		l,
		claim,
		Attempt{ID: result.Attempt, Producer: result.Producer},
		measure,
	); !errors.Is(err, ErrStale) ||
		l.writes != 0 {
		t.Fatalf("input drift: %v, writes %d", err, l.writes)
	}
	result.Inputs = key.Inputs
	for range 2 {
		if err := Collect(ctx, l, claim, Attempt{ID: result.Attempt, Producer: result.Producer}, measure); err != nil {
			t.Fatal(err)
		}
	}
	if launches != 2 || l.writes != 1 {
		t.Fatalf("launches %d, writes %d", launches, l.writes)
	}
	l.stored.Withdrawn = true
	if err := Collect(
		ctx,
		l,
		claim,
		Attempt{ID: result.Attempt, Producer: result.Producer},
		measure,
	); !errors.Is(err, ErrStale) ||
		launches != 2 {
		t.Fatalf("withdrawn claim: %v, launches %d", err, launches)
	}
}

// A receipt alone must not suppress measurement if its capture is no longer readable.
func TestCollectNeedsRetainedBytes(t *testing.T) {
	key := Measurement{Delivery: "cli", Candidate: "commit", Recipe: "greet", Inputs: "manifest", Sample: "original"}
	claim := Claim{
		Authors: []string{"author"}, Reviewers: []string{"reviewer"},
		Measurement: key,
		ID:          "exit",
		Agreement:   "contract",
		Assertion:   "exit zero",
		Target:      "main",
	}
	obs := Observation{Measurement: key, Attempt: "first", Producer: "host", Artifact: "unavailable"}
	l := &captureLog{stored: Assessment{Claim: claim, Revision: 1, Observation: &obs}}
	err := Collect(t.Context(), l, claim, Attempt{}, func(context.Context, Measurement) (Observation, error) {
		t.Fatal("cannot silently replace a retained attempt")
		return Observation{}, nil
	})
	if !errors.Is(err, ErrMissing) {
		t.Fatalf("treated an inaccessible capture as collected: %v", err)
	}
}
