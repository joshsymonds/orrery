package daemon_test

import (
	"testing"

	"github.com/joshsymonds/orrery/internal/daemon"
	"github.com/joshsymonds/orrery/internal/paneregistry"
	"github.com/joshsymonds/orrery/internal/protocol"
)

// renamedTitle is the label of a pane whose conversation the owner renamed.
const renamedTitle = "Owner chosen name"

// TestRenameConversationEndsWithClaudeSession checks that a renamed pane keeps its label while its Claude session is
// unchanged, and that an update binding a new Claude session unsets the renamed label.
func TestRenameConversationEndsWithClaudeSession(t *testing.T) {
	const (
		renamedSession = "synthetic-session-renamed"
		newSession     = "synthetic-session-after-rename"
	)
	srv := startServer(t)
	updates := make(chan daemon.PaneUpdate)
	serve(t, daemon.Config{Updates: updates})

	first := registryPaneUpdate(t, srv, paneregistry.StatusBusy, "", registryPrompt)
	first.SessionID = renamedSession
	applyUpdate(updates, first)
	if err := srv.client.SetPaneOption(t.Context(), srv.pane, protocol.OptionLabel, renamedTitle); err != nil {
		t.Fatalf("SetPaneOption(%s): %v", protocol.OptionLabel, err)
	}

	same := registryPaneUpdate(t, srv, paneregistry.StatusBusy, "", registryPrompt)
	same.SessionID = renamedSession
	applyUpdate(updates, same)
	wantOption(t, srv, protocol.OptionLabel, renamedTitle)

	next := registryPaneUpdate(t, srv, paneregistry.StatusBusy, "", registryPrompt)
	next.SessionID = newSession
	applyUpdate(updates, next)
	wantOption(t, srv, protocol.OptionLabel, "")
	wantOption(t, srv, protocol.OptionClaudeSession, newSession)
}
