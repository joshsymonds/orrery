package hostrepo

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/hostexec"
)

// originRemote is the remote whose default branch the engine reads, and headName the name its HEAD has in a listing.
const (
	originRemote = "origin"
	headName     = "HEAD"
)

// DefaultBranchReadLimit bounds the read of origin's HEAD that EnsureDefaultBranch makes, so an origin that does not
// answer holds the pass that reads it no longer than this. remoteGrace is how long that read, once its context ended,
// waits for the processes it left running, as an accept's fetch of origin waits.
const (
	DefaultBranchReadLimit = time.Minute
	remoteGrace            = 2 * time.Second
)

// originHeadRef is the symbolic ref that names origin's default branch among a repository's remote-tracking refs, as
// git clone and git remote set-head leave it.
const originHeadRef = "refs/remotes/origin/HEAD"

// symbolicRefNone is the exit status of `git symbolic-ref -q` when the ref is no symbolic ref, and remoteMissing that
// of `git remote get-url` when the repository has no such remote.
const (
	symbolicRefNone = 1
	remoteMissing   = 2
)

// LsRemoteHeadArgs returns the git arguments that list remote's HEAD with the branch it names: ls-remote --symref
// remote HEAD. ParseRemoteHead reads their output.
func LsRemoteHeadArgs(remote string) []string {
	return []string{"ls-remote", "--symref", remote, headName}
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
		if found && name == headName && sha != "" && commit == "" {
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
// finds it. A repository that records branch already is not written, so the accepts, held starts and base moves that
// record it at once rarely race for the ref's lock; a write that fails is read again, and passes when another writer
// recorded branch meanwhile. It reads and writes nothing on origin.
func RecordOriginHead(ctx context.Context, host hostexec.Host, repository, branch string) error {
	if recorded, err := DefaultBranch(ctx, host, repository); err == nil && recorded == branch {
		return nil
	}
	args := []string{"symbolic-ref", originHeadRef, TrackingRef(branch)}
	if _, err := host.Git(ctx, hostexec.GitCall{Dir: repository, Args: args}); err != nil {
		if recorded, readErr := DefaultBranch(ctx, host, repository); readErr == nil && recorded == branch {
			return nil
		}
		return fmt.Errorf("record origin's default branch %s in %s: %w", branch, repository, err)
	}
	return nil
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

// EnsureDefaultBranch returns origin's default branch for the repository at repository on host, as DefaultBranch
// reads it, and resolves it when the repository records none: it reads origin's HEAD with git ls-remote --symref
// origin HEAD (ParseRemoteHead), records it (RecordOriginHead), and returns it, so a repository made with git init and
// pushed later, or one recorded before the engine recorded the branch, still has its default branch. A repository with
// no origin remote has no default branch of origin, and returns "". The read of origin is a remote run, bounded by
// DefaultBranchReadLimit; a read that fails or passes the bound is an error that says so.
func EnsureDefaultBranch(ctx context.Context, host hostexec.Host, repository string) (string, error) {
	recorded, err := DefaultBranch(ctx, host, repository)
	if err != nil || recorded != "" {
		return recorded, err
	}
	if _, urlErr := host.Git(
		ctx,
		hostexec.GitCall{Dir: repository, Args: []string{"remote", "get-url", originRemote}},
	); urlErr != nil {
		var gitErr *hostexec.GitError
		if errors.As(urlErr, &gitErr) && gitErr.ExitCode == remoteMissing {
			return "", nil
		}
		return "", fmt.Errorf("read origin of %s: %w", repository, urlErr)
	}
	bound, cancel := context.WithTimeout(ctx, DefaultBranchReadLimit)
	defer cancel()
	listing, err := host.Git(bound, hostexec.GitCall{
		Dir: repository, Args: LsRemoteHeadArgs(originRemote), Remote: true, WaitDelay: remoteGrace,
	})
	if bound.Err() != nil && ctx.Err() == nil {
		return "", fmt.Errorf("read origin's default branch of %s: passed its time bound of %s",
			repository, DefaultBranchReadLimit)
	}
	if err != nil {
		return "", fmt.Errorf("read origin's default branch of %s: %w", repository, err)
	}
	branch, _, err := ParseRemoteHead(originRemote, string(listing))
	if err != nil {
		return "", err
	}
	if recordErr := RecordOriginHead(ctx, host, repository, branch); recordErr != nil {
		return "", recordErr
	}
	return branch, nil
}
