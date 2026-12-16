package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"golang.org/x/sync/semaphore"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// Event kinds appended to the events table. Each payload is fixed per kind.
const (
	EventSessionAdded   = "session_added"
	EventSessionChanged = "session_changed"
	EventSessionRemoved = "session_removed"
)

// EventRetention is how long the store keeps events: Prune deletes older events, except the newest, so the largest seq
// the log has stored is never lost.
const EventRetention = 14 * 24 * time.Hour

// pruneBatch is the most rows one write of the prune deletes from events or settled inbox items, and the most stale
// engine sessions one write of the prune removes with their rows (see prune). Each batch is its own write transaction,
// so no write holds the writer for more than one batch.
const pruneBatch = 500

// removedPayload is the fixed payload of a session_removed event.
const removedPayload = "{}"

// Fields holds the mirrored pane options. The empty string means the option is unset.
type Fields struct {
	State         string `json:"state"`
	Changed       string `json:"changed"`
	Seen          string `json:"seen"`
	Question      string `json:"question"`
	Summary       string `json:"summary"`
	Label         string `json:"label"`
	Context       string `json:"context"`
	Tool          string `json:"tool"`
	ClaudeSession string `json:"claudeSession"`
	Transcript    string `json:"transcript"`
	// ConversationSummary is the pane's @orrery_conversation_summary option.
	ConversationSummary string `json:"conversationSummary"`
	// Dir is the pane's @orrery_cwd option, the working directory of its session. The store keeps it as the session's
	// dir, and an empty Dir leaves the stored dir as it is. It is not a changed field (see named).
	Dir string `json:"dir"`
}

// Pane is one tmux pane's snapshot. Host is the orrery name of the host the pane runs on, and ID is the row id (the
// pane's @orrery_id) and Pane is the tmux pane id. Session and Window locate the pane in tmux; the store keeps neither,
// and a host reports them with the pane.
type Pane struct {
	Host    string
	ID      string
	Pane    string
	Session string
	Window  int
	Fields  Fields
}

type addedPayload struct {
	Server string `json:"server"`
	Pane   string `json:"pane"`
}

type changedPayload struct {
	Fields map[string]string `json:"fields"`
}

// named returns each field under its store name. Dir is not among them: a session_changed payload names only the fields
// its decoder knows (see FieldChanges), so a change of dir appends no event, and syncPane stores it with no event.
func (f Fields) named() map[string]string {
	return map[string]string{
		"state":                f.State,
		"changed":              f.Changed,
		"seen":                 f.Seen,
		"question":             f.Question,
		"summary":              f.Summary,
		"label":                f.Label,
		"context":              f.Context,
		"tool":                 f.Tool,
		"claude_session":       f.ClaudeSession,
		"transcript":           f.Transcript,
		"conversation_summary": f.ConversationSummary,
	}
}

func fieldsOf(row sqlcgen.Session) Fields {
	return Fields{
		State:               row.State,
		Changed:             row.Changed,
		Seen:                row.Seen,
		Question:            row.Question,
		Summary:             row.Summary,
		Label:               row.Label,
		Context:             row.Context,
		Tool:                row.Tool,
		ClaudeSession:       row.ClaudeSession,
		Transcript:          row.Transcript,
		ConversationSummary: row.ConversationSummary,
		Dir:                 row.Dir,
	}
}

// changedFields returns the fields of next that differ from current, under their store names.
func changedFields(current, next Fields) map[string]string {
	before := current.named()
	changed := map[string]string{}
	for name, value := range next.named() {
		if before[name] != value {
			changed[name] = value
		}
	}
	return changed
}

// SyncPane writes one pane's snapshot to its row and appends one event per change.
func (s *Store) SyncPane(ctx context.Context, server string, pane Pane, now time.Time) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		return syncPane(ctx, queries, server, pane, now)
	})
}

