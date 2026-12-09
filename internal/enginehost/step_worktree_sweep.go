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
	"github.com/joshsymonds/orrery/internal/store"
)

// WorktreeSweep is what SweepWorktrees did with the entries of a host's step worktrees directory.
type WorktreeSweep struct {
	// Removed counts the entries removed: a worktree that the repository its .git file names lists, and a half-made
	// directory that no open step's repository lists.
	Removed int
	// Kept counts the entries an open step row holds, or a start in flight holds.
	Kept int
	// Foreign lists each entry left untouched, with why. Each is also logged as a warning.
	Foreign []ForeignEntry
}

// ForeignEntry is an entry of a step worktrees directory that a sweep left untouched, since orrery did not make it.
type ForeignEntry struct {
	// Path is the entry's path on its host.
	Path string
	// Why says what the entry is.
	Why string
}

// entryOutcome is what a sweep did with one entry it did not keep. Both fields unset means the entry was already gone.
type entryOutcome struct {
	removed bool
	foreign string
}

// SweepWorktrees removes the orphan entries of the step worktrees directory on the host named hostName, and reports the
// entries it kept or left. It runs when a host becomes ready to take work (see wakeOnTake in cmd/orreryd), so a
// worktree that a start or a removal left behind is cleared. Each entry is judged under its id, which the sweep holds
// while it judges and removes the entry, as a start holds its id (see hold). A start under that id is then refused with
// ErrStepExists until the entry is handled. An entry is kept when an open step row has its id, or a start in flight
// holds it. Otherwise:
//   - a directory whose .git file names a gitdir under a repository's worktrees directory is removed, when that
//     repository lists it;
//   - a directory with no .git entry is half-made, which only an add stopped part way leaves, and is removed whole when
//     no repository of an open step on hostName lists it;
//   - anything else is foreign and left untouched, with a warning: a symbolic link, a file that is not a directory, a
//     .git entry that names nothing readable or no worktree, and a directory whose named repository does not list it.
//
// An entry that fails to be judged or removed does not stop the sweep: the others are still judged, and the failures
// are returned together.
func (s *Steps) SweepWorktrees(ctx context.Context, hostName string) (WorktreeSweep, error) {
	host, err := s.hostNamed(hostName)
	if err != nil {
		return WorktreeSweep{}, err
	}
	entries, err := host.ReadDir(ctx, s.worktrees)
	if errors.Is(err, fs.ErrNotExist) {
		return WorktreeSweep{}, nil
	}
	if err != nil {
		return WorktreeSweep{}, fmt.Errorf("list step worktrees %s: %w", s.worktrees, err)
	}
	var sweep WorktreeSweep
	var errs []error
	for _, entry := range entries {
		release, taken := s.hold(entry.Name())
		if !taken {
			sweep.Kept++
			continue
		}
		sweepErr := s.sweepEntry(ctx, host, hostName, entry.Name(), &sweep)
		release()
		errs = append(errs, sweepErr)
	}
	return sweep, errors.Join(errs...)
}

// sweepEntry judges the entry with id in the step worktrees directory on host, which the caller holds, and counts what
// it does in sweep. An open step row that has id keeps the entry.
func (s *Steps) sweepEntry(ctx context.Context, host hostexec.Host, hostName, id string, sweep *WorktreeSweep) error {
	path := filepath.Join(s.worktrees, id)
	open, err := s.store.OpenSteps(ctx)
	if err != nil {
		return fmt.Errorf("list open steps for worktree %s: %w", path, err)
	}
	if slices.ContainsFunc(open, func(row store.StepRow) bool { return row.ID == id }) {
		sweep.Kept++
		return nil
	}
	outcome, err := judgeEntry(ctx, host, hostName, path, open)
	if err != nil {
		return err
	}
	if outcome.foreign != "" {
		s.logger.WarnContext(ctx, "leave foreign step worktree", "path", path, "why", outcome.foreign)
		sweep.Foreign = append(sweep.Foreign, ForeignEntry{Path: path, Why: outcome.foreign})
	}
	if outcome.removed {
		sweep.Removed++
	}
	return nil
}

// judgeEntry judges the entry at path on host, which no open step row holds, and removes it when it is an orphan. open
// holds the open step rows. It returns an error for a read or a removal that fails.
func judgeEntry(
	ctx context.Context, host hostexec.Host, hostName, path string, open []store.StepRow,
) (entryOutcome, error) {
	info, err := host.Lstat(ctx, path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return entryOutcome{}, nil
	case err != nil:
		return entryOutcome{}, fmt.Errorf("inspect step worktree %s: %w", path, err)
	case info.Mode()&fs.ModeSymlink != 0:
		return entryOutcome{foreign: "a symbolic link"}, nil
	case !info.IsDir():
		return entryOutcome{foreign: "a file that is not a directory"}, nil
	}
	gitEntry := filepath.Join(path, ".git")
	gitInfo, err := host.Lstat(ctx, gitEntry)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return judgeHalfMade(ctx, host, hostName, path, open)
	case err != nil:
		return entryOutcome{}, fmt.Errorf("inspect %s: %w", gitEntry, err)
	case !gitInfo.Mode().IsRegular():
		return entryOutcome{foreign: "a .git entry that is not a file"}, nil
	}
	return judgeWorktree(ctx, host, path, gitEntry)
}

