package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// ChoiceWait is the choice a wait-deadline question offers to keep the wait standing for another period of its max, from
// the answer's time, with its checks resumed.
const ChoiceWait = "wait"

// The advice a wait-deadline question gives: what its choices do. Retry's advice depends on the epic (waitDeadlineRetryDoes),
// and other, which the question offers when the store's rule for a park question gives it, does what its answer says.
const (
	waitDeadlineWaitDoes     = "wait another %s from your answer, and resume its checks"
	waitDeadlineCloseDoes    = "close the epic as abandoned"
	waitDeadlineRetryStopped = "resume the stopped release, as orrery change release does"
	waitDeadlineRetryParked  = "end the park and start a turn on the waiting triggers, as orrery change retry does"
	waitDeadlineRetryNone    = "wake the planner to look at the epic and its wait again"
)

// ReachWaitDeadline reaches the deadline of the standing wait seq of epic at at, in one write. The wait's checks stop, and
// one question labeled WaitDeadlineLabel opens at turn 0. Its text names the wait's words, its conditions as last read and
// how long it waited, and it is escalated by orrery, so the owner is asked it and the steerer is sent its question event.
// It offers other by the store's rule for a park question (kindPark), and it offers wait, retry and close, each of which
// answerWaitDeadline carries out. The wait keeps seq as its deadline question, so it is not reached again.
//
// A wait that is not standing, that is not seq, that has its deadline question already, or whose deadline is after at,
// is left as it is and nothing is written. A wait of an epic in a final phase ends with no question, since no planner
// turn runs for such an epic and no answer could carry out a choice. A wait of a verifying epic asks no question either:
// its release waits on the running system, which has no deadline, so the wait starts a new period of its max at at
// (restartWait), and its checks go on.
func (s *Store) ReachWaitDeadline(ctx context.Context, epic string, seq int64, at time.Time) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		wait, found, err := standingWaitIn(ctx, queries, epic)
		if err != nil || !found || wait.Seq != seq || wait.DeadlineQuestion != 0 || at.Unix() < wait.Deadline.Unix() {
			return err
		}
		head, err := epicHead(ctx, queries, epic)
		if err != nil {
			return err
		}
		if FinalPhase(head.Phase) {
			return endStandingWait(ctx, queries, epic, "epic is "+head.Phase, at)
		}
		if head.Phase == PhaseVerifying {
			return restartWait(ctx, queries, epic, wait, at)
		}
		question, err := insertWaitDeadlineQuestion(ctx, queries, epic, wait, head, at)
		if err != nil {
			return err
		}
		if err = queries.SetEpicWaitDeadlineQuestion(ctx, sqlcgen.SetEpicWaitDeadlineQuestionParams{
			Question: question, Epic: epic, Seq: seq,
		}); err != nil {
			return fmt.Errorf("record deadline question of wait %d of epic %s: %w", seq, epic, err)
		}
		return nil
	})
}

// insertWaitDeadlineQuestion opens the question of wait's deadline for epic, whose head is head, in the caller's write, as
// the next question seq of epic at turn 0, and escalates it by orrery in the same write. It returns the question's seq.
func insertWaitDeadlineQuestion(
	ctx context.Context, queries *sqlcgen.Queries, epic string, wait Wait, head sqlcgen.Epic, at time.Time,
) (int64, error) {
	offers, err := offersOther(ctx, queries, epic, kindPark)
	if err != nil {
		return 0, err
	}
	highest, err := queries.MaxEpicQuestionSeq(ctx, epic)
	if err != nil {
		return 0, fmt.Errorf("read question count of epic %s: %w", epic, err)
	}
	seq := highest + 1
	choices, err := json.Marshal(waitDeadlineChoices(wait, head))
	if err != nil {
		return 0, fmt.Errorf("choices of wait-deadline question %d of epic %s: %w", seq, epic, err)
	}
	if err = queries.InsertEpicQuestion(withEpicEvent(ctx), sqlcgen.InsertEpicQuestionParams{
		Epic: epic, Seq: seq, Turn: 0, Text: waitDeadlineText(wait, at), Label: WaitDeadlineLabel,
		Choices: string(choices), OffersOther: boolInt(offers),
	}); err != nil {
		return 0, fmt.Errorf("insert wait-deadline question %d of epic %s: %w", seq, epic, err)
	}
	escalated, err := queries.EscalateEpicQuestion(ctx, sqlcgen.EscalateEpicQuestionParams{
		Escalated: at.Unix(), EscalationReason: waitDeadlineReason(wait), EscalationMaker: MakerOrreryd,
		Epic: epic, Seq: seq,
	})
	if err != nil {
		return 0, fmt.Errorf("escalate wait-deadline question %d of epic %s: %w", seq, epic, err)
	}
	if escalated == 0 {
		return 0, fmt.Errorf("escalate wait-deadline question %d of epic %s: question is not open", seq, epic)
	}
	return seq, nil
}

