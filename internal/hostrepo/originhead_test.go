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
