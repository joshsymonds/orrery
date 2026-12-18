package project_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/joshsymonds/orrery/internal/proof"
)

// effectsDir is the directory under the world's HOME where every fixture script records its invocations.
const effectsDir = "journey-effects"

// shellOwned are the variables a shell maintains on its own, so a difference in them says nothing about what a
// pinned command environment added.
var shellOwned = []string{"SHLVL", "_", "PWD", "OLDPWD"}

// world is the private environment the tiny project's commands run in. Only PATH and the Go build cache come from the
// test process: PATH finds go, git and bash, and the build cache is content-addressed and holds no configuration.
// HOME, temporary files, Git's identity and configuration, and Go's module and toolchain lookups are private or off.
type world struct {
	home string
	env  []string
}

var buildCache struct {
	sync.Mutex
	dir string
}

// goBuildCache returns the test process's Go build cache, which every world shares so no world rebuilds the standard
// library.
func goBuildCache(t *testing.T) string {
	t.Helper()
	buildCache.Lock()
	defer buildCache.Unlock()
	if buildCache.dir == "" {
		out, err := exec.CommandContext(t.Context(), "go", "env", "GOCACHE").Output()
		dir := strings.TrimSpace(string(out))
		if err != nil || !filepath.IsAbs(dir) {
			t.Fatalf("go build cache %q: %v", dir, err)
		}
		buildCache.dir = dir
	}
	return buildCache.dir
}

func newWorld(t *testing.T) *world {
	t.Helper()
	cache := goBuildCache(t)
	home := t.TempDir()
	tmp := filepath.Join(home, "tmp")
	if err := os.Mkdir(tmp, 0o700); err != nil {
		t.Fatal(err)
	}
	return &world{home: home, env: []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + home,
		"XDG_CONFIG_HOME=" + filepath.Join(home, ".config"),
		"XDG_CACHE_HOME=" + filepath.Join(home, ".cache"),
		"TMPDIR=" + tmp,
		"GOCACHE=" + cache,
		"GOPATH=" + filepath.Join(home, "go"),
		"GOPROXY=off",
		"GOSUMDB=off",
		"GOTOOLCHAIN=local",
		"GOWORK=off",
		"GOFLAGS=",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_TERMINAL_PROMPT=0",
		"GIT_AUTHOR_NAME=Journey Writer",
		"GIT_AUTHOR_EMAIL=writer@journey.invalid",
		"GIT_COMMITTER_NAME=Journey Writer",
		"GIT_COMMITTER_EMAIL=writer@journey.invalid",
	}}
}

// run starts argv in dir with the world's environment and returns its stdout. A relative argv[0] is taken from dir. A
// command that ran and exited non-zero returns an error wrapping *exec.ExitError, with the command's stderr.
func (w *world) run(t *testing.T, dir string, argv ...string) (string, error) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), argv[0], argv[1:]...)
	cmd.Dir = dir
	cmd.Env = w.env
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return stdout.String(), fmt.Errorf("%q in %s: %w\n%s", argv, dir, err, stderr.String())
	}
	return stdout.String(), nil
}

// must runs argv in dir, fails the test unless it exits 0, and returns its trimmed stdout.
func (w *world) must(t *testing.T, dir string, argv ...string) string {
	t.Helper()
	out, err := w.run(t, dir, argv...)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(out)
}

// exited reports whether err is a command that started, ran and exited non-zero, as opposed to one that could not
// start.
func exited(err error) bool {
	var exit *exec.ExitError
	return errors.As(err, &exit)
}

// refused requires argv to start in dir and exit non-zero.
func (w *world) refused(t *testing.T, dir string, argv ...string) {
	t.Helper()
	if _, err := w.run(t, dir, argv...); !exited(err) {
		t.Fatalf("%q in %s: want a non-zero exit, got %v", argv, dir, err)
	}
}

// writeFiles writes files under dir. A file whose content starts with "#!" is written executable, and every other
// file is not, which is the only mode information Files carries.
func writeFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		mode := fs.FileMode(0o644)
		if strings.HasPrefix(content, "#!") {
			mode = 0o755
		}
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), mode); err != nil {
			t.Fatal(err)
		}
	}
}

// checkout writes files into a new Git repository on main and commits them, returning the repository and its commit.
func (w *world) checkout(t *testing.T, files map[string]string) (dir, head string) {
	t.Helper()
	dir = t.TempDir()
	writeFiles(t, dir, files)
	w.must(t, dir, "git", "init", "-q", "-b", "main")
	return dir, w.commit(t, dir, "tiny project")
}

// commit commits everything in dir and returns the new commit.
func (w *world) commit(t *testing.T, dir, message string) string {
	t.Helper()
	w.must(t, dir, "git", "add", "-A")
	w.must(t, dir, "git", "commit", "-q", "--allow-empty", "-m", message)
	return w.must(t, dir, "git", "rev-parse", "HEAD")
}

// An effect is one physical invocation of a fixture script, as the script recorded it. Before anything else, every
// fixture script adds one new regular file directly under $HOME/journey-effects, creating the directory when it is
// missing. The file holds NUL-terminated records: "argv=<element>" for each element of the script's argv in order,
// starting with argv[0] exactly as it was invoked; one "dir=<working directory>"; and "env=<NAME=value>" for each
// variable of the script's environment.
type effect struct {
	argv []string
	dir  string
	env  map[string]string
}

