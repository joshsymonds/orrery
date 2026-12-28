package delivery

import (
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/delivery/scheduling/fleet"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

// Policy tests need durable receipts but no repository, Design or command agent.
func newPolicyFixture(t *testing.T) *captureFixture {
	t.Helper()
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "private")
	storetest.Seed(t, path)
	option, writes := storetest.Counting()
	db, err := store.Open(t.Context(), path, option)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	c := New(db, nil, dir, "local", slog.New(slog.DiscardHandler), nil)
	return &captureFixture{checkFixture: &checkFixture{Controller: c, writes: writes}}
}

func TestSchedulerEmptyFleet(t *testing.T) {
	s := fleet.Snapshot{PlacementOff: true, Queue: []fleet.Queued{{}}}
	summary := schedulingSummary(s)
	for _, want := range []string{"No hosts enrolled", "Placement paused", "0 active", "1 waiting"} {
		if !strings.Contains(summary, want) {
			t.Errorf("%q missing from %q", want, summary)
		}
	}
}

func TestRosterReservedDrain(t *testing.T) {
	st := fleet.HostStatus{Draining: true}
	st.Owner.ReservedUntil = time.Now().Add(time.Hour)
	for _, want := range []string{"draining", "drained"} {
		if got := hostState(st); !strings.Contains(got, want) {
			t.Errorf("want %s, got %s", want, got)
		}
		st.Drained = true
	}
}

func TestSchedulerRecoveredPause(t *testing.T) {
	t.Parallel()
	for _, reader := range []string{"status", "chat", "fleet"} {
		t.Run(reader, func(t *testing.T) {
			f := newPolicyFixture(t)
			ctx := t.Context()
			off := false
			if err := f.writeOwner(ctx, func(r *roster) error {
				r.Pending = &fleetChange{ID: "pause", Placement: &off}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			c := f.restarted()
			var notified bool
			c.ThreadChanges = func(_ int64, ids []string) { notified = len(ids) == 1 && ids[0] == schedulerID() }
			switch reader {
			case "status":
				summary, _, err := c.schedulerStatus(ctx)
				if err != nil || !strings.Contains(summary, "Placement paused") {
					t.Error(summary, err)
				}
			case "chat":
				reply, err := c.schedulerTurn(ctx, "read", "What is running?", "")
				if err != nil || !strings.Contains(reply, "Placement paused") {
					t.Error(reply, err)
				}
			case "fleet":
				view, err := c.fleetView(ctx)
				if err != nil || view.Enabled.GetPlacement() {
					t.Fatal(view, err)
				}
			}
			if !notified || !schedulerSnapshot(t, c).PlacementOff {
				t.Error("pause was not recovered and published")
			}
		})
	}
}
