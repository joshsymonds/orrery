package daemon_test

import (
	"testing"

	"github.com/joshsymonds/orrery/internal/daemon"
	"github.com/joshsymonds/orrery/internal/paneregistry"
	"github.com/joshsymonds/orrery/internal/protocol"
)

// TestTitleWrittenOnceNewClaudeSessionEndsRenameConversation checks that an update binding a Claude session other than
// the pane's unsets the pane's label and conversation summary, and that an update with the same session id unsets
// neither. A renamed label is the label it holds, so a new Claude session ends a rename as it ends a model title.
func TestTitleWrittenOnceNewClaudeSessionEndsRenameConversation(t *testing.T) {
	const (
		heldSession = "synthetic-session-titled"
		newSession  = "synthetic-session-new"
	)
	srv := startServer(t)
	updates := make(chan daemon.PaneUpdate)
	serve(t, daemon.Config{Updates: updates})

	first := registryPaneUpdate(t, srv, paneregistry.StatusBusy, "", registryPrompt)
	first.SessionID = heldSession
	applyUpdate(updates, first)
	for name, value := range map[string]string{
		protocol.OptionLabel:               "held label",
		protocol.OptionConversationSummary: "held conversation summary",
	} {
		if err := srv.client.SetPaneOption(t.Context(), srv.pane, name, value); err != nil {
			t.Fatalf("SetPaneOption(%s): %v", name, err)
		}
	}

	same := registryPaneUpdate(t, srv, paneregistry.StatusBusy, "", registryPrompt)
	same.SessionID = heldSession
	applyUpdate(updates, same)
	wantOption(t, srv, protocol.OptionLabel, "held label")
	wantOption(t, srv, protocol.OptionConversationSummary, "held conversation summary")

	next := registryPaneUpdate(t, srv, paneregistry.StatusBusy, "", registryPrompt)
	next.SessionID = newSession
	applyUpdate(updates, next)
	wantOption(t, srv, protocol.OptionLabel, "")
	wantOption(t, srv, protocol.OptionConversationSummary, "")
	wantOption(t, srv, protocol.OptionClaudeSession, newSession)
}
