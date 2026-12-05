package daemon_test

import (
	"testing"

	"github.com/joshsymonds/orrery/internal/daemon"
	"github.com/joshsymonds/orrery/internal/paneregistry"
	"github.com/joshsymonds/orrery/internal/protocol"
)

// Synthetic working directories of registry updates, as the pane keeps them in its @orrery_cwd option.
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

func TestPaneDirStoredBindingStoresCwdAsSessionDir(t *testing.T) {
	srv := startServer(t)
	updates, transitions := serveRegistry(t, srv, "")

	applyUpdate(updates, paneDirUpdate(t, srv, registrySession, paneDirAlpha))
	nextTransition(transitions)

	wantOption(t, srv, protocol.OptionCwd, paneDirAlpha)
}

func TestPaneDirStoredRebindUpdatesSessionDir(t *testing.T) {
	srv := startServer(t)
	updates, transitions := serveRegistry(t, srv, "")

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
}

func TestPaneDirStoredEmptyCwdLeavesSessionDir(t *testing.T) {
	srv := startServer(t)
	updates, transitions := serveRegistry(t, srv, "")

	applyUpdate(updates, paneDirUpdate(t, srv, registrySession, paneDirAlpha))
	nextTransition(transitions)

	// The same session, busy again, with no cwd in its registry entry: the update changes no state, so no transition.
	applyUpdate(updates, paneDirUpdate(t, srv, registrySession, ""))

	wantOption(t, srv, protocol.OptionCwd, paneDirAlpha)
}
