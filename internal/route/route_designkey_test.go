package route_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/deskstream"
	"github.com/joshsymonds/orrery/internal/notice"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/push"
	"github.com/joshsymonds/orrery/internal/route"
	"github.com/joshsymonds/orrery/internal/store"
)

// designName is the design the design notice tests are about. Its parts are testEpic and designContract.
const (
	designName     = "synthetic-design"
	designContract = "synthetic-contract"
	// designMessage is the seq of the design's event that asks, as the desk notice names it.
	designMessage = int64(42)
)

// designEpicKey is the key of a notice about the design's epic testEpic.
func designEpicKey() notice.Key {
	return notice.Key{Design: designName, DesignEpic: testEpic}
}

// designPost is the desk notice of a design notice in state. It names the asking message designMessage.
func designPost(state string) deskstream.Notice {
	return deskstream.Notice{State: state, Title: testTitle, Body: testBody, Message: designMessage}
}

// designNotice is a notice about key in state whose desk notice is designPost and whose push builds, so a push that
// reaches the phone is recorded rather than failing the build.
func designNotice(key notice.Key, state string) route.Notice {
	return route.Notice{
		Key:   key,
		State: state,
		Desk: func(context.Context) (deskstream.Notice, error) {
			return designPost(state), nil
		},
		Push: func(context.Context) (push.Notification, error) {
			return push.Notification{Summary: testSummary, State: protocol.State(state)}, nil
		},
	}
}

// designLine is the line route writes for a design notice in stateWaiting at clockStart. The notice log has no design
// field, so the line names no key.
func designLine(routed, reason string) route.Line {
	return route.Line{Time: clockStart, Host: testHost, State: stateWaiting, Route: routed, Reason: reason}
}

// designHistory is the history row of the notice keyed by key, whose desk notice is d, delivered at clockStart and
// unread.
func designHistory(key notice.Key, d deskstream.Notice) store.NoticeHistoryRow {
	return store.NoticeHistoryRow{
		Key:      store.NoticeHistoryKey(key),
		State:    d.State,
		Title:    d.Title,
		Body:     d.Body,
		Block:    d.Block,
		BlockRef: d.BlockRef,
		Time:     clockStart,
		Message:  d.Message,
	}
}

// designRouter returns a Router wired to f and pages that attaches s and restores its stored notices with rebuilds. It
// is closed when the test ends, so the store s must outlive it.
func designRouter(
	t *testing.T,
	f *fake,
	pages *pageSink,
	s *store.Store,
	rebuilds map[string]route.Rebuild,
) *route.Router {
	t.Helper()
	r := route.New(route.Config{
		Host:       testHost,
		Now:        f.Now,
		After:      f.After,
		Desk:       f,
		Phone:      f,
		Subscribed: f.Subscribed,
		Log:        f,
		Pages:      pages,
		Rebuild:    rebuilds,
		StoreAfter: storeBoundNever,
	})
	t.Cleanup(r.Close)
	r.Attach(t.Context(), s)
	return r
}

func TestDesignNoticeKeyAtDeskShowsOnPagesAndRecordsHistoryWithoutPhone(t *testing.T) {
	t.Parallel()
	s := openStore(t, filepath.Join(t.TempDir(), "orrery.db"))
	f := newFake()
	f.setDesk(clockStart)
	pages := &pageSink{}
	r := designRouter(t, f, pages, s, nil)
	key := designEpicKey()

	r.Notify(t.Context(), designNotice(key, stateWaiting))
	r.Wait()

	f.check(t, []route.Line{designLine(route.Desk, "at the desk")}, []deskstream.Notice{designPost(stateWaiting)}, nil)
	// The phone is not pushed until the notice is unseen after the desk window: that escalation is the one wait armed.
	f.checkActiveTimers(t, 1)
	pages.check(t, showOf(key, designPost(stateWaiting)))
	checkHistory(t, s, designHistory(key, designPost(stateWaiting)))
}

