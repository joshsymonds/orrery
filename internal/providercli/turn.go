package providercli

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/roles"
)

const (
	textField     = "text"
	completed     = "completed"
	assistantRole = "assistant"
	itemCompleted = "item/completed"
)

func (b *bridge) lifecycle(id string, state session.LifecycleState) error {
	return b.emit(session.BridgeFrame{Lifecycle: &session.Lifecycle{
		CommandUUID: id, State: state, TargetedInterrupt: state == session.LifecycleStarted,
	}})
}

func (b *bridge) handle(c command) error {
	if c.Type == "user" {
		if c.UUID == "" || len(c.Message.Content) != 1 {
			return errors.New("invalid prompt")
		}
		b.pending = append(b.pending, c)
		if b.active != "" {
			return b.lifecycle(c.UUID, session.LifecycleQueued)
		}
		return b.next()
	}
	return b.control(c)
}

func (b *bridge) control(c command) error {
	var cancelled []string
	var reply any
	switch c.Request.Subtype {
	case "interrupt":
		// finish can start the next prompt before a buffered control reaches us.
		if target := c.Request.MessageUUID; target != "" && target != b.active {
			break
		}
		if err := b.stopActive(); err != nil {
			return err
		}
		if c.Request.CancelQueued {
			for _, p := range b.pending {
				cancelled = append(cancelled, p.UUID)
			}
			b.pending = nil
		}
		reply = cancelled
	case "cancel_async_message":
		for i, p := range b.pending {
			if p.UUID == c.Request.MessageUUID {
				cancelled = append(cancelled, p.UUID)
				b.pending = slices.Delete(b.pending, i, i+1)
				break
			}
		}
		reply = len(cancelled) > 0
	default:
		return nil
	}
	for _, id := range cancelled {
		if err := b.lifecycle(id, session.LifecycleCancelled); err != nil {
			return err
		}
	}
	return b.emit(
		obj{
			"type":     "control_response",
			"response": obj{"subtype": "success", "request_id": c.RequestID, "response": obj{"cancelled": reply}},
		},
	)
}

func (b *bridge) stopActive() error {
	if b.active == "" || b.cancel {
		return nil
	}
	b.cancel = true
	return b.interrupt()
}

func (b *bridge) interrupt() error {
	if b.Harness == roles.HarnessAntigravity {
		return b.rpc(nil, "session/cancel", obj{sessionKey: b.thread})
	}
	if b.turn == "" {
		return nil
	} // the turn/start receipt supplies the ID
	return b.rpc(
		interruptRequest,
		"turn/interrupt",
		obj{sessionKey: b.thread, "turnId": b.turn, commandKey: commandID()},
	)
}

func (b *bridge) next() error {
	if len(b.pending) == 0 {
		return nil
	}
	c := b.pending[0]
	b.pending = b.pending[1:]
	b.active, b.cancel, b.turn = c.UUID, false, ""
	b.answer.Reset()
	b.message = ""
	b.seq = 0
	if err := b.lifecycle(c.UUID, session.LifecycleStarted); err != nil {
		return err
	}
	text := c.Message.Content[0].Text
	if b.Schema != "" {
		text += "\n\nReturn only a JSON object matching this schema, without Markdown or commentary. Orrery validates the result.\n" + b.Schema
	}
	input := []obj{{"type": textField, textField: text}}
	if b.Harness == roles.HarnessMuse {
		params := obj{commandKey: commandID(), sessionKey: b.thread, "input": input}
		if b.Effort != "" {
			params["reasoningEffort"] = b.Effort
		}
		return b.rpc(promptRequest, "turn/start", params)
	}
	return b.rpc(promptRequest, "session/prompt", obj{sessionKey: b.thread, "prompt": input})
}

func (b *bridge) finish(status string) error {
	if b.cancel {
		status = "interrupted"
	}
	text := strings.TrimSpace(b.answer.String())
	end := session.TurnEnded{Answered: []string{b.active}, Subtype: status, TerminalReason: status, Result: text}
	if status != completed {
		end.IsError = true
		end.Error = b.Harness + " turn " + status
	} else if b.Schema != "" && strings.HasPrefix(text, "{") && json.Valid([]byte(text)) {
		end.StructuredOutput = json.RawMessage(text)
	}
	if err := b.lifecycle(b.active, session.LifecycleCompleted); err != nil {
		return err
	}
	if err := b.emit(session.BridgeFrame{End: &end}); err != nil {
		return err
	}
	b.active = ""
	return b.next()
}

func (b *bridge) block(v session.Block) error { return b.emit(session.BridgeFrame{Block: &v}) }
func (b *bridge) delta(id, text string) error {
	return b.emit(session.BridgeFrame{Text: &session.TextDelta{MessageID: id, Text: text}})
}

