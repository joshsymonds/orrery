//go:build systemd

package enginehost

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

// sandboxProbe is the command TestTestRunSandboxHidesTheMachine runs in a sandbox, with %[1]s the state directory's
// store file and %[2]s a scratch directory outside the worktree. Each line it prints names what it found: what it could
// write or read that it should not, /run's and the home's entries, and the processes it sees.
const sandboxProbe = `echo in > in.txt && echo wrote-worktree
cat '%[1]s' 2>/dev/null && echo read-store
echo out > '%[2]s/out.txt' 2>/dev/null && echo wrote-outside-path
touch "$HOME/.orrery-sandbox-probe" 2>/dev/null && echo wrote-home
cat /run/agenix/* 2>/dev/null && echo read-secret
ls -A "$HOME/.ssh" 2>/dev/null && echo read-ssh
mkdir -p "$HOME/.cache/go-build" && echo poison > "$HOME/.cache/go-build/orrery-sandbox-probe" && echo wrote-cache
echo "run: $(ls -A /run | tr '\n' ' ')"
echo "run-user: $(ls -A /run/user 2>/dev/null | tr '\n' ' ')"
echo "proc: $(ls /proc | grep -E '^[0-9]+$' | tr '\n' ' ')"
echo "net: $(ls /sys/class/net | tr '\n' ' ')"
echo "env: $(env | cut -d= -f1 | tr '\n' ' ')"
exit 5`

// TestTestRunSandboxHidesTheMachine runs a test run's argv under this machine's own systemd-run, as a transient service
// of the user's systemd manager, so it needs one: it is built only with the systemd tag (`just sandbox-test`). The run
// writes its worktree and its own cache, and its exit is the command's. It cannot read the state directory, a secret
// under /run or the home's .ssh, cannot write the home, sees no other process and no network but loopback, and has no
// variable the sandbox did not give it; a write to a
// scratch directory outside the worktree lands in its private /tmp and a write to the home's Go cache in its own cache,
// never on the machine. The seed the test-run file names is copied into the run's own cache, and neither the seed's
// mount point nor the home's .cache is made on the machine for it.
func TestTestRunSandboxHidesTheMachine(t *testing.T) {
	systemdRun, err := exec.LookPath("systemd-run")
	if err != nil {
		t.Fatalf("find systemd-run: %v", err)
	}
	if systemdRun, err = filepath.EvalSymlinks(systemdRun); err != nil {
		t.Fatalf("resolve systemd-run: %v", err)
	}
	worktree, stateDir, _ := sandboxRepoWorktree(t)
	storeFile := filepath.Join(stateDir, "orrery.db")
	if err = os.WriteFile(storeFile, []byte("private\n"), 0o600); err != nil {
		t.Fatalf("write the state directory's store: %v", err)
	}
	outside := t.TempDir()
	home := os.Getenv("HOME")
	probes := []string{
		filepath.Join(home, ".orrery-sandbox-probe"), filepath.Join(home, ".cache", "go-build", "orrery-sandbox-probe"),
		filepath.Join(home, testRunSeedDir),
	}
	seed := filepath.Join(home, ".cache", "orrery-sandbox-probe-seed")
	t.Cleanup(func() {
		for _, probe := range append(probes, seed) {
			_ = os.Remove(probe)
		}
	})
	if err = os.WriteFile(seed, []byte("seeded "+worktree+"\n"), 0o600); err != nil {
		t.Fatalf("write the seed: %v", err)
	}
	config := t.TempDir()
	writeSandboxFile(
		t,
		filepath.Join(config, "orrery", testRunFileName),
		"seed = [\"~/.cache/orrery-sandbox-probe-seed\"]\n",
	)
	command := strings.NewReplacer("%[1]s", storeFile, "%[2]s", outside).Replace(sandboxProbe)
	check := store.NodeCheck{ID: nodeCheckID, Step: nodeCheckStepID, Argv: []string{"sh", "-c", command}, Limit: 120}
	sandbox, err := sandboxChecks(stateDir, systemdRun, append(os.Environ(), "XDG_CONFIG_HOME="+config)).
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
	found := map[string]string{}
	var printed []string
	for line := range strings.SplitSeq(strings.TrimSpace(stdout.String()), "\n") {
		if key, value, ok := strings.Cut(line, ": "); ok {
			found[key] = strings.TrimSpace(value)
			continue
		}
		printed = append(printed, line)
	}
	if !slices.Equal(printed, []string{"wrote-worktree", "wrote-cache"}) {
		t.Errorf("sandboxed run printed %q, want only that it wrote its worktree and its own cache; stderr %q",
			printed, stderr.String())
	}
	for _, entry := range strings.Fields(found["run"]) {
		if entry != "user" && !slices.Contains(sandbox.ReadOnly, "/run/"+entry) {
			t.Errorf("/run in the sandbox holds %q, want only what the PATH reads", entry)
		}
	}
	if found["run-user"] != "" {
		t.Errorf("/run/user in the sandbox holds %q, want it empty", found["run-user"])
	}
	for _, pid := range strings.Fields(found["proc"]) {
		if n, convErr := strconv.Atoi(pid); convErr != nil || n > 100 {
			t.Errorf("/proc in the sandbox lists process %q, want only the sandbox's own few", pid)
		}
	}
	for _, name := range strings.Fields(found["env"]) {
		if !slices.ContainsFunc(
			sandbox.Environ,
			func(entry string) bool { return strings.HasPrefix(entry, name+"=") },
		) &&
			name != "PWD" &&
			name != "SHLVL" &&
			name != "_" {
			t.Errorf("the sandboxed run's environment holds %s, which the sandbox does not give it", name)
		}
	}
	if found["net"] != "lo" {
		t.Errorf("network interfaces in the sandbox = %q, want loopback alone", found["net"])
	}
	if _, statErr := os.Stat(filepath.Join(worktree, "in.txt")); statErr != nil {
		t.Errorf("the worktree's file: %v, want it written", statErr)
	}
	if _, statErr := os.Stat(filepath.Join(sandbox.Cache, "go-build", "orrery-sandbox-probe")); statErr != nil {
		t.Errorf("the run's own cache: %v, want its write there", statErr)
	}
	if copied, readErr := os.ReadFile(filepath.Join(sandbox.Cache, "orrery-sandbox-probe-seed")); readErr != nil ||
		string(copied) != "seeded "+worktree+"\n" {
		t.Errorf("the seed in the run's own cache = %q, %v; want the machine's copy", copied, readErr)
	}
	for _, path := range append([]string{filepath.Join(outside, "out.txt")}, probes...) {
		if _, statErr := os.Lstat(path); !errors.Is(statErr, os.ErrNotExist) {
			t.Errorf("%s on the machine: %v, want the sandboxed write kept off it", path, statErr)
		}
	}
}
