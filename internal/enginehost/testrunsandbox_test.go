package enginehost

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

// fakeSandboxScript is the fake systemd-run a test's sandbox runs under, with %[1]s its record. It records its
// arguments, one per line, then runs the argv after `--` in the directory --working-directory names. It makes no mount
// namespace, so it hands the command a home it cannot write, as the real sandbox's read-only home is, for the guard.
const fakeSandboxScript = `#!/bin/sh
printf '%%s\n' "$@" > '%[1]s'
dir=
while [ "$#" -gt 0 ]; do
  case $1 in
    --working-directory=*) dir=${1#--working-directory=} ;;
    --) shift; break ;;
  esac
  shift
done
cd "$dir" || exit 200
HOME=/ exec "$@"
`

// fakeSystemctlScript is the fake systemctl beside a fake systemd-run, with %[1]s its record: it records its arguments
// on one line.
const fakeSystemctlScript = `#!/bin/sh
printf '%%s\n' "$*" >> '%[1]s'
`

// fakeSandbox writes body, a fake systemd-run script with %[1]s its record, and a fake systemctl beside it, in a
// directory of their own, and returns the fake systemd-run's path and the paths of the two records.
func fakeSandbox(t *testing.T, body string) (systemdRun, runRecord, stopRecord string) {
	t.Helper()
	dir := t.TempDir()
	systemdRun, systemctl := filepath.Join(dir, "systemd-run"), filepath.Join(dir, "systemctl")
	runRecord, stopRecord = filepath.Join(dir, "systemd-run.args"), filepath.Join(dir, "systemctl.args")
	for path, text := range map[string]string{
		systemdRun: strings.ReplaceAll(strings.ReplaceAll(body, "%[1]s", runRecord), "%%", "%"),
		systemctl:  strings.ReplaceAll(strings.ReplaceAll(fakeSystemctlScript, "%[1]s", stopRecord), "%%", "%"),
	} {
		if err := os.WriteFile(path, []byte(text), 0o700); err != nil {
			t.Fatalf("write %s: %v", path, err)
		}
	}
	return systemdRun, runRecord, stopRecord
}

// recordedLines returns the lines of the record at path.
func recordedLines(t *testing.T, path string) []string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read record %s: %v", path, err)
	}
	return strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
}

// TestTestRunSandboxArgv: a test run's argv is the wrapper, then systemd-run as a waited, collected user service that
// passes its streams through, expands nothing, runs in the worktree with the named variables, and has every sandbox
// property: a read-only home, a private /tmp, no new privileges, the state and hidden directories empty and read-only,
// the runtime directory empty and writable, the worktree and its git directory writable, the repository's git
// directory readable, each writable directory bound when it exists, a gate's CPU weight, and a runtime bound by the
// limit and the grace;
// then the guard and the command.
func TestTestRunSandboxArgv(t *testing.T) {
	t.Parallel()
	got := testRunSandboxArgv(testRunSandbox{
		SystemdRun: "/sw/bin/systemd-run", Unit: "orrery-test-run-abc", Worktree: "/state/node-check-worktrees/abc",
		GitDir: "/repo/.git/worktrees/abc", CommonDir: "/repo/.git", StateDir: "/state",
		Hidden: []string{"/home/u/.claude", "/home/u/.config"}, Writable: []string{"/home/u/.cache", "/state/gradle"},
		Runtime: "/run/user/1000", Environ: []string{"PATH", "HOME"}, Limit: 60, Command: "go test ./x",
	})
	want := []string{
		"/bin/sh", "-c", testRunWrapper, "orrery-test-run", "/sw/bin/systemctl", "orrery-test-run-abc",
		"/sw/bin/systemd-run", "--user", "--pipe", "--wait", "--collect", "--expand-environment=no",
		"--unit=orrery-test-run-abc", "--working-directory=/state/node-check-worktrees/abc",
		"--setenv=PATH", "--setenv=HOME",
		"-p", "ProtectHome=read-only", "-p", "PrivateTmp=yes", "-p", "NoNewPrivileges=yes",
		"-p", `TemporaryFileSystem="/state":ro`,
		"-p", `TemporaryFileSystem="/home/u/.claude":ro`, "-p", `TemporaryFileSystem="/home/u/.config":ro`,
		"-p", `TemporaryFileSystem="/run/user/1000"`,
		"-p", `BindPaths="/state/node-check-worktrees/abc"`, "-p", `BindPaths="/repo/.git/worktrees/abc"`,
		"-p", `BindReadOnlyPaths="/repo/.git"`,
		"-p", `BindPaths=-"/home/u/.cache"`, "-p", `BindPaths=-"/state/gradle"`,
		"-p", "CPUWeight=20", "-p", "RuntimeMaxSec=65",
		"--", "/bin/sh", "-c", testRunGuard, "orrery-test-run", "go test ./x",
	}
	if !slices.Equal(got, want) {
		t.Errorf("argv =\n%q\nwant\n%q", got, want)
	}
	noLimit := testRunSandboxArgv(testRunSandbox{SystemdRun: "/sw/bin/systemd-run", Command: "true"})
	if slices.ContainsFunc(noLimit, func(arg string) bool { return strings.HasPrefix(arg, "RuntimeMaxSec=") }) {
		t.Errorf("argv of a run with no limit %q has a RuntimeMaxSec", noLimit)
	}
}

