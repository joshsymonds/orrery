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

	"github.com/BurntSushi/toml"

	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

// A test run's command is written by the model that judges an agent gate, so it runs in a sandbox the operating system
// enforces: a transient systemd user service, started by the systemd-run that orreryd's holder scope names, whose
// namespaces hide every home directory, /run and orrery's own state, give it no network but its own loopback and no
// process but its own, and bind back only its worktree, its repository read-only, the toolchain and the seeds the
// machine's test-run file names read-only, and a cache of its own that nothing outside a sandbox reads
// (testRunSandboxArgv). A sandbox that cannot be set up fails the run with its reason, and no test run ever runs without
// one.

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

// testRunRefuse is the shell function the guard and its seeding refuse a run with: it writes why the sandbox did not
// hold to stderr and exits 78, the exit of a run that cannot run as configured (cli.ExitConfig).
const testRunRefuse = `refuse() {
  echo "orrery: the test run was not run: its sandbox $1" >&2
  exit 78
}
`

// testRunSeedDir is the directory under the home where a test run's sandbox binds each seed read-only, at the seed's
// place under the home's .cache: the run reads it there, since the home's .cache is the run's own cache.
const testRunSeedDir = ".orrery-seed"

// testRunSeedCache is the shell function seed_cache, which copies each of its arguments, a seed's path under the home's
// .cache, from where the sandbox binds it (testRunSeedDir) into the run's own cache at that path, when the copy there is
// missing or differs. A seed the sandbox did not bind, since the host lacks it, is left alone. The copy is written beside
// its place and renamed over it, so a run that reads the seed while another copies it reads the old copy or the new
// one, never half of one. A copy that fails refuses the run (testRunRefuse).
const testRunSeedCache = `seed_cache() {
  for seed; do
    from="$HOME/` + testRunSeedDir + `/$seed" to="$HOME/.cache/$seed" writing=
    [ -f "$from" ] || continue
    cmp -s "$from" "$to" 2>/dev/null && continue
    if ! { mkdir -p "${to%/*}" && writing=$(mktemp "$to.orrery-seed.XXXXXX") && cp "$from" "$writing" &&
      mv -f "$writing" "$to"; }; then
      [ -z "$writing" ] || rm -f "$writing"
      refuse "could not copy the seed $seed into its cache"
    fi
  done
}
`

// testRunGuard is the script the service runs first, as /bin/sh -c with the test run's command as its first argument
// and the sandbox's seeds, each a path under the home's .cache, after it. It checks that the sandbox's namespaces hold,
// and refuses the run (testRunRefuse) with what failed when one does not: it is the first process of its own PID
// namespace, it can write no home, and its network holds no interface but loopback. Then it copies each seed into the
// run's own cache (testRunSeedCache), and runs the command with /bin/sh -c in its place, so the command is the
// namespace's first process.
const testRunGuard = testRunRefuse + testRunSeedCache + `[ "$$" = 1 ] || refuse "did not give it a PID namespace of its own (it runs as process $$)"
if [ -n "$HOME" ] && [ -w "$HOME" ]; then refuse "did not hide $HOME"; fi
for link in /sys/class/net/*; do
  [ "$link" = /sys/class/net/lo ] || refuse "left it the network interface ${link##*/}"
done
command=$1
shift
seed_cache "$@"
exec /bin/sh -c "$command"`

// testRunShellPath is the shell a sandboxed test run's wrapper and command run under: an absolute path, since a gate's
// relative program is read from its worktree.
const testRunShellPath = "/bin/sh"

// testRunEnvPath is the env that starts a sandboxed test run's guard with its whole environment and nothing else, so
// none of the user manager's own environment, which a service otherwise takes, reaches the run.
const testRunEnvPath = "/usr/bin/env"

// testRunUnitPrefix starts the unit name of a test run's service. The check's id follows it.
const testRunUnitPrefix = "orrery-test-run-"

// testRunCacheName is the directory under orrery's state directory that holds the cache every test run shares, bound in
// each run at its home's .cache. Nothing outside a sandbox reads it.
const testRunCacheName = "test-run-cache"

// testRunFileName is the machine's test-run file, in the orrery config directory beside the pool file.
const testRunFileName = "test-runs.toml"

// The defaults of the machine's test-run file (testRunConfig): a run's memory is held to half the machine's, its tasks
// to testRunTasksMax, a run with no limit of its own ends after testRunLimit seconds, and the Go module cache in its
// default place is readable.
const (
	testRunMemoryMax = "50%"
	testRunTasksMax  = 16384
	testRunLimit     = 3600
	testRunGoModules = "~/go/pkg/mod"
)

