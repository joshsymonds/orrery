package store

import (
	"testing"
	"time"
)

// TestCommandMetricsGrantRunNewest checks that GrantRun returns the newest run recorded under a grant, newest by when it
// ended, whatever order the runs were recorded in, and that it returns false for a grant no run is recorded under.
func TestCommandMetricsGrantRunNewest(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := openSyncStore(t)
	record := func(grant string, endedMs int64) int64 {
		t.Helper()
		run := fullProcessRun(ProcessRunStepGate)
		run.Grant, run.Ended = grant, time.UnixMilli(endedMs)
		id, err := s.RecordProcessRun(ctx, run)
		if err != nil {
			t.Fatalf("RecordProcessRun of grant %s: %v", grant, err)
		}
		return id
	}
	record("grant-1", 1700000001000)
	newest := record("grant-1", 1700000009000)
	record("grant-1", 1700000002000)
	record("grant-2", 1700000020000)

	got, ok, err := s.GrantRun(ctx, "grant-1")
	if err != nil {
		t.Fatalf("GrantRun grant-1: %v", err)
	}
	if !ok {
		t.Fatalf("GrantRun grant-1 found no run, want run %d", newest)
	}
	if got.ID != newest || got.Grant != "grant-1" {
		t.Fatalf("GrantRun grant-1 = run %d of grant %q, want run %d of grant-1", got.ID, got.Grant, newest)
	}

	_, ok, err = s.GrantRun(ctx, "grant-unknown")
	if err != nil {
		t.Fatalf("GrantRun grant-unknown: %v", err)
	}
	if ok {
		t.Fatalf("GrantRun grant-unknown found a run, want none")
	}
}
