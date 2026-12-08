package route_test

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"slices"
	"sync"
	"testing"

	"github.com/joshsymonds/orrery/internal/alertinbox"
	"github.com/joshsymonds/orrery/internal/deskstream"
	"github.com/joshsymonds/orrery/internal/notice"
	"github.com/joshsymonds/orrery/internal/push"
	"github.com/joshsymonds/orrery/internal/route"
	"github.com/joshsymonds/orrery/internal/store"
)

// testAlertID is the alert id the inbox tests give a notice, which the Inbox must be raised under as given.
const testAlertID = "n-synthetic"

// rowRaised is the phase a row records once its alert is raised.
const rowRaised = "raised"

// errDesk is the failure of a desk notice that does not build.
var errDesk = errors.New("synthetic desk failure")

// fakeInbox is the InboxSink of the inbox tests. It records each alert raised and each key seen. The settled callbacks
// of the raises are held until a test runs them with settle, as the Inbox settles an alert once it has recorded it.
type fakeInbox struct {
	mu      sync.Mutex
	alerts  []alertinbox.Alert
	settles []func()
	seens   []seenCall
}

// Raise records a and holds settled until settle runs it.
func (i *fakeInbox) Raise(_ context.Context, a alertinbox.Alert, settled func()) error {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.alerts = append(i.alerts, a)
	i.settles = append(i.settles, settled)
	return nil
}

// SeenKey records that key was seen at seen.
func (i *fakeInbox) SeenKey(_ context.Context, key notice.Key, seen int64) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.seens = append(i.seens, seenCall{key: key, seen: seen})
}

// settle runs the settled callbacks held so far, outside the lock, as the Inbox does once it has recorded each alert.
func (i *fakeInbox) settle() {
	i.mu.Lock()
	settles := i.settles
	i.settles = nil
	i.mu.Unlock()
	for _, settled := range settles {
		settled()
	}
}

// raisedAlert is an alert as the inbox tests check it: its fields, and the push its Push built.
type raisedAlert struct {
	ID       string
	Key      notice.Key
	State    string
	Title    string
	Body     string
	Block    string
	BlockRef string
	Message  int64
	Quiet    bool
	Push     push.Notification
}

// checkRaised asserts that the alerts raised are want, in order. Each alert's Push is built to compare its push.
func (i *fakeInbox) checkRaised(t *testing.T, want ...raisedAlert) {
	t.Helper()
	i.mu.Lock()
	alerts := slices.Clone(i.alerts)
	i.mu.Unlock()
	got := make([]raisedAlert, 0, len(alerts))
	for _, a := range alerts {
		note, err := a.Push(t.Context())
		if err != nil {
			t.Errorf("push of alert %s build failed: %v", a.ID, err)
		}
		got = append(got, raisedAlert{
			ID: a.ID, Key: a.Key, State: a.State, Title: a.Title, Body: a.Body, Block: a.Block, BlockRef: a.BlockRef,
			Message: a.Message, Quiet: a.Quiet, Push: note,
		})
	}
	if !slices.EqualFunc(got, want, func(a, b raisedAlert) bool { return reflect.DeepEqual(a, b) }) {
		t.Errorf("alerts raised = %+v, want %+v", got, want)
	}
}

// checkSeenKeys asserts that the keys seen are want, in order.
func (i *fakeInbox) checkSeenKeys(t *testing.T, want ...seenCall) {
	t.Helper()
	i.mu.Lock()
	defer i.mu.Unlock()
	if !slices.Equal(i.seens, want) {
		t.Errorf("seen keys = %+v, want %+v", i.seens, want)
	}
}

// silentPush is the push of a quiet alert of the pane notice in state: phonePush, made silent.
func silentPush(pane, state string) push.Notification {
	note := phonePush(pane, state)
	note.Silent = true
	return note
}

// newInboxRouter returns a Router wired to f and inbox, which restores the stored notices of the kinds in rebuilds. It
// is closed when the test ends, and its store-call bounds never fire.
func newInboxRouter(t *testing.T, f *fake, inbox *fakeInbox, rebuilds map[string]route.Rebuild) *route.Router {
	t.Helper()
	r := route.New(route.Config{
		Host:       testHost,
		Now:        f.Now,
		After:      f.After,
		Desk:       f,
		Phone:      f,
		Subscribed: f.Subscribed,
		Log:        f,
		Rebuild:    rebuilds,
		Inbox:      inbox,
		StoreAfter: storeBoundNever,
	})
	t.Cleanup(r.Close)
	return r
}

