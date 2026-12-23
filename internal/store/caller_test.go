package store_test

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

// openCallerStore opens a migrated store file and returns the store and the path of its file.
func openCallerStore(t *testing.T) (*store.Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "orrery.db")
	storetest.Seed(t, path)
	s, err := store.Open(context.Background(), path, store.NoSync())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	return s, path
}

// TestCallerSessionResolvesToItsRow resolves callers against a pane's row and an engine's row: a session id and a pane
// each resolve to their own row, and a caller that names neither, or one with no row, resolves to none.
func TestCallerSessionResolvesToItsRow(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openCallerStore(t)
	// The engine row has an empty server and pane, so a caller naming neither must not resolve to it.
	addCallerEngines(t, s, "engine-1")
	if err := s.SyncPane(ctx, "-L orrery", store.Pane{ID: "orrery-1", Pane: "%1"}, callerStart()); err != nil {
		t.Fatalf("SyncPane: %v", err)
	}

	for name, tc := range map[string]struct {
		caller store.Caller
		want   string
	}{
		"a session id":                {store.Caller{Session: "engine-1"}, "engine-1"},
		"a pane":                      {store.Caller{Server: "-L orrery", Pane: "%1"}, "orrery-1"},
		"a pane with no row":          {store.Caller{Server: "-L orrery", Pane: "%9"}, ""},
		"a pane on another tmux":      {store.Caller{Server: "-L other", Pane: "%1"}, ""},
		"no session, server, or pane": {store.Caller{}, ""},
		"a session id with no row":    {store.Caller{Session: "orrery-9"}, ""},
	} {
		got, found, err := s.CallerSession(ctx, tc.caller)
		if err != nil {
			t.Fatalf("CallerSession by %s: %v", name, err)
		}
		if got != tc.want || found != (tc.want != "") {
			t.Errorf("CallerSession by %s = %q, %t, want %q, %t", name, got, found, tc.want, tc.want != "")
		}
	}
}
