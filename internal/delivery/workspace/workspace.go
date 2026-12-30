// Package workspace holds the local Git operations software delivery works with: an isolated worktree at an exact
// commit, the retention of the commits made in it, its safe removal, and queries over the retained history. It reads
// and records only what Git holds. It never makes a commit, resets a worktree or discards work that has no other copy,
// and it knows nothing of roles, checks or publication.
package workspace

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
)

var (
	// ErrRevision means a revision does not name a commit in the repository, or is not the full commit id that
	// Checkout and Retain require. A branch name is not an identity, since it moves.
	ErrRevision = errors.New("not an exact commit")
	// ErrNotWorkspace means the directory is not an isolated worktree of the repository. It is left as it is.
	ErrNotWorkspace = errors.New("not an isolated worktree of the repository")
	// ErrDirty means the worktree holds uncommitted work or an unfinished Git operation. It is left as it is.
	ErrDirty = errors.New("worktree has uncommitted work")
	// ErrMoved means Checkout found the worktree at another commit. It is left as it is.
	ErrMoved = errors.New("worktree is at another commit")
	// ErrNotDescendant means the worktree's commit does not descend from the base.
	ErrNotDescendant = errors.New("work does not descend from its base")
	// ErrScope means a commit changed a path outside the owned paths, or an owned path is malformed.
	ErrScope = errors.New("outside the owned paths")
	// ErrUnretained means the worktree holds the only reference to a commit, so removing it would lose the commit.
	ErrUnretained = errors.New("commit is not retained")
)

// retainedRefs is where Retain keeps commits reachable. Each ref is named by the commit it holds, so retaining is
// repeatable and two retentions never compete for a name.
const retainedRefs = "refs/vada/retained/"

// Revision is retained work.
type Revision struct {
	// Commit is the full id of the retained commit.
	Commit string
	// Paths are the paths that any commit after the base changed, sorted. A path that was changed and changed back is
	// among them, since the retained history holds that change.
	Paths []string
}

// Checkout makes dir an isolated worktree of repo, with HEAD detached at revision, a full commit id. A worktree already
// there is reused when it is clean at that commit; ignored files in it stay. Anything else there is refused and left
// as it is: ErrDirty and ErrMoved say that it holds work, ErrNotWorkspace that it is something else. What an
// interrupted Checkout or Remove left behind is cleared first, as is Git's record of a worktree whose directory was
// deleted, unless that record is the only reference to a commit (ErrUnretained). Both paths must be absolute. Hooks do
// not run.
func Checkout(ctx context.Context, repo, dir, revision string) error {
	p, err := open(ctx, repo, dir)
	if err != nil {
		return err
	}
	commit, err := exactCommit(ctx, repo, revision)
	if err != nil {
		return err
	}
	unlock, err := p.lock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	found, err := p.find(ctx)
	if err != nil {
		return err
	}
	switch found.state {
	case present:
		return p.reuse(ctx, found, commit)
	case foreign:
		if !emptyDir(p.dir) {
			return fmt.Errorf("%w: %s", ErrNotWorkspace, dir)
		}
	case incomplete:
		err = p.discard(ctx)
	case lost:
		if found.head != commit {
			err = p.requireReachable(ctx, found.head)
		}
		if err == nil {
			err = p.forget(ctx)
		}
	case missing:
	}
	if err != nil {
		return err
	}
	return p.create(ctx, commit)
}

// Retain keeps the work committed in the worktree dir of repo reachable from a ref, so it outlives the worktree, and
// returns it. The worktree must be clean, its HEAD must descend from base, a full commit id, or be base itself, and
// every commit after base may change only owned paths. An owned path ending in "/" owns everything below that
// directory; any other owns that exact path. A nil owned is unrestricted, while an empty one that is not nil owns
// nothing. Both sides of a rename count, as does a change a later commit undoes. A refusal retains nothing and leaves
// the worktree as it is.
//
// A commit that pins a submodule is retained without the submodule's own commits, which Remove then protects.
func Retain(ctx context.Context, repo, dir, base string, owned []string) (Revision, error) {
	return retain(ctx, repo, dir, base, owned, place.cleanHead)
}

// RetainCommitted is Retain for work that ended unfinished: it keeps the commit HEAD names even when the worktree also
// holds uncommitted work or an unfinished Git operation. Every other refusal of Retain applies. The uncommitted work
// is neither kept nor reported, whatever paths it changes, and stays in the worktree, which Remove goes on refusing as
// ErrDirty. So the revision is what was committed, never a statement that the worktree holds nothing more.
func RetainCommitted(ctx context.Context, repo, dir, base string, owned []string) (Revision, error) {
	return retain(ctx, repo, dir, base, owned, place.committedHead)
}

