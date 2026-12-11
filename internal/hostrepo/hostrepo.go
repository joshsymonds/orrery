// Package hostrepo makes a repository's checkout available on a host that engine work runs on, and reads the origin of
// a checkout there. It fetches only. Ensure never checks out, resets or changes the branch of a checkout on a host: it
// fetches into the checkout, so a checkout the owner works in keeps its branch, its index and its files.
package hostrepo

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/hostexec"
)

// waitRefPrefix is the prefix of the refs a read of a wait's ref condition fetches origin's refs into.
const waitRefPrefix = "refs/orrery/wait/"

// waitFetchGrace is how long a wait's fetch waits, after its ctx ends, for git's output to finish.
const waitFetchGrace = 2 * time.Second

// waitOrigin is the name of the origin remote a wait's fetch reads, and gitCatFile is git's cat-file, as the reads of a
// wait name them.
const (
	waitOrigin = "origin"
	gitCatFile = "cat-file"
)

// RootLister lists a host's roots: the absolute directories whose folders the host's agent reports, under which a
// checkout may be found. *fleethost.Host satisfies it.
type RootLister interface {
	Roots(ctx context.Context) ([]string, error)
}

// Request describes the checkout that Ensure makes available. Host is the orrery name of the host the checkout is on.
// Origin is the URL of the repository's origin, which the checkout fetches from. Preferred is the directory of a
// checkout the work should use, when that directory is under one of the roots. Base is the commit the checkout must
// hold after the fetch.
type Request struct {
	Host, Origin, Preferred, Base string
}

// OriginURL returns the URL of the origin remote of the checkout at repository on host, with the surrounding space
// trimmed. It fails when git fails, as it does for a repository with no origin.
func OriginURL(ctx context.Context, host hostexec.Host, repository string) (string, error) {
	out, err := host.Git(ctx, hostexec.GitCall{Dir: repository, Args: []string{"remote", "get-url", originRemote}})
	if err != nil {
		return "", fmt.Errorf("origin of %s: %w", repository, err)
	}
	return strings.TrimSpace(string(out)), nil
}

// Ensure makes the checkout that req describes available on host, and returns the path of that checkout. It fetches
// into a checkout under one of roots, and never checks out, resets or changes the branch of a checkout. When no
// checkout has req.Origin, it clones the origin into the first root, under the base name of req.Preferred. A failure
// returns an error that names req.Host and carries git's error.
func Ensure(ctx context.Context, host hostexec.Host, roots RootLister, req Request) (string, error) {
	checkout, err := ensure(ctx, host, roots, req)
	if err != nil {
		return "", fmt.Errorf("hostrepo: %s: %w", req.Host, err)
	}
	return checkout, nil
}

// ensure does the work of Ensure, and returns its errors unnamed for Ensure to name the host in.
func ensure(ctx context.Context, host hostexec.Host, roots RootLister, req Request) (string, error) {
	rootDirs, err := roots.Roots(ctx)
	if err != nil {
		return "", fmt.Errorf("list the agent's roots: %w", err)
	}
	if len(rootDirs) == 0 {
		return "", fmt.Errorf("no root to hold a checkout of %s", req.Origin)
	}
	checkout := findCheckout(ctx, host, rootDirs, req)
	if checkout == "" {
		checkout, err = cloneCheckout(ctx, host, rootDirs[0], req)
	} else {
		err = fetchOrigin(ctx, host, checkout)
	}
	if err != nil {
		return "", err
	}
	if req.Base != "" {
		args := []string{"cat-file", "-e", req.Base + "^{commit}"}
		if _, err = host.Git(ctx, hostexec.GitCall{Dir: checkout, Args: args}); err != nil {
			return "", fmt.Errorf("commit %s is missing from %s after the fetch: %w", req.Base, checkout, err)
		}
	}
	return checkout, nil
}

// findCheckout returns the first candidate checkout whose origin matches req.Origin, or "" when none does. A candidate
// that git refuses, because it is not a checkout the agent admits, is skipped.
func findCheckout(ctx context.Context, host hostexec.Host, rootDirs []string, req Request) string {
	for _, dir := range candidates(ctx, host, rootDirs, req.Preferred) {
		origin, err := OriginURL(ctx, host, dir)
		if err != nil {
			continue
		}
		if SameOrigin(origin, req.Origin) {
			return dir
		}
	}
	return ""
}

// candidates returns the directories that a checkout may be at, in the order Ensure tries them: preferred first, when
// it is set, then the folders at levels 1 and 2 under each root, sorted by path. A directory that host cannot list
// contributes no folders.
func candidates(ctx context.Context, host hostexec.Host, rootDirs []string, preferred string) []string {
	var folders []string
	for _, root := range rootDirs {
		for _, dir := range subdirs(ctx, host, root) {
			folders = append(folders, dir)
			folders = append(folders, subdirs(ctx, host, dir)...)
		}
	}
	slices.Sort(folders)
	folders = slices.Compact(folders)
	if preferred != "" {
		folders = append([]string{preferred}, folders...)
	}
	return folders
}

