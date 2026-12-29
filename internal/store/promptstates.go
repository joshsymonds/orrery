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

// The lifecycle states of a prompt sent to an engine session, stored as the state of each record of the prompt.
const (
	PromptQueued    = "queued"
	PromptStarted   = "started"
	PromptCompleted = "completed"
	PromptCancelled = "canceled"
	PromptDiscarded = "discarded"
)

// PromptState is a prompt sent to an engine session that has a lifecycle state: its prompt id, its text, its sender,
// and the newest of its states. PromptID and Sender are "" when the prompt carried none.
type PromptState struct {
	PromptID string
	Text     string
	Sender   string
	State    string
}

// EnginePromptState records State as the newest lifecycle state of the prompt that carries WriteID in the engine
// session ID. A prompt's states are kept in the order they are recorded, so the newest is the one recorded last. A
// canceled or discarded state is not recorded for a prompt that already has a started state: claude reports an
// interrupted opener that had started as cancelled after its turn's result, and that report must not make a message
// taken in read as not delivered. It appends no event.
//
// A canceled or discarded state that is recorded for the write of an event prompt, one with sender event and a prompt
// id, also deletes the caller_events mark of that prompt id under the session, so the event is owed to the session
// again. A state that the started rule drops deletes no mark.
type EnginePromptState struct {
	ID      string
	WriteID string
	State   string
}

// EnginePromptRefusal settles a refused submission without offering a caller event again.
// An event delivery attempt ends with its failure. Owner messages remain recoverable as undelivered.
type EnginePromptRefusal struct {
	ID      string
	WriteID string
}

func (op EnginePromptRefusal) applyEngine(ctx context.Context, queries *sqlcgen.Queries, now time.Time) error {
	ids, err := json.Marshal([]string{op.WriteID})
	if err != nil {
		return fmt.Errorf("encode refused write: %w", err)
	}
	rows, err := queries.ListPromptsOfWrites(ctx, sqlcgen.ListPromptsOfWritesParams{ID: op.ID, WriteIds: string(ids)})
	if err != nil {
		return fmt.Errorf("read refused prompt: %w", err)
	}
	state := PromptDiscarded
	for _, row := range rows {
		if row.Sender == PromptSenderEvent {
			state = PromptCompleted
		}
	}
	return EnginePromptState{ID: op.ID, WriteID: op.WriteID, State: state}.applyEngine(ctx, queries, now)
}

// EngineReconcilePrompt removes a write the native thread already accepted from the holder's carried prompts and
// records PromptStarted if the write is still queued. A write this launch did not carry is left untouched.
type EngineReconcilePrompt struct {
	ID      string
	WriteID string
}

func (op EngineReconcilePrompt) applyEngine(ctx context.Context, queries *sqlcgen.Queries, _ time.Time) error {
	removed, err := queries.RemoveCarriedPrompt(ctx, sqlcgen.RemoveCarriedPromptParams{ID: op.ID, WriteID: op.WriteID})
	if err != nil {
		return fmt.Errorf("remove carried prompt %s of session %s: %w", op.WriteID, op.ID, err)
	}
	if removed == 0 {
		return nil
	}
	if err = queries.StartQueuedPrompt(
		ctx,
		sqlcgen.StartQueuedPromptParams{SessionID: op.ID, WriteID: op.WriteID},
	); err != nil {
		return fmt.Errorf("start carried prompt %s of session %s: %w", op.WriteID, op.ID, err)
	}
	return nil
}

// EnginePromptsDiscard records PromptDiscarded for every prompt of the engine session ID above the session's
// prompts_from whose newest state is queued or that has no state, so a prompt the session has started or finished keeps
// its state. It appends no event. It also deletes the caller_events mark of each event prompt it discards, as
// EnginePromptState does for a state it records.
type EnginePromptsDiscard struct {
	ID string
}

// EngineUnstartedDiscard records PromptDiscarded for every prompt of the engine session ID that Claude has not started:
// the prompts above the session's prompts_from whose states are none or queued, the selection EnginePromptsDiscard makes.
// A session that is not a step keeps its owner prompts queued, so they stay owed; a step's owner prompts are discarded.
// It deletes the caller_events mark of each event prompt it discards, as EnginePromptsDiscard does.
type EngineUnstartedDiscard struct {
	ID string
}