func (b *bridge) tool(id, name, kind string, input, output json.RawMessage, done, failed bool) error {
	if id == "" {
		return nil
	}
	if _, ok := b.tools[id]; !ok {
		b.tools[id] = name
		action := session.ActionMCP
		switch kind {
		case "execute", "shell":
			action = session.ActionCommand
		case "edit", "write":
			action = session.ActionEdit
		}
		if len(input) == 0 {
			input = json.RawMessage("{}")
		}
		if err := b.block(
			session.Block{
				Kind:      session.BlockToolCall,
				Role:      assistantRole,
				MessageID: id,
				ToolUseID: id,
				Name:      name,
				Action:    action,
				Input:     input,
			},
		); err != nil {
			return err
		}
	}
	if done {
		delete(b.tools, id)
		if len(output) == 0 {
			output = json.RawMessage(`""`)
		}
		return b.block(
			session.Block{
				Kind:      session.BlockToolResult,
				Role:      "user",
				MessageID: id + "-result",
				ToolUseID: id,
				Content:   output,
				IsError:   failed,
			},
		)
	}
	return nil
}

func (b *bridge) event(msg packet) error {
	if len(msg.ID) > 0 && msg.Method != "" {
		return b.request(msg)
	}
	if b.active == "" {
		return nil
	}
	if len(msg.ID) > 0 {
		return b.reply(msg)
	}
	if b.Harness == roles.HarnessMuse {
		return b.museEvent(msg)
	}
	return b.googleEvent(msg)
}

func (b *bridge) reply(msg packet) error {
	if string(msg.ID) == fmt.Sprint(interruptRequest) {
		if msg.Error != nil && b.cancel {
			return errors.New("interruption refused by Muse")
		}
		return nil
	}
	if string(msg.ID) != fmt.Sprint(promptRequest) {
		return errors.New("unexpected provider reply")
	}
	if msg.Error != nil {
		return b.finish(fmt.Sprintf("failed (provider error %d)", msg.Error.Code))
	}
	if b.Harness == roles.HarnessMuse {
		var r struct {
			TurnID string `json:"turnId"`
		}
		if json.Unmarshal(msg.Result, &r) != nil || r.TurnID == "" {
			return errors.New("missing Muse turn ID")
		}
		b.turn = r.TurnID
		if b.cancel {
			return b.interrupt()
		}
		return nil
	}
	return b.googleResult(msg.Result)
}

func (b *bridge) googleEvent(msg packet) error {
	if msg.Method != "session/update" {
		return nil
	}
	var p struct {
		SessionID string `json:"sessionId"`
		Update    struct {
			SessionUpdate string          `json:"sessionUpdate"`
			ToolCallID    string          `json:"toolCallId"`
			Title         string          `json:"title"`
			Status        string          `json:"status"`
			Kind          string          `json:"kind"`
			RawInput      json.RawMessage `json:"rawInput"`
			RawOutput     json.RawMessage `json:"rawOutput"`
			Content       json.RawMessage `json:"content"`
		} `json:"update"`
	}
	if err := json.Unmarshal(msg.Params, &p); err != nil {
		return fmt.Errorf("decode provider event: %w", err)
	}
	if p.SessionID != b.thread {
		return nil
	}
	u := p.Update
	switch u.SessionUpdate {
	case "agent_message_chunk":
		var part struct {
			Text string `json:"text"`
		}
		if err := json.Unmarshal(u.Content, &part); err != nil {
			return fmt.Errorf("decode provider event: %w", err)
		}
		if b.message == "" {
			b.message = fmt.Sprintf("%s-%d", b.active, b.seq)
			b.answer.Reset()
		}
		b.answer.WriteString(part.Text)
		return b.delta(b.message, part.Text)
	case "tool_call", "tool_call_update":
		if err := b.flushGoogle(); err != nil {
			return err
		}
		if len(u.RawOutput) == 0 {
			u.RawOutput = u.Content
		}
		return b.tool(
			u.ToolCallID,
			u.Title,
			u.Kind,
			u.RawInput,
			u.RawOutput,
			u.Status == completed || u.Status == "failed",
			u.Status == "failed",
		)
	}
	return nil
}

func (b *bridge) flushGoogle() error {
	if b.message == "" {
		return nil
	}
	id := b.message
	b.message = ""
	b.seq++
	return b.block(session.Block{MessageID: id, Kind: session.BlockText, Role: assistantRole, Text: b.answer.String()})
}

