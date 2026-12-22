package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

func readProgressInputs(ctx context.Context, tx *sql.Tx, row *ChangeRow) error {
	q := sqlcgen.New(tx)
	head, err := q.GetEpic(ctx, row.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNoEpic
	}
	if err != nil {
		return fmt.Errorf("read progress header: %w", err)
	}
	*row = epicHeadOf(head)
	var seq, ended int64
	err = tx.QueryRowContext(ctx, `SELECT seq,ended FROM epic_turns WHERE epic=$1 AND state='succeeded'
		ORDER BY seq DESC LIMIT 1`, row.ID).Scan(&seq, &ended)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("read progress decision: %w", err)
	}
	if ended != 0 {
		row.Turns = []EpicTurn{{Seq: seq, State: "succeeded", Ended: time.Unix(ended, 0)}}
	}
	questions, err := q.ListEpicQuestions(ctx, row.ID)
	if err != nil {
		return fmt.Errorf("read progress questions: %w", err)
	}
	row.Questions, err = convertInOrder(questions, questionOf)
	if err != nil {
		return fmt.Errorf("decode progress questions: %w", err)
	}
	row.OpenQuestions = countOpenQuestions(row.Questions)
	if err = readProgressTasks(ctx, q, row); err != nil {
		return err
	}
	return readLedgerLinks(ctx, tx, row)
}

func readProgressTasks(ctx context.Context, q *sqlcgen.Queries, row *ChangeRow) error {
	tasks, err := q.ListEpicTasks(ctx, row.ID)
	if err != nil {
		return fmt.Errorf("read progress tasks: %w", err)
	}
	if len(tasks) == 0 {
		return nil
	}
	versions, err := q.ListEpicTaskVersions(ctx, row.ID)
	if err != nil {
		return fmt.Errorf("read progress versions: %w", err)
	}
	current, err := taskVersionsOf(versions)
	if err != nil {
		return fmt.Errorf("decode progress versions: %w", err)
	}
	rungs, err := q.ListEpicTaskRungs(ctx, row.ID)
	if err != nil {
		return fmt.Errorf("read progress attempts: %w", err)
	}
	byTask := taskRungsOf(rungs)
	for _, stored := range tasks {
		task, decodeErr := taskDefinition(stored, nil, nil, nil, nil, nil, nil, current[stored.Seq])
		if decodeErr != nil {
			return decodeErr
		}
		task.Rungs = byTask[task.Seq]
		if task.Status == taskDone && !task.OrdinaryCaptures() {
			if opErr := loadProofRuns(ctx, q, &task); opErr != nil {
				return opErr
			}
		}
		row.Tasks = append(row.Tasks, task)
	}
	return nil
}