// waitDeadlineText is the text of the question of wait's deadline at at: what the wait was for, how long it waited, and
// each condition with the reading it last showed.
func waitDeadlineText(wait Wait, at time.Time) string {
	text := fmt.Sprintf("Waiting for %q reached its deadline after %s, and no planner action has ended it.",
		wait.For, at.Sub(wait.Start).Round(time.Second))
	if conditions := conditionsAsRead(wait.Until, wait.Seen); conditions != "" {
		text += " " + conditions
	}
	return text
}

// waitDeadlineReason is the reason the escalation of wait's deadline question gives.
func waitDeadlineReason(wait Wait) string {
	return fmt.Sprintf("the wait for %q reached its deadline with no planner action ending it", wait.For)
}

// waitDeadlineChoices returns the choices of wait's deadline question, for an epic whose head is head: wait, retry and
// close. Retry's does names what it does for this epic (waitDeadlineRetryDoes).
func waitDeadlineChoices(wait Wait, head sqlcgen.Epic) []EpicChoice {
	return []EpicChoice{
		{ID: ChoiceWait, Does: fmt.Sprintf(waitDeadlineWaitDoes, wait.Max)},
		{ID: ChoiceRetry, Does: waitDeadlineRetryDoes(head)},
		{ID: ChoiceClose, Does: waitDeadlineCloseDoes},
	}
}

// waitDeadlineRetryDoes returns what retry does for an epic whose head is head: it resumes a stopped release, ends a park,
// or else wakes the planner, as retryDeadlineWait carries it out.
func waitDeadlineRetryDoes(head sqlcgen.Epic) string {
	switch {
	case head.Phase == PhaseStopped:
		return waitDeadlineRetryStopped
	case head.Parked != "":
		return waitDeadlineRetryParked
	}
	return waitDeadlineRetryNone
}

// isWaitDeadlineQuestion reports whether question is the question of a wait's deadline at turn 0, the question
// ReachWaitDeadline opens. An answer to it is carried out by answerWaitDeadline.
func isWaitDeadlineQuestion(question sqlcgen.EpicQuestion) bool {
	return question.Label == WaitDeadlineLabel && question.Turn == 0
}

// answerAddsTrigger reports whether an answer of choice to question adds the pending trigger answer:<id> that wakes the
// planner. An answer that holds a wait adds none, since the wait's first check wakes the planner. An answer to a
// wait-deadline question adds one only when it is other, since wait, retry and close wake the planner, if at all, by what
// they carry out.
func answerAddsTrigger(question sqlcgen.EpicQuestion, choice string, waits bool) bool {
	if waits {
		return false
	}
	return !isWaitDeadlineQuestion(question) || choice == ChoiceOther
}

// answerWaitDeadline carries out choice, which maker answered to question with the decision id, in the caller's write, when
// question is a wait-deadline question; any other question changes nothing here. wait starts a new period of the wait's max
// from the answer's time, and resumes its checks (restartWait). retry ends the wait and carries out what its does names
// (retryAtDeadline). close closes epic as abandoned, as CloseEpic does. other ends the wait, and the answer's pending trigger,
// added by the caller, wakes the planner with its words. A question whose wait is no longer standing is a RefusalError, since
// an ending write overtakes such a question, so one still open has its wait standing.
func answerWaitDeadline(
	ctx context.Context,
	queries *sqlcgen.Queries,
	epic, id string,
	question sqlcgen.EpicQuestion,
	choice string,
	maker Maker,
	at time.Time,
) error {
	if !isWaitDeadlineQuestion(question) {
		return nil
	}
	wait, found, err := standingWaitIn(ctx, queries, epic)
	if err != nil {
		return err
	}
	if !found || wait.DeadlineQuestion != question.Seq {
		return RefusalError(fmt.Sprintf("question %d of epic %s asks about a wait that has ended", question.Seq, epic))
	}
	switch choice {
	case ChoiceWait:
		return restartWait(ctx, queries, epic, wait, at)
	case ChoiceRetry:
		return retryAtDeadline(ctx, queries, epic, wait, maker, at)
	case ChoiceClose:
		_, err = closeEpicIn(ctx, queries, epic, kindAbandoned, "", CloserOwner, at)
		return err
	case ChoiceOther:
		return endStandingWait(ctx, queries, epic, id, at)
	}
	return fmt.Errorf("question %d of epic %s: no wait-deadline choice %s", question.Seq, epic, choice)
}

