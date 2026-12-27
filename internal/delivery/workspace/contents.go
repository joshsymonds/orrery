package workspace

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// contents is what a worktree holds beside its commit.
type contents struct {
	// head is the commit HEAD names, or empty on a branch with none yet.
	head     string
	detached bool
	// changes are the paths that differ from head, untracked ones included and ignored ones not, and the git operations
	// left unfinished.
	changes []string
}

// requireClean returns ErrDirty when the tree at dir has changes.
func (t contents) requireClean(dir string) error {
	if len(t.changes) > 0 {
		return fmt.Errorf("%w: %s has %s", ErrDirty, dir, listPaths(t.changes))
	}
	return nil
}

// Head returns the full id of the commit the worktree dir is at, and whether dir holds anything that commit does not: a
// staged, unstaged or untracked change, one the index is told to hide, or an unfinished Git operation. Ignored files do
// not count. It only reads, and takes no lock, so it can run beside work in progress; the answer is then of that
// moment. dir is the root of a repository's main worktree or of a linked one, and must be absolute. Git would answer
// for an enclosing repository, or for the worktree a copied link names, so any other directory is ErrNotWorkspace. A
// branch with no commit yet is ErrRevision.
func Head(ctx context.Context, dir string) (string, bool, error) {
	head, changes, err := HeadChanges(ctx, dir)
	return head, len(changes) > 0, err
}

// HeadChanges is Head with the paths and unfinished Git operations that
// account for its dirty flag, obtained in the same worktree inspection.
func HeadChanges(ctx context.Context, dir string) (string, []string, error) {
	err := checkAbsolute(dir)
	if err != nil {
		return "", nil, err
	}
	root, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", nil, fmt.Errorf("inspect worktree %s: %w", dir, err)
	}
	// The git directory comes last, since its path can hold a newline. The path up to the root is empty at the root.
	out, err := git(ctx, root, nil, "rev-parse", "--is-inside-work-tree", "--show-cdup", "--absolute-git-dir")
	if err != nil {
		return "", nil, fmt.Errorf("inspect worktree %s: %w", dir, err)
	}
	admin, atRoot := strings.CutPrefix(strings.TrimSuffix(out, "\n"), "true\n\n")
	if !atRoot || !namesBack(admin, root) {
		return "", nil, fmt.Errorf("%w: %s is not the root of one", ErrNotWorkspace, dir)
	}
	tree, err := place{dir: root}.inspect(ctx, finding{state: present, admin: admin})
	if err != nil {
		return "", nil, err
	}
	if tree.head == "" {
		return "", nil, fmt.Errorf("%w: %s is on a branch with no commit yet", ErrRevision, dir)
	}
	return tree.head, tree.changes, nil
}

// namesBack reports whether the git directory admin is that of the worktree at root. A linked worktree's names its
// worktree in a file that no other git directory has.
func namesBack(admin, root string) bool {
	name := filepath.Join(admin, "gitdir")
	if _, err := os.Lstat(name); errors.Is(err, fs.ErrNotExist) {
		return true
	}
	back, ok := readPath(name, "")
	return ok && back == filepath.Join(root, ".git")
}

// cleanHead returns the commit HEAD names at p, or nothing on a branch with none yet. It returns ErrDirty when the
// worktree holds anything else.
func (p place) cleanHead(ctx context.Context, found finding) (string, error) {
	tree, err := p.inspect(ctx, found)
	if err != nil {
		return "", err
	}
	return tree.head, tree.requireClean(p.dir)
}

// committedHead returns the commit HEAD names at p, or nothing on a branch with none yet, whatever else is there.
func (p place) committedHead(ctx context.Context, _ finding) (string, error) {
	head, err := resolveCommit(ctx, p.dir, "HEAD")
	if errors.Is(err, ErrRevision) {
		return "", nil
	}
	return head, err
}

