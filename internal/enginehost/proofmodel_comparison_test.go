package enginehost

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/evidence"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

func identifiedComparisons(w *witnessSteps) (ProofModel, *v1.ProofRecord_Consumer, []evidence.Item) {
	m, r, item := claimFixture(&assessProbe{})
	m.Reader, m.Steps = w, w
	r.Slot = nil
	return m, r, []evidence.Item{{Conclusion: "kept"}, item}
}

func settledIdentities() string { return strings.Replace(pairIdentities, `"which control?"`, "", 1) }

func comparisonKey(attempts ...string) ComparisonKey {
	return ComparisonKey{Assignment: "assignment", Attempts: attempts}
}

func TestComparisonRetryAfterUnsuccessfulAnswer(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, answer, cause string
		fail                bool
	}{
		{name: "uncertain", answer: pairIdentities, cause: "which control?"},
		{name: "incomplete", answer: `{"status":"done","identities":[]}`, cause: "incomplete witness identities"},
		{
			name: "repeated", answer: strings.Replace(settledIdentities(), `"index":2`, `"index":1`, 1),
			cause: "repeated witness index",
		},
		{name: "unreadable", answer: "{", cause: "unusable verifier response"},
		{name: "failed", answer: pairIdentities, cause: "no process", fail: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w := &witnessSteps{rows: map[string]store.StepRow{}, answer: tc.answer, fail: tc.fail}
			m, r, items := identifiedComparisons(w)
			// The attempt that failed reports the same step to every caller.
			first := comparisonKey("release/1")
			for _, identify := range []func(
				context.Context, ComparisonKey, *v1.ProofRecord_Consumer, []evidence.Item, string,
			) ([]proof.RecipeClaim, error){m.IdentifyComparisons, m.IdentifyComparisons, m.ReadComparisons} {
				got, err := identify(t.Context(), first, r, items, "whole")
				if got != nil || err == nil || !strings.Contains(err.Error(), tc.cause) || w.starts != 1 {
					t.Fatalf("attempt 1: %v after %d starts: %v", got, w.starts, err)
				}
				for id := range w.rows {
					if !strings.Contains(err.Error(), id) {
						t.Fatalf("recovery cannot find step %s: %v", id, err)
					}
				}
			}

			w.answer, w.fail = settledIdentities(), false
			second := comparisonKey("release/1", "release/2")
			if _, err := m.ReadComparisons(t.Context(), second, r, items, "whole"); !errors.Is(
				err, proof.ErrMissingProgress) || w.starts != 1 {
				t.Fatalf("a read must not commission the retry, %d starts: %v", w.starts, err)
			}
			third := comparisonKey("release/1", "release/2", "release/3")
			for _, key := range []ComparisonKey{second, second, third} {
				got, err := m.IdentifyComparisons(t.Context(), key, r, items, "whole")
				if err != nil || len(got) != 2 {
					t.Fatalf("attempts %v: %v %v", key.Attempts, got, err)
				}
			}
			if got, err := m.ReadComparisons(t.Context(), third, r, items, "whole"); err != nil || len(got) != 2 {
				t.Fatalf("a later attempt lost the settled answer: %v", err)
			}
			if w.starts != 2 {
				t.Fatalf("want one failed and one settled answer, got %d starts", w.starts)
			}
		})
	}
}

func TestComparisonInterruption(t *testing.T) {
	t.Parallel()
	w := &witnessSteps{rows: map[string]store.StepRow{}, answer: settledIdentities()}
	m, r, items := identifiedComparisons(w)
	first := comparisonKey("release/1")
	if _, err := m.IdentifyComparisons(t.Context(), first, r, items, "whole"); err != nil {
		t.Fatal(err)
	}
	end := func(value string) {
		for id, row := range w.rows {
			row.End = value
			w.rows[id] = row
		}
	}

	// A new attempt observes the verifier an earlier one left running.
	end("")
	w.finish = stepLoopEndDone
	second := comparisonKey("release/1", "release/2")
	got, err := m.IdentifyComparisons(t.Context(), second, r, items, "whole")
	if err != nil || len(got) != 2 || w.starts != 1 {
		t.Fatalf("running answer: %v after %d starts: %v", got, w.starts, err)
	}

	// An interruption holds no decision. The same attempt resumes it.
	end(stepRestartedEnd)
	if _, err = m.ReadComparisons(t.Context(), first, r, items, "whole"); !errors.Is(err, proof.ErrMissingProgress) ||
		w.starts != 1 {
		t.Fatalf("a read must not resume the question, %d starts: %v", w.starts, err)
	}
	for range 2 {
		if _, err = m.IdentifyComparisons(t.Context(), first, r, items, "whole"); err != nil || w.starts != 2 {
			t.Fatalf("interrupted attempt made %d starts: %v", w.starts, err)
		}
	}
}

type unreadableSteps struct{ *witnessSteps }

func (unreadableSteps) Step(context.Context, string) (store.StepRow, error) {
	return store.StepRow{}, errors.New("database unavailable")
}

// An earlier answer that cannot be read may be settled, so the current attempt
// must not ask again.
func TestComparisonUnreadableHistory(t *testing.T) {
	t.Parallel()
	w := &witnessSteps{rows: map[string]store.StepRow{}, answer: settledIdentities()}
	m, r, items := identifiedComparisons(w)
	for _, key := range []ComparisonKey{comparisonKey(), comparisonKey("release/1", " ")} {
		if _, err := m.IdentifyComparisons(t.Context(), key, r, items, "whole"); !errors.Is(err, proof.ErrInvalid) {
			t.Errorf("accepted attempts %q: %v", key.Attempts, err)
		}
	}
	m.Reader, w.starts = unreadableSteps{w}, 0
	_, err := m.IdentifyComparisons(t.Context(), comparisonKey("release/1", "release/2"), r, items, "whole")
	if err == nil || !strings.Contains(err.Error(), "database unavailable") || w.starts != 0 {
		t.Fatalf("asked past an unreadable answer, %d starts: %v", w.starts, err)
	}
}