// EngineOwedDiscard records PromptDiscarded for each owner message OwedPrompts lists for the engine session ID. It appends
// no event.
type EngineOwedDiscard struct {
	ID string
}

// EngineReportedDiscard records PromptDiscarded for the prompt that carries WriteID in the engine session ID, as an
// EnginePromptState with that state does, including the caller_events mark of an event prompt. It records nothing for an
// owner prompt of a session that is not a step, so that prompt stays queued and owed.
type EngineReportedDiscard struct {
	ID      string
	WriteID string
}

func (op EnginePromptState) applyEngine(ctx context.Context, queries *sqlcgen.Queries, _ time.Time) error {
	recorded, err := queries.InsertPromptState(ctx, sqlcgen.InsertPromptStateParams{
		SessionID: op.ID, WriteID: op.WriteID, State: op.State,
	})
	if err != nil {
		return fmt.Errorf("record state %s of prompt %s of session %s: %w", op.State, op.WriteID, op.ID, err)
	}
	if recorded == 0 || (op.State != PromptCancelled && op.State != PromptDiscarded) {
		return nil
	}
	err = queries.UnmarkEventOfWrite(ctx, sqlcgen.UnmarkEventOfWriteParams{SessionID: op.ID, WriteID: op.WriteID})
	if err != nil {
		return fmt.Errorf("unmark event of prompt %s of session %s: %w", op.WriteID, op.ID, err)
	}
	return nil
}

func (op EnginePromptsDiscard) applyEngine(ctx context.Context, queries *sqlcgen.Queries, _ time.Time) error {
	// The marks come off before the discard: the event prompts they belong to are found among the prompts with no state
	// but queued, and the discard makes those discarded.
	if err := queries.UnmarkUnstartedEvents(ctx, op.ID); err != nil {
		return fmt.Errorf("unmark unstarted events of session %s: %w", op.ID, err)
	}
	if err := queries.DiscardUnstartedPrompts(ctx, op.ID); err != nil {
		return fmt.Errorf("discard unstarted prompts of session %s: %w", op.ID, err)
	}
	return nil
}

func (op EngineUnstartedDiscard) applyEngine(ctx context.Context, queries *sqlcgen.Queries, _ time.Time) error {
	// As in EnginePromptsDiscard, the marks come off before the discard, which makes the event prompts they belong to
	// discarded.
	if err := queries.UnmarkUnstartedEvents(ctx, op.ID); err != nil {
		return fmt.Errorf("unmark unstarted events of session %s: %w", op.ID, err)
	}
	if err := queries.DiscardUnstartedUnlessOwned(ctx, op.ID); err != nil {
		return fmt.Errorf("discard unstarted prompts of session %s: %w", op.ID, err)
	}
	return nil
}

func (op EngineOwedDiscard) applyEngine(ctx context.Context, queries *sqlcgen.Queries, _ time.Time) error {
	owed, err := queries.ListOwedPrompts(ctx, op.ID)
	if err != nil {
		return fmt.Errorf("list owed prompts of session %s: %w", op.ID, err)
	}
	for _, prompt := range owed {
		if err = queries.RecordDiscardedPrompt(ctx, sqlcgen.RecordDiscardedPromptParams{
			SessionID: op.ID, WriteID: prompt.WriteID,
		}); err != nil {
			return fmt.Errorf("discard owed prompt %s of session %s: %w", prompt.WriteID, op.ID, err)
		}
	}
	return nil
}

func (op EngineReportedDiscard) applyEngine(ctx context.Context, queries *sqlcgen.Queries, now time.Time) error {
	owners, err := queries.CountOwnerPromptsOfWrite(ctx, sqlcgen.CountOwnerPromptsOfWriteParams{
		SessionID: op.ID, WriteID: op.WriteID,
	})
	if err != nil {
		return fmt.Errorf("count owner prompts of write %s of session %s: %w", op.WriteID, op.ID, err)
	}
	step, err := isStepSession(ctx, queries, op.ID)
	if err != nil {
		return err
	}
	if owners > 0 && !step {
		return nil
	}
	return EnginePromptState{ID: op.ID, WriteID: op.WriteID, State: PromptDiscarded}.applyEngine(ctx, queries, now)
}

// isStepSession reports whether session is a step session, a row of kind step. A session with no row is not one.
func isStepSession(ctx context.Context, queries *sqlcgen.Queries, session string) (bool, error) {
	row, err := queries.GetSession(ctx, session)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read session %s: %w", session, err)
	}
	return row.Kind == KindStep, nil
}