// inspect reads the worktree at p. Status reports HEAD and the changes against it in one reading.
func (p place) inspect(ctx context.Context, found finding) (contents, error) {
	out, err := git(ctx, p.dir, nil, "status", "--porcelain=v2", "--branch", "-z", "--untracked-files=all",
		"--no-renames", "--ignore-submodules=none")
	if err != nil {
		return contents{}, fmt.Errorf("inspect worktree %s: %w", p.dir, err)
	}
	var t contents
	for _, record := range records(out) {
		if oid, ok := strings.CutPrefix(record, "# branch.oid "); ok {
			if oid != "(initial)" {
				t.head = oid
			}
			continue
		}
		if branch, ok := strings.CutPrefix(record, "# branch.head "); ok {
			t.detached = branch == "(detached)"
			continue
		}
		if !strings.HasPrefix(record, "# ") {
			t.changes = append(t.changes, changedPath(record))
		}
	}
	hidden, err := p.hiddenChanges(ctx)
	if err != nil {
		return contents{}, err
	}
	t.changes = append(t.changes, hidden...)
	for _, name := range []string{
		"MERGE_HEAD", "CHERRY_PICK_HEAD", "REVERT_HEAD", "rebase-merge", "rebase-apply", "sequencer", "BISECT_LOG",
	} {
		if _, err = os.Lstat(filepath.Join(found.admin, name)); err == nil {
			t.changes = append(t.changes, "unfinished "+name)
		}
	}
	return t, nil
}

// The number of space-separated fields before the path in porcelain v2's ordinary and unmerged records.
const (
	ordinaryFields = 8
	unmergedFields = 10
)

// changedPath returns the path of a porcelain v2 record. An untracked record is its path after "? ".
func changedPath(record string) string {
	fields := 1
	switch record[0] {
	case '1':
		fields = ordinaryFields
	case 'u':
		fields = unmergedFields
	}
	parts := strings.SplitN(record, " ", fields+1)
	return parts[len(parts)-1]
}

// hiddenChanges returns the paths whose changes status cannot see, because the index says to assume they are unchanged
// or to skip them. A skipped path with no file is a sparse checkout's, which hides nothing.
func (p place) hiddenChanges(ctx context.Context) ([]string, error) {
	out, err := git(ctx, p.dir, nil, "ls-files", "-v", "-z")
	if err != nil {
		return nil, fmt.Errorf("list index of %s: %w", p.dir, err)
	}
	var hidden []string
	for _, record := range records(out) {
		tag, name, _ := strings.Cut(record, " ")
		if tag == "S" {
			if _, err = os.Lstat(filepath.Join(p.dir, name)); err != nil {
				continue
			}
		} else if tag != strings.ToLower(tag) {
			continue
		}
		hidden = append(hidden, name+" (its index entry hides changes)")
	}
	return hidden, nil
}

// requireSharedSubmodules returns ErrUnretained when a submodule checked out in dir, or in a submodule of it, is at a
// commit none of its remotes or tags reach. A worktree's submodules keep their commits in the worktree's own git
// directory or below dir, so they go when it goes.
func requireSharedSubmodules(ctx context.Context, dir string) error {
	out, err := git(ctx, dir, nil, "ls-files", "--stage", "-z")
	if err != nil {
		return fmt.Errorf("list submodules of %s: %w", dir, err)
	}
	for _, record := range records(out) {
		entry, name, _ := strings.Cut(record, "\t")
		if !strings.HasPrefix(entry, "160000 ") {
			continue
		}
		module := filepath.Join(dir, name)
		if _, err = os.Lstat(filepath.Join(module, ".git")); err != nil {
			continue
		}
		holder, refErr := git(
			ctx,
			module,
			nil,
			"for-each-ref",
			"--count=1",
			"--contains",
			"HEAD",
			"refs/remotes",
			"refs/tags",
		)
		if refErr != nil {
			return fmt.Errorf("inspect submodule %s: %w", module, refErr)
		}
		if holder == "" {
			return fmt.Errorf("%w: only the submodule at %s holds its commit; push it to the submodule's remote",
				ErrUnretained, module)
		}
		err = requireSharedSubmodules(ctx, module)
		if err != nil {
			return err
		}
	}
	return nil
}
