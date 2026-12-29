package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"golang.org/x/sync/semaphore"

	"github.com/joshsymonds/orrery/internal/store/postgres"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// Event kinds appended to the events table. Each payload is fixed per kind.
const (
	EventSessionAdded   = "session_added"
	EventSessionChanged = "session_changed"
	EventSessionRemoved = "session_removed"
)

// EventRetention is the age limit for ordinary events. See Prune for the exceptions.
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
// except the newest event, service prompts and blocks, and the latest placement of each extant session.
// It deletes inbox items settled before the same cutoff and removes each engine session with no event
// at or after the cutoff unless live or the origin of an open Design. It also removes the deleted sessions'
// unfinished text and failure markers. An inbox item that no Result has settled is never pruned.
// The deletes run in batches of pruneBatch rows (see prune).
func (s *Store) Prune(ctx context.Context, now time.Time) error {
	return s.prune(ctx, now, pruneBatch, nil)
}

// prune is Prune with batch rows to a write. afterCandidates, when set, runs once after the stale engine sessions are
// read and before any of them is deleted. It is the seam a test uses to change a candidate between its read and its
// delete (see PruneInBatches).
//
// Events are selected on the read pool and rechecked on the writer. Settled inbox items are deleted in
// batches until a batch deletes fewer than batch rows. The stale engine sessions are read on the read pool first,
// so a prune that finds none makes no write for them. Each batch has its own write (deleteStaleEngine).
func (s *Store) prune(ctx context.Context, now time.Time, batch int, afterCandidates func()) error {
	if batch < 1 {
		return fmt.Errorf("prune batch of %d rows: must be at least 1", batch)
	}
	cutoff := now.Add(-EventRetention).Unix()
	limit := int64(batch)
	if err := s.pruneEvents(ctx, cutoff, limit); err != nil {
		return fmt.Errorf("prune events: %w", err)
	}
	if err := s.pruneBatches(ctx, limit, func(queries *sqlcgen.Queries) (int64, error) {
		return queries.PruneSettledInbox(ctx, sqlcgen.PruneSettledInboxParams{Cutoff: cutoff, Batch: limit})
	}); err != nil {
		return fmt.Errorf("prune settled inbox items: %w", err)
	}
	return s.pruneStaleEngine(ctx, cutoff, batch, afterCandidates)
}

