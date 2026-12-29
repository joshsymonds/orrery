package main

import (
	"log/slog"
	"testing"

	"github.com/joshsymonds/vada/internal/route"
)

// The relays of this file route their notices to the desk alone: each builds its router with no inbox, as a router
// without a store does. They are the relays of the tests that do not yet route through the alert inbox, and the inbox
// tests do not use them.

// newNoticeHostRelay returns the controller's relay for the notice host tests. Its router writes to sinks' desk and log
// and reads sinks' clock, and its own pane's read times are kept. Every pane the tests add with observeRemote is a
// remote pane. The router is closed when the test ends.
func newNoticeHostRelay(t *testing.T, sinks *paneSinks) *relay {
	t.Helper()
	hub := newRelay(route.Config{
		Host:       noticeHostController,
		Now:        sinks.Now,
		After:      sinks.After,
		StoreAfter: sinks.After,
		Desk:       sinks,
		Log:        sinks,
		Logger:     slog.New(slog.DiscardHandler),
	}, &relay{
		controllerName: noticeHostController, reads: newReadTimes(), views: newDoneViews(),
		logger: slog.New(slog.DiscardHandler), now: sinks.Now,
	})
	t.Cleanup(hub.router.Close)
	return hub
}
