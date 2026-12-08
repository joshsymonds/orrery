package main

import (
	"context"
	"maps"
	"path/filepath"
	"testing"

	"github.com/joshsymonds/orrery/internal/deskstream"
	"github.com/joshsymonds/orrery/internal/notice"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/push"
	"github.com/joshsymonds/orrery/internal/route"
	"github.com/joshsymonds/orrery/internal/store"
)

const (
	viewStart   = int64(1_700_000_000)
	viewSession = "synthetic-view-session"
	viewEpic    = "synthetic-view-epic"
	viewPane    = "%synthetic-view"
	viewOther   = "synthetic-view-other"
)

// viewNotice builds a waiting notice for key, whose desk and push builds succeed. It has no watching check.
func viewNotice(key notice.Key) route.Notice {
	return route.Notice{
		Key:   key,
		State: "waiting",
		Desk: func(context.Context) (deskstream.Notice, error) {
			return viewDeskPost(), nil
		},
		Push: func(context.Context) (push.Notification, error) {
			return push.Notification{
				Pane:    key.Pane,
				Session: key.Session,
				Epic:    key.Epic,
				Summary: "synthetic summary",
				State:   protocol.State("waiting"),
			}, nil
		},
	}
}

// viewDeskPost is the desk notice viewNotice builds.
func viewDeskPost() deskstream.Notice {
	return deskstream.Notice{State: "waiting", Title: "synthetic title", Body: "synthetic body"}
}

// viewLine is the log line of the waiting notice at key, written at at, which routed as routed gives for reason. It names
// the fixture's host, as the router writes it.
func viewLine(key notice.Key, at int64, routed, reason string) route.Line {
	return route.Line{
		Time:    at,
		Host:    inboxHost,
		Pane:    key.Pane,
		Session: key.Session,
		Epic:    key.Epic,
		State:   "waiting",
		Route:   routed,
		Reason:  reason,
	}
}

// wantPages fails the test unless the pages show exactly the notices at keys. The inbox shows each alert it raises on
// pages until the alert is cleared.
func wantPages(t *testing.T, f *inboxFixture, keys ...notice.Key) {
	t.Helper()
	shown, _, stop := f.pages.Watch()
	defer stop()
	got := map[notice.Key]bool{}
	for _, n := range shown {
		got[n.Key] = true
	}
	want := map[notice.Key]bool{}
	for _, key := range keys {
		want[key] = true
	}
	if !maps.Equal(got, want) {
		t.Errorf("shown on pages = %v, want %v", got, want)
	}
}

// wantHeld fails the test unless the notice at key is held: no alert of it is open, no page shows it, and the inbox
// publishes none.
func wantHeld(t *testing.T, f *inboxFixture, key notice.Key) {
	t.Helper()
	if got := f.openAlertIDs(store.NoticeHistoryKey(key)); len(got) != 0 {
		t.Errorf("open alerts of %+v = %v, want none while the notice is held", key, got)
	}
	wantPages(t, f)
	f.wantPublishes()
}

// TestViewingHoldsSessionAndEpicNoticesOnEverySurface wires the viewing tracker into the router orreryd builds, on one
// synthetic clock. While the reports name the notice's key and are under 30 s old, the notice shows on no surface: no
// desk post, no alert and no push. Once the reports stop, the notice is raised at the first recheck that finds its
// newest report 30 s old.
func TestViewingHoldsSessionAndEpicNoticesOnEverySurface(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		key  notice.Key
		view protocol.ViewKey
	}{
		{"session", notice.Key{Session: viewSession}, protocol.ViewKey{Session: viewSession}},
		{"epic", notice.Key{Epic: viewEpic}, protocol.ViewKey{Epic: viewEpic}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newInboxFixtureAt(t, openPaneStore(t, filepath.Join(t.TempDir(), "orrery.db")), viewStart)
			f.subscribe()
			r := f.router(f.clock, nil)
			held := viewLine(tc.key, viewStart, route.None, reasonWatching)

			f.viewing.noteFrom(inboxHost, f.clock.Now().Unix(), tc.view)
			r.Notify(t.Context(), viewNotice(tc.key))
			r.Wait()
			f.clock.check(t, []route.Line{held}, nil, nil)
			wantHeld(t, f, tc.key)

			// The reports continue for 25 s, one before each recheck, so the notice stays held at each recheck.
			for range 5 {
				f.viewing.noteFrom(inboxHost, f.clock.Now().Unix(), tc.view)
				f.clock.fire(t, route.WatchRecheck)
				r.Wait()
			}
			f.clock.check(t, []route.Line{held}, nil, nil)
			wantHeld(t, f, tc.key)

			// The reports stop. The last one is at +20 s, so the notice is held through +45 s and is raised at +50 s.
			for range 4 {
				f.clock.fire(t, route.WatchRecheck)
				r.Wait()
			}
			f.clock.check(t, []route.Line{held}, nil, nil)
			wantHeld(t, f, tc.key)

			f.clock.fire(t, route.WatchRecheck)
			r.Wait()
			f.clock.check(t,
				[]route.Line{held, viewLine(tc.key, viewStart+50, route.Inbox, reasonRaised)},
				[]deskstream.Notice{viewDeskPost()},
				nil,
			)
			ids := f.openAlertIDs(store.NoticeHistoryKey(tc.key))
			if len(ids) != 1 {
				t.Fatalf("open alerts of %+v = %v, want one once the notice is raised", tc.key, ids)
			}
			wantPages(t, f, tc.key)
			f.wantQueuedOnce(ids[0])
			f.wantPublishes(ids[0])
		})
	}
}

