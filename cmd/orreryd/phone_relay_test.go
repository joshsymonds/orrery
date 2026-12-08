package main

import (
	"log/slog"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/donejudge"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/route"
	"github.com/joshsymonds/orrery/internal/store"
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

// startProcess starts one orreryd process's relay over sinks and s, with home as its judge's home and caller as its
// judge's caller, and viewed as the clock its viewing checks read (nil reads time.Now). The controller's node's snapshots
// are panes, which each stored notice is checked against when it is restored, and the controller's files are the local
// ones. Its router arms its waits and its store-call bounds on sinks' clock, and is attached to s; the caller decides
// whether it is closed. before, when not nil, is called with the new relay before its router is attached to s, so a
// test can set state the restore reads, such as a pane read the process already knows.
func startProcess(
	t *testing.T, sinks *paneSinks, s *store.Store, home string, caller *paneJudgeCaller, viewed func() time.Time,
	panes remotePanes, before func(*relay),
) *relay {
	t.Helper()
	hub := newRelay(route.Config{
		Host:       paneHost,
		Now:        sinks.Now,
		After:      sinks.After,
		StoreAfter: sinks.After,
		Desk:       sinks,
		Phone:      sinks,
		Subscribed: sinks.Subscribed,
		Log:        sinks,
		Logger:     slog.New(slog.DiscardHandler),
	}, &relay{
		orrery: paneHost,
		home:   home,
		logger: slog.New(slog.DiscardHandler),
		judge:  donejudge.New(caller, nil),
		reads:  newReadTimes(),
		views:  newDoneViews(),
		now:    viewed,
		panes:  panes,
	})
	hub.hostFiles.set(hostexec.Map{paneHost: hostexec.NewLocal()})
	if before != nil {
		before(hub)
	}
	hub.router.Attach(t.Context(), s)
	return hub
}
