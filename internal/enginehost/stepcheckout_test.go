package enginehost

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/store"
)

// stepCheckoutRepo returns a scratch repository whose one commit ignores *.log, so a test can write a file git ignores.
func stepCheckoutRepo(t *testing.T) string {
	t.Helper()
	repo := stepGitTestRepo(t)
	stepGitTestWrite(t, repo, ".gitignore", "*.log\n")
	stepGitTestRun(t, repo, "add", ".gitignore")
	stepGitTestRun(t, repo, "commit", "-q", "-m", "ignore logs")
	return repo
}

// stepCheckoutStart starts the read-only step start under f and returns its id and its worktree.
func stepCheckoutStart(t *testing.T, f *stepStartFixture, start StepStart) (string, string) {
	t.Helper()
	id, err := f.steps.Start(t.Context(), start)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	return id, filepath.Join(f.worktrees, id)
}

// stepCheckoutReturn hands the step id under f a return with value, waits until the step ends, and returns its stored row.
func stepCheckoutReturn(t *testing.T, f *stepStartFixture, id string, value json.RawMessage) store.StepRow {
	t.Helper()
	stepsRunOf(t, f.steps, id).Return(session.TurnEnded{StructuredOutput: value})
	stepStartAwait(t, engineOf(f.steps), "step "+id+" to end", func() bool {
		row, err := f.steps.Status(t.Context(), id)
		return err == nil && row.End != ""
	})
	row, err := f.steps.Status(t.Context(), id)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	return row
}

// stepCheckoutSessions is the stepStartSessions a checkout test drives. Its Continue records each prompt and stores
// the loop state the prompt carries, as Manager.Continue stores it with the prompt, so a return whose checkout moved is
// sent back and the test reads what was sent.
type stepCheckoutSessions struct {
	*stepStartSessions

	sendMu    sync.Mutex
	continued []string
}

// Continue stores prompt's loop state and then records its text, so a test that sees the text reads the stored loop.
func (f *stepCheckoutSessions) Continue(ctx context.Context, id string, prompt StepPrompt) error {
	if err := storePromptLoop(ctx, f.writer, id, prompt); err != nil {
		return err
	}
	f.sendMu.Lock()
	defer f.sendMu.Unlock()
	f.continued = append(f.continued, prompt.Text)
	return nil
}

// continuedTexts returns a copy of the texts Continue was called with.
func (f *stepCheckoutSessions) continuedTexts() []string {
	f.sendMu.Lock()
	defer f.sendMu.Unlock()
	return append([]string(nil), f.continued...)
}

// newStepCheckoutFixture returns a start fixture whose steps are continued through a stepCheckoutSessions, and those
// sessions.
func newStepCheckoutFixture(t *testing.T) (*stepStartFixture, *stepCheckoutSessions) {
	t.Helper()
	f := newStepStartFixture(t)
	sessions := &stepCheckoutSessions{stepStartSessions: f.sessions}
	f.steps.sessions = sessions
	return f, sessions
}

// stepCheckoutSentBack hands the step id under f a return with value, waits until sessions has been sent sent prompts
// in all, and returns the last of them with the step's stored row.
func stepCheckoutSentBack(
	t *testing.T, f *stepStartFixture, sessions *stepCheckoutSessions, id string, value json.RawMessage, sent int,
) (string, store.StepRow) {
	t.Helper()
	run := stepsRunOf(t, f.steps, id)
	run.Return(session.TurnEnded{StructuredOutput: value})
	stepStartAwait(t, engineOf(f.steps), fmt.Sprintf("step %s to be sent back %d times", id, sent), func() bool {
		return len(sessions.continuedTexts()) == sent
	})
	row, err := f.steps.Status(t.Context(), id)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	texts := sessions.continuedTexts()
	return texts[len(texts)-1], row
}