// errNoTestRunSandbox is why a test run does not run when orreryd names no systemd-run.
var errNoTestRunSandbox = errors.New(
	"a test run runs only in its sandbox, a systemd user service that systemd-run starts, and orreryd was started " +
		"with no --holder-scope naming systemd-run, so this one was not run")

// testRunConfig is the machine's test-run file, $XDG_CONFIG_HOME/orrery/test-runs.toml, as the run's host holds it:
// ReadOnly are the paths a run may read, bound read-only where they are, such as a Go module cache and the caches a
// build tool reads to work offline; Seed are files under the home's .cache that each run copies into its own cache
// whenever the machine's copy differs, for a cache a tool must write but should start from; MemoryMax is the service's
// MemoryMax, TasksMax its TasksMax, and Limit how many seconds a run with no limit of its own may take. A path may start
// with ~/, read as the home. A key the file leaves out keeps its default.
type testRunConfig struct {
	ReadOnly  []string `toml:"read_only"`
	Seed      []string `toml:"seed"`
	MemoryMax string   `toml:"memory_max"`
	TasksMax  int64    `toml:"tasks_max"`
	Limit     int64    `toml:"limit"`
}

// memoryMax matches a MemoryMax the test-run file may give: a size in bytes with an optional K, M, G or T, or a
// percentage of the machine's memory from 1 to 100. infinity is no cap, so it is refused.
var memoryMax = regexp.MustCompile(`^(?:[1-9][0-9]*[KMGT]?|(?:[1-9][0-9]?|100)%)$`)

// testRunConfigOf reads the machine's test-run file at path on host, the defaults when the host holds none. A file that
// does not decode, names a key it does not know, or gives a value out of range is an error that says so.
func testRunConfigOf(ctx context.Context, host hostexec.Host, path string) (testRunConfig, error) {
	cfg := testRunConfig{
		ReadOnly: []string{
			testRunGoModules,
		},
		MemoryMax: testRunMemoryMax,
		TasksMax:  testRunTasksMax,
		Limit:     testRunLimit,
	}
	data, err := host.ReadFile(ctx, path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return cfg, nil
	case err != nil:
		return testRunConfig{}, fmt.Errorf("read the machine's test-run file %s: %w", path, err)
	}
	meta, err := toml.Decode(string(data), &cfg)
	if err != nil {
		return testRunConfig{}, fmt.Errorf("the machine's test-run file %s: %w", path, err)
	}
	if undecoded := meta.Undecoded(); len(undecoded) > 0 {
		return testRunConfig{}, fmt.Errorf("the machine's test-run file %s names %s, which it does not hold", path,
			undecoded[0])
	}
	switch {
	case !memoryMax.MatchString(cfg.MemoryMax):
		return testRunConfig{}, fmt.Errorf("the machine's test-run file %s: memory_max %q is no size such as 8G or "+
			"percentage such as 50%%", path, cfg.MemoryMax)
	case cfg.TasksMax < 1:
		return testRunConfig{}, fmt.Errorf(
			"the machine's test-run file %s: tasks_max %d is below 1",
			path,
			cfg.TasksMax,
		)
	case cfg.Limit < 1:
		return testRunConfig{}, fmt.Errorf("the machine's test-run file %s: limit %d is below 1", path, cfg.Limit)
	}
	return cfg, nil
}

// testRunSandbox is what one test run's sandbox is made of, each path absolute and as the run's host names it.
// SystemdRun starts the service, named Unit. Worktree is the run's own worktree, its working directory, and GitDir that
// worktree's own git directory, both writable; CommonDir is the repository's git directory, readable. StateDir is
// orrery's state directory, hidden. Home is the home, hidden but for what the sandbox binds in it; Cache is the cache
// every test run shares, bound writable at Home/.cache. ReadOnly are the paths bound read-only where they are: the
// toolchain the machine's test-run file names, and what of /run the PATH reads. Seeds are the test-run file's seeds,
// each a path under Home/.cache, which the run copies into its cache (testRunSeedCache). Environ is the service's whole
// environment. Limit bounds the run in seconds, MemoryMax and TasksMax its memory and tasks.
type testRunSandbox struct {
	SystemdRun string
	Unit       string
	Worktree   string
	GitDir     string
	CommonDir  string
	StateDir   string
	Home       string
	Cache      string
	ReadOnly   []string
	Seeds      []string
	Environ    []string
	Limit      int64
	MemoryMax  string
	TasksMax   int64
	Command    string
}

