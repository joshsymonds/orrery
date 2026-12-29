package route_test

import (
	"testing"

	"github.com/joshsymonds/orrery/internal/notice"
	"github.com/joshsymonds/orrery/internal/store"
)

func TestSeenDuringEventCommit(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	f, inbox, rows := newFake(), &fakeInbox{}, newFlakyRows(t)
	r := newRestartRouter(t, f, inbox, nil)
	r.Attach(ctx, rows)
	n := sourced(f.notice("", stateDone, false))
	n.Key = notice.Key{Session: "example-session"}
	commit := func(row store.NoticeRow) error {
		if err := rows.PutNotice(ctx, row); err != nil {
			return err
		}
		// The transition is visible before the committing caller returns.
		r.Seen(ctx, n.Key, row.Time)
		return nil
	}
	if err := r.CommitEvent(ctx, n, commit); err != nil {
		t.Fatal(err)
	}
	r.Wait()
	inbox.checkRaised(t)
	checkRows(t, rows)
	if len(f.posts) != 0 {
		t.Errorf("already seen event posted %v", f.posts)
	}

	// A later event in the same second has its own lifetime.
	if err := r.CommitEvent(ctx, n, func(row store.NoticeRow) error {
		r.Seen(ctx, n.Key, row.Time-1)
		return rows.PutNotice(ctx, row)
	}); err != nil {
		t.Fatal(err)
	}
	r.Wait()
	if len(inbox.alerts) != 1 || len(f.posts) != 1 {
		t.Errorf("later event got %d alerts and %d posts", len(inbox.alerts), len(f.posts))
	}
}

func TestSettledEventsLeaveNoPendingNotices(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	f, inbox, rows := newFake(), &fakeInbox{}, newFlakyRows(t)
	r := newRestartRouter(t, f, inbox, nil)
	r.Attach(ctx, rows)
	n := sourced(f.notice("", stateDone, false))
	n.Key = notice.Key{Session: "example-session"}
	for range 8 {
		if err := r.CommitEvent(ctx, n, func(row store.NoticeRow) error {
			return rows.PutNotice(ctx, row)
		}); err != nil {
			t.Fatal(err)
		}
		r.Wait()
		inbox.settle()
	}
	checkRows(t, rows)
	// The inbox now owns these alerts. Neither a session view nor shutdown
	// should find any pending entry to end and log.
	r.Seen(ctx, n.Key, clockStart)
	r.Close()
	if len(f.lines) != 8 || len(inbox.alerts) != 8 {
		t.Fatalf("got %d log entries for %d alerts, want only the eight raises", len(f.lines), len(inbox.alerts))
	}
	inbox.checkSeenKeys(t, seenCall{key: n.Key, seen: clockStart})
}