func TestDesignNoticeKeyAwayReachesDeskAndPhone(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name       string
		subscribed bool
		line       route.Line
		pushes     []push.Notification
	}{
		{
			name: "subscribed", subscribed: true, line: designLine(route.DeskPhone, "away"),
			pushes: []push.Notification{{Summary: testSummary, State: protocol.StateWaiting}},
		},
		{name: "not subscribed", subscribed: false, line: designLine(route.Desk, "away; no push subscription")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := openStore(t, filepath.Join(t.TempDir(), "orrery.db"))
			f := newFake()
			f.setDesk(clockStart - int64(route.DeskWindow/time.Second) - 1)
			f.setSubscribed(tc.subscribed, nil)
			pages := &pageSink{}
			r := designRouter(t, f, pages, s, nil)
			key := designEpicKey()

			r.Notify(t.Context(), designNotice(key, stateWaiting))
			r.Wait()

			f.check(t, []route.Line{tc.line}, []deskstream.Notice{designPost(stateWaiting)}, tc.pushes)
			f.checkActiveTimers(t, 0)
			pages.check(t)
			checkHistory(t, s, designHistory(key, designPost(stateWaiting)))
		})
	}
}

func TestDesignNoticeKeySeenEndsNoticeMarksHistoryReadAndClearsPhone(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := openStore(t, filepath.Join(t.TempDir(), "orrery.db"))
	f := newFake()
	f.setDesk(clockStart)
	pages := &pageSink{}
	r := designRouter(t, f, pages, s, nil)
	key := designEpicKey()

	r.Notify(ctx, designNotice(key, stateWaiting))
	r.Wait()
	r.Seen(ctx, key, clockStart)

	f.check(t, []route.Line{designLine(route.Desk, "at the desk"), designLine(route.None, "seen")},
		[]deskstream.Notice{designPost(stateWaiting)}, nil)
	f.checkSeen(t, seenCall{key: key, seen: clockStart})
	pages.check(t, showOf(key, designPost(stateWaiting)), endOf(key))
	checkHistory(t, s, markedRead(designHistory(key, designPost(stateWaiting))))
}

func TestDesignNoticeKeyChangedEndsNoticeAndLeavesHistoryUnread(t *testing.T) {
	t.Parallel()
	s := openStore(t, filepath.Join(t.TempDir(), "orrery.db"))
	f := newFake()
	f.setDesk(clockStart)
	pages := &pageSink{}
	r := designRouter(t, f, pages, s, nil)
	key := designEpicKey()

	r.Notify(t.Context(), designNotice(key, stateWaiting))
	r.Wait()
	r.Changed(key)

	f.check(t, []route.Line{designLine(route.Desk, "at the desk"), designLine(route.None, "changed")},
		[]deskstream.Notice{designPost(stateWaiting)}, nil)
	f.checkSeen(t)
	pages.check(t, showOf(key, designPost(stateWaiting)), endOf(key))
	checkHistory(t, s, designHistory(key, designPost(stateWaiting)))
}

func TestDesignNoticeKeyLeavesEpicNoticeOfTheSameEpicAlone(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := openStore(t, filepath.Join(t.TempDir(), "orrery.db"))
	f := newFake()
	f.setDesk(clockStart)
	pages := &pageSink{}
	r := designRouter(t, f, pages, s, nil)
	epicKey := notice.Key{Epic: testEpic}
	key := designEpicKey()
	epicRow := store.NoticeHistoryRow{
		Key: store.NoticeHistoryKey(epicKey), State: stateWaiting, Title: testTitle, Body: testBody, Time: clockStart,
	}

	r.Notify(ctx, epicNotice())
	r.Wait()
	r.Notify(ctx, designNotice(key, stateWaiting))
	r.Wait()
	r.Seen(ctx, key, clockStart)

	pages.check(t, showOf(epicKey, deskPost(stateWaiting)), showOf(key, designPost(stateWaiting)), endOf(key))
	f.checkSeen(t, seenCall{key: key, seen: clockStart})
	checkHistory(t, s,
		markedRead(designHistory(key, designPost(stateWaiting))),
		epicRow)

	r.Seen(ctx, epicKey, clockStart)

	pages.check(t, showOf(epicKey, deskPost(stateWaiting)), showOf(key, designPost(stateWaiting)), endOf(key),
		endOf(epicKey))
	f.checkSeen(t, seenCall{key: key, seen: clockStart}, seenCall{key: epicKey, seen: clockStart})
	checkHistory(t, s,
		markedRead(designHistory(key, designPost(stateWaiting))),
		markedRead(epicRow))
}