// testRunSandboxArgv returns the argv that runs sandbox's command in its sandbox: testRunWrapper, then systemd-run as a
// transient user service named sandbox.Unit that passes its standard streams through, waits for the service and exits
// with its exit, collects the unit however it ended, expands no variable in the command, and runs in the worktree. Its
// properties:
//
//   - ProtectHome=tmpfs, so every home directory, /root and /run/user are empty and read-only;
//   - TemporaryFileSystem over /run and over the state directory, read-only, so nothing they hold can be read, the
//     machine's secrets, its sockets and orrery's store among them;
//   - PrivateTmp=yes, PrivatePIDs=yes and PrivateNetwork=yes, so /tmp and /var/tmp are the run's own, it sees no
//     process but its own, and it reaches no network but its own loopback; NoNewPrivileges=yes;
//   - BindPaths of the worktree and its git directory, BindReadOnlyPaths of the repository's git directory, BindPaths of
//     the run's own cache at the home's .cache, BindReadOnlyPaths of each read-only path, and BindReadOnlyPaths of each
//     seed at its place under testRunSeedDir, each `-` prefixed so that a path the host lacks is skipped. systemd makes
//     each mount point in the sandbox's own home, so none need be on the host;
//   - TasksMax and MemoryMax, so a fork bomb or a leak stops at the machine's bound, CPUWeight of a gate's scope
//     (hostexec.GateCPUWeight), and IOWeight of a gate's scope (hostexec.GateIOWeight), since the service runs outside
//     its holder's scope and the gate slice both, TimeoutStopSec of the holder's grace,
//     since the command is the namespace's first process and ignores a TERM it does not handle, and RuntimeMaxSec of the
//     limit and that grace, so a service its holder never stopped ends no later than the holder would have killed it.
//
// The service runs `env -i` with sandbox.Environ, so the run has that environment and nothing of the caller's or of the
// user manager's, then testRunGuard with the command and the seeds, and the command, each under /bin/sh -c.
func testRunSandboxArgv(sandbox testRunSandbox) []string {
	systemctl := filepath.Join(filepath.Dir(sandbox.SystemdRun), "systemctl")
	argv := []string{
		testRunShellPath, "-c", testRunWrapper, "orrery-test-run", systemctl, sandbox.Unit,
		sandbox.SystemdRun, "--user", "--pipe", "--wait", "--collect", "--expand-environment=no",
		"--unit=" + sandbox.Unit, "--working-directory=" + sandbox.Worktree,
	}
	grace := int64(hostexec.StopGrace.Seconds())
	property := func(value string) { argv = append(argv, "-p", value) }
	property("ProtectHome=tmpfs")
	property("TemporaryFileSystem=/run:ro")
	property("TemporaryFileSystem=" + systemdQuoted(sandbox.StateDir) + ":ro")
	property("PrivateTmp=yes")
	property("PrivatePIDs=yes")
	property("PrivateNetwork=yes")
	property("NoNewPrivileges=yes")
	property("BindPaths=" + systemdQuoted(sandbox.Worktree))
	property("BindPaths=" + systemdQuoted(sandbox.GitDir))
	property("BindReadOnlyPaths=" + systemdQuoted(sandbox.CommonDir))
	property("BindPaths=" + systemdQuoted(sandbox.Cache) + ":" + systemdQuoted(filepath.Join(sandbox.Home, ".cache")))
	for _, path := range sandbox.ReadOnly {
		property("BindReadOnlyPaths=-" + systemdQuoted(path))
	}
	for _, seed := range sandbox.Seeds {
		property("BindReadOnlyPaths=-" + systemdQuoted(filepath.Join(sandbox.Home, ".cache", seed)) + ":" +
			systemdQuoted(filepath.Join(sandbox.Home, testRunSeedDir, seed)))
	}
	property("TasksMax=" + strconv.FormatInt(sandbox.TasksMax, 10))
	property("MemoryMax=" + sandbox.MemoryMax)
	property("CPUWeight=" + strconv.Itoa(hostexec.GateCPUWeight))
	property("IOWeight=" + strconv.Itoa(hostexec.GateIOWeight))
	property("TimeoutStopSec=" + strconv.FormatInt(grace, 10))
	property("RuntimeMaxSec=" + strconv.FormatInt(sandbox.Limit+grace, 10))
	argv = append(argv, "--", testRunEnvPath, "-i")
	argv = append(argv, sandbox.Environ...)
	argv = append(argv, testRunShellPath, "-c", testRunGuard, "orrery-test-run", sandbox.Command)
	return append(argv, sandbox.Seeds...)
}