// SyncServer syncs every pane of one tmux server under host, and removes the rows of host on that server whose id is
// absent from panes, with one session_removed event each. Rows of other hosts, and of other servers, are kept. It does
// not prune: Prune does, from the tidy, so a sync writes the rows of its own panes and nothing else.
func (s *Store) SyncServer(ctx context.Context, host, server string, panes []Pane, now time.Time) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		return syncServer(ctx, queries, host, server, panes, now)
	})
}

// syncServer syncs the rows of host on one tmux server to panes, within the write that queries belongs to. It upserts
// each pane's row and appends its events, then removes the rows of host on server whose id is absent from panes, with
// one session_removed event each. It runs no prune. Rows of other hosts, and of other servers, are kept.
func syncServer(ctx context.Context, queries *sqlcgen.Queries, host, server string, panes []Pane, now time.Time) error {
	present := make(map[string]bool, len(panes))
	for _, pane := range panes {
		pane.Host = host
		if err := syncPane(ctx, queries, server, pane, now); err != nil {
			return err
		}
		present[pane.ID] = true
	}
	rows, err := queries.ListServerSessions(ctx, sqlcgen.ListServerSessionsParams{Host: host, Server: server})
	if err != nil {
		return fmt.Errorf("list sessions of server %q: %w", server, err)
	}
	for _, row := range rows {
		if present[row.ID] {
			continue
		}
		if err = queries.DeleteSession(ctx, row.ID); err != nil {
			return fmt.Errorf("delete session %s: %w", row.ID, err)
		}
		appendErr := appendEvent(ctx, queries, row.ID, EventSessionRemoved, removedPayload, now)
		if appendErr != nil {
			return appendErr
		}
	}
	return nil
}

// Prune is the retention prune, which orreryd's tidy runs on its timer. It deletes events older than EventRetention,
// except the newest, and the inbox items settled before the same cutoff. It removes each engine session with no event
// at or after the cutoff and no live id, with its unfinished text and failure markers. An inbox item that no Result has
// settled is never pruned. The deletes run in batches of pruneBatch rows (see prune).
func (s *Store) Prune(ctx context.Context, now time.Time) error {
	return s.prune(ctx, now, pruneBatch, nil)
}

// prune is Prune with batch rows to a write. afterCandidates, when set, runs once after the stale engine sessions are
// read and before any of them is deleted. It is the seam a test uses to change a candidate between its read and its
// delete (see PruneInBatches).
//
// The events are deleted in batches, each batch its own write, until a batch deletes fewer than batch rows; the settled
// inbox items likewise. The stale engine sessions are read on the read pool first, so a prune that finds none makes no
// write for them. Each batch of them is then deleted in a write of its own (deleteStaleEngine).
func (s *Store) prune(ctx context.Context, now time.Time, batch int, afterCandidates func()) error {
	if batch < 1 {
		return fmt.Errorf("prune batch of %d rows: must be at least 1", batch)
	}
	cutoff := now.Add(-EventRetention).Unix()
	limit := int64(batch)
	if err := s.pruneBatches(ctx, limit, func(queries *sqlcgen.Queries) (int64, error) {
		return queries.PruneEvents(ctx, sqlcgen.PruneEventsParams{Cutoff: cutoff, Batch: limit})
	}); err != nil {
		return fmt.Errorf("prune events: %w", err)
	}
	if err := s.pruneBatches(ctx, limit, func(queries *sqlcgen.Queries) (int64, error) {
		return queries.PruneSettledInbox(ctx, sqlcgen.PruneSettledInboxParams{Cutoff: cutoff, Batch: limit})
	}); err != nil {
		return fmt.Errorf("prune settled inbox items: %w", err)
	}
	return s.pruneStaleEngine(ctx, cutoff, batch, afterCandidates)
}

// pruneBatches runs del in a write of its own, again and again, until a write deletes fewer than batch rows. A write
// that fails ends the loop with its error.
func (s *Store) pruneBatches(ctx context.Context, batch int64, del func(*sqlcgen.Queries) (int64, error)) error {
	for {
		var deleted int64
		if err := s.write(ctx, func(queries *sqlcgen.Queries) error {
			n, err := del(queries)
			deleted = n
			return err
		}); err != nil {
			return err
		}
		if deleted < batch {
			return nil
		}
	}
}

