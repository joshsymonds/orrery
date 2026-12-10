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

// addStartWorktree adds the detached worktree of one step start at path on host, as addStepWorktree does. path is the
// one orrery names for that start alone under its own worktrees directory, by the step's id, and an id its caller names
// is started again when its start fails. A start that stored no step can leave a worktree at path: the git worktree add
// reached the host and its answer did not reach the caller, since the node restarted during the work or orreryd stopped
// while the call was under way, or a refused start's cleanup did not reach the host. git refuses to add over what is
// there, so every later start under that id would fail the same way. An add that fails with a leftover at path therefore
// has it cleared, as clearUnlaunchedWorktree clears it, and is made once more. A leftover is a worktree git lists at any
// commit, clean or dirty, a half-made directory, or a registration whose directory is gone, which is not at path but is
// still listed. An add that fails with nothing at path and no registration of it, or with a path that cannot be read,
// returns its own error. One whose leftover cannot be cleared returns both errors, so a refusal to clear a path orrery
// did not make is returned as a *ForeignWorktreeError inside them.
func addStartWorktree(ctx context.Context, host hostexec.Host, repoDir, path, revision string) error {
	addErr := addStepWorktree(ctx, host, repoDir, path, revision)
	if addErr == nil {
		return nil
	}
	leftover, err := InspectWorktreePath(ctx, host, repoDir, path)
	if leftover == WorktreeLeftoverNone || (err != nil && leftover != WorktreeLeftoverForeign) {
		return addErr
	}
	if err = clearUnlaunchedWorktree(ctx, host, repoDir, path); err != nil {
		return errors.Join(addErr, fmt.Errorf("clear the worktree an earlier start left at %s: %w", path, err))
	}
	return addStepWorktree(ctx, host, repoDir, path, revision)
}

// captureReset readies the capture worktree at commit, at worktree on host, for a capture to start in. Each file the capture
// keeps is removed first, so an earlier capture's copy of it is not kept. The worktree is then reset to commit, which
// restores each tracked file, and untracked files that git does not ignore are removed. Ignored files are left, since build
// output is kept from one capture to the next.
func captureReset(ctx context.Context, host hostexec.Host, worktree, commit string, files []string) error {
	root, openErr := host.EvalSymlinks(ctx, worktree)
	if openErr != nil {
		return fmt.Errorf("open worktree %s: %w", worktree, openErr)
	}
	for _, file := range files {
		if err := removeCaptureFile(ctx, host, worktree, root, file); err != nil {
			return err
		}
	}
	revision, err := stepGitResolve(ctx, host, worktree, commit)
	if err != nil {
		return fmt.Errorf("resolve commit %q in worktree %s: %w", commit, worktree, err)
	}
	if _, err = stepGit(ctx, host, worktree, "reset", "--hard", revision); err != nil {
		return fmt.Errorf("reset worktree %s: %w", worktree, err)
	}
	if _, err = stepGit(ctx, host, worktree, "clean", "-fd"); err != nil {
		return fmt.Errorf("clean worktree %s: %w", worktree, err)
	}
	return nil
}

