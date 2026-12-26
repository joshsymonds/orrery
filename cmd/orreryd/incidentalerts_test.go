package main

import (
	"path/filepath"
	"testing"

	"github.com/joshsymonds/orrery/internal/alertinbox"
	"github.com/joshsymonds/orrery/internal/deskstream"
	"github.com/joshsymonds/orrery/internal/notice"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

// deskNotices records the notices a desk gets.
type deskNotices struct{ got []deskstream.Notice }

func (d *deskNotices) Post(n deskstream.Notice) { d.got = append(d.got, n) }

// TestIncidentAlertsReachTheDeskOnce checks that the alert of a Release incident is raised in the inbox and shown on the
// desks once, however often the controller raises it, and that one the owner heard of elsewhere is only recorded.
func TestIncidentAlertsReachTheDeskOnce(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "orrery.db")
	storetest.Seed(t, path)
	st, err := store.Open(t.Context(), path)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() {
		if closeErr := st.Close(); closeErr != nil {
			t.Errorf("close store: %v", closeErr)
		}
	})
	f := newInboxFixture(t, st)
	f.subscribe()
	desk := &deskNotices{}
	alerts := incidentAlerts{Inbox: f.inbox, store: st, desk: desk}
	stopped := alertinbox.Alert{
		ID: "n-stopped", Key: notice.Key{Alert: "release/list"}, State: "firing", Title: "Release stopped", Body: "why",
	}
	elsewhere := alertinbox.Alert{
		ID: "n-elsewhere", Key: notice.Key{Alert: "release/notes"}, State: "firing", Quiet: true, Told: true,
	}
	for range 2 {
		for _, a := range []alertinbox.Alert{stopped, elsewhere} {
			if err = alerts.Raise(t.Context(), a, func() {}); err != nil {
				t.Fatalf("raise %s: %v", a.ID, err)
			}
		}
	}
	f.wantPublishes("n-stopped")
	if len(desk.got) != 1 || desk.got[0].Title != "Release stopped" {
		t.Errorf("desk notices = %v, want the stop once", desk.got)
	}
	if open := f.openAlerts(); len(open) != 2 {
		t.Errorf("open alerts = %v, want both", open)
	}
	if taken, resolveErr := alerts.Resolve(t.Context(), "n-stopped"); resolveErr != nil || !taken {
		t.Fatalf("resolve = %v, %v", taken, resolveErr)
	}
	if open := f.openAlerts(); len(open) != 1 || open[0].ID != "n-elsewhere" {
		t.Errorf("open alerts = %v, want n-elsewhere alone", open)
	}
}
