package panehost_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/autoseen"
	"github.com/joshsymonds/orrery/internal/exectest"
	"github.com/joshsymonds/orrery/internal/node"
	"github.com/joshsymonds/orrery/internal/panehost"
	"github.com/joshsymonds/orrery/internal/paneregistry"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/tmuxctl"
)

// seenCall is one call of the Seen function a host is given: the pane it marked, and the seen time.
type seenCall struct {
	pane string
	seen int64
}

// noticeHost is a host over one test pane, with the Seen calls it makes and the events it publishes.
type noticeHost struct {
	dir        string // the session registry directory
	cwd        string // the working directory of the test session
	transcript string // the transcript of the test session
	seen       <-chan seenCall
	events     <-chan node.PaneEvent
}

// startNoticeHost runs a host over pane on server, with viewer as its auto-seen check, and watches its events. Its Seen
// sends each call to the channel that the returned host holds. Its claude is the fake one, as startSummaryHost's is.
func startNoticeHost(t *testing.T, server tmuxctl.Server, pane string, viewer autoseen.Viewer) noticeHost {
	t.Helper()
	return startNoticeHostWith(t, server, pane, viewer, installClaude(t))
}

// startNoticeHostWith is startNoticeHost with claude as the claude the host runs.
func startNoticeHostWith(
	t *testing.T,
	server tmuxctl.Server,
	pane string,
	viewer autoseen.Viewer,
	claude string,
) noticeHost {
	t.Helper()
	home := summaryHome(t)
	cwd := t.TempDir()
	writeTranscript(t, home, cwd)
	dir := t.TempDir()
	seen := make(chan seenCall, 4)
	host := runHost(t, panehost.Config{
		Name:          "synthetic-host",
		Dir:           dir,
		Home:          home,
		Proc:          fakeProc{env: tmuxEnv(server, pane)},
		DefaultServer: server,
		Ticks:         make(chan time.Time),
		Now:           fixedNow,
		Claude:        claude,
		Viewer:        viewer,
		Seen:          func(seenPane string, at int64) { seen <- seenCall{pane: seenPane, seen: at} },
	})
	events := watchEvents(t, host)
	if first := <-events; !first.Full {
		t.Fatalf("first event = %+v, want a full listing", first)
	}
	transcript := paneregistry.TranscriptPath(home, cwd, sessionID)
	return noticeHost{dir: dir, cwd: cwd, transcript: transcript, seen: seen, events: events}
}

// finish moves the test session to done: busy, which makes the pane working, then idle, which makes it done. It returns
// the transition of each of the two changes.
func (h noticeHost) finish(t *testing.T) (working, done node.PaneTransition) {
	t.Helper()
	writeSession(t, h.dir, h.cwd, paneregistry.StatusBusy)
	working = awaitTransition(h.events, protocol.StateWorking)
	writeSession(t, h.dir, h.cwd, paneregistry.StatusIdle)
	done = awaitTransition(h.events, protocol.StateDone)
	return working, done
}

// awaitTransition returns the transition of the first event that moves a pane to state. Events it passes over are
// dropped.
func awaitTransition(events <-chan node.PaneEvent, state protocol.State) node.PaneTransition {
	for event := range events {
		if event.Transition != nil && event.Transition.To == state {
			return *event.Transition
		}
	}
	return node.PaneTransition{}
}

// countingViewer returns a viewer that answers viewed and err, and counts each call in calls.
func countingViewer(calls *atomic.Int32, viewed bool, err error) autoseen.Viewer {
	return func(context.Context, *tmuxctl.Client, string, time.Time) (bool, error) {
		calls.Add(1)
		return viewed, err
	}
}

// paneOption returns the value of option on pane, and whether tmux holds it.
func paneOption(t *testing.T, server tmuxctl.Server, pane, option string) (string, bool) {
	t.Helper()
	client, err := tmuxctl.New(server)
	if err != nil {
		t.Fatalf("New(%+v): %v", server, err)
	}
	got, ok, err := client.PaneOption(t.Context(), pane, option)
	if err != nil {
		t.Fatalf("read %s: %v", option, err)
	}
	return got, ok
}

