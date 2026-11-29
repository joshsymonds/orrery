package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

// servedPaneStarted returns the started time the reader serves for the pane row id of the store at path.
func servedPaneStarted(t *testing.T, path, id string) int64 {
	t.Helper()
	for _, row := range snapshotOf(t, NewReader(path)).Sessions {
		if row.ID == id {
			return row.Started
		}
	}
	t.Fatalf("no pane row %s in the snapshot", id)
	return 0
}

func TestInboxOrderHoldsPaneStart(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "orrery.db")
	s := openWriterAt(t, path)
	t1 := time.Unix(1_700_000_000, 0)

	pane := Pane{ID: "orrery-1", Pane: "%1", Fields: Fields{State: "working"}}
	if err := s.SyncPane(ctx, "-L a", pane, t1); err != nil {
		t.Fatalf("SyncPane first: %v", err)
	}
	if got := servedPaneStarted(t, path, "orrery-1"); got != t1.Unix() {
		t.Fatalf("started after the first sync: got %d, want %d", got, t1.Unix())
	}

	// State and other field changes at later times leave the start at t1.
	pane.Fields = Fields{State: "waiting", Question: "deploy?", Label: "api"}
	if err := s.SyncPane(ctx, "-L a", pane, t1.Add(time.Hour)); err != nil {
		t.Fatalf("SyncPane waiting: %v", err)
	}
	pane.Fields = Fields{State: "idle", Label: "api", Summary: "done"}
	if err := s.SyncPane(ctx, "-L a", pane, t1.Add(2*time.Hour)); err != nil {
		t.Fatalf("SyncPane idle: %v", err)
	}
	if got := servedPaneStarted(t, path, "orrery-1"); got != t1.Unix() {
		t.Fatalf("started after later changes: got %d, want %d", got, t1.Unix())
	}

	// A second store over the same file syncing the same pane again leaves the start at t1.
	other := openWriterAt(t, path)
	pane.Fields = Fields{State: "working", Label: "api"}
	if err := other.SyncPane(ctx, "-L a", pane, t1.Add(3*time.Hour)); err != nil {
		t.Fatalf("second store SyncPane: %v", err)
	}
	if got := servedPaneStarted(t, path, "orrery-1"); got != t1.Unix() {
		t.Fatalf("started after a second store synced: got %d, want %d", got, t1.Unix())
	}
}

func TestInboxOrderHoldsNewClaudeSessionStarts(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "orrery.db")
	s := openWriterAt(t, path)
	t1 := time.Unix(1_700_000_000, 0)
	t2 := t1.Add(time.Hour)
	t3 := t1.Add(2 * time.Hour)

	pane := Pane{ID: "orrery-2", Pane: "%2", Fields: Fields{State: "working", ClaudeSession: "claude-1"}}
	if err := s.SyncPane(ctx, "-L a", pane, t1); err != nil {
		t.Fatalf("SyncPane first: %v", err)
	}
	if got := servedPaneStarted(t, path, "orrery-2"); got != t1.Unix() {
		t.Fatalf("started after the first sync: got %d, want %d", got, t1.Unix())
	}

	// The Claude session changes to another id at t2: a new conversation starts then.
	pane.Fields = Fields{State: "waiting", ClaudeSession: "claude-2"}
	if err := s.SyncPane(ctx, "-L a", pane, t2); err != nil {
		t.Fatalf("SyncPane new claude session: %v", err)
	}
	if got := servedPaneStarted(t, path, "orrery-2"); got != t2.Unix() {
		t.Fatalf("started after the Claude session changed: got %d, want %d", got, t2.Unix())
	}

	// The same id synced again leaves the start at t2.
	pane.Fields = Fields{State: "idle", ClaudeSession: "claude-2"}
	if err := s.SyncPane(ctx, "-L a", pane, t3); err != nil {
		t.Fatalf("SyncPane same claude session: %v", err)
	}
	if got := servedPaneStarted(t, path, "orrery-2"); got != t2.Unix() {
		t.Fatalf("started after the same Claude session synced: got %d, want %d", got, t2.Unix())
	}
}

func TestInboxOrderHoldsEngineStart(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "orrery.db")
	s := openWriterAt(t, path)
	t1 := time.Unix(1_700_000_000, 0)
	t2 := t1.Add(time.Hour)

	if err := s.ApplyEngine(ctx, []EngineOp{
		EngineAdd{ID: "engine-1", Dir: "/work", State: "working"},
	}, t1); err != nil {
		t.Fatalf("ApplyEngine add: %v", err)
	}
	if err := s.ApplyEngine(ctx, []EngineOp{
		EngineSet{ID: "engine-1", Changes: EngineChanges{State: strOf("waiting"), Question: strOf("ok?")}},
	}, t2); err != nil {
		t.Fatalf("ApplyEngine set: %v", err)
	}

	rows, err := NewReader(path).HeadlessSessions(ctx, t1.Unix())
	if err != nil {
		t.Fatalf("HeadlessSessions: %v", err)
	}
	for _, row := range rows {
		if row.ID == "engine-1" {
			if row.Started != t1.Unix() {
				t.Fatalf("engine-1 started after a later state change: got %d, want %d", row.Started, t1.Unix())
			}
			return
		}
	}
	t.Fatalf("no engine row engine-1 in %+v", rows)
}
