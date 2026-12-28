package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// ErrNoEngineSession reports that no headless engine session has the id asked for. A pane session's id matches it
// too, because pane rows are not engine sessions.
var ErrNoEngineSession = errors.New("no engine session")

// EngineEvent is one events row of a headless engine session. Payload is the stored JSON object, not decoded.
type EngineEvent struct {
	Seq     int64
	Kind    string
	At      int64
	Payload string
	// Service replies belong to the preceding prompt at their own address, even across joined pages.
	ReplyTo string
}

// EngineHistory is a headless engine session's row, the events after a cursor in seq order, and the session's
// unfinished text in ListEngineText order. Kind is KindEngine or KindStep. ClaudeSession is the Claude session id the
// row holds, empty when it has none. Host is the orrery name of the host the session runs on, or "" when none is
// named. Unfinished is empty when the session has no unfinished block.
type EngineHistory struct {
	GoalData        []byte
	Harness         string
	Model           string
	Effort          string
	Kind            string
	Dir             string
	Host            string
	PlacementReason string
	Title           string
	FirstPrompt     string
	State           string
	Changed         string
	Seen            string
	Question        string
	Reason          string
	ClaudeSession   string
	Events          []EngineEvent
	Unfinished      []UnfinishedText
}

// EngineEventPage is the events of a headless engine session before a seq, newest first, and the session's kind.
// Kind is KindEngine or KindStep.
type EngineEventPage struct {
	Kind   string
	Events []EngineEvent
}

// EngineHistory reads the engine session id: its current state, and at most limit events with seq greater than
// after, in seq order with their raw payloads. It does both in one read transaction on a connection it opens and
// closes. It returns an error that matches ErrNoEngineSession when no engine session has the id, an error that
// matches ErrUnavailable when the file is missing or the database is busy, and an error when limit is below 1,
// because a page holds at least one event. It never creates the file and never writes the database.
func (r *Reader) EngineHistory(ctx context.Context, id string, after int64, limit int) (EngineHistory, error) {
	if limit < 1 {
		return EngineHistory{}, fmt.Errorf("engine history limit %d: must be at least 1", limit)
	}
	var history EngineHistory
	err := r.readEngine(ctx, func(queries *sqlcgen.Queries) error {
		var err error
		history, err = readEngineHistory(ctx, queries, id, after, limit)
		return err
	})
	if err != nil {
		return EngineHistory{}, err
	}
	return history, nil
}

// EngineEventsBefore reads the events of the engine or step session id with a seq below before: at most limit of
// them, newest first, with their raw payloads, and the session's kind. It does both in one read transaction on a
// connection it opens and closes. It returns the errors EngineHistory returns: one that matches ErrNoEngineSession
// when no engine session has the id, one that matches ErrUnavailable when the file is missing or the database is
// busy, and an error when limit is below 1.
func (r *Reader) EngineEventsBefore(ctx context.Context, id string, before int64, limit int) (EngineEventPage, error) {
	if limit < 1 {
		return EngineEventPage{}, fmt.Errorf("engine events limit %d: must be at least 1", limit)
	}
	var page EngineEventPage
	err := r.readEngine(ctx, func(queries *sqlcgen.Queries) error {
		var err error
		page, err = readEngineEventsBefore(ctx, queries, id, before, limit)
		return err
	})
	if err != nil {
		return EngineEventPage{}, err
	}
	return page, nil
}

// EngineTurnEnds reads the engine_turn_ended events of the engine or step session id, oldest first, with their raw
// payloads. Every turn the store keeps is read, so the answer covers as long as the store keeps the events. It does
// both in one read transaction on a connection it opens and closes. It returns the errors EngineHistory returns: one
// that matches ErrNoEngineSession when no engine session has the id, and one that matches ErrUnavailable when the file
// is missing or the database is busy.
func (r *Reader) EngineTurnEnds(ctx context.Context, id string) ([]EngineEvent, error) {
	var turns []EngineEvent
	err := r.readEngine(ctx, func(queries *sqlcgen.Queries) error {
		var err error
		turns, err = readEngineTurnEnds(ctx, queries, id)
		return err
	})
	if err != nil {
		return nil, err
	}
	return turns, nil
}

