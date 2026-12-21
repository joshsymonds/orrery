package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// taskSubject returns the subject of the park of task seq: T<seq>, the name the task has in the store's rows.
func taskSubject(seq int64) string {
	return "T" + strconv.FormatInt(seq, 10)
}

// plannerParked reports whether an epic parked with reason, of class, holds a planner park: one the planner answers.
func plannerParked(reason, class string) bool {
	return reason != "" && !ParkClass(class).HeldFromPlanner()
}

// parkChainOf returns the chain a planner park of class with subject joins: the chain of the epic's latest park row
// with that class and subject. A task park with no such row joins the chain of the task it replaces, followed back
// through the replacements of that task. It returns 0 when the park starts a chain.
func parkChainOf(
	ctx context.Context, queries *sqlcgen.Queries, epic string, class ParkClass, subject string,
) (int64, error) {
	latest, found, err := latestParkOf(ctx, queries, epic, class, subject)
	if err != nil {
		return 0, err
	}
	if found {
		return latest.Chain, nil
	}
	if class != ParkClassTask {
		return 0, nil
	}
	replaced, err := queries.ReplacedEpicTask(ctx, sqlcgen.ReplacedEpicTaskParams{Epic: epic, Subject: subject})
	if err != nil {
		return 0, fmt.Errorf("read the task that %s of epic %s replaces: %w", subject, epic, err)
	}
	if replaced == 0 {
		return 0, nil
	}
	return parkChainOf(ctx, queries, epic, class, taskSubject(replaced))
}