// stepCheckoutRestore is the text a send-back of a moved checkout gives to restore it, for a checkout started at head.
func stepCheckoutRestore(head string) string {
	return "Restore the checkout to commit " + head + ", with no changed, staged or untracked file that git does not " +
		"ignore, and base your next return on the code as it is at that commit. " +
		"A later return whose checkout check fails as this one or an earlier one sent back did ends the step."
}

// stepCheckoutRepeated is the reason a step ends with when round repeats the moved checkout of the round before it,
// whose checkout check's detail is detail.
func stepCheckoutRepeated(round int, detail string) string {
	return fmt.Sprintf("round %d repeated round %d: the checkout check failed with the same line, so the checkout was "+
		"not restored; checkout: %s", round, round-1, detail)
}

// stepCheckoutCheckIn returns the check named checkout among checks, and whether there is one.
func stepCheckoutCheckIn(checks []store.StepCheck) (store.StepCheck, bool) {
	for _, c := range checks {
		if c.Name == "checkout" {
			return c, true
		}
	}
	return store.StepCheck{}, false
}

// TestStepCheckoutStartStoresBeforeState reads back the checkout state a read-only start stores: the HEAD it started at
// and a fingerprint of the checkout.
func TestStepCheckoutStartStoresBeforeState(t *testing.T) {
	t.Parallel()
	f := newStepStartFixture(t)
	repo := stepCheckoutRepo(t)
	head := stepGitTestRun(t, repo, "rev-parse", "HEAD")
	id, _ := stepCheckoutStart(t, f, stepStartReadOnly(repo, ""))
	row, err := f.steps.Status(t.Context(), id)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if row.CheckoutHead != head {
		t.Errorf("CheckoutHead = %q, want the start HEAD %q", row.CheckoutHead, head)
	}
	if row.CheckoutHash == "" {
		t.Error("CheckoutHash is empty, want the fingerprint of the checkout")
	}
}

// TestStepCheckoutMovedReturnIsSentBackThenEndsWhenStillMoved starts a read-only step, moves its checkout, and returns.
// The return stores a failed checkout check whose detail names the move, and is sent back with that detail and the
// commit to restore the checkout to, with no judge call. A next return that finds the checkout moved as it was ends the
// step checks_failed, with a reason that says the checkout was not restored.
func TestStepCheckoutMovedReturnIsSentBackThenEndsWhenStillMoved(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		// move changes the checkout at wt, which the step's checkout is.
		move func(t *testing.T, wt string)
		// detail are the substrings the checkout check's detail must hold.
		detail []string
	}{
		{
			name: "tracked change",
			move: func(t *testing.T, wt string) {
				t.Helper()
				stepGitTestWrite(t, wt, "README", "changed\n")
			},
			detail: []string{"changed paths: README"},
		},
		{
			name: "untracked file",
			move: func(t *testing.T, wt string) {
				t.Helper()
				stepGitTestWrite(t, wt, "notes.txt", "notes\n")
			},
			detail: []string{"changed paths: notes.txt"},
		},
		{
			name: "commit",
			move: func(t *testing.T, wt string) {
				t.Helper()
				stepGitTestWrite(t, wt, "committed.txt", "committed\n")
				stepGitTestRun(t, wt, "add", "committed.txt")
				stepGitTestRun(t, wt, "commit", "-q", "-m", "agent commit")
			},
			detail: []string{"changed paths: committed.txt"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f, sessions := newStepCheckoutFixture(t)
			repo := stepCheckoutRepo(t)
			head := stepGitTestRun(t, repo, "rev-parse", "HEAD")
			id, wt := stepCheckoutStart(t, f, stepStartReadOnly(repo, ""))
			tc.move(t, wt)

			text, row := stepCheckoutSentBack(t, f, sessions, id, json.RawMessage(`{"status":"done"}`), 1)
			if row.End != "" || len(row.LoopFailures) != 1 {
				t.Fatalf("end = %q rounds sent back %+v, want the step open with the round's key stored", row.End,
					row.LoopFailures)
			}
			if len(row.Verdicts) != 0 {
				t.Errorf("stored %d verdicts, want no judge call", len(row.Verdicts))
			}
			check, ok := stepCheckoutCheckIn(row.Checks)
			if !ok {
				t.Fatalf("checks = %+v, want a checkout check", row.Checks)
			}
			if check.OK {
				t.Errorf("checkout check passed, want it failed: %+v", check)
			}
			for _, want := range tc.detail {
				if !strings.Contains(check.Detail, want) {
					t.Errorf("checkout detail = %q, want it to contain %q", check.Detail, want)
				}
			}
			if tc.name == "commit" && !strings.Contains(check.Detail, "HEAD moved from "+head+" to ") {
				t.Errorf("checkout detail = %q, want HEAD's move from %s named", check.Detail, head)
			}
			if !strings.Contains(text, "\n- checkout: "+check.Detail+"\n") ||
				!strings.HasSuffix(text, stepCheckoutRestore(head)) {
				t.Errorf("send-back = %q, want the checkout's detail and the restore to %s", text, head)
			}

			row = stepCheckoutReturn(t, f, id, json.RawMessage(`{"status":"done"}`))
			if want := stepCheckoutRepeated(2, check.Detail); row.End != stepLoopEndChecksFailed || row.Reason != want {
				t.Fatalf("end = %q reason %q, want %q with %q", row.End, row.Reason, stepLoopEndChecksFailed, want)
			}
			if got := len(sessions.continuedTexts()); got != 1 {
				t.Errorf("sent back %d times, want once", got)
			}
			if len(row.Verdicts) != 0 {
				t.Errorf("stored %d verdicts, want no judge call", len(row.Verdicts))
			}
		})
	}
}

