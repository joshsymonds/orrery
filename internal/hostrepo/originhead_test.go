package hostrepo

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/hostexec"
)

func TestParseRemoteHead(t *testing.T) {
	t.Parallel()
	const commit = "0123456789abcdef0123456789abcdef01234567"
	tests := []struct {
		name, listing, branch, commit, err string
	}{
		{
			name:    "default branch and commit",
			listing: "ref: refs/heads/trunk\tHEAD\n" + commit + "\tHEAD\n",
			branch:  "refs/heads/trunk", commit: commit,
		},
		{name: "no symref", listing: commit + "\tHEAD\n", err: "names no default branch"},
		{name: "no commit", listing: "ref: refs/heads/trunk\tHEAD\n", err: "names no commit"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			branch, got, err := ParseRemoteHead("origin", tt.listing)
			if tt.err != "" {
				if err == nil || !strings.Contains(err.Error(), tt.err) {
					t.Fatalf("ParseRemoteHead error = %v, want one naming %q", err, tt.err)
				}
				return
			}
			if err != nil || branch != tt.branch || got != tt.commit {
				t.Fatalf("ParseRemoteHead = %q, %q, %v, want %q, %q", branch, got, err, tt.branch, tt.commit)
			}
		})
	}
}

// originHeadRepo makes an empty repository under t.TempDir().
func originHeadRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if out, err := exec.Command("git", "-C", dir, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v: %s", err, out)
	}
	return dir
}

// TestDefaultBranchReadsWhatRecordOriginHeadRecorded checks that a repository that records no default branch of origin
// reads "", and that once RecordOriginHead records trunk, DefaultBranch reads the local branch refs/heads/trunk.
func TestDefaultBranchReadsWhatRecordOriginHeadRecorded(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	host := hostexec.NewLocal()
	repo := originHeadRepo(t)

	if got, err := DefaultBranch(ctx, host, repo); err != nil || got != "" {
		t.Fatalf("DefaultBranch before a record = %q, %v, want none", got, err)
	}
	if err := RecordOriginHead(ctx, host, repo, "refs/heads/trunk"); err != nil {
		t.Fatalf("RecordOriginHead: %v", err)
	}
	if got, err := DefaultBranch(ctx, host, repo); err != nil || got != "refs/heads/trunk" {
		t.Fatalf("DefaultBranch after the record = %q, %v, want refs/heads/trunk", got, err)
	}
}

// TestDefaultBranchOutsideOriginReadsAsUnrecorded checks that a refs/remotes/origin/HEAD set by hand to a ref outside
// refs/remotes/origin/ reads as no recorded default branch, so a snapshot resolves it from origin rather than failing.
func TestDefaultBranchOutsideOriginReadsAsUnrecorded(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	host := hostexec.NewLocal()
	repo := originHeadRepo(t)
	if out, err := exec.Command("git", "-C", repo, "symbolic-ref", originHeadRef, "refs/heads/main").
		CombinedOutput(); err != nil {
		t.Fatalf("git symbolic-ref: %v: %s", err, out)
	}
	if got, err := DefaultBranch(ctx, host, repo); err != nil || got != "" {
		t.Fatalf("DefaultBranch = %q, %v, want none", got, err)
	}
}

// TestEnsureDefaultBranchWithNoOriginIsNone checks that a repository with no origin remote has no default branch of
// origin, and that EnsureDefaultBranch reads nothing from any remote for it.
func TestEnsureDefaultBranchWithNoOriginIsNone(t *testing.T) {
	t.Parallel()
	if got, err := EnsureDefaultBranch(t.Context(), hostexec.NewLocal(), originHeadRepo(t)); err != nil || got != "" {
		t.Fatalf("EnsureDefaultBranch = %q, %v, want none", got, err)
	}
}

// gitAnswer is what an interceptHost's git answers a call it takes with.
type gitAnswer struct {
	out []byte
	err error
}

// interceptHost is a Host that runs git as the wrapped Host does, except a call that git takes, which it answers with
// the gitAnswer git returns; a nil answer passes the call on.
type interceptHost struct {
	hostexec.Host
	git func(ctx context.Context, call hostexec.GitCall) *gitAnswer
}

// Git answers call as git takes it, and runs it on the wrapped Host otherwise.
func (h interceptHost) Git(ctx context.Context, call hostexec.GitCall) ([]byte, error) {
	if answer := h.git(ctx, call); answer != nil {
		return answer.out, answer.err
	}
	return h.Host.Git(ctx, call)
}

