package alertinbox_test

import (
	"testing"

	"github.com/joshsymonds/orrery/internal/notice"
	"github.com/joshsymonds/orrery/internal/store"
)

// A crash after a new alert was recorded, and before the open alert it supersedes was cleared, leaves the older alert
// open. A repeated raise of the new alert finishes the clear.
func TestRepeatedRaiseClearsWhatACrashLeftOpen(t *testing.T) {
	t.Parallel()
	h := newHarness(t, webDevice, phoneDevice)
	key := notice.Key{Alert: "disk-full"}
	older := alertOf("n-older", key)
	h.raise(older)

	newer := alertOf("n-newer", key)
	recorded, err := h.store.RecordAlert(h.ctx, store.AlertRow{
		ID: newer.ID, Key: store.NoticeHistoryKey(newer.Key), State: newer.State, Title: newer.Title,
		Body: newer.Body, Quiet: newer.Quiet, Time: h.now(),
	})
	if err != nil || !recorded {
		t.Fatalf("record the crashed alert: recorded %v, %v", recorded, err)
	}

	h.raise(newer)

	if got := h.alertRow(older.ID); got.Cleared == 0 || got.ClearedReason != "superseded" {
		t.Errorf("older alert cleared at %d for %q, want cleared for superseded", got.Cleared, got.ClearedReason)
	}
}
