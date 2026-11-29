package enginehost

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

// A test run's command is written by the model that judges an agent gate, so it runs in a sandbox the operating system
// enforces: a transient systemd user service, started by the systemd-run that orreryd's holder scope names, whose
// mount namespace leaves the rest of the machine read-only and hides orrery's own state and the owner's private
// directories (testRunSandboxArgv). A sandbox that cannot be set up fails the run with its reason, and no test run ever
// runs without one.

// testRunWrapper is the script that runs a test run's sandbox under its holder, as /bin/sh -c with the systemctl beside
// systemd-run, the service's unit name, and systemd-run's whole argv as its arguments. It runs systemd-run in the
// background and waits for it. A TERM, INT or HUP, which the holder sends the child's process group at the gate's limit
// or at a stop, stops the service with systemctl, since a signal that ends systemd-run's client leaves the service it
// started running, and then exits 143. The wrapper's exit is systemd-run's, which with --wait is the service's.
const testRunWrapper = `systemctl=$1 unit=$2
shift 2
trap '"$systemctl" --user stop "$unit.service"; exit 143' TERM INT HUP
"$@" &
wait "$!"`

// testRunGuard is the script the service runs first, as /bin/sh -c with the test run's command as its one argument: a
// home the command could write to means the mount namespace was not set up, so the run exits with why
// rather than run the command outside its sandbox: 78, the exit of a run that cannot run as configured (cli.ExitConfig).
// Otherwise it runs the command with /bin/sh -c.
const testRunGuard = `if [ -n "$HOME" ] && [ -w "$HOME" ]; then
  echo "orrery: the test run was not run: its sandbox did not make $HOME read-only" >&2
  exit 78
fi
exec /bin/sh -c "$1"`

// testRunShellPath is the shell a sandboxed test run's wrapper and command run under: an absolute path, since a gate's
// relative program is read from its worktree.
const testRunShellPath = "/bin/sh"

// testRunUnitPrefix starts the unit name of a test run's service. The check's id follows it.
const testRunUnitPrefix = "orrery-test-run-"

// errNoTestRunSandbox is why a test run does not run when orreryd names no systemd-run.
var errNoTestRunSandbox = errors.New(
	"a test run runs only in its sandbox, a systemd user service that systemd-run starts, and orreryd was started " +
		"with no --holder-scope naming systemd-run, so this one was not run")

// testRunSandbox is what one test run's sandbox is made of, each path absolute and as the run's host names it.
// SystemdRun starts the service. Worktree is the run's own worktree, its working directory, and GitDir that worktree's
// own git directory, both writable; CommonDir is the repository's git directory, readable. StateDir is orrery's state
// directory, hidden but for the worktree and Writable entries that lie in it. Hidden are the other directories hidden
// from the run, each one the host holds, and Writable the directories the run may write besides its worktree, each
// bound only when the host holds it. Runtime, when set, is the runtime directory, given an empty private one in its
// place. Environ names the variables the service takes from the gate's environment. Limit is the run's limit in seconds,
// 0 for none.
type testRunSandbox struct {
	SystemdRun string
	Unit       string
	Worktree   string
	GitDir     string
	CommonDir  string
	StateDir   string
	Hidden     []string
	Writable   []string
	Runtime    string
	Environ    []string
	Limit      int64
	Command    string
}

