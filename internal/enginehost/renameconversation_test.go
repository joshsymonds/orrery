package enginehost

import (
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

// renameStepID is the id of the step the rename test's service refuses, and renameMissingID names no session at all.
const (
	renameStepID    = "synthetic-rename-step"
	renameMissingID = "synthetic-rename-missing"
)

// renameStoredTitle returns the title the store file at path holds for the engine session id.
func renameStoredTitle(t *testing.T, path, id string) string {
	t.Helper()
	history, err := store.NewReader(path).EngineHistory(t.Context(), id, 0, 10)
	if err != nil {
		t.Fatalf("EngineHistory %s: %v", id, err)
	}
	return history.Title
}

// TestRenameConversationHeadless checks that Engine.Rename stores the owner's title over the model's, that a title pass
// afterwards leaves it, that a store opened again over the same file still holds it, that a step's session is refused,
// and that an unknown id is not found.
func TestRenameConversationHeadless(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "orrery.db")
	storetest.Seed(t, path)
	st, err := store.Open(t.Context(), path, storetest.NoSync())
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	applySessionEvents(t, st, time.Unix(sessionTestStamp, 0))
	if err := st.SetSessionTitle(t.Context(), sessionTestID, "Model title."); err != nil {
		t.Fatalf("SetSessionTitle: %v", err)
	}

	socket, stop := startServerWithSteps(t, &Manager{store: st},
		&stepIDs{steps: map[string]bool{renameStepID: true}})
	client := newClient(t, socket)
	rename := func(id, title string) error {
		_, err := client.Rename(t.Context(), connect.NewRequest(&v1.RenameRequest{Id: id, Title: title}))
		return err
	}

	if err := rename(sessionTestID, "  Owner's   name "); err != nil {
		t.Fatalf("Rename: %v", err)
	}
	const owners = "Owner's name"
	if got := renameStoredTitle(t, path, sessionTestID); got != owners {
		t.Fatalf("stored title after the rename = %q, want the owner's %q", got, owners)
	}

	passes := make(chan struct{}, 4)
	haiku := &housekeepHaiku{reply: json.RawMessage(`{"title":"Model title."}`)}
	titles := NewSessionTitles(SessionTitlesConfig{
		Store: st, Haiku: haiku, NewTimer: unfiredTimer, Passed: func() { passes <- struct{}{} },
	})
	runHousekeep(t, titles.Run)
	<-passes
	titles.Wake(sessionTestID)
	<-passes
	if got := haiku.calls.Load(); got != 0 {
		t.Fatalf("Haiku calls after the title pass = %d, want 0: the session has a title", got)
	}
	if got := renameStoredTitle(t, path, sessionTestID); got != owners {
		t.Fatalf("stored title after the title pass = %q, want the owner's %q", got, owners)
	}

	if err := rename(renameStepID, "Step title"); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("Rename of a step = %v, want failed_precondition", err)
	}
	if err := rename(renameMissingID, "Missing title"); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("Rename of an unknown id = %v, want not_found", err)
	}
	if err := stop(); err != nil {
		t.Fatalf("Serve: %v", err)
	}

	reopened, err := store.Open(t.Context(), path, storetest.NoSync())
	if err != nil {
		t.Fatalf("store.Open again: %v", err)
	}
	t.Cleanup(func() {
		if err := reopened.Close(); err != nil {
			t.Errorf("Close reopened: %v", err)
		}
	})
	if got := renameStoredTitle(t, path, sessionTestID); got != owners {
		t.Fatalf("stored title after the store was opened again = %q, want the owner's %q", got, owners)
	}
}
