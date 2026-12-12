package enginehost

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

// reachSignalStore is the DueStore of the timer tests: the store, whose ReachWaitDeadline sends on reached once it has
// returned, so a test that receives there knows the deadline is reached and written.
type reachSignalStore struct {
	*store.Store
	reached chan struct{}
}

// ReachWaitDeadline reaches the deadline through the store, then sends on reached, unless ctx ends first.
func (r reachSignalStore) ReachWaitDeadline(ctx context.Context, epic string, seq int64, at time.Time) error {
	err := r.Store.ReachWaitDeadline(ctx, epic, seq, at)
	select {
	case r.reached <- struct{}{}:
	case <-ctx.Done():
	}
	return err
}

// awaitReached receives the deadline the rig's pass reaches. It fails the test when Run returns first.
func awaitReached(t *testing.T, rig *dueDeadlineRig, reached <-chan struct{}) {
	t.Helper()
	select {
	case <-reached:
	case <-rig.done:
		t.Fatal("Run returned before the deadline the test waits for was reached")
	}
}

// waitDeadlineSetup creates duePassEpic and plans its wait at start, carries the wait out, and returns the standing wait.
func waitDeadlineSetup(t *testing.T, st *store.Store, start time.Time) store.Wait {
	t.Helper()
	createDuePassEpic(t, st)
	planWait(t, st, start, waitActionOf(waitCheckEvery))
	carryOut(t, st, pendingOf(t, st)[0], start)
	return standingWaitOf(t, st)
}

// stoppedWaitSetup creates duePassEpic with the release steps of releaseTestSteps, plans its wait at start, and stops its
// release, so the epic holds its wait while its release is stopped.
func stoppedWaitSetup(t *testing.T, st *store.Store, start time.Time) store.Wait {
	t.Helper()
	ctx := t.Context()
	if err := st.CreateEpic(ctx, store.ChangeRow{
		ID: duePassEpic, Repository: duePassRepo, Base: releaseTestBase, Title: "Synthetic due epic",
		Intent: "Synthetic intent.", Care: "serious", Phase: "accepted", Created: start, Changed: start,
		ReleaseSteps: releaseTestSteps(),
	}); err != nil {
		t.Fatalf("CreateEpic %s: %v", duePassEpic, err)
	}
	planWait(t, st, start, waitActionOf(waitCheckEvery))
	carryOut(t, st, pendingOf(t, st)[0], start)
	if err := st.EndEpic(ctx, duePassEpic, store.PhaseClean, "", nil, start); err != nil {
		t.Fatalf("EndEpic clean: %v", err)
	}
	if err := st.StartRelease(ctx, duePassEpic, start); err != nil {
		t.Fatalf("StartRelease: %v", err)
	}
	run := store.NodeRun{Path: "release", ID: "id-release", Node: "release", Kind: "release", Attempt: 1}
	if err := st.StartNodes(ctx, duePassEpic, []store.NodeRun{run}, nil, start); err != nil {
		t.Fatalf("StartNodes: %v", err)
	}
	passed := store.ReleaseRun{
		Part: store.ReleasePartStep, Position: 1, Attempt: 1, Step: "push tag", Evidence: "run-push",
		Passed: true, At: start,
	}
	failed := store.ReleaseRun{
		Part: store.ReleasePartStep, Position: 2, Attempt: 1, Step: "publish", Evidence: "run-publish",
		Reason: "publish rejected", At: start.Add(time.Minute),
	}
	for _, release := range []store.ReleaseRun{passed, failed} {
		if err := st.RecordRelease(ctx, duePassEpic, release); err != nil {
			t.Fatalf("RecordRelease %s %d: %v", release.Part, release.Position, err)
		}
	}
	if err := st.StopRelease(ctx, duePassEpic, "release", 1, "publish rejected", start.Add(time.Minute)); err != nil {
		t.Fatalf("StopRelease: %v", err)
	}
	return standingWaitOf(t, st)
}

// passAt runs a due pass over st with its clock at at.
func passAt(t *testing.T, st *store.Store, at time.Time) {
	t.Helper()
	newDuePass(st, &scriptedDueSteps{}, &at).Pass(t.Context())
}