// storedRows returns the notice rows of s.
func storedRows(t *testing.T, s *store.Store) []store.NoticeRow {
	t.Helper()
	rows, err := s.Notices(t.Context())
	if err != nil {
		t.Fatalf("list notices: %v", err)
	}
	return rows
}

// checkRaisedRow asserts that s holds one row, raised under alert id.
func checkRaisedRow(t *testing.T, s *store.Store, id string) {
	t.Helper()
	rows := storedRows(t, s)
	if len(rows) != 1 || rows[0].Phase != rowRaised || rows[0].AlertID != id {
		t.Errorf("rows = %+v, want one raised row under alert id %q", rows, id)
	}
}

func TestRouterInboxRoutedNoticeRaisesOneAlert(t *testing.T) {
	t.Parallel()
	f := newFake()
	inbox := &fakeInbox{}
	r := newInboxRouter(t, f, inbox, nil)
	n := f.notice(testPane, stateWaiting, false)
	n.AlertID = testAlertID

	r.Notify(t.Context(), n)
	r.Wait()

	f.check(t, []route.Line{lineOf(testPane, clockStart, stateWaiting, route.Inbox, "raised")},
		[]deskstream.Notice{deskPost(stateWaiting)}, nil)
	inbox.checkRaised(t, raisedAlert{
		ID: testAlertID, Key: notice.Key{Pane: testPane}, State: stateWaiting, Title: testTitle, Body: testBody,
		Push: phonePush(testPane, stateWaiting),
	})
	f.checkActiveTimers(t, 0)
}

func TestRouterInboxWatchedNoticeRaisesNothingUntilUnwatched(t *testing.T) {
	t.Parallel()
	f := newFake()
	f.setWatching(true, nil)
	inbox := &fakeInbox{}
	r := newInboxRouter(t, f, inbox, nil)
	n := f.notice(testPane, stateWaiting, true)
	n.AlertID = testAlertID

	r.Notify(t.Context(), n)
	r.Wait()
	f.check(t, []route.Line{lineOf(testPane, clockStart, stateWaiting, route.None, "watching")}, nil, nil)
	inbox.checkRaised(t)
	f.checkActiveTimers(t, 1)

	f.setWatching(false, nil)
	f.fire(t, route.WatchRecheck)
	r.Wait()
	f.check(t, []route.Line{
		lineOf(testPane, clockStart, stateWaiting, route.None, "watching"),
		lineOf(testPane, clockStart+watchSeconds, stateWaiting, route.Inbox, "raised"),
	}, []deskstream.Notice{deskPost(stateWaiting)}, nil)
	inbox.checkRaised(t, raisedAlert{
		ID: testAlertID, Key: notice.Key{Pane: testPane}, State: stateWaiting, Title: testTitle, Body: testBody,
		Push: phonePush(testPane, stateWaiting),
	})
}

func TestRouterInboxUnneededNoticeRaisesAQuietAlert(t *testing.T) {
	t.Parallel()
	f := newFake()
	inbox := &fakeInbox{}
	r := newInboxRouter(t, f, inbox, nil)
	c := &canned{verdict: route.Verdict{Needed: false, Why: testWhy}}
	n := f.notice(testPane, stateDone, false)
	n.Judge = c.judge
	n.AlertID = testAlertID

	r.Notify(t.Context(), n)
	r.Wait()
	f.fire(t, route.JudgeDelay)
	r.Wait()

	quiet := deskPost(stateDone)
	quiet.Quiet = true
	f.check(t, []route.Line{lineOf(testPane, clockStart+judgeSeconds, stateDone, route.Inbox, "unneeded: "+testWhy)},
		[]deskstream.Notice{quiet}, nil)
	inbox.checkRaised(t, raisedAlert{
		ID: testAlertID, Key: notice.Key{Pane: testPane}, State: stateDone, Title: testTitle, Body: testBody,
		Quiet: true, Push: silentPush(testPane, stateDone),
	})
	f.checkActiveTimers(t, 0)
}

