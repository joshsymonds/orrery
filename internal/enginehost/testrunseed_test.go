package enginehost

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

// errOutsideRoots is the error rootedHost refuses a path with, as a remote host's node agent refuses a file op on a path
// outside its roots.
var errOutsideRoots = errors.New("node: path lies outside the agent's roots")

// rootedHost is the local host whose file ops refuse every path outside its roots, as a remote host's node agent
// does (internal/node: Agent.checkPaths). Git and Command run as the local host runs them.
type rootedHost struct {
	hostexec.Host
	roots []string
}

// check returns nil when every path lies under one of h's roots, and an error wrapping errOutsideRoots otherwise.
func (h rootedHost) check(paths ...string) error {
	for _, path := range paths {
		if !slices.ContainsFunc(h.roots, func(root string) bool {
			return path == root || strings.HasPrefix(path, root+"/")
		}) {
			return fmt.Errorf("%w: %s", errOutsideRoots, path)
		}
	}
	return nil
}

func (h rootedHost) ReadFile(ctx context.Context, path string) ([]byte, error) {
	if err := h.check(path); err != nil {
		return nil, err
	}
	return h.Host.ReadFile(ctx, path)
}

func (h rootedHost) ReadRooted(ctx context.Context, root, name string) ([]byte, error) {
	if err := h.check(root); err != nil {
		return nil, err
	}
	return h.Host.ReadRooted(ctx, root, name)
}

func (h rootedHost) Stat(ctx context.Context, path string) (fs.FileInfo, error) {
	if err := h.check(path); err != nil {
		return nil, err
	}
	return h.Host.Stat(ctx, path)
}

func (h rootedHost) Lstat(ctx context.Context, path string) (fs.FileInfo, error) {
	if err := h.check(path); err != nil {
		return nil, err
	}
	return h.Host.Lstat(ctx, path)
}

func (h rootedHost) ReadDir(ctx context.Context, path string) ([]fs.DirEntry, error) {
	if err := h.check(path); err != nil {
		return nil, err
	}
	return h.Host.ReadDir(ctx, path)
}

func (h rootedHost) WriteFile(ctx context.Context, path string, data []byte, perm fs.FileMode) error {
	if err := h.check(path); err != nil {
		return err
	}
	return h.Host.WriteFile(ctx, path, data, perm)
}

func (h rootedHost) Symlink(ctx context.Context, target, link string) error {
	if err := h.check(link); err != nil {
		return err
	}
	return h.Host.Symlink(ctx, target, link)
}

func (h rootedHost) MkdirTemp(ctx context.Context, dir, pattern string) (string, error) {
	if err := h.check(dir); err != nil {
		return "", err
	}
	return h.Host.MkdirTemp(ctx, dir, pattern)
}

func (h rootedHost) MkdirAll(ctx context.Context, path string, perm fs.FileMode) error {
	if err := h.check(path); err != nil {
		return err
	}
	return h.Host.MkdirAll(ctx, path, perm)
}

func (h rootedHost) Remove(ctx context.Context, path string) error {
	if err := h.check(path); err != nil {
		return err
	}
	return h.Host.Remove(ctx, path)
}

func (h rootedHost) RemoveAll(ctx context.Context, path string) error {
	if err := h.check(path); err != nil {
		return err
	}
	return h.Host.RemoveAll(ctx, path)
}

func (h rootedHost) EvalSymlinks(ctx context.Context, path string) (string, error) {
	if err := h.check(path); err != nil {
		return "", err
	}
	return h.Host.EvalSymlinks(ctx, path)
}

// Rename refuses from or to outside the roots, and otherwise renames as the local host does.
func (h rootedHost) Rename(ctx context.Context, from, to string) error {
	if err := h.check(from, to); err != nil {
		return err
	}
	local, ok := h.Host.(interface {
		Rename(ctx context.Context, from, to string) error
	})
	if !ok {
		return errors.New("the rooted host's own host cannot rename")
	}
	return local.Rename(ctx, from, to)
}

// seedCacheScript runs testRunSeedCache's seed_cache over the script's arguments, without the guard's sandbox checks,
// which a test outside a sandbox would fail.
const seedCacheScript = testRunRefuse + testRunSeedCache + `seed_cache "$@"`

// runSeedCache runs seed_cache over seeds with home as HOME, and returns its combined output and its error.
func runSeedCache(t *testing.T, home string, seeds ...string) (string, error) {
	t.Helper()
	cmd := exec.Command(testRunShellPath, append([]string{"-c", seedCacheScript, "orrery-test-run"}, seeds...)...)
	cmd.Env = []string{"HOME=" + home, "PATH=" + os.Getenv("PATH")}
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// readSandboxFile returns the text of the file at path, failing the test when it cannot be read.
func readSandboxFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(data)
}

