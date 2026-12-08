package main

import (
	"context"
	"log/slog"
	"slices"
	"sync"
	"testing"

	"github.com/joshsymonds/orrery/internal/alertinbox"
	"github.com/joshsymonds/orrery/internal/deskstream"
	"github.com/joshsymonds/orrery/internal/notice"
	"github.com/joshsymonds/orrery/internal/push"
	"github.com/joshsymonds/orrery/internal/route"
)

// Synthetic values only. The session is invented, and the clock is fixed.
const (
	attachHost    = "synthetic-host"
	attachSession = "synthetic-session"
	// attachNow is the fake clock's time, in unix seconds, which a seen mark of the session's notice is given.
	attachNow = int64(1_700_000_600)
	// phaseSending is the phase of a row whose push was handed to the phone, spelled as the router writes it.
	phaseSending = "sending"
)

// recordSender is the fake sender a real Notices posts through. It records each push and clear it is given.
type recordSender struct {
	mu     sync.Mutex
	pushes []push.Notification
	clears []push.Clear
}

// Publish records the push.
func (s *recordSender) Publish(_ context.Context, note push.Notification) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pushes = append(s.pushes, note)
	return nil
}

// PublishClear records the clear.
func (s *recordSender) PublishClear(_ context.Context, c push.Clear) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.clears = append(s.clears, c)
	return nil
}

// recordInbox is the fake Inbox the no-store test gives its router. It records each alert raised and each key seen.
type recordInbox struct {
	mu     sync.Mutex
	alerts []alertinbox.Alert
	seen   []notice.Key
}

// Raise records a. It does not settle a: with no store there is no row for the notice to delete.
func (i *recordInbox) Raise(_ context.Context, a alertinbox.Alert, _ func()) error {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.alerts = append(i.alerts, a)
	return nil
}

// SeenKey records key.
func (i *recordInbox) SeenKey(_ context.Context, key notice.Key, _ int64) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.seen = append(i.seen, key)
}

// TestRouterWithoutStoreRaisesToInbox checks that a router with no store attached raises its notice in the inbox it is
// given, once, and that a seen mark of the notice's key reaches the inbox and ends the notice. With no store the router
// keeps no rows, so the lines and the desk post are all it writes.
func TestRouterWithoutStoreRaisesToInbox(t *testing.T) {
	ctx := t.Context()
	sinks := newPaneSinks(attachNow, false)
	inbox := &recordInbox{}
	hub := newRelay(route.Config{
		Host:       attachHost,
		Now:        sinks.Now,
		After:      sinks.After,
		StoreAfter: sinks.After,
		Desk:       sinks,
		Log:        sinks,
		Logger:     slog.New(slog.DiscardHandler),
		Inbox:      inbox,
	}, &relay{})
	t.Cleanup(hub.router.Close)
	key := notice.Key{Session: attachSession}
	desk := deskstream.Notice{State: "done", Title: "synthetic title", Body: "synthetic summary"}

	hub.router.Notify(ctx, route.Notice{
		Key:   key,
		State: "done",
		Desk: func(context.Context) (deskstream.Notice, error) {
			return desk, nil
		},
		Push: func(context.Context) (push.Notification, error) {
			return push.Notification{State: "done", Summary: "synthetic summary"}, nil
		},
	})
	hub.router.Wait()
	hub.router.Seen(ctx, key, attachNow)
	hub.router.Wait()

	inbox.mu.Lock()
	alerts, seen := slices.Clone(inbox.alerts), slices.Clone(inbox.seen)
	inbox.mu.Unlock()
	if len(alerts) != 1 || alerts[0].Key != key || alerts[0].ID == "" {
		t.Errorf("alerts raised = %+v, want one alert under %+v", alerts, key)
	}
	if !slices.Equal(seen, []notice.Key{key}) {
		t.Errorf("seen keys = %+v, want [%+v]", seen, key)
	}
	sinks.check(t,
		[]route.Line{
			{
				Time:    attachNow,
				Host:    attachHost,
				Session: attachSession,
				State:   "done",
				Route:   route.Inbox,
				Reason:  "raised",
			},
			{
				Time:    attachNow,
				Host:    attachHost,
				Session: attachSession,
				State:   "done",
				Route:   route.None,
				Reason:  "seen",
			},
		},
		[]deskstream.Notice{desk},
		nil,
	)
}