func (b *bridge) googleResult(raw json.RawMessage) error {
	var r struct {
		StopReason string `json:"stopReason"`
		Usage      *struct {
			InputTokens       *int64 `json:"inputTokens"`
			OutputTokens      *int64 `json:"outputTokens"`
			CachedReadTokens  *int64 `json:"cachedReadTokens"`
			CachedWriteTokens *int64 `json:"cachedWriteTokens"`
			ThoughtTokens     *int64 `json:"thoughtTokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		return fmt.Errorf("decode provider event: %w", err)
	}
	if err := b.flushGoogle(); err != nil {
		return err
	}
	if u := r.Usage; u != nil {
		if err := b.emit(
			session.BridgeFrame{Usage: &session.TurnUsage{
				WriteID:          b.active,
				MissingInput:     u.InputTokens == nil,
				MissingOutput:    u.OutputTokens == nil,
				MissingRead:      u.CachedReadTokens == nil,
				MissingWrite:     u.CachedWriteTokens == nil,
				MissingReasoning: u.ThoughtTokens == nil,
				ID:               b.active,
				Thread:           b.thread,
				Model:            b.model,
				Input:            countValue(u.InputTokens),
				Output:           countValue(u.OutputTokens),
				CacheRead:        countValue(u.CachedReadTokens),
				CacheWrite:       countValue(u.CachedWriteTokens),
				Reasoning:        countValue(u.ThoughtTokens),
			}},
		); err != nil {
			return err
		}
	}
	if r.StopReason == "end_turn" {
		return b.finish(completed)
	}
	return b.finish(r.StopReason)
}

// Some session notifications omit the turn, item notifications can carry it twice.
func (b *bridge) sameTurn(id string) bool { return id == "" || id == b.turn }

func (b *bridge) museEvent(msg packet) error {
	var p struct {
		SessionID  string   `json:"sessionId"`
		TurnID     string   `json:"turnId"`
		ItemID     string   `json:"itemId"`
		Delta      string   `json:"delta"`
		Field      string   `json:"field"`
		Terminal   string   `json:"terminal"`
		ModelID    string   `json:"modelId"`
		ViewCursor string   `json:"viewCursor"`
		Item       museItem `json:"item"`
		Usage      *struct {
			InputTokens      *int64 `json:"inputTokens"`
			OutputTokens     *int64 `json:"outputTokens"`
			CachedTokens     *int64 `json:"cachedTokens"`
			CacheReadTokens  *int64 `json:"cacheReadTokens"`
			CacheWriteTokens *int64 `json:"cacheWriteTokens"`
			ReasoningTokens  *int64 `json:"reasoningTokens"`
		} `json:"usage"`
	}
	switch msg.Method {
	case "item/started", itemCompleted, "item/delta", "turn/completed", "session/tokenUsage":
	default:
		return nil
	}
	if err := json.Unmarshal(msg.Params, &p); err != nil {
		return fmt.Errorf("decode provider event: %w", err)
	}
	i := p.Item
	if p.SessionID != b.thread || !b.sameTurn(p.TurnID) || !b.sameTurn(i.TurnID) {
		return nil
	}
	switch msg.Method {
	case "item/delta":
		if p.Field == textField && p.ItemID == b.message {
			return b.delta(p.ItemID, p.Delta)
		}
	case "item/started", itemCompleted:
		return b.museItem(i, msg.Method == itemCompleted)
	case "session/tokenUsage":
		if u := p.Usage; u != nil {
			p.ModelID = cmp.Or(p.ModelID, b.model)
			cached := max(countValue(u.CacheReadTokens), countValue(u.CachedTokens))
			input := int64(0)
			if u.InputTokens != nil {
				input = *u.InputTokens - cached - countValue(u.CacheWriteTokens)
			}
			return b.emit(
				session.BridgeFrame{Usage: &session.TurnUsage{
					Thread:           b.thread,
					Turn:             b.turn,
					WriteID:          b.active,
					MissingInput:     u.InputTokens == nil,
					MissingOutput:    u.OutputTokens == nil,
					MissingRead:      u.CacheReadTokens == nil && u.CachedTokens == nil,
					MissingWrite:     u.CacheWriteTokens == nil,
					MissingReasoning: u.ReasoningTokens == nil,
					ID:               b.active + ":" + p.ViewCursor,
					Model:            p.ModelID,
					Input:            input,
					CacheRead:        cached,
					CacheWrite:       countValue(u.CacheWriteTokens),
					Output:           countValue(u.OutputTokens),
					Reasoning:        countValue(u.ReasoningTokens),
				}},
			)
		}
	case "turn/completed":
		return b.finish(p.Terminal)
	}
	return nil
}

type museItem struct {
	Kind          string          `json:"kind"`
	ItemID        string          `json:"itemId"`
	TurnID        string          `json:"turnId"`
	Text          string          `json:"text"`
	Tool          string          `json:"tool"`
	Status        string          `json:"status"`
	Input         json.RawMessage `json:"input"`
	Arguments     json.RawMessage `json:"arguments"`
	VisibleOutput json.RawMessage `json:"visibleOutput"`
}

func (b *bridge) museItem(i museItem, done bool) error {
	switch i.Kind {
	case "agentMessage":
		b.message = i.ItemID
		if done {
			b.answer.Reset()
			b.answer.WriteString(i.Text)
			return b.block(
				session.Block{Kind: session.BlockText, MessageID: i.ItemID, Role: assistantRole, Text: i.Text},
			)
		}
	case "toolCall":
		if len(i.Input) == 0 {
			i.Input = i.Arguments
		}
		return b.tool(i.ItemID, i.Tool, i.Tool, i.Input, i.VisibleOutput, done, i.Status != completed)
	}

	return nil
}

func countValue(n *int64) int64 {
	if n != nil {
		return *n
	}
	return 0
}