// subdirs returns the directories directly inside dir, as paths under dir. A name that begins with "." is left out,
// as is a symlink, since a symlink's type is not a directory's. A dir that host cannot list has none.
func subdirs(ctx context.Context, host hostexec.Host, dir string) []string {
	entries, err := host.ReadDir(ctx, dir)
	if err != nil {
		return nil
	}
	var children []string
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".") || !entry.Type().IsDir() {
			continue
		}
		children = append(children, filepath.Join(dir, entry.Name()))
	}
	return children
}

// normalizeOrigin returns url with a trailing "/" and then a trailing ".git" trimmed, so that the two spellings of one
// origin compare equal.
func normalizeOrigin(url string) string {
	return strings.TrimSuffix(strings.TrimSuffix(url, "/"), ".git")
}

// SameOrigin reports whether a and b name one origin: whether they are equal once each has a trailing "/" and then a
// trailing ".git" trimmed (normalizeOrigin), as Ensure compares a checkout's origin with the one it looks for.
func SameOrigin(a, b string) bool {
	return normalizeOrigin(a) == normalizeOrigin(b)
}

// fetchOrigin fetches origin into the checkout at checkout. It moves no ref of the checkout's branches, index or
// working tree.
func fetchOrigin(ctx context.Context, host hostexec.Host, checkout string) error {
	call := hostexec.GitCall{Dir: checkout, Args: []string{"fetch", "origin"}, Remote: true}
	if _, err := host.Git(ctx, call); err != nil {
		return fmt.Errorf("fetch origin in %s: %w", checkout, err)
	}
	return nil
}

// cloneCheckout clones req.Origin into root under the base name of req.Preferred, and returns the path of the clone.
// Preferred names the clone, so its base name must be a directory name of its own: a name that is "." or ".." would
// clone outside root.
func cloneCheckout(ctx context.Context, host hostexec.Host, root string, req Request) (string, error) {
	name := filepath.Base(req.Preferred)
	if req.Preferred == "" || name == "." || name == ".." || name == string(filepath.Separator) {
		return "", fmt.Errorf("clone %s: preferred %q names no directory to clone into", req.Origin, req.Preferred)
	}
	args := []string{"clone", "--", req.Origin, name}
	if _, err := host.Git(ctx, hostexec.GitCall{Dir: root, Args: args, Remote: true}); err != nil {
		return "", fmt.Errorf("clone %s into %s: %w", req.Origin, root, err)
	}
	return filepath.Join(root, name), nil
}

// Checkout returns repository, the path of a checkout on host, when hostrepo finds it under one of roots: it is a folder
// at level 1 or 2 under a root (see candidates), and its origin answers. It fails for any other path, so git runs in no
// checkout outside the roots.
func Checkout(ctx context.Context, host hostexec.Host, roots RootLister, repository string) (string, error) {
	rootDirs, err := roots.Roots(ctx)
	if err != nil {
		return "", fmt.Errorf("list the agent's roots: %w", err)
	}
	checkout := filepath.Clean(repository)
	if !slices.Contains(candidates(ctx, host, rootDirs, ""), checkout) {
		return "", fmt.Errorf("%s is not a folder under a root of the host", repository)
	}
	if _, err = OriginURL(ctx, host, checkout); err != nil {
		return "", fmt.Errorf("no checkout at %s: %w", checkout, err)
	}
	return checkout, nil
}

// FetchWaitRef fetches the origin refs that ref names, a ref or a pattern git fetches, into refs under refs/orrery/wait/
// of checkout. It first deletes the refs an earlier fetch wrote there under the name (dropWaitRefs), so what remains
// after the fetch is what origin has under the name now. The one refspec names those refs and no others: --refmap= keeps
// git from moving a remote-tracking ref that the fetched refs also match, and --no-tags keeps tags out. git's --prune is
// not used: it matches a short name such as main against origin's refs literally, finds no main there beside
// refs/heads/main, deletes the ref the fetch then fails to write, and so fails every fetch of the name after the first.
// A ref with a ":" in it is refused, since the refspec would not name it.
func FetchWaitRef(ctx context.Context, host hostexec.Host, checkout, ref string) error {
	if ref == "" || strings.Contains(ref, ":") {
		return fmt.Errorf("%q is no ref a checkout fetches", ref)
	}
	if err := dropWaitRefs(ctx, host, checkout, ref); err != nil {
		return err
	}
	call := hostexec.GitCall{
		Dir: checkout,
		Args: []string{
			"fetch", "--no-tags", "--no-write-fetch-head", "--refmap=", waitOrigin,
			"+" + ref + ":" + waitRefPrefix + ref,
		},
		Remote:    true,
		WaitDelay: waitFetchGrace,
	}
	if _, err := host.Git(ctx, call); err != nil {
		return fmt.Errorf("fetch origin %s in %s: %w", ref, checkout, err)
	}
	return nil
}

