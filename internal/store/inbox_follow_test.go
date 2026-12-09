package store

import (
	"context"
	"path/filepath"
	"reflect"
	"strconv"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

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

	if err := s.PutCursor(ctx, host, "7", []byte("cursor-1"), 0, queued); err != nil {
		t.Fatalf("PutCursor first: %v", err)
	}
	cursors, ids := cursorItemsOf(t, s, host)
	if want := []followCursor{{follow: "7", work: "cursor-1"}}; !reflect.DeepEqual(cursors, want) {
		t.Fatalf("cursors after the first put = %+v, want %+v", cursors, want)
	}

	if err := s.PutCursor(ctx, host, "7", []byte("cursor-2"), 0, queued.Add(time.Second)); err != nil {
		t.Fatalf("PutCursor replacing: %v", err)
	}
	cursors, replacedIDs := cursorItemsOf(t, s, host)
	if want := []followCursor{{follow: "7", work: "cursor-2"}}; !reflect.DeepEqual(cursors, want) {
		t.Fatalf("cursors after the newer put = %+v, want %+v", cursors, want)
	}
	if !reflect.DeepEqual(replacedIDs, ids) {
		t.Fatalf("cursor ids after the newer put = %v, want %v replaced in place", replacedIDs, ids)
	}

	if err := s.PutCursor(ctx, host, "8", []byte("other-1"), 0, queued); err != nil {
		t.Fatalf("PutCursor of another follow: %v", err)
	}
	if err := s.MarkTaken(ctx, host, ids[0], queued); err != nil {
		t.Fatalf("MarkTaken: %v", err)
	}
	if err := s.PutCursor(ctx, host, "7", []byte("cursor-3"), 0, queued.Add(2*time.Second)); err != nil {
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

// queueFollowAt queues the follow of session on host at replay_from from, and returns its item id in decimal.
func queueFollowAt(t *testing.T, s *Store, host, session string, from int64, now time.Time) string {
	t.Helper()
	body, err := proto.Marshal(&fleetv1.Work{Kind: &fleetv1.Work_Follow{Follow: &fleetv1.Follow{
		Session: session, ReplayFrom: from,
	}}})
	if err != nil {
		t.Fatalf("marshal follow: %v", err)
	}
	id, err := s.QueueWork(t.Context(), host, fleetv1.WorkKind_WORK_KIND_FOLLOW, WorkOwner{}, body, now)
	if err != nil {
		t.Fatalf("QueueWork follow: %v", err)
	}
	return strconv.FormatInt(id, 10)
}

// followFromOf returns the replay_from that the follow item id of host b stores.
func followFromOf(t *testing.T, s *Store, id string) int64 {
	t.Helper()
	const host = "b"
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		t.Fatalf("follow id %q: %v", id, err)
	}
	item, found, err := s.WorkItem(t.Context(), host, n)
	if err != nil || !found {
		t.Fatalf("WorkItem %s = found %t, %v", id, found, err)
	}
	work := &fleetv1.Work{}
	if err = proto.Unmarshal(item.Work, work); err != nil {
		t.Fatalf("decode follow %s: %v", id, err)
	}
	return work.GetFollow().GetReplayFrom()
}

// TestSessionOutputPushedStoreCursorRaisesFollow checks that a cursor raises its follow's stored replay_from to its own, so a Take
// that sends the follow again sends it where the controller stands: a higher cursor raises it, a lower one leaves it, and a follow
// that a Result has settled is left as it was. RaiseFollowReplayFrom raises it the same way.
func TestSessionOutputPushedStoreCursorRaisesFollow(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openWriterAt(t, filepath.Join(t.TempDir(), "orrery.db"))
	queued := time.Unix(1700005000, 0)
	const host = "b"
	follow := queueFollowAt(t, s, host, "s1", 0, queued)

	if err := s.PutCursor(ctx, host, follow, []byte("cursor-1"), 40, queued); err != nil {
		t.Fatalf("PutCursor at 40: %v", err)
	}
	if got := followFromOf(t, s, follow); got != 40 {
		t.Fatalf("follow replay_from after a cursor at 40 = %d, want 40", got)
	}
	if err := s.PutCursor(ctx, host, follow, []byte("cursor-2"), 10, queued); err != nil {
		t.Fatalf("PutCursor at 10: %v", err)
	}
	if got := followFromOf(t, s, follow); got != 40 {
		t.Fatalf("follow replay_from after a cursor at 10 = %d, want 40 kept", got)
	}
	if err := s.RaiseFollowReplayFrom(ctx, host, follow, 55); err != nil {
		t.Fatalf("RaiseFollowReplayFrom: %v", err)
	}
	if got := followFromOf(t, s, follow); got != 55 {
		t.Fatalf("follow replay_from after a raise to 55 = %d, want 55", got)
	}

	n, err := strconv.ParseInt(follow, 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.SettleWork(ctx, host, n, []byte("result"), queued); err != nil {
		t.Fatalf("SettleWork: %v", err)
	}
	if err = s.PutCursor(ctx, host, follow, []byte("cursor-3"), 90, queued); err != nil {
		t.Fatalf("PutCursor after the follow settled: %v", err)
	}
	if got := followFromOf(t, s, follow); got != 55 {
		t.Fatalf("settled follow replay_from = %d, want 55 kept", got)
	}
}
