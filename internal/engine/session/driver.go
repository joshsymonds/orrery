package session

import (
	"context"
	"encoding/json"
)

// Driver runs one conversation on a held process. The holder, not the provider, owns write
// deduplication. A driver preserves write IDs across reconnects, and must never issue a new
// turn merely because a replay contains a submitted prompt. Every output line advances the
// cursor, even when it carries no events. Stop terminates; Detach leaves the process running.
type Driver interface {
	Lines() <-chan Line
	Applied(writeID string) bool
	ExpectPrompt(writeID string)
	DropPrompt(writeID string)
	Prompt(writeID, text string) error
	UnansweredPrompts() int
	Interrupt() error
	CancelQueued(ctx context.Context, writeID string) (bool, error)
	InterruptCancelQueued(ctx context.Context) ([]string, error)
	AnswerQuestion(requestID, answer string) error
	Allow(requestID string, updatedInput json.RawMessage) error
	Deny(requestID, message string) error
	DenyEvent(request Request, message string) error
	SetReplayFrom(offset int64)
	StoreConsumed(consumed, replayFrom int64)
	Detach() error
	Stop() error
}

var _ Driver = (*Session)(nil)

// Applied reports a write already present when the process was attached.
func (s *Session) Applied(writeID string) bool { return s.written[writeID] }

// Attached binds the running driver to its harness. A role file change must never change the
// protocol of a live process or reinterpret a saved thread in a different harness.
type Attached struct {
	Driver
	Harness string
}

// Usage is a cumulative provider reading for a thread. Replayed readings are not new spend.
// InputTokens includes CachedTokens, and OutputTokens includes ReasoningTokens.
type Usage struct {
	ThreadID        string
	TurnID          string
	Model           string
	InputTokens     int64
	CachedTokens    int64
	OutputTokens    int64
	ReasoningTokens int64
}

func (Usage) isEvent() {}

// ToolAction describes what a native tool did independently of its display name.
type ToolAction string

// Tool actions used to interpret native calls without changing their names.
const (
	ActionCommand ToolAction = "command"
	ActionEdit    ToolAction = "edit"
	ActionMCP     ToolAction = "mcp"
)