// sandboxRepoWorktree returns a worktree of a scratch repository at its HEAD, under a state directory of its own, as
// NodeChecks makes one, with the state directory and the repository.
func sandboxRepoWorktree(t *testing.T) (worktree, stateDir, repo string) {
	t.Helper()
	repo = stepGitTestRepo(t)
	stateDir = t.TempDir()
	worktree = filepath.Join(stateDir, "node-check-worktrees", nodeCheckID)
	if err := addStepWorktree(t.Context(), hostexec.NewLocal(), repo, worktree, "HEAD"); err != nil {
		t.Fatalf("add worktree: %v", err)
	}
	return worktree, stateDir, repo
}

// sandboxChecks returns NodeChecks over stateDir whose test runs run under systemdRun, in environ.
func sandboxChecks(stateDir, systemdRun string, environ []string) *NodeChecks {
	return NewNodeChecks(NodeChecksConfig{StateDir: stateDir, Sandbox: systemdRun, Environ: environ})
}

// TestNodeChecksSandboxOfReadsTheEnvironmentAndTheHost: a test run's sandbox hides the state directory and the home's
// .claude and configuration directory the host holds, gives the run an empty runtime directory in place of the one the
// environment names, binds the cache directory, the Gradle home and what its links to the user's Gradle home lead to,
// reads the worktree's git directories from git,
// names each variable of the gate's environment once, without tmux's and those whose names systemd refuses, and takes the check's limit and command. A
// directory the host does not hold is not hidden, so no mount creates it.
func TestNodeChecksSandboxOfReadsTheEnvironmentAndTheHost(t *testing.T) {
	t.Parallel()
	worktree, stateDir, repo := sandboxRepoWorktree(t)
	home, runtime, gradle := t.TempDir(), t.TempDir(), filepath.Join(stateDir, "gradle")
	userCaches := filepath.Join(home, ".gradle", "caches")
	for _, dir := range []string{filepath.Join(home, ".claude"), filepath.Join(home, ".config"), userCaches, gradle} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatalf("make %s: %v", dir, err)
		}
	}
	if err := os.Symlink(userCaches, filepath.Join(gradle, "caches")); err != nil {
		t.Fatalf("link the Gradle home's caches: %v", err)
	}
	environ := []string{
		"PATH=/bin", "HOME=" + home, "XDG_RUNTIME_DIR=" + runtime, "GRADLE_USER_HOME=" + gradle, "TMUX=/tmp/t",
		"PATH=/usr/bin", "BASH_FUNC_f%%=() { true; }", "1X=y",
	}
	check := store.NodeCheck{
		ID:    nodeCheckID,
		Step:  nodeCheckStepID,
		Argv:  []string{"sh", "-c", "go test ./x"},
		Limit: 30,
	}
	got, err := sandboxChecks(stateDir, "/sw/bin/systemd-run", environ).
		sandboxOf(t.Context(), hostexec.NewLocal(), worktree, check)
	if err != nil {
		t.Fatalf("sandboxOf: %v", err)
	}
	want := testRunSandbox{
		SystemdRun: "/sw/bin/systemd-run", Unit: testRunUnitPrefix + nodeCheckID, Worktree: worktree,
		GitDir: filepath.Join(repo, ".git", "worktrees", nodeCheckID), CommonDir: filepath.Join(repo, ".git"),
		StateDir: stateDir, Hidden: []string{filepath.Join(home, ".claude"), filepath.Join(home, ".config")},
		Writable: []string{filepath.Join(home, ".cache"), gradle, userCaches}, Runtime: runtime,
		Environ: []string{"PATH", "HOME", "XDG_RUNTIME_DIR", "GRADLE_USER_HOME"}, Limit: 30, Command: "go test ./x",
	}
	if !sandboxEqual(got, want) {
		t.Errorf("sandbox =\n%+v\nwant\n%+v", got, want)
	}

	bare := t.TempDir()
	got, err = sandboxChecks(stateDir, "/sw/bin/systemd-run", []string{"HOME=" + bare, "XDG_RUNTIME_DIR=/no/such"}).
		sandboxOf(t.Context(), hostexec.NewLocal(), worktree, check)
	if err != nil {
		t.Fatalf("sandboxOf with a bare home: %v", err)
	}
	if len(got.Hidden) != 0 || got.Runtime != "" ||
		!slices.Equal(got.Writable, []string{filepath.Join(bare, ".cache")}) {
		t.Errorf(
			"sandbox over a bare home = %+v, want nothing hidden, no runtime directory and its .cache writable",
			got,
		)
	}
	for _, dir := range []string{".claude", ".config"} {
		if _, statErr := os.Lstat(filepath.Join(bare, dir)); !errors.Is(statErr, os.ErrNotExist) {
			t.Errorf("%s in a bare home: %v, want none made", dir, statErr)
		}
	}
}