// pruneStaleEngine removes each engine session with no event at or after cutoff and no live id, with its engine_text
// rows. The candidates are read once, on the read pool, and afterCandidates runs after that read. The candidates are
// then deleted batch by batch, each batch in its own write (deleteStaleEngine). A prune that finds no candidate makes
// no write for them.
func (s *Store) pruneStaleEngine(ctx context.Context, cutoff int64, batch int, afterCandidates func()) error {
	live, err := s.liveArg()
	if err != nil {
		return err
	}
	candidates, err := sqlcgen.New(s.read).ListStaleEngineSessionIDs(ctx, sqlcgen.ListStaleEngineSessionIDsParams{
		Cutoff: cutoff, Live: live,
	})
	if err != nil {
		return fmt.Errorf("list stale engine sessions: %w", err)
	}
	if afterCandidates != nil {
		afterCandidates()
	}
	return s.deleteStaleEngineBatches(ctx, cutoff, candidates, batch)
}

// deleteStaleEngineBatches deletes the candidates batch at a time, each batch in its own write (deleteStaleEngine).
func (s *Store) deleteStaleEngineBatches(ctx context.Context, cutoff int64, candidates []string, batch int) error {
	for start := 0; start < len(candidates); start += batch {
		end := min(start+batch, len(candidates))
		if err := s.deleteStaleEngine(ctx, cutoff, candidates[start:end]); err != nil {
			return err
		}
	}
	return nil
}

// deleteStaleEngine deletes the engine sessions ids in one write: the engine_text rows of each, then its sessions row.
// Each statement re-checks in its own SQL that the session still has no event at or after cutoff and is not live. The
// live ids are read for this batch, before its write, so a session that became live after the candidate read is kept,
// and one that gained an event is kept by the statements' own check.
func (s *Store) deleteStaleEngine(ctx context.Context, cutoff int64, ids []string) error {
	idsJSON, err := json.Marshal(ids)
	if err != nil {
		return fmt.Errorf("encode stale engine sessions: %w", err)
	}
	live, err := s.liveArg()
	if err != nil {
		return err
	}
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		// Engine text goes first: its delete selects engine sessions that the session delete removes.
		if err = queries.DeleteStaleEngineText(ctx, sqlcgen.DeleteStaleEngineTextParams{
			Cutoff: cutoff, Live: live, Ids: string(idsJSON),
		}); err != nil {
			return fmt.Errorf("delete stale engine text: %w", err)
		}
		if err = queries.DeleteStaleEngineSessions(ctx, sqlcgen.DeleteStaleEngineSessionsParams{
			Cutoff: cutoff, Live: live, Ids: string(idsJSON),
		}); err != nil {
			return fmt.Errorf("delete stale engine sessions: %w", err)
		}
		return nil
	})
}

// liveArg returns the ids of the live engine sessions, as SetEngineLive gives them, as the JSON array the prune's
// statements take. It reads them at the call, so each batch sees the sessions live when it runs.
func (s *Store) liveArg() (string, error) {
	data, err := json.Marshal(s.engineLiveIDs())
	if err != nil {
		return "", fmt.Errorf("encode live engine sessions: %w", err)
	}
	return string(data), nil
}