// TestPaneNoticesEveryHostNodeReportsSeen checks that a done pane which the host's auto-seen check finds viewed is
// marked seen on the host's tmux, and that Seen is called with the pane and the seen time. A pane the check finds not
// viewed is left unmarked, and Seen is not called.
func TestPaneNoticesEveryHostNodeReportsSeen(t *testing.T) {
	t.Run("viewed", func(t *testing.T) {
		server, pane := startServer(t)
		var calls atomic.Int32
		host := startNoticeHost(t, server, pane, countingViewer(&calls, true, nil))
		host.finish(t)

		select {
		case got := <-host.seen:
			if want := (seenCall{pane: pane, seen: fixedNow().Unix()}); got != want {
				t.Errorf("Seen got %+v, want %+v", got, want)
			}
		default:
			t.Fatal("Seen was not called for a done pane the check finds viewed")
		}
		if got, ok := paneOption(t, server, pane, protocol.OptionSeen); !ok || got != "1" {
			t.Errorf("%s on the host's pane = %q (set %v), want %q", protocol.OptionSeen, got, ok, "1")
		}
	})
	t.Run("not viewed", func(t *testing.T) {
		server, pane := startServer(t)
		var calls atomic.Int32
		host := startNoticeHost(t, server, pane, countingViewer(&calls, false, nil))
		host.finish(t)

		select {
		case got := <-host.seen:
			t.Fatalf("Seen got %+v for a done pane the check finds not viewed, want no call", got)
		default:
		}
		if got, ok := paneOption(t, server, pane, protocol.OptionSeen); ok {
			t.Errorf("%s on the host's pane = %q, want it unset", protocol.OptionSeen, got)
		}
	})
}

// TestPaneNoticesEveryHostNodeDoneView checks the reading that a done transition carries: Viewed says whether the
// auto-seen check found the pane viewed, and ViewError says why the check failed. The check runs once per done, and a
// working transition carries neither.
func TestPaneNoticesEveryHostNodeDoneView(t *testing.T) {
	t.Run("viewed", func(t *testing.T) {
		server, pane := startServer(t)
		var calls atomic.Int32
		host := startNoticeHost(t, server, pane, countingViewer(&calls, true, nil))
		working, done := host.finish(t)

		if !done.Viewed || done.ViewError != "" {
			t.Errorf("done transition viewed = %v, view error %q, want viewed with no error",
				done.Viewed, done.ViewError)
		}
		if working.Viewed || working.ViewError != "" {
			t.Errorf("working transition viewed = %v, view error %q, want neither", working.Viewed, working.ViewError)
		}
		if got := calls.Load(); got != 1 {
			t.Errorf("the check ran %d times, want once, for the one done", got)
		}
	})
	t.Run("not viewed", func(t *testing.T) {
		server, pane := startServer(t)
		var calls atomic.Int32
		host := startNoticeHost(t, server, pane, countingViewer(&calls, false, nil))
		_, done := host.finish(t)

		if done.Viewed || done.ViewError != "" {
			t.Errorf("done transition viewed = %v, view error %q, want not viewed with no error",
				done.Viewed, done.ViewError)
		}
	})
	t.Run("viewer fails", func(t *testing.T) {
		server, pane := startServer(t)
		var calls atomic.Int32
		viewErr := errors.New("client list refused")
		host := startNoticeHost(t, server, pane, countingViewer(&calls, false, viewErr))
		working, done := host.finish(t)

		if done.Viewed || !strings.Contains(done.ViewError, viewErr.Error()) {
			t.Errorf("done transition viewed = %v, view error %q, want not viewed with the viewer's error",
				done.Viewed, done.ViewError)
		}
		if working.Viewed || working.ViewError != "" {
			t.Errorf("working transition viewed = %v, view error %q, want neither", working.Viewed, working.ViewError)
		}
		if got, ok := paneOption(t, server, pane, protocol.OptionSeen); ok {
			t.Errorf("%s on the host's pane = %q, want it unset when the check fails", protocol.OptionSeen, got)
		}
	})
}

// holdRuns makes the fake claude hold each of its runs for as long as the file it returns exists, so the test decides
// when the runs finish. The file is beside claude, where the fake reads it.
func holdRuns(t *testing.T, claude string) string {
	t.Helper()
	hold := filepath.Join(filepath.Dir(claude), "hold")
	exectest.WriteFile(t, hold, nil, 0o600)
	return hold
}

// nextEvent returns the next event of events, and fails the test if events has ended.
func nextEvent(t *testing.T, events <-chan node.PaneEvent) node.PaneEvent {
	t.Helper()
	event, ok := <-events
	if !ok {
		t.Fatal("events ended")
	}
	return event
}

