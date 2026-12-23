package store_test

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/store/pgtest"
	"github.com/joshsymonds/orrery/internal/storetest"
)

// openUsageStore seeds a migrated store file at a fresh path. It returns the path and a raw handle that inserts the
// invented rows of a test into the file.
func openUsageStore(t *testing.T) (*sql.DB, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "orrery.db")
	storetest.Seed(t, path)
	raw := pgtest.Admin(t, path)
	t.Cleanup(func() {
		if err := raw.Close(); err != nil {
			t.Errorf("close raw handle: %v", err)
		}
	})
	return raw, path
}

// execUsageRow runs one insert of an invented row on raw.
func execUsageRow(t *testing.T, raw *sql.DB, query string, args ...any) {
	t.Helper()
	pgtest.Exec(t, raw, query, args...)
}

// insertUsageSession inserts a sessions row with id, of kind, whose claude session is claude.
func insertUsageSession(t *testing.T, raw *sql.DB, id, kind, claude string) {
	t.Helper()
	execUsageRow(t, raw, `INSERT INTO sessions (id, server, pane, kind, claude_session) VALUES ($1, '', '', $2, $3)`,
		id, kind, claude)
}

// insertUsageStep inserts a steps row with id.
func insertUsageStep(t *testing.T, raw *sql.DB, id string) {
	t.Helper()
	execUsageRow(t, raw, `INSERT INTO steps (id, agent, prompt, output_schema, workspace, revision, worktree,
		done_value, read_only, owned, started, checks, result, status, end_value, reason, ended)
		VALUES ($1, 'haiku', 'Do the task', '{}', '/work/ws', 'abc1234', '/work/wt', 'done', FALSE, '[]',
		1700000000, '[]', '{}', 'passed', '', '', 1700000600)`, id)
}

// TestStoreSessionUses reads what each orrery session that carries a Claude session was: a step with its agent, an
// engine and a pane session. A Claude session no session carries has no entry, and an empty or repeated id is read
// once at most.
func TestStoreSessionUses(t *testing.T) {
	raw, path := openUsageStore(t)
	insertUsageSession(t, raw, "uses-step", store.KindStep, "uses-claude-step")
	insertUsageStep(t, raw, "uses-step")
	execUsageRow(t, raw, `UPDATE steps SET agent = 'synthetic-reviewer' WHERE id = 'uses-step'`)
	insertUsageSession(t, raw, "uses-engine", store.KindEngine, "uses-claude-engine")
	insertUsageSession(t, raw, "uses-pane", "", "uses-claude-pane")
	// Two sessions carry one Claude session: the one with the least id answers.
	insertUsageSession(t, raw, "uses-shared-b", store.KindEngine, "uses-claude-shared")
	insertUsageSession(t, raw, "uses-shared-a", "", "uses-claude-shared")

	got, err := store.NewReader(path).SessionUses(context.Background(), []string{
		"uses-claude-step", "uses-claude-engine", "uses-claude-pane", "uses-claude-shared", "uses-claude-outside", "",
		"uses-claude-step",
	})
	if err != nil {
		t.Fatalf("SessionUses: %v", err)
	}
	want := map[string]store.SessionUse{
		"uses-claude-step":   {Kind: store.KindStep, Agent: "synthetic-reviewer"},
		"uses-claude-engine": {Kind: store.KindEngine},
		"uses-claude-pane":   {Kind: ""},
		"uses-claude-shared": {Kind: ""},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("SessionUses = %+v, want %+v", got, want)
	}
}

// TestStoreClaudeSessionReadsChunk reads more Claude sessions than one IN list binds, through SessionUses, and
// finds each one's session, the last as well as the first.
func TestStoreClaudeSessionReadsChunk(t *testing.T) {
	raw, path := openUsageStore(t)
	const n = 1201
	ids := make([]string, 0, n)
	for i := range n {
		id := fmt.Sprintf("chunk-step-%04d", i)
		claude := fmt.Sprintf("chunk-claude-%04d", i)
		insertUsageSession(t, raw, id, store.KindStep, claude)
		insertUsageStep(t, raw, id)
		ids = append(ids, claude)
	}
	reader := store.NewReader(path)

	uses, err := reader.SessionUses(context.Background(), ids)
	if err != nil {
		t.Fatalf("SessionUses: %v", err)
	}
	if len(uses) != n {
		t.Errorf("SessionUses answered %d Claude sessions, want %d", len(uses), n)
	}
	for _, claude := range []string{ids[0], ids[n-1]} {
		if use := uses[claude]; use.Kind != store.KindStep || use.Agent != "haiku" {
			t.Errorf("SessionUses[%s] = %+v, want a haiku step", claude, use)
		}
	}
}

// sessionClaudeOf reads SessionClaude of id in the store file at path and fails on an error.
func sessionClaudeOf(t *testing.T, path, id string) (string, bool) {
	t.Helper()
	claude, found, err := store.NewReader(path).SessionClaude(context.Background(), id)
	if err != nil {
		t.Fatalf("SessionClaude(%s): %v", id, err)
	}
	return claude, found
}

func TestStoreSessionClaude(t *testing.T) {
	t.Parallel()

	t.Run("a pane session is found with its Claude session", func(t *testing.T) {
		t.Parallel()
		raw, path := openUsageStore(t)
		insertUsageSession(t, raw, "pane-1", "", "claude-pane")

		claude, found := sessionClaudeOf(t, path, "pane-1")
		if !found || claude != "claude-pane" {
			t.Errorf("SessionClaude(pane-1) = %q, %v; want %q, true", claude, found, "claude-pane")
		}
	})

	t.Run("an engine session is found with its Claude session", func(t *testing.T) {
		t.Parallel()
		raw, path := openUsageStore(t)
		insertUsageSession(t, raw, "engine-1", store.KindEngine, "claude-engine")

		claude, found := sessionClaudeOf(t, path, "engine-1")
		if !found || claude != "claude-engine" {
			t.Errorf("SessionClaude(engine-1) = %q, %v; want %q, true", claude, found, "claude-engine")
		}
	})

	t.Run("a step session is found with its Claude session", func(t *testing.T) {
		t.Parallel()
		raw, path := openUsageStore(t)
		insertUsageSession(t, raw, "step-1", store.KindStep, "claude-step")

		claude, found := sessionClaudeOf(t, path, "step-1")
		if !found || claude != "claude-step" {
			t.Errorf("SessionClaude(step-1) = %q, %v; want %q, true", claude, found, "claude-step")
		}
	})

	t.Run("a session with no Claude session is found with an empty one", func(t *testing.T) {
		t.Parallel()
		raw, path := openUsageStore(t)
		insertUsageSession(t, raw, "pane-1", "", "")

		claude, found := sessionClaudeOf(t, path, "pane-1")
		if !found || claude != "" {
			t.Errorf("SessionClaude(pane-1) = %q, %v; want \"\", true", claude, found)
		}
	})

	t.Run("an unknown id is not found", func(t *testing.T) {
		t.Parallel()
		raw, path := openUsageStore(t)
		insertUsageSession(t, raw, "pane-1", "", "claude-pane")

		claude, found := sessionClaudeOf(t, path, "missing")
		if found || claude != "" {
			t.Errorf("SessionClaude(missing) = %q, %v; want \"\", false", claude, found)
		}
	})
}
