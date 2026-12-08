package route_test

import (
	"path/filepath"
	"testing"

	"github.com/joshsymonds/orrery/internal/deskstream"
	"github.com/joshsymonds/orrery/internal/notice"
	"github.com/joshsymonds/orrery/internal/route"
)

func TestShutdownKeepingStoredRowWritesNoLine(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	f := newFake()
	inbox := &fakeInbox{}
	r := newInboxRouter(t, f, inbox, nil)
	s := openStore(t, filepath.Join(t.TempDir(), "orrery.db"))
	r.Attach(ctx, s)

	n := sourced(f.notice(testPane, stateWaiting, false))
	n.AlertID = testAlertID
	r.Notify(ctx, n)
	r.Wait()
	r.Close()

	// The stored row keeps the raised notice for the next start, so Close writes no shutdown line.
	f.check(t, []route.Line{lineOf(testPane, clockStart, stateWaiting, route.Inbox, "raised")},
		[]deskstream.Notice{deskPost(stateWaiting)}, nil)
	checkRaisedRow(t, s, testAlertID)
	inbox.checkRaised(t, raisedAlert{
		ID: testAlertID, Key: notice.Key{Pane: testPane}, State: stateWaiting, Title: testTitle, Body: testBody,
		Push: phonePush(testPane, stateWaiting),
	})
}

func TestRouterWithoutPagesStillRoutes(t *testing.T) {
	t.Parallel()
	f := newFake()
	inbox := &fakeInbox{}
	r := newInboxRouter(t, f, inbox, nil)

	r.Notify(t.Context(), f.notice(testPane, stateWaiting, false))
	r.Wait()
	f.check(t, []route.Line{lineOf(testPane, clockStart, stateWaiting, route.Inbox, "raised")},
		[]deskstream.Notice{deskPost(stateWaiting)}, nil)

	r.Seen(t.Context(), notice.Key{Pane: testPane}, clockStart)
	r.Wait()
	f.check(t, []route.Line{
		lineOf(testPane, clockStart, stateWaiting, route.Inbox, "raised"),
		lineOf(testPane, clockStart, stateWaiting, route.None, "seen"),
	}, []deskstream.Notice{deskPost(stateWaiting)}, nil)
	inbox.checkSeenKeys(t, seenCall{key: notice.Key{Pane: testPane}, seen: clockStart})
	f.checkActiveTimers(t, 0)
}