// PromptStates returns the prompts of the engine session id that have a lifecycle state, each with its newest state, in
// the order they were sent. A prompt is matched to its engine_prompt event by write id, and a prompt with no state is
// absent. It reads the writer's database, as EnginePromptSent does.
func (s *Store) PromptStates(ctx context.Context, id string) ([]PromptState, error) {
	rows, err := sqlcgen.New(s.read).ListPromptStates(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("list prompt states of engine session %s: %w", id, err)
	}
	return toPromptStates(rows), nil
}

// PromptStates returns the prompts of the engine session id that have a lifecycle state, as Store.PromptStates does. It
// reads the store file as Snapshot does, and returns an error matching ErrUnavailable when the file is missing or the
// database is busy.
func (r *Reader) PromptStates(ctx context.Context, id string) ([]PromptState, error) {
	db, closeDB, err := r.database(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := sqlcgen.New(db).ListPromptStates(ctx, id)
	if closeErr := closeDB(); closeErr != nil {
		err = errors.Join(err, fmt.Errorf("close store reader: %w", closeErr))
	}
	if err != nil {
		if unavailable(err) {
			return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
		}
		return nil, fmt.Errorf("list prompt states of engine session %s: %w", id, err)
	}
	return toPromptStates(rows), nil
}

// PromptWrite is an engine prompt as it was sent: the write id it was sent under, its text and its sender, "" when it
// carried none.
type PromptWrite struct {
	WriteID string
	Text    string
	Sender  string
}

// PromptWrite returns the prompt of the engine session id that carries promptID: the first engine_prompt event of the
// session with that prompt id. It reports false with no error when the session has no such prompt. It reads the
// writer's database, as EnginePromptSent does.
func (s *Store) PromptWrite(ctx context.Context, id, promptID string) (PromptWrite, bool, error) {
	row, err := sqlcgen.New(s.read).GetPromptWrite(ctx, sqlcgen.GetPromptWriteParams{SessionID: id, PromptID: promptID})
	if errors.Is(err, sql.ErrNoRows) {
		return PromptWrite{}, false, nil
	}
	if err != nil {
		return PromptWrite{}, false, fmt.Errorf("read prompt %s of engine session %s: %w", promptID, id, err)
	}
	return PromptWrite{WriteID: row.WriteID, Text: row.Text, Sender: row.Sender}, true, nil
}

// WritePrompt is an engine prompt of a session as PromptsOfWrites reads it: the write id it was sent under, its prompt
// id, its text and its sender. PromptID and Sender are "" when the prompt carried none.
type WritePrompt struct {
	WriteID  string
	PromptID string
	Text     string
	Sender   string
}

// PromptsOfWrites returns the engine_prompt events of the engine session id whose write id is one of writeIDs, in the
// order they were sent. A write id that no prompt of the session carries is skipped, and an empty writeIDs returns
// none. It reads the writer's database, as EnginePromptSent does.
func (s *Store) PromptsOfWrites(ctx context.Context, id string, writeIDs []string) ([]WritePrompt, error) {
	if len(writeIDs) == 0 {
		return nil, nil
	}
	list, err := json.Marshal(writeIDs)
	if err != nil {
		return nil, fmt.Errorf("encode write ids of engine session %s: %w", id, err)
	}
	rows, err := sqlcgen.New(s.read).ListPromptsOfWrites(ctx, sqlcgen.ListPromptsOfWritesParams{
		ID: id, WriteIds: string(list),
	})
	if err != nil {
		return nil, fmt.Errorf("list prompts of writes of engine session %s: %w", id, err)
	}
	out := make([]WritePrompt, 0, len(rows))
	for _, row := range rows {
		out = append(out, WritePrompt{WriteID: row.WriteID, PromptID: row.PromptID, Text: row.Text, Sender: row.Sender})
	}
	return out, nil
}

// toPromptStates converts the rows a query read, in their order.
func toPromptStates(rows []sqlcgen.ListPromptStatesRow) []PromptState {
	states := make([]PromptState, 0, len(rows))
	for _, row := range rows {
		states = append(states, PromptState{
			PromptID: row.PromptID, Text: row.Text, Sender: row.Sender, State: row.State,
		})
	}
	return states
}