// deadlineQuestions returns the wait-deadline questions of duePassEpic in seq order, as the store reads them.
func deadlineQuestions(t *testing.T, st *store.Store) []store.EpicQuestion {
	t.Helper()
	row, err := st.Epic(t.Context(), duePassEpic)
	if err != nil {
		t.Fatalf("Epic %s: %v", duePassEpic, err)
	}
	var out []store.EpicQuestion
	for _, question := range row.Questions {
		if question.Label == store.WaitDeadlineLabel {
			out = append(out, question)
		}
	}
	return out
}

// soleDeadlineQuestion returns the one wait-deadline question of duePassEpic, and fails the test unless there is exactly one.
func soleDeadlineQuestion(t *testing.T, st *store.Store) store.EpicQuestion {
	t.Helper()
	questions := deadlineQuestions(t, st)
	if len(questions) != 1 {
		t.Fatalf("wait-deadline questions = %+v, want exactly one", questions)
	}
	return questions[0]
}

// choiceDoes returns the does of the choice id question offers, and fails the test when it offers none.
func choiceDoes(t *testing.T, question store.EpicQuestion, id string) string {
	t.Helper()
	for _, choice := range question.Choices {
		if choice.ID == id {
			return choice.Does
		}
	}
	t.Fatalf("question %d offers choices %+v, want %s", question.Seq, question.Choices, id)
	return ""
}

// answerDeadline answers question seq of duePassEpic with choice and text as decision id, made by the owner at at.
func answerDeadline(t *testing.T, st *store.Store, seq int64, choice, id, text string, at time.Time) {
	t.Helper()
	if _, err := st.AnswerQuestion(
		t.Context(), duePassEpic, id, text, seq, choice, store.Maker{By: store.MakerOwner}, at,
	); err != nil {
		t.Fatalf("AnswerQuestion %s of question %d: %v", choice, seq, err)
	}
}

// claimedTriggerIDs claims the planner turn of duePassEpic at at, completes it with no action, and returns the ids of the
// triggers it claimed.
func claimedTriggerIDs(t *testing.T, st *store.Store, at time.Time) []string {
	t.Helper()
	turn, err := st.ClaimTurn(t.Context(), duePassEpic, at)
	if err != nil {
		t.Fatalf("ClaimTurn at %v: %v", at, err)
	}
	triggers, err := st.TurnTriggers(t.Context(), duePassEpic, turn.Seq)
	if err != nil {
		t.Fatalf("TurnTriggers of turn %d: %v", turn.Seq, err)
	}
	ids := make([]string, 0, len(triggers))
	for _, trigger := range triggers {
		ids = append(ids, trigger.ID)
	}
	if err = st.CompleteTurn(
		t.Context(),
		duePassEpic,
		turn.Seq,
		store.PlannerTurnResult{Outcome: "wait"},
		at,
	); err != nil {
		t.Fatalf("CompleteTurn of turn %d: %v", turn.Seq, err)
	}
	return ids
}

// requireOvertaken fails the test unless question seq of duePassEpic is overtaken.
func requireOvertaken(t *testing.T, st *store.Store, seq int64) {
	t.Helper()
	row, err := st.Epic(t.Context(), duePassEpic)
	if err != nil {
		t.Fatalf("Epic %s: %v", duePassEpic, err)
	}
	for _, question := range row.Questions {
		if question.Seq == seq {
			if question.State != store.QuestionOvertaken {
				t.Fatalf("question %d state = %q, want %q", seq, question.State, store.QuestionOvertaken)
			}
			return
		}
	}
	t.Fatalf("question %d of epic %s not found", seq, duePassEpic)
}

