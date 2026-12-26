package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"testing"

	"github.com/joshsymonds/orrery/internal/alertinbox"
	"github.com/joshsymonds/orrery/internal/clientinbox"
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

// failOnce is a client inbox queue whose first QueueOnce call fails, so a raise is cut short after its alert is recorded.
type failOnce struct {
	queueOf
	failed bool
}

// queueOf is the client inbox queue, embedded so that failOnce keeps its other methods.
type queueOf = clientinbox.Queue

func (q *failOnce) QueueOnce(ctx context.Context, device string, kind clientinbox.ItemKind, item string) error {
	if !q.failed {
		q.failed = true
		return errors.New("queue cut short")
	}
	if err := q.queueOf.QueueOnce(ctx, device, kind, item); err != nil {
		return fmt.Errorf("queue: %w", err)
	}
	return nil
}

// TestIncidentAlertReachesTheDeskWhenRaiseIsCutShort checks that a raise cut short after its alert is recorded still
// tells the open desks and each device when the controller's next pass raises the same alert.
func TestIncidentAlertReachesTheDeskWhenRaiseIsCutShort(t *testing.T) {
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
	flaky := &failOnce{queueOf: f.queue}
	inbox := alertinbox.New(alertinbox.Config{
		Host: inboxHost, Registry: f.registry, Queue: flaky, Users: f.users, Store: st, Relay: f.relay,
		Now: f.clock.Now, After: f.clock.After, Logger: slog.New(slog.DiscardHandler),
	})
	if err = inbox.Start(t.Context()); err != nil {
		t.Fatalf("start inbox: %v", err)
	}
	t.Cleanup(inbox.Close)
	desk := &deskNotices{}
	alerts := incidentAlerts{Inbox: inbox, store: st, desk: desk}
	stop := alertinbox.Alert{
		ID: "n-cut", Key: notice.Key{Alert: "release/list"}, State: "firing", Title: "Release stopped", Body: "why",
	}
	if err = alerts.Raise(t.Context(), stop, func() {}); err == nil {
		t.Fatal("first raise succeeded, want the queue failure")
	}
	if err = alerts.Raise(t.Context(), stop, func() {}); err != nil {
		t.Fatalf("retry: %v", err)
	}
	queued := 0
	for _, i := range f.queue.Items() {
		if i.Item.Item == stop.ID {
			queued++
		}
	}
	if queued == 0 {
		t.Error("no device was queued the stop after the retry")
	}
	if len(desk.got) != 1 || desk.got[0].Title != "Release stopped" {
		t.Errorf("desk notices = %v, want the stop once after the retry", desk.got)
	}
}
