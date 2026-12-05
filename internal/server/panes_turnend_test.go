package server_test

import (
	"testing"
	"time"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/tmuxctl"
)

// Synthetic @orrery_id values of the turn-end fixtures. turnDoneSession went done at turnEndUnix and later went
// working again; turnOpenSession only went working.
const (
	turnDoneSession = "orrery-turn-done"
	turnOpenSession = "orrery-turn-open"
	turnEndUnix     = int64(1794301200)
)

// startTurnPane starts a session named session on a pane running longCommand, sets its @orrery_id to orreryID
// when orreryID is not empty, and returns the pane ID.
func startTurnPane(t *testing.T, tmux *tmuxctl.Client, session, orreryID string) string {
	t.Helper()
	startSession(t, tmux, session, longCommand)
	pane := paneID(t, tmux, session)
	if orreryID != "" {
		if err := tmux.SetPaneOption(t.Context(), pane, protocol.OptionID, orreryID); err != nil {
			t.Fatalf("SetPaneOption(%s, %s): %v", pane, protocol.OptionID, err)
		}
	}
	return pane
}

// TestServePanesLastTurnEnd lists the panes of the controller's node, whose stored report carries the time each pane's
// @orrery_id session last went done. The controller lists each pane's last_turn_end as its report gives it: the done
// pane answers its done time, and a pane that never went done answers 0.
func TestServePanesLastTurnEnd(t *testing.T) {
	t.Parallel()

	tmux := newTmuxServer(t)
	donePane := startTurnPane(t, tmux, "turn-done", turnDoneSession)
	openPane := startTurnPane(t, tmux, "turn-open", turnOpenSession)
	plainPane := startTurnPane(t, tmux, "turn-plain", "")
	path := seedReports(t, storedReport{
		host: routingController, heard: time.Unix(reportUnix, 0), heartbeat: &fleetv1.Heartbeat{
			Panes: []*fleetv1.HostPane{
				{Pane: &orreryv1.Pane{Id: donePane, LastTurnEnd: turnEndUnix}},
				{Pane: &orreryv1.Pane{Id: openPane}},
				{Pane: &orreryv1.Pane{Id: plainPane}},
			},
		},
	})
	listed := listPanes(t, controllerServe(t, tmux, path, nil, nil, nil))
	if len(listed) != 3 {
		t.Fatalf("got %d panes, want 3", len(listed))
	}
	ends := make(map[string]int64, len(listed))
	for _, pane := range listed {
		ends[pane.GetId()] = pane.GetLastTurnEnd()
	}
	if got := ends[donePane]; got != turnEndUnix {
		t.Errorf("done pane last_turn_end = %d, want %d", got, turnEndUnix)
	}
	if got := ends[openPane]; got != 0 {
		t.Errorf("pane without a done event last_turn_end = %d, want 0", got)
	}
	if got := ends[plainPane]; got != 0 {
		t.Errorf("pane without @orrery_id last_turn_end = %d, want 0", got)
	}
}
