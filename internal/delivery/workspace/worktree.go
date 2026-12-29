package workspace

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// discardable is the lock reason of a worktree that holds nothing to keep: one whose checkout has not finished, or one
// that Remove found safe and began to delete. Git writes the reason before it writes any file and it stays through a
// crash, so whoever comes next knows the directory can be cleared.
const discardable = "orrery: incomplete workspace, safe to discard"

// lockFile, in a repository's common directory, is locked while Checkout or Remove decides about a worktree and acts.
const lockFile = "orrery-workspaces.lock"

// place is a directory of a repository's that holds, or could hold, a worktree.
type place struct {
	repo string
	// common is the repository's common git directory, with symbolic links resolved.
	common string
	// dir is the worktree's directory, with the symbolic links above it resolved, which is how git lists it.
	dir string
}

// state is what is at a place.
type state int

const (
	// missing is nothing there, and no record of a worktree.
	missing state = iota
	// foreign is something that is not a linked worktree of the repository.
	foreign
	// incomplete is a worktree marked discardable.
	incomplete
	// lost is a worktree git has a record of and whose directory is gone.
	lost
	// present is a linked worktree.
	present
)

// finding is a place's state. A present worktree has its own git directory in admin, and a lost one its last commit in
// head, which is empty when it had none.
type finding struct {
	state state
	admin string
	head  string
}

// open resolves the place dir of repo. Both must be absolute, and repo must be in a repository.
func open(ctx context.Context, repo, dir string) (place, error) {
	if err := checkAbsolute(repo, dir); err != nil {
		return place{}, err
	}
	out, err := git(ctx, repo, nil, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return place{}, fmt.Errorf("open repository %s: %w", repo, err)
	}
	common, err := filepath.EvalSymlinks(strings.TrimSuffix(out, "\n"))
	if err != nil {
		return place{}, fmt.Errorf("open repository %s: %w", repo, err)
	}
	resolved, err := resolveParent(filepath.Clean(dir))
	if err != nil {
		return place{}, err
	}
	return place{repo: repo, common: common, dir: resolved}, nil
}

// resolveParent returns dir with the symbolic links above it resolved. Parents that do not exist yet have none.
func resolveParent(dir string) (string, error) {
	parent, base := filepath.Dir(dir), filepath.Base(dir)
	if parent == dir {
		return dir, nil
	}
	resolved, err := filepath.EvalSymlinks(parent)
	if errors.Is(err, fs.ErrNotExist) {
		resolved, err = resolveParent(parent)
	}
	if err != nil {
		return "", fmt.Errorf("resolve %s: %w", dir, err)
	}
	return filepath.Join(resolved, base), nil
}

// lock takes the repository's lock and returns its release. Another process or call holding it is waited for until ctx
// ends. The kernel releases it when its holder dies.
func (p place) lock(ctx context.Context) (func(), error) {
	file, err := os.OpenFile(filepath.Join(p.common, lockFile), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("lock worktrees of %s: %w", p.repo, err)
	}
	locked, release := make(chan error), make(chan struct{})
	go func() {
		defer file.Close()
		flockErr := syscall.Flock(int(file.Fd()), syscall.LOCK_EX)
		select {
		case locked <- flockErr:
			<-release
		case <-ctx.Done():
		}
	}()
	select {
	case err = <-locked:
		if err != nil {
			close(release)
			return nil, fmt.Errorf("lock worktrees of %s: %w", p.repo, err)
		}
		return func() { close(release) }, nil
	case <-ctx.Done():
		return nil, fmt.Errorf("lock worktrees of %s: %w", p.repo, ctx.Err())
	}
}

