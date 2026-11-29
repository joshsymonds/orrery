package state_test

import (
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/state"
)

// TestConversationSummaryUnsetOnSessionEnd checks that an unbound update unsets the pane's conversation summary, as it
// unsets the pane's other per-pane options.
func TestConversationSummaryUnsetOnSessionEnd(t *testing.T) {
	t0 := time.Unix(1700000000, 0)
	client, pane := startPane(t)
	if err := client.SetPaneOption(t.Context(), pane, protocol.OptionConversationSummary, "set"); err != nil {
		t.Fatalf("SetPaneOption(%s): %v", protocol.OptionConversationSummary, err)
	}
	if _, ok := option(t, client, pane, protocol.OptionConversationSummary); !ok {
		t.Fatalf("%s unset before the unbound update, want it set", protocol.OptionConversationSummary)
	}

	applyPane(t, client, pane, state.Pane{Unbound: true}, t0)
	wantOption(t, client, pane, protocol.OptionConversationSummary, "")
}
