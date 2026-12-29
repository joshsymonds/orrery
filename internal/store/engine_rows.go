package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// EngineRow is one headless engine session row, copied from its sessions columns. Tracked is set when the row's
// consumed offset is not NULL, that is, when an EngineLaunch has tracked it and no EngineUntrack has since, while its holder
// is held to exist. Consumed, ReplayFrom, Background, Awaited
// and TurnOutput are the re-adoption state the row holds. Host is the orrery name of the host the session runs on, or
// "" when none is named. Held is set while the row's working state is held by a background task, with no turn running
// (see EngineChanges). LatestReply is the text of the newest reply of the session's main conversation, "" when it has
// none. Harness and Effort are the launch choices; Model follows any later model change. Empty Harness means Claude.
// NativeThread is a native harness's resume id and ledger key. Only ClaudeSession is used for Claude routing.
type EngineRow struct {
	Harness         string
	Model           string
	Effort          string
	ID              string
	Dir             string
	State           string
	Question        string
	ClaudeSession   string
	NativeThread    string
	Reason          string
	Kind            string
	Host            string
	PlacementReason string
	Tracked         bool
	Consumed        int64
	ReplayFrom      int64
	Background      bool
	Awaited         bool
	TurnOutput      string
	Held            bool
	LatestReply     string
}

// HolderPrompt is a prompt sent to an engine session that its holder has not yet consumed: the prompt's write id
// and text.
type HolderPrompt struct {
	EventID string
	WriteID string
	Text    string
}

// OwedPrompt is an owner message an engine session is owed, as OwedPrompts lists it: its write id, its prompt id,
// "" when it carries none, and its text.
type OwedPrompt struct {
	WriteID  string
	PromptID string
	Text     string
}

// OwedPrompts returns the owner messages the engine session id is owed, oldest first. A message is owed when its
// newest state is queued and no stored engine_turn_ended answers it: a turn end answers a message when its answered
// column lists the write id, or when its answered column is NULL and it has a greater seq. prompts_from plays no part,
// so a message queued before a launch is still owed. A step session is owed nothing. It returns none for an id that
// names no engine session. It reads the writer's database, as EnginePromptSent does.
func (s *Store) OwedPrompts(ctx context.Context, id string) ([]OwedPrompt, error) {
	rows, err := sqlcgen.New(s.read).ListOwedPrompts(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("list owed prompts of engine session %s: %w", id, err)
	}
	out := make([]OwedPrompt, 0, len(rows))
	for _, row := range rows {
		out = append(out, OwedPrompt{WriteID: row.WriteID, PromptID: row.PromptID, Text: row.Text})
	}
	return out, nil
}

// HolderPrompts returns the prompts sent to an engine session after its launch, in seq order, with the prompts the
// launch carried. Each is an engine_prompt event that carries a write id and is either above the session's
// prompts_from or named by its carried list, so each is listed once. It returns none for an id that names no engine
// session. Discarded and canceled writes must never be replayed.
func (s *Store) HolderPrompts(ctx context.Context, id string) ([]HolderPrompt, error) {
	return s.holderPrompts(ctx, id, false)
}

// LaunchPrompts includes writes discarded while settling a lost holder. Recovery
// needs the original opener and the last resume attempt even after settlement.
// These records are evidence only. Use HolderPrompts for replay.
func (s *Store) LaunchPrompts(ctx context.Context, id string) ([]HolderPrompt, error) {
	return s.holderPrompts(ctx, id, true)
}

func (s *Store) holderPrompts(ctx context.Context, id string, discarded bool) ([]HolderPrompt, error) {
	rows, err := sqlcgen.New(s.read).ListHolderPrompts(ctx, sqlcgen.ListHolderPromptsParams{
		ID: id, IncludeDiscarded: discarded,
	})
	if err != nil {
		return nil, fmt.Errorf("list holder prompts of engine session %s: %w", id, err)
	}
	out := make([]HolderPrompt, 0, len(rows))
	for _, row := range rows {
		out = append(out, HolderPrompt{WriteID: row.WriteID, Text: row.Text, EventID: row.EventID})
	}
	return out, nil
}

// HolderPromptsUnanswered returns how many prompts were written to an engine session's holder that no later turn end
// answers: the engine_prompt events that carry a write id and are above the session's prompts_from or named by its
// carried list, and that no engine_turn_ended with a greater seq answers. A turn end answers a prompt when its answered
// column lists the prompt's write id, and a turn end with a NULL answered column, stored before the column existed,
// answers every earlier prompt. A non-nil written restricts the count to those write IDs. A nil slice counts all
// unanswered prompts, including ones still waiting for transmission.
func (s *Store) HolderPromptsUnanswered(ctx context.Context, id string, written []string) (int, error) {
	count, err := sqlcgen.New(s.read).CountHolderPromptsUnanswered(ctx, sqlcgen.CountHolderPromptsUnansweredParams{
		ID: id, Written: written,
	})
	if err != nil {
		return 0, fmt.Errorf("count holder prompts no turn end answers of engine session %s: %w", id, err)
	}
	return int(count), nil
}

