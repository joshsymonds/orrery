package enginehost

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"

	"github.com/joshsymonds/orrery/internal/hostexec"
)

// ErrNotGit is returned when a directory is outside any git work tree.
var ErrNotGit = errors.New("not inside a git work tree")

// ErrMainWorktree is returned when a directory is inside a repository's main working tree.
var ErrMainWorktree = errors.New("inside the main working tree of a repository")

// checkWritingWorkspace returns nil when dir is inside a linked worktree on host, where a writing step may run. It
// returns ErrNotGit outside any work tree and ErrMainWorktree inside a repository's main working tree. A main tree has
// the same git dir and common dir; a linked worktree has its own git dir under the common one.
func checkWritingWorkspace(ctx context.Context, host hostexec.Host, dir string) error {
	inside, err := stepGit(ctx, host, dir, "rev-parse", "--is-inside-work-tree")
	if err != nil {
		return fmt.Errorf("%w: %s: %w", ErrNotGit, dir, err)
	}
	if inside != "true" {
		return fmt.Errorf("%w: %s", ErrNotGit, dir)
	}
	dirs, err := stepGit(ctx, host, dir, "rev-parse", "--path-format=absolute", "--git-dir", "--git-common-dir")
	if err != nil {
		return fmt.Errorf("resolve git dirs of %s: %w", dir, err)
	}
	gitDir, commonDir, ok := strings.Cut(dirs, "\n")
	if !ok {
		return fmt.Errorf("resolve git dirs of %s: unexpected output %q", dir, dirs)
	}
	if gitDir == commonDir {
		return fmt.Errorf("%w: %s", ErrMainWorktree, dir)
	}
	return nil
}

// addStepWorktree adds a detached worktree at path on host, checked out at revision, to the repository containing
// repoDir. The revision is resolved to a commit first so a name that starts with a dash is never read as a git option.
func addStepWorktree(ctx context.Context, host hostexec.Host, repoDir, path, revision string) error {
	commit, err := stepGitResolve(ctx, host, repoDir, revision)
	if err != nil {
		return fmt.Errorf("resolve revision %q: %w", revision, err)
	}
	if _, err = stepGit(ctx, host, repoDir, "worktree", "add", "--detach", path, commit); err != nil {
		return fmt.Errorf("add step worktree at %s: %w", path, err)
	}
	return nil
}

// removeStepWorktree removes the worktree at path on host even when it has local changes, and drops git's record of it.
// git refuses to remove the main working tree or a directory that is not a worktree, so only that path is touched.
// When git refuses and path is absent, the worktree is already gone and the call returns nil.
func removeStepWorktree(ctx context.Context, host hostexec.Host, repoDir, path string) error {
	_, err := stepGit(ctx, host, repoDir, "worktree", "remove", "--force", path)
	if err == nil {
		return nil
	}
	if stepPathAbsent(ctx, host, path) {
		return nil
	}
	return fmt.Errorf("remove step worktree %s: %w", path, err)
}

// worktreeListing returns the path of each worktree the repository containing repoDir on host lists, as git lists them.
func worktreeListing(ctx context.Context, host hostexec.Host, repoDir string) ([]string, error) {
	out, err := stepGit(ctx, host, repoDir, "worktree", "list", "--porcelain")
	if err != nil {
		return nil, fmt.Errorf("list worktrees of %s: %w", repoDir, err)
	}
	var listed []string
	for line := range strings.Lines(out) {
		if p, ok := strings.CutPrefix(strings.TrimSuffix(line, "\n"), "worktree "); ok {
			listed = append(listed, p)
		}
	}
	return listed, nil
}

// isListed reports whether one of listed is path. git lists a worktree by its resolved path, so path is also matched
// with the symbolic links of its parent resolved. A parent that does not exist has none to resolve.
func isListed(ctx context.Context, host hostexec.Host, path string, listed []string) (bool, error) {
	names := []string{filepath.Clean(path)}
	parent, err := host.EvalSymlinks(ctx, filepath.Dir(path))
	switch {
	case err == nil:
		names = append(names, filepath.Join(parent, filepath.Base(path)))
	case !errors.Is(err, fs.ErrNotExist):
		return false, fmt.Errorf("resolve %s: %w", filepath.Dir(path), err)
	}
	return slices.ContainsFunc(listed, func(p string) bool { return slices.Contains(names, p) }), nil
}

// stepPathAbsent reports whether nothing is at path on host, not even a symbolic link. It asks the host to Lstat path,
// so a final symbolic link is seen as present. An empty path is absent, as os.Lstat reports it. A path that cannot be
// described for any other reason is not absent.
func stepPathAbsent(ctx context.Context, host hostexec.Host, path string) bool {
	if path == "" {
		return true
	}
	_, err := host.Lstat(ctx, path)
	return errors.Is(err, fs.ErrNotExist)
}