func TestRouterInboxQuietDeskNoticeRaisesAQuietAlert(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		judged bool
		quiet  bool
	}{
		{name: "no judge, quiet", quiet: true},
		{name: "no judge, loud"},
		{name: "judge says needed, quiet", judged: true, quiet: true},
		{name: "judge says needed, loud", judged: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFake()
			inbox := &fakeInbox{}
			r := newInboxRouter(t, f, inbox, nil)
			c := &canned{verdict: route.Verdict{Needed: true, Why: testWhy}}
			n := f.notice(testPane, stateDone, false)
			n.AlertID = testAlertID
			n.Desk = func(context.Context) (deskstream.Notice, error) {
				dn := deskPost(stateDone)
				dn.Quiet = tc.quiet
				return dn, nil
			}
			wantPush := phonePush(testPane, stateDone)
			if tc.quiet {
				wantPush = silentPush(testPane, stateDone)
			}
			if tc.judged {
				n.Judge = c.judge
			}

			r.Notify(t.Context(), n)
			r.Wait()
			reason, at := "raised", clockStart
			if tc.judged {
				f.fire(t, route.JudgeDelay)
				r.Wait()
				c.checkCalls(t, 1)
				reason, at = "raised; needed: "+testWhy, clockStart+judgeSeconds
			}

			dn := deskPost(stateDone)
			dn.Quiet = tc.quiet
			f.check(t, []route.Line{lineOf(testPane, at, stateDone, route.Inbox, reason)},
				[]deskstream.Notice{dn}, nil)
			inbox.checkRaised(t, raisedAlert{
				ID: testAlertID, Key: notice.Key{Pane: testPane}, State: stateDone, Title: testTitle, Body: testBody,
				Quiet: tc.quiet, Push: wantPush,
			})
			f.checkActiveTimers(t, 0)
		})
	}
}

func TestRouterInboxMintedIDIsStoredAndReusedAfterARestart(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "orrery.db")
	s := openStore(t, path)
	f := newFake()
	f.setWatching(true, nil)
	inbox := &fakeInbox{}
	rebuilds := map[string]route.Rebuild{testSourceKind: rebuildAs(f.notice(testPane, stateWaiting, false))}
	r := newInboxRouter(t, f, inbox, rebuilds)
	r.Attach(ctx, s)

	// The notice is watched, so it is held, and its row keeps the id minted for it.
	r.Notify(ctx, sourced(f.notice(testPane, stateWaiting, true)))
	r.Wait()
	rows := storedRows(t, s)
	if len(rows) != 1 || rows[0].AlertID == "" {
		t.Fatalf("rows = %+v, want one row keeping a minted alert id", rows)
	}
	id := rows[0].AlertID
	r.Close()

	reopened := reopenStore(t, s, path)
	restarted := newInboxRouter(t, f, inbox, rebuilds)
	restarted.Attach(ctx, reopened)
	restarted.Wait()

	f.check(t, []route.Line{
		lineOf(testPane, clockStart, stateWaiting, route.None, "watching"),
		lineOf(testPane, clockStart, stateWaiting, route.Inbox, "raised"),
	}, []deskstream.Notice{deskPost(stateWaiting)}, nil)
	inbox.checkRaised(t, raisedAlert{
		ID: id, Key: notice.Key{Pane: testPane}, State: stateWaiting, Title: testTitle, Body: testBody,
		Push: phonePush(testPane, stateWaiting),
	})
	checkRaisedRow(t, reopened, id)
}

func TestRouterInboxKeepsTheNoticeAlertIDInItsRow(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := openStore(t, filepath.Join(t.TempDir(), "orrery.db"))
	f := newFake()
	inbox := &fakeInbox{}
	r := newInboxRouter(t, f, inbox, nil)
	r.Attach(ctx, s)
	n := sourced(f.notice(testPane, stateWaiting, false))
	n.AlertID = testAlertID

	r.Notify(ctx, n)
	r.Wait()

	checkRaisedRow(t, s, testAlertID)
	inbox.checkRaised(t, raisedAlert{
		ID: testAlertID, Key: notice.Key{Pane: testPane}, State: stateWaiting, Title: testTitle, Body: testBody,
		Push: phonePush(testPane, stateWaiting),
	})
}

func TestRouterInboxSettledDeletesTheRaisedRow(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := openStore(t, filepath.Join(t.TempDir(), "orrery.db"))
	f := newFake()
	inbox := &fakeInbox{}
	r := newInboxRouter(t, f, inbox, nil)
	r.Attach(ctx, s)
	r.Notify(ctx, sourced(f.notice(testPane, stateWaiting, false)))
	r.Wait()
	rows := storedRows(t, s)
	if len(rows) != 1 || rows[0].Phase != rowRaised {
		t.Fatalf("rows = %+v, want one raised row", rows)
	}

	inbox.settle()
	r.Wait()

	checkRows(t, s)
}

