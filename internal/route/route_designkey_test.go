package route_test

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/joshsymonds/orrery/internal/deskstream"
	"github.com/joshsymonds/orrery/internal/notice"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/push"
	"github.com/joshsymonds/orrery/internal/route"
)

// designName is the design the design notice tests are about. Its parts are testEpic and designContract.
const (
	designName     = "synthetic-design"
	designContract = "synthetic-contract"
	// designMessage is the seq of the design's event that asks, as the desk notice names it.
	designMessage = int64(42)
	// The alert ids the design tests give their notices, so each alert raised can be checked by its id.
	epicAlertID           = "n-synthetic-epic"
	designEpicAlertID     = "n-synthetic-design-epic"
	designContractAlertID = "n-synthetic-design-contract"
)

// designEpicKey is the key of a notice about the design's epic testEpic.
func designEpicKey() notice.Key {
	return notice.Key{Design: designName, DesignEpic: testEpic}
}

// designPost is the desk notice of a design notice in state. It names the asking message designMessage.
func designPost(state string) deskstream.Notice {
	return deskstream.Notice{State: state, Title: testTitle, Body: testBody, Message: designMessage}
}

// designPush is the phone push of a design notice in state, which the Inbox raises with the alert.
func designPush(state string) push.Notification {
	return push.Notification{Summary: testSummary, State: protocol.State(state)}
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

func TestDesignNoticeKeyIsRaisedWithItsDeskNotice(t *testing.T) {
	t.Parallel()
	f := newFake()
	inbox := &fakeInbox{}
	r := newInboxRouter(t, f, inbox, nil)
	key := designEpicKey()
	n := designNotice(key, stateWaiting)
	n.AlertID = designEpicAlertID

	r.Notify(t.Context(), n)
	r.Wait()

	f.check(t, []route.Line{designLine(route.Inbox, "raised")}, []deskstream.Notice{designPost(stateWaiting)}, nil)
	inbox.checkRaised(t, raisedAlert{
		ID: designEpicAlertID, Key: key, State: stateWaiting, Title: testTitle, Body: testBody,
		Message: designMessage, Push: designPush(stateWaiting),
	})
	f.checkActiveTimers(t, 0)
}

func TestDesignNoticeKeySeenEndsNoticeAndTellsTheInbox(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	f := newFake()
	inbox := &fakeInbox{}
	r := newInboxRouter(t, f, inbox, nil)
	key := designEpicKey()
	n := designNotice(key, stateWaiting)
	n.AlertID = designEpicAlertID

	r.Notify(ctx, n)
	r.Wait()
	r.Seen(ctx, key, clockStart)

	f.check(t, []route.Line{designLine(route.Inbox, "raised"), designLine(route.None, "seen")},
		[]deskstream.Notice{designPost(stateWaiting)}, nil)
	inbox.checkSeenKeys(t, seenCall{key: key, seen: clockStart})
	inbox.checkRaised(t, raisedAlert{
		ID: designEpicAlertID, Key: key, State: stateWaiting, Title: testTitle, Body: testBody,
		Message: designMessage, Push: designPush(stateWaiting),
	})
}

func TestDesignNoticeKeyChangedEndsNotice(t *testing.T) {
	t.Parallel()
	f := newFake()
	inbox := &fakeInbox{}
	r := newInboxRouter(t, f, inbox, nil)
	key := designEpicKey()
	n := designNotice(key, stateWaiting)
	n.AlertID = designEpicAlertID

	r.Notify(t.Context(), n)
	r.Wait()
	r.Changed(key)

	f.check(t, []route.Line{designLine(route.Inbox, "raised"), designLine(route.None, "changed")},
		[]deskstream.Notice{designPost(stateWaiting)}, nil)
	inbox.checkSeenKeys(t)
}

func TestDesignNoticeKeyLeavesEpicNoticeOfTheSameEpicAlone(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	f := newFake()
	inbox := &fakeInbox{}
	r := newInboxRouter(t, f, inbox, nil)
	epicKey := notice.Key{Epic: testEpic}
	key := designEpicKey()
	epic := epicNotice()
	epic.AlertID = epicAlertID
	design := designNotice(key, stateWaiting)
	design.AlertID = designEpicAlertID
	epicRaised := route.Line{
		Time: clockStart, Host: testHost, Epic: testEpic, State: stateWaiting, Route: route.Inbox, Reason: "raised",
	}
	epicSeen := route.Line{
		Time: clockStart, Host: testHost, Epic: testEpic, State: stateWaiting, Route: route.None, Reason: "seen",
	}

	r.Notify(ctx, epic)
	r.Wait()
	r.Notify(ctx, design)
	r.Wait()
	r.Seen(ctx, key, clockStart)

	f.check(t, []route.Line{epicRaised, designLine(route.Inbox, "raised"), designLine(route.None, "seen")},
		[]deskstream.Notice{deskPost(stateWaiting), designPost(stateWaiting)}, nil)
	inbox.checkSeenKeys(t, seenCall{key: key, seen: clockStart})

	r.Seen(ctx, epicKey, clockStart)

	f.check(t, []route.Line{epicRaised, designLine(route.Inbox, "raised"), designLine(route.None, "seen"), epicSeen},
		[]deskstream.Notice{deskPost(stateWaiting), designPost(stateWaiting)}, nil)
	inbox.checkSeenKeys(t, seenCall{key: key, seen: clockStart}, seenCall{key: epicKey, seen: clockStart})
	inbox.checkRaised(t,
		raisedAlert{
			ID: epicAlertID, Key: epicKey, State: stateWaiting, Title: testTitle, Body: testBody,
			Push: epicPush(),
		},
		raisedAlert{
			ID: designEpicAlertID, Key: key, State: stateWaiting, Title: testTitle, Body: testBody,
			Message: designMessage, Push: designPush(stateWaiting),
		},
	)
}

func TestDesignNoticeKeyKeepsEachDesignPartApart(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	f := newFake()
	inbox := &fakeInbox{}
	r := newInboxRouter(t, f, inbox, nil)
	epicKey := designEpicKey()
	contractKey := notice.Key{Design: designName, DesignContract: designContract}
	epic := designNotice(epicKey, stateWaiting)
	epic.AlertID = designEpicAlertID
	contract := designNotice(contractKey, stateDone)
	contract.AlertID = designContractAlertID

	r.Notify(ctx, epic)
	r.Wait()
	r.Notify(ctx, contract)
	r.Wait()

	inbox.checkRaised(t,
		raisedAlert{
			ID: designEpicAlertID, Key: epicKey, State: stateWaiting, Title: testTitle, Body: testBody,
			Message: designMessage, Push: designPush(stateWaiting),
		},
		raisedAlert{
			ID: designContractAlertID, Key: contractKey, State: stateDone, Title: testTitle, Body: testBody,
			Message: designMessage, Push: designPush(stateDone),
		},
	)

	r.Seen(ctx, epicKey, clockStart)

	f.check(t, []route.Line{
		designLine(route.Inbox, "raised"),
		{Time: clockStart, Host: testHost, State: stateDone, Route: route.Inbox, Reason: "raised"},
		designLine(route.None, "seen"),
	}, []deskstream.Notice{designPost(stateWaiting), designPost(stateDone)}, nil)
	inbox.checkSeenKeys(t, seenCall{key: epicKey, seen: clockStart})
}

func TestDesignNoticeKeyStoredRowRaisesAgainUnderItsKey(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "orrery.db")
	s := openStore(t, path)
	key := designEpicKey()
	first := newFake()
	r1 := newInboxRouter(t, first, &fakeInbox{}, nil)
	r1.Attach(ctx, s)
	n := sourced(designNotice(key, stateWaiting))
	n.AlertID = designEpicAlertID
	r1.Notify(ctx, n)
	r1.Wait()
	reopened := reopenStore(t, s, path)

	restarted := fakeAt(clockStart + 60)
	inbox := &fakeInbox{}
	rebuilds := map[string]route.Rebuild{testSourceKind: rebuildAs(designNotice(key, stateWaiting))}
	r2 := newInboxRouter(t, restarted, inbox, rebuilds)
	r2.Attach(ctx, reopened)
	r2.Wait()

	// The restored notice is raised again under the id its row keeps. Nothing is written or posted, and no timer is armed.
	restarted.check(t, nil, nil, nil)
	restarted.checkActiveTimers(t, 0)
	inbox.checkRaised(t, raisedAlert{
		ID: designEpicAlertID, Key: key, State: stateWaiting, Title: testTitle, Body: testBody,
		Message: designMessage, Push: designPush(stateWaiting),
	})
	rows, err := reopened.Notices(ctx)
	if err != nil {
		t.Fatalf("list notices: %v", err)
	}
	if len(rows) != 1 || rows[0].Design != designName || rows[0].DesignEpic != testEpic || rows[0].Epic != "" {
		t.Errorf("rows = %+v, want one row keyed by design %q and its epic %q alone", rows, designName, testEpic)
	}

	r2.Seen(ctx, key, clockStart+60)

	inbox.checkSeenKeys(t, seenCall{key: key, seen: clockStart + 60})
}

