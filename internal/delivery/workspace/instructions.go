package workspace

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/joshsymonds/orrery/internal/hostexec"
)

// Tracked returns the blob of each regular file at revision, by path. A symbolic link gets the blob of the regular file
// it reaches, through any chain of links that stays inside the repository. A link that reaches nothing tracked, or
// that loops, is omitted.
func Tracked(ctx context.Context, repo, revision string) (map[string]string, error) {
	return TrackedSizes(ctx, repo, revision, nil)
}

// TrackedSizes also indexes the byte size of each blob for readers that
// must decide whether to open it before allocating its contents.
func TrackedSizes(ctx context.Context, repo, revision string, sizes map[string]int) (map[string]string, error) {
	entries, err := tree(ctx, repo, revision)
	if err != nil {
		return nil, fmt.Errorf("list %s: %w", revision, err)
	}
	files := make(map[string]string, len(entries))
	var links []string
	ids := []string{}
	for name, entry := range entries {
		switch {
		case strings.HasPrefix(entry.mode, "100"):
			files[name] = entry.blob
			if sizes != nil {
				sizes[entry.blob] = entry.size
			}
		case entry.mode == symlinkMode:
			links = append(links, name)
			ids = append(ids, entry.blob)
		}
	}
	if len(links) == 0 {
		return files, nil
	}
	// A link's blob holds its aim, the path it names as written.
	aims, err := blobs(ctx, repo, ids)
	if err != nil {
		return nil, fmt.Errorf("read links at %s: %w", revision, err)
	}
	for _, name := range links {
		if file := reach(entries, aims, name); file != "" {
			files[name] = entries[file].blob
		}
	}
	return files, nil
}

// Reached returns the path of the regular file that a tracked path stands for at a revision, which is another one for a
// link. It returns the path itself when it is not tracked or reaches nothing.
func Reached(ctx context.Context, repo, revision, name string) (string, error) {
	entries, err := tree(ctx, repo, revision)
	if err != nil {
		return "", fmt.Errorf("list %s: %w", revision, err)
	}
	ids := []string{}
	for _, entry := range entries {
		if entry.mode == symlinkMode {
			ids = append(ids, entry.blob)
		}
	}
	if entries[name].mode != symlinkMode {
		return name, nil
	}
	aims, err := blobs(ctx, repo, ids)
	if err != nil {
		return "", fmt.Errorf("read links at %s: %w", revision, err)
	}
	return cmp.Or(reach(entries, aims, name), name), nil
}

// symlinkMode is the mode that Git records for a symbolic link.
const symlinkMode = "120000"

// reach returns the path of the regular file that the entry name reaches by following links, or nothing. An aim that
// is absolute or leaves the repository reaches nothing, and so does a link that comes back to itself.
func reach(entries map[string]treeEntry, aims map[string]string, name string) string {
	seen := map[string]bool{}
	for {
		entry, ok := entries[name]
		switch {
		case !ok || seen[name]:
			return ""
		case strings.HasPrefix(entry.mode, "100"):
			return name
		case entry.mode != symlinkMode:
			return ""
		}
		seen[name] = true
		aim, ok := aims[entry.blob]
		if !ok {
			return ""
		}
		next := path.Join(path.Dir(name), aim)
		if path.IsAbs(aim) || !fs.ValidPath(next) {
			return ""
		}
		name = next
	}
}

// Blob returns the content of one retained blob.
func Blob(ctx context.Context, repo, id string) (string, error) {
	out, err := git(ctx, repo, nil, "cat-file", "blob", id)
	if err != nil {
		return "", fmt.Errorf("read blob %s: %w", id, err)
	}
	return out, nil
}

// CommonBase returns the best common ancestor of two commits, or nothing when their histories are unrelated.
func CommonBase(ctx context.Context, repo, a, b string) (string, error) {
	out, err := git(ctx, repo, nil, "merge-base", a, b)
	switch {
	case answeredNo(err):
		return "", nil
	case err != nil:
		return "", fmt.Errorf("compare %s with %s: %w", a, b, err)
	}
	return strings.TrimSpace(out), nil
}

// Commit returns the full id of the commit that a branch, tag or revision names now.
func Commit(ctx context.Context, repo, revision string) (string, error) {
	return resolveCommit(ctx, repo, revision)
}

// Integration returns the full ref and the commit of the branch that a project integrates on: the default branch of
// origin, or else main or master. Of a local branch and its remote-tracking branch, the one that contains the other is
// current, and the published one decides when they have diverged. Both results are empty when there is no such branch.
// Nothing is fetched.
func Integration(ctx context.Context, repo string) (string, string, error) {
	const remote, local = "refs/remotes/origin/", "refs/heads/"
	names := []string{"main", "master"}
	if out, err := git(ctx, repo, nil, "symbolic-ref", "--quiet", remote+"HEAD"); err == nil {
		names = append([]string{strings.TrimPrefix(strings.TrimSpace(out), remote)}, names...)
	}
	for _, name := range names {
		ours, err := optionalCommit(ctx, repo, local+name)
		if err != nil {
			return "", "", err
		}
		theirs, err := optionalCommit(ctx, repo, remote+name)
		switch {
		case err != nil:
			return "", "", err
		case ours == "" && theirs == "":
			continue
		case theirs == "":
			return local + name, ours, nil
		case ours == "":
			return remote + name, theirs, nil
		}
		ahead, err := isAncestor(ctx, repo, theirs, ours)
		if err != nil {
			return "", "", err
		}
		if ahead {
			return local + name, ours, nil
		}
		return remote + name, theirs, nil
	}
	return "", "", nil
}

func optionalCommit(ctx context.Context, repo, ref string) (string, error) {
	commit, err := resolveCommit(ctx, repo, ref)
	if errors.Is(err, ErrRevision) {
		return "", nil
	}
	return commit, err
}

// Patch returns the change of one file from before to after as a patch that git apply accepts at the repository's
// root. The file is new when before is nil. Nothing is written to a repository.
func Patch(ctx context.Context, name string, before *string, after string) (patch string, err error) {
	dir, err := os.MkdirTemp("", "orrery-guide-")
	if err != nil {
		return "", fmt.Errorf("prepare patch: %w", err)
	}
	defer func() { err = errors.Join(err, os.RemoveAll(dir)) }()
	from := os.DevNull
	if before != nil {
		from = filepath.Join("a", name)
		if failure := writePrivate(filepath.Join(dir, from), *before); failure != nil {
			return "", failure
		}
	}
	to := filepath.Join("b", name)
	if failure := writePrivate(filepath.Join(dir, to), after); failure != nil {
		return "", failure
	}
	out, err := git(ctx, dir, nil, "diff", "--no-index", "--no-color", "--no-ext-diff", "--no-textconv", "--no-prefix",
		"--", from, to)
	// Git exits with 1 when the two differ, and the difference is then with the error.
	var differs *hostexec.GitError
	switch {
	case answeredNo(err) && errors.As(err, &differs):
		out = string(differs.Stdout)
	case err != nil:
		return "", fmt.Errorf("compare guides: %w", err)
	}
	if before == nil {
		// Without prefixes Git names the new file on both sides.
		out = strings.Replace(out, "diff --git b/", "diff --git a/", 1)
	}
	return out, nil
}

func writePrivate(name, text string) error {
	if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
		return fmt.Errorf("prepare patch: %w", err)
	}
	if err := os.WriteFile(name, []byte(text), 0o600); err != nil {
		return fmt.Errorf("prepare patch: %w", err)
	}
	return nil
}
