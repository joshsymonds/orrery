package summary_test

import (
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/protocol"
)

// renamedLabel is the label of a pane whose conversation the owner renamed.
const renamedLabel = "Owner chosen name"

// TestRenameConversationSummarizerKeeps checks that a fresh summarizer over a pane the owner renamed asks for no label,
// leaves the renamed label as it is, and still writes the summary.
func TestRenameConversationSummarizerKeeps(t *testing.T) {
	r := newRig(t, nil, 0)
	r.setOption(t, protocol.OptionLabel, renamedLabel)
	r.place(t, "reply", "summary: kept summary\nlabel: model label\n")
	r.s.Request(t.Context(), exampleRequest(r.pane, true, exampleTranscript(t, 1), "Example message 1"))
	waitIdle(t, r.s)

	got := onlyCall(t, r.bin)
	if strings.Contains(got.stdin, labelMarker) {
		t.Fatalf("stdin asks for a label of a renamed pane: %q", got.stdin)
	}
	if label := r.option(t, protocol.OptionLabel); label != renamedLabel {
		t.Fatalf("%s = %q, want the owner's %q", protocol.OptionLabel, label, renamedLabel)
	}
	if summary := r.option(t, protocol.OptionSummary); summary != "kept summary" {
		t.Fatalf("%s = %q, want %q", protocol.OptionSummary, summary, "kept summary")
	}
}