func TestDesignNoticeKeyUnneededGoesQuietlyToInbox(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	f := newFake()
	inbox := &fakeInbox{}
	r := route.New(route.Config{
		Host:       testHost,
		Now:        f.Now,
		After:      f.After,
		JudgeDelay: route.NoJudgeDelay,
		Desk:       f,
		Inbox:      inbox,
		Log:        f,
		StoreAfter: storeBoundNever,
	})
	t.Cleanup(r.Close)
	key := designEpicKey()
	n := designNotice(key, stateWaiting)
	n.AlertID = designEpicAlertID
	n.Judge = func(context.Context) (route.Verdict, error) { return route.Verdict{Needed: false}, nil }

	r.Notify(ctx, n)
	r.Wait()
	f.fire(t, 0)
	r.Wait()

	quiet := designPost(stateWaiting)
	quiet.Quiet = true
	f.check(t, []route.Line{designLine(route.Inbox, "unneeded")}, []deskstream.Notice{quiet}, nil)
	inbox.checkRaised(t, raisedAlert{
		ID: designEpicAlertID, Key: key, State: stateWaiting, Title: testTitle, Body: testBody,
		Message: designMessage, Quiet: true,
		Push: push.Notification{Summary: testSummary, State: protocol.State(stateWaiting), Silent: true},
	})
	f.checkActiveTimers(t, 0)
}

func TestDesignNoticeKeyFailedDeskBuildReachesNoSink(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	f := newFake()
	// The desk's input a second ago keeps the desk at hand, so the failed design notice says it was at the desk.
	f.setDesk(clockStart - 1)
	inbox := &fakeInbox{}
	r := newInboxRouter(t, f, inbox, nil)

	n := designNotice(designEpicKey(), stateWaiting)
	n.Desk = func(context.Context) (deskstream.Notice, error) { return deskstream.Notice{}, errDeskBuild }
	r.Notify(ctx, n)
	r.Wait()

	f.check(t, []route.Line{designLine(route.None, "at the desk; desk notice failed")}, nil, nil)
	f.checkActiveTimers(t, 0)
	inbox.checkRaised(t)
}