// TestPaneNoticesEveryHostNodeDoneAwaitsSummary checks that a pane's done transition waits for the Stop summary of its
// turn, on every host: while the summary runs, the done is not published, and once the run has written the summary the
// done carries it. A state-changing update of the pane releases a held done ahead of its own event.
func TestPaneNoticesEveryHostNodeDoneAwaitsSummary(t *testing.T) {
	t.Run("summary written", func(t *testing.T) {
		server, pane := startServer(t)
		claude := installClaude(t)
		hold := holdRuns(t, claude)
		var calls atomic.Int32
		host := startNoticeHostWith(t, server, pane, countingViewer(&calls, false, nil), claude)
		writeSession(t, host.dir, host.cwd, paneregistry.StatusBusy)
		awaitTransition(host.events, protocol.StateWorking)
		writeSession(t, host.dir, host.cwd, paneregistry.StatusIdle)
		if event := nextEvent(t, host.events); event.Transition != nil || event.Pane == nil {
			t.Fatalf(
				"event after idle = %+v, want the pane's snapshot with no transition while its summary runs",
				event,
			)
		}
		if err := os.Remove(hold); err != nil {
			t.Fatal(err)
		}
		done := waitEvent(host.events, transitionTo(protocol.StateDone))
		if done.Transition == nil {
			t.Fatal("no done transition after the summary run finished")
		}
		if !summarized(done) {
			t.Fatalf("done event = %+v, want the summary and label the run wrote", done)
		}
	})
	t.Run("update flushes", func(t *testing.T) {
		server, pane := startServer(t)
		claude := installClaude(t)
		hold := holdRuns(t, claude)
		var calls atomic.Int32
		host := startNoticeHostWith(t, server, pane, countingViewer(&calls, false, nil), claude)
		writeSession(t, host.dir, host.cwd, paneregistry.StatusBusy)
		awaitTransition(host.events, protocol.StateWorking)
		writeSession(t, host.dir, host.cwd, paneregistry.StatusIdle)
		if event := nextEvent(t, host.events); event.Transition != nil {
			t.Fatalf("event after idle = %+v, want no transition while the done is held", event)
		}
		writeSession(t, host.dir, host.cwd, paneregistry.StatusBusy)
		if first := nextEvent(t, host.events); first.Transition == nil || first.Transition.To != protocol.StateDone {
			t.Fatalf("first event after the update = %+v, want the held done ahead of it", first)
		}
		if second := nextEvent(
			t,
			host.events,
		); second.Transition == nil ||
			second.Transition.To != protocol.StateWorking {
			t.Fatalf("second event = %+v, want the update's working transition", second)
		}
		if err := os.Remove(hold); err != nil {
			t.Fatal(err)
		}
	})
}

// TestPaneNoticesEveryHostStopFailurePublishesAtOnce checks that a done from a StopFailure is published at once, and is not
// held for its Stop summary: its notice names the API error and reads no summary. The summary run is held, so only a hold
// would keep the done back.
func TestPaneNoticesEveryHostStopFailurePublishesAtOnce(t *testing.T) {
	server, pane := startServer(t)
	claude := installClaude(t)
	hold := holdRuns(t, claude)
	var calls atomic.Int32
	host := startNoticeHostWith(t, server, pane, countingViewer(&calls, false, nil), claude)
	t.Cleanup(func() { _ = os.Remove(hold) })
	writeSession(t, host.dir, host.cwd, paneregistry.StatusBusy)
	awaitTransition(host.events, protocol.StateWorking)
	appendAPIError(t, host.transcript)
	if after := nextEvent(t, host.events); after.Pane == nil || after.Transition != nil {
		t.Fatalf("event after the error line = %+v, want the pane snapshot", after)
	}
	writeSession(t, host.dir, host.cwd, paneregistry.StatusIdle)
	if first := nextEvent(t, host.events); first.Transition == nil || first.Transition.To != protocol.StateDone {
		t.Fatalf("first event after idle = %+v, want the StopFailure's done transition at once", first)
	} else if !first.Transition.Failed || first.Transition.APIError != "rate_limit" {
		t.Errorf("done transition failed = %v, API error %q, want the StopFailure's rate_limit",
			first.Transition.Failed, first.Transition.APIError)
	}
}

// appendAPIError appends to the transcript at path an assistant line that is an API error, so the pane's turn ends in one.
func appendAPIError(t *testing.T, path string) {
	t.Helper()
	line := `{"type":"assistant","isApiErrorMessage":true,"error":"rate_limit",` +
		`"message":{"role":"assistant","content":[{"type":"text","text":"API Error"}]}}` + "\n"
	file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatalf("open transcript: %v", err)
	}
	if _, err := file.WriteString(line); err != nil {
		t.Fatalf("append API error: %v", err)
	}
	if err := file.Close(); err != nil {
		t.Fatalf("close transcript: %v", err)
	}
}