// readEngine opens a read-only connection to the store, runs read in one read transaction on it, and closes the
// connection. It never creates the file and never writes the database. An error that read returns matches
// ErrUnavailable when the file is missing or the database is busy.
func (r *Reader) readEngine(ctx context.Context, read func(queries *sqlcgen.Queries) error) error {
	return r.readEngineDB(ctx, func(db sqlcgen.DBTX) error { return read(sqlcgen.New(db)) })
}

func (r *Reader) readEngineDB(ctx context.Context, read func(sqlcgen.DBTX) error) error {
	db, closeDB, err := r.database(ctx)
	if err != nil {
		return err
	}
	err = readEngineDBTx(ctx, db, read)
	if closeErr := closeDB(); closeErr != nil {
		err = errors.Join(err, fmt.Errorf("close store reader: %w", closeErr))
	}
	if err != nil && unavailable(err) {
		return fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	return err
}

// readEngineDBTx runs read in one read transaction on db, giving it the transaction itself, so the reads it makes
// describe the same moment.
func readEngineDBTx(ctx context.Context, db interface {
	BeginTx(context.Context, *sql.TxOptions) (*sql.Tx, error)
}, read func(sqlcgen.DBTX) error) error {
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return fmt.Errorf("begin store read: %w", err)
	}
	if err = read(tx); err != nil {
		return errors.Join(err, tx.Rollback())
	}
	if err = tx.Commit(); err != nil {
		return fmt.Errorf("end store read: %w", err)
	}
	return nil
}

// engineSession returns the row of the engine or step session id, or an error that matches ErrNoEngineSession when
// no such session exists.
func engineSession(ctx context.Context, queries *sqlcgen.Queries, id string) (sqlcgen.PlacedSession, error) {
	session, err := queries.GetPlacedSession(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return sqlcgen.PlacedSession{}, fmt.Errorf("%w: %s", ErrNoEngineSession, id)
	}
	if err != nil {
		return sqlcgen.PlacedSession{}, fmt.Errorf("read engine session %s: %w", id, err)
	}
	return session, nil
}

// readEngineHistory reads the row, the events after after, and the unfinished text of the engine session id.
func readEngineHistory(
	ctx context.Context,
	queries *sqlcgen.Queries,
	id string,
	after int64,
	limit int,
) (EngineHistory, error) {
	session, err := engineSession(ctx, queries, id)
	if err != nil {
		return EngineHistory{}, err
	}
	rows, err := queries.SessionEventsAfter(ctx, sqlcgen.SessionEventsAfterParams{
		SessionID: id, Seq: after, Limit: int64(limit),
	})
	if err != nil {
		return EngineHistory{}, fmt.Errorf("read events of engine session %s after seq %d: %w", id, after, err)
	}
	texts, err := queries.ListEngineText(ctx, id)
	if err != nil {
		return EngineHistory{}, fmt.Errorf("read unfinished text of engine session %s: %w", id, err)
	}
	unfinished := make([]UnfinishedText, 0, len(texts))
	for _, text := range texts {
		unfinished = append(unfinished, UnfinishedText{
			SessionID: text.SessionID, MessageID: text.MessageID, BlockIndex: text.BlockIndex,
			ParentToolUseID: text.ParentToolUseID, Kind: text.Kind, Text: text.Text,
		})
	}
	data, e := queries.GetGoal(ctx, id)
	if e != nil && !errors.Is(e, sql.ErrNoRows) {
		return EngineHistory{}, fmt.Errorf("read goal: %w", e)
	}
	return EngineHistory{
		GoalData: data,
		Harness:  session.Harness, Model: session.Model, Effort: session.Effort,
		Kind: session.Kind, Dir: session.Dir, Host: session.Host, Title: session.Title,
		PlacementReason: session.PlacementReason,
		FirstPrompt:     session.FirstPromptText, State: session.State, Changed: session.Changed,
		Seen: session.Seen, Question: session.Question, Reason: session.Reason,
		ClaudeSession: session.ClaudeSession, Events: engineEvents(rows), Unfinished: unfinished,
	}, nil
}