// dropWaitRefs deletes the refs under refs/orrery/wait/ of checkout that match ref, as WaitRefTips matches them, in one
// git update-ref transaction. No match deletes nothing.
func dropWaitRefs(ctx context.Context, host hostexec.Host, checkout, ref string) error {
	out, err := host.Git(ctx, hostexec.GitCall{
		Dir:  checkout,
		Args: []string{"for-each-ref", "--format=%(refname)", waitRefPrefix + ref},
	})
	if err != nil {
		return fmt.Errorf("refs matching %s in %s: %w", ref, checkout, err)
	}
	var deletes strings.Builder
	for name := range strings.SplitSeq(strings.TrimSpace(string(out)), "\n") {
		if name != "" {
			deletes.WriteString("delete " + name + "\n")
		}
	}
	if deletes.Len() == 0 {
		return nil
	}
	_, err = host.Git(ctx, hostexec.GitCall{
		Dir: checkout, Args: []string{"update-ref", "--stdin"}, Stdin: []byte(deletes.String()),
	})
	if err != nil {
		return fmt.Errorf("delete refs matching %s under %s in %s: %w", ref, waitRefPrefix, checkout, err)
	}
	return nil
}

// RefTip is a ref a fetch wrote under refs/orrery/wait/: the name origin gave it, and the commit it names.
type RefTip struct {
	Name, Commit string
}

// WaitRefTips returns the refs under refs/orrery/wait/ that match ref, a ref or a pattern git for-each-ref takes, each with
// the name origin gave it and its commit, in name order. No match is an empty list.
func WaitRefTips(ctx context.Context, host hostexec.Host, checkout, ref string) ([]RefTip, error) {
	out, err := host.Git(ctx, hostexec.GitCall{
		Dir:  checkout,
		Args: []string{"for-each-ref", "--format=%(refname) %(objectname)", waitRefPrefix + ref},
	})
	if err != nil {
		return nil, fmt.Errorf("refs matching %s in %s: %w", ref, checkout, err)
	}
	var tips []RefTip
	for line := range strings.SplitSeq(strings.TrimSpace(string(out)), "\n") {
		if line == "" {
			continue
		}
		name, commit, ok := strings.Cut(line, " ")
		if !ok {
			return nil, fmt.Errorf("refs matching %s in %s: %q names no commit", ref, checkout, line)
		}
		tips = append(tips, RefTip{Name: strings.TrimPrefix(name, waitRefPrefix), Commit: commit})
	}
	return tips, nil
}

// IsAncestor reports whether commit is an ancestor of, or the same commit as, of, in checkout. A commit the checkout does
// not hold is in no ref of it, so it is not an ancestor. A failure that is not git's answer, such as a cancelled ctx, is an
// error.
func IsAncestor(ctx context.Context, host hostexec.Host, checkout, commit, of string) (bool, error) {
	var gitErr *hostexec.GitError
	_, err := host.Git(ctx, hostexec.GitCall{Dir: checkout, Args: []string{gitCatFile, "-e", commit + "^{commit}"}})
	switch {
	case err == nil:
	case errors.As(err, &gitErr) && ctx.Err() == nil:
		return false, nil
	default:
		return false, fmt.Errorf("commit %s in %s: %w", commit, checkout, err)
	}
	_, err = host.Git(ctx, hostexec.GitCall{Dir: checkout, Args: []string{"merge-base", "--is-ancestor", commit, of}})
	switch {
	case err == nil:
		return true, nil
	case errors.As(err, &gitErr) && gitErr.ExitCode == 1 && ctx.Err() == nil:
		return false, nil
	default:
		return false, fmt.Errorf("commit %s against %s in %s: %w", commit, of, checkout, err)
	}
}

// TreeEntry describes the entry at path in the tree of commit in checkout: its object type, "blob" or "tree", and its
// object id. found is false when that tree holds no entry at path.
func TreeEntry(
	ctx context.Context, host hostexec.Host, checkout, commit, path string,
) (kind, oid string, found bool, err error) {
	out, err := host.Git(ctx, hostexec.GitCall{
		Dir:  checkout,
		Args: []string{"ls-tree", "-z", "--full-tree", commit, "--", path},
	})
	if err != nil {
		return "", "", false, fmt.Errorf("entry %s of %s in %s: %w", path, commit, checkout, err)
	}
	record, _, _ := strings.Cut(string(out), "\x00")
	if record == "" {
		return "", "", false, nil
	}
	meta, _, ok := strings.Cut(record, "\t")
	fields := strings.Fields(meta)
	if !ok || len(fields) != 3 {
		return "", "", false, fmt.Errorf("entry %s of %s in %s: %q is no tree entry", path, commit, checkout, record)
	}
	return fields[1], fields[2], true, nil
}

// Blob returns the content of the blob oid in checkout.
func Blob(ctx context.Context, host hostexec.Host, checkout, oid string) ([]byte, error) {
	out, err := host.Git(ctx, hostexec.GitCall{Dir: checkout, Args: []string{gitCatFile, "blob", oid}})
	if err != nil {
		return nil, fmt.Errorf("blob %s in %s: %w", oid, checkout, err)
	}
	return out, nil
}