// retain does what Retain says with the commit that head reads from the worktree. It uses that one reading throughout,
// so a commit made meanwhile is neither checked nor kept.
func retain(
	ctx context.Context,
	repo, dir, base string,
	owned []string,
	head func(place, context.Context, finding) (string, error),
) (Revision, error) {
	p, err := open(ctx, repo, dir)
	if err != nil {
		return Revision{}, err
	}
	err = checkOwned(owned)
	if err != nil {
		return Revision{}, err
	}
	from, err := exactCommit(ctx, repo, base)
	if err != nil {
		return Revision{}, err
	}
	found, err := p.find(ctx)
	if err != nil {
		return Revision{}, err
	}
	if found.state != present {
		return Revision{}, fmt.Errorf("%w: %s", ErrNotWorkspace, dir)
	}
	commit, err := head(p, ctx, found)
	if err != nil {
		return Revision{}, err
	}
	descends := false
	if commit != "" {
		if descends, err = isAncestor(ctx, repo, from, commit); err != nil {
			return Revision{}, err
		}
	}
	if !descends {
		return Revision{}, fmt.Errorf("%w: HEAD of %s is %q, base is %s", ErrNotDescendant, dir, commit, from)
	}
	paths, err := touchedPaths(ctx, repo, from, commit)
	if err != nil {
		return Revision{}, err
	}
	if outside := unowned(paths, owned); len(outside) > 0 {
		return Revision{}, fmt.Errorf("%w: commits after %s change %s", ErrScope, from, listPaths(outside))
	}
	if _, err = git(ctx, repo, nil, "update-ref", retainedRefs+commit, commit); err != nil {
		return Revision{}, fmt.Errorf("retain %s: %w", commit, err)
	}
	return Revision{Commit: commit, Paths: paths}, nil
}

// Archive keeps the exact return even when some paths exceed the commission.
// A scope error preserves the revision for inspection without granting its use.
func Archive(ctx context.Context, repo, dir, base string, owned []string) (Revision, error) {
	rev, err := RetainCommitted(ctx, repo, dir, base, nil)
	if err != nil {
		return Revision{}, err
	}
	return rev, checkScope(rev.Paths, owned)
}

// Covers compares raw Git paths with a revised commission. The paths in
// the human-readable record can include quoted non-text names.
func Covers(ctx context.Context, repo, base, head string, owned []string) bool {
	paths, err := touchedPaths(ctx, repo, base, head)
	return err == nil && checkScope(paths, owned) == nil
}

func checkScope(paths, owned []string) error {
	if outside := unowned(paths, owned); len(outside) > 0 {
		return fmt.Errorf("%w: commits change %s", ErrScope, listPaths(outside))
	}
	return nil
}

// Pinned checks for the retention ref written at agreement, not merely a
// commit that another clone of the repository could also contain.
func Pinned(ctx context.Context, repo, revision string) bool {
	found, err := Reference(ctx, repo, retainedRefs+revision)
	return err == nil && found == revision
}

// Pin keeps an agreement's full Git commit reachable without moving a branch.
func Pin(ctx context.Context, repo, revision string) error {
	commit, err := exactCommit(ctx, repo, revision)
	if err != nil {
		return err
	}
	_, err = git(ctx, repo, nil, "update-ref", retainedRefs+commit, commit)
	return err
}

// Remove removes the worktree dir of repo and Git's record of it. A worktree that is already gone is not an error.
// Ignored files go with it. It refuses to lose work: ErrDirty when the worktree is not clean, and ErrUnretained when no
// ref of the repository reaches its commit, or when a submodule in it holds a commit its remotes do not. Retain the
// commit first. A worktree someone locked is refused too.
func Remove(ctx context.Context, repo, dir string) error {
	p, err := open(ctx, repo, dir)
	if err != nil {
		return err
	}
	unlock, err := p.lock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	found, err := p.find(ctx)
	if err != nil {
		return err
	}
	switch found.state {
	case missing:
		return nil
	case foreign:
		return fmt.Errorf("%w: %s", ErrNotWorkspace, dir)
	case incomplete:
		return p.discard(ctx)
	case lost:
		err = p.requireReachable(ctx, found.head)
		if err != nil {
			return err
		}
		return p.forget(ctx)
	case present:
	}
	tree, err := p.inspect(ctx, found)
	if err != nil {
		return err
	}
	err = tree.requireClean(p.dir)
	if err != nil {
		return err
	}
	err = p.requireReachable(ctx, tree.head)
	if err != nil {
		return err
	}
	err = requireSharedSubmodules(ctx, p.dir)
	if err != nil {
		return err
	}
	// The mark lets a later call finish a removal that is interrupted after it has deleted files.
	if _, err = git(ctx, repo, nil, "worktree", "lock", "--reason", discardable, p.dir); err != nil {
		return fmt.Errorf("remove worktree %s: %w", dir, err)
	}
	return p.discard(ctx)
}