func TestRouterInboxRaisedRowIsRaisedAgainWithItsIDAfterAttach(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "orrery.db")
	s := openStore(t, path)
	f := newFake()
	rebuilds := map[string]route.Rebuild{testSourceKind: rebuildAs(f.notice(testPane, stateWaiting, false))}
	r := newInboxRouter(t, f, &fakeInbox{}, rebuilds)
	r.Attach(ctx, s)
	r.Notify(ctx, sourced(f.notice(testPane, stateWaiting, false)))
	r.Wait()
	rows := storedRows(t, s)
	if len(rows) != 1 || rows[0].AlertID == "" {
		t.Fatalf("rows = %+v, want one raised row with an alert id", rows)
	}
	id := rows[0].AlertID
	// Closing keeps the raised row, so the restart finds it and raises it again with its id, without a line or a post.
	r.Close()

	reopened := reopenStore(t, s, path)
	inbox := &fakeInbox{}
	restarted := newInboxRouter(t, f, inbox, rebuilds)
	restarted.Attach(ctx, reopened)
	restarted.Wait()

	f.check(t, []route.Line{lineOf(testPane, clockStart, stateWaiting, route.Inbox, "raised")},
		[]deskstream.Notice{deskPost(stateWaiting)}, nil)
	inbox.checkRaised(t, raisedAlert{
		ID: id, Key: notice.Key{Pane: testPane}, State: stateWaiting, Title: testTitle, Body: testBody,
		Push: phonePush(testPane, stateWaiting),
	})
	checkRaisedRow(t, reopened, id)

	inbox.settle()
	restarted.Wait()
	checkRows(t, reopened)
}

func TestRouterInboxOldDeskRowIsRaisedWithAMintedID(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := openStore(t, filepath.Join(t.TempDir(), "orrery.db"))
	if err := s.PutNotice(ctx, rowFor(1, testPane, stateWaiting, clockStart, rowDesk, 0)); err != nil {
		t.Fatalf("put row: %v", err)
	}
	f := newFake()
	inbox := &fakeInbox{}
	rebuilds := map[string]route.Rebuild{testSourceKind: rebuildAs(f.notice(testPane, stateWaiting, false))}
	r := newInboxRouter(t, f, inbox, rebuilds)

	r.Attach(ctx, s)
	r.Wait()

	rows := storedRows(t, s)
	if len(rows) != 1 || rows[0].AlertID == "" {
		t.Fatalf("rows = %+v, want one row with a minted alert id", rows)
	}
	checkRaisedRow(t, s, rows[0].AlertID)
	inbox.checkRaised(t, raisedAlert{
		ID: rows[0].AlertID, Key: notice.Key{Pane: testPane}, State: stateWaiting, Title: testTitle, Body: testBody,
		Push: phonePush(testPane, stateWaiting),
	})
	f.check(t, nil, nil, nil)
	f.checkActiveTimers(t, 0)
}

func TestRouterInboxSeenCallsSeenKey(t *testing.T) {
	t.Parallel()
	f := newFake()
	inbox := &fakeInbox{}
	r := newInboxRouter(t, f, inbox, nil)
	r.Notify(t.Context(), f.notice(testPane, stateWaiting, false))
	r.Wait()

	r.Seen(t.Context(), notice.Key{Pane: testPane}, clockStart)

	f.check(t, []route.Line{
		lineOf(testPane, clockStart, stateWaiting, route.Inbox, "raised"),
		lineOf(testPane, clockStart, stateWaiting, route.None, "seen"),
	}, []deskstream.Notice{deskPost(stateWaiting)}, nil)
	inbox.checkSeenKeys(t, seenCall{key: notice.Key{Pane: testPane}, seen: clockStart})
	f.checkSeen(t)
}

func TestRouterInboxSilentNoticeRaisesNothing(t *testing.T) {
	t.Parallel()
	f := newFake()
	inbox := &fakeInbox{}
	r := newInboxRouter(t, f, inbox, nil)

	r.Notify(t.Context(), route.Notice{Key: notice.Key{Pane: testPane}, State: stateDone, Silent: quietReason})
	r.Wait()

	f.check(t, []route.Line{lineOf(testPane, clockStart, stateDone, route.None, quietReason)}, nil, nil)
	inbox.checkRaised(t)
	f.checkActiveTimers(t, 0)
}

func TestRouterInboxDesignNoticeWithNoDeskNoticeEndsAsItDoesToday(t *testing.T) {
	t.Parallel()
	f := newFake()
	f.setDesk(clockStart)
	inbox := &fakeInbox{}
	r := newInboxRouter(t, f, inbox, nil)
	n := designNotice(designEpicKey(), stateWaiting)
	n.Desk = func(context.Context) (deskstream.Notice, error) {
		return deskstream.Notice{}, errDesk
	}

	r.Notify(t.Context(), n)
	r.Wait()

	f.check(t, []route.Line{designLine(route.None, "at the desk; desk notice failed")}, nil, nil)
	inbox.checkRaised(t)
}