// effects reads every recorded invocation, keyed by its file name.
func (w *world) effects(t *testing.T) map[string]effect {
	t.Helper()
	dir := filepath.Join(w.home, effectsDir)
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]effect{}
	}
	if err != nil {
		t.Fatal(err)
	}
	out := make(map[string]effect, len(entries))
	for _, entry := range entries {
		if !entry.Type().IsRegular() {
			t.Fatalf("effect %s is not a regular file", entry.Name())
		}
		data, readErr := os.ReadFile(filepath.Join(dir, entry.Name()))
		if readErr != nil {
			t.Fatal(readErr)
		}
		out[entry.Name()] = parseEffect(t, entry.Name(), data)
	}
	return out
}

func parseEffect(t *testing.T, name string, data []byte) effect {
	t.Helper()
	text, terminated := strings.CutSuffix(string(data), "\x00")
	if !terminated {
		t.Fatalf("effect %s does not end its last record with NUL", name)
	}
	e := effect{env: map[string]string{}}
	dirs := 0
	for record := range strings.SplitSeq(text, "\x00") {
		key, value, _ := strings.Cut(record, "=")
		switch key {
		case "argv":
			e.argv = append(e.argv, value)
		case "dir":
			e.dir = value
			dirs++
		case "env":
			variable, setting, ok := strings.Cut(value, "=")
			if !ok {
				t.Fatalf("effect %s: malformed variable %q", name, value)
			}
			e.env[variable] = setting
		default:
			t.Fatalf("effect %s: unknown record %q", name, record)
		}
	}
	if len(e.argv) == 0 || dirs != 1 {
		t.Fatalf("effect %s: %d argv records and %d dir records", name, len(e.argv), dirs)
	}
	return e
}

// since returns the invocations recorded after before was read, in file-name order.
func (w *world) since(t *testing.T, before map[string]effect) []effect {
	t.Helper()
	after := w.effects(t)
	var fresh []effect
	for _, name := range slices.Sorted(maps.Keys(after)) {
		if _, old := before[name]; !old {
			fresh = append(fresh, after[name])
		}
	}
	return fresh
}

// invoked returns the effects whose argv is exactly argv.
func invoked(effects []effect, argv []string) []effect {
	var out []effect
	for _, e := range effects {
		if slices.Equal(e.argv, argv) {
			out = append(out, e)
		}
	}
	return out
}

func sameDir(t *testing.T, a, b string) bool {
	t.Helper()
	ra, errA := filepath.EvalSymlinks(a)
	rb, errB := filepath.EvalSymlinks(b)
	return errA == nil && errB == nil && ra == rb
}

// exchange runs one recipe command as orreryd's proof exchange runs it (internal/enginehost/proofrecipe.go): a private
// directory holds a worktree of the reviewed base, a worktree of the candidate, the request, an outputs directory and
// the result, and /bin/sh enters the reviewed worktree and starts env followed by argv, with the request on stdin and
// the result on stdout. It returns the directory and the command's error.
func (w *world) exchange(t *testing.T, repo string, req proof.RecipeRequest, env, argv []string) (string, error) {
	t.Helper()
	dir := t.TempDir()
	w.must(t, repo, "git", "worktree", "add", "-q", "--detach", filepath.Join(dir, "reviewed"), req.Pin.Base)
	w.must(t, repo, "git", "worktree", "add", "-q", "--detach", filepath.Join(dir, "candidate"), req.Candidate)
	req.Root = filepath.Join(dir, "candidate")
	req.Artifacts = filepath.Join(dir, "outputs")
	if err := os.Mkdir(req.Artifacts, 0o700); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, "request"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	prefix := []string{"/bin/sh", "-ec", `cd "$1/reviewed"; shift; exec "$@" <../request >../result`, "recipe", dir}
	_, err = w.run(t, dir, slices.Concat(prefix, env, argv)...)
	return dir, err
}

// readResult decodes the exchange's result as orreryd does: one RecipeResult with no unknown field and nothing after
// it.
func readResult(t *testing.T, dir string) proof.RecipeResult {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, "result"))
	if err != nil {
		t.Fatal(err)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var result proof.RecipeResult
	if err = dec.Decode(&result); err != nil {
		t.Fatalf("recipe result: %v", err)
	}
	if !errors.Is(dec.Decode(new(any)), io.EOF) {
		t.Fatal("recipe result has data after its value")
	}
	return result
}

// blobs reads committed files with git, as orreryd reads the reviewed declaration and stage policy.
type blobs struct {
	t *testing.T
	w *world
}

var _ proof.DeclarationReader = blobs{}

func (b blobs) ReadProofBlob(_ context.Context, repo, _, commit, path string) (string, []byte, bool, error) {
	listing, err := b.w.run(b.t, repo, "git", "ls-tree", "--full-tree", commit, "--", path)
	if err != nil {
		return "", nil, false, err
	}
	if strings.TrimSpace(listing) == "" {
		return "", nil, false, nil
	}
	object, err := b.w.run(b.t, repo, "git", "rev-parse", commit+":"+path)
	if err != nil {
		return "", nil, false, err
	}
	object = strings.TrimSpace(object)
	data, err := b.w.run(b.t, repo, "git", "cat-file", "blob", object)
	if err != nil {
		return "", nil, false, err
	}
	return object, []byte(data), true, nil
}