// testRunSandboxArgv returns the argv that runs sandbox's command in its sandbox: testRunWrapper, then systemd-run as a
// transient user service named sandbox.Unit that passes its standard streams through, waits for the service and exits
// with its exit, collects the unit however it ended, expands no variable in the command, and runs in the worktree with
// the named variables of the gate's environment. Its properties:
//
//   - ProtectHome=read-only, so every home directory and the runtime directories under /run/user are read-only;
//   - PrivateTmp=yes, so /tmp and /var/tmp are the run's own;
//   - NoNewPrivileges=yes;
//   - TemporaryFileSystem over the state directory, read-only, and over each hidden directory, so none of what they
//     hold can be read;
//   - TemporaryFileSystem over the runtime directory, writable and empty, so the run reaches none of the sockets the
//     real one holds and a tool that keeps its runtime files there still works;
//   - BindPaths of the worktree and its git directory, BindReadOnlyPaths of the repository's git directory, and
//     BindPaths of each writable directory, each `-` prefixed so that a directory the host lacks is skipped;
//   - CPUWeight of a gate's scope (holder.GateCPUWeight), since the service runs outside its holder's scope and would
//     otherwise take the CPU from conversations as no other gate does;
//   - RuntimeMaxSec of the limit and the holder's grace, when there is a limit, so a service whose holder never stopped
//     it ends no later than the holder would have killed it.
//
// The service runs testRunGuard and then the command, each under /bin/sh -c.
func testRunSandboxArgv(sandbox testRunSandbox) []string {
	systemctl := filepath.Join(filepath.Dir(sandbox.SystemdRun), "systemctl")
	argv := []string{
		testRunShellPath, "-c", testRunWrapper, "orrery-test-run", systemctl, sandbox.Unit,
		sandbox.SystemdRun, "--user", "--pipe", "--wait", "--collect", "--expand-environment=no",
		"--unit=" + sandbox.Unit, "--working-directory=" + sandbox.Worktree,
	}
	for _, name := range sandbox.Environ {
		argv = append(argv, "--setenv="+name)
	}
	property := func(value string) { argv = append(argv, "-p", value) }
	property("ProtectHome=read-only")
	property("PrivateTmp=yes")
	property("NoNewPrivileges=yes")
	property("TemporaryFileSystem=" + systemdQuoted(sandbox.StateDir) + ":ro")
	for _, path := range sandbox.Hidden {
		property("TemporaryFileSystem=" + systemdQuoted(path) + ":ro")
	}
	if sandbox.Runtime != "" {
		property("TemporaryFileSystem=" + systemdQuoted(sandbox.Runtime))
	}
	property("BindPaths=" + systemdQuoted(sandbox.Worktree))
	property("BindPaths=" + systemdQuoted(sandbox.GitDir))
	property("BindReadOnlyPaths=" + systemdQuoted(sandbox.CommonDir))
	for _, path := range sandbox.Writable {
		property("BindPaths=-" + systemdQuoted(path))
	}
	property("CPUWeight=" + strconv.Itoa(holder.GateCPUWeight))
	if sandbox.Limit > 0 {
		grace := int64(holder.DefaultGrace.Seconds())
		property("RuntimeMaxSec=" + strconv.FormatInt(sandbox.Limit+grace, 10))
	}
	return append(argv, "--", testRunShellPath, "-c", testRunGuard, "orrery-test-run", sandbox.Command)
}

// systemdQuoted returns path in double quotes, as a systemd path property reads a path that may hold a space or a
// colon. testRunPaths refuses a path with a character the quotes cannot hold.
func systemdQuoted(path string) string {
	return `"` + path + `"`
}

// sandboxPathRefused returns why path cannot be named in a sandbox property, or "" when it can: it must be absolute,
// and hold no double quote, backslash or control character, which systemd reads as quoting or escapes.
func sandboxPathRefused(path string) string {
	switch {
	case !filepath.IsAbs(path):
		return fmt.Sprintf("the path %q is not absolute", path)
	case strings.ContainsFunc(path, func(r rune) bool { return r == '"' || r == '\\' || r < ' ' || r == 0x7f }):
		return fmt.Sprintf("the path %q holds a quote, a backslash or a control character", path)
	}
	return ""
}

