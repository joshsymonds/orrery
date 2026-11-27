package hostrepo

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/joshsymonds/orrery/internal/hostexec"
)

// originHeadRef is the symbolic ref that names origin's default branch among a repository's remote-tracking refs, as
// git clone and git remote set-head leave it.
const originHeadRef = "refs/remotes/origin/HEAD"

// symbolicRefNone is the exit status of `git symbolic-ref -q` when the ref is no symbolic ref.
const symbolicRefNone = 1

// LsRemoteHeadArgs returns the git arguments that list remote's HEAD with the branch it names: ls-remote --symref
// remote HEAD. ParseRemoteHead reads their output.
func LsRemoteHeadArgs(remote string) []string {
	return []string{"ls-remote", "--symref", remote, "HEAD"}
}

// ParseRemoteHead returns the default branch of remote, the full ref its HEAD names, such as refs/heads/main, and the
// commit its HEAD names, read from listing, the output of the arguments LsRemoteHeadArgs returns. A listing that names
// no branch or no commit is an error that names remote.
func ParseRemoteHead(remote, listing string) (string, string, error) {
	var branch, commit string
	for line := range strings.SplitSeq(listing, "\n") {
		if target, ok := strings.CutPrefix(line, "ref: "); ok {
			if branch == "" {
				branch, _, _ = strings.Cut(target, "\t")
			}
			continue
		}
		sha, name, found := strings.Cut(line, "\t")
		if found && name == "HEAD" && sha != "" && commit == "" {
			commit = sha
		}
	}
	if branch == "" {
		return "", "", fmt.Errorf("git ls-remote --symref %s HEAD names no default branch", remote)
	}
	if commit == "" {
		return "", "", fmt.Errorf("git ls-remote --symref %s HEAD names no commit", remote)
	}
	return branch, commit, nil
}

// TrackingRef returns the remote-tracking ref of origin that branch, a full ref under refs/heads/, is fetched into:
// refs/remotes/origin/ and the branch's name.
func TrackingRef(branch string) string {
	return "refs/remotes/origin/" + strings.TrimPrefix(branch, "refs/heads/")
}

// RecordOriginHead points refs/remotes/origin/HEAD of the repository at repository on host at the tracking ref of
// branch, origin's default branch, so a later read of the default branch that does not reach origin (DefaultBranch)
// finds it. It reads and writes nothing on origin.
func RecordOriginHead(ctx context.Context, host hostexec.Host, repository, branch string) error {
	args := []string{"symbolic-ref", originHeadRef, TrackingRef(branch)}
	if _, err := host.Git(ctx, hostexec.GitCall{Dir: repository, Args: args}); err != nil {
		return fmt.Errorf("record origin's default branch %s in %s: %w", branch, repository, err)
	}
	return nil
}

// DefaultBranch returns origin's default branch as the repository at repository on host last recorded it, the full
// local ref under refs/heads/ that refs/remotes/origin/HEAD names, such as refs/heads/main. It reads only the
// repository, never origin, and returns "" when refs/remotes/origin/HEAD is not set.
func DefaultBranch(ctx context.Context, host hostexec.Host, repository string) (string, error) {
	out, err := host.Git(ctx, hostexec.GitCall{Dir: repository, Args: []string{"symbolic-ref", "-q", originHeadRef}})
	if err != nil {
		var gitErr *hostexec.GitError
		if errors.As(err, &gitErr) && gitErr.ExitCode == symbolicRefNone {
			return "", nil
		}
		return "", fmt.Errorf("read origin's default branch in %s: %w", repository, err)
	}
	target := strings.TrimSpace(string(out))
	name, ok := strings.CutPrefix(target, "refs/remotes/origin/")
	if !ok {
		return "", fmt.Errorf("%s in %s names %s, which is no ref of origin", originHeadRef, repository, target)
	}
	return "refs/heads/" + name, nil
}
