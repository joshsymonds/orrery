package enginehost

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/store"
)

// stepDoneOwned is the one repo-relative path a writing step in these tests owns.
const stepDoneOwned = "pkg/owned.txt"

// stepDoneWriting returns a configure func that makes the fixture's step a writing step in dir, starting at start,
// that owns stepDoneOwned.
func stepDoneWriting(dir, start string) func(*stepRunConfig) {
	return func(cfg *stepRunConfig) {
		cfg.writing = true
		cfg.dir = dir
		cfg.start = start
		cfg.owned = []string{stepDoneOwned}
	}
}

// newStepDoneFixture returns a step loop fixture whose step is configured by configure before its run starts.
func newStepDoneFixture(t *testing.T, configure func(*stepRunConfig)) *stepLoopFixture {
	t.Helper()
	f := newStepLoopFixture(t, nil)
	cfg := f.run.stepRunConfig
	configure(&cfg)
	f.run = newStepRun(cfg)
	return f
}

// stepDoneRepo returns a repo under t.TempDir() with its base commit as the start revision.
func stepDoneRepo(t *testing.T) (dir, start string) {
	t.Helper()
	dir = stepGitTestRepo(t)
	start = stepGitTestRun(t, dir, "rev-parse", "HEAD")
	return dir, start
}

// stepDoneReturn is a done return that names commit as its top-level commit.
func stepDoneReturn(commit string) session.TurnEnded {
	raw := fmt.Sprintf(`{"status":%q,"commit":%q}`, stepLoopDone, commit)
	return session.TurnEnded{StructuredOutput: json.RawMessage(raw)}
}

// stepDoneRoundChecks returns the checks stored for round, in the order they were stored.
func stepDoneRoundChecks(checks []store.StepCheck, round int) []store.StepCheck {
	var out []store.StepCheck
	for _, c := range checks {
		if c.Round == round {
			out = append(out, c)
		}
	}
	return out
}

// stepDoneNames returns the names of checks in order.
func stepDoneNames(checks []store.StepCheck) []string {
	names := make([]string, 0, len(checks))
	for _, c := range checks {
		names = append(names, c.Name)
	}
	return names
}

// stepDoneCheck returns the check named name among checks and fails the test if it is absent.
func stepDoneCheck(t *testing.T, checks []store.StepCheck, name string) store.StepCheck {
	t.Helper()
	for _, c := range checks {
		if c.Name == name {
			return c
		}
	}
	t.Fatalf("no check named %q in %+v", name, checks)
	return store.StepCheck{}
}

func TestStepDoneCleanOwnedCommitEndsDone(t *testing.T) {
	t.Parallel()
	dir, start := stepDoneRepo(t)
	commit := stepGitTestCommit(t, dir, map[string]string{stepDoneOwned: "owned\n"})
	writing := stepDoneWriting(dir, start)

	t.Run("immediate", func(t *testing.T) {
		t.Parallel()
		f := newStepDoneFixture(t, writing)
		_, done := f.start(t)
		ended := stepDoneReturn(commit)
		f.run.Return(ended)
		waitRunEnd(t, done)
		checkCleanOwnedReturn(t, f, ended)
	})
	t.Run("final return before automatic prompt", func(t *testing.T) {
		t.Parallel()
		testStepFinalReturnBeforeAutomaticPrompt(t, newStepDoneFixture(t, writing), commit)
	})
}

func checkCleanOwnedReturn(t *testing.T, f *stepLoopFixture, ended session.TurnEnded) {
	t.Helper()
	row := f.row(t)
	if row.End != stepLoopEndDone || row.Status != stepLoopDone {
		t.Fatalf("end = %q status %q, want done DONE", row.End, row.Status)
	}
	if row.Result != string(ended.StructuredOutput) || row.LoopRound != 1 {
		t.Fatalf("want original return in round one, got %+v", row)
	}
	wantNames := []string{stepLoopSchemaName, stepGitHeadName, stepGitAncestryName, stepGitCleanName, stepGitOwnedName}
	if got := stepDoneNames(row.Checks); !reflect.DeepEqual(got, wantNames) {
		t.Fatalf("checks = %v, want %v", got, wantNames)
	}
	for _, c := range row.Checks {
		if c.Round != 1 || !c.OK {
			t.Errorf("check %+v, want round 1 passing", c)
		}
	}
	if got := f.sessions.continuedTexts(); len(got) != 0 {
		t.Errorf("Continue called %d times for a clean done return, want 0", len(got))
	}
}

