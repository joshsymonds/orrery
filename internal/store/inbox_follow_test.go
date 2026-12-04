package store

import (
	"context"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// followCursor is a cursor item of a host's inbox, as the store reads it back: its follow, its Work and whether a Take has
// sent it.
type followCursor struct {
	follow string
	work   string
	taken  bool
}

// cursorItemsOf returns the unsettled cursor items of host, in id order, as followCursor values and their ids.
func cursorItemsOf(t *testing.T, s *Store, host string) ([]followCursor, []int64) {
	t.Helper()
	items, err := s.UnsettledWork(t.Context(), host)
	if err != nil {
		t.Fatalf("UnsettledWork: %v", err)
	}
	var cursors []followCursor
	var ids []int64
	for _, item := range items {
		if item.Kind != fleetv1.WorkKind_WORK_KIND_CURSOR {
			continue
		}
		cursors = append(cursors, followCursor{
			follow: item.Follow, work: string(item.Work), taken: !item.Taken.IsZero(),
		})
		ids = append(ids, item.ID)
	}
	return cursors, ids
}

// TestSessionOutputPushedStoreCursorReplaced checks that PutCursor keeps one cursor item for each follow that no Take has
// sent. A cursor put while the follow's item is untaken replaces that item's Work in place, under the same id. A cursor put
// after a Take has sent the item queues a new one, and the sent item keeps its Work. Another follow's cursor is an item of
// its own, and each cursor reads back the follow it belongs to.
func TestSessionOutputPushedStoreCursorReplaced(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openWriterAt(t, filepath.Join(t.TempDir(), "orrery.db"))
	queued := time.Unix(1700005000, 0)
	const host = "b"

	if err := s.PutCursor(ctx, host, "7", []byte("cursor-1"), queued); err != nil {
		t.Fatalf("PutCursor first: %v", err)
	}
	cursors, ids := cursorItemsOf(t, s, host)
	if want := []followCursor{{follow: "7", work: "cursor-1"}}; !reflect.DeepEqual(cursors, want) {
		t.Fatalf("cursors after the first put = %+v, want %+v", cursors, want)
	}

	if err := s.PutCursor(ctx, host, "7", []byte("cursor-2"), queued.Add(time.Second)); err != nil {
		t.Fatalf("PutCursor replacing: %v", err)
	}
	cursors, replacedIDs := cursorItemsOf(t, s, host)
	if want := []followCursor{{follow: "7", work: "cursor-2"}}; !reflect.DeepEqual(cursors, want) {
		t.Fatalf("cursors after the newer put = %+v, want %+v", cursors, want)
	}
	if !reflect.DeepEqual(replacedIDs, ids) {
		t.Fatalf("cursor ids after the newer put = %v, want %v replaced in place", replacedIDs, ids)
	}

	if err := s.PutCursor(ctx, host, "8", []byte("other-1"), queued); err != nil {
		t.Fatalf("PutCursor of another follow: %v", err)
	}
	if err := s.MarkTaken(ctx, host, ids[0], queued); err != nil {
		t.Fatalf("MarkTaken: %v", err)
	}
	if err := s.PutCursor(ctx, host, "7", []byte("cursor-3"), queued.Add(2*time.Second)); err != nil {
		t.Fatalf("PutCursor after a Take: %v", err)
	}
	cursors, _ = cursorItemsOf(t, s, host)
	want := []followCursor{
		{follow: "7", work: "cursor-2", taken: true},
		{follow: "8", work: "other-1"},
		{follow: "7", work: "cursor-3"},
	}
	if !reflect.DeepEqual(cursors, want) {
		t.Fatalf("cursors after a Take = %+v, want %+v: the sent cursor kept, and a new one queued", cursors, want)
	}
}
