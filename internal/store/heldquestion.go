package store

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// The advice a held question gives: what each of its choices does. A held question recommends neither.
const (
	heldStartDoes = "Start the epic now from origin's default branch as it is then"
	heldCloseDoes = "Close the epic abandoned"
)

// AskHeldEpic opens a question with text as its text, as the next question at turn 0 of the held epic named epic. The
// question is labeled HeldLabel, offers ChoiceStart and ChoiceClose, and recommends neither. A held question of the
// epic still open is overtaken in the same write, before the new question opens, with the why
// `held question Q<n> replaces it`, where n is the new question's seq: an epic has at most one open held question,
// and it says what the predecessors are now. The caller decides when the epic is asked; each call opens a question.
// It returns an error that matches ErrNoEpic when no epic has the id, and ErrNotHeld when the epic is not held.
func (s *Store) AskHeldEpic(ctx context.Context, epic, text string, at time.Time) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		if err := requireHeld(ctx, queries, epic); err != nil {
			return err
		}
		highest, err := queries.MaxEpicQuestionSeq(ctx, epic)
		if err != nil {
			return fmt.Errorf("read question count of epic %s: %w", epic, err)
		}
		replaces := overtaking{why: fmt.Sprintf("held question Q%d replaces it", highest+1), takes: isHeldQuestion}
		if overtakeErr := overtakeOpenQuestions(ctx, queries, epic, replaces, at); overtakeErr != nil {
			return overtakeErr
		}
		return insertHeldQuestion(ctx, queries, epic, highest+1, text)
	})
}

// OvertakeHeldQuestion closes the open held question of the held epic named epic as overtaken, with why as its why, in
// one write. An epic with no open held question writes nothing. It returns an error that matches ErrNoEpic when no
// epic has the id, and ErrNotHeld when the epic is not held.
func (s *Store) OvertakeHeldQuestion(ctx context.Context, epic, why string, at time.Time) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		if err := requireHeld(ctx, queries, epic); err != nil {
			return err
		}
		return overtakeOpenQuestions(ctx, queries, epic, overtaking{why: why, takes: isHeldQuestion}, at)
	})
}

// requireHeld returns an error that matches ErrNoEpic when no epic has the id epic, and ErrNotHeld when the epic is not
// held, read with queries.
func requireHeld(ctx context.Context, queries *sqlcgen.Queries, epic string) error {
	head, err := epicHead(ctx, queries, epic)
	if err != nil {
		return err
	}
	if head.Phase != PhaseHeld {
		return fmt.Errorf("epic %s: %w", epic, ErrNotHeld)
	}
	return nil
}

// isHeldQuestionLabel reports whether question carries the label of a held question.
func isHeldQuestionLabel(question sqlcgen.EpicQuestion) bool {
	return question.Label == HeldLabel
}

// insertHeldQuestion opens the held question of epic with text in the caller's write, as question seq of epic at turn
// 0. It offers ChoiceStart and ChoiceClose, each with what it does, and recommends nothing.
func insertHeldQuestion(ctx context.Context, queries *sqlcgen.Queries, epic string, seq int64, text string) error {
	choices, err := json.Marshal([]EpicChoice{
		{ID: ChoiceStart, Does: heldStartDoes},
		{ID: ChoiceClose, Does: heldCloseDoes},
	})
	if err != nil {
		return fmt.Errorf("choices of held question of epic %s: %w", epic, err)
	}
	if err = queries.InsertEpicQuestion(withEpicEvent(ctx), sqlcgen.InsertEpicQuestionParams{
		Epic: epic, Seq: seq, Turn: 0, Text: text, Label: HeldLabel, Choices: string(choices),
	}); err != nil {
		return fmt.Errorf("insert held question of epic %s: %w", epic, err)
	}
	return nil
}

// isHeldQuestion reports whether question is the held question at turn 0, the question AskHeldEpic opens. An answer to
// it carries out its choice.
func isHeldQuestion(question sqlcgen.EpicQuestion) bool {
	return isHeldQuestionLabel(question) && question.Turn == 0
}

// answerHeldQuestion carries out choice, answered to question in the caller's write, when question is a held question.
// close closes epic as abandoned, as answerGapsQuestion's close does. start carries nothing more here: the held pass
// starts the epic on its next pass. Any other question, and any other choice, changes nothing here.
func answerHeldQuestion(
	ctx context.Context, queries *sqlcgen.Queries, epic, choice string, question sqlcgen.EpicQuestion, at time.Time,
) error {
	if !isHeldQuestion(question) || choice != ChoiceClose {
		return nil
	}
	_, err := closeEpicIn(ctx, queries, epic, kindAbandoned, "", CloserOwner, at)
	return err
}