// sandboxEqual reports whether two sandboxes name the same things.
func sandboxEqual(a, b testRunSandbox) bool {
	return a.SystemdRun == b.SystemdRun && a.Unit == b.Unit && a.Worktree == b.Worktree && a.GitDir == b.GitDir &&
		a.CommonDir == b.CommonDir && a.StateDir == b.StateDir && slices.Equal(a.Hidden, b.Hidden) &&
		slices.Equal(a.Writable, b.Writable) && a.Runtime == b.Runtime && slices.Equal(a.Environ, b.Environ) &&
		a.Limit == b.Limit && a.Command == b.Command
}

// TestNodeChecksSandboxOfRefusesWhatItCannotMake: with no systemd-run, with no HOME, or with a path the sandbox's
// properties cannot name, no sandbox is made, and the error says why.
func TestNodeChecksSandboxOfRefusesWhatItCannotMake(t *testing.T) {
	t.Parallel()
	worktree, stateDir, _ := sandboxRepoWorktree(t)
	check := store.NodeCheck{ID: nodeCheckID, Step: nodeCheckStepID, Argv: []string{"sh", "-c", "true"}}
	quoted := filepath.Join(t.TempDir(), `a"b`)
	cases := []struct {
		name, systemdRun string
		environ          []string
		want             string
	}{
		{"no systemd-run", "", []string{"HOME=/home/u"}, "orreryd was started with no --holder-scope"},
		{"no HOME", "/sw/bin/systemd-run", []string{"PATH=/bin"}, "names no HOME"},
		{
			"a quote in a path", "/sw/bin/systemd-run", []string{"HOME=/home/u", "XDG_CACHE_HOME=" + quoted},
			"holds a quote, a backslash or a control character",
		},
		{
			"a relative path", "/sw/bin/systemd-run", []string{"HOME=/home/u", "GRADLE_USER_HOME=gradle"},
			`the path "gradle" is not absolute`,
		},
	}
	for _, tc := range cases {
		_, err := sandboxChecks(stateDir, tc.systemdRun, tc.environ).
			sandboxOf(t.Context(), hostexec.NewLocal(), worktree, check)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: sandboxOf error = %v, want one saying %q", tc.name, err, tc.want)
		}
	}
}

// TestNodeChecksTestRunWithoutSandboxIsNotRun: with no systemd-run to sandbox it, a test run is stored ended as a run
// that did not run, saying why, with no grant asked for and no worktree made; it never runs unsandboxed.
func TestNodeChecksTestRunWithoutSandboxIsNotRun(t *testing.T) {
	t.Parallel()
	f := nodeCheckSetup(t)
	addNodeCheckStep(t, f.st, f.repo)
	check := store.NodeCheck{
		ID: nodeCheckID, Step: nodeCheckStepID, Path: testRunPath(nodeCheckStepID, 1), Revision: f.head,
		Argv: []string{"sh", "-c", "echo ran > ran.txt"}, Limit: 60,
	}
	stored, err := f.checks.Run(t.Context(), check)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if stored.State != store.NodeEnded || stored.NotRun != errNoTestRunSandbox.Error() {
		t.Fatalf("stored check = %+v, want ended not run with %q", stored, errNoTestRunSandbox)
	}
	if n := len(f.pools.requested()); n != 0 {
		t.Errorf("grant requests = %d, want none for a test run with no sandbox", n)
	}
	if _, err = os.Lstat(filepath.Join(f.checks.worktrees, nodeCheckID)); err == nil {
		t.Errorf("a worktree was made for a test run with no sandbox")
	}
}

