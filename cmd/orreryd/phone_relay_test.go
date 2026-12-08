package main

import (
	"log/slog"
	"testing"

	"github.com/joshsymonds/orrery/internal/route"
)

// The relays of this file route their notices to a phone: each builds its router with a phone sender. They are the
// relays of the tests that do not yet route through the alert inbox, and the inbox tests do not use them.

// newNoticeHostRelay returns the controller's relay for the notice host tests. Its router writes to sinks' desk and log
// and reads sinks' clock, its phone is phone, and its own pane's read times are kept. Every pane the tests add with
// observeRemote is a remote pane. The router is closed when the test ends.
func newNoticeHostRelay(t *testing.T, sinks *paneSinks, phone route.PhoneSink) *relay {
	t.Helper()
	hub := newRelay(route.Config{
		Host:       noticeHostController,
		Now:        sinks.Now,
		After:      sinks.After,
		StoreAfter: sinks.After,
		Desk:       sinks,
		Phone:      phone,
		Subscribed: sinks.Subscribed,
		Log:        sinks,
		Logger:     slog.New(slog.DiscardHandler),
	}, &relay{
		orrery: noticeHostController, reads: newReadTimes(), views: newDoneViews(),
		logger: slog.New(slog.DiscardHandler), now: sinks.Now,
	})
	t.Cleanup(hub.router.Close)
	return hub
}
