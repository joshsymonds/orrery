package workspace

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/joshsymonds/orrery/internal/hostexec"
)

// environment returns the environment every git here runs in. Variables that point git at another repository, index,
// object store or history are dropped, as git itself drops them on entering another repository. Replacements and grafts
// are off, because they make history look like something its commits do not say. Configuration a repository carries for
// its owner's use is overridden where it would run a program, hide a change or leave files out.
func environment() []string {
	env := slices.DeleteFunc(os.Environ(), func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")
		switch name {
		case "GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_ATTR_SOURCE", "GIT_COMMON_DIR", "GIT_CONFIG",
			"GIT_CONFIG_COUNT", "GIT_CONFIG_PARAMETERS", "GIT_DIR", "GIT_GRAFT_FILE", "GIT_IMPLICIT_WORK_TREE",
			"GIT_INDEX_FILE", "GIT_NAMESPACE", "GIT_OBJECT_DIRECTORY", "GIT_PREFIX", "GIT_REPLACE_REF_BASE",
			"GIT_SHALLOW_FILE", "GIT_WORK_TREE":
			return true
		}
		return false
	})
	return append(env,
		"GIT_NO_REPLACE_OBJECTS=1",
		"GIT_GRAFT_FILE="+os.DevNull,
		"GIT_OPTIONAL_LOCKS=0",
		"GIT_CONFIG_COUNT=4",
		"GIT_CONFIG_KEY_0=core.hooksPath", "GIT_CONFIG_VALUE_0="+os.DevNull,
		"GIT_CONFIG_KEY_1=core.fsmonitor", "GIT_CONFIG_VALUE_1=false",
		"GIT_CONFIG_KEY_2=core.sparseCheckout", "GIT_CONFIG_VALUE_2=false",
		"GIT_CONFIG_KEY_3=submodule.recurse", "GIT_CONFIG_VALUE_3=false",
	)
}

// git runs git in dir, feeds it stdin and returns its stdout untrimmed. It runs through hostexec, so a change to a
// repository's worktrees takes turns with the ones steps make. The run is marked Remote for its process group: a
// filter git started dies with it when ctx ends, instead of holding the call open.
func git(ctx context.Context, dir string, stdin []byte, args ...string) (string, error) {
	local := &hostexec.Local{Environ: environment()}
	out, err := local.Git(ctx, hostexec.GitCall{Dir: dir, Args: args, Stdin: stdin, Remote: true})
	if err != nil {
		if ctx.Err() != nil {
			return "", fmt.Errorf("git in %s: %w: %w", dir, ctx.Err(), err)
		}
		return "", fmt.Errorf("git in %s: %w", dir, err)
	}
	return string(out), nil
}

// answeredNo reports whether err is git's exit status 1, with which it answers a question no. A failure exits higher.
func answeredNo(err error) bool {
	var gitErr *hostexec.GitError
	return errors.As(err, &gitErr) && gitErr.ExitCode == 1
}

// resolveCommit returns the full id of the commit revision names in repo.
func resolveCommit(ctx context.Context, repo, revision string) (string, error) {
	out, err := git(ctx, repo, nil, "rev-parse", "--verify", "--quiet", "--end-of-options", revision+"^{commit}")
	switch {
	case answeredNo(err):
		return "", fmt.Errorf("%w: %q names no commit in %s", ErrRevision, revision, repo)
	case err != nil:
		return "", fmt.Errorf("resolve %q: %w", revision, err)
	}
	return strings.TrimSpace(out), nil
}

// exactCommit returns revision when it is the full id of a commit in repo.
func exactCommit(ctx context.Context, repo, revision string) (string, error) {
	commit, err := resolveCommit(ctx, repo, revision)
	if err != nil {
		return "", err
	}
	if commit != revision {
		return "", fmt.Errorf("%w: %q is not a full commit id; it names %s now", ErrRevision, revision, commit)
	}
	return commit, nil
}

// isAncestor reports whether ancestor is head or an ancestor of it. Each may be any name of a commit.
func isAncestor(ctx context.Context, repo, ancestor, head string) (bool, error) {
	_, err := git(ctx, repo, nil, "merge-base", "--is-ancestor", "--end-of-options", ancestor, head)
	switch {
	case answeredNo(err):
		return false, nil
	case err != nil:
		return false, fmt.Errorf("relate %s to %s: %w", ancestor, head, err)
	}
	return true, nil
}

