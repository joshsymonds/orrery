package enginehost

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/engine/session"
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

// TestDeclaredFilesStepGoesOnWithNoStop: a writing step whose done return changes an unowned file it declares passes
// its checks, runs its gate, and ends done, with no send-back to the session.
func TestDeclaredFilesStepGoesOnWithNoStop(t *testing.T) {
	t.Parallel()
	dir, start := stepDoneRepo(t)
	const extra = "docs/extra.md"
	commit := stepGitTestCommit(t, dir, map[string]string{
		stepDoneOwned: "owned\n",
		extra:         "declared\n",
	})
	gate := stepDoneScript(t, "echo green")
	f := newStepDoneFixture(t, stepDoneWriting(dir, start, []string{gate}, time.Minute, &fakeGatePools{}))
	_, done := f.start(t)

	raw := fmt.Sprintf(
		`{"status":%q,"commit":%q,"declared_files":[{"path":%q,"reason":"the change documents the flag"}]}`,
		stepLoopDone, commit, extra,
	)
	f.run.Return(session.TurnEnded{StructuredOutput: json.RawMessage(raw)})
	waitRunEnd(t, done)

	row := f.row(t)
	if row.End != stepLoopEndDone || row.Status != stepLoopDone {
		t.Fatalf("end = %q status %q, want done DONE", row.End, row.Status)
	}
	wantNames := []string{
		stepLoopSchemaName, stepGitHeadName, stepGitAncestryName, stepGitCleanName, stepGitOwnedName, stepLoopGateName,
	}
	if got := stepDoneNames(row.Checks); !reflect.DeepEqual(got, wantNames) {
		t.Fatalf("checks = %v, want %v", got, wantNames)
	}
	for _, c := range row.Checks {
		if c.Round != 1 || !c.OK {
			t.Errorf("check %+v, want round 1 passing", c)
		}
	}
	if got := f.sessions.continuedTexts(); len(got) != 0 {
		t.Errorf("Continue called %d times for a declared done return, want 0", len(got))
	}
}
