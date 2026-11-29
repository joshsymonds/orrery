//go:build systemd

package enginehost

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

// TestTestRunSandboxRefusesWritesOutsideItsWorktree runs a test run's argv under this machine's own systemd-run, as a
// transient service of the user's systemd manager, so it needs one: it is built only with the systemd tag (`just
// sandbox-test`). The run writes its worktree, cannot read the state directory beside it, cannot write the home, and a
// write to a scratch directory outside the worktree lands in the run's private /tmp, never on the machine; its exit is
// the command's.
func TestTestRunSandboxRefusesWritesOutsideItsWorktree(t *testing.T) {
	systemdRun, err := exec.LookPath("systemd-run")
	if err != nil {
		t.Fatalf("find systemd-run: %v", err)
	}
	if systemdRun, err = filepath.EvalSymlinks(systemdRun); err != nil {
		t.Fatalf("resolve systemd-run: %v", err)
	}
	worktree, stateDir, _ := sandboxRepoWorktree(t)
	if err = os.WriteFile(filepath.Join(stateDir, "orrery.db"), []byte("private\n"), 0o600); err != nil {
		t.Fatalf("write the state directory's store: %v", err)
	}
	outside := t.TempDir()
	home := os.Getenv("HOME")
	probe := filepath.Join(home, ".orrery-sandbox-probe")
	t.Cleanup(func() { _ = os.Remove(probe) })
	command := strings.Join([]string{
		"echo in > in.txt && echo wrote-worktree",
		"cat '" + filepath.Join(stateDir, "orrery.db") + "' 2>/dev/null && echo read-store",
		"echo out > '" + filepath.Join(outside, "out.txt") + "' 2>/dev/null && echo wrote-outside-path",
		"touch '" + probe + "' 2>/dev/null && echo wrote-home",
		"exit 5",
	}, "\n")
	check := store.NodeCheck{ID: nodeCheckID, Step: nodeCheckStepID, Argv: []string{"sh", "-c", command}, Limit: 120}
	sandbox, err := sandboxChecks(stateDir, systemdRun, os.Environ()).
		sandboxOf(t.Context(), hostexec.NewLocal(), worktree, check)
	if err != nil {
		t.Fatalf("sandboxOf: %v", err)
	}
	argv := testRunSandboxArgv(sandbox)
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir = worktree
	var stdout, stderr strings.Builder
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err = cmd.Run()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 5 {
		t.Fatalf("sandboxed run ended %v, want exit 5; stdout %q, stderr %q", err, stdout.String(), stderr.String())
	}
	if got := strings.TrimSpace(stdout.String()); got != "wrote-worktree" {
		t.Errorf("sandboxed run printed %q, want only that it wrote its worktree; stderr %q", got, stderr.String())
	}
	if _, statErr := os.Stat(filepath.Join(worktree, "in.txt")); statErr != nil {
		t.Errorf("the worktree's file: %v, want it written", statErr)
	}
	for _, path := range []string{filepath.Join(outside, "out.txt"), probe} {
		if _, statErr := os.Lstat(path); !errors.Is(statErr, os.ErrNotExist) {
			t.Errorf("%s on the machine: %v, want the sandboxed write kept off it", path, statErr)
		}
	}
}
