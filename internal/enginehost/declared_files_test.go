package enginehost

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/hostexec"
)

// TestDeclaredFilesCommitCheckAcceptsADeclaredPath: a commit that changes a file outside the owned list passes the
// owned check when the done return declares that file with a reason, and the check names the file it accepted.
func TestDeclaredFilesCommitCheckAcceptsADeclaredPath(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir := stepGitTestRepo(t)
	start := stepGitTestRun(t, dir, "rev-parse", "HEAD")
	commit := stepGitTestCommit(t, dir, map[string]string{
		"mine.go":  "mine\n",
		"extra.go": "declared\n",
	})
	value := json.RawMessage(`{"status":"DONE","declared_files":[{"path":"extra.go","reason":"the change needs it"}]}`)

	checks := commitChecks(
		ctx, hostexec.NewLocal(), dir, start, commit, []string{"mine.go"}, stepDeclaredPaths(value)...,
	)
	owned := stepGitTestCheck(t, checks, stepGitOwnedName)
	if !owned.OK {
		t.Fatalf("owned failed though the return declares extra.go: %s", owned.Detail)
	}
	if !strings.Contains(owned.Detail, "extra.go") {
		t.Errorf("owned detail %q does not name the declared extra.go", owned.Detail)
	}
}

// TestDeclaredFilesCommitCheckRefusesAnUndeclaredPath: a path neither owned nor declared fails the owned check, and the
// failed detail names it and says how to clear it. A declaration with a blank reason, and a declared_files value that
// is not a list, declare nothing.
func TestDeclaredFilesCommitCheckRefusesAnUndeclaredPath(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir := stepGitTestRepo(t)
	start := stepGitTestRun(t, dir, "rev-parse", "HEAD")
	commit := stepGitTestCommit(t, dir, map[string]string{
		"mine.go":  "mine\n",
		"extra.go": "declared\n",
		"other.go": "undeclared\n",
	})
	owned := []string{"mine.go"}
	cases := []struct {
		name  string
		value string
		named []string
		kept  []string
	}{
		{
			name:  "an undeclared path fails and is named",
			value: `{"status":"DONE","declared_files":[{"path":"extra.go","reason":"the change needs it"}]}`,
			named: []string{"other.go"},
			kept:  []string{"declare each in declared_files with its reason", "the work in the worktree is kept"},
		},
		{
			name:  "a blank reason declares nothing",
			value: `{"status":"DONE","declared_files":[{"path":"extra.go","reason":"  "}]}`,
			named: []string{"extra.go", "other.go"},
		},
		{
			name:  "a declared_files value that is not a list declares nothing",
			value: `{"status":"DONE","declared_files":"extra.go"}`,
			named: []string{"extra.go", "other.go"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			value := json.RawMessage(tc.value)
			checks := commitChecks(ctx, hostexec.NewLocal(), dir, start, commit, owned, stepDeclaredPaths(value)...)
			check := stepGitTestCheck(t, checks, stepGitOwnedName)
			if check.OK {
				t.Fatalf("owned passed for %s: %s", tc.value, check.Detail)
			}
			for _, path := range tc.named {
				if !strings.Contains(check.Detail, path) {
					t.Errorf("owned detail %q does not name %s", check.Detail, path)
				}
			}
			for _, text := range tc.kept {
				if !strings.Contains(check.Detail, text) {
					t.Errorf("owned detail %q does not say %q", check.Detail, text)
				}
			}
		})
	}
}
