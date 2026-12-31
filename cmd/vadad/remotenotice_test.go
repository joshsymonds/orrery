package main

import (
	"testing"

	"github.com/joshsymonds/vada/internal/alertinbox"
	"github.com/joshsymonds/vada/internal/protocol"
)

func TestRemoteLivePaneNotice(t *testing.T) {
	t.Parallel()
	snapshot := controllerSnapshot(paneTestPane, protocol.StateDone)
	snapshot.ID = ""
	snapshot.Fields.ClaudeSession = "first"
	snapshot.Fields.Changed = "10"
	transition := controllerTransition(paneTestPane, protocol.StateDone, paneCwd(t, t.TempDir()), stopHook)
	n := stopRelay().remoteNotice(t.Context(), transition, snapshot)
	if !alertinbox.LivePaneTarget(n.Key, "first", 10).Matches(n.AlertID) ||
		alertinbox.LivePaneTarget(n.Key, "next", 10).Matches(n.AlertID) {
		t.Fatalf("wrong live guard on %s", n.AlertID)
	}
}