// envName matches the name of a variable the service takes from the gate's environment: a name systemd sets, letters,
// digits and underscores, not led by a digit. A name it refuses, such as a shell function bash exports as
// BASH_FUNC_name%%, is not passed, since systemd-run would refuse the whole run for it.
var envName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// sandboxOf returns the sandbox check, a test run of a step, runs in on host, in worktree: the paths testRunSandbox
// names, read from the gate's environment and the host. The home is the environment's HOME, which a sandbox needs to
// hide the owner's private directories: its .claude, and its configuration directory, XDG_CONFIG_HOME or .config. The
// writable directories are its cache directory, XDG_CACHE_HOME or .cache, where build tools keep their caches, the
// Gradle home GRADLE_USER_HOME names, which orreryd keeps in its state directory (GradleEnviron), and what that home's
// links to the user's own Gradle home lead to (gradleSharedTargets). The runtime directory is XDG_RUNTIME_DIR. The
// service takes each variable of the gate's environment whose name systemd can set (envName). A hidden directory or
// runtime directory the host does not hold is left out, since a mount over it would create it. A sandbox that cannot
// be made is an error that says why.
func (n *NodeChecks) sandboxOf(
	ctx context.Context, host hostexec.Host, worktree string, check store.NodeCheck,
) (testRunSandbox, error) {
	if n.sandbox == "" {
		return testRunSandbox{}, errNoTestRunSandbox
	}
	getenv := stepGetenv(n.environ)
	home := getenv("HOME")
	if home == "" {
		return testRunSandbox{}, errors.New(
			"the gate environment names no HOME, so the test run's sandbox cannot hide the owner's directories")
	}
	dirs, err := stepGit(ctx, host, worktree, "rev-parse", "--path-format=absolute", "--git-dir", "--git-common-dir")
	if err != nil {
		return testRunSandbox{}, fmt.Errorf("read the git directories of the test run's worktree: %w", err)
	}
	gitDir, commonDir, _ := strings.Cut(dirs, "\n")
	orHome := func(name, under string) string {
		if value := getenv(name); value != "" {
			return value
		}
		return filepath.Join(home, under)
	}
	sandbox := testRunSandbox{
		SystemdRun: n.sandbox, Unit: testRunUnitPrefix + check.ID, Worktree: worktree,
		GitDir: gitDir, CommonDir: strings.TrimSpace(commonDir), StateDir: filepath.Dir(n.worktrees),
		Limit: check.Limit, Command: testRunCommand(check.Argv), Environ: sandboxEnviron(n.environ),
	}
	if sandbox.Hidden, err = hostHeld(ctx, host, filepath.Join(home, ".claude"),
		orHome("XDG_CONFIG_HOME", ".config")); err != nil {
		return testRunSandbox{}, err
	}
	if runtime := getenv("XDG_RUNTIME_DIR"); runtime != "" {
		held, heldErr := hostHeld(ctx, host, runtime)
		if heldErr != nil {
			return testRunSandbox{}, heldErr
		}
		if len(held) > 0 {
			sandbox.Runtime = runtime
		}
	}
	sandbox.Writable = []string{orHome("XDG_CACHE_HOME", ".cache")}
	if gradle := getenv(gradleHomeVar); gradle != "" {
		shared, sharedErr := gradleSharedTargets(ctx, host, gradle)
		if sharedErr != nil {
			return testRunSandbox{}, sharedErr
		}
		sandbox.Writable = append(append(sandbox.Writable, gradle), shared...)
	}
	if refused := sandboxPathsRefused(sandbox); refused != nil {
		return testRunSandbox{}, refused
	}
	return sandbox, nil
}

// sandboxEnviron returns the names of the variables of environ, as a gate holds it (gateEnviron), that the service
// takes: each name systemd can set (envName), once, in the order environ first names it.
func sandboxEnviron(environ []string) []string {
	var names []string
	for _, entry := range gateEnviron(environ) {
		if name, _, _ := strings.Cut(entry, "="); envName.MatchString(name) && !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	return names
}

// sandboxPathsRefused returns an error saying why, when a path sandbox names cannot be named in its properties
// (sandboxPathRefused), and nil when each can.
func sandboxPathsRefused(sandbox testRunSandbox) error {
	paths := []string{sandbox.Worktree, sandbox.GitDir, sandbox.CommonDir, sandbox.StateDir}
	if sandbox.Runtime != "" {
		paths = append(paths, sandbox.Runtime)
	}
	paths = append(append(paths, sandbox.Hidden...), sandbox.Writable...)
	for _, path := range paths {
		if why := sandboxPathRefused(path); why != "" {
			return fmt.Errorf("the test run's sandbox cannot be made: %s", why)
		}
	}
	return nil
}

// hostHeld returns those of paths host holds (hostHolds), in order.
func hostHeld(ctx context.Context, host hostexec.Host, paths ...string) ([]string, error) {
	var held []string
	for _, path := range paths {
		holds, err := hostHolds(ctx, host, path)
		if err != nil {
			return nil, err
		}
		if holds {
			held = append(held, path)
		}
	}
	return held, nil
}

// gradleSharedTargets returns where the entries of the Gradle home at gradle that GradleEnviron links to the user's own
// Gradle home lead (gradleShared), each the host holds: Gradle writes its caches through those links, so the sandbox
// binds what they name as well as the home itself. An entry the host does not hold leads nowhere.
func gradleSharedTargets(ctx context.Context, host hostexec.Host, gradle string) ([]string, error) {
	var targets []string
	for _, name := range gradleShared() {
		entry := filepath.Join(gradle, name)
		target, err := host.EvalSymlinks(ctx, entry)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			continue
		case err != nil:
			return nil, fmt.Errorf("read %s for the test run's sandbox: %w", entry, err)
		}
		if target != entry && !slices.Contains(targets, target) {
			targets = append(targets, target)
		}
	}
	return targets, nil
}

// hostHolds reports whether host holds path, a symlink read as what it names. A path that does not exist is not held;
// any other failure to read it is an error.
func hostHolds(ctx context.Context, host hostexec.Host, path string) (bool, error) {
	_, err := host.Stat(ctx, path)
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, fs.ErrNotExist):
		return false, nil
	}
	return false, fmt.Errorf("read %s for the test run's sandbox: %w", path, err)
}
