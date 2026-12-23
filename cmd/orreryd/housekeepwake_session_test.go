package main

import (
	"context"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/exectest"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/waittest"
)

// Synthetic values only. The session, its dir and the title and headline the fake claude answers are invented.
const (
	housekeepSessionID  = "housekeep-session"
	housekeepSessionDir = "/work/housekeep-session"
	housekeepWakeHost   = "housekeep-host"
	housekeepWakeStamp  = 1_700_000_000
	// The fake returns only the fields in the requested housekeeping schema.
	housekeepFakeScript = `#!/bin/sh
cat > /dev/null
while [ "$#" -gt 1 ] && [ "$1" != --json-schema ]; do shift; done
[ "$1" = --json-schema ] || exit 1
case "$2" in
  *'"headline"'*) reply='{"headline":"Housekeep headline.","summary":"Session summary."}' ;;
  *'"title"'*) reply='{"title":"Housekeep title."}' ;;
  *) exit 1 ;;
esac
printf '{"type":"result","subtype":"success","is_error":false,"structured_output":%s}\n' "$reply"
`
)

// housekeepClaude writes the fake claude into a directory of its own and returns its path.
func housekeepClaude(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "claude")
	exectest.WriteFile(t, path, []byte(housekeepFakeScript), 0o700)
	return path
}

// startHousekeepHost starts a --sessions host over st whose claude is claude, and stops it at cleanup. No session is
// started, so claude runs only for the titles and the headlines.
func startHousekeepHost(t *testing.T, st *store.Store, getenv func(string) string, claude string) {
	t.Helper()
	opts := options{
		socket:       filepath.Join(t.TempDir(), "orreryd.sock"),
		claude:       claude,
		sessionShell: testShell(t),
	}
	opts.fleet = controllerNodeFleet(t, st, housekeepWakeHost, opts, getenv)
	host, err := startSessions(
		t.Context(), opts, housekeepWakeHost, st, &recordingRouter{}, slog.New(slog.DiscardHandler), getenv)
	if err != nil {
		t.Fatalf("startSessions: %v", err)
	}
	t.Cleanup(func() {
		if err := host.stop(); err != nil {
			t.Errorf("stop sessions: %v", err)
		}
	})
}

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

// TestHousekeepWakeSessionsHostTitlesAndHeadlinesASession checks that a --sessions host titles and headlines a headless
// session the store records, without any call to Wake: the store's hooks wake the titles on turn end and the
// headlines on the turn end. The waits poll the store, since the title and the headline are written by the host's own
// goroutines.
func TestHousekeepWakeSessionsHostTitlesAndHeadlinesASession(t *testing.T) {
	t.Parallel()
	st, getenv := openSessionStore(t)
	startHousekeepHost(t, st, getenv, housekeepClaude(t))

	if err := st.ApplyEngine(t.Context(), []store.EngineOp{
		store.EngineAdd{ID: housekeepSessionID, Dir: housekeepSessionDir, State: "idle"},
		store.EnginePrompt{ID: housekeepSessionID, Text: "Plan the housekeeping wake."},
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
	if row.Title != "Housekeep title." || row.Headline != "Housekeep headline." {
		t.Fatalf("title and headline = %q and %q, want the fake's", row.Title, row.Headline)
	}
}
