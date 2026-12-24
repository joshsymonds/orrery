//go:build systemd

package peer_test

import (
	"net/http"
	"os/exec"
	"testing"
)

// TestDaemonStaysInItsScope runs a holder in a real user scope, as production does. A daemon of its provider has left
// the provider's line and process group, so only the scope still names its session. It needs a systemd user manager:
// go test -tags=systemd -run TestDaemonStaysInItsScope ./internal/delivery/peer.
func TestDaemonStaysInItsScope(t *testing.T) {
	systemdRun, err := exec.LookPath("systemd-run")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	sock := startController(t, dir)
	role := startScoped(t, dir, "peer-scope-test", sock, systemdRun)
	want(t, role.ask(t, itself, "peer-scope-test"), http.StatusOK)
	want(t, role.ask(t, daemon, ""), http.StatusForbidden)
	want(t, role.ask(t, daemon, "peer-scope-test"), http.StatusForbidden)
}