// systemdQuoted returns path in double quotes, as a systemd path property reads a path that may hold a space or a
// colon. sandboxPathRefused refuses a path with a character the quotes cannot hold.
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

// testRunKept are the variables of the gate's environment a test run keeps, besides each LC_ one: what a shell and a
// toolchain need to read the machine's files, its locale and its time zone. PATH is kept as testRunSearchPath reads it. No
// other variable of orreryd's environment reaches a run, so no token, header or socket it holds does.
func testRunKept() []string {
	return []string{"HOME", "USER", "LOGNAME", "LANG", "TERM", "TZ", "TZDIR", "LOCALE_ARCHIVE"}
}

// sandboxOf returns the sandbox check, a test run of a step, runs in on host, in worktree: the paths, bounds and
// environment testRunSandbox names, read from the gate's environment, the machine's test-run file and the host. The
// home is the environment's HOME; a run cannot be sandboxed without one. The run's cache is testRunCacheName under the
// state directory, made when missing. Nothing else is made or read under the home on the host, which a remote host's
// node agent refuses outside its roots: systemd makes the mount points in the sandbox's own home, and the run copies
// each seed of the test-run file into its cache itself (testRunSeedsOf, testRunSeedCache). The environment is the kept
// variables (testRunKept), PATH (testRunSearchPath), and the variables that point a toolchain at the run's own places: its
// cache, a private /tmp for its runtime, data, state and configuration directories, Go's cache in its cache, Gradle's
// home in its cache, and Go with no module proxy and no toolchain download, so a module the cache lacks fails at once
// rather than waits on a network the run does not have. A sandbox that cannot be made is an error that says why.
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
			"the gate environment names no HOME, so the test run's sandbox cannot place its cache")
	}
	cfg, err := testRunConfigOf(ctx, host, testRunFile(getenv, home))
	if err != nil {
		return testRunSandbox{}, err
	}
	dirs, err := stepGit(ctx, host, worktree, "rev-parse", "--path-format=absolute", "--git-dir", "--git-common-dir")
	if err != nil {
		return testRunSandbox{}, fmt.Errorf("read the git directories of the test run's worktree: %w", err)
	}
	gitDir, commonDir, _ := strings.Cut(dirs, "\n")
	stateDir := filepath.Dir(n.worktrees)
	sandbox := testRunSandbox{
		SystemdRun: n.sandbox, Unit: testRunUnitPrefix + check.ID, Worktree: worktree, GitDir: gitDir,
		CommonDir: strings.TrimSpace(commonDir), StateDir: stateDir, Home: home,
		Cache: filepath.Join(stateDir, testRunCacheName), Limit: check.Limit, MemoryMax: cfg.MemoryMax,
		TasksMax: cfg.TasksMax, Command: testRunCommand(check.Argv),
	}
	if sandbox.Limit <= 0 {
		sandbox.Limit = cfg.Limit
	}
	for _, path := range cfg.ReadOnly {
		sandbox.ReadOnly = append(sandbox.ReadOnly, homePath(path, home))
	}
	path, runtime, err := testRunSearchPath(ctx, host, getenv("PATH"), home)
	if err != nil {
		return testRunSandbox{}, err
	}
	sandbox.ReadOnly = append(sandbox.ReadOnly, runtime...)
	if sandbox.Seeds, err = testRunSeedsOf(cfg.Seed, home); err != nil {
		return testRunSandbox{}, err
	}
	sandbox.Environ = testRunEnviron(n.environ, path, home)
	if refused := sandboxPathsRefused(sandbox); refused != nil {
		return testRunSandbox{}, refused
	}
	if err = host.MkdirAll(ctx, sandbox.Cache, gradleHomeMode); err != nil {
		return testRunSandbox{}, fmt.Errorf("make %s for the test run's sandbox: %w", sandbox.Cache, err)
	}
	return sandbox, nil
}

// testRunSeedsOf returns each of seeds, the test-run file's seeds, as its path under the home's .cache, where the run's
// own cache is bound. A seed that is not under the home's .cache is an error that says so.
func testRunSeedsOf(seeds []string, home string) ([]string, error) {
	under := filepath.Join(home, ".cache")
	var rels []string
	for _, seed := range seeds {
		rel, err := filepath.Rel(under, homePath(seed, home))
		if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, "../") {
			return nil, fmt.Errorf("the machine's test-run file seeds %s, which is not under %s", seed, under)
		}
		rels = append(rels, rel)
	}
	return rels, nil
}

