package main

import (
	"log/slog"
	"reflect"
	"testing"

	"github.com/joshsymonds/orrery/internal/donejudge"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/route"
)

// Synthetic values only. The panes are the controller's node's, and the hooks are written here.
const (
	stopFailureError   = "rate_limit"
	stopFailureBody    = "API error: " + stopFailureError
	stopFailureUnknown = "API error: unknown"
	stopFailureHook    = `{"hook_event_name":"StopFailure","error":"rate_limit"}`
	stopFailureNoError = `{"hook_event_name":"StopFailure"}`
	stopFailureEmpty   = `{"hook_event_name":"StopFailure","error":""}`
	stopHook           = `{"hook_event_name":"Stop","last_assistant_message":"synthetic final message"}`
)

// checkDoneText asserts that incoming, a done notice, has text as its desk body and push summary, and that its Judge is
// set exactly when judged.
func checkDoneText(t *testing.T, incoming route.Notice, judged bool, text string) {
	t.Helper()
	if got := incoming.Judge != nil; got != judged {
		t.Errorf("judge set = %v, want %v", got, judged)
	}
	desk, err := incoming.Desk(t.Context())
	if err != nil {
		t.Fatalf("desk notice: %v", err)
	}
	if want := expectedPost(protocol.StateDone, text); desk != want {
		t.Errorf("desk notice = %+v, want %+v", desk, want)
	}
	note, err := incoming.Push(t.Context())
	if err != nil {
		t.Fatalf("push notification: %v", err)
	}
	want := expectedPush(protocol.StateDone)
	want.Summary = text
	if !reflect.DeepEqual(note, want) {
		t.Errorf("push notification = %+v, want %+v", note, want)
	}
}

// stopRelay returns the controller's relay for the done notices these tests build: it judges a done, and its snapshots
// are panes, which hold the controller's pane in state done.
func stopRelay() *relay {
	return &relay{
		logger: slog.New(slog.DiscardHandler),
		judge:  donejudge.New(&paneJudgeCaller{}, nil),
		reads:  newReadTimes(),
		views:  newDoneViews(),
		panes:  controllerPanes(paneTestPane, protocol.StateDone),
	}
}

// stopNotice returns the notice of the controller's pane's transition to done under hook, as observeRemote routes it.
func stopNotice(t *testing.T, hook string) route.Notice {
	t.Helper()
	transition := controllerTransition(paneTestPane, protocol.StateDone, paneCwd(t, t.TempDir()), hook)
	return stopRelay().remoteNotice(t.Context(), transition, controllerSnapshot(paneTestPane, protocol.StateDone))
}

// TestStopFailureNoticeIsNotJudged checks that a done from a StopFailure hook is not judged and names the API error the
// hook's error field carries, in its desk body and push summary.
func TestStopFailureNoticeIsNotJudged(t *testing.T) {
	checkDoneText(t, stopNotice(t, stopFailureHook), false, stopFailureBody)
}

// TestStopFailureWithoutErrorNamesUnknown checks that a StopFailure whose error field is absent or empty names the API
// error as unknown.
func TestStopFailureWithoutErrorNamesUnknown(t *testing.T) {
	for _, hook := range []string{stopFailureNoError, stopFailureEmpty} {
		checkDoneText(t, stopNotice(t, hook), false, stopFailureUnknown)
	}
}

// TestStopDoneIsStillJudged checks that a done from a Stop hook keeps its judge and its summary text.
func TestStopDoneIsStillJudged(t *testing.T) {
	checkDoneText(t, stopNotice(t, stopHook), true, paneSummary)
}

// TestRestoredStopFailureNoticeIsNotJudged checks that the notice rebuildPane restores from a stored StopFailure done is
// the notice observeRemote routed: unjudged, naming the API error.
func TestRestoredStopFailureNoticeIsNotJudged(t *testing.T) {
	transition := controllerTransition(paneTestPane, protocol.StateDone, paneCwd(t, t.TempDir()), stopFailureHook)
	restored, err := stopRelay().rebuildPane(t.Context(), sourceOf(t, transition), paneClock)
	if err != nil {
		t.Fatalf("rebuild pane: %v", err)
	}
	checkDoneText(t, restored, false, stopFailureBody)
}
