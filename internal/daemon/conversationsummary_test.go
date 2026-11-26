package daemon

import (
	"testing"

	"github.com/joshsymonds/orrery/internal/protocol"
)

// TestConversationSummaryMirrorReadsOption sets the mirrored options and @orrery_conversation_summary on a pane, syncs
// it, and checks that the stored row holds the summary beside the other options, each in its own field.
func TestConversationSummaryMirrorReadsOption(t *testing.T) {
	ms := startMirrorServer(t)
	setMirrorValues(t, ms)
	const summary = "synthetic conversation summary"
	if err := ms.client.SetPaneOption(t.Context(), ms.pane, protocol.OptionConversationSummary, summary); err != nil {
		t.Fatalf("set %s: %v", protocol.OptionConversationSummary, err)
	}
	st, path := openMirrorStore(t)
	db := openMirrorDB(t, path)
	m := NewMirror(st, mirrorNow, nil)

	m.SyncPane(t.Context(), ms.server, ms.pane)

	id := mirrorOption(t, ms, protocol.OptionID)
	want := wantMirrorRow(id, "-L "+ms.server.Name, ms.pane)
	want.ConversationSummary = summary
	if rows := mirrorRows(t, db); len(rows) != 1 || rows[0] != want {
		t.Fatalf("rows after sync = %+v, want one row %+v", rows, want)
	}
}