func TestStepDoneUnownedPathSendsBackOwned(t *testing.T) {
	t.Parallel()
	dir, start := stepDoneRepo(t)
	commit := stepGitTestCommit(t, dir, map[string]string{"other/outside.txt": "stray\n"})
	f := newStepDoneFixture(t, stepDoneWriting(dir, start))
	_, done := f.start(t)

	for range stepLoopRepeatRounds {
		f.run.Return(stepDoneReturn(commit))
	}
	waitRunEnd(t, done)

	row := f.row(t)
	if row.End != stepLoopEndChecksFailed {
		t.Fatalf("end = %q, want checks_failed", row.End)
	}
	if !strings.Contains(row.Reason, stepGitOwnedName) {
		t.Errorf("reason %q does not name the owned check", row.Reason)
	}
	for _, text := range f.sessions.continuedTexts() {
		if !strings.Contains(text, stepGitOwnedName) {
			t.Errorf("Continue text %q does not name the owned check", text)
		}
	}
	for round := 1; round <= stepLoopRepeatRounds; round++ {
		checks := stepDoneRoundChecks(row.Checks, round)
		if got := len(checks); got != 5 {
			t.Errorf("round %d stored %d checks, want 5: %+v", round, got, checks)
		}
		owned := stepDoneCheck(t, checks, stepGitOwnedName)
		if owned.OK || !strings.Contains(owned.Detail, "other/outside.txt") {
			t.Errorf("round %d owned check = %+v, want a failure naming the path", round, owned)
		}
	}
}

func TestStepDoneReadOnlyDoneReturnEndsDoneWithSchemaCheckOnly(t *testing.T) {
	t.Parallel()
	f := newStepDoneFixture(t, func(cfg *stepRunConfig) {
		cfg.writing = false
		cfg.dir = "/nonexistent/not-a-repo"
		cfg.start = "HEAD"
		cfg.owned = []string{stepDoneOwned}
	})
	_, done := f.start(t)

	f.run.Return(session.TurnEnded{StructuredOutput: json.RawMessage(`{"status":"DONE"}`)})
	waitRunEnd(t, done)

	row := f.row(t)
	if row.End != stepLoopEndDone {
		t.Fatalf("end = %q, want done", row.End)
	}
	want := []store.StepCheck{{Round: 1, Name: stepLoopSchemaName, OK: true}}
	if !reflect.DeepEqual(row.Checks, want) {
		t.Errorf("checks = %+v, want only the schema check %+v", row.Checks, want)
	}
}

func TestStepDoneNonStringCommitSendsBackHeadAndReadOnlyIgnoresIt(t *testing.T) {
	t.Parallel()
	dir, start := stepDoneRepo(t)
	f := newStepDoneFixture(t, stepDoneWriting(dir, start))
	_, done := f.start(t)

	bad := session.TurnEnded{StructuredOutput: json.RawMessage(`{"status":"DONE","commit":123}`)}
	f.run.Return(bad)
	waitUntil(
		t,
		engineOf(f.run),
		"the bad commit is sent back",
		func() bool { return len(f.sessions.continuedTexts()) == 1 },
	)
	if text := f.sessions.continuedTexts()[0]; !strings.Contains(text, stepGitHeadName) {
		t.Errorf("Continue text %q does not name the head check", text)
	}
	f.run.Return(stepDoneReturn(start))
	waitRunEnd(t, done)
	row := f.row(t)
	if row.End != stepLoopEndDone {
		t.Fatalf("writing end = %q, want done after the good return", row.End)
	}
	if head := stepDoneCheck(t, stepDoneRoundChecks(row.Checks, 1), stepGitHeadName); head.OK {
		t.Errorf("round 1 head check = %+v, want a failure for a non-string commit", head)
	}

	ro := newStepDoneFixture(t, func(cfg *stepRunConfig) { cfg.writing = false })
	_, roDone := ro.start(t)
	ro.run.Return(bad)
	waitRunEnd(t, roDone)
	if got := ro.row(t); got.End != stepLoopEndDone {
		t.Fatalf("read-only end = %q, want done for a non-string commit", got.End)
	}
}

