package holdertest

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

func TestMain(m *testing.M) {
	os.Exit(Main(m))
}

func TestOrreryResolvesToBuiltBinaryFirstOnPath(t *testing.T) {
	got, err := exec.LookPath("orrery")
	if err != nil {
		t.Fatalf("LookPath(orrery): %v", err)
	}
	first, _, _ := strings.Cut(os.Getenv("PATH"), string(os.PathListSeparator))
	if dir := filepath.Dir(got); dir != first {
		t.Fatalf("orrery resolves to %s, want it in the first PATH entry %s", got, first)
	}
	if !strings.HasPrefix(filepath.Base(first), "orrery-holder-bin-") {
		t.Fatalf("first PATH entry %s is not the directory Main built orrery into", first)
	}
}

func TestBuiltOrreryHolderWithoutArgumentsExitsTwo(t *testing.T) {
	var stderr bytes.Buffer
	cmd := exec.CommandContext(t.Context(), "orrery", "holder")
	cmd.Stderr = &stderr
	err := cmd.Run()
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		t.Fatalf("orrery holder: want an exit status, got %v", err)
	}
	if code := exitErr.ExitCode(); code != 2 {
		t.Fatalf("orrery holder exit code = %d, want 2; stderr: %s", code, stderr.String())
	}
}

// writeProc writes a fake proc entry for pid under root whose command line is args.
func writeProc(t *testing.T, root string, pid int, args ...string) {
	t.Helper()
	dir := filepath.Join(root, strconv.Itoa(pid))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("make %s: %v", dir, err)
	}
	cmdline := strings.Join(args, "\x00")
	if len(args) > 0 {
		cmdline += "\x00"
	}
	if err := os.WriteFile(filepath.Join(dir, "cmdline"), []byte(cmdline), 0o600); err != nil {
		t.Fatalf("write cmdline of %d: %v", pid, err)
	}
}

func TestLeakedNamesOnlyTheHoldersOfTheBuiltBinary(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	const bin = "/tmp/orrery-holder-bin-1/orrery"
	writeProc(t, root, 101, bin, "holder", "--session", "s1", "--state-dir", "/tmp/hold1", "--", "sh")
	writeProc(t, root, 102, "/tmp/orrery-holder-bin-2/orrery", "holder", "--session", "s2")
	writeProc(t, root, 103, bin, "hook", "cron")
	writeProc(t, root, 104)
	writeProc(t, root, 105, "/bin/sh", "-c", bin+" holder")
	if err := os.MkdirAll(filepath.Join(root, "self"), 0o700); err != nil {
		t.Fatalf("make self: %v", err)
	}

	got, err := Leaked(root, bin)
	if err != nil {
		t.Fatalf("Leaked: %v", err)
	}
	want := []Leak{{PID: 101, Command: bin + " holder --session s1 --state-dir /tmp/hold1 -- sh"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Leaked = %+v, want %+v: only a live holder of this run's binary", got, want)
	}
}

func TestReportLeaksFailsARunThatLeftAHolder(t *testing.T) {
	t.Parallel()
	if got := reportLeaks(0, filepath.Join(t.TempDir(), "orrery")); got != 0 {
		t.Errorf("reportLeaks with no holder of the binary = %d, want the run's own code 0", got)
	}
	if got := reportLeaks(3, filepath.Join(t.TempDir(), "orrery")); got != 3 {
		t.Errorf("reportLeaks of a failed run with no leak = %d, want its code 3", got)
	}
}

func TestReportLeaksKillsAHolderTheRunLeftAndFails(t *testing.T) {
	t.Parallel()
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Fatalf("find sh: %v", err)
	}
	dir := t.TempDir()
	bin := filepath.Join(dir, "orrery")
	// A shell that reads the script holder and waits on its stdin stands in for a holder a test left running: the proc
	// file system shows it as bin holder. It waits until reportLeaks kills it, so the test waits on a signal alone.
	if err = os.WriteFile(filepath.Join(dir, "holder"), []byte("read line\n"), 0o600); err != nil {
		t.Fatalf("write the stand-in script: %v", err)
	}
	leaked := &exec.Cmd{
		Path: sh, Args: []string{bin, "holder"}, Dir: dir, SysProcAttr: &syscall.SysProcAttr{Setpgid: true},
	}
	stdin, err := leaked.StdinPipe()
	if err != nil {
		t.Fatalf("stdin of the stand-in holder: %v", err)
	}
	defer stdin.Close()
	if err = leaked.Start(); err != nil {
		t.Fatalf("start the stand-in holder: %v", err)
	}
	if got := reportLeaks(0, bin); got != 1 {
		t.Errorf("reportLeaks with a holder left running = %d, want 1", got)
	}
	err = leaked.Wait()
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ProcessState.String() != "signal: killed" {
		t.Errorf("stand-in holder ended with %v, want it killed", err)
	}
}
