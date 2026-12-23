package holdertest

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

// standInEnv names the environment variable that makes this test binary a stand-in holder (runStandIn) instead of a
// test run: hold to take the session lock its arguments name, free to take none.
const standInEnv = "HOLDERTEST_STAND_IN"

func TestMain(m *testing.M) {
	if mode := os.Getenv(standInEnv); mode != "" {
		os.Exit(runStandIn(mode))
	}
	os.Exit(Main(m))
}

// runStandIn runs this binary as a stand-in for a holder a test left running. Started with the arguments bin holder
// --session S --state-dir D, its command line reads as a holder's. With mode hold it takes the exclusive flock on the
// session lock those arguments name, as a holder does. It then prints ready and waits until its stdin closes.
func runStandIn(mode string) int {
	if mode == "hold" {
		lock := lockOf(argsOf(os.Args))
		if err := os.MkdirAll(filepath.Dir(lock), 0o700); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		file, err := os.OpenFile(lock, os.O_RDWR|os.O_CREATE, 0o600)
		if err == nil {
			err = syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
	}
	fmt.Println("ready")
	_, _ = io.Copy(io.Discard, os.Stdin)
	return 0
}

// argsOf returns args as Leaked splits a command line.
func argsOf(args []string) [][]byte {
	out := make([][]byte, len(args))
	for i, arg := range args {
		out[i] = []byte(arg)
	}
	return out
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

// Re-run with only stand-ins on PATH so even a broken TestMain cannot start a real provider.
func TestMainIsolatesProviders(t *testing.T) {
	const host = "HOLDERTEST_HOST_CONFIG"
	if config := os.Getenv(host); config != "" {
		for _, key := range []string{"XDG_CONFIG_HOME", "CODEX_HOME", "CLAUDE_CONFIG_DIR"} {
			if got := os.Getenv(key); got == "" || got == config {
				t.Errorf("%s still uses the host configuration", key)
			}
		}
		if os.Getenv("OPENAI_API_KEY") != "" || os.Getenv("ANTHROPIC_API_KEY") != "" {
			t.Error("inherited host provider credentials")
		}
		for _, name := range []string{"claude", "codex"} {
			// Even a caller that ignores the launch error must fail the suite.
			cmd := exec.CommandContext(t.Context(), name, "private-prompt")
			_ = cmd.Run()
			if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 97 {
				t.Errorf("%s escaped the guard: %v", name, cmd.ProcessState)
			}
		}
		return
	}

	dir := t.TempDir()
	for _, name := range []string{"claude", "codex"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\nexit 23\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	bin, err := exec.LookPath("orrery")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^"+t.Name()+"$")
	cmd.Env = append(os.Environ(), "ORRERY_TEST_HOLDER_DIR="+filepath.Dir(bin), "PATH="+dir,
		"OPENAI_API_KEY=dummy", "ANTHROPIC_API_KEY=dummy",
		host+"="+dir, "XDG_CONFIG_HOME="+dir, "CODEX_HOME="+dir, "CLAUDE_CONFIG_DIR="+dir)
	out, err := cmd.CombinedOutput()
	if err == nil || !bytes.Contains(out, []byte("PASS\n")) ||
		!bytes.Contains(out, []byte("claude\ncodex\n")) || bytes.Contains(out, []byte("private-prompt")) {
		t.Fatalf("want passing child tests and a suite failure naming only the providers, got %v\n%s", err, out)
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
	writeProc(t, root, 101, bin, "holder", "--session", "s1", "--state-dir", "/tmp/hold1", "--", "sh", "--session", "x")
	writeProc(t, root, 102, "/tmp/orrery-holder-bin-2/orrery", "holder", "--session", "s2")
	writeProc(t, root, 103, bin, "hook", "cron")
	writeProc(t, root, 104)
	writeProc(t, root, 105, "/bin/sh", "-c", bin+" holder")
	writeProc(t, root, 106, bin, "holder", "--session", "s6", "--", "sh")
	if err := os.MkdirAll(filepath.Join(root, "self"), 0o700); err != nil {
		t.Fatalf("make self: %v", err)
	}

	got, err := Leaked(root, bin)
	if err != nil {
		t.Fatalf("Leaked: %v", err)
	}
	want := []Leak{
		{
			PID: 101, Command: bin + " holder --session s1 --state-dir /tmp/hold1 -- sh --session x",
			Lock: "/tmp/hold1/holders/s1/holder.lock",
		},
		{PID: 106, Command: bin + " holder --session s6 -- sh"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Leaked = %+v, want %+v: only the live holders of this run's binary, each with its lock", got, want)
	}
}

func TestReportLeaksKeepsTheCodeOfARunWithNoHolder(t *testing.T) {
	t.Parallel()
	if got := reportLeaks(0, filepath.Join(t.TempDir(), "orrery")); got != 0 {
		t.Errorf("reportLeaks with no holder of the binary = %d, want the run's own code 0", got)
	}
	if got := reportLeaks(3, filepath.Join(t.TempDir(), "orrery")); got != 3 {
		t.Errorf("reportLeaks of a failed run with no leak = %d, want its code 3", got)
	}
}

// startStandIn starts this test binary as a stand-in holder in mode (runStandIn) whose command line names bin, session
// and stateDir, and waits for its ready line, so the stand-in holds its lock when mode is hold. It returns the process
// and the stdin whose close ends it.
func startStandIn(t *testing.T, mode, bin, session, stateDir string) (*exec.Cmd, io.WriteCloser) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatalf("find this test binary: %v", err)
	}
	cmd := &exec.Cmd{
		Path:        self,
		Args:        []string{bin, "holder", "--session", session, "--state-dir", stateDir},
		Env:         append(os.Environ(), standInEnv+"="+mode),
		SysProcAttr: &syscall.SysProcAttr{Setpgid: true},
		Stderr:      os.Stderr,
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatalf("stdin of the stand-in holder: %v", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("stdout of the stand-in holder: %v", err)
	}
	if err = cmd.Start(); err != nil {
		t.Fatalf("start the stand-in holder: %v", err)
	}
	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil || line != "ready\n" {
		_ = stdin.Close()
		_ = cmd.Wait()
		t.Fatalf("stand-in holder's first line = %q (%v), want ready", line, err)
	}
	return cmd, stdin
}

// TestLeakedLeavesOutAProcessThatEndsWhileItIsRead: a process listed in the proc directory that ends before its command
// line is read fails that read with ESRCH or a missing file, and one this user cannot read fails it with a permission
// error; each is left out of the scan rather than ending it. Any other read error ends the scan.
func TestLeakedLeavesOutAProcessThatEndsWhileItIsRead(t *testing.T) {
	t.Parallel()
	read := func(err error) error { return &os.PathError{Op: "read", Path: "/proc/2450671/cmdline", Err: err} }
	for _, err := range []error{read(syscall.ESRCH), read(syscall.ENOENT), read(syscall.EACCES)} {
		if !leftOut(err) {
			t.Errorf("leftOut(%v) = false, want the process left out", err)
		}
	}
	if err := read(syscall.EIO); leftOut(err) {
		t.Errorf("leftOut(%v) = true, want the read error to end the scan", err)
	}
}

func TestReportLeaksKillsAHolderTheRunLeftAndFails(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	bin := filepath.Join(dir, "orrery")
	leaked, stdin := startStandIn(t, "hold", bin, "s1", dir)
	defer stdin.Close()
	if got := reportLeaks(0, bin); got != 1 {
		// The stand-in is still alive: its stdin's close ends it before the wait below.
		_ = stdin.Close()
		_ = leaked.Wait()
		t.Fatalf("reportLeaks with a holder holding its lock = %d, want 1", got)
	}
	err := leaked.Wait()
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ProcessState.String() != "signal: killed" {
		t.Errorf("stand-in holder ended with %v, want it killed", err)
	}
}

func TestAHolderWhoseLockIsFreeIsAwaitedNotCountedALeak(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	bin := filepath.Join(dir, "orrery")
	lock := filepath.Join(dir, "holders", "s1", "holder.lock")
	if err := os.MkdirAll(filepath.Dir(lock), 0o700); err != nil {
		t.Fatalf("make the session dir: %v", err)
	}
	if err := os.WriteFile(lock, nil, 0o600); err != nil {
		t.Fatalf("write the free lock: %v", err)
	}
	exiting, stdin := startStandIn(t, "free", bin, "s1", dir)
	type outcome struct {
		leaked bool
		err    error
	}
	done := make(chan outcome, 1)
	go func() {
		leaked, err := leaking(Leak{PID: exiting.Process.Pid, Lock: lock})
		done <- outcome{leaked, err}
	}()
	// The stand-in exits once its stdin closes, whether the wait above has begun or not: a pidfd of a process that has
	// exited but is not yet reaped reads as exited.
	if err := stdin.Close(); err != nil {
		t.Fatalf("close the stand-in's stdin: %v", err)
	}
	got := <-done
	if err := exiting.Wait(); err != nil {
		t.Fatalf("stand-in holder ended with %v, want exit 0", err)
	}
	if got.err != nil || got.leaked {
		t.Errorf("leaking of a holder whose lock is free and that exits = %v, %v; want false, nil", got.leaked, got.err)
	}
}

// A failed build must leave the shared directory free to retry. Concurrent packages then
// need only one successful install, with separate paths for the leak checker.
func TestSharedHolderBuild(t *testing.T) {
	root := t.TempDir()
	shared := t.TempDir()
	tool := filepath.Join(root, "go")
	t.Setenv("PATH", root)
	if err := installHolder(t.TempDir(), shared); err == nil {
		t.Fatal("missing go unexpectedly succeeded")
	}
	const script = "#!/bin/sh\necho built >> \"$0.log\"\necho binary > \"$GOBIN/orrery\"\n"
	if err := os.WriteFile(tool, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	dirs := []string{t.TempDir(), t.TempDir()}
	results := make(chan error, len(dirs))
	for _, dir := range dirs {
		go func() { results <- installHolder(dir, shared) }()
	}
	for range dirs {
		if err := <-results; err != nil {
			t.Error(err)
		}
	}
	for _, dir := range dirs {
		if data, err := os.ReadFile(filepath.Join(dir, "orrery")); err != nil || string(data) != "binary\n" {
			t.Errorf("private binary = %q, %v", data, err)
		}
	}
	if data, err := os.ReadFile(tool + ".log"); err != nil || string(data) != "built\n" {
		t.Fatalf("builds = %q, %v", data, err)
	}
}