func TestStepDoneFallbackEndsDone(t *testing.T) {
	t.Parallel()
	dir, start := stepDoneRepo(t)
	commit := stepGitTestCommit(t, dir, map[string]string{stepDoneOwned: "owned\n"})
	f := newStepDoneFixture(t, stepDoneWriting(dir, start))
	_, done := f.start(t)

	f.run.Return(session.TurnEnded{StructuredOutput: json.RawMessage(`{"status":"DONE"}`)})
	waitRunEnd(t, done)

	row := f.row(t)
	if row.End != stepLoopEndDone || row.Status != stepLoopDone {
		t.Fatalf("end = %q status %q, want done DONE", row.End, row.Status)
	}
	head := stepDoneCheck(t, stepDoneRoundChecks(row.Checks, 1), stepGitHeadName)
	if !head.OK || head.Detail != "HEAD is "+commit {
		t.Errorf("round 1 head check = %+v, want passing at HEAD %s", head, commit)
	}
	if got := f.sessions.continuedTexts(); len(got) != 0 {
		t.Errorf("Continue called %d times for a clean fallback return, want 0", len(got))
	}
}

func TestStepDoneFallbackAtStart(t *testing.T) {
	t.Parallel()
	dir, start := stepDoneRepo(t)
	f := newStepDoneFixture(t, stepDoneWriting(dir, start))
	_, done := f.start(t)

	for range stepLoopRepeatRounds {
		f.run.Return(session.TurnEnded{StructuredOutput: json.RawMessage(`{"status":"DONE"}`)})
	}
	waitRunEnd(t, done)

	row := f.row(t)
	if row.End != stepLoopEndChecksFailed {
		t.Fatalf("end = %q, want checks_failed", row.End)
	}
	checks := stepDoneRoundChecks(row.Checks, 1)
	for _, name := range []string{stepGitHeadName, stepGitOwnedName} {
		c := stepDoneCheck(t, checks, name)
		if c.OK || !strings.Contains(c.Detail, `commit "" does not resolve`) {
			t.Errorf("round 1 %s check = %+v, want a failure for commit \"\"", name, c)
		}
	}
}

func TestStepDoneNamedGoverns(t *testing.T) {
	t.Parallel()
	dir, start := stepDoneRepo(t)
	commit := stepGitTestCommit(t, dir, map[string]string{stepDoneOwned: "owned\n"})
	f := newStepDoneFixture(t, stepDoneWriting(dir, start))
	_, done := f.start(t)

	for range stepLoopRepeatRounds {
		f.run.Return(stepDoneReturn(start))
	}
	waitRunEnd(t, done)

	row := f.row(t)
	if row.End != stepLoopEndChecksFailed {
		t.Fatalf("end = %q, want checks_failed", row.End)
	}
	head := stepDoneCheck(t, stepDoneRoundChecks(row.Checks, 1), stepGitHeadName)
	if want := fmt.Sprintf("HEAD is %s, want %s", commit, start); head.OK || head.Detail != want {
		t.Errorf("round 1 head check = %+v, want failure %q", head, want)
	}
}

func TestStepDoneFallbackOwned(t *testing.T) {
	t.Parallel()
	dir, start := stepDoneRepo(t)
	stepGitTestCommit(t, dir, map[string]string{"other/outside.txt": "stray\n"})
	f := newStepDoneFixture(t, stepDoneWriting(dir, start))
	_, done := f.start(t)

	for range stepLoopRepeatRounds {
		f.run.Return(session.TurnEnded{StructuredOutput: json.RawMessage(`{"status":"DONE"}`)})
	}
	waitRunEnd(t, done)

	row := f.row(t)
	if row.End != stepLoopEndChecksFailed {
		t.Fatalf("end = %q, want checks_failed", row.End)
	}
	owned := stepDoneCheck(t, stepDoneRoundChecks(row.Checks, 1), stepGitOwnedName)
	want := "changed paths outside owned: other/outside.txt; " +
		"take those files out of the commit or declare each in declared_files with its reason, " +
		"and the work in the worktree is kept"
	if owned.OK || owned.Detail != want {
		t.Errorf("round 1 owned check = %+v, want failure %q", owned, want)
	}
}
