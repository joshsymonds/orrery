package enginehost

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// TestTitleWrittenOnceHeadless checks that a headless session is titled once, from its first prompt. A later wake makes
// no title call, and a later start, a full pass over the untitled sessions, makes none either, so the title stays.
func TestTitleWrittenOnceHeadless(t *testing.T) {
	t.Parallel()
	st := &titleFakeStore{untitled: []store.UntitledSession{
		{ID: "e-once", Dir: "/work/once", FirstPrompt: "add retries to the sync loop"},
	}}
	haiku := &titleFakeHaiku{reply: json.RawMessage(`{"title":"Sync retries"}`)}

	loop := startTitleLoop(t, st, haiku)
	if got := haiku.calls(); got != 1 {
		t.Fatalf("calls after start = %d, want 1", got)
	}
	if input := haiku.lastInput(); !strings.Contains(input, "add retries to the sync loop") {
		t.Fatalf("input = %q, want the first prompt", input)
	}
	if got := st.titleOf("e-once"); got != "Sync retries" {
		t.Fatalf("title after start = %q, want %q", got, "Sync retries")
	}
	loop.wake("e-once")
	if got := haiku.calls(); got != 1 {
		t.Fatalf("calls after a wake = %d, want still 1", got)
	}
	loop.stop()

	later := &titleFakeHaiku{reply: json.RawMessage(`{"title":"Another title"}`)}
	startTitleLoop(t, st, later)
	if got := later.calls(); got != 0 {
		t.Fatalf("calls of a later full pass = %d, want 0 for a titled session", got)
	}
	if got := st.titleOf("e-once"); got != "Sync retries" {
		t.Fatalf("title after a later full pass = %q, want it unchanged", got)
	}
}
