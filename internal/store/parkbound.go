package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// The states of a planner park row: a park the planner answers, and a park the planner handed to the owner with hand_over.
const (
	parkStatePlanner = "planner"
	parkStateOwner   = "owner"
)

// taskSubject returns the subject of the park of task seq: T<seq>, the name the task has in the store's rows.
func taskSubject(seq int64) string {
	return "T" + strconv.FormatInt(seq, 10)
}

// plannerParked reports whether an epic parked with reason, of class, holds a planner park: one the planner answers.
func plannerParked(reason, class string) bool {
	return reason != "" && !ParkClass(class).OpensQuestion()
}

// parkChainOf returns the chain a planner park of class with subject joins: the chain of the epic's latest park row with
// that class and subject. A task park with no such row joins the chain of the task it replaces, followed back through the
// replacements of that task. It returns 0 when the park starts a chain.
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

// latestEpicPark returns the epic's latest park row, which is the planner park the epic holds when it holds one, and
// whether it has one.
func latestEpicPark(ctx context.Context, queries *sqlcgen.Queries, epic string) (sqlcgen.EpicPark, bool, error) {
	park, err := queries.GetLatestEpicPark(ctx, epic)
	if errors.Is(err, sql.ErrNoRows) {
		return sqlcgen.EpicPark{}, false, nil
	}
	if err != nil {
		return sqlcgen.EpicPark{}, false, fmt.Errorf("read the latest park of epic %s: %w", epic, err)
	}
	return park, true, nil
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
// of epic_parks in state planner, which records the epic's stored base and candidate. The park joins the chain
// parkChainOf gives it, or starts one, and the planner answers it. parkPlanner parks epic as class; its caller adds the
// park's trigger.
func parkPlanner(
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
	return setPark(ctx, queries, epic, park, class)
}

// handOver carries out a hand_over action in the caller's write: the planner hands the planner park its epic holds to the
// owner. The park's row is stored owner, and epic is parked as handed_over with a park question whose text handOverText
// gives, so the owner answers it and no planner turn is woken. The question names the run of a node park, so its retry
// reruns that run as a question park of a run does (insertParkQuestionRun). An epic that holds no planner park is a
// RefusalError, and writes nothing.
func handOver(ctx context.Context, queries *sqlcgen.Queries, action PlannerAction, at time.Time) error {
	head, err := epicHead(ctx, queries, action.Epic)
	if err != nil {
		return err
	}
	held, found, err := heldPlannerPark(ctx, queries, action.Epic, head)
	if err != nil {
		return err
	}
	if !found {
		return RefusalError(fmt.Sprintf("epic %s holds no planner park to hand over", action.Epic))
	}
	if err = queries.SetEpicParkState(ctx, sqlcgen.SetEpicParkStateParams{
		State: parkStateOwner, Epic: action.Epic, Seq: held.Seq,
	}); err != nil {
		return fmt.Errorf("hand park %d of epic %s to the owner: %w", held.Seq, action.Epic, err)
	}
	chain, err := readParkChain(ctx, queries, action.Epic, held)
	if err != nil {
		return err
	}
	text := handOverText(held.Reason, chain)
	question, err := openPark(ctx, queries, action.Epic, held.Reason, ParkClassHandedOver,
		parkQuestion(text, head.Phase == phaseMetAtBase))
	if err != nil {
		return err
	}
	if held.Class == string(ParkClassNode) && held.Subject != "" {
		if linkErr := insertParkQuestionRun(ctx, queries, action.Epic, question, held.Subject); linkErr != nil {
			return linkErr
		}
	}
	return insertQuestionTell(ctx, queries, action.Epic, text, question, at)
}

// handOverText returns the text of the question a hand_over sends to the owner: park, then each earlier park of the chain
// as its reason, then each action on the chain with its outcome, which holds the planner's reason, then what changed since
// the chain's previous park. Each list is written under its label only when it has items.
func handOverText(park string, chain ParkChain) string {
	var text strings.Builder
	text.WriteString(park)
	writeListLines(&text, "Earlier parks on this chain:", chain.Earlier)
	writeListLines(&text, "Planner actions on this chain:", chain.Actions)
	writeListLines(&text, "Changed since the chain's previous park:", chain.Changes)
	return text.String()
}

// writeListLines writes label, then each of items as a `- item` line, to text, when items is not empty.
func writeListLines(text *strings.Builder, label string, items []string) {
	if len(items) == 0 {
		return
	}
	text.WriteString("\n" + label)
	for _, item := range items {
		text.WriteString("\n- " + item)
	}
}

// actionLines returns one line per stored action, naming it as actionSummary does, with the planner's reason and its
// outcome: taken, or refused with the refusal.
func actionLines(actions []sqlcgen.PlannerAction) ([]string, error) {
	lines := make([]string, 0, len(actions))
	for _, row := range actions {
		action, err := plannerActionOf(row)
		if err != nil {
			return nil, err
		}
		outcome := actionTaken
		if row.State == actionRefused {
			outcome = "refused: " + row.Refusal
		}
		lines = append(lines, fmt.Sprintf("%s: %s (%s)", actionSummary(action), action.Reason, outcome))
	}
	return lines, nil
}

// actionPark returns the seq of the planner park action answers, or 0 when it answers none. An action answers the planner
// park its epic holds when its control runs. Every action of a turn counts, though an earlier action of the turn may have
// ended the park, so an action with no planner park held answers the park an earlier action of its turn answered.
func actionPark(ctx context.Context, queries *sqlcgen.Queries, action PlannerAction, head sqlcgen.Epic) (int64, error) {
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
