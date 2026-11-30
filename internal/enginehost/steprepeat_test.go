package enginehost

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/store"
)

// stepLoopRepeatRounds is how many returns that fail alike end a step checks_failed: the first is sent back, and the
// second repeats it.
const stepLoopRepeatRounds = 2

// repeatKeyRun returns a read-only step run, with no loop running, whose gate is named check, from the project file, and
// runs argv.
func repeatKeyRun(argv []string) *stepRun {
	return &stepRun{stepRunConfig: stepRunConfig{
		id: stepLoopID, gate: argv, gateName: "check", gateSource: "project", logger: slog.New(slog.DiscardHandler),
	}}
}

// repeatKeyGateRound returns the checks of a round whose gate, run as argv holding members, exited exit with stdout and
// stderr as its tails.
func repeatKeyGateRound(
	t *testing.T, argv []string, members []grants.Member, exit int, stdout, stderr string,
) []store.StepCheck {
	t.Helper()
	record, err := stepGateRecord("check", "project", argv, members)
	if err != nil {
		t.Fatalf("stepGateRecord: %v", err)
	}
	return []store.StepCheck{
		{Round: 1, Name: stepLoopSchemaName, OK: true},
		{
			Round: 1, Name: stepLoopGateName, Detail: record + fmt.Sprintf("gate exited %d", exit),
			Stdout: stdout, Stderr: stderr,
		},
	}
}

// TestStepLoopRepeatKeyComparesGateFailuresWithoutTheirNoise keys gate rounds whose output tells the same failure with
// other run times, another load, another member held, timestamps and progress lines, and in another order: they repeat
// each other. A round where another test fails does not, nor one whose gate exited otherwise, since the exit is a fact
// and is kept. A return check line is compared by the part before its first ": ", what failed, so one that names
// another task differs, and one that names the same field with another value the model chose does not.
func TestStepLoopRepeatKeyComparesGateFailuresWithoutTheirNoise(t *testing.T) {
	t.Parallel()
	argv := []string{"just", "check"}
	r := repeatKeyRun(argv)
	first := repeatKeyGateRound(t, argv, []grants.Member{{Pool: "box", Name: "example-a"}}, 1,
		"ok  \texample.test/a\t0.12s\n--- FAIL: TestOne (0.01s)\n    one_test.go:12: got 3, want 4\n"+
			"--- FAIL: TestTwo (1.50s)\nFAIL\texample.test/b\t2.345s\n",
		"gate-remote: example-a load 3.20 cpus 64\n2026/11/27 10:00:01 building\n")
	noisy := repeatKeyGateRound(t, argv, []grants.Member{{Pool: "box", Name: "example-b"}}, 1,
		"--- FAIL: TestTwo (1.71s)\nok  \texample.test/a\t0.15s\n--- FAIL: TestOne (0.02s)\n"+
			"    one_test.go:12: got 3, want 4\nFAIL\texample.test/b\t2.9s\n",
		"gate-remote: example-b load 9.90 cpus 64\n2026/11/27 10:07:41 building\n")
	other := repeatKeyGateRound(t, argv, []grants.Member{{Pool: "box", Name: "example-a"}}, 1,
		"ok  \texample.test/a\t0.12s\n--- FAIL: TestOne (0.01s)\n    one_test.go:12: got 3, want 4\n"+
			"--- FAIL: TestThree (1.50s)\nFAIL\texample.test/b\t2.345s\n",
		"gate-remote: example-a load 3.20 cpus 64\n2026/11/27 10:00:01 building\n")

	key, _, _ := r.repeatKey(t.Context(), first)
	if key == "" {
		t.Fatal("repeat key of a failed gate round is empty")
	}
	if got, _, _ := r.repeatKey(t.Context(), noisy); got != key {
		t.Errorf("a round that fails the same tests with other noise has key %q, want %q", got, key)
	}
	if got, _, _ := r.repeatKey(t.Context(), other); got == key {
		t.Errorf("a round where another test fails has the key %q of the first round, want another", got)
	}

	killed := repeatKeyGateRound(t, argv, []grants.Member{{Pool: "box", Name: "example-a"}}, 137,
		"ok  \texample.test/a\t0.12s\n--- FAIL: TestOne (0.01s)\n    one_test.go:12: got 3, want 4\n"+
			"--- FAIL: TestTwo (1.50s)\nFAIL\texample.test/b\t2.345s\n",
		"gate-remote: example-a load 3.20 cpus 64\n2026/11/27 10:00:01 building\n")
	if got, _, _ := r.repeatKey(t.Context(), killed); got == key {
		t.Errorf("a round whose gate exited 137 has the key %q of one that exited 1, want another", got)
	}

	refused := func(line string) []store.StepCheck {
		return []store.StepCheck{{Round: 1, Name: stepLoopReturnName, Detail: line}}
	}
	zero, _, _ := r.repeatKey(t.Context(), refused("tasks[0] files: empty"))
	if one, _, _ := r.repeatKey(t.Context(), refused("tasks[1] files: empty")); one == zero {
		t.Errorf("return check lines that name other tasks have one key %q, want two", one)
	}
	if other, _, _ := r.repeatKey(t.Context(), refused("tasks[0] files: [\"b.go\"] not owned")); other != zero {
		t.Errorf("return check lines on one field with other values have keys %q and %q, want one", other, zero)
	}
}