// pruneEvents walks forward once, stopping before the newest event at the start of the pass.
// Advance by candidates even if a concurrent change protects a row before the delete.
func (s *Store) pruneEvents(ctx context.Context, cutoff, batch int64) error {
	reader := sqlcgen.New(s.read)
	newest, err := reader.NewestEventSeq(ctx)
	if err != nil {
		return fmt.Errorf("read newest event: %w", err)
	}
	page := sqlcgen.ListPrunableEventSeqsParams{Cutoff: cutoff, Newest: newest, Batch: batch}
	for {
		seqs, listErr := reader.ListPrunableEventSeqs(ctx, page)
		if listErr != nil {
			return fmt.Errorf("list prunable events: %w", listErr)
		}
		if writeErr := s.write(ctx, func(q *sqlcgen.Queries) error {
			return q.PruneEvents(ctx, sqlcgen.PruneEventsParams{Seqs: seqs, Cutoff: cutoff})
		}); writeErr != nil {
			return writeErr
		}
		if int64(len(seqs)) < batch {
			return nil
		}
		page.AfterSeq = seqs[len(seqs)-1]
	}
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

// pruneStaleEngine finds engine sessions with no event at or after cutoff and no live id.
// The candidates are read once, on the read pool, and afterCandidates runs after that read. The candidates are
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
	if origins := s.deliveryOrigins.Load(); origins != nil {
		keep, err := (*origins)(ctx, s)
		if err != nil {
			return fmt.Errorf("read open Design origins: %w", err)
		}
		ids = slices.DeleteFunc(ids, func(id string) bool { return keep[id] })
		if len(ids) == 0 {
			return nil
		}
	}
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
// A write that commits after one of its statements ran with a context from withCallerEvent calls the hook OnCallerEvent
// set, once, after the connection is free again, so the hook may read the store. A write that commits and names a session
// (see OnSessionEvents) then calls the hook OnSessionEvents set, once. A write that commits then calls each housekeeping
// hook its statements were marked for (see withHousekeepMark), once per id, the same way.
func (s *Store) write(ctx context.Context, fn func(queries *sqlcgen.Queries) error) error {
	return s.writeDB(ctx, func(db sqlcgen.DBTX) error { return fn(sqlcgen.New(db)) })
}

func (s *Store) writeDB(ctx context.Context, fn func(sqlcgen.DBTX) error) error {
	return s.writeScoped(ctx, "", fn)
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

// Each independent scope has a reserved connection. All other operations
// take both transaction locks in database order. Notify after release
// so callbacks can safely open another transaction on the same pool.
func (s *Store) writeScoped(
	ctx context.Context,
	scope postgres.Scope,
	fn func(sqlcgen.DBTX) error,
	ops ...EngineOp,
) error {
	p := s.db
	switch scope {
	case postgres.Receipt:
		p = s.receiptWriter
	case postgres.Prompt:
		p = s.promptWriter
	}
	ctx, timer := p.slow.begin(ctx, endByCaller, "")
	gate := p.writers.gate()
	if err := gate.Acquire(ctx, 1); err != nil {
		timer.finish(ctx)
		return fmt.Errorf("open store connection: %w", err)
	}
	writer := postgres.Writer{Pool: p.DB, Scope: scope, Receipts: &p.receipts}
	w := &writeConn{store: s, observer: s.observer, timer: timer}
	changes, err := writer.Write(ctx, nil, func(tx *sql.Tx) error {
		timer.ran("BEGIN")
		w.conn = tx
		if err := fn(w); err != nil {
			return w.refusal(err)
		}
		if w.refused != nil {
			return w.refused
		}
		if w.observer != nil {
			if err := w.observer.Commit(ctx, Call{Write: true, Queries: w.queries}); err != nil {
				return fmt.Errorf("commit store write refused: %w", err)
			}
		}
		return nil
	})
	s.wakeChanges.record(ops)
	gate.Release(1)
	if err == nil {
		timer.ran("COMMIT")
	}
	timer.finish(ctx)
	if err != nil {
		return fmt.Errorf("%w", err)
	}
	if w.callerEvent {
		s.fireCallerEvent()
	}
	s.fireSessionEvents(sessionChange{seq: changes.Seq, sessions: changes.Sessions})
	s.fireHousekeep(w.housekeep)
	return nil
}

// housekeepHook names a housekeeping hook: the one of OnTurnEnded or OnAccountAdded a write calls for a mark's id.
type housekeepHook int

const (
	hookTurnEnded housekeepHook = iota + 1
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
	timer *callTimer
	store *Store
	conn  *sql.Tx
	// callerEvent is set once a statement run with a context from withCallerEvent succeeds in this write.
	callerEvent bool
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
const refusedRowQuery = "SELECT 1 WHERE FALSE"

// observe reports the statement of query to the observer before it runs, and returns the error the observer refused it
// with, wrapped. Once a statement is refused every later one is refused too, and the observer is not called again. It
// does nothing when no observer is set.
func (w *writeConn) observe(ctx context.Context, query string) error {
	if w.timer != nil {
		w.timer.ran(query)
	}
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

func (w *writeConn) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	if err := w.observe(ctx, query); err != nil {
		return nil, err
	}
	result, err := w.conn.ExecContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("execute store write: %w", err)
	}
	if _, marked := ctx.Value(callerEventKey{}).(bool); marked {
		w.callerEvent = true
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
	rows, err := w.conn.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query store write: %w", err)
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
	return w.conn.QueryRowContext(ctx, query, args...)
}

// PrepareContext prepares query on the write's connection, apart from the statements the write keeps.
func (w *writeConn) PrepareContext(ctx context.Context, query string) (*sql.Stmt, error) {
	stmt, err := w.conn.PrepareContext(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("%w", err)
	}
	return stmt, nil
}
