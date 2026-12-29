package transport

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/joshsymonds/orrery/internal/delivery/capture"
)

// repository runs git in one directory with a fixed environment.
type repository struct {
	dir     string
	env     []string
	options []string
}

// neutral returns the settings every git here runs with. No setting may run a program, hide a change, replace an object
// or fetch a missing one.
func neutral() []string {
	return []string{
		"GIT_NO_REPLACE_OBJECTS=1", "GIT_NO_LAZY_FETCH=1", "GIT_GRAFT_FILE=" + os.DevNull, "GIT_OPTIONAL_LOCKS=0",
		"GIT_TERMINAL_PROMPT=0", "GIT_CONFIG_COUNT=5",
		"GIT_CONFIG_KEY_0=core.hooksPath", "GIT_CONFIG_VALUE_0=" + os.DevNull,
		"GIT_CONFIG_KEY_1=core.fsmonitor", "GIT_CONFIG_VALUE_1=false",
		"GIT_CONFIG_KEY_2=core.sparseCheckout", "GIT_CONFIG_VALUE_2=false",
		"GIT_CONFIG_KEY_3=submodule.recurse", "GIT_CONFIG_VALUE_3=false",
		"GIT_CONFIG_KEY_4=core.attributesFile", "GIT_CONFIG_VALUE_4=" + os.DevNull,
	}
}

// sourceRepository reads the owner's repository, with the owner's ignore rules and nothing else that points git
// elsewhere.
func sourceRepository(dir string) repository {
	env := slices.DeleteFunc(os.Environ(), func(kv string) bool {
		return strings.HasPrefix(kv, "GIT_") && !strings.HasPrefix(kv, "GIT_CONFIG_GLOBAL=") &&
			!strings.HasPrefix(kv, "GIT_CONFIG_NOSYSTEM=")
	})
	return repository{dir: dir, env: append(env, neutral()...)}
}

// Workspace identifies a worktree and, for a monitored capture, its Git
// administrative directory. The caller monitors its commondir pointer.
type Workspace struct {
	Root, Admin string
}

func (w Workspace) repository() repository {
	repo := sourceRepository(w.Root)
	if w.Admin == "" {
		return repo
	}
	// Never rediscover a different repository between HEAD, status and packing.
	return repo.with("GIT_WORK_TREE="+w.Root, "GIT_DIR="+w.Admin)
}

// Head checks the worktree root and resolves HEAD without running
// status. Only Select should inspect edits, after disabling content drivers.
func (w Workspace) Head(ctx context.Context) (string, error) {
	if !filepath.IsAbs(w.Root) {
		return "", ErrInvalid
	}
	root, err := filepath.EvalSymlinks(w.Root)
	if err != nil {
		return "", fmt.Errorf("resolve workspace root: %w", err)
	}
	// Discover the root before setting GIT_WORK_TREE, which would make
	// even a nested directory appear to be the root.
	repo := sourceRepository(root)
	out, err := repo.text(ctx, "rev-parse", "--is-inside-work-tree", "--show-cdup", "--absolute-git-dir")
	if err != nil {
		return "", err
	}
	admin, ok := strings.CutPrefix(out, "true\n\n")
	if !ok || !ownsWorktree(admin, root) {
		return "", ErrInvalid
	}
	return w.repository().text(ctx, "rev-parse", "--verify", "HEAD^{commit}")
}

// A linked worktree's admin directory must point back to this checkout.
func ownsWorktree(admin, root string) bool {
	name := filepath.Join(admin, "gitdir")
	if _, err := os.Lstat(name); errors.Is(err, os.ErrNotExist) {
		return true
	}
	data, err := os.ReadFile(filepath.Clean(name))
	if err != nil {
		return false
	}
	back := strings.TrimSuffix(string(data), "\n")
	if !filepath.IsAbs(back) {
		back = filepath.Join(admin, back)
	}
	path, err := filepath.EvalSymlinks(back)
	return err == nil && path == filepath.Join(root, ".git")
}

// Git can run a clean driver during status, before the selected tree exists
// for checkPortable. Disable configured drivers while retaining ignore rules
// and built-in conversions for files that can travel.
func (r repository) withoutFilters(ctx context.Context) (repository, error) {
	keys, err := r.records(ctx, "config", "--null", "--name-only", "--list")
	if err != nil {
		return r, err
	}
	for _, key := range keys {
		if !strings.HasPrefix(key, "filter.") {
			continue
		}
		switch {
		case strings.HasSuffix(key, ".required"):
			r.options = append(r.options, "-c", key+"=false")
		case strings.HasSuffix(key, ".clean"), strings.HasSuffix(key, ".process"), strings.HasSuffix(key, ".smudge"):
			r.options = append(r.options, "-c", key+"=")
		}
	}
	return r, nil
}

// realizedRepository works in a target's workspace, where no setting of the host may change what is checked out.
func realizedRepository(dir string) repository {
	env := append(capture.HostEnvironment(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull)
	return repository{dir: dir, env: append(env, neutral()...)}
}

func (r repository) with(env ...string) repository {
	r.env = append(slices.Clone(r.env), env...)
	return r
}

// pipe runs git between in and out.
func (r repository) pipe(ctx context.Context, in io.Reader, out io.Writer, args ...string) error {
	//nolint:gosec // git runs without a shell, and callers put names behind -- or --end-of-options
	cmd := exec.CommandContext(ctx, "git", slices.Concat([]string{"-C", r.dir}, r.options, args)...)
	cmd.Env = r.env
	cmd.Stdin, cmd.Stdout = in, out
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

// text returns git's output without its last newline.
func (r repository) text(ctx context.Context, args ...string) (string, error) {
	var out bytes.Buffer
	err := r.pipe(ctx, nil, &out, args...)
	return strings.TrimSuffix(out.String(), "\n"), err
}

// records returns the NUL-terminated records git writes.
func (r repository) records(ctx context.Context, args ...string) ([]string, error) {
	out, err := r.text(ctx, args...)
	return slices.DeleteFunc(strings.Split(out, "\x00"), func(s string) bool { return s == "" }), err
}

// edits returns the difference between two trees as declared edits, sorted by path.
func (r repository) edits(ctx context.Context, base, tree string) ([]Edit, error) {
	parts, err := r.records(ctx, "diff-tree", "-r", "-z", "--no-renames", "--ignore-submodules=none", base, tree)
	if err != nil {
		return nil, err
	}
	const each = 2
	out := make([]Edit, 0, len(parts)/each)
	for pair := range slices.Chunk(parts, each) {
		fields := strings.Fields(pair[0])
		const mode, blob, all = 1, 3, 5
		if len(pair) < each || len(fields) != all {
			return nil, errors.New("git diff-tree: unreadable change")
		}
		edit := Edit{Path: pair[1], Blob: fields[blob], Mode: fields[mode]}
		if strings.Trim(edit.Blob, "0") == "" {
			edit = Edit{Path: edit.Path}
		}
		out = append(out, edit)
	}
	slices.SortFunc(out, func(a, b Edit) int { return strings.Compare(a.Path, b.Path) })
	return out, nil
}

// hiddenPaths lists entries whose index flags can suppress worktree changes in status and diff.
func (r repository) hiddenPaths(ctx context.Context) ([]string, error) {
	flags, err := r.records(ctx, "ls-files", "-v", "-z")
	if err != nil {
		return nil, err
	}
	var hidden []string
	for _, entry := range flags {
		// Lowercase means assume-unchanged and S means skip-worktree.
		if !strings.ContainsRune("HMRCK", rune(entry[0])) {
			hidden = append(hidden, entry[2:])
		}
	}
	return hidden, nil
}