// find returns what is at p.
func (p place) find(ctx context.Context) (finding, error) {
	out, err := git(ctx, p.repo, nil, "worktree", "list", "--porcelain", "-z")
	if err != nil {
		return finding{}, fmt.Errorf("list worktrees of %s: %w", p.repo, err)
	}
	head, reason, registered := registration(out, p.dir)
	if registered && reason == discardable {
		return finding{state: incomplete}, nil
	}
	_, err = os.Lstat(p.dir)
	switch {
	case errors.Is(err, fs.ErrNotExist) && registered:
		return finding{state: lost, head: head}, nil
	case errors.Is(err, fs.ErrNotExist):
		return finding{state: missing}, nil
	case err != nil:
		return finding{}, fmt.Errorf("inspect %s: %w", p.dir, err)
	}
	if registered {
		if admin, ok := p.linked(); ok {
			return finding{state: present, admin: admin}, nil
		}
	}
	return finding{state: foreign}, nil
}

// registration returns the commit and lock reason git lists for the linked worktree at dir, and whether it lists one.
// The commit is empty when the worktree is on a branch with none yet. listing is worktree list's porcelain -z output:
// a worktree's attributes are records, and an empty record ends each worktree. The first is the main one.
func registration(listing, dir string) (string, string, bool) {
	for i, block := range strings.Split(listing, "\x00\x00") {
		attributes := strings.Split(block, "\x00")
		if i == 0 || attributes[0] != "worktree "+dir {
			continue
		}
		var head, reason string
		for _, attribute := range attributes[1:] {
			switch name, value, _ := strings.Cut(attribute, " "); name {
			case "HEAD":
				if strings.Trim(value, "0") != "" {
					head = value
				}
			case "locked":
				reason = value
			}
		}
		return head, reason, true
	}
	return "", "", false
}

// linked returns the git directory of the worktree at p, when its .git file names one of the repository's and that one
// names it back. A copy of a worktree names the original's, so work in it would move the original's HEAD.
func (p place) linked() (string, bool) {
	info, err := os.Lstat(p.dir)
	if err != nil || !info.IsDir() {
		return "", false
	}
	admin, _, err := registrationAt(localGitPath, p.dir, p.common)
	return admin, err == nil
}

// create adds the worktree at commit. It carries the discardable mark until every file is in place and checked.
func (p place) create(ctx context.Context, commit string) error {
	_, err := git(ctx, p.repo, nil, "worktree", "add", "--detach", "--lock", "--reason", discardable, p.dir, commit)
	if err != nil {
		return fmt.Errorf("add worktree %s at %s: %w", p.dir, commit, err)
	}
	admin, ok := p.linked()
	if !ok {
		return fmt.Errorf("%w: %s just after it was added", ErrNotWorkspace, p.dir)
	}
	tree, err := p.inspect(ctx, finding{state: present, admin: admin})
	if err != nil {
		return err
	}
	if tree.head != commit || len(tree.changes) > 0 {
		err = fmt.Errorf("a fresh checkout of %s is at %q and differs from it: %s; the repository's filters or line "+
			"ending rules do not reproduce the commit", commit, tree.head, listPaths(tree.changes))
		return errors.Join(err, p.discard(ctx))
	}
	if _, err = git(ctx, p.repo, nil, "worktree", "unlock", p.dir); err != nil {
		return fmt.Errorf("finish worktree %s: %w", p.dir, err)
	}
	return nil
}

// reuse returns nil when the worktree at p is as Checkout would make it at commit.
func (p place) reuse(ctx context.Context, found finding, commit string) error {
	tree, err := p.inspect(ctx, found)
	if err != nil {
		return err
	}
	if tree.head != commit {
		return fmt.Errorf("%w: %s is at %q, not %s", ErrMoved, p.dir, tree.head, commit)
	}
	if !tree.detached {
		return fmt.Errorf("%w: %s is on a branch, which other work can move", ErrNotWorkspace, p.dir)
	}
	return tree.requireClean(p.dir)
}

// discard deletes a worktree that carries the discardable mark. The files go first, because git refuses to remove a
// worktree whose .git file is missing, and its record goes last, so an interruption leaves the mark.
func (p place) discard(ctx context.Context) error {
	if err := os.RemoveAll(p.dir); err != nil {
		return fmt.Errorf("discard worktree %s: %w", p.dir, err)
	}
	if _, err := git(ctx, p.repo, nil, "worktree", "remove", "--force", "--force", p.dir); err != nil {
		return fmt.Errorf("discard worktree %s: %w", p.dir, err)
	}
	return nil
}