// TestStepCheckoutRestoredReturnEndsDone moves a read-only step's checkout, returns, restores the checkout once it is
// sent back, and returns again. The second return finds the checkout as the step started it, stores no checkout check
// for its round, and ends the step done.
func TestStepCheckoutRestoredReturnEndsDone(t *testing.T) {
	t.Parallel()
	f, sessions := newStepCheckoutFixture(t)
	repo := stepCheckoutRepo(t)
	id, wt := stepCheckoutStart(t, f, stepStartReadOnly(repo, ""))
	stepGitTestWrite(t, wt, "README", "changed\n")

	stepCheckoutSentBack(t, f, sessions, id, json.RawMessage(`{"status":"done"}`), 1)
	stepGitTestRun(t, wt, "checkout", "--", "README")
	row := stepCheckoutReturn(t, f, id, json.RawMessage(`{"status":"done"}`))

	if row.End != stepDefaultDone {
		t.Fatalf("end = %q reason %q, want %q", row.End, row.Reason, stepDefaultDone)
	}
	if round2 := stepLoopRoundChecks(row.Checks, 2); len(round2) != 1 || round2[0].Name != stepLoopSchemaName ||
		!round2[0].OK {
		t.Errorf("round 2 checks = %+v, want only the passing schema check", round2)
	}
}

// TestStepCheckoutMovedOtherwiseIsSentBackAgain moves a read-only step's checkout, returns, moves it further once it is
// sent back, and returns twice more. The second round's checkout moved otherwise than the first's, so it is sent back
// again; the third finds it moved as the second did, and ends the step.
func TestStepCheckoutMovedOtherwiseIsSentBackAgain(t *testing.T) {
	t.Parallel()
	f, sessions := newStepCheckoutFixture(t)
	repo := stepCheckoutRepo(t)
	id, wt := stepCheckoutStart(t, f, stepStartReadOnly(repo, ""))
	stepGitTestWrite(t, wt, "notes.txt", "notes\n")

	stepCheckoutSentBack(t, f, sessions, id, json.RawMessage(`{"status":"done"}`), 1)
	stepGitTestWrite(t, wt, "README", "changed\n")
	stepCheckoutSentBack(t, f, sessions, id, json.RawMessage(`{"status":"done"}`), 2)
	row := stepCheckoutReturn(t, f, id, json.RawMessage(`{"status":"done"}`))

	if want := stepCheckoutRepeated(3, "changed paths: README, notes.txt"); row.End != stepLoopEndChecksFailed ||
		row.Reason != want {
		t.Fatalf("end = %q reason %q, want %q with %q", row.End, row.Reason, stepLoopEndChecksFailed, want)
	}
}

