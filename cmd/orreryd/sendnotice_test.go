package main

import (
	"context"
	"fmt"
	"log/slog"
	"path/filepath"
	"testing"

	"github.com/joshsymonds/orrery/internal/deskstream"
	"github.com/joshsymonds/orrery/internal/fleetctl"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
)

// Synthetic values only. The send goes to one pane of one host, and its failed Result names a reason.
const (
	sendNoticeHost   = "synthetic-host-send"
	sendNoticePane   = "%3"
	sendNoticeText   = "synthetic text for the pane"
	sendNoticeReason = "synthetic reason: the pane is gone"
)

// sendNoticeWork returns the Work of sending sendNoticeText to sendNoticePane, without an id.
func sendNoticeWork() *fleetv1.Work {
	return &fleetv1.Work{Kind: &fleetv1.Work_SendText{SendText: &orreryv1.SendTextRequest{
		Pane: sendNoticePane, Text: sendNoticeText,
	}}}
}

// sendNoticeFailure returns the failed Result of the Work id, with sendNoticeReason as its detail.
func sendNoticeFailure(id string) *fleetv1.Result {
	return &fleetv1.Result{
		Id:         id,
		Ok:         false,
		Detail:     sendNoticeReason,
		ResultCode: fleetv1.ResultCode_RESULT_CODE_NOT_FOUND,
	}
}

// startSendNoticeTake runs a Take of host in its own goroutine, as the host's agent holds it. The Work of each message
// it sends is received from the returned channel. The returned stop ends the Take and fails the test unless it returns
// nil.
func startSendNoticeTake(t *testing.T, keeper *fleetctl.Keeper, host string) (<-chan *fleetv1.Work, func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	works := make(chan *fleetv1.Work)
	done := make(chan error, 1)
	go func() {
		done <- keeper.Take(ctx, host, func(resp *fleetv1.TakeResponse) error {
			select {
			case works <- resp.GetWork():
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		})
	}()
	return works, func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("Take returned %v, want nil", err)
		}
	}
}

// reportSendNoticeResult reports result from host to keeper, and fails the test when the report is refused.
func reportSendNoticeResult(t *testing.T, keeper *fleetctl.Keeper, host string, result *fleetv1.Result) {
	t.Helper()
	req := &fleetv1.ReportRequest{Body: &fleetv1.ReportRequest_Result{Result: result}}
	if _, err := keeper.Report(t.Context(), host, req); err != nil {
		t.Fatalf("Report of %s: %v", host, err)
	}
}

// TestOfflineSendQueuesNoticeOnFailedLanding checks that a send answered queued, to a host with no open Take, whose
// Work then lands with a failed Result posts one notice. The notice names the host, the pane and the Result's detail as
// the reason, and its body keeps the text of the send.
func TestOfflineSendQueuesNoticeOnFailedLanding(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := openPaneStore(t, filepath.Join(t.TempDir(), "orrery.db"))
	f := subscribedInbox(t, st)
	sinks := f.clock
	hub := newInboxHostRelay(t, f)
	noHosts := func(string) string { return "" }
	keeper, err := newHostKeeper(ctx, st, hub, sinks.Now, slog.New(slog.DiscardHandler), noHosts, nil)
	if err != nil {
		t.Fatalf("newHostKeeper: %v", err)
	}

	id, queued, result, err := keeper.Send(ctx, sendNoticeHost, sendNoticeWork())
	if err != nil || !queued || result != nil {
		t.Fatalf("Send = queued %v, result %v, error %v, want queued with no result", queued, result, err)
	}

	works, stop := startSendNoticeTake(t, keeper, sendNoticeHost)
	if sent := <-works; sent.GetId() != id {
		t.Fatalf("landed Work id = %s, want the send %s", sent.GetId(), id)
	}
	reportSendNoticeResult(t, keeper, sendNoticeHost, sendNoticeFailure(id))
	stop()

	hub.router.Wait()
	title := "send to pane " + sendNoticePane + " on " + sendNoticeHost + " did not land"
	body := "reason: " + sendNoticeReason + "\n" + sendNoticeText
	wantDesk(t, sinks, deskstream.Notice{State: firing, Title: title, Body: body})
	// The notice is raised as one alert under the key of its send, and its push goes to the subscription once.
	key := store.NoticeHistoryKey{Alert: fmt.Sprintf("queued send %s on %s", id, sendNoticeHost)}
	if got := f.openAlertIDs(key); len(got) != 1 {
		t.Errorf("open alerts of the queued send = %v, want one", got)
	}
	wantInboxPushes(t, f, noticeHostPush{
		host: inboxHost, project: title, state: protocol.State(firing), summary: body,
	})
}

// TestOfflineSendQueuesNoticeNoneWhenAnswered checks that a send whose host answers it with a failed Result, while its
// caller waits, gets that Result and posts no notice, since the caller was answered and nothing landed unseen.
func TestOfflineSendQueuesNoticeNoneWhenAnswered(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := openPaneStore(t, filepath.Join(t.TempDir(), "orrery.db"))
	f := subscribedInbox(t, st)
	sinks := f.clock
	hub := newInboxHostRelay(t, f)
	noHosts := func(string) string { return "" }
	keeper, err := newHostKeeper(ctx, st, hub, sinks.Now, slog.New(slog.DiscardHandler), noHosts, nil)
	if err != nil {
		t.Fatalf("newHostKeeper: %v", err)
	}

	// An update queued first is the marker that shows the host's open Take has begun, so the send that follows waits on
	// that Take.
	marker, queued, err := keeper.QueueUpdate(ctx, sendNoticeHost, "synthetic-build", nil, nil)
	if err != nil || !queued {
		t.Fatalf("QueueUpdate = queued %v, error %v, want queued", queued, err)
	}
	works, stop := startSendNoticeTake(t, keeper, sendNoticeHost)
	if got := <-works; got.GetId() != marker {
		t.Fatalf("first Work id = %s, want the marker %s", got.GetId(), marker)
	}
	reportSendNoticeResult(t, keeper, sendNoticeHost, &fleetv1.Result{Id: marker, Ok: true})

	answers := make(chan sendNoticeAnswer, 1)
	go func() {
		_, sendQueued, sendResult, sendErr := keeper.Send(ctx, sendNoticeHost, sendNoticeWork())
		answers <- sendNoticeAnswer{queued: sendQueued, result: sendResult, err: sendErr}
	}()
	sent := <-works
	reportSendNoticeResult(t, keeper, sendNoticeHost, sendNoticeFailure(sent.GetId()))
	answer := <-answers
	stop()

	if answer.err != nil || answer.queued || answer.result.GetDetail() != sendNoticeReason {
		t.Fatalf("Send = queued %v, result %v, error %v, want the failed Result, not queued",
			answer.queued, answer.result, answer.err)
	}
	hub.router.Wait()
	wantDesk(t, sinks)
	if open := f.openAlerts(); len(open) != 0 {
		t.Errorf("open alerts = %+v, want none: the caller was answered", open)
	}
	wantInboxPushes(t, f)
}

// sendNoticeAnswer is what a Send answered with, other than its id, which the test does not read.
type sendNoticeAnswer struct {
	queued bool
	result *fleetv1.Result
	err    error
}
