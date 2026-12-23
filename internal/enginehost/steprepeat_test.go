package enginehost

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/engine/session"
)

// stepLoopRepeatRounds is how many returns that fail alike end a step checks_failed: the first is sent back, and the
// second repeats it.
const stepLoopRepeatRounds = 2

// repeatKeyRun returns a read-only step run with no loop running.
func repeatKeyRun() *stepRun {
	return &stepRun{stepRunConfig: stepRunConfig{id: stepLoopID, logger: slog.New(slog.DiscardHandler)}}
}

// TestStepLoopNewCommitWithTheSameFailureIsSentBack returns a writing step's commit that changes a path it does not own,
// then a new commit that still does, then that commit amended with only its message changed. The owned check fails with the same line
// each round, but the second round changed a file, so it is sent back; the third's amend is a new commit with the same
// tree, no change, so it ends the step checks_failed.
func TestStepLoopNewCommitWithTheSameFailureIsSentBack(t *testing.T) {
	t.Parallel()
	dir, start := stepDoneRepo(t)
	first := stepGitTestCommit(t, dir, map[string]string{"other/outside.txt": "stray\n"})
	f := newStepDoneFixture(t, stepDoneWriting(dir, start))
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