// syncPane upserts one pane's row and appends its events. A new row appends session_added, then one
// session_changed when it has any non-empty field. An existing row whose fields differ appends one
// session_changed with only the differing fields. A new row starts now, and so does a row whose Claude session changes
// to a non-empty id other than the one it holds: a new Claude session in a pane is a new conversation.
func syncPane(ctx context.Context, queries *sqlcgen.Queries, server string, pane Pane, now time.Time) error {
	current := Fields{}
	exists := true
	row, err := queries.GetSession(ctx, pane.ID)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		exists = false
	case err != nil:
		return fmt.Errorf("read session %s: %w", pane.ID, err)
	default:
		current = fieldsOf(row)
	}

	if !exists {
		if err = queries.InsertSession(ctx, sqlcgen.InsertSessionParams{
			ID: pane.ID, Server: server, Pane: pane.Pane, Host: pane.Host, Started: now.Unix(),
		}); err != nil {
			return fmt.Errorf("insert session %s: %w", pane.ID, err)
		}
		payload, encErr := json.Marshal(addedPayload{Server: server, Pane: pane.Pane})
		if encErr != nil {
			return fmt.Errorf("encode %s payload: %w", EventSessionAdded, encErr)
		}
		appendErr := appendEvent(ctx, queries, pane.ID, EventSessionAdded, string(payload), now)
		if appendErr != nil {
			return appendErr
		}
	}

	changed := changedFields(current, pane.Fields)
	dir := storedDir(current, pane.Fields)
	if len(changed) == 0 && dir == current.Dir {
		return nil
	}
	if err = queries.UpdateSessionFields(ctx, sqlcgen.UpdateSessionFieldsParams{
		State:               pane.Fields.State,
		Changed:             pane.Fields.Changed,
		Seen:                pane.Fields.Seen,
		Question:            pane.Fields.Question,
		Summary:             pane.Fields.Summary,
		Label:               pane.Fields.Label,
		Context:             pane.Fields.Context,
		Tool:                pane.Fields.Tool,
		ClaudeSession:       pane.Fields.ClaudeSession,
		Transcript:          pane.Fields.Transcript,
		ConversationSummary: pane.Fields.ConversationSummary,
		Dir:                 dir,
		ID:                  pane.ID,
	}); err != nil {
		return fmt.Errorf("update session %s: %w", pane.ID, err)
	}
	if len(changed) == 0 {
		return nil
	}
	return recordChanged(ctx, queries, pane, current, changed, now)
}

// storedDir returns the dir the store keeps for a pane after its sync: next's Dir when it is set, else current's, so an
// update with an empty cwd leaves the stored dir.
func storedDir(current, next Fields) string {
	if next.Dir != "" {
		return next.Dir
	}
	return current.Dir
}

// recordChanged starts the session at now when its Claude session changes to a new id, and appends its session_changed
// event with the changed fields. It is the tail of syncPane for an update that changed a field.
func recordChanged(
	ctx context.Context, queries *sqlcgen.Queries, pane Pane, current Fields, changed map[string]string, now time.Time,
) error {
	if pane.Fields.ClaudeSession != "" && pane.Fields.ClaudeSession != current.ClaudeSession {
		if err := queries.SetSessionStarted(ctx, sqlcgen.SetSessionStartedParams{
			Started: now.Unix(), ID: pane.ID,
		}); err != nil {
			return fmt.Errorf("start session %s: %w", pane.ID, err)
		}
	}
	payload, err := json.Marshal(changedPayload{Fields: changed})
	if err != nil {
		return fmt.Errorf("encode %s payload: %w", EventSessionChanged, err)
	}
	return appendEvent(ctx, queries, pane.ID, EventSessionChanged, string(payload), now)
}

func appendEvent(ctx context.Context, queries *sqlcgen.Queries, sessionID, kind, payload string, now time.Time) error {
	if err := queries.InsertEvent(ctx, sqlcgen.InsertEventParams{
		SessionID: sessionID, Kind: kind, At: now.Unix(), Payload: payload,
	}); err != nil {
		return fmt.Errorf("append %s for session %s: %w", kind, sessionID, err)
	}
	return nil
}

// write runs fn in one write transaction. BEGIN IMMEDIATE takes the write lock up front, so the busy timeout (see
// BusyTimeout) bounds the wait for it, and a write that waits it out fails with an error Busy reports. A failed fn or commit rolls back, so a failed write leaves no rows behind.
//
// The write is one timed store call (see WithLogger), from the wait for the connection until it is free again.
//
// A write that commits after one of its statements ran with a context from withEpicEvent calls the hook OnCallerEvent
// set, once, after the connection is free again, so the hook may read the store. A write that moved the revision of
// any epic (see runWrite) then calls each listener ListenEpicsChanged added, once, in the order added, with those
// epics. A write that commits and names a session (see OnSessionEvents) then calls the hook OnSessionEvents set, once,
// after that. A write that commits calls each housekeeping hook its statements were marked for (see
// withHousekeepMark), once per id, the same way.
func (s *Store) write(ctx context.Context, fn func(queries *sqlcgen.Queries) error) error {
	return s.writeDB(ctx, func(db sqlcgen.DBTX) error { return fn(sqlcgen.New(db)) })
}