// TurnCall is a main-conversation tool call whose block a session stored: the call's tool use id, and the time its block
// was stored.
type TurnCall struct {
	ToolUseID string
	At        time.Time
}

// TurnRequest is a request a session stored that its host did not refuse: its request id, the tool use id it waits on,
// and the time it was stored.
type TurnRequest struct {
	RequestID string
	ToolUseID string
	At        time.Time
}

// TurnBlocking is what the events of an engine session since its newest engine_turn_ended hold for the blocking of the
// turn that runs: the main-conversation tool calls whose blocks are stored, the requests it stored that its host did not
// refuse, and the tool use ids of the calls that have an engine_call_long stored. Each list is in seq order.
type TurnBlocking struct {
	Calls    []TurnCall
	Requests []TurnRequest
	Long     []string
}

// StoredBlocking returns the blocking state of the turn that engine session id runs, as its events since its newest
// engine_turn_ended hold it (see TurnBlocking). It returns an empty state for an id that names no engine session.
func (s *Store) StoredBlocking(ctx context.Context, id string) (TurnBlocking, error) {
	queries := sqlcgen.New(s.read)
	blocks, err := queries.ListTurnCallBlocks(ctx, id)
	if err != nil {
		return TurnBlocking{}, fmt.Errorf("list tool call blocks of engine session %s: %w", id, err)
	}
	requests, err := queries.ListTurnRequests(ctx, id)
	if err != nil {
		return TurnBlocking{}, fmt.Errorf("list requests of engine session %s: %w", id, err)
	}
	longs, err := queries.ListTurnCallLongs(ctx, id)
	if err != nil {
		return TurnBlocking{}, fmt.Errorf("list long calls of engine session %s: %w", id, err)
	}
	var state TurnBlocking
	for _, block := range blocks {
		state.Calls = append(state.Calls, TurnCall{ToolUseID: block.ToolUseID, At: time.Unix(block.At, 0)})
	}
	for _, request := range requests {
		state.Requests = append(state.Requests, TurnRequest{
			RequestID: request.RequestID, ToolUseID: request.ToolUseID, At: time.Unix(request.At, 0),
		})
	}
	state.Long = longs
	return state, nil
}

// EngineSessions returns every engine and step session row, ordered by id.
func (s *Store) EngineSessions(ctx context.Context) ([]EngineRow, error) {
	rows, err := sqlcgen.New(s.read).ListEngineSessions(ctx)
	if err != nil {
		return nil, fmt.Errorf("list engine sessions: %w", err)
	}
	out := make([]EngineRow, 0, len(rows))
	for _, row := range rows {
		out = append(out, toEngineRow(row))
	}
	return out, nil
}

// EngineSession returns the engine session row with id. It returns an error matching ErrNoEngineSession when no
// engine row has that id.
func (s *Store) EngineSession(ctx context.Context, id string) (EngineRow, error) {
	row, err := sqlcgen.New(s.read).GetPlacedEngineSession(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return EngineRow{}, fmt.Errorf("engine session %s: %w", id, ErrNoEngineSession)
	}
	if err != nil {
		return EngineRow{}, fmt.Errorf("get engine session %s: %w", id, err)
	}
	return toEngineRow(row), nil
}

// EngineTextSessions returns the ids of the engine sessions that hold at least one unfinished engine text block,
// each id once. A session with no unfinished text is absent from the map.
func (s *Store) EngineTextSessions(ctx context.Context) (map[string]bool, error) {
	rows, err := sqlcgen.New(s.read).ListUnfinishedEngineText(ctx)
	if err != nil {
		return nil, fmt.Errorf("list engine sessions with unfinished text: %w", err)
	}
	out := make(map[string]bool)
	for _, row := range rows {
		out[row.SessionID] = true
	}
	return out, nil
}

// QuietSessions returns the ids of the headless engine sessions that the owner's Interrupt left quiet and that no owner
// Say or engine resume has cleared since: each whose newest engine_interrupt has a higher seq than its newest
// engine_prompt sent by the owner or by the engine, or that holds an engine_interrupt and no such prompt at all. A step
// session is never listed. The ids are in id order.
func (s *Store) QuietSessions(ctx context.Context) ([]string, error) {
	ids, err := sqlcgen.New(s.read).ListQuietSessions(ctx)
	if err != nil {
		return nil, fmt.Errorf("list quiet engine sessions: %w", err)
	}
	return ids, nil
}

func toEngineRow(row sqlcgen.PlacedSession) EngineRow {
	return EngineRow{
		Harness: row.Harness, Model: row.Model, Effort: row.Effort, NativeThread: row.NativeThread,
		ID: row.ID, Dir: row.Dir, State: row.State, Question: row.Question,
		ClaudeSession: row.ClaudeSession, Reason: row.Reason, Kind: row.Kind, Host: row.Host,
		PlacementReason: row.PlacementReason,
		Tracked:         row.Consumed.Valid, Consumed: row.Consumed.Int64, ReplayFrom: row.ReplayFrom,
		Background: row.Background, Awaited: row.Awaited, TurnOutput: row.TurnOutput, Held: row.Held,
		LatestReply: row.LatestReply,
	}
}
