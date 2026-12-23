// Package hostrepo reads the origin of a checkout on a host that engine work runs on: the default branch the checkout
// records for it, and the ref that branch is fetched into. It reads only the checkout, never origin.
package hostrepo

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/joshsymonds/orrery/internal/hostexec"
)

// headName is the name origin's HEAD has among a repository's remote-tracking refs.
const headName = "HEAD"

// originHeadRef is the symbolic ref that names origin's default branch among a repository's remote-tracking refs, as
// git clone and git remote set-head leave it.
const originHeadRef = "refs/remotes/origin/HEAD"

// symbolicRefNone is the exit status of `git symbolic-ref -q` when the ref is no symbolic ref.
const symbolicRefNone = 1

// TrackingRef returns the remote-tracking ref of origin that branch, a full ref under refs/heads/, is fetched into:
// refs/remotes/origin/ and the branch's name.
func TrackingRef(branch string) string {
	return "refs/remotes/origin/" + strings.TrimPrefix(branch, "refs/heads/")
}

// DefaultBranch returns origin's default branch as the repository at repository on host last recorded it, the full
// local ref under refs/heads/ that refs/remotes/origin/HEAD names, such as refs/heads/main. It reads only the
// repository, never origin, and returns "" when refs/remotes/origin/HEAD is not set or names no ref of origin, as a
// symbolic ref set by hand may.
func DefaultBranch(ctx context.Context, host hostexec.Host, repository string) (string, error) {
	out, err := host.Git(ctx, hostexec.GitCall{Dir: repository, Args: []string{"symbolic-ref", "-q", originHeadRef}})
	if err != nil {
		var gitErr *hostexec.GitError
		if errors.As(err, &gitErr) && gitErr.ExitCode == symbolicRefNone {
			return "", nil
		}
		return "", fmt.Errorf("read origin's default branch in %s: %w", repository, err)
	}
	name, ok := strings.CutPrefix(strings.TrimSpace(string(out)), "refs/remotes/origin/")
	if !ok || name == "" || name == headName {
		return "", nil
	}
	return "refs/heads/" + name, nil
}