// writerQueue admits one writer at a time in arrival order. Letting database/sql choose
// among multiple waiters at random can starve an earlier write.
type writerQueue struct {
	once sync.Once
	turn *semaphore.Weighted
}

func (q *writerQueue) gate() *semaphore.Weighted {
	q.once.Do(func() { q.turn = semaphore.NewWeighted(1) })
	return q.turn
}

// writeDB is write with fn given the write's statements as they run, rather than their queries.
func (s *Store) writeDB(ctx context.Context, fn func(db sqlcgen.DBTX) error) error {
	ctx, timer := s.db.slow.begin(ctx, endByCaller, "")
	gate := s.writers.gate()
	if err := gate.Acquire(ctx, 1); err != nil {
		timer.finish(ctx)
		return fmt.Errorf("open store connection: %w", err)
	}
	conn, err := s.db.Conn(ctx)
	if err != nil {
		gate.Release(1)
		timer.finish(ctx)
		return fmt.Errorf("open store connection: %w", err)
	}
	done, runErr := s.runWrite(ctx, conn, s.observer, fn)
	err = errors.Join(runErr, conn.Close())
	gate.Release(1)
	timer.finish(ctx)
	if runErr == nil && done.epicEvent {
		s.fireCallerEvent()
	}
	if runErr == nil {
		s.fireEpicsChanged(done.moved)
		s.fireSessionEvents(done.session)
		s.fireHousekeep(done.housekeep)
	}
	return err
}

// writeDone is what a committed write did: whether a statement ran with a context from withEpicEvent and succeeded,
// the epics whose revision it moved, sorted, what it did to the session feed (see sessionChange), and the housekeeping
// marks of its statements that succeeded, each once.
type writeDone struct {
	epicEvent bool
	moved     []string
	session   sessionChange
	housekeep []housekeepMark
}

// runWrite runs fn in the write transaction on conn and commits it. While fn runs, the connection's pre-update hook
// records each epic a written row of an epic table names (epicMoves) and each row of the session feed's tables (see
// recordSession); before the commit, the write moves the revision of each of those epics by one (epicMoves.flush), in
// the same transaction, and reads the sessions those rows name, and the steerer of each epic it moved
// (epicMoves.flushSessions). It reports what the write did, which is set only when runWrite returns nil.
//
// When observer is set, each statement of the write is reported to it before it runs, and the write is reported to its
// Commit once the flushes ran, before COMMIT (see CallObserver).
func (s *Store) runWrite(
	ctx context.Context, conn *sql.Conn, observer CallObserver, fn func(db sqlcgen.DBTX) error,
) (done writeDone, err error) {
	moves, err := movesOf(conn)
	if err != nil {
		return writeDone{}, err
	}
	if _, err = conn.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		return writeDone{}, fmt.Errorf("begin store write: %w", err)
	}
	moves.arm()
	statements := &writeConn{history: s.proofReads.history, conn: conn, observer: observer}
	defer func() { err = errors.Join(err, statements.close()) }()
	if err = fn(statements); err != nil {
		moves.disarm()
		return writeDone{}, errors.Join(statements.refusal(err), rollback(ctx, conn))
	}
	moved, err := moves.flush(ctx, statements)
	if err != nil {
		return writeDone{}, errors.Join(statements.refusal(err), rollback(ctx, conn))
	}
	session, err := moves.flushSessions(ctx, statements, moved)
	if err != nil {
		return writeDone{}, errors.Join(statements.refusal(err), rollback(ctx, conn))
	}
	// A refused statement may have returned an error its caller ignored, so the write fails here all the same.
	if statements.refused != nil {
		return writeDone{}, errors.Join(statements.refused, rollback(ctx, conn))
	}
	if observer != nil {
		call := Call{Write: true, Queries: statements.queries}
		if err = observer.Commit(ctx, call); err != nil {
			return writeDone{}, errors.Join(fmt.Errorf("commit store write refused: %w", err), rollback(ctx, conn))
		}
	}
	if _, err = conn.ExecContext(ctx, "COMMIT"); err != nil {
		return writeDone{}, errors.Join(fmt.Errorf("commit store write: %w", err), rollback(ctx, conn))
	}
	return writeDone{
		epicEvent: statements.epicEvent, moved: moved, session: session, housekeep: statements.housekeep,
	}, nil
}