// TestNodeChecksTestRunRunsInItsSandbox: a test run runs as the wrapper over systemd-run, with its sandbox's properties
// naming its own worktree, and its exit is the command's. The stored check keeps the command's own argv.
func TestNodeChecksTestRunRunsInItsSandbox(t *testing.T) {
	t.Parallel()
	systemdRun, runRecord, _ := fakeSandbox(t, fakeSandboxScript)
	home := t.TempDir()
	f := nodeCheckSetupWith(t, func(cfg *NodeChecksConfig) {
		cfg.Sandbox = systemdRun
		cfg.Environ = append(cfg.Environ, "HOME="+home)
	})
	addNodeCheckStep(t, f.st, f.repo)
	argv := []string{"sh", "-c", "pwd; exit 3"}
	check := store.NodeCheck{
		ID: nodeCheckID, Step: nodeCheckStepID, Path: testRunPath(nodeCheckStepID, 1), Revision: f.head,
		Argv: argv, Limit: 60,
	}
	if _, err := f.checks.Run(t.Context(), check); err != nil {
		t.Fatalf("Run: %v", err)
	}
	got, err := f.checks.Await(t.Context(), nodeCheckID)
	if err != nil {
		t.Fatalf("Await: %v", err)
	}
	worktree := filepath.Join(f.checks.worktrees, nodeCheckID)
	if got.State != store.NodeEnded || got.NotRun != "" || got.Exit != 3 || got.Stdout != worktree+"\n" {
		t.Fatalf("awaited check = %+v, want ended with exit 3 after printing its worktree %s", got, worktree)
	}
	if !slices.Equal(got.Argv, argv) {
		t.Errorf("stored argv = %q, want the command's own %q", got.Argv, argv)
	}
	args := recordedLines(t, runRecord)
	for _, want := range []string{
		"--user", "--pipe", "--wait", "--collect", "--expand-environment=no", "--unit=" + testRunUnitPrefix + nodeCheckID,
		"--working-directory=" + worktree, "ProtectHome=read-only", "PrivateTmp=yes", "NoNewPrivileges=yes",
		`TemporaryFileSystem="` + filepath.Dir(f.checks.worktrees) + `":ro`, `BindPaths="` + worktree + `"`,
		"RuntimeMaxSec=65",
	} {
		if !slices.Contains(args, want) {
			t.Errorf("systemd-run args %q have no %q", args, want)
		}
	}
}

// TestTestRunGuardRefusesAWritableHome: a service whose home can be written was not sandboxed, so the guard exits 78
// with why and runs nothing.
func TestTestRunGuardRefusesAWritableHome(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cmd := exec.Command(testRunShellPath, "-c", testRunGuard, "orrery-test-run", "echo ran > ran.txt")
	cmd.Dir = dir
	cmd.Env = []string{"HOME=" + dir, "PATH=" + os.Getenv("PATH")}
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 78 || !strings.Contains(string(out), "did not make") {
		t.Fatalf("guard over a writable home = %v, %q; want exit 78 saying the home was not made read-only", err, out)
	}
	if _, statErr := os.Lstat(filepath.Join(dir, "ran.txt")); statErr == nil {
		t.Error("the guard ran the command over a writable home")
	}
}

// fakeHeldSandboxScript is a fake systemd-run that opens the FIFO %[1]s.ready for writing, which the test's read of it
// waits on, and then runs on until a signal ends it.
const fakeHeldSandboxScript = `#!/bin/sh
: > '%[1]s.ready'
exec sleep 3600
`

// TestTestRunWrapperStopsTheServiceOnTERM: a TERM to the wrapper's process group, as the holder sends at a gate's limit
// or a stop, ends systemd-run's client, which would leave the service running, so the wrapper stops the service with
// systemctl and exits 143.
func TestTestRunWrapperStopsTheServiceOnTERM(t *testing.T) {
	t.Parallel()
	systemdRun, runRecord, stopRecord := fakeSandbox(t, fakeHeldSandboxScript)
	ready := runRecord + ".ready"
	if err := syscall.Mkfifo(ready, 0o600); err != nil {
		t.Fatalf("mkfifo: %v", err)
	}
	argv := testRunSandboxArgv(testRunSandbox{SystemdRun: systemdRun, Unit: "orrery-test-run-x", Command: "true"})
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatalf("start wrapper: %v", err)
	}
	signal, err := os.Open(ready)
	if err != nil {
		t.Fatalf("open ready: %v", err)
	}
	if err = signal.Close(); err != nil {
		t.Fatalf("close ready: %v", err)
	}
	if err = syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM); err != nil {
		t.Fatalf("TERM the wrapper's group: %v", err)
	}
	err = cmd.Wait()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 143 {
		t.Fatalf("wrapper ended %v, want exit 143", err)
	}
	if got, want := recordedLines(t, stopRecord), []string{"--user stop orrery-test-run-x.service"}; !slices.Equal(
		got, want) {
		t.Errorf("systemctl calls = %q, want %q", got, want)
	}
}
