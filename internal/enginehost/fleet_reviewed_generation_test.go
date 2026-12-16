package enginehost

import (
	"math"
	"testing"

	"github.com/joshsymonds/orrery/internal/proof"
)

// TestReviewedGenerationNamesOnlyPositiveWork pins the conversion from a stored work generation. A stored generation is signed,
// so a negative value must never wrap to a large unsigned selector generation, and zero names no live work.
func TestReviewedGenerationNamesOnlyPositiveWork(t *testing.T) {
	cases := []struct {
		name   string
		stored int64
		want   uint64
		ok     bool
	}{
		{name: "negative-one", stored: -1, want: 0, ok: false},
		{name: "min-int64", stored: math.MinInt64, want: 0, ok: false},
		{name: "zero", stored: 0, want: 0, ok: false},
		{name: "first-generation", stored: 1, want: 1, ok: true},
		{name: "max-int64", stored: math.MaxInt64, want: math.MaxInt64, ok: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := reviewedGeneration(tc.stored)
			if got != tc.want || ok != tc.ok {
				t.Fatalf("reviewedGeneration(%d) = %d, %t; want %d, %t", tc.stored, got, ok, tc.want, tc.ok)
			}
		})
	}
}

// TestReviewedWorkNamedRefusesNonPositiveGeneration checks the match the checkpoint and reservation scans share. A negative
// stored generation must not name the MaxUint64 selector, and a zero stored generation must not name a zero selector.
func TestReviewedWorkNamedRefusesNonPositiveGeneration(t *testing.T) {
	var work proof.RunWork
	work.WorkID = "work-1"

	work.Generation = -1
	if reviewedWorkNamed(work, ReviewedIdentity{Work: "work-1", Generation: math.MaxUint64}) {
		t.Fatal("stored generation -1 named the MaxUint64 selector")
	}
	work.Generation = 0
	if reviewedWorkNamed(work, ReviewedIdentity{Work: "work-1", Generation: 0}) {
		t.Fatal("stored generation 0 named a zero selector")
	}
	work.Generation = math.MaxInt64
	if !reviewedWorkNamed(work, ReviewedIdentity{Work: "work-1", Generation: math.MaxInt64}) {
		t.Fatal("stored generation MaxInt64 did not name its own selector")
	}
	work.Generation = 1
	if !reviewedWorkNamed(work, ReviewedIdentity{Work: "work-1", Generation: 1}) {
		t.Fatal("stored generation 1 did not name its own selector")
	}
}

// TestReviewedGenerationRefusesNonPositiveLiveWork drives the production reservation and selection paths with a stored
// generation that is not positive. Neither may produce an approved selector for it.
func TestReviewedGenerationRefusesNonPositiveLiveWork(t *testing.T) {
	t.Run("reopen-negative-generation-denied", func(t *testing.T) {
		x := newReopenFixture(t)
		want := x.reserved(t)
		want.Identity.Generation = math.MaxUint64
		x.f.mu.Lock()
		x.f.works[0].Generation = -1
		x.f.works[0].Fence.Generation = -1
		x.f.mu.Unlock()
		if sel, err := x.producer.Reopen(t.Context(), want); err == nil {
			t.Fatalf("negative stored generation approved selector %+v", sel.Selector.Identity)
		}
	})
	t.Run("selection-negative-generation-refused", func(t *testing.T) {
		x := newReopenFixture(t)
		check := x.prepared(t)
		check.work.Generation = -1
		if sel, err := x.producer.selection(t.Context(), check); err == nil {
			t.Fatalf("negative live generation selected %+v", sel.Identity)
		}
	})
	t.Run("selection-first-generation-selects", func(t *testing.T) {
		x := newReopenFixture(t)
		sel, err := x.producer.selection(t.Context(), x.prepared(t))
		if err != nil {
			t.Fatalf("positive live generation: %v", err)
		}
		if sel.Identity.Generation != 1 {
			t.Fatalf("selected generation %d, want 1", sel.Identity.Generation)
		}
	})
}