func TestDesignNoticeKeyHistoryKeepsEachDesignPartApart(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := openStore(t, filepath.Join(t.TempDir(), "orrery.db"))
	f := newFake()
	f.setDesk(clockStart)
	r := designRouter(t, f, &pageSink{}, s, nil)
	epicKey := designEpicKey()
	contractKey := notice.Key{Design: designName, DesignContract: designContract}

	r.Notify(ctx, designNotice(epicKey, stateWaiting))
	r.Wait()
	r.Notify(ctx, designNotice(contractKey, stateDone))
	r.Wait()

	checkHistory(t, s,
		designHistory(contractKey, designPost(stateDone)),
		designHistory(epicKey, designPost(stateWaiting)))

	r.Seen(ctx, epicKey, clockStart)

	checkHistory(t, s,
		designHistory(contractKey, designPost(stateDone)),
		markedRead(designHistory(epicKey, designPost(stateWaiting))))
}

func TestDesignNoticeKeyStoredRowRestoresUnderItsKeyAtDesk(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "orrery.db")
	s := openStore(t, path)
	key := designEpicKey()
	first := newFake()
	first.setDesk(clockStart)
	r1 := designRouter(t, first, &pageSink{}, s, nil)
	r1.Notify(ctx, sourced(designNotice(key, stateWaiting)))
	r1.Wait()
	reopened := reopenStore(t, s, path)

	restarted := fakeAt(clockStart + 60)
	pages := &pageSink{}
	rebuilds := map[string]route.Rebuild{testSourceKind: rebuildAs(designNotice(key, stateWaiting))}
	r2 := designRouter(t, restarted, pages, reopened, rebuilds)
	r2.Wait()

	restarted.check(t, nil, nil, nil)
	// The restored notice resumes its escalation, the one wait armed.
	restarted.checkActiveTimers(t, 1)
	pages.check(t, showOf(key, designPost(stateWaiting)))
	rows, err := reopened.Notices(ctx)
	if err != nil {
		t.Fatalf("list notices: %v", err)
	}
	if len(rows) != 1 || rows[0].Design != designName || rows[0].DesignEpic != testEpic || rows[0].Epic != "" {
		t.Errorf("rows = %+v, want one row keyed by design %q and its epic %q alone", rows, designName, testEpic)
	}

	r2.Seen(ctx, key, clockStart+60)

	pages.check(t, showOf(key, designPost(stateWaiting)), endOf(key))
	restarted.checkSeen(t, seenCall{key: key, seen: clockStart + 60})
	checkHistory(t, reopened, markedRead(designHistory(key, designPost(stateWaiting))))
}

func TestDesignNoticeKeyUnneededGoesQuietlyToDeskAndPhone(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := openStore(t, filepath.Join(t.TempDir(), "orrery.db"))
	f := newFake()
	f.setDesk(clockStart)
	pages := &pageSink{}
	r := route.New(route.Config{
		Host:       testHost,
		Now:        f.Now,
		After:      f.After,
		JudgeDelay: route.NoJudgeDelay,
		Desk:       f,
		Phone:      f,
		Subscribed: f.Subscribed,
		Log:        f,
		Pages:      pages,
		StoreAfter: storeBoundNever,
	})
	t.Cleanup(r.Close)
	r.Attach(ctx, s)
	key := designEpicKey()
	n := designNotice(key, stateWaiting)
	n.Judge = func(context.Context) (route.Verdict, error) { return route.Verdict{Needed: false}, nil }

	r.Notify(ctx, n)
	r.Wait()
	f.fire(t, 0)
	r.Wait()

	quiet := designPost(stateWaiting)
	quiet.Quiet = true
	f.check(t, []route.Line{designLine(route.DeskPhone, "unneeded")}, []deskstream.Notice{quiet},
		[]push.Notification{{Summary: testSummary, State: protocol.StateWaiting, Silent: true}})
	f.checkActiveTimers(t, 0)
	pages.check(t)
	checkHistory(t, s, designHistory(key, quiet))
}

func TestDesignNoticeKeyFailedDeskBuildReachesNoSink(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := openStore(t, filepath.Join(t.TempDir(), "orrery.db"))
	f := newFake()
	f.setDesk(clockStart)
	pages := &pageSink{}
	r := designRouter(t, f, pages, s, nil)

	n := designNotice(designEpicKey(), stateWaiting)
	n.Desk = func(context.Context) (deskstream.Notice, error) { return deskstream.Notice{}, errDeskBuild }
	r.Notify(ctx, n)
	r.Wait()

	f.check(t, []route.Line{designLine(route.None, "at the desk; desk notice failed")}, nil, nil)
	f.checkActiveTimers(t, 0)
	pages.check(t)
	checkHistory(t, s)
}
