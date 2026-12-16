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
// arguments, one per line, then runs, in the directory --working-directory names, the test run's command: the argument
// after the guard's name, orrery-test-run, which follows env -i, the run's environment and the guard's /bin/sh -c GUARD;
// the seeds follow the command. It makes no namespace, so it runs the command without the guard, whose own tests check
// it, and in the test's own environment.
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
while [ "$#" -gt 0 ] && [ "$1" != orrery-test-run ]; do shift; done
exec /bin/sh -c "$2"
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
// passes its streams through, expands nothing, runs in the worktree, and has every sandbox property: every home, /run and the state directory hidden, a private /tmp, PID namespace and network, no new
// privileges, the worktree and its git directory writable, the repository's git directory readable, the run's own
// cache at the home's .cache, each read-only path bound when it exists, each seed bound read-only when it exists at its
// place under the seed directory, the machine's task and memory bounds, a gate's CPU weight, a stop timeout and a
// runtime bound of the holder's grace; then env -i with the sandbox's environment alone, the guard, the command and the
// seeds.
func TestTestRunSandboxArgv(t *testing.T) {
	t.Parallel()
	got := testRunSandboxArgv(testRunSandbox{
		SystemdRun: "/sw/bin/systemd-run", Unit: "orrery-test-run-abc", Worktree: "/state/node-check-worktrees/abc",
		GitDir: "/repo/.git/worktrees/abc", CommonDir: "/repo/.git", StateDir: "/state", Home: "/home/u",
		Cache: "/state/test-run-cache", ReadOnly: []string{"/home/u/go/pkg/mod", "/run/current-system"},
		Seeds:   []string{"nix/fetcher-cache-v4.sqlite"},
		Environ: []string{"PATH=/bin", "HOME=/home/u"}, Limit: 60, MemoryMax: "50%", TasksMax: 16384,
		Command: "go test ./x",
	})
	want := []string{
		"/bin/sh",
		"-c",
		testRunWrapper,
		"orrery-test-run",
		"/sw/bin/systemctl",
		"orrery-test-run-abc",
		"/sw/bin/systemd-run",
		"--user",
		"--pipe",
		"--wait",
		"--collect",
		"--expand-environment=no",
		"--unit=orrery-test-run-abc",
		"--working-directory=/state/node-check-worktrees/abc",
		"-p",
		"ProtectHome=tmpfs",
		"-p",
		"TemporaryFileSystem=/run:ro",
		"-p",
		`TemporaryFileSystem="/state":ro`,
		"-p",
		"PrivateTmp=yes",
		"-p",
		"PrivatePIDs=yes",
		"-p",
		"PrivateNetwork=yes",
		"-p",
		"NoNewPrivileges=yes",
		"-p",
		`BindPaths="/state/node-check-worktrees/abc"`,
		"-p",
		`BindPaths="/repo/.git/worktrees/abc"`,
		"-p",
		`BindReadOnlyPaths="/repo/.git"`,
		"-p",
		`BindPaths="/state/test-run-cache":"/home/u/.cache"`,
		"-p",
		`BindReadOnlyPaths=-"/home/u/go/pkg/mod"`,
		"-p",
		`BindReadOnlyPaths=-"/run/current-system"`,
		"-p",
		`BindReadOnlyPaths=-"/home/u/.cache/nix/fetcher-cache-v4.sqlite":"/home/u/.orrery-seed/nix/fetcher-cache-v4.sqlite"`,
		"-p",
		"TasksMax=16384",
		"-p",
		"MemoryMax=50%",
		"-p",
		"CPUWeight=20",
		"-p",
		"IOWeight=20",
		"-p",
		"TimeoutStopSec=5",
		"-p",
		"RuntimeMaxSec=65",
		"--",
		"/usr/bin/env",
		"-i",
		"PATH=/bin",
		"HOME=/home/u",
		"/bin/sh",
		"-c",
		testRunGuard,
		"orrery-test-run",
		"go test ./x",
		"nix/fetcher-cache-v4.sqlite",
	}
	if !slices.Equal(got, want) {
		t.Errorf("argv =\n%q\nwant\n%q", got, want)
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

// TestNodeChecksSandboxOfReadsTheEnvironmentAndTheHost: a test run's sandbox takes its bounds and read-only paths from
// the machine's test-run file, falls back to the file's limit for a run with none, reads the worktree's git
// directories from git, keeps of the gate's environment only the variables a shell needs, PATH with its home entries
// read as where they lead and those that stay in the home left out, binds what of /run the PATH reads but the users'
// runtime directories, points the toolchain at the run's own cache with no network to fetch from, makes that cache, and
// names each seed by its place under the home's .cache, for the run to copy. It makes nothing under the home and copies
// no seed itself: systemd makes the mount points in the sandbox, and the run seeds its cache (testRunSeedCache).
func TestNodeChecksSandboxOfReadsTheEnvironmentAndTheHost(t *testing.T) {
	t.Parallel()
	worktree, stateDir, repo := sandboxRepoWorktree(t)
	home, outside := t.TempDir(), t.TempDir()
	profile := filepath.Join(outside, "profile")
	for _, dir := range []string{filepath.Join(profile, "bin"), filepath.Join(home, "go", "bin")} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatalf("make %s: %v", dir, err)
		}
	}
	if err := os.Symlink(profile, filepath.Join(home, ".nix-profile")); err != nil {
		t.Fatalf("link the profile: %v", err)
	}
	seed := filepath.Join(home, ".cache", "tool", "seed.db")
	writeSandboxFile(t, seed, "seeded\n")
	writeSandboxFile(t, filepath.Join(home, ".config", "orrery", testRunFileName),
		"read_only = [\"~/.cache/tool/store\"]\nseed = [\"~/.cache/tool/seed.db\"]\nmemory_max = \"8G\"\n"+
			"tasks_max = 512\nlimit = 90\n")
	path := strings.Join([]string{
		filepath.Join(home, ".nix-profile", "bin"), filepath.Join(home, "go", "bin"), "/run/wrappers/bin",
		"/run/current-system/sw/bin", "/run/user/1000/bin", "/usr/bin", "/run/wrappers/bin",
	}, ":")
	environ := []string{
		"PATH=" + path, "HOME=" + home, "LANG=en_US.UTF-8", "LC_ALL=C", "TERM=xterm", "ANTHROPIC_API_KEY=secret",
		"SSH_AUTH_SOCK=/run/user/1000/ssh", "LANG=C.UTF-8", "LC_BAD%=x",
	}
	check := store.NodeCheck{ID: nodeCheckID, Step: nodeCheckStepID, Argv: []string{"sh", "-c", "go test ./x"}}
	got, err := sandboxChecks(stateDir, "/sw/bin/systemd-run", environ).
		sandboxOf(t.Context(), hostexec.NewLocal(), worktree, check)
	if err != nil {
		t.Fatalf("sandboxOf: %v", err)
	}
	cache := filepath.Join(home, ".cache")
	want := testRunSandbox{
		SystemdRun: "/sw/bin/systemd-run", Unit: testRunUnitPrefix + nodeCheckID, Worktree: worktree,
		GitDir: filepath.Join(repo, ".git", "worktrees", nodeCheckID), CommonDir: filepath.Join(repo, ".git"),
		StateDir: stateDir, Home: home, Cache: filepath.Join(stateDir, testRunCacheName),
		ReadOnly: []string{filepath.Join(home, ".cache", "tool", "store"), "/run/wrappers", "/run/current-system"},
		Seeds:    []string{filepath.Join("tool", "seed.db")},
		Environ: []string{
			"HOME=" + home, "LANG=C.UTF-8", "LC_ALL=C", "TERM=xterm",
			"PATH=" + strings.Join([]string{
				filepath.Join(profile, "bin"), "/run/wrappers/bin", "/run/current-system/sw/bin", "/run/user/1000/bin",
				"/usr/bin",
			}, ":"),
			"XDG_CACHE_HOME=" + cache, "XDG_RUNTIME_DIR=/tmp", "XDG_DATA_HOME=/tmp/xdg-data",
			"XDG_STATE_HOME=/tmp/xdg-state", "XDG_CONFIG_HOME=/tmp/xdg-config",
			"GOCACHE=" + filepath.Join(cache, "go-build"), "GOPROXY=off", "GOSUMDB=off", "GOTOOLCHAIN=local",
			"GRADLE_USER_HOME=" + filepath.Join(cache, "gradle"),
		},
		Limit: 90, MemoryMax: "8G", TasksMax: 512, Command: "go test ./x",
	}
	if !sandboxEqual(got, want) {
		t.Errorf("sandbox =\n%+v\nwant\n%+v", got, want)
	}
	if info, statErr := os.Stat(want.Cache); statErr != nil || !info.IsDir() {
		t.Errorf("the run's cache %s: %v, want it made", want.Cache, statErr)
	}
	if _, statErr := os.Lstat(filepath.Join(want.Cache, "tool")); !errors.Is(statErr, os.ErrNotExist) {
		t.Errorf(
			"the run's cache holds the seed's directory: %v, want the run to copy the seed, not sandboxOf",
			statErr,
		)
	}
	check.Limit = 30
	if got, err = sandboxChecks(stateDir, "/sw/bin/systemd-run", environ).
		sandboxOf(t.Context(), hostexec.NewLocal(), worktree, check); err != nil || got.Limit != 30 {
		t.Errorf("sandbox of a run with a limit = %+v, %v; want its own limit, 30", got, err)
	}
}

