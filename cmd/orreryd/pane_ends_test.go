package main

import (
	"context"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/joshsymonds/orrery/internal/deskstream"
	"github.com/joshsymonds/orrery/internal/node"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/push"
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
// at or after the notice's time. Each ends with one line and sends nothing. A pane seen before the notice's time resumes.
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

// restartDeciding stores the row that the controller's node's transition leaves for a deciding waiting notice on the
// controller's pane, and restarts orreryd over the store with panes as the node's snapshots. It returns the store and
// the sinks the restart wrote to.
func restartDeciding(t *testing.T, home string, panes remotePanes) (*store.Store, *paneSinks) {
	t.Helper()
	transition := controllerTransition(paneTestPane, protocol.StateWaiting, filepath.Join(home, paneProject),
		paneWaitingHook)
	path := filepath.Join(t.TempDir(), "orrery.db")
	s := openPaneStore(t, path)
	if err := s.PutNotice(t.Context(), paneRow(paneTestPane, protocol.StateWaiting, phaseDeciding,
		dueAt(paneClock, 0), sourceOf(t, transition))); err != nil {
		t.Fatalf("put deciding row: %v", err)
	}
	s = reopenPaneStore(t, s, path)

	sinks := newPaneSinks(paneClock+decidingRestartSecs, false)
	hub := startProcess(t, sinks, s, home, &paneJudgeCaller{}, nil, panes)
	t.Cleanup(hub.router.Close)
	hub.router.Wait()
	return s, sinks
}

// checkEnded asserts that the restart ended the notice on the controller's pane in reason: one line with route none, no
// desk post or phone push, and no row left.
func checkEnded(t *testing.T, s *store.Store, sinks *paneSinks, reason string) {
	t.Helper()
	restartAt := paneClock + decidingRestartSecs
	sinks.check(t,
		[]route.Line{expectedLine(restartAt, paneTestPane, protocol.StateWaiting, route.None, reason)},
		nil,
		nil)
	checkRows(t, s)
}

// endsKilledPane restarts orreryd after the pane was killed: the node no longer holds it.
func endsKilledPane(t *testing.T) {
	s, sinks := restartDeciding(t, t.TempDir(), noPanes{})
	checkEnded(t, s, sinks, reasonChanged)
}

// endsOtherState restarts orreryd after the pane moved on from waiting to working.
func endsOtherState(t *testing.T) {
	s, sinks := restartDeciding(t, t.TempDir(), panesWith(protocol.StateWorking, 0))
	checkEnded(t, s, sinks, reasonChanged)
}

// endsSeenAt restarts orreryd after the pane was seen at the notice's time.
func endsSeenAt(t *testing.T) {
	s, sinks := restartDeciding(t, t.TempDir(), panesWith(protocol.StateWaiting, paneClock))
	checkEnded(t, s, sinks, reasonSeen)
}

// endsSeenAfter restarts orreryd after the pane was seen a second after the notice's time.
func endsSeenAfter(t *testing.T) {
	s, sinks := restartDeciding(t, t.TempDir(), panesWith(protocol.StateWaiting, paneClock+1))
	checkEnded(t, s, sinks, reasonSeen)
}

// resumesSeenBefore restarts orreryd after the pane was seen a second before the notice's time. The notice resumes as
// it does when its pane was never seen: it is decided away and goes to the desk and the phone.
func resumesSeenBefore(t *testing.T) {
	s, sinks := restartDeciding(t, t.TempDir(), panesWith(protocol.StateWaiting, paneClock-1))
	restartAt := paneClock + decidingRestartSecs
	sinks.check(t,
		[]route.Line{expectedLine(restartAt, paneTestPane, protocol.StateWaiting, route.DeskPhone, reasonAway)},
		[]deskstream.Notice{expectedPost(protocol.StateWaiting, paneQuestion)},
		[]push.Notification{expectedPush(protocol.StateWaiting)})
	sinks.publish()
	checkRows(t, s)
}