// epicEventKey is the context key withEpicEvent sets.
type epicEventKey struct{}

// withEpicEvent returns ctx marked for a statement that creates an epic or contract caller event: an epic question, an
// epic tell, an epic phase, a stopped release, or a contract state an accept, a set aside or a reopen records. The
// write's writeConn records the mark when such a statement runs and succeeds, so the write calls the hook once it
// commits. A helper passes the marked context to its own statement only.
func withEpicEvent(ctx context.Context) context.Context {
	return context.WithValue(ctx, epicEventKey{}, true)
}

// housekeepHook names a housekeeping hook: the one of OnEpicStored, OnEpicEnded, OnFirstPrompt, OnTurnEnded or
// OnAccountAdded a write calls for a mark's id.
type housekeepHook int

const (
	hookEpicStored housekeepHook = iota + 1
	hookEpicEnded
	hookFirstPrompt
	hookTurnEnded
	hookAccountAdded
)

// housekeepMark is a housekeeping hook and the id it is called with, once the write that marked it commits.
type housekeepMark struct {
	hook housekeepHook
	id   string
}

// housekeepMarkKey is the context key withHousekeepMark sets.
type housekeepMarkKey struct{}

// withHousekeepMark returns ctx marked for a statement whose write, once it commits, calls hook with id. The write's
// writeConn records the mark when the statement runs and succeeds. A write that marks the same id for the same hook
// more than once calls that hook once for it. A helper passes the marked context to its own statement only.
func withHousekeepMark(ctx context.Context, hook housekeepHook, id string) context.Context {
	return context.WithValue(ctx, housekeepMarkKey{}, housekeepMark{hook: hook, id: id})
}

// writeConn runs the statements of one store write on its connection, preparing each query once. A write's ops run the
// same few queries once per op, so a batch of many ops would otherwise have sqlite parse each query again for every op.
// The statements are closed when the write ends.
type writeConn struct {
	history    *proofHistoryCache
	conn       *sql.Conn
	statements map[string]writeStatement
	// epicEvent is set once a statement run with a context from withEpicEvent succeeds in this write.
	epicEvent bool
	// housekeep is the marks of the statements run with a context from withHousekeepMark that succeeded in this write,
	// each once, in the order they first ran. housekeepSeen holds the same marks.
	housekeep     []housekeepMark
	housekeepSeen map[housekeepMark]bool
	// observer is the store's CallObserver, nil when none is set. When it is set, queries holds the names of the
	// statements that ran in this write, in order, and refused is the error the observer refused a statement with.
	observer CallObserver
	queries  []string
	refused  error
}

// refusedRowQuery is the query a refused QueryRowContext runs in place of its statement: it returns no row and touches
// no table, so the write fails with the refusal rather than with a row's error.
const refusedRowQuery = "SELECT 1 WHERE 0"

// observe reports the statement of query to the observer before it runs, and returns the error the observer refused it
// with, wrapped. Once a statement is refused every later one is refused too, and the observer is not called again. It
// does nothing when no observer is set.
func (w *writeConn) observe(ctx context.Context, query string) error {
	if w.observer == nil {
		return nil
	}
	if w.refused != nil {
		return w.refused
	}
	name := statementName(query)
	if err := w.observer.Statement(ctx, name); err != nil {
		w.refused = fmt.Errorf("store statement %s refused: %w", name, err)
		return w.refused
	}
	w.queries = append(w.queries, name)
	return nil
}