// repeatGateScript returns a gate script that counts its runs in a file under t.TempDir() and then runs body, which reads
// the run's number from n, and exits 1.
func repeatGateScript(t *testing.T, body string) string {
	t.Helper()
	count := filepath.Join(t.TempDir(), "runs")
	return stepDoneScript(t, fmt.Sprintf(
		"n=$(cat %[1]q 2>/dev/null || echo 0); n=$((n + 1)); echo $n > %[1]q\n%[2]s\nexit 1", count, body))
}

// TestStepLoopGateFailingAlikeOnOneCommitEndsChecksFailed returns one commit twice to a writing step whose gate fails the
// same test on each run, with other run times and another load. The second round repeats the first, with no new
// commit, so the step ends checks_failed with a reason that names HEAD.
func TestStepLoopGateFailingAlikeOnOneCommitEndsChecksFailed(t *testing.T) {
	t.Parallel()
	dir, start := stepDoneRepo(t)
	commit := stepGitTestCommit(t, dir, map[string]string{stepDoneOwned: "owned\n"})
	gate := repeatGateScript(t, `echo "--- FAIL: TestSame (0.0${n}s)"; printf 'FAIL\texample.test/pkg\t%s.5s\n' "$n"; `+
		`echo "gate-remote: example-box load ${n}.0 cpus 64" >&2`)
	f := newStepDoneFixture(t, stepDoneWriting(dir, start, []string{gate}, time.Minute, &fakeGatePools{}))
	_, done := f.start(t)

	for range stepLoopRepeatRounds {
		f.run.Return(stepDoneReturn(commit))
	}
	waitRunEnd(t, done)

	continued := f.sessions.continuedTexts()
	if len(continued) != 1 {
		t.Fatalf("Continue called %d times, want 1", len(continued))
	}
	const ends = "A later return that fails the same checks with the same lines as this one or an earlier one sent " +
		"back since your last return that passed its checks, with no change to a file since that one, ends the step."
	if !strings.HasSuffix(continued[0], "\n"+ends) {
		t.Errorf("Continue text %q does not end with %q", continued[0], ends)
	}
	row := f.row(t)
	want := fmt.Sprintf("round 2 repeated round 1: the same checks failed with the same lines and HEAD still holds "+
		"tree %s, so no commit changed a file; gate: ", stepGitTestRun(t, dir, "rev-parse", commit+"^{tree}"))
	if row.End != stepLoopEndChecksFailed || !strings.HasPrefix(row.Reason, want) {
		t.Fatalf("end = %q reason %q, want checks_failed with a reason that opens %q", row.End, row.Reason, want)
	}
	if second := stepDoneCheck(t, stepDoneRoundChecks(row.Checks, 2), stepLoopGateName); !strings.Contains(
		second.Stdout, "TestSame (0.02s)",
	) {
		t.Errorf("round 2 gate stdout = %q, want the second run's own run time", second.Stdout)
	}
}

