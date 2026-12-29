package session

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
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
	// InterruptTurn sends only for a current turn containing one of writes.
	// A mismatch returns false and must never arm a later interrupt.
	InterruptTurn(writes []string) (bool, error)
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

// QuotaKey is an opaque provider-verified scope at event time. Empty means unknown, including on replay.
// Never put a raw provider ID, label, credential or credential fingerprint here.
type QuotaKey string

// CodexQuotaKey binds a verified login AND workspace. Quoting frames each input independently.
func CodexQuotaKey(login, workspace string) QuotaKey {
	if login == "" || workspace == "" {
		return ""
	}
	scope := fmt.Sprintf("orrery:quota:codex:v1:%q:%q", login, workspace)
	return QuotaKey(fmt.Sprintf("quota:%x", sha256.Sum256([]byte(scope))))
}

// Usage is a cumulative provider reading for a thread. Replayed readings are not new spend.
// InputTokens includes CachedTokens, and OutputTokens includes ReasoningTokens.
type Usage struct {
	MissingInput, MissingCached, MissingOutput, MissingReasoning bool
	QuotaKey                                                     QuotaKey
	ThreadID                                                     string
	TurnID                                                       string
	Model                                                        string
	InputTokens                                                  int64
	CachedTokens                                                 int64
	OutputTokens                                                 int64
	ReasoningTokens                                              int64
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