// judgeHalfMade judges the directory at path, which has no .git entry. It is removed whole when no repository of an
// open step on hostName lists it. A repository that lists it makes it foreign: it is left and reported, not removed.
func judgeHalfMade(
	ctx context.Context, host hostexec.Host, hostName, path string, open []store.StepRow,
) (entryOutcome, error) {
	for _, repo := range openWorkspaces(open, hostName) {
		listed, err := worktreeListing(ctx, host, repo)
		if err != nil {
			return entryOutcome{}, err
		}
		registered, err := isListed(ctx, host, path, listed)
		if err != nil {
			return entryOutcome{}, err
		}
		if registered {
			return entryOutcome{foreign: "a directory with no .git entry that the repository " + repo + " lists"}, nil
		}
	}
	if err := host.RemoveAll(ctx, path); err != nil {
		return entryOutcome{}, fmt.Errorf("remove half-made step worktree %s: %w", path, err)
	}
	return entryOutcome{removed: true}, nil
}

// judgeWorktree judges the directory at path, whose .git entry gitEntry is a file. The repository its gitdir names
// removes it when that repository lists it. A .git file that names nothing readable, and a repository that does not
// list it, is foreign.
func judgeWorktree(ctx context.Context, host hostexec.Host, path, gitEntry string) (entryOutcome, error) {
	data, err := host.ReadFile(ctx, gitEntry)
	if err != nil {
		return entryOutcome{foreign: fmt.Sprintf("a .git file that cannot be read: %v", err)}, nil
	}
	gitdir, ok := parseGitdir(path, data)
	if !ok {
		return entryOutcome{foreign: "a .git file that names no gitdir"}, nil
	}
	repo, err := worktreeRepository(ctx, host, gitdir)
	if err != nil {
		return entryOutcome{foreign: fmt.Sprint(err)}, nil
	}
	listed, err := worktreeListing(ctx, host, repo)
	if err != nil {
		return entryOutcome{foreign: fmt.Sprint(err)}, nil
	}
	registered, err := isListed(ctx, host, path, listed)
	if err != nil {
		return entryOutcome{}, err
	}
	if !registered {
		return entryOutcome{foreign: "a .git file that names the repository " + repo + ", which does not list it"}, nil
	}
	if removeErr := removeStepWorktree(ctx, host, repo, path); removeErr != nil {
		return entryOutcome{}, removeErr
	}
	return entryOutcome{removed: true}, nil
}

// parseGitdir returns the gitdir that the .git file in dir names, which git writes as "gitdir: <path>". A relative path
// is relative to dir. It reports false when the file names no gitdir.
func parseGitdir(dir string, data []byte) (string, bool) {
	rest, ok := strings.CutPrefix(strings.TrimSpace(string(data)), "gitdir:")
	target := strings.TrimSpace(rest)
	if !ok || target == "" {
		return "", false
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(dir, target)
	}
	return filepath.Clean(target), true
}

// worktreeRepository returns the repository that gitdir is a worktree of: the common directory that gitdir's commondir
// file names, which must list gitdir as one of its worktrees. It returns an error when the commondir cannot be read or
// does not hold gitdir.
func worktreeRepository(ctx context.Context, host hostexec.Host, gitdir string) (string, error) {
	data, err := host.ReadFile(ctx, filepath.Join(gitdir, "commondir"))
	if err != nil {
		return "", fmt.Errorf("gitdir %s has no readable commondir: %w", gitdir, err)
	}
	common := strings.TrimSpace(string(data))
	if !filepath.IsAbs(common) {
		common = filepath.Join(gitdir, common)
	}
	common = filepath.Clean(common)
	if filepath.Dir(gitdir) != filepath.Join(common, "worktrees") {
		return "", fmt.Errorf("gitdir %s is not a worktree of the repository %s", gitdir, common)
	}
	return common, nil
}

// openWorkspaces returns the distinct workspaces of the open step rows that run on hostName, in row order. Each is a
// repository, or a worktree of one, which a sweep asks whether it lists a directory with no .git entry.
func openWorkspaces(open []store.StepRow, hostName string) []string {
	var dirs []string
	for _, row := range open {
		if row.Host == hostName && row.Workspace != "" && !slices.Contains(dirs, row.Workspace) {
			dirs = append(dirs, row.Workspace)
		}
	}
	return dirs
}
