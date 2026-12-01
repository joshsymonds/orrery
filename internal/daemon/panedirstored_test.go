package daemon_test

import (
	"database/sql"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/daemon"
	"github.com/joshsymonds/orrery/internal/paneregistry"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// Synthetic working directories of registry updates, as the store keeps them as a session's dir.
const (
	paneDirAlpha = "/synthetic/alpha"
	paneDirBeta  = "/synthetic/beta"
)

// paneDirUpdate returns a busy update of srv's pane for session, whose registry entry has cwd as its working directory.
func paneDirUpdate(t *testing.T, srv testServer, session, cwd string) daemon.PaneUpdate {
	t.Helper()
	update := registryPaneUpdate(t, srv, paneregistry.StatusBusy, "", registryPrompt)
	update.SessionID = session
	update.Cwd = cwd
	return update
}

// paneDirOf returns the dir of the session row that srv's pane's @orrery_id names.
func paneDirOf(t *testing.T, srv testServer, db *sql.DB) string {
	t.Helper()
	id, ok := option(t, srv, protocol.OptionID)
	if !ok {
		t.Fatalf("%s unset on pane %s", protocol.OptionID, srv.pane)
	}
	row, err := sqlcgen.New(db).GetSession(t.Context(), id)
	if err != nil {
		t.Fatalf("GetSession(%s): %v", id, err)
	}
	return row.Dir
}

func TestPaneDirStoredBindingStoresCwdAsSessionDir(t *testing.T) {
	srv := startServer(t)
	st, db := openFrameStore(t)
	clock := func() time.Time { return time.Unix(1700000000, 0) }
	updates, transitions := serveRegistry(t, srv, "", daemon.NewMirror(st, clock, nil))

	applyUpdate(updates, paneDirUpdate(t, srv, registrySession, paneDirAlpha))
	nextTransition(transitions)

	wantOption(t, srv, protocol.OptionCwd, paneDirAlpha)
	if got := paneDirOf(t, srv, db); got != paneDirAlpha {
		t.Fatalf("session dir = %q, want %q", got, paneDirAlpha)
	}
}

func TestPaneDirStoredRebindUpdatesSessionDir(t *testing.T) {
	srv := startServer(t)
	st, db := openFrameStore(t)
	clock := func() time.Time { return time.Unix(1700000000, 0) }
	updates, transitions := serveRegistry(t, srv, "", daemon.NewMirror(st, clock, nil))

	applyUpdate(updates, paneDirUpdate(t, srv, "synthetic-session-alpha", paneDirAlpha))
	nextTransition(transitions)

	// The pane's session ends, and the pane is then bound to another session in another directory.
	unbound := paneDirUpdate(t, srv, "synthetic-session-alpha", paneDirAlpha)
	unbound.Unbound = true
	applyUpdate(updates, unbound)
	nextTransition(transitions)
	applyUpdate(updates, paneDirUpdate(t, srv, "synthetic-session-beta", paneDirBeta))
	nextTransition(transitions)

	wantOption(t, srv, protocol.OptionCwd, paneDirBeta)
	if got := paneDirOf(t, srv, db); got != paneDirBeta {
		t.Fatalf("session dir after rebind = %q, want %q", got, paneDirBeta)
	}
}

func TestPaneDirStoredEmptyCwdLeavesSessionDir(t *testing.T) {
	srv := startServer(t)
	st, db := openFrameStore(t)
	clock := func() time.Time { return time.Unix(1700000000, 0) }
	updates, transitions := serveRegistry(t, srv, "", daemon.NewMirror(st, clock, nil))

	applyUpdate(updates, paneDirUpdate(t, srv, registrySession, paneDirAlpha))
	nextTransition(transitions)

	// The same session, busy again, with no cwd in its registry entry: the update changes no state, so no transition.
	applyUpdate(updates, paneDirUpdate(t, srv, registrySession, ""))

	if got := paneDirOf(t, srv, db); got != paneDirAlpha {
		t.Fatalf("session dir after an update with no cwd = %q, want %q", got, paneDirAlpha)
	}
}