// removeCaptureFile removes path, a file a capture keeps, from the worktree whose resolved path is root. A path that is not
// inside the worktree, and the worktree itself, is not removed, since none of the capture's files is there. A path whose
// directory resolves outside the worktree is refused, since removing it would delete what a symbolic link on the way points
// at. A path that is absent is not an error.
func removeCaptureFile(ctx context.Context, host hostexec.Host, worktree, root, path string) error {
	if !filepath.IsLocal(path) || filepath.Clean(path) == "." {
		return nil
	}
	full := filepath.Join(worktree, path)
	dir, err := host.EvalSymlinks(ctx, filepath.Dir(full))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return fmt.Errorf("resolve directory of %s: %w", path, err)
	case dir != root && !strings.HasPrefix(dir, root+string(filepath.Separator)):
		return fmt.Errorf("%s resolves outside worktree %s", path, worktree)
	}
	if err = host.RemoveAll(ctx, full); err != nil {
		return fmt.Errorf("remove %s from worktree %s: %w", path, worktree, err)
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

// WorktreeLeftover is what InspectWorktreePath finds at a path orrery names for a worktree under an id.
type WorktreeLeftover string

const (
	// WorktreeLeftoverNone is nothing at the path and no registration of it.
	WorktreeLeftoverNone WorktreeLeftover = "none"
	// WorktreeLeftoverSound is a directory the repository lists as a worktree.
	WorktreeLeftoverSound WorktreeLeftover = "sound"
	// WorktreeLeftoverGone is a registration the repository lists whose directory is absent.
	WorktreeLeftoverGone WorktreeLeftover = "gone"
	// WorktreeLeftoverHalfMade is a real directory with no .git entry that the repository does not list, which a git
	// worktree add stopped part way leaves.
	WorktreeLeftoverHalfMade WorktreeLeftover = "half-made"
	// WorktreeLeftoverForeign is what orrery did not make: a symbolic link, a non-directory, or a directory whose .git
	// entry the repository does not list.
	WorktreeLeftoverForeign WorktreeLeftover = "foreign"
)

// ForeignWorktreeError is the refusal to clear a path that holds something orrery did not make. Its message names the
// path and what is there.
type ForeignWorktreeError struct {
	// Path is the path that was refused.
	Path string
	// What describes what is at Path.
	What string
}

// Error names the path and what is there, and says the path is left untouched.
func (e *ForeignWorktreeError) Error() string {
	return fmt.Sprintf("refuse to clear %s: it holds %s, which orrery did not make, so it is left as it is",
		e.Path, e.What)
}

// InspectWorktreePath reports what is at path on host, a path orrery names for a worktree under an id, against the
// worktrees the repository containing repoDir lists. A symbolic link is judged by Lstat alone and is never passed to
// git, since git may resolve it to the worktree it points at. A foreign path is reported as WorktreeLeftoverForeign
// with a *ForeignWorktreeError naming it, which is the refusal to clear it.
func InspectWorktreePath(ctx context.Context, host hostexec.Host, repoDir, path string) (WorktreeLeftover, error) {
	info, err := host.Lstat(ctx, path)
	present := err == nil
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("inspect %s: %w", path, err)
	}
	if present && info.Mode()&fs.ModeSymlink != 0 {
		return WorktreeLeftoverForeign, &ForeignWorktreeError{Path: path, What: "a symbolic link"}
	}
	if present && !info.IsDir() {
		return WorktreeLeftoverForeign, &ForeignWorktreeError{Path: path, What: "a file that is not a directory"}
	}
	listed, err := worktreeListing(ctx, host, repoDir)
	if err != nil {
		return "", err
	}
	registered, err := isListed(ctx, host, path, listed)
	if err != nil {
		return "", err
	}
	switch {
	case present && registered:
		return WorktreeLeftoverSound, nil
	case registered:
		return WorktreeLeftoverGone, nil
	case !present:
		return WorktreeLeftoverNone, nil
	}
	gitEntry := filepath.Join(path, ".git")
	_, err = host.Lstat(ctx, gitEntry)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return WorktreeLeftoverHalfMade, nil
	case err != nil:
		return "", fmt.Errorf("inspect %s: %w", gitEntry, err)
	}
	return WorktreeLeftoverForeign, &ForeignWorktreeError{
		Path: path,
		What: "a directory whose .git entry this repository does not list",
	}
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

// ClearWorktreeLeftover clears path on host, a path orrery names for a worktree under an id, so that the worktree can
// be added there again. A sound leftover and a gone registration are removed from the repository with git worktree
// remove forced twice, so a locked one is removed too: a start stopped inside git worktree add leaves its worktree
// registered with git's own lock, reason initializing, which git removes only when told to force twice, and orrery
// locks none of its worktrees itself. A half-made directory is removed whole. Nothing at path is left as it is. A
// foreign path is refused with the *ForeignWorktreeError that InspectWorktreePath returns, and neither it nor what a
// symbolic link points to is touched.
func ClearWorktreeLeftover(ctx context.Context, host hostexec.Host, repoDir, path string) error {
	leftover, err := InspectWorktreePath(ctx, host, repoDir, path)
	if err != nil && leftover != WorktreeLeftoverForeign {
		return err
	}
	switch leftover {
	case WorktreeLeftoverNone:
		return nil
	case WorktreeLeftoverForeign:
		return err
	case WorktreeLeftoverSound, WorktreeLeftoverGone:
		if _, err = stepGit(ctx, host, repoDir, "worktree", "remove", "--force", "--force", path); err != nil {
			return fmt.Errorf("remove worktree %s: %w", path, err)
		}
	case WorktreeLeftoverHalfMade:
		if err = host.RemoveAll(ctx, path); err != nil {
			return fmt.Errorf("remove half-made worktree %s: %w", path, err)
		}
	}
	return nil
}

// clearUnlaunchedWorktree clears path on host, the worktree orrery names for one run, check or step start under its own
// worktrees directory, before that run is started again. It is ClearWorktreeLeftover, so a path orrery did not make is
// refused and left as it is.
func clearUnlaunchedWorktree(ctx context.Context, host hostexec.Host, repoDir, path string) error {
	return ClearWorktreeLeftover(ctx, host, repoDir, path)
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
