package store

import (
	"errors"
	"sync"
	"testing"
)

// The fleet's records are shared by every Design and controller, so one of two
// writers that read the same version must lose, and no Design scan may see them.
func TestSchedulingRecordsCompareAndSwap(t *testing.T) {
	t.Parallel()
	s := openSyncStore(t)
	ctx := t.Context()
	version, data, err := s.SchedulingRecord(ctx, "fleet")
	if err != nil || version != 0 || data != nil {
		t.Fatalf("absent record = %q version %d, %v", data, version, err)
	}
	var wg sync.WaitGroup
	results := make(chan error, 2)
	for _, body := range []string{"one", "two"} {
		wg.Go(func() { results <- s.SaveSchedulingRecord(ctx, "fleet", 1, []byte(body)) })
	}
	wg.Wait()
	close(results)
	lost := 0
	for err := range results {
		if errors.Is(err, ErrSchedulingConflict) {
			lost++
		} else if err != nil {
			t.Fatal(err)
		}
	}
	if lost != 1 {
		t.Fatalf("%d writers lost the race for one version, want 1", lost)
	}
	if version, _, err = s.SchedulingRecord(ctx, "fleet"); err != nil || version != 1 {
		t.Fatalf("version %d, %v; want 1", version, err)
	}
	if err = s.SaveSchedulingRecord(ctx, "fleet", 2, []byte("three")); err != nil {
		t.Fatal(err)
	}
	if err = s.SaveSchedulingRecord(ctx, "fleet", 2, []byte("stale")); !errors.Is(err, ErrSchedulingConflict) {
		t.Fatalf("stale write: %v", err)
	}
	version, data, err = s.SchedulingRecord(ctx, "fleet")
	if err != nil || version != 2 || string(data) != "three" {
		t.Fatalf("record = %q version %d, %v", data, version, err)
	}
	if err = s.SaveSchedulingRecord(ctx, "fleet", 4, []byte("skipped")); !errors.Is(err, ErrSchedulingConflict) {
		t.Fatalf("skipped version: %v", err)
	}
	ids, err := s.OpenDeliveryIDs(ctx)
	if err != nil || len(ids) != 0 {
		t.Fatalf("Design scan lists %v, %v", ids, err)
	}
}