// latestParkOf returns the epic's latest park row of class with subject, and whether it has one.
func latestParkOf(
	ctx context.Context, queries *sqlcgen.Queries, epic string, class ParkClass, subject string,
) (sqlcgen.EpicPark, bool, error) {
	park, err := queries.GetLatestEpicParkOf(ctx, sqlcgen.GetLatestEpicParkOfParams{
		Epic: epic, Class: string(class), Subject: subject,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return sqlcgen.EpicPark{}, false, nil
	}
	if err != nil {
		return sqlcgen.EpicPark{}, false, fmt.Errorf("read the latest park of epic %s: %w", epic, err)
	}
	return park, true, nil
}

// latestEpicPark returns the epic's latest park row of an epic-level class, which is the planner park the epic holds
// when it holds one, and whether it has one. A task park's row is skipped: a task park is kept on its task, so it never
// stands for the epic's park.
func latestEpicPark(ctx context.Context, queries *sqlcgen.Queries, epic string) (sqlcgen.EpicPark, bool, error) {
	park, err := queries.GetLatestEpicPark(ctx, epic)
	if errors.Is(err, sql.ErrNoRows) {
		return sqlcgen.EpicPark{}, false, nil
	}
	if err != nil {
		return sqlcgen.EpicPark{}, false, fmt.Errorf("read the latest park of epic %s: %w", epic, err)
	}
	if ParkClass(park.Class) != ParkClassTask {
		return park, true, nil
	}
	earlier, err := queries.ListEpicParksBefore(ctx, sqlcgen.ListEpicParksBeforeParams{Epic: epic, Seq: park.Seq})
	if err != nil {
		return sqlcgen.EpicPark{}, false, fmt.Errorf("read the parks before park %d of epic %s: %w",
			park.Seq, epic, err)
	}
	for _, row := range earlier {
		if ParkClass(row.Class) != ParkClassTask {
			return row, true, nil
		}
	}
	return sqlcgen.EpicPark{}, false, nil
}

// chainActions returns the actions taken or refused on chain of epic, in turn then position order.
func chainActions(
	ctx context.Context, queries *sqlcgen.Queries, epic string, chain int64,
) ([]sqlcgen.PlannerAction, error) {
	actions, err := queries.ListEpicChainActions(ctx, sqlcgen.ListEpicChainActionsParams{Epic: epic, Chain: chain})
	if err != nil {
		return nil, fmt.Errorf("list actions of chain %d of epic %s: %w", chain, epic, err)
	}
	return actions, nil
}

// parkPlanner parks epic with park as the planner class of subject, in the caller's write, and stores the park as a row
// of epic_parks that records the epic's stored base and candidate. The park joins the chain parkChainOf gives it, or
// starts one. The planner answers every planner park, whatever its chain holds and however many parks came before it:
// the chain is the park's history, which the turn that answers it reads (Store.ParkHistory), and the caller wakes the
// planner.
func parkPlanner(
	ctx context.Context,
	queries *sqlcgen.Queries,
	epic string,
	class ParkClass,
	subject string,
	park string,
	at time.Time,
) error {
	if err := insertPlannerPark(ctx, queries, epic, class, subject, park, at); err != nil {
		return err
	}
	return setPark(ctx, queries, epic, park, class)
}

// insertPlannerPark stores park as a planner park row of epic of class with subject, in the caller's write, with the
// epic's stored base and candidate. The row joins the chain parkChainOf gives it, or starts one. It leaves the epic's
// park slot as it is: parkPlanner sets the slot, and a task park keeps its park on the task.
func insertPlannerPark(
	ctx context.Context,
	queries *sqlcgen.Queries,
	epic string,
	class ParkClass,
	subject string,
	park string,
	at time.Time,
) error {
	head, err := epicHead(ctx, queries, epic)
	if err != nil {
		return err
	}
	chain, err := parkChainOf(ctx, queries, epic, class, subject)
	if err != nil {
		return err
	}
	highest, err := queries.MaxEpicParkSeq(ctx, epic)
	if err != nil {
		return fmt.Errorf("read park count of epic %s: %w", epic, err)
	}
	seq := highest + 1
	if chain == 0 {
		chain = seq
	}
	if err = queries.InsertEpicPark(ctx, sqlcgen.InsertEpicParkParams{
		Epic: epic, Seq: seq, Class: string(class), Subject: subject, Chain: chain, Reason: park, Created: at.Unix(),
		State: parkStatePlanner, StoredBase: head.StoredBase, Candidate: head.Candidate,
	}); err != nil {
		return fmt.Errorf("insert park %d of epic %s: %w", seq, epic, err)
	}
	return nil
}

// actionPark returns the seq of the planner park action answers, or 0 when it answers none. An action that names a task
// answers the park that task holds, when it holds one, since a task park is kept on its task and not in the epic's
// park slot. Otherwise an action answers the planner park its epic holds when its control runs. Every action of a turn
// counts, though an earlier action of the turn may have ended the park, so an action with no park held answers the park
// an earlier action of its turn answered.
func actionPark(ctx context.Context, queries *sqlcgen.Queries, action PlannerAction, head sqlcgen.Epic) (int64, error) {
	if PreservesPark(action.Kind) {
		return 0, nil
	}
	if seq, holds, err := heldTaskPark(ctx, queries, action.Epic, action.Task); err != nil || holds {
		return seq, err
	}
	if plannerParked(head.Parked, head.ParkClass) {
		held, found, err := latestEpicPark(ctx, queries, action.Epic)
		if err != nil || !found {
			return 0, err
		}
		return held.Seq, nil
	}
	park, err := queries.MaxTurnActionPark(ctx, sqlcgen.MaxTurnActionParkParams{Epic: action.Epic, Turn: action.Turn})
	if err != nil {
		return 0, fmt.Errorf("read the park of turn %d of epic %s: %w", action.Turn, action.Epic, err)
	}
	return park, nil
}

// heldTaskPark returns the seq of the park task seq of epic holds, and whether it holds one. A seq of 0, a seq that
// names no task and a task that is not parked hold none.
func heldTaskPark(ctx context.Context, queries *sqlcgen.Queries, epic string, seq int64) (int64, bool, error) {
	park, found, err := heldTaskParkRow(ctx, queries, epic, seq)
	if err != nil || !found {
		return 0, false, err
	}
	return park.Seq, true, nil
}

// heldTaskParkRow returns the row of the park task seq of epic holds, whatever state the row is in, and whether the task
// holds one. It is heldPlannerPark's counterpart for a task park, which is kept on its task: a seq of 0, a seq that names
// no task and a task that is not parked hold none, and a task whose row is missing holds none either.
func heldTaskParkRow(
	ctx context.Context, queries *sqlcgen.Queries, epic string, seq int64,
) (sqlcgen.EpicPark, bool, error) {
	if seq == 0 {
		return sqlcgen.EpicPark{}, false, nil
	}
	task, err := queries.GetEpicTask(ctx, sqlcgen.GetEpicTaskParams{Epic: epic, Seq: seq})
	if errors.Is(err, sql.ErrNoRows) {
		return sqlcgen.EpicPark{}, false, nil
	}
	if err != nil {
		return sqlcgen.EpicPark{}, false, fmt.Errorf("read task %d of epic %s: %w", seq, epic, err)
	}
	if task.ParkClass == "" {
		return sqlcgen.EpicPark{}, false, nil
	}
	return latestParkOf(ctx, queries, epic, ParkClass(task.ParkClass), taskSubject(seq))
}

// heldPlannerPark returns the row of the planner park epic holds, whatever state the row is in, and whether epic holds
// one. head is the epic's head row.
func heldPlannerPark(
	ctx context.Context, queries *sqlcgen.Queries, epic string, head sqlcgen.Epic,
) (sqlcgen.EpicPark, bool, error) {
	if !plannerParked(head.Parked, head.ParkClass) {
		return sqlcgen.EpicPark{}, false, nil
	}
	held, found, err := latestEpicPark(ctx, queries, epic)
	if err != nil || !found {
		return sqlcgen.EpicPark{}, false, err
	}
	return held, true, nil
}

// PreservesPark reports actions that can accompany recovery but cannot
// themselves answer, claim or release a parked Change.
func PreservesPark(kind string) bool {
	return kind == ActionPlanReview || kind == ActionReviseDependencies
}