// testRunFile returns the path of the machine's test-run file, as getenv names the orrery config directory.
func testRunFile(getenv func(string) string, home string) string {
	if config := getenv("XDG_CONFIG_HOME"); config != "" {
		return filepath.Join(config, "orrery", testRunFileName)
	}
	return filepath.Join(home, ".config", "orrery", testRunFileName)
}

// homePath returns path with a leading ~/ read as home.
func homePath(path, home string) string {
	if rest, found := strings.CutPrefix(path, "~/"); found {
		return filepath.Join(home, rest)
	}
	return path
}

// testRunSearchPath returns the PATH a test run runs with, and the parts of /run it reads, which the sandbox binds read-only:
// each entry of path, the gate environment's PATH, in order, except that an entry in the home, which the sandbox hides,
// is read as the directory it leads to on host, kept when that lies outside the home, as a profile's link into the
// Nix store does, and left out otherwise. For each entry under /run, its first directory there, /run/current-system
// say, is read, except /run/user, the users' runtime directories.
func testRunSearchPath(ctx context.Context, host hostexec.Host, path, home string) (string, []string, error) {
	var kept, runtime []string
	inHome := func(dir string) bool { return dir == home || strings.HasPrefix(dir, home+"/") }
	for _, entry := range filepath.SplitList(path) {
		if entry == "" {
			continue
		}
		if inHome(entry) {
			resolved, err := host.EvalSymlinks(ctx, entry)
			switch {
			case errors.Is(err, fs.ErrNotExist):
				continue
			case err != nil:
				return "", nil, fmt.Errorf("read PATH entry %s for the test run's sandbox: %w", entry, err)
			}
			if inHome(resolved) {
				continue
			}
			entry = resolved
		}
		if rest, found := strings.CutPrefix(entry, "/run/"); found {
			top, _, _ := strings.Cut(rest, "/")
			if dir := "/run/" + top; top != "" && top != "user" && !slices.Contains(runtime, dir) {
				runtime = append(runtime, dir)
			}
		}
		if !slices.Contains(kept, entry) {
			kept = append(kept, entry)
		}
	}
	return strings.Join(kept, string(filepath.ListSeparator)), runtime, nil
}

// testRunEnviron returns a test run's whole environment, NAME=VALUE: the kept variables of environ (testRunKept) and
// each LC_ one, the last value of each, then PATH, then the variables that point a toolchain at the run's own places.
func testRunEnviron(environ []string, path, home string) []string {
	getenv := stepGetenv(environ)
	var out []string
	var names []string
	keep := testRunKept()
	for _, entry := range environ {
		name, _, _ := strings.Cut(entry, "=")
		kept := slices.Contains(keep, name) || (strings.HasPrefix(name, "LC_") && envName.MatchString(name))
		if kept && !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	for _, name := range names {
		out = append(out, name+"="+getenv(name))
	}
	cache := filepath.Join(home, ".cache")
	return append(out,
		"PATH="+path,
		"XDG_CACHE_HOME="+cache,
		"XDG_RUNTIME_DIR=/tmp",
		"XDG_DATA_HOME=/tmp/xdg-data",
		"XDG_STATE_HOME=/tmp/xdg-state",
		"XDG_CONFIG_HOME=/tmp/xdg-config",
		"GOCACHE="+filepath.Join(cache, "go-build"),
		"GOPROXY=off",
		"GOSUMDB=off",
		"GOTOOLCHAIN=local",
		gradleHomeVar+"="+filepath.Join(cache, "gradle"),
	)
}

// envName matches a variable name env reads as one: letters, digits and underscores, not led by a digit.
var envName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// sandboxPathsRefused returns an error saying why, when a path sandbox names cannot be named in its properties
// (sandboxPathRefused), and nil when each can.
func sandboxPathsRefused(sandbox testRunSandbox) error {
	named := []string{
		sandbox.Worktree,
		sandbox.GitDir,
		sandbox.CommonDir,
		sandbox.StateDir,
		sandbox.Home,
		sandbox.Cache,
	}
	paths := make([]string, 0, len(named)+2*len(sandbox.Seeds)+len(sandbox.ReadOnly))
	paths = append(paths, named...)
	for _, seed := range sandbox.Seeds {
		paths = append(paths,
			filepath.Join(sandbox.Home, ".cache", seed), filepath.Join(sandbox.Home, testRunSeedDir, seed))
	}
	for _, path := range append(paths, sandbox.ReadOnly...) {
		if why := sandboxPathRefused(path); why != "" {
			return fmt.Errorf("the test run's sandbox cannot be made: %s", why)
		}
	}
	return nil
}