// TestStepLoopGateFailingOtherwiseOnOneCommitIsSentBack returns one commit three times to a writing step whose gate
// fails one test on its first run and another on its later runs. The second round fails otherwise than the first, so
// it is sent back with no new commit; the third fails as the second did, and ends the step.
func TestStepLoopGateFailingOtherwiseOnOneCommitIsSentBack(t *testing.T) {
	t.Parallel()
	dir, start := stepDoneRepo(t)
	commit := stepGitTestCommit(t, dir, map[string]string{stepDoneOwned: "owned\n"})
	gate := repeatGateScript(t,
		`if [ "$n" -eq 1 ]; then echo "--- FAIL: TestAlpha (0.01s)"; else echo "--- FAIL: TestBeta (0.0${n}s)"; fi`)
	f := newStepDoneFixture(t, stepDoneWriting(dir, start, []string{gate}, time.Minute, &fakeGatePools{}))
	_, done := f.start(t)

	for range 3 {
		f.run.Return(stepDoneReturn(commit))
	}
	waitRunEnd(t, done)

	if got := len(f.sessions.continuedTexts()); got != 2 {
		t.Fatalf("Continue called %d times, want 2", got)
	}
	row := f.row(t)
	if want := "round 3 repeated round 2: "; row.End != stepLoopEndChecksFailed ||
		!strings.HasPrefix(row.Reason, want) {
		t.Fatalf("end = %q reason %q, want checks_failed with a reason that opens %q", row.End, row.Reason, want)
	}
}

// TestStepLoopNewCommitWithTheSameFailureIsSentBack returns a writing step's commit that changes a path it does not own,
// then a new commit that still does, then that commit amended with only its message changed. The owned check fails with the same line
// each round, but the second round changed a file, so it is sent back; the third's amend is a new commit with the same
// tree, no change, so it ends the step checks_failed.
func TestStepLoopNewCommitWithTheSameFailureIsSentBack(t *testing.T) {
	t.Parallel()
	dir, start := stepDoneRepo(t)
	first := stepGitTestCommit(t, dir, map[string]string{"other/outside.txt": "stray\n"})
	f := newStepDoneFixture(t, stepDoneWriting(dir, start, nil, time.Minute, &fakeGatePools{}))
	_, done := f.start(t)

	f.run.Return(stepDoneReturn(first))
	waitUntil(t, engineOf(f.run), "the first round is sent back", func() bool {
		return len(f.sessions.continuedTexts()) == 1
	})
	second := stepGitTestCommit(t, dir, map[string]string{"other/outside.txt": "still stray\n"})
	f.run.Return(stepDoneReturn(second))
	waitUntil(t, engineOf(f.run), "the second round is sent back", func() bool {
		return len(f.sessions.continuedTexts()) == 2
	})
	stepGitTestRun(t, dir, "commit", "-q", "--amend", "--allow-empty", "-m", "the same change, reworded")
	amended := stepGitTestRun(t, dir, "rev-parse", "HEAD")
	if amended == second {
		t.Fatalf("amend kept commit %s, want a new commit", second)
	}
	f.run.Return(stepDoneReturn(amended))
	waitRunEnd(t, done)

	row := f.row(t)
	for round := 1; round <= 3; round++ {
		owned := stepDoneCheck(t, stepDoneRoundChecks(row.Checks, round), stepGitOwnedName)
		if owned.OK || !strings.Contains(owned.Detail, "other/outside.txt") {
			t.Errorf("round %d owned check = %+v, want it failing on other/outside.txt", round, owned)
		}
	}
	want := fmt.Sprintf("round 3 repeated round 2: the same checks failed with the same lines and HEAD still holds "+
		"tree %s, so no commit changed a file; owned: ", stepGitTestRun(t, dir, "rev-parse", second+"^{tree}"))
	if row.End != stepLoopEndChecksFailed || !strings.HasPrefix(row.Reason, want) {
		t.Fatalf("end = %q reason %q, want checks_failed with a reason that opens %q", row.End, row.Reason, want)
	}
}

