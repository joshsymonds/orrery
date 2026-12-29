package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
)

// BridgeFrame is the node adapter's held output. Every frame is self-contained,
// so reconnects replay the same events without restarting the provider or MCP.
type BridgeFrame struct {
	Ready     *Started   `json:"ready,omitempty"`
	Failure   string     `json:"failure,omitempty"`
	Lifecycle *Lifecycle `json:"lifecycle,omitempty"`
	Text      *TextDelta `json:"text,omitempty"`
	Block     *Block     `json:"block,omitempty"`
	End       *TurnEnded `json:"end,omitempty"`
	Usage     *TurnUsage `json:"usage,omitempty"`
}

// TurnUsage contains disjoint token counts for one provider completion.
// Reasoning is a subset of output. ID is stable across holder replay.
type TurnUsage struct {
	MissingInput     bool   `json:"missingInput,omitempty"`
	MissingOutput    bool   `json:"missingOutput,omitempty"`
	MissingRead      bool   `json:"missingRead,omitempty"`
	MissingWrite     bool   `json:"missingWrite,omitempty"`
	MissingReasoning bool   `json:"missingReasoning,omitempty"`
	Turn             string `json:"turn,omitempty"`
	WriteID          string `json:"writeId,omitempty"`
	Thread           string `json:"thread"`
	ID               string `json:"id"`
	Model            string `json:"model"`
	Input            int64  `json:"input"`
	CacheRead        int64  `json:"cacheRead"`
	CacheWrite       int64  `json:"cacheWrite"`
	Output           int64  `json:"output"`
	Reasoning        int64  `json:"reasoning"`
}

func (TurnUsage) isEvent() {}

func (s *Session) translate(raw []byte) []Event {
	if !s.bridge {
		return s.translator.translate(raw)
	}
	var f BridgeFrame
	if err := json.Unmarshal(raw, &f); err != nil {
		return unknownLine(nil, err)
	}
	switch {
	case f.Ready != nil:
		return []Event{*f.Ready}
	case f.Lifecycle != nil:
		return []Event{*f.Lifecycle}
	case f.Text != nil:
		return []Event{*f.Text}
	case f.Block != nil:
		return []Event{*f.Block}
	case f.End != nil:
		return []Event{*f.End}
	case f.Usage != nil:
		return []Event{*f.Usage}
	case f.Failure != "":
		return []Event{AssistantError{Error: f.Failure}}
	default:
		return nil // control receipt
	}
}

// NewBridge waits for confirmed provider setup before the first prompt is written.
func NewBridge(ctx context.Context, p Process) (*Session, error) {
	s := newSession(p, nil)
	s.bridge = true
	select {
	case raw, ok := <-s.transport.Lines():
		var f BridgeFrame
		if ok && json.Unmarshal(raw, &f) == nil && f.Ready != nil && f.Ready.SessionID != "" {
			go func() {
				end := int64(len(raw) + 1)
				s.send(Line{End: end, Events: []Event{*f.Ready}})
				s.run(end)
			}()
			return s, nil
		}
		if f.Failure == "" {
			f.Failure = "provider adapter ended before startup"
		}
		return nil, errors.Join(fmt.Errorf("provider startup: %s", f.Failure), terminate(p, s.transport, false))
	case <-ctx.Done():
		return nil, errors.Join(ctx.Err(), terminate(p, s.transport, false))
	}
}

// BridgeBusy reports whether another prompt could shield a running turn
// from interruption. Until a start advertises targeted interrupts, allow
// only one unanswered write at the bridge, including across reattachment.
func (a *Attached) BridgeBusy() bool {
	s, ok := a.Driver.(*Session)
	if !ok || !s.bridge {
		return false
	}
	u := s.unanswered
	u.mu.Lock()
	defer u.mu.Unlock()
	return !u.targetedInterrupt && u.atBridge() > 0
}
