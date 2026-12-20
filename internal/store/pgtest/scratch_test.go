package pgtest

import (
	"bufio"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Exercise the real pg_ctl fork. A supervisor lock alone can't protect a
// postmaster in a different PID namespace from the next gate.
func TestScratchLifetime(t *testing.T) {
	parent := t.TempDir()
	t.Setenv("ORRERY_TEST_PG_TMPDIR", parent)
	stale := filepath.Join(parent, "orrery-test.abcdefgh")
	if err := os.Mkdir(stale, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(
		filepath.Join(stale, ".pgtest"),
		[]byte("orrery-pgtest-v1 orrery-test.abcdefgh\n"),
		0o600,
	); err != nil {
		t.Fatal(err)
	}
	cmd := supervisorCommand(t.Context())
	cmd.Stderr = os.Stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	line, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		_ = in.Close()
		t.Fatalf("supervisor: %v, wait: %v", err, cmd.Wait())
	}
	root := strings.TrimSpace(line)
	if filepath.Dir(root) != parent {
		t.Fatalf("unexpected scratch %q", root)
	}
	defer func() {
		stop := exec.CommandContext(
			t.Context(),
			"pg_ctl",
			"-D",
			filepath.Join(root, "data"),
			"-w",
			"-m",
			"immediate",
			"stop",
		)
		if output, stopErr := stop.CombinedOutput(); stopErr != nil {
			t.Errorf("stop: %v: %s", stopErr, output)
			return
		}
		reap := exec.CommandContext(t.Context(), "bash", "-c", scratch+`reap_pg_scratch "$ORRERY_TEST_PG_TMPDIR"`)
		if output, reapErr := reap.CombinedOutput(); reapErr != nil {
			t.Errorf("reap: %v: %s", reapErr, output)
		}
		if _, statErr := os.Stat(root); !errors.Is(statErr, os.ErrNotExist) {
			t.Errorf("scratch remains after postmaster exit: %v", statErr)
		}
	}()
	if err = cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	if _, err = os.Stat(stale); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("direct supervisor left dead scratch: %v", err)
	}
	marker, err := os.ReadFile(filepath.Join(root, ".pgtest"))
	if err != nil || string(marker) != "orrery-pgtest-v1 "+filepath.Base(root)+"\n" {
		t.Errorf("private marker %q: %v", marker, err)
	}
	pidFile, err := os.ReadFile(filepath.Join(root, "data", "postmaster.pid"))
	if err != nil {
		t.Fatal(err)
	}
	pid, _, _ := strings.Cut(string(pidFile), "\n")
	held, err := os.Stat(filepath.Join("/proc", pid, "fd", "8"))
	info, statErr := os.Stat(root)
	if err != nil || statErr != nil || !os.SameFile(held, info) {
		t.Errorf("postmaster did not inherit scratch descriptor: %v, %v", err, statErr)
	}
	const busy = 42
	lock := exec.CommandContext(t.Context(), "flock", "-n", "-E", "42", root, "true")
	if err = lock.Run(); lock.ProcessState.ExitCode() != busy {
		t.Errorf("expected lock contention while postgres still running, got %v", err)
	}
}

func TestScratchEOF(t *testing.T) {
	parent := t.TempDir()
	t.Setenv("ORRERY_TEST_PG_TMPDIR", parent)
	cmd := supervisorCommand(t.Context())
	cmd.Stderr = os.Stderr
	// No input. Wait for the EXIT trap, independently of go test's exit.
	if _, err := cmd.Output(); err != nil {
		t.Fatal(err)
	}
	if entries, err := os.ReadDir(parent); err != nil || len(entries) != 0 {
		t.Fatalf("after supervisor exit: %v, %v", entries, err)
	}
}