// TestStepCheckoutUnmovedOrIgnoredReturnKeepsItsChecks starts a read-only step and returns after nothing written, or
// after only a git-ignored file. The return ends as it does without a checkout check: the stored checks are the schema
// check alone.
func TestStepCheckoutUnmovedOrIgnoredReturnKeepsItsChecks(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		write func(t *testing.T, wt string)
	}{
		{name: "nothing written", write: func(*testing.T, string) {}},
		{
			name: "ignored file",
			write: func(t *testing.T, wt string) {
				t.Helper()
				stepGitTestWrite(t, wt, "debug.log", "ignored\n")
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newStepStartFixture(t)
			repo := stepCheckoutRepo(t)
			id, wt := stepCheckoutStart(t, f, stepStartReadOnly(repo, ""))
			tc.write(t, wt)

			row := stepCheckoutReturn(t, f, id, json.RawMessage(`{"status":"done"}`))
			if row.End != stepDefaultDone {
				t.Errorf("end = %q, want %q", row.End, stepDefaultDone)
			}
			if len(row.Checks) != 1 || row.Checks[0].Name != stepLoopSchemaName || !row.Checks[0].OK {
				t.Errorf("checks = %+v, want only the passing schema check", row.Checks)
			}
		})
	}
}

// TestStepCheckoutNamesAtMostTwentyPaths moves a checkout by more paths than the detail names, and checks the detail
// names the first twenty in order and a count of the rest.
func TestStepCheckoutNamesAtMostTwentyPaths(t *testing.T) {
	t.Parallel()
	f, sessions := newStepCheckoutFixture(t)
	repo := stepCheckoutRepo(t)
	id, wt := stepCheckoutStart(t, f, stepStartReadOnly(repo, ""))
	names := make([]string, 0, 25)
	for i := range 25 {
		name := fmt.Sprintf("untracked-%02d.txt", i)
		names = append(names, name)
		stepGitTestWrite(t, wt, name, "x\n")
	}
	_, row := stepCheckoutSentBack(t, f, sessions, id, json.RawMessage(`{"status":"done"}`), 1)
	check, ok := stepCheckoutCheckIn(row.Checks)
	if !ok {
		t.Fatalf("checks = %+v, want a checkout check", row.Checks)
	}
	want := "changed paths: " + strings.Join(names[:20], ", ") + " and 5 more"
	if check.Detail != want {
		t.Errorf("checkout detail = %q, want %q", check.Detail, want)
	}
}

// TestStepCheckoutAgentGateMovedReturnIsSentBackWithNoVerdict checks an agent gate step the same as an ordinary
// read-only step: a holding return after its checkout moved is sent back, not read as a verdict, and the next return
// that finds the checkout moved as it was ends checks_failed with no verdict.
func TestStepCheckoutAgentGateMovedReturnIsSentBackWithNoVerdict(t *testing.T) {
	t.Parallel()
	f, sessions := newStepCheckoutFixture(t)
	repo := stepCheckoutRepo(t)
	gate := stepAgentGate("reviewer")
	id, wt := stepCheckoutStart(t, f, StepStart{Prompt: "review", Workspace: repo, ReadOnly: true, AgentGate: &gate})
	stepGitTestWrite(t, wt, "notes.txt", "notes\n")

	holds := verdictTestJSON(t, "done", verdictTestHolds(), nil)
	if _, sent := stepCheckoutSentBack(t, f, sessions, id, holds, 1); sent.End != "" {
		t.Fatalf("end = %q after the first moved return, want the step sent back and open", sent.End)
	}
	row := stepCheckoutReturn(t, f, id, holds)
	if want := stepCheckoutRepeated(2, "changed paths: notes.txt"); row.End != stepLoopEndChecksFailed ||
		row.Reason != want {
		t.Fatalf("end = %q reason %q, want %q with %q", row.End, row.Reason, stepLoopEndChecksFailed, want)
	}
	if len(row.Verdicts) != 0 {
		t.Errorf("stored %d verdicts, want no judge call", len(row.Verdicts))
	}
	check, ok := stepCheckoutCheckIn(row.Checks)
	if !ok || check.OK || !strings.Contains(check.Detail, "changed paths: notes.txt") {
		t.Errorf("checks = %+v, want a failed checkout check naming notes.txt", row.Checks)
	}
}

