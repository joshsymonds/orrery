package main

import (
	"context"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/waittest"
)

const (
	housekeepSessionID  = "housekeep-session"
	housekeepSessionDir = "/work/housekeep-session"
)

// housekeepSessionRow returns the headless row of the test session as the store's reader reads it at path. It returns
// false when the read fails or the session is not listed.
func housekeepSessionRow(ctx context.Context, path string) (store.HeadlessRow, bool) {
	rows, err := store.NewReader(path).HeadlessSessions(ctx, 0)
	if err != nil {
		return store.HeadlessRow{}, false
	}
	for _, row := range rows {
		if row.ID == housekeepSessionID {
			return row, true
		}
	}
	return store.HeadlessRow{}, false
}

// A committed turn wakes both workers. The first prompt supplies the title,
// and the first line of the assistant reply supplies the headline.
func TestHousekeepWakeSessionsHostTitlesAndHeadlinesASession(t *testing.T) {
	t.Parallel()
	st, getenv := openLimitStore(t)
	startHousekeepHost(t, st, getenv, housekeepClaude(t))

	if err := st.ApplyEngine(t.Context(), []store.EngineOp{
		store.EngineAdd{ID: housekeepSessionID, Dir: housekeepSessionDir, State: "idle"},
		store.EnginePrompt{ID: housekeepSessionID, Text: "Plan the housekeeping wake."},
		store.EngineBlock{
			ID: housekeepSessionID, Kind: "text", Role: "assistant", MessageID: "reply",
			Text: "Planned the wake.\nReady to test.",
		},
		store.EngineTurnEnded{
			ID: housekeepSessionID, Subtype: "success", TerminalReason: "completed", Result: "Planned.", Origin: "user",
		},
	}, time.Unix(housekeepWakeStamp, 0)); err != nil {
		t.Fatalf("ApplyEngine: %v", err)
	}

	path, err := store.Path(getenv)
	if err != nil {
		t.Fatalf("store path: %v", err)
	}
	var row store.HeadlessRow
	waittest.Until(t, nil, "the session has its title and headline", func() bool {
		var ok bool
		row, ok = housekeepSessionRow(t.Context(), path)
		return ok && row.Title != "" && row.Headline != ""
	})
	if row.Title != "Plan the housekeeping wake." || row.Headline != "Planned the wake." {
		t.Fatalf("title and headline = %q and %q, want the first prompt and reply line", row.Title, row.Headline)
	}
}