// TestViewingReportForAnotherKeyDoesNotHold checks that a viewing report naming another key, or no key, leaves a
// notice unheld: it is raised at once, as it is with no viewing report.
func TestViewingReportForAnotherKeyDoesNotHold(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		key  notice.Key
		view protocol.ViewKey
	}{
		{"session notice, report names another session", notice.Key{Session: viewSession},
			protocol.ViewKey{Session: viewOther}},
		{"epic notice, report names a pane", notice.Key{Epic: viewEpic}, protocol.ViewKey{Pane: viewPane}},
		{"session notice, report names no key", notice.Key{Session: viewSession}, protocol.ViewKey{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newInboxFixtureAt(t, openPaneStore(t, filepath.Join(t.TempDir(), "orrery.db")), viewStart)
			f.subscribe()
			r := f.router(f.clock, nil)

			f.viewing.noteFrom(inboxHost, f.clock.Now().Unix(), tc.view)
			r.Notify(t.Context(), viewNotice(tc.key))
			r.Wait()
			f.clock.check(t, []route.Line{viewLine(tc.key, viewStart, route.Inbox, reasonRaised)},
				[]deskstream.Notice{viewDeskPost()}, nil)
			ids := f.openAlertIDs(store.NoticeHistoryKey(tc.key))
			if len(ids) != 1 {
				t.Fatalf("open alerts of %+v = %v, want one", tc.key, ids)
			}
			wantPages(t, f, tc.key)
			f.wantQueuedOnce(ids[0])
			f.wantPublishes(ids[0])
			if got := f.clock.activeTimers(route.WatchRecheck); got != 0 {
				t.Errorf("active recheck timers = %d, want none", got)
			}
		})
	}
}

// TestViewingReportNamingAnotherKeyRoutesAtNextRecheck holds a session notice on its viewing report, then has the page
// name an epic instead. The notice is raised at the next recheck, as it is once the page stops viewing it.
func TestViewingReportNamingAnotherKeyRoutesAtNextRecheck(t *testing.T) {
	t.Parallel()
	f := newInboxFixtureAt(t, openPaneStore(t, filepath.Join(t.TempDir(), "orrery.db")), viewStart)
	f.subscribe()
	r := f.router(f.clock, nil)
	key := notice.Key{Session: viewSession}

	f.viewing.noteFrom(inboxHost, f.clock.Now().Unix(), protocol.ViewKey{Session: viewSession})
	r.Notify(t.Context(), viewNotice(key))
	r.Wait()
	f.clock.check(t, []route.Line{viewLine(key, viewStart, route.None, reasonWatching)}, nil, nil)
	wantHeld(t, f, key)

	f.viewing.noteFrom(inboxHost, f.clock.Now().Unix(), protocol.ViewKey{Epic: viewEpic})
	f.clock.fire(t, route.WatchRecheck)
	r.Wait()
	f.clock.check(t,
		[]route.Line{
			viewLine(key, viewStart, route.None, reasonWatching),
			viewLine(key, viewStart+5, route.Inbox, reasonRaised),
		},
		[]deskstream.Notice{viewDeskPost()},
		nil,
	)
	ids := f.openAlertIDs(store.NoticeHistoryKey(key))
	if len(ids) != 1 {
		t.Fatalf("open alerts of the session = %v, want one", ids)
	}
	wantPages(t, f, key)
	f.wantQueuedOnce(ids[0])
	f.wantPublishes(ids[0])
}