// refusal returns the refusal of a statement when the observer refused one, and err otherwise. A caller whose statement
// was refused gets the refusal in place of the error the statement's caller made of it.
func (w *writeConn) refusal(err error) error {
	if w.refused != nil {
		return w.refused
	}
	return err
}

// writeStatement is a statement a writeConn prepared. The writeConn owns it, and its close closes the statement.
type writeStatement struct {
	stmt *sql.Stmt
}

// prepared returns the statement of query, prepared on the write's connection the first time the write runs query.
func (w *writeConn) prepared(ctx context.Context, query string) (writeStatement, error) {
	if st, ok := w.statements[query]; ok {
		return st, nil
	}
	stmt, err := w.conn.PrepareContext(ctx, query)
	if err != nil {
		return writeStatement{}, fmt.Errorf("%w", err)
	}
	if w.statements == nil {
		w.statements = map[string]writeStatement{}
	}
	w.statements[query] = writeStatement{stmt: stmt}
	return w.statements[query], nil
}

// ExecContext runs query with args as its prepared statement.
func (w *writeConn) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	if err := w.observe(ctx, query); err != nil {
		return nil, err
	}
	st, err := w.prepared(ctx, query)
	if err != nil {
		return nil, err
	}
	result, err := st.stmt.ExecContext(ctx, args...)
	if err != nil {
		return nil, fmt.Errorf("%w", err)
	}
	if _, marked := ctx.Value(epicEventKey{}).(bool); marked {
		w.epicEvent = true
	}
	if mark, marked := ctx.Value(housekeepMarkKey{}).(housekeepMark); marked {
		w.recordHousekeep(mark)
	}
	return result, nil
}

// recordHousekeep adds mark to the write's housekeeping marks, unless the write already has it.
func (w *writeConn) recordHousekeep(mark housekeepMark) {
	if w.housekeepSeen[mark] {
		return
	}
	if w.housekeepSeen == nil {
		w.housekeepSeen = map[housekeepMark]bool{}
	}
	w.housekeepSeen[mark] = true
	w.housekeep = append(w.housekeep, mark)
}

// QueryContext runs query with args as its prepared statement.
func (w *writeConn) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	if err := w.observe(ctx, query); err != nil {
		return nil, err
	}
	st, err := w.prepared(ctx, query)
	if err != nil {
		return nil, err
	}
	rows, err := st.stmt.QueryContext(ctx, args...)
	if err != nil {
		return nil, fmt.Errorf("%w", err)
	}
	return rows, nil
}

// QueryRowContext runs query with args as its prepared statement. A query that cannot be prepared runs on the connection
// unprepared, so its row carries the error. A query the observer refuses does not run: its row is empty, and the write
// fails with the refusal (see refusal).
func (w *writeConn) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	if err := w.observe(ctx, query); err != nil {
		return w.conn.QueryRowContext(ctx, refusedRowQuery)
	}
	st, err := w.prepared(ctx, query)
	if err != nil {
		return w.conn.QueryRowContext(ctx, query, args...)
	}
	return st.stmt.QueryRowContext(ctx, args...)
}

// PrepareContext prepares query on the write's connection, apart from the statements the write keeps.
func (w *writeConn) PrepareContext(ctx context.Context, query string) (*sql.Stmt, error) {
	stmt, err := w.conn.PrepareContext(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("%w", err)
	}
	return stmt, nil
}

// close closes the statements the write prepared.
func (w *writeConn) close() error {
	var errs []error
	for _, st := range w.statements {
		if err := st.stmt.Close(); err != nil {
			errs = append(errs, fmt.Errorf("close store statement: %w", err))
		}
	}
	return errors.Join(errs...)
}

// rollback runs even when ctx is done, so a canceled write does not leave its transaction open on the
// connection.
func rollback(ctx context.Context, conn *sql.Conn) error {
	if _, err := conn.ExecContext(context.WithoutCancel(ctx), "ROLLBACK"); err != nil {
		return fmt.Errorf("roll back store write: %w", err)
	}
	return nil
}