// writeSandboxFile writes text to path, making its directory.
func writeSandboxFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("make the directory of %s: %v", path, err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

// TestTestRunConfigDefaultsAndRefusals: with no test-run file a run takes the defaults, the Go module cache readable;
// a file that names a key it does not hold, a memory bound that is no bound, or a bound below 1 is refused with why.
func TestTestRunConfigDefaultsAndRefusals(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	got, err := testRunConfigOf(t.Context(), hostexec.NewLocal(), filepath.Join(dir, "none.toml"))
	want := testRunConfig{
		ReadOnly: []string{
			testRunGoModules,
		},
		MemoryMax: testRunMemoryMax,
		TasksMax:  testRunTasksMax,
		Limit:     testRunLimit,
	}
	if err != nil || !slices.Equal(got.ReadOnly, want.ReadOnly) || got.MemoryMax != want.MemoryMax ||
		got.TasksMax != want.TasksMax || got.Limit != want.Limit || got.Seed != nil {
		t.Errorf("defaults = %+v, %v; want %+v", got, err, want)
	}
	for _, tc := range []struct{ text, want string }{
		{"writable = [\"~/.ssh\"]\n", "names writable"},
		{"memory_max = \"infinity\"\n", `memory_max "infinity" is no size`},
		{"memory_max = \"150%\"\n", `memory_max "150%" is no size`},
		{"tasks_max = 0\n", "tasks_max 0 is below 1"},
		{"limit = -1\n", "limit -1 is below 1"},
	} {
		path := filepath.Join(dir, "test-runs.toml")
		writeSandboxFile(t, path, tc.text)
		if _, err = testRunConfigOf(t.Context(), hostexec.NewLocal(), path); err == nil ||
			!strings.Contains(err.Error(), tc.want) {
			t.Errorf("file %q: error = %v, want one saying %q", tc.text, err, tc.want)
		}
	}
}

// sandboxEqual reports whether two sandboxes name the same things.
func sandboxEqual(a, b testRunSandbox) bool {
	return a.SystemdRun == b.SystemdRun && a.Unit == b.Unit && a.Worktree == b.Worktree && a.GitDir == b.GitDir &&
		a.CommonDir == b.CommonDir && a.StateDir == b.StateDir && a.Home == b.Home && a.Cache == b.Cache &&
		slices.Equal(a.ReadOnly, b.ReadOnly) && slices.Equal(a.Seeds, b.Seeds) && slices.Equal(a.Environ, b.Environ) &&
		a.Limit == b.Limit &&
		a.MemoryMax == b.MemoryMax && a.TasksMax == b.TasksMax && a.Command == b.Command
}

// TestNodeChecksSandboxOfRefusesWhatItCannotMake: with no systemd-run, with no HOME, with a path the sandbox's
// properties cannot name, with a seed outside the home's .cache, or with a test-run file that does not hold, no sandbox
// is made, and the error says why.
func TestNodeChecksSandboxOfRefusesWhatItCannotMake(t *testing.T) {
	t.Parallel()
	worktree, stateDir, _ := sandboxRepoWorktree(t)
	check := store.NodeCheck{ID: nodeCheckID, Step: nodeCheckStepID, Argv: []string{"sh", "-c", "true"}}
	quoted := filepath.Join(t.TempDir(), `a"b`)
	relative, broken, outsideSeed := t.TempDir(), t.TempDir(), t.TempDir()
	writeSandboxFile(t, filepath.Join(relative, ".config", "orrery", testRunFileName), "read_only = [\"mod\"]\n")
	writeSandboxFile(t, filepath.Join(outsideSeed, ".config", "orrery", testRunFileName),
		"seed = [\"~/.cache/../.ssh/id_ed25519\"]\n")
	writeSandboxFile(t, filepath.Join(broken, ".config", "orrery", testRunFileName), "tasks_max = \"many\"\n")
	cases := []struct {
		name, systemdRun string
		environ          []string
		want             string
	}{
		{"no systemd-run", "", []string{"HOME=/home/u"}, "orreryd was started with no --holder-scope"},
		{"no HOME", "/sw/bin/systemd-run", []string{"PATH=/bin"}, "names no HOME"},
		{
			"a quote in the home", "/sw/bin/systemd-run", []string{"HOME=" + quoted},
			"holds a quote, a backslash or a control character",
		},
		{
			"a relative read-only path",
			"/sw/bin/systemd-run",
			[]string{"HOME=" + relative},
			`the path "mod" is not absolute`,
		},
		{
			"a seed outside the home's .cache", "/sw/bin/systemd-run", []string{"HOME=" + outsideSeed},
			"seeds ~/.cache/../.ssh/id_ed25519, which is not under " + filepath.Join(outsideSeed, ".cache"),
		},
		{"a test-run file that does not decode", "/sw/bin/systemd-run", []string{"HOME=" + broken}, "test-runs.toml"},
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
// naming its own worktree, and its exit is the command's. The stored check, its grant request and its process run keep
// the command's own argv, so runs of one command are one command however many checks ran it.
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
	requests := f.pools.requested()
	if len(requests) != 1 || !slices.Equal(requests[0].Command, argv) {
		t.Fatalf("grant requests = %+v, want one for the command's own argv %q", requests, argv)
	}
	runs, err := f.st.ProcessRuns(t.Context(), requests[0].Project)
	if err != nil {
		t.Fatalf("ProcessRuns: %v", err)
	}
	if len(runs) != 1 || !slices.Equal(runs[0].Argv, argv) {
		t.Errorf("process runs = %+v, want one recorded under the command's own argv %q", runs, argv)
	}
	args := recordedLines(t, runRecord)
	env := slices.Index(args, "-i")
	if env < 1 || args[env-1] != testRunEnvPath {
		t.Fatalf("systemd-run args %q run no %s -i, want the run's environment alone", args, testRunEnvPath)
	}
	for _, arg := range args[env+1:] {
		if strings.HasPrefix(arg, "XDG_CONFIG_HOME=") && arg != "XDG_CONFIG_HOME=/tmp/xdg-config" {
			t.Errorf("the run's environment holds the gate's own %q, want only the sandbox's", arg)
		}
	}
	for _, want := range []string{
		"--user", "--pipe", "--wait", "--collect", "--expand-environment=no", "--unit=" + testRunUnitPrefix + nodeCheckID,
		"--working-directory=" + worktree, "HOME=" + home, "ProtectHome=tmpfs", "TemporaryFileSystem=/run:ro",
		"PrivateTmp=yes", "PrivatePIDs=yes", "PrivateNetwork=yes", "NoNewPrivileges=yes",
		`TemporaryFileSystem="` + filepath.Dir(f.checks.worktrees) + `":ro`, `BindPaths="` + worktree + `"`,
		`BindPaths="` + filepath.Join(filepath.Dir(f.checks.worktrees), testRunCacheName) + `":"` +
			filepath.Join(home, ".cache") + `"`,
		"TimeoutStopSec=5", "RuntimeMaxSec=65",
	} {
		if !slices.Contains(args, want) {
			t.Errorf("systemd-run args %q have no %q", args, want)
		}
	}
}

// TestTestRunGuardRefusesWhatIsNoSandbox: a guard that is not the first process of its own PID namespace was not
// sandboxed, so it exits 78 with why and runs nothing.
func TestTestRunGuardRefusesWhatIsNoSandbox(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cmd := exec.Command(testRunShellPath, "-c", testRunGuard, "orrery-test-run", "echo ran > ran.txt")
	cmd.Dir = dir
	cmd.Env = []string{"HOME=" + dir, "PATH=" + os.Getenv("PATH")}
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 78 ||
		!strings.Contains(string(out), "did not give it a PID namespace of its own") {
		t.Fatalf("guard outside a PID namespace = %v, %q; want exit 78 saying so", err, out)
	}
	if _, statErr := os.Lstat(filepath.Join(dir, "ran.txt")); statErr == nil {
		t.Error("the guard ran the command outside its sandbox")
	}
}

// TestTestRunRepeatsReadsNotRunWithoutItsWorktree: two runs of one request that could not start for the same reason,
// each naming its own worktree, repeat each other; another reason does not.
func TestTestRunRepeatsReadsNotRunWithoutItsWorktree(t *testing.T) {
	t.Parallel()
	notRun := func(id, why string) store.NodeCheck {
		return store.NodeCheck{
			ID: id, State: store.NodeEnded,
			NotRun: "could not start: add step worktree at /state/node-check-worktrees/" + id + ": " + why,
		}
	}
	first := notRun("0a1b2c3d4e5f60718293a4b5c6d7e8f9", "exit status 128")
	if !testRunRepeats([]store.NodeCheck{first, notRun("9f8e7d6c5b4a39281706f5e4d3c2b1a0", "exit status 128")}) {
		t.Error("two runs that could not start alike in their own worktrees do not repeat, want a repeat")
	}
	if testRunRepeats([]store.NodeCheck{first, notRun("9f8e7d6c5b4a39281706f5e4d3c2b1a0", "disk full")}) {
		t.Error("two runs that could not start for other reasons repeat, want them apart")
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
