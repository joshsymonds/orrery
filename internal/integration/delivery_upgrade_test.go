//go:build delivery_upgrade

package integration_test

import (
	"os"
	"path/filepath"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/waittest"
)

// Supply the previous release binary explicitly. Both daemons use the
// disposable project, database and synthetic model peers of the same run.
func TestDeliveryUpgrade(t *testing.T) {
	p := newDeliveryProject(t)
	held := p.holdFirstCheck(t)
	const previous = "orreryd-previous"
	old := os.Getenv("DELIVERY_PREVIOUS_DAEMON")
	if !filepath.IsAbs(old) {
		t.Fatal("set DELIVERY_PREVIOUS_DAEMON to the v0.88.2 binary")
	}
	if err := os.Symlink(old, filepath.Join(os.Getenv(binDirEnv), previous)); err != nil {
		t.Fatal(err)
	}
	args := []string{
		"--host",
		testHost,
		"-L",
		p.server,
		"--socket",
		p.socket,
		"--claude",
		p.fakeClaude,
		"--sessions",
		"--session-shell",
		p.shell,
	}
	daemon := launchProcess(t, previous, p.env, false, args...)
	t.Cleanup(func() { terminate(daemon) })
	daemon.node = startNodeBeside(t, daemon, p.socket, p.env, args)
	daemon.waitForListener(t, p.socket)
	daemon.waitForStoreOpen(t)
	daemon.waitForListener(t, p.sessions)
	p.legacy = true
	p.repair(t)
	p.legacy = false
	p.accept(t)
	guard, stop := waittest.Guard(t)
	defer stop()
	select {
	case conn := <-held:
		defer conn.Close()
		during := p.until(t, func(s *v1.Design) bool { return s.Reviews[0].Conclusion != 0 })
		if during.Environment != nil || len(during.Attempts) != 0 || checkStarts(during) != 1 {
			t.Fatal("fixture did not use legacy controller")
		}
		wantExit(t, daemon.stop(t), 0)
		conn.Close()
	case <-guard:
		t.Fatal("old check did not start")
	}
	current := p.startOrreryd(t, true)
	defer func() { wantExit(t, current.stop(t), 0) }()
	s := p.until(t, func(s *v1.Design) bool { return len(s.Candidates[0].Checks) > 0 })
	if len(s.Attempts) != 1 || s.Attempts[0].Status.Phase != "uncertain" || checkStarts(s) != 1 || len(s.Releases) > 0 {
		t.Fatal("legacy command repeated or accepted", s.Attempts)
	}
	p.control(t, "recover", "retryChecks", fields{})
	s = p.until(t, func(s *v1.Design) bool { return s.Changes[0].Phase == "accepted" })
	if len(s.Reviews) != 1 || len(s.Attempts) != 2 || s.Attempts[1].Previous != s.Attempts[0].Id ||
		checkStarts(s) != 2 {
		t.Fatal(s.Attempts)
	}
	if b, err := os.ReadFile(filepath.Join(p.root, "checks")); err != nil || string(b) != "run\nrun\n" {
		t.Fatal(string(b), err)
	}
}
