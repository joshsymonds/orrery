package hostrepo

import (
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