// records splits the NUL-terminated records of a git command run with -z.
func records(out string) []string {
	return slices.DeleteFunc(strings.Split(out, "\x00"), func(record string) bool { return record == "" })
}

// checkAbsolute refuses a relative path, which would depend on the directory the process happens to run in.
func checkAbsolute(paths ...string) error {
	for _, p := range paths {
		if !filepath.IsAbs(p) {
			return fmt.Errorf("path %q is not absolute", p)
		}
	}
	return nil
}

// plainPath reports whether name is a path below a repository's root, spelled the way git spells it.
func plainPath(name string) bool {
	return name != "." && filepath.IsLocal(name) && path.Clean(name) == name
}

// Source identifies the selected repository and worktree independently.
func Source(ctx context.Context, repo string) (string, string, error) {
	out, err := git(ctx, repo, nil, "rev-parse", "--path-format=absolute", "--git-common-dir", "--git-dir")
	common, admin, ok := strings.Cut(strings.TrimSuffix(out, "\n"), "\n")
	if err != nil || !ok || strings.Contains(admin, "\n") {
		return "", "", fmt.Errorf("identify source %q: %w", repo, err)
	}
	return common, admin, nil
}

// HostProfile recognizes only an explicit local host selection.
func HostProfile(ctx context.Context, repo string) bool {
	text, err := git(ctx, repo, nil, "config", "--local", "--no-includes", "--get", "orrery.environment")
	return err == nil && strings.TrimSpace(text) == "host"
}

// HasEntry distinguishes an absent entry from failure to read the tree.
func HasEntry(ctx context.Context, repo, revision, name string) (bool, error) {
	out, err := git(ctx, repo, nil, "ls-tree", "-z", revision, "--", name)
	return out != "", err
}

// Object resolves a tracked input without reading it from a different checkout.
func Object(ctx context.Context, repo, revision, name string) string {
	out, err := git(ctx, repo, nil, "rev-parse", "--verify", "--end-of-options", revision+":"+name)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

// Ignored requires an untracked, ignored destination so an ordinary add
// cannot sweep a private file into a contribution.
func Ignored(ctx context.Context, repo, name string) bool {
	_, err := git(ctx, repo, nil, "check-ignore", "-q", "--", name)
	return err == nil
}

// Matches verifies that activation will read the approved bytes.
func Matches(ctx context.Context, dir, id string, data []byte) bool {
	out, err := git(ctx, dir, data, "hash-object", "--stdin")
	return err == nil && strings.TrimSpace(out) == id
}

// Lookup reads the immutable Candidate without running repository tools or filters.
func Lookup(ctx context.Context, repo, revision, part, query string) (string, error) {
	if query == "" {
		return "", errors.New("empty lookup")
	}
	if part == "search" {
		text, err := git(ctx, repo, nil, "grep", "--no-textconv", "-n", "-I", "-F", "-e", query, revision, "--")
		if answeredNo(err) {
			return "", nil
		}
		return text, err
	}
	if !filepath.IsLocal(query) || path.Clean(query) != query {
		return "", errors.New("invalid source path")
	}
	return git(ctx, repo, nil, "cat-file", "blob", revision+":"+query)
}

// File returns the tracked bytes of name at revision and the ID of its blob, which is empty when revision has none.
func File(ctx context.Context, repo, revision, name string) ([]byte, string, error) {
	id := Object(ctx, repo, revision, name)
	if id == "" {
		return nil, "", nil
	}
	out, err := git(ctx, repo, nil, "cat-file", "blob", id)
	if err != nil {
		return nil, "", fmt.Errorf("read tracked %s: %w", name, err)
	}
	return []byte(out), id, nil
}

// Reference returns the commit that a full ref name points to now.
func Reference(ctx context.Context, repo, ref string) (string, error) {
	if !strings.HasPrefix(ref, "refs/") {
		return "", fmt.Errorf("%q is not a full ref name", ref)
	}
	return resolveCommit(ctx, repo, ref)
}