// TestStepCheckoutAgentGateUnmovedReturnKeepsItsChecks checks an agent gate step whose checkout did not move ends as it
// does today: done on a holding verdict, with no checkout check stored.
func TestStepCheckoutAgentGateUnmovedReturnKeepsItsChecks(t *testing.T) {
	t.Parallel()
	f := newStepStartFixture(t)
	repo := stepCheckoutRepo(t)
	gate := stepAgentGate("reviewer")
	id, _ := stepCheckoutStart(t, f, StepStart{Prompt: "review", Workspace: repo, ReadOnly: true, AgentGate: &gate})

	row := stepCheckoutReturn(t, f, id, verdictTestJSON(t, "done", verdictTestHolds(), nil))
	if row.End != stepDefaultDone {
		t.Errorf("end = %q, want %q", row.End, stepDefaultDone)
	}
	if check, ok := stepCheckoutCheckIn(row.Checks); ok {
		t.Errorf("stored checkout check %+v for a checkout that did not move", check)
	}
}

// TestStepCheckoutGitErrorAtReturnFailsClosed removes a read-only step's worktree git link before its return. The
// checkout cannot be read, so the check fails closed and the return is sent back; the next return cannot read it
// either, and ends the step checks_failed.
func TestStepCheckoutGitErrorAtReturnFailsClosed(t *testing.T) {
	t.Parallel()
	f, sessions := newStepCheckoutFixture(t)
	repo := stepCheckoutRepo(t)
	id, wt := stepCheckoutStart(t, f, stepStartReadOnly(repo, ""))
	if err := os.Remove(filepath.Join(wt, ".git")); err != nil {
		t.Fatalf("remove worktree git link: %v", err)
	}

	_, sent := stepCheckoutSentBack(t, f, sessions, id, json.RawMessage(`{"status":"done"}`), 1)
	check, ok := stepCheckoutCheckIn(sent.Checks)
	if !ok || check.OK || !strings.HasPrefix(check.Detail, "read the checkout:") {
		t.Fatalf("checks = %+v, want a failed checkout check that says the checkout could not be read", sent.Checks)
	}
	row := stepCheckoutReturn(t, f, id, json.RawMessage(`{"status":"done"}`))
	if want := stepCheckoutRepeated(2, check.Detail); row.End != stepLoopEndChecksFailed || row.Reason != want {
		t.Fatalf("end = %q reason %q, want %q with %q", row.End, row.Reason, stepLoopEndChecksFailed, want)
	}
}

// TestStepCheckoutRunWithoutBeforeStateIsNotCompared runs a read-only step that stores no before state, as a row started
// before this release has none. Its checkout moved, and its return still ends done: the step has nothing to compare with.
func TestStepCheckoutRunWithoutBeforeStateIsNotCompared(t *testing.T) {
	t.Parallel()
	f := newStepLoopFixture(t, nil)
	repo := stepCheckoutRepo(t)
	f.run.dir = repo
	stepGitTestWrite(t, repo, "notes.txt", "notes\n")
	_, done := f.start(t)
	f.run.Return(session.TurnEnded{StructuredOutput: json.RawMessage(`{"status":"DONE"}`)})
	waitRunEnd(t, done)
	row := f.row(t)
	if row.End != stepLoopEndDone {
		t.Errorf("end = %q, want %q", row.End, stepLoopEndDone)
	}
	if check, ok := stepCheckoutCheckIn(row.Checks); ok {
		t.Errorf("stored checkout check %+v for a row with no before state", check)
	}
}