// TestWaitDeadlineAsks covers R10: at the deadline of a wait that has not finished, the owner is asked once, and each
// choice the question offers is carried out.
func TestWaitDeadlineAsks(t *testing.T) {
	t.Parallel()

	t.Run("one_question_one_notice", func(t *testing.T) {
		t.Parallel()
		st, _ := openStore(t)
		start := time.Unix(duePassStamp, 0)
		wait := waitDeadlineSetup(t, st, start)
		reached := make(chan struct{}, 8)
		rig := dueDeadlineStart(t, reachSignalStore{Store: st, reached: reached}, newDueDeadlineSteps(nil), start)
		timer := rig.awaitArmed(t)
		requireArmedFor(t, timer, waitCheckEvery)
		rig.clock.set(wait.Deadline)
		timer.fire <- time.Time{}
		awaitReached(t, rig, reached)
		rig.stop()
		rig.requireNoTimer(t)

		question := soleDeadlineQuestion(t, st)
		if question.State != store.QuestionOpen || question.Turn != 0 {
			t.Fatalf("question state %q turn %d, want open at turn 0", question.State, question.Turn)
		}
		if question.Escalated.IsZero() || question.EscalationMaker.By != store.MakerOrreryd || question.EscalationTold {
			t.Fatalf("question escalated %v by %q told %t, want escalated by orreryd and not yet told",
				question.Escalated, question.EscalationMaker.By, question.EscalationTold)
		}
		if !strings.Contains(question.Text, fmt.Sprintf("%q", waitCheckWords)) ||
			!strings.Contains(question.Text, "Conditions as last read") {
			t.Fatalf("question text %q, want the wait's words and its conditions", question.Text)
		}
		ids := choiceIDsOf(question)
		if want := []string{store.ChoiceWait, store.ChoiceRetry, store.ChoiceClose}; !slices.Equal(ids, want) {
			t.Fatalf("choices = %v, want %v", ids, want)
		}
		if question.OffersOther {
			t.Fatal("question offers other with no plan run and no planner park, want none")
		}
		entries, err := st.Attention(t.Context())
		if err != nil {
			t.Fatalf("Attention: %v", err)
		}
		var open []store.EpicQuestion
		for _, entry := range entries {
			if entry.Epic == duePassEpic {
				open = entry.Open
			}
		}
		if len(open) != 1 || open[0].Seq != question.Seq {
			t.Fatalf("open questions the steerer is sent = %+v, want the one deadline question", open)
		}
		if got := standingWaitOf(t, st); got.DeadlineQuestion != question.Seq || got.Checks != 0 {
			t.Fatalf("wait deadline question %d checks %d, want %d and no checks", got.DeadlineQuestion, got.Checks,
				question.Seq)
		}
	})

	t.Run("choice_wait_restarts_period", func(t *testing.T) {
		t.Parallel()
		st, _ := openStore(t)
		start := time.Unix(duePassStamp, 0)
		wait := waitDeadlineSetup(t, st, start)
		reached := make(chan struct{}, 8)
		rig := dueDeadlineStart(t, reachSignalStore{Store: st, reached: reached}, newDueDeadlineSteps(nil), start)
		timer := rig.awaitArmed(t)
		requireArmedFor(t, timer, waitCheckEvery)
		rig.clock.set(wait.Deadline)
		timer.fire <- time.Time{}
		awaitReached(t, rig, reached)
		question := soleDeadlineQuestion(t, st)

		answered := wait.Deadline.Add(time.Hour)
		answerDeadline(t, st, question.Seq, store.ChoiceWait, "answer-wait", "", answered)
		got := standingWaitOf(t, st)
		if !got.Start.Equal(answered) || !got.Deadline.Equal(answered.Add(waitCheckMax)) ||
			!got.NextCheck.Equal(answered.Add(waitCheckEvery)) || got.DeadlineQuestion != 0 {
			t.Fatalf("wait after wait: start %v deadline %v next check %v deadline question %d, want start %v, "+
				"deadline %v, next check %v and no deadline question", got.Start, got.Deadline, got.NextCheck,
				got.DeadlineQuestion, answered, answered.Add(waitCheckMax), answered.Add(waitCheckEvery))
		}
		rig.clock.set(answered)
		rig.pass.Wake()
		requireArmedFor(t, rig.awaitArmed(t), waitCheckEvery)
	})

	t.Run("choice_retry_resumes_release", func(t *testing.T) {
		t.Parallel()
		st, _ := openStore(t)
		start := time.Unix(duePassStamp, 0)
		wait := stoppedWaitSetup(t, st, start)
		passAt(t, st, wait.Deadline)
		question := soleDeadlineQuestion(t, st)
		if does := choiceDoes(t, question, store.ChoiceRetry); !strings.Contains(does, "resume the stopped release") {
			t.Fatalf("retry does %q, want it to resume the stopped release", does)
		}

		answered := wait.Deadline.Add(time.Hour)
		answerDeadline(t, st, question.Seq, store.ChoiceRetry, "answer-retry", "", answered)
		row, err := st.Epic(t.Context(), duePassEpic)
		if err != nil {
			t.Fatalf("Epic %s: %v", duePassEpic, err)
		}
		if row.Phase != store.PhaseReleasing {
			t.Fatalf("phase after retry = %q, want %q: the stopped release resumes", row.Phase, store.PhaseReleasing)
		}
		requireNoStandingWait(t, st)
	})

	t.Run("choice_retry_retries_park", func(t *testing.T) {
		t.Parallel()
		st, _ := openStore(t)
		start := time.Unix(duePassStamp, 0)
		wait := waitDeadlineSetup(t, st, start)
		if err := st.ParkEpic(
			t.Context(), duePassEpic, store.ParkClassNode, "synthetic park", start.Add(time.Minute),
		); err != nil {
			t.Fatalf("ParkEpic: %v", err)
		}
		passAt(t, st, wait.Deadline)
		question := soleDeadlineQuestion(t, st)
		if does := choiceDoes(t, question, store.ChoiceRetry); !strings.Contains(does, "end the park") {
			t.Fatalf("retry does %q, want it to end the park", does)
		}

		answerDeadline(t, st, question.Seq, store.ChoiceRetry, "answer-retry", "", wait.Deadline.Add(time.Hour))
		row, err := st.Epic(t.Context(), duePassEpic)
		if err != nil {
			t.Fatalf("Epic %s: %v", duePassEpic, err)
		}
		if row.Parked != "" {
			t.Fatalf("parked after retry = %q, want the park ended", row.Parked)
		}
		requireNoStandingWait(t, st)
	})

	t.Run("choice_retry_wakes_planner", func(t *testing.T) {
		t.Parallel()
		st, _ := openStore(t)
		start := time.Unix(duePassStamp, 0)
		wait := waitDeadlineSetup(t, st, start)
		passAt(t, st, wait.Deadline)
		question := soleDeadlineQuestion(t, st)
		if does := choiceDoes(t, question, store.ChoiceRetry); !strings.Contains(does, "wake the planner") {
			t.Fatalf("retry does %q, want it to wake the planner", does)
		}

		answered := wait.Deadline.Add(time.Hour)
		answerDeadline(t, st, question.Seq, store.ChoiceRetry, "answer-retry", "", answered)
		requireNoStandingWait(t, st)
		if ids := claimedTriggerIDs(t, st, answered); !slices.Contains(ids, "wait-retry:1") {
			t.Fatalf("triggers the planner claims = %v, want wait-retry:1", ids)
		}
	})

	t.Run("choice_close_abandons", func(t *testing.T) {
		t.Parallel()
		st, _ := openStore(t)
		start := time.Unix(duePassStamp, 0)
		wait := waitDeadlineSetup(t, st, start)
		passAt(t, st, wait.Deadline)
		question := soleDeadlineQuestion(t, st)

		answerDeadline(t, st, question.Seq, store.ChoiceClose, "answer-close", "", wait.Deadline.Add(time.Hour))
		row, err := st.Epic(t.Context(), duePassEpic)
		if err != nil {
			t.Fatalf("Epic %s: %v", duePassEpic, err)
		}
		if row.Phase != store.PhaseClosedAbandoned || row.ClosedBy != store.CloserOwner {
			t.Fatalf("phase %q closed by %q, want %q closed by the owner", row.Phase, row.ClosedBy,
				store.PhaseClosedAbandoned)
		}
		requireNoStandingWait(t, st)
	})

	t.Run("other_ends_wait_and_wakes", func(t *testing.T) {
		t.Parallel()
		st, _ := openStore(t)
		start := time.Unix(duePassStamp, 0)
		wait := waitDeadlineSetup(t, st, start)
		if err := st.ParkEpic(
			t.Context(), duePassEpic, store.ParkClassNode, "synthetic park", start.Add(time.Minute),
		); err != nil {
			t.Fatalf("ParkEpic: %v", err)
		}
		passAt(t, st, wait.Deadline)
		question := soleDeadlineQuestion(t, st)
		if !question.OffersOther {
			t.Fatal("question offers no other with a planner park held, want other")
		}

		answered := wait.Deadline.Add(time.Hour)
		answerDeadline(t, st, question.Seq, store.ChoiceOther, "answer-other", "the owner's words", answered)
		requireNoStandingWait(t, st)
		if ids := claimedTriggerIDs(t, st, answered); !slices.Contains(ids, "answer:answer-other") {
			t.Fatalf("triggers the planner claims = %v, want answer:answer-other", ids)
		}
	})

	t.Run("ending_write_overtakes", func(t *testing.T) {
		t.Parallel()
		t.Run("planner_close", func(t *testing.T) {
			t.Parallel()
			st, _ := openStore(t)
			start := time.Unix(duePassStamp, 0)
			wait := waitDeadlineSetup(t, st, start)
			passAt(t, st, wait.Deadline)
			question := soleDeadlineQuestion(t, st)

			acting := wait.Deadline.Add(time.Minute)
			if err := st.KickEpic(
				t.Context(),
				duePassEpic,
				"close it",
				store.Maker{By: store.MakerOwner},
				acting,
			); err != nil {
				t.Fatalf("KickEpic: %v", err)
			}
			closing := store.EpicActionInput{
				Kind:   store.ActionCloseEpic,
				Close:  "abandoned",
				Reason: "the work is dropped",
			}
			actions := planWait(t, st, acting, closing)
			carryOut(t, st, actions[0], acting.Add(time.Minute))
			requireOvertaken(t, st, question.Seq)
			requireNoStandingWait(t, st)
		})
		t.Run("retry_epic", func(t *testing.T) {
			t.Parallel()
			st, _ := openStore(t)
			start := time.Unix(duePassStamp, 0)
			wait := waitDeadlineSetup(t, st, start)
			passAt(t, st, wait.Deadline)
			question := soleDeadlineQuestion(t, st)

			acting := wait.Deadline.Add(time.Minute)
			if err := st.RetryEpic(t.Context(), duePassEpic, store.Maker{By: store.MakerOwner}, acting); err != nil {
				t.Fatalf("RetryEpic: %v", err)
			}
			requireOvertaken(t, st, question.Seq)
			requireNoStandingWait(t, st)
			if ids := claimedTriggerIDs(t, st, acting); !slices.Contains(ids, "wait-retry:1") {
				t.Fatalf("triggers the planner claims = %v, want wait-retry:1", ids)
			}
		})
	})

	t.Run("no_second_question_after_restart", func(t *testing.T) {
		t.Parallel()
		path := filepath.Join(t.TempDir(), "orrery.db")
		storetest.Seed(t, path)
		first, err := store.Open(t.Context(), path, storetest.NoSync())
		if err != nil {
			t.Fatalf("store.Open: %v", err)
		}
		start := time.Unix(duePassStamp, 0)
		wait := waitDeadlineSetup(t, first, start)
		passAt(t, first, wait.Deadline)
		question := soleDeadlineQuestion(t, first)
		if err = first.Close(); err != nil {
			t.Fatalf("close the store: %v", err)
		}

		second, err := store.Open(t.Context(), path, storetest.NoSync())
		if err != nil {
			t.Fatalf("reopen the store: %v", err)
		}
		t.Cleanup(func() {
			if err := second.Close(); err != nil {
				t.Errorf("store Close: %v", err)
			}
		})
		passAt(t, second, wait.Deadline.Add(time.Hour))
		passAt(t, second, wait.Deadline.Add(2*time.Hour))
		if got := deadlineQuestions(t, second); len(got) != 1 || got[0].Seq != question.Seq {
			t.Fatalf("wait-deadline questions after the restart = %+v, want only question %d", got, question.Seq)
		}
		if got := standingWaitOf(t, second); got.DeadlineQuestion != question.Seq || got.Checks != 0 {
			t.Fatalf("wait after the restart: deadline question %d checks %d, want question %d and no checks",
				got.DeadlineQuestion, got.Checks, question.Seq)
		}
	})

	t.Run("reached_wait_reads_nothing", func(t *testing.T) {
		t.Parallel()
		st, _ := openStore(t)
		start := time.Unix(duePassStamp, 0)
		watched := duePassEpic + "-watched"
		if err := st.CreateEpic(t.Context(), store.ChangeRow{
			ID: watched, Repository: duePassRepo, Title: "Synthetic watched epic", Intent: "Synthetic intent.",
			Care: "serious", Phase: "accepted", Created: start, Changed: start,
		}); err != nil {
			t.Fatalf("CreateEpic %s: %v", watched, err)
		}
		createDuePassEpic(t, st)
		planWait(t, st, start, store.EpicActionInput{
			Kind: store.ActionWait, Reason: "the owner's call waits",
			Wait: store.WaitSpec{
				For:   "the watched epic is released",
				Until: []store.WaitCondition{{Epic: watched}},
				Check: waitCheckEvery, Max: waitCheckMax,
			},
		})
		carryOut(t, st, pendingOf(t, st)[0], start)
		wait := standingWaitOf(t, st)
		passAt(t, st, wait.Deadline)
		soleDeadlineQuestion(t, st)

		if err := st.EndEpic(
			t.Context(), watched, "released", "synthetic release", nil, wait.Deadline.Add(time.Minute),
		); err != nil {
			t.Fatalf("EndEpic released: %v", err)
		}
		if err := st.WakeWait(
			t.Context(), duePassEpic, wait.Seq, 0, "released", true, wait.Deadline.Add(2*time.Minute),
		); err != nil {
			t.Fatalf("WakeWait: %v", err)
		}
		if _, err := st.ClaimTurn(t.Context(), duePassEpic, wait.Deadline.Add(2*time.Minute)); err == nil {
			t.Fatal("a sight after the deadline question woke the planner, want the wait's conditions left unread")
		}
		if got := standingWaitOf(t, st); got.Wakes != 0 {
			t.Fatalf("wakes after the deadline question = %d, want none", got.Wakes)
		}
	})

	t.Run("deadline_passed_while_stopped", func(t *testing.T) {
		t.Parallel()
		path := filepath.Join(t.TempDir(), "orrery.db")
		storetest.Seed(t, path)
		first, err := store.Open(t.Context(), path, storetest.NoSync())
		if err != nil {
			t.Fatalf("store.Open: %v", err)
		}
		start := time.Unix(duePassStamp, 0)
		wait := waitDeadlineSetup(t, first, start)
		if err = first.Close(); err != nil {
			t.Fatalf("close the store: %v", err)
		}

		second, err := store.Open(t.Context(), path, storetest.NoSync())
		if err != nil {
			t.Fatalf("reopen the store: %v", err)
		}
		t.Cleanup(func() {
			if err := second.Close(); err != nil {
				t.Errorf("store Close: %v", err)
			}
		})
		reached := make(chan struct{}, 8)
		rig := dueDeadlineStart(
			t,
			reachSignalStore{Store: second, reached: reached},
			newDueDeadlineSteps(nil),
			wait.Deadline.Add(time.Hour),
		)
		awaitReached(t, rig, reached)
		rig.stop()
		rig.requireNoTimer(t)
		soleDeadlineQuestion(t, second)
	})

	t.Run("ended_before_deadline_asks_nothing", func(t *testing.T) {
		t.Parallel()
		st, _ := openStore(t)
		start := time.Unix(duePassStamp, 0)
		wait := waitDeadlineSetup(t, st, start)
		acting := start.Add(time.Hour)
		if err := st.KickEpic(
			t.Context(),
			duePassEpic,
			"close it",
			store.Maker{By: store.MakerOwner},
			acting,
		); err != nil {
			t.Fatalf("KickEpic: %v", err)
		}
		closing := store.EpicActionInput{Kind: store.ActionCloseEpic, Close: "abandoned", Reason: "the work is dropped"}
		actions := planWait(t, st, acting, closing)
		carryOut(t, st, actions[0], acting.Add(time.Minute))
		requireNoStandingWait(t, st)

		passAt(t, st, wait.Deadline)
		if got := deadlineQuestions(t, st); len(got) != 0 {
			t.Fatalf("wait-deadline questions after the planner ended the wait = %+v, want none", got)
		}
	})

	t.Run("final_phase_ends_wait_without_question", func(t *testing.T) {
		t.Parallel()
		st, _ := openStore(t)
		start := time.Unix(duePassStamp, 0)
		wait := waitDeadlineSetup(t, st, start)
		if err := st.EndEpic(
			t.Context(), duePassEpic, "released", "synthetic release", nil, wait.Deadline.Add(-time.Minute),
		); err != nil {
			t.Fatalf("EndEpic released: %v", err)
		}
		passAt(t, st, wait.Deadline)
		requireNoStandingWait(t, st)
		if got := deadlineQuestions(t, st); len(got) != 0 {
			t.Fatalf("wait-deadline questions of a released epic = %+v, want none", got)
		}
	})
}

// choiceIDsOf returns the ids of the choices question offers, in the order it declares them.
func choiceIDsOf(question store.EpicQuestion) []string {
	ids := make([]string, 0, len(question.Choices))
	for _, choice := range question.Choices {
		ids = append(ids, choice.ID)
	}
	return ids
}
