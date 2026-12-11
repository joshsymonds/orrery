package store

import (
	"context"
	"fmt"
	"time"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// RehomeParkQuestions hands on the parks that open park questions of a class the planner or the steerer now answers,
// in one write, and returns how many questions it closed. Each open, unanswered, unescalated park question of an epic
// whose park class is branch, ref_move or orchestrator is closed as overtaken (rehomed). A branch or ref_move park
// becomes the planner's: it gains the planner park row that joins its chain and the pending park trigger, with the park
// reason as its cause, as a fresh planner park does. An orchestrator park gains the one steerer tell an orchestrator
// park adds. Every other question and class is left as it is, so a second call closes nothing and changes nothing.
func (s *Store) RehomeParkQuestions(ctx context.Context, at time.Time) (int, error) {
	var closed int
	err := s.write(ctx, func(queries *sqlcgen.Queries) error {
		n, err := rehomeParkQuestions(ctx, queries, at)
		closed = n
		return err
	})
	if err != nil {
		return 0, err
	}
	return closed, nil
}

// rehomeParkQuestions closes and hands on each park question rehomeParkQuestion acts on, in the caller's write, and
// returns how many it closed. Each epic's park class is read from its row, which the questions' handling leaves as is.
func rehomeParkQuestions(ctx context.Context, queries *sqlcgen.Queries, at time.Time) (int, error) {
	rows, err := queries.ListEpics(ctx)
	if err != nil {
		return 0, fmt.Errorf("list epics: %w", err)
	}
	closed := 0
	for _, row := range rows {
		how, ok := rehomed(ParkClass(row.Epic.ParkClass))
		if !ok {
			continue
		}
		open, listErr := queries.ListOpenEpicParkQuestions(ctx, row.Epic.ID)
		if listErr != nil {
			return closed, fmt.Errorf("read open park questions of epic %s: %w", row.Epic.ID, listErr)
		}
		for _, question := range open {
			if question.Escalated != 0 {
				continue
			}
			if handErr := rehomeParkQuestion(ctx, queries, row.Epic, question, how, at); handErr != nil {
				return closed, handErr
			}
			closed++
		}
	}
	return closed, nil
}

// rehomeParkQuestion closes question, an open park question of epic, as overtaken with how's why, and hands the epic's
// park on in the caller's write. An orchestrator park's steerer is told of it with the one tell an orchestrator park
// adds (orchestratorTell). A planner park, a branch or ref_move one, joins its chain as a planner park row with the
// park reason as its cause, and gains the pending trigger that wakes the planner with that cause, as parkPlanner adds
// them.
func rehomeParkQuestion(
	ctx context.Context,
	queries *sqlcgen.Queries,
	epic sqlcgen.Epic,
	question sqlcgen.EpicQuestion,
	how overtaking,
	at time.Time,
) error {
	if err := overtakeQuestion(ctx, queries, epic.ID, question, how, at); err != nil {
		return err
	}
	class := ParkClass(epic.ParkClass)
	if class == ParkClassOrchestrator {
		return insertTellTo(ctx, queries, epic.ID, orchestratorTell(epic.ID, epic.Parked), TellSteerer, at)
	}
	if err := insertPlannerPark(ctx, queries, epic.ID, class, "", epic.Parked, at); err != nil {
		return err
	}
	_, err := insertParkTrigger(ctx, queries, epic.ID, epic.Parked, at)
	return err
}
