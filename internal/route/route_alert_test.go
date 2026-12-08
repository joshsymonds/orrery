package route_test

import (
	"context"
	"testing"

	"github.com/joshsymonds/orrery/internal/deskstream"
	"github.com/joshsymonds/orrery/internal/notice"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/push"
	"github.com/joshsymonds/orrery/internal/route"
)

// alertName names the alert the alert tests' notices are about.
const alertName = "synthetic-alert"

// alertNotice is a notice keyed by alertName alone. Its desk and push builds succeed.
func alertNotice() route.Notice {
	return route.Notice{
		Key:   notice.Key{Alert: alertName},
		State: stateWaiting,
		Desk: func(context.Context) (deskstream.Notice, error) {
			return deskPost(stateWaiting), nil
		},
		Push: func(context.Context) (push.Notification, error) {
			return push.Notification{Alert: alertName, Summary: testSummary, State: protocol.State(stateWaiting)}, nil
		},
	}
}

// alertPush is the phone push of alertNotice.
func alertPush() push.Notification {
	return push.Notification{Alert: alertName, Summary: testSummary, State: protocol.State(stateWaiting)}
}

// alertLine is the line route writes for alertNotice at clockStart. The notice log's line has no alert field, so it
// names no key.
func alertLine(routed, reason string) route.Line {
	return route.Line{Time: clockStart, Host: testHost, State: stateWaiting, Route: routed, Reason: reason}
}

func TestAlertNoticeIsRaisedInTheInbox(t *testing.T) {
	t.Parallel()

	f := newFake()
	inbox := &fakeInbox{}
	r := newInboxRouter(t, f, inbox, nil)
	n := alertNotice()
	n.AlertID = testAlertID

	r.Notify(t.Context(), n)
	r.Wait()

	f.check(t, []route.Line{alertLine(route.Inbox, "raised")}, []deskstream.Notice{deskPost(stateWaiting)}, nil)
	inbox.checkRaised(t, raisedAlert{
		ID: testAlertID, Key: notice.Key{Alert: alertName}, State: stateWaiting, Title: testTitle, Body: testBody,
		Push: alertPush(),
	})
	f.checkActiveTimers(t, 0)
}