// Contains reports whether ancestor is head or an ancestor of head in repo. Each may be any name of a commit.
func Contains(ctx context.Context, repo, head, ancestor string) (bool, error) {
	if err := checkAbsolute(repo); err != nil {
		return false, err
	}
	contained, err := isAncestor(ctx, repo, ancestor, head)
	if err == nil {
		return contained, nil
	}
	// Git resolves both names itself. When it could not, say which of them names no commit.
	for _, name := range []string{head, ancestor} {
		if _, missing := resolveCommit(ctx, repo, name); missing != nil {
			return false, missing
		}
	}
	return false, err
}

// touchedPaths returns the paths changed by the commits of repo that head reaches and base does not, sorted. A merge
// counts the paths where it differs from all its parents, which is what the merge itself wrote. The net difference is
// counted too, since a merge can take one parent's older version of a path.
func touchedPaths(ctx context.Context, repo, base, head string) ([]string, error) {
	commits, err := git(ctx, repo, nil, "rev-list", base+".."+head)
	if err != nil {
		return nil, fmt.Errorf("list commits after %s: %w", base, err)
	}
	// Submodule configuration can hide a changed pin, so it is overridden.
	names := []string{"diff-tree", "-r", "-z", "--name-only", "--no-renames", "--ignore-submodules=none"}
	each, err := git(
		ctx,
		repo,
		[]byte(commits),
		append(slices.Clone(names), "--stdin", "--root", "-c", "--no-commit-id")...)
	if err != nil {
		return nil, fmt.Errorf("list paths changed after %s: %w", base, err)
	}
	net, err := git(ctx, repo, nil, append(names, base, head)...)
	if err != nil {
		return nil, fmt.Errorf("compare %s with %s: %w", base, head, err)
	}
	paths := append(records(each), records(net)...)
	slices.Sort(paths)
	return slices.Compact(paths), nil
}

// checkOwned refuses an owned path that is not a plain path relative to the repository, since it would own nothing.
func checkOwned(owned []string) error {
	for _, entry := range owned {
		name := strings.TrimSuffix(entry, "/")
		if entry != "." && !plainPath(name) {
			return fmt.Errorf("%w: owned path %q is not a plain path relative to the repository", ErrScope, entry)
		}
	}
	return nil
}

// unowned returns the paths no entry of owned covers. A nil owned covers every path.
func unowned(paths, owned []string) []string {
	if owned == nil || slices.Contains(owned, ".") {
		return nil
	}
	var outside []string
	for _, path := range paths {
		if !slices.ContainsFunc(owned, func(entry string) bool {
			return path == entry || strings.HasSuffix(entry, "/") && strings.HasPrefix(path, entry)
		}) {
			outside = append(outside, path)
		}
	}
	return outside
}

// listedPaths caps the paths an error names.
const listedPaths = 20

// listPaths quotes the first paths for an error and counts the rest.
func listPaths(paths []string) string {
	shown := paths[:min(len(paths), listedPaths)]
	text := fmt.Sprintf("%q", shown)
	if more := len(paths) - len(shown); more > 0 {
		text += fmt.Sprintf(" and %d more", more)
	}
	return text
}

// emptyDir reports whether dir is a directory, not a link to one, with nothing in it.
func emptyDir(dir string) bool {
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() {
		return false
	}
	entries, err := os.ReadDir(dir)
	return err == nil && len(entries) == 0
}

// ArchiveCommit applies the same ancestry and path rules to an exact commit
// already retained from an independent repository. Scope failures keep the
// revision for inspection, as in Archive.
func ArchiveCommit(ctx context.Context, repo, head, base string, owned []string) (Revision, error) {
	if err := checkOwned(owned); err != nil {
		return Revision{}, err
	}
	for _, id := range []string{head, base} {
		if _, err := exactCommit(ctx, repo, id); err != nil {
			return Revision{}, err
		}
	}
	ok, err := isAncestor(ctx, repo, base, head)
	if err != nil {
		return Revision{}, err
	}
	if !ok {
		return Revision{}, ErrNotDescendant
	}
	paths, err := touchedPaths(ctx, repo, base, head)
	if err != nil {
		return Revision{}, err
	}
	return Revision{Commit: head, Paths: paths}, checkScope(paths, owned)
}