// forget drops git's record of a worktree whose directory is gone. Git refuses when someone locked it, as is done for
// a worktree on storage that is not always there.
func (p place) forget(ctx context.Context) error {
	if _, err := git(ctx, p.repo, nil, "worktree", "remove", p.dir); err != nil {
		return fmt.Errorf("forget lost worktree %s: %w", p.dir, err)
	}
	return nil
}

// requireReachable returns ErrUnretained unless a ref every worktree shares reaches commit. No commit needs none.
func (p place) requireReachable(ctx context.Context, commit string) error {
	if commit == "" {
		return nil
	}
	out, err := git(ctx, p.repo, nil, "for-each-ref", "--count=1", "--contains", commit,
		"refs/heads", "refs/tags", "refs/remotes", retainedRefs)
	if err != nil {
		return fmt.Errorf("find a ref that holds %s: %w", commit, err)
	}
	if out == "" {
		return fmt.Errorf(
			"%w: only the worktree %s holds %s; retain it, or check it out there",
			ErrUnretained,
			p.dir,
			commit,
		)
	}
	return nil
}

// ProjectRoot returns the local repository containing this checkout root,
// including validated linked worktrees. It never runs git or reads a remote.
// A checkout with a foreign or broken backlink stays separate.
func ProjectRoot(root string) string {
	marker := filepath.Join(root, ".git")
	info, err := os.Lstat(marker)
	if err != nil {
		return ""
	}
	if physical, resolveErr := filepath.EvalSymlinks(root); resolveErr == nil {
		root = physical
	}
	if !info.Mode().IsRegular() {
		return root
	}
	_, common, err := registrationAt(localGitPath, root, "")
	if err != nil {
		return root
	}
	if filepath.Base(common) == ".git" {
		return filepath.Dir(common)
	}
	// A separate Git directory is the shared identity, not a grant of
	// access to any of its worktrees.
	return common
}

// CheckoutID binds a checkout to both its Git directory and its worktree
// registration. It needs no subprocess on the heartbeat path.
func CheckoutID(root string) string {
	dir, err := filepath.EvalSymlinks(root)
	if err != nil {
		return ""
	}
	admin := filepath.Join(dir, ".git")
	common := admin
	info, err := os.Lstat(admin)
	if err != nil {
		return ""
	}
	if info.Mode().IsRegular() {
		admin, common, err = registrationAt(localGitPath, dir, "")
		if err != nil {
			return ""
		}
	}
	return RegistrationID(common, admin)
}

// RegistrationID rechecks a saved checkout against its original Git directories.
func RegistrationID(common, admin string) string {
	h := sha256.New()
	for _, path := range []string{common, admin} {
		st, failure := os.Stat(path)
		if failure != nil || !st.IsDir() {
			return ""
		}
		stat, ok := st.Sys().(*syscall.Stat_t)
		if !ok {
			return ""
		}
		fmt.Fprintf(h, "%s\x00%d-%d\x00", path, stat.Dev, stat.Ino)
	}
	return fmt.Sprintf("%x", h.Sum(nil))
}

// ProjectCommonDir resolves a local project's Git directory for display.
// Like ProjectRoot it only reads bounded metadata. Use Source for policy.
func ProjectCommonDir(root string) string {
	marker := filepath.Join(root, ".git")
	info, err := os.Stat(marker)
	if err != nil {
		return ""
	}
	if info.IsDir() {
		return marker
	}
	admin, err := localGitPath(root, ".git", "gitdir: ")
	if err != nil {
		return ""
	}
	common, err := localGitPath(admin, "commondir", "")
	if errors.Is(err, fs.ErrNotExist) {
		return admin
	}
	return common
}