// TestStepLoopRoundAfterAJudgeSendBackIsNotARepeat fails a step's schema, passes its checks with a return the judge sends
// back, and then fails the schema as the first round did, twice. The judged round passed its checks, so the third
// round is compared with no failed round before it and is sent back, and the fourth repeats the third.
func TestStepLoopRoundAfterAJudgeSendBackIsNotARepeat(t *testing.T) {
	t.Parallel()
	haiku := &judgeLoopHaiku{replies: []judgeLoopReply{judgeLoopVerdict("unmet", "the report is missing its summary")}}
	f := newJudgeLoopFixture(t, haiku, judgeLoopNoConfig)
	_, done := f.start(t)

	bad := session.TurnEnded{StructuredOutput: json.RawMessage(`{"status":1}`)}
	f.run.Return(bad)
	f.run.Return(judgeLoopDone("first"))
	f.run.Return(bad)
	f.run.Return(bad)
	waitRunEnd(t, done)

	if got := len(f.sessions.continuedTexts()); got != 3 {
		t.Fatalf("Continue called %d times, want 3: round 1, the judge's send-back of round 2, and round 3", got)
	}
	row := f.row(t)
	if want := "round 4 repeated round 3: "; row.End != stepLoopEndChecksFailed ||
		!strings.HasPrefix(row.Reason, want) {
		t.Fatalf("end = %q reason %q, want checks_failed with a reason that opens %q", row.End, row.Reason, want)
	}
	if len(row.Verdicts) != 1 {
		t.Errorf("stored %d verdicts, want the judge's one on round 2: %+v", len(row.Verdicts), row.Verdicts)
	}
}

// TestStepLoopOwnerWordsClearTheRoundsSentBack fails a step's schema, has the owner's words reach the step, and then
// fails the schema as round 1 did, twice. The owner's words are information round 1 did not have, so round 2 is
// compared with no round before it and is sent back, and round 3, which repeats round 2, ends the step.
func TestStepLoopOwnerWordsClearTheRoundsSentBack(t *testing.T) {
	t.Parallel()
	f := newStepLoopFixture(t, nil)
	_, done := f.start(t)

	bad := session.TurnEnded{StructuredOutput: json.RawMessage(`{"status":1}`)}
	f.run.Return(bad)
	f.loopSettled(t)
	if err := f.run.do(t.Context(), func(ctx context.Context) error {
		return f.run.nudgeOwner(ctx, "read the schema before you return")
	}); err != nil {
		t.Fatalf("owner nudge of a step with no turn running: %v", err)
	}
	f.settle(t)
	if row := f.row(t); len(row.LoopFailures) != 0 {
		t.Fatalf("rounds sent back after the owner's words = %+v, want none", row.LoopFailures)
	}
	f.run.Return(bad)
	f.run.Return(bad)
	waitRunEnd(t, done)

	continued := f.sessions.continuedTexts()
	if len(continued) != 3 || continued[1] != "read the schema before you return" {
		t.Fatalf("Continue texts = %q, want round 1 sent back, the owner's words, then round 2 sent back", continued)
	}
	row := f.row(t)
	if want := "round 3 repeated round 2: "; row.End != stepLoopEndChecksFailed ||
		!strings.HasPrefix(row.Reason, want) {
		t.Fatalf("end = %q reason %q, want checks_failed with a reason that opens %q", row.End, row.Reason, want)
	}
}
