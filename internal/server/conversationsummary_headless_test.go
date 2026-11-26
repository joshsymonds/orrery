package server

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store"
)

// TestConversationSummaryServedHeadless stores a conversation summary for one headless session and none for another, and
// checks that ListHeadless carries the stored summary of the first and an empty one for the second.
func TestConversationSummaryServedHeadless(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "orrery.db")
	s := openHeadlessStore(t, path)
	now := time.Date(2026, time.March, 1, 12, 0, 0, 0, time.UTC)
	applyHeadless(t, s, now.Add(-time.Hour), store.EngineAdd{ID: headlessAlphaID, Dir: "/work/gamma", State: "idle"})
	applyHeadless(t, s, now.Add(-time.Hour), store.EnginePrompt{ID: headlessAlphaID, Text: labelPrompt})
	applyHeadless(t, s, now.Add(-time.Hour), store.EngineAdd{ID: headlessBetaID, Dir: "/work/delta", State: "idle"})
	applyHeadless(t, s, now.Add(-time.Hour), store.EnginePrompt{ID: headlessBetaID, Text: labelPrompt})
	const summary = "Reworking the billing rounding, with tests for the edge cases."
	if err := s.SetSessionHeadline(t.Context(), headlessAlphaID, "Billing rounding", summary, now); err != nil {
		t.Fatalf("SetSessionHeadline: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close store: %v", err)
	}

	sessions := listedSessions(t, path, now)
	if got := sessions[headlessAlphaID].GetConversationSummary(); got != summary {
		t.Fatalf("conversation summary of the stored session = %q, want %q", got, summary)
	}
	if got := sessions[headlessBetaID].GetConversationSummary(); got != "" {
		t.Fatalf("conversation summary of the session with none = %q, want empty", got)
	}
}