// isRecordWrite reports whether call writes refs/remotes/origin/HEAD.
func isRecordWrite(call hostexec.GitCall) bool {
	return len(call.Args) == 3 && call.Args[0] == "symbolic-ref" && call.Args[1] == originHeadRef
}

// TestRecordOriginHeadWritesOnlyWhatDiffers checks that RecordOriginHead writes refs/remotes/origin/HEAD when the
// repository records another branch or none, and writes nothing when it records the branch already.
func TestRecordOriginHeadWritesOnlyWhatDiffers(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	repo := originHeadRepo(t)
	writes := 0
	host := interceptHost{Host: hostexec.NewLocal(), git: func(_ context.Context, call hostexec.GitCall) *gitAnswer {
		if isRecordWrite(call) {
			writes++
		}
		return nil
	}}
	for _, branch := range []string{"refs/heads/trunk", "refs/heads/trunk", "refs/heads/main"} {
		if err := RecordOriginHead(ctx, host, repo, branch); err != nil {
			t.Fatalf("RecordOriginHead %s: %v", branch, err)
		}
	}
	if writes != 2 {
		t.Fatalf("writes = %d, want 2: trunk once, then main", writes)
	}
}

// TestRecordOriginHeadReadsAgainAfterAFailedWrite checks that a write that fails passes when the repository then
// records the branch, as when another writer recorded it first, and fails when it does not.
func TestRecordOriginHeadReadsAgainAfterAFailedWrite(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	local := hostexec.NewLocal()
	locked := errors.New("cannot lock ref 'refs/remotes/origin/HEAD'")
	for _, tc := range []struct {
		name          string
		otherRecorded bool
	}{{name: "another writer recorded it", otherRecorded: true}, {name: "nothing recorded"}} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			repo := originHeadRepo(t)
			host := interceptHost{Host: local, git: func(ctx context.Context, call hostexec.GitCall) *gitAnswer {
				if !isRecordWrite(call) {
					return nil
				}
				if tc.otherRecorded {
					if _, err := local.Git(ctx, call); err != nil {
						t.Fatalf("the other writer's record: %v", err)
					}
				}
				return &gitAnswer{err: locked}
			}}
			err := RecordOriginHead(ctx, host, repo, "refs/heads/trunk")
			if tc.otherRecorded && err != nil {
				t.Fatalf("RecordOriginHead = %v, want it to pass on the other writer's record", err)
			}
			if !tc.otherRecorded && !errors.Is(err, locked) {
				t.Fatalf("RecordOriginHead = %v, want the failed write", err)
			}
		})
	}
}

// TestEnsureDefaultBranchBoundsItsReadOfOrigin checks that EnsureDefaultBranch reads origin's HEAD as a remote run with a
// wait grace, under a context whose deadline the read limit sets, and records the branch the listing names.
func TestEnsureDefaultBranchBoundsItsReadOfOrigin(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	repo := originHeadRepo(t)
	if out, err := exec.Command("git", "-C", repo, "remote", "add", "origin", t.TempDir()).
		CombinedOutput(); err != nil {
		t.Fatalf("git remote add: %v: %s", err, out)
	}
	var read hostexec.GitCall
	bounded := false
	host := interceptHost{Host: hostexec.NewLocal(), git: func(ctx context.Context, call hostexec.GitCall) *gitAnswer {
		if len(call.Args) == 0 || call.Args[0] != "ls-remote" {
			return nil
		}
		read = call
		_, bounded = ctx.Deadline()
		return &gitAnswer{out: []byte("ref: refs/heads/trunk\tHEAD\n0123456789abcdef0123456789abcdef01234567\tHEAD\n")}
	}}

	got, err := EnsureDefaultBranch(ctx, host, repo)
	if err != nil || got != "refs/heads/trunk" {
		t.Fatalf("EnsureDefaultBranch = %q, %v, want refs/heads/trunk", got, err)
	}
	if !bounded || !read.Remote || read.WaitDelay != remoteGrace {
		t.Fatalf(
			"read of origin = %+v with a deadline %t, want a bounded remote run with its wait grace",
			read,
			bounded,
		)
	}
	if recorded, err := DefaultBranch(ctx, hostexec.NewLocal(), repo); err != nil || recorded != "refs/heads/trunk" {
		t.Fatalf("DefaultBranch after = %q, %v, want refs/heads/trunk recorded", recorded, err)
	}
}