// TestTestRunSeedCacheCopiesWhatDiffers: the run's seeding copies a seed the cache lacks, leaves a copy that matches
// the seed as it is, replaces one that differs with a new file renamed over it, leaves no partial copy behind, and
// passes over a seed the sandbox did not bind because the host lacks it.
func TestTestRunSeedCacheCopiesWhatDiffers(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	seedDir, cache := filepath.Join(home, testRunSeedDir), filepath.Join(home, ".cache")
	writeSandboxFile(t, filepath.Join(seedDir, "nix", "fetcher.sqlite"), "fetched\n")
	writeSandboxFile(t, filepath.Join(seedDir, "same.db"), "same\n")
	writeSandboxFile(t, filepath.Join(cache, "same.db"), "same\n")
	before, err := os.Stat(filepath.Join(cache, "same.db"))
	if err != nil {
		t.Fatalf("stat the matching copy: %v", err)
	}
	if out, runErr := runSeedCache(t, home, "nix/fetcher.sqlite", "same.db", "gone.db"); runErr != nil {
		t.Fatalf("seed_cache: %v, %q", runErr, out)
	}
	if got := readSandboxFile(t, filepath.Join(cache, "nix", "fetcher.sqlite")); got != "fetched\n" {
		t.Errorf("the missing seed's copy = %q, want the seed's", got)
	}
	if after, statErr := os.Stat(filepath.Join(cache, "same.db")); statErr != nil || !os.SameFile(before, after) {
		t.Errorf("the matching copy: %v, same file %v; want it left as it was", statErr, statErr == nil)
	}
	if _, statErr := os.Lstat(filepath.Join(cache, "gone.db")); !errors.Is(statErr, fs.ErrNotExist) {
		t.Errorf("a seed the sandbox did not bind: %v, want nothing copied", statErr)
	}

	stale, err := os.Stat(filepath.Join(cache, "nix", "fetcher.sqlite"))
	if err != nil {
		t.Fatalf("stat the copied seed: %v", err)
	}
	writeSandboxFile(t, filepath.Join(seedDir, "nix", "fetcher.sqlite"), "fetched again\n")
	if out, runErr := runSeedCache(t, home, "nix/fetcher.sqlite"); runErr != nil {
		t.Fatalf("seed_cache after the seed changed: %v, %q", runErr, out)
	}
	replaced, err := os.Stat(filepath.Join(cache, "nix", "fetcher.sqlite"))
	if err != nil || os.SameFile(stale, replaced) {
		t.Errorf("the changed seed's copy: %v, same file %v; want a new file renamed over the old", err, err == nil)
	}
	if got := readSandboxFile(t, filepath.Join(cache, "nix", "fetcher.sqlite")); got != "fetched again\n" {
		t.Errorf("the changed seed's copy = %q, want the seed's new text", got)
	}
	entries, err := os.ReadDir(filepath.Join(cache, "nix"))
	if err != nil {
		t.Fatalf("list the seed's directory: %v", err)
	}
	if len(entries) != 1 {
		t.Errorf("the seed's directory holds %d entries, want only the seed, no partial copy", len(entries))
	}
}

// TestTestRunSeedCacheRefusesACopyThatFails: a seed that cannot be copied into the cache refuses the run with exit 78,
// naming the seed.
func TestTestRunSeedCacheRefusesACopyThatFails(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	writeSandboxFile(t, filepath.Join(home, testRunSeedDir, "locked", "seed.db"), "seed\n")
	locked := filepath.Join(home, ".cache", "locked")
	if err := os.MkdirAll(locked, 0o700); err != nil {
		t.Fatalf("make %s: %v", locked, err)
	}
	if err := os.Chmod(locked, 0o500); err != nil {
		t.Fatalf("lock %s: %v", locked, err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o700) })
	out, err := runSeedCache(t, home, "locked/seed.db")
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 78 ||
		!strings.Contains(out, "orrery: the test run was not run: its sandbox could not copy the seed locked/seed.db") {
		t.Fatalf("seed_cache into a directory it cannot write = %v, %q; want exit 78 naming the seed", err, out)
	}
}