// readEngineEventsBefore reads the kind and the events with a seq below before of the engine session id, newest
// first, at most limit of them.
func readEngineEventsBefore(
	ctx context.Context,
	queries *sqlcgen.Queries,
	id string,
	before int64,
	limit int,
) (EngineEventPage, error) {
	session, err := engineSession(ctx, queries, id)
	if err != nil {
		return EngineEventPage{}, err
	}
	rows, err := queries.SessionEventsBefore(ctx, sqlcgen.SessionEventsBeforeParams{
		SessionID: id, Seq: before, Limit: int64(limit),
	})
	if err != nil {
		return EngineEventPage{}, fmt.Errorf("read events of engine session %s before seq %d: %w", id, before, err)
	}
	return EngineEventPage{Kind: session.Kind, Events: engineEvents(rows)}, nil
}

// readEngineTurnEnds reads the engine_turn_ended events of the engine or step session id, oldest first.
func readEngineTurnEnds(ctx context.Context, queries *sqlcgen.Queries, id string) ([]EngineEvent, error) {
	if _, err := engineSession(ctx, queries, id); err != nil {
		return nil, err
	}
	rows, err := queries.SessionTurnEnds(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("read turn ends of engine session %s: %w", id, err)
	}
	return engineEvents(rows), nil
}

// engineEvents converts the event rows of an engine session to EngineEvents, in the order of rows.
func engineEvents(rows []sqlcgen.Event) []EngineEvent {
	events := make([]EngineEvent, 0, len(rows))
	for _, row := range rows {
		events = append(events, EngineEvent{Seq: row.Seq, Kind: row.Kind, At: row.At, Payload: row.Payload})
	}
	return events
}

// SessionKind distinguishes a service address from an older engine or step
// with the same prefix. An unmaterialized address returns ErrNoEngineSession.
func (r *Reader) SessionKind(ctx context.Context, id string) (string, error) {
	var kind string
	err := r.readEngine(ctx, func(q *sqlcgen.Queries) error {
		row, err := engineSession(ctx, q, id)
		kind = row.Kind
		return err
	})
	return kind, err
}

// ServiceEventsAfter reads a joined history in global event order. The join
// excludes ordinary sessions and ignores addresses without a session row.
func (r *Reader) ServiceEventsAfter(ctx context.Context, ids []string, after int64, limit int) ([]EngineEvent, error) {
	var events []EngineEvent
	err := r.readEngine(ctx, func(q *sqlcgen.Queries) error {
		rows, err := q.ServiceEventsAfter(
			ctx,
			sqlcgen.ServiceEventsAfterParams{Ids: ids, CursorSeq: after, Limit: int64(limit)},
		)
		if err != nil {
			return fmt.Errorf("read service history: %w", err)
		}
		events = make([]EngineEvent, len(rows))
		for i, row := range rows {
			events[i] = EngineEvent(row)
		}
		return nil
	})
	return events, err
}

// ServiceEventsBefore reads joined service events below before, newest first.
func (r *Reader) ServiceEventsBefore(
	ctx context.Context,
	ids []string,
	before int64,
	limit int,
) ([]EngineEvent, error) {
	var events []EngineEvent
	err := r.readEngine(ctx, func(q *sqlcgen.Queries) error {
		rows, err := q.ServiceEventsBefore(
			ctx,
			sqlcgen.ServiceEventsBeforeParams{Ids: ids, CursorSeq: before, Limit: int64(limit)},
		)
		if err != nil {
			return fmt.Errorf("page service history: %w", err)
		}
		events = make([]EngineEvent, len(rows))
		for i, row := range rows {
			events[i] = EngineEvent(row)
		}
		return nil
	})
	return events, err
}

// OtherShipperHistory reports whether a reconnect could have cached items
// from any other Shipper. A checkout may have detached since the last read.
func (r *Reader) OtherShipperHistory(ctx context.Context, target, scheduler string, after int64) (bool, error) {
	var possible bool
	err := r.readEngine(ctx, func(q *sqlcgen.Queries) error {
		var err error
		possible, err = q.OtherShipperHistory(
			ctx,
			sqlcgen.OtherShipperHistoryParams{Target: target, Scheduler: scheduler, CursorSeq: after},
		)
		if err != nil {
			return fmt.Errorf("check prior Shipper history: %w", err)
		}
		return nil
	})
	return possible, err
}
