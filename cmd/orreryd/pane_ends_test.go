package main

import (
	"context"
	"log/slog"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/joshsymonds/orrery/internal/deskstream"
	"github.com/joshsymonds/orrery/internal/donejudge"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/node"
	"github.com/joshsymonds/orrery/internal/notice"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/route"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/tmuxctl"
)

// The reasons a restored notice ends with, spelled as the router writes them.
const (
	reasonChanged = "changed"
	reasonSeen    = "seen"
)

// TestRestoredPaneEnds restarts orreryd while a deciding waiting notice's pane has ended. The restore ends the notice
// `changed` when the controller's node holds no such pane or holds it in another state, and `seen` when the pane was seen
// at or after the notice's time. Each ends with one line and raises no alert. A pane seen before the notice's time
// resumes.
func TestRestoredPaneEnds(t *testing.T) {
	t.Run("a pane killed while orreryd was down ends changed", endsKilledPane)
	t.Run("a pane in another state ends changed", endsOtherState)
	t.Run("a pane seen at the notice's time ends seen", endsSeenAt)
	t.Run("a pane seen after the notice's time ends seen", endsSeenAfter)
	t.Run("a pane seen before the notice's time resumes", resumesSeenBefore)
}

// startWaitingPane starts a pane that is waiting, with the text its notifications read, in the project folder under
// home. It returns the pane's server, a client for it and the pane's id.
func startWaitingPane(t *testing.T, home string) (tmuxctl.Server, *tmuxctl.Client, string) {
	t.Helper()
	server, client, pane := startPane(t, paneCwd(t, home))
	setPaneText(t, client, pane)
	setPaneState(t, client, pane, protocol.StateWaiting)
	return server, client, pane
}

// noPanes is the remotePanes of a node that holds no pane, which it does once the pane is gone.
type noPanes struct{}

// PaneSnapshot reports that the node holds no pane.
func (noPanes) PaneSnapshot(context.Context, string, string) (node.PaneSnapshot, bool, error) {
	return node.PaneSnapshot{}, false, nil
}

// panesWith returns the remotePanes that holds the controller's pane in state, seen at the unix seconds seen, or never
// seen when seen is 0.
func panesWith(state protocol.State, seen int64) remotePanes {
	snapshot := controllerSnapshot(paneTestPane, state)
	if seen != 0 {
		snapshot.Fields.Seen = strconv.FormatInt(seen, 10)
	}
	return everyHostPanes{snapshot: snapshot}
}

// restartRelay starts the controller's relay over f's inbox, with home and panes as the controller's node's snapshots.
// It attaches the router to f's store, which restores the notices stored there, and returns once they have routed.
func restartRelay(f *inboxFixture, home string, panes remotePanes) {
	hub := f.routeRelay(f.clock, &relay{
		orrery: paneHost, home: home, logger: slog.New(slog.DiscardHandler),
		judge: donejudge.New(&paneJudgeCaller{}, nil), reads: newReadTimes(), views: newDoneViews(), panes: panes,
	})
	hub.hostFiles.set(hostexec.Map{paneHost: hostexec.NewLocal()})
	hub.router.Attach(f.t.Context(), f.store)
	hub.router.Wait()
}

// restartDeciding stores the row that the controller's node's transition leaves for a deciding waiting notice on the
// controller's pane, and restarts orreryd over the store with panes as the node's snapshots. It returns the inbox the
// restart ran in, whose clock reads the restart's time.
func restartDeciding(t *testing.T, home string, panes remotePanes) *inboxFixture {
	t.Helper()
	transition := controllerTransition(paneTestPane, protocol.StateWaiting, filepath.Join(home, paneProject),
		paneWaitingHook)
	path := filepath.Join(t.TempDir(), "orrery.db")
	s := openPaneStore(t, path)
	if err := s.PutNotice(t.Context(), paneRow(protocol.StateWaiting, phaseDeciding,
		dueAt(paneClock, 0), sourceOf(t, transition))); err != nil {
		t.Fatalf("put deciding row: %v", err)
	}
	s = reopenPaneStore(t, s, path)

	f := newInboxFixtureAt(t, s, paneClock+decidingRestartSecs)
	f.subscribe()
	restartRelay(f, home, panes)
	return f
}

// checkEnded asserts that the restart ended the notice on the controller's pane in reason: one line with route none, no
// alert raised or published, no desk post, and no row left.
func checkEnded(t *testing.T, f *inboxFixture, reason string) {
	t.Helper()
	restartAt := paneClock + decidingRestartSecs
	key := notice.Key{Pane: paneTestPane, Host: paneHost}
	f.clock.check(t, []route.Line{viewLine(key, restartAt, route.None, reason)}, nil, nil)
	if open := f.openAlerts(); len(open) != 0 {
		t.Errorf("open alerts = %+v, want none", open)
	}
	f.wantPublishes()
	checkRows(t, f.store)
}

// endsKilledPane restarts orreryd after the pane was killed: the node no longer holds it.
func endsKilledPane(t *testing.T) {
	f := restartDeciding(t, t.TempDir(), noPanes{})
	checkEnded(t, f, reasonChanged)
}

// endsOtherState restarts orreryd after the pane moved on from waiting to working.
func endsOtherState(t *testing.T) {
	f := restartDeciding(t, t.TempDir(), panesWith(protocol.StateWorking, 0))
	checkEnded(t, f, reasonChanged)
}

// endsSeenAt restarts orreryd after the pane was seen at the notice's time.
func endsSeenAt(t *testing.T) {
	f := restartDeciding(t, t.TempDir(), panesWith(protocol.StateWaiting, paneClock))
	checkEnded(t, f, reasonSeen)
}

// endsSeenAfter restarts orreryd after the pane was seen a second after the notice's time.
func endsSeenAfter(t *testing.T) {
	f := restartDeciding(t, t.TempDir(), panesWith(protocol.StateWaiting, paneClock+1))
	checkEnded(t, f, reasonSeen)
}

// resumesSeenBefore restarts orreryd after the pane was seen a second before the notice's time. The notice resumes as
// it does when its pane was never seen: it is decided away and raised as an alert, which is posted to the desk and
// published once.
func resumesSeenBefore(t *testing.T) {
	f := restartDeciding(t, t.TempDir(), panesWith(protocol.StateWaiting, paneClock-1))
	restartAt := paneClock + decidingRestartSecs
	key := notice.Key{Pane: paneTestPane, Host: paneHost}
	f.clock.check(t,
		[]route.Line{viewLine(key, restartAt, route.Inbox, reasonRaised)},
		[]deskstream.Notice{expectedPost(protocol.StateWaiting, paneQuestion)},
		nil)
	ids := f.openAlertIDs(store.NoticeHistoryKey(key))
	if len(ids) != 1 {
		t.Fatalf("open alerts of the pane = %v, want one", ids)
	}
	f.wantQueuedOnce(ids[0])
	wantPublished(t, f, noticeHostPush{
		host: paneHost, pane: paneTestPane, project: paneProject, state: protocol.StateWaiting,
		summary: paneSummary, label: paneLabel, question: paneQuestion,
	})
	checkRows(t, f.store)
}