// sandboxBinds returns the binds of argv's BindPaths and BindReadOnlyPaths properties that name a mount point, each
// mount point mapped to its source.
func sandboxBinds(argv []string) map[string]string {
	binds := map[string]string{}
	for i := 1; i < len(argv); i++ {
		if argv[i-1] != "-p" {
			continue
		}
		_, value, found := strings.Cut(argv[i], "Paths=")
		if !found || !strings.HasPrefix(argv[i], "Bind") {
			continue
		}
		source, target, found := strings.Cut(strings.TrimPrefix(value, "-"), `":"`)
		if found {
			binds[strings.TrimSuffix(target, `"`)] = strings.TrimPrefix(source, `"`)
		}
	}
	return binds
}

// TestNodeChecksSandboxOfOnARootedHost: on a host whose file ops refuse every path outside its roots, as a remote
// host's node agent does, a test run's sandbox is made while the home and its .cache lie outside the roots, and the
// seed it binds reaches the run's own cache: with the sandbox's binds laid out as systemd lays them, the run's seeding
// copies the machine's seed into the cache.
func TestNodeChecksSandboxOfOnARootedHost(t *testing.T) {
	t.Parallel()
	worktree, stateDir, repo := sandboxRepoWorktree(t)
	home := t.TempDir()
	seed := filepath.Join(home, ".cache", "nix", "fetcher-cache-v4.sqlite")
	writeSandboxFile(t, seed, "fetched\n")
	configDir := filepath.Join(home, ".config", "orrery")
	writeSandboxFile(t, filepath.Join(configDir, testRunFileName),
		"seed = [\"~/.cache/nix/fetcher-cache-v4.sqlite\", \"~/.cache/nix/absent.sqlite\"]\n")
	host := rootedHost{Host: hostexec.NewLocal(), roots: []string{stateDir, repo, configDir}}
	check := store.NodeCheck{ID: nodeCheckID, Step: nodeCheckStepID, Argv: []string{"sh", "-c", "true"}}
	sandbox, err := sandboxChecks(stateDir, "/sw/bin/systemd-run", []string{"HOME=" + home, "PATH=/usr/bin"}).
		sandboxOf(t.Context(), host, worktree, check)
	if err != nil {
		t.Fatalf("sandboxOf on a rooted host: %v", err)
	}
	if want := []string{"nix/fetcher-cache-v4.sqlite", "nix/absent.sqlite"}; !slices.Equal(sandbox.Seeds, want) {
		t.Errorf("sandbox seeds = %q, want %q", sandbox.Seeds, want)
	}
	if _, statErr := os.Lstat(filepath.Join(home, testRunSeedDir)); !errors.Is(statErr, fs.ErrNotExist) {
		t.Errorf("the home's seed directory on the host: %v, want nothing made there", statErr)
	}

	argv := testRunSandboxArgv(sandbox)
	binds := sandboxBinds(argv)
	if got := binds[filepath.Join(home, ".cache")]; got != sandbox.Cache {
		t.Fatalf("the home's .cache is bound from %q, want the run's own cache %s", got, sandbox.Cache)
	}
	inside := t.TempDir()
	if err = os.Symlink(sandbox.Cache, filepath.Join(inside, ".cache")); err != nil {
		t.Fatalf("lay out the run's cache: %v", err)
	}
	for target, source := range binds {
		rel, relErr := filepath.Rel(filepath.Join(home, testRunSeedDir), target)
		if relErr != nil || strings.HasPrefix(rel, "..") {
			continue
		}
		data, readErr := os.ReadFile(source)
		if errors.Is(readErr, fs.ErrNotExist) {
			continue
		}
		if readErr != nil {
			t.Fatalf("read the seed %s: %v", source, readErr)
		}
		writeSandboxFile(t, filepath.Join(inside, testRunSeedDir, rel), string(data))
	}
	command := slices.Index(argv, "orrery-test-run")
	command = command + 1 + slices.Index(argv[command+1:], "orrery-test-run")
	if argv[command+1] != sandbox.Command {
		t.Fatalf("the guard's arguments %q do not start with the command %q", argv[command+1:], sandbox.Command)
	}
	if out, runErr := runSeedCache(t, inside, argv[command+2:]...); runErr != nil {
		t.Fatalf("seed_cache over the sandbox's seeds: %v, %q", runErr, out)
	}
	if got := readSandboxFile(t, filepath.Join(sandbox.Cache, "nix", "fetcher-cache-v4.sqlite")); got != "fetched\n" {
		t.Errorf("the seed in the run's cache = %q, want the machine's copy", got)
	}
	if _, statErr := os.Lstat(
		filepath.Join(sandbox.Cache, "nix", "absent.sqlite"),
	); !errors.Is(
		statErr,
		fs.ErrNotExist,
	) {
		t.Errorf("a seed the host lacks in the run's cache: %v, want none", statErr)
	}
}