// stepCheckoutResumed returns a loop fixture whose read-only step started at commit abc123 and is re-adopted from a row
// whose stored returns are rounds of checks, the last of which failed its checkout check, and whose rounds sent back are
// sent.
func stepCheckoutResumed(
	t *testing.T, checks []store.StepCheck, round int, sent []store.StepLoopFailure,
) *stepLoopFixture {
	t.Helper()
	f := newStepLoopFixture(t, nil)
	f.run.checkout = stepCheckout{head: "abc123", hash: "example-hash"}
	const value = `{"status":"DONE"}`
	f.run.restore = &stepRestore{
		Row:   store.StepRow{ID: stepLoopID, Result: value, LoopRound: round, LoopFailures: sent, Checks: checks},
		Turn:  store.StepTurnEnd{Output: value, Returned: true},
		Found: true,
	}
	return f
}

// TestStepLoopResumedCheckoutFailureIsSentBack resumes a re-adopted step whose stored return failed its checkout check
// and whose row stores no repeat key. The failure is sent back with the commit to restore the checkout to, as a live
// return's is, and the round's key is stored with the send.
func TestStepLoopResumedCheckoutFailureIsSentBack(t *testing.T) {
	t.Parallel()
	checks := []store.StepCheck{
		{Round: 1, Name: stepLoopSchemaName, OK: true},
		{Round: 1, Name: "checkout", Detail: "changed paths: notes.txt"},
	}
	f := stepCheckoutResumed(t, checks, 1, nil)
	f.start(t)
	f.loopSettled(t)

	got := f.sessions.continuedTexts()
	if len(got) != 1 || !strings.Contains(got[0], "\n- checkout: changed paths: notes.txt\n") ||
		!strings.HasSuffix(got[0], stepCheckoutRestore("abc123")) {
		t.Fatalf("continued with %q, want the failed checkout sent back with the restore to abc123", got)
	}
	key, lines, _ := f.run.repeatKey(t.Context(), checks)
	if want := []store.StepLoopFailure{{Round: 1, Key: key, Lines: lines}}; f.row(t).End != "" ||
		!reflect.DeepEqual(f.row(t).LoopFailures, want) {
		t.Errorf("end = %q rounds sent back %+v, want the step open with %+v", f.row(t).End, f.row(t).LoopFailures,
			want)
	}
}

// TestStepLoopResumedCheckoutStillMovedEndsChecksFailed resumes a re-adopted step whose row stores the repeat key of
// round 1, sent back for its moved checkout, and whose stored round 2 found the checkout moved as it was. The step ends
// checks_failed with nothing sent back, and the reason says the checkout was not restored.
func TestStepLoopResumedCheckoutStillMovedEndsChecksFailed(t *testing.T) {
	t.Parallel()
	moved := func(round int) []store.StepCheck {
		return []store.StepCheck{
			{Round: round, Name: stepLoopSchemaName, OK: true},
			{Round: round, Name: "checkout", Detail: "changed paths: notes.txt"},
		}
	}
	key, _, _ := repeatKeyRun(nil).repeatKey(t.Context(), moved(1))
	f := stepCheckoutResumed(t, append(moved(1), moved(2)...), 2, []store.StepLoopFailure{{Round: 1, Key: key}})
	_, done := f.start(t)
	waitRunEnd(t, done)

	if got := f.sessions.continuedTexts(); len(got) != 0 {
		t.Errorf("continued with %q, want no send-back for a checkout still moved as it was", got)
	}
	row := f.row(t)
	if want := stepCheckoutRepeated(2, "changed paths: notes.txt"); row.End != stepLoopEndChecksFailed ||
		row.Reason != want {
		t.Errorf("end = %q reason %q, want %q with %q", row.End, row.Reason, stepLoopEndChecksFailed, want)
	}
}
