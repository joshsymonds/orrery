package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// CallerKindStepEnd is the kind of the caller event of a step's end, as its <orrery-event> block names it.
const CallerKindStepEnd = "step_end"

// stepEventPrefix heads the id of a step's end event: the prefix and the step id. ListPendingCallerSteps lists the
// steps whose end has no mark under this id.
const stepEventPrefix = "step:"

// CallerSession is the sessions row of a caller: its id, kind, server, pane and state.
type CallerSession struct {
	ID     string
	Kind   string
	Server string
	Pane   string
	State  string
}

// MarkCallerEvent records that the event was delivered to the session, at at. A repeat of the mark is a no-op, and it
// keeps the time of the first. It records no mark while the session's newest engine_prompt carrying the event as its
// prompt id is an event prompt whose newest state is canceled or discarded: that prompt never reached Claude, so the
// event stays owed. An event no engine_prompt of the session carries is marked as before.
func (s *Store) MarkCallerEvent(ctx context.Context, event, session string, at time.Time) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		if err := queries.InsertCallerEvent(ctx, sqlcgen.InsertCallerEventParams{
			Event: event, Session: session, At: at.Unix(),
		}); err != nil {
			return fmt.Errorf("mark event %s delivered to session %s: %w", event, session, err)
		}
		return nil
	})
}

// CallerEventMarked reports whether MarkCallerEvent has recorded the event as delivered to the session.
func (s *Store) CallerEventMarked(ctx context.Context, event, session string) (bool, error) {
	count, err := sqlcgen.New(s.read).CountCallerEvent(
		ctx, sqlcgen.CountCallerEventParams{Event: event, Session: session},
	)
	if err != nil {
		return false, fmt.Errorf("read event %s delivered to session %s: %w", event, session, err)
	}
	return count > 0, nil
}

// PendingEvent is a caller event still owed to a session, as PendingCallerEvents lists it. ID is the id the event is
// marked under once it is delivered, and Kind is the kind its block names. Step is the id of the step that ended, Agent
// its agent, End and Status how it ended, Brief the lines of its step_end block's body joined by newlines, as
// StepEndParts gives them, its last line the More line, and Facts the step's facts, as StepFactsOf gives them.
type PendingEvent struct {
	ID     string
	Kind   string
	Step   string
	Agent  string
	End    string
	Status string
	Brief  string
	Facts  StepFacts
}

// PendingCallerEvents returns the caller events still owed to session, read in one read transaction. A step end is
// owed when the step has ended, session called it, and no mark holds its id under session. They come oldest end first
// and then by id.
//
// It returns an error matching ErrUnavailable when the store file is missing or the database is busy.
func (r *Reader) PendingCallerEvents(ctx context.Context, session string) ([]PendingEvent, error) {
	db, closeDB, err := r.database(ctx)
	if err != nil {
		return nil, err
	}
	r.reach(readOpened)
	events, err := pendingInDB(ctx, db, session, r.reach)
	if closeErr := closeDB(); closeErr != nil {
		err = errors.Join(err, fmt.Errorf("close store reader: %w", closeErr))
	}
	if err != nil {
		if unavailable(err) {
			return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
		}
		return nil, err
	}
	return events, nil
}

// pendingInDB runs pendingInTx in one read transaction on db.
func pendingInDB(ctx context.Context, db *sql.DB, session string, reach func(readPoint)) ([]PendingEvent, error) {
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, fmt.Errorf("begin store read: %w", err)
	}
	reach(readBegun)
	events, err := pendingInTx(ctx, tx, session)
	if err != nil {
		return nil, errors.Join(err, tx.Rollback())
	}
	if err = tx.Commit(); err != nil {
		return nil, fmt.Errorf("end store read: %w", err)
	}
	return events, nil
}

// pendingInTx returns the caller events owed to session, as PendingCallerEvents orders them.
func pendingInTx(ctx context.Context, tx *sql.Tx, session string) ([]PendingEvent, error) {
	rows, err := sqlcgen.New(tx).ListPendingCallerSteps(ctx, session)
	if err != nil {
		return nil, fmt.Errorf("list pending caller steps: %w", err)
	}
	events := make([]PendingEvent, 0, len(rows))
	for _, row := range rows {
		step, stepErr := toStepRow(row)
		if stepErr != nil {
			return nil, stepErr
		}
		_, lines := StepEndParts(step)
		events = append(events, PendingEvent{
			ID: stepEventPrefix + step.ID, Kind: CallerKindStepEnd, Step: step.ID, Agent: step.Agent,
			End: step.End, Status: step.Status, Brief: strings.Join(lines, "\n"), Facts: StepFactsOf(step),
		})
	}
	return events, nil
}