// restartWait starts a new period of the max of wait at at, in the caller's write. The wait's start becomes at, its next
// check at plus its check and its deadline at plus its max, and its deadline question is cleared, so the new deadline is
// reached when it comes.
func restartWait(ctx context.Context, queries *sqlcgen.Queries, epic string, wait Wait, at time.Time) error {
	if err := queries.RestartEpicWait(ctx, sqlcgen.RestartEpicWaitParams{
		Start:     at.Unix(),
		NextCheck: at.Unix() + wholeSeconds(wait.Check),
		Deadline:  at.Unix() + wholeSeconds(wait.Max),
		Epic:      epic,
		Seq:       wait.Seq,
	}); err != nil {
		return fmt.Errorf("restart wait %d of epic %s: %w", wait.Seq, epic, err)
	}
	return nil
}

// retryAtDeadline carries out a retry answered to the deadline question of wait, in the caller's write. The wait ends in
// the same write, as a retry ends a standing wait, and then retryDeadlineWait carries out what the retry does. When that
// refuses, the refusal changes nothing, and the write adds the pending trigger wait-retry:<seq>, which wakes the planner
// and says the retry ended the wait and changed nothing, as retryWaitingEpic does.
func retryAtDeadline(
	ctx context.Context,
	queries *sqlcgen.Queries,
	epic string,
	wait Wait,
	maker Maker,
	at time.Time,
) error {
	if err := endStandingWait(ctx, queries, epic, "retry by "+maker.Phrase(), at); err != nil {
		return err
	}
	head, err := epicHead(ctx, queries, epic)
	if err != nil {
		return err
	}
	err = retryDeadlineWait(ctx, queries, head, at)
	var refusal RefusalError
	if !errors.As(err, &refusal) {
		return err
	}
	cause := fmt.Sprintf(
		"Retry by %s ended the wait for %q, and changed nothing: %s.",
		maker.Phrase(),
		wait.For,
		refusal,
	)
	return insertTrigger(ctx, queries, epic, fmt.Sprintf("wait-retry:%d", wait.Seq), cause, at)
}

// retryDeadlineWait carries out a retry of an epic whose head is head, in the caller's write. A stopped epic's release
// resumes as ReleaseEpic resumes it (resumeStoppedRelease). A parked epic's park ends as RetryEpic ends it (retryEpicIn).
// Any other epic has nothing to retry, which is a RefusalError.
func retryDeadlineWait(ctx context.Context, queries *sqlcgen.Queries, head sqlcgen.Epic, at time.Time) error {
	switch {
	case head.Phase == PhaseStopped:
		return resumeStoppedRelease(ctx, queries, head, at)
	case head.Parked != "":
		return retryEpicIn(ctx, queries, head.ID, at)
	}
	return RefusalError(fmt.Sprintf("epic %s is neither stopped nor parked", head.ID))
}

// overtakeDeadlineQuestion overtakes the deadline question of wait of epic in the caller's write, when that question is
// still open, since the write ends the wait it asks about, by endedBy. The owner is told of it, unless the epic's close
// already told it, as overtakeQuestion does for any question.
func overtakeDeadlineQuestion(
	ctx context.Context, queries *sqlcgen.Queries, epic string, wait Wait, endedBy string, at time.Time,
) error {
	question, err := queries.GetEpicQuestion(ctx, sqlcgen.GetEpicQuestionParams{Epic: epic, Seq: wait.DeadlineQuestion})
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read deadline question %d of epic %s: %w", wait.DeadlineQuestion, epic, err)
	}
	if question.State != QuestionOpen {
		return nil
	}
	how := overtaking{why: fmt.Sprintf("the wait for %q ended by %s before its answer", wait.For, endedBy)}
	return overtakeQuestion(ctx, queries, epic, question, how, at)
}
