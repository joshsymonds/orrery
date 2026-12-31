package codex

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/joshsymonds/vada/internal/engine/session"
)

const (
	agentMessage     = "agentMessage"
	assistant        = "assistant"
	commandExecution = "commandExecution"
	fileChange       = "fileChange"
	statusCompleted  = "completed"
	statusRejected   = "rejected"
)

type notification struct {
	ThreadID   string          `json:"threadId"`
	TurnID     string          `json:"turnId"`
	Turn       wireTurn        `json:"turn"`
	ItemID     string          `json:"itemId"`
	Item       item            `json:"item"`
	RequestID  json.RawMessage `json:"requestId"`
	Delta      string          `json:"delta"`
	Message    string          `json:"message"`
	Error      turnError       `json:"error"`
	WillRetry  bool            `json:"willRetry"`
	ToModel    string          `json:"toModel"`
	TokenUsage tokenUsage      `json:"tokenUsage"`
	RateLimits rateLimits      `json:"rateLimits"`
}

type tokenUsage struct {
	Total struct {
		Input     *int64 `json:"inputTokens"`
		Cached    *int64 `json:"cachedInputTokens"`
		Output    *int64 `json:"outputTokens"`
		Reasoning *int64 `json:"reasoningOutputTokens"`
	} `json:"total"`
}

type rateLimits struct {
	Primary    *window `json:"primary"`
	Secondary  *window `json:"secondary"`
	Reached    string  `json:"rateLimitReachedType"`
	Spend      *bool   `json:"spendControlReached"`
	Individual *window `json:"individualLimit"`
}

type window struct {
	Used     *float64 `json:"usedPercent"`
	Minutes  int64    `json:"windowDurationMins"`
	ResetsAt int64    `json:"resetsAt"`
}

func (d *Driver) notification(msg envelope, raw []byte) []session.Event {
	var note notification
	if err := json.Unmarshal(msg.Params, &note); err != nil {
		if msg.isObservation() {
			return unknown(nil, fmt.Errorf("codex: invalid %s", msg.Method))
		}
		return unknown(raw, fmt.Errorf("codex: %s: %w", msg.Method, err))
	}
	if d.thread != "" && note.ThreadID != "" && note.ThreadID != d.thread {
		return nil
	}
	switch msg.Method {
	case "turn/started":
		if note.Turn.ID == "" {
			return unknown(raw, fmt.Errorf("codex: %s without a turn id", msg.Method))
		}
		d.state(note.Turn.ID)
		return d.activate(note.Turn.ID)
	case "turn/completed":
		if !d.validEnd(note.Turn) {
			return unknown(
				raw,
				fmt.Errorf("codex: unexpected completion for turn %q (%s)", note.Turn.ID, note.Turn.Status),
			)
		}
		return d.finish(note.Turn)
	case "item/agentMessage/delta":
		d.turns[note.TurnID].stream(note.ItemID)
		return []session.Event{session.TextDelta{MessageID: note.ItemID, Text: note.Delta}}
	case "item/reasoning/summaryTextDelta", "item/reasoning/textDelta":
		d.turns[note.TurnID].stream(note.ItemID)
		return []session.Event{session.ThinkingDelta{MessageID: note.ItemID, Text: note.Delta}}
	case "item/started", "item/completed":
		return d.itemEvents(note, msg.Method == "item/completed", raw)
	case "thread/compacted":
		return d.state(note.TurnID).compaction(raw)
	case "serverRequest/resolved":
		return d.resolved(requestID(note.RequestID))
	default:
		return d.report(msg, note, raw)
	}
}

func (d *Driver) report(msg envelope, note notification, raw []byte) []session.Event {
	switch msg.Method {
	case tokenUpdate:
		total := note.TokenUsage.Total
		model := d.model
		if d.cfg.Model == SolDaybreak && note.TurnID != d.reroutedTurn {
			model = SolModel
		}
		return []session.Event{
			session.Usage{
				MissingInput:     total.Input == nil,
				MissingCached:    total.Cached == nil,
				MissingOutput:    total.Output == nil,
				MissingReasoning: total.Reasoning == nil,
				QuotaKey:         msg.quotaKey(),
				ThreadID:         note.ThreadID,
				TurnID:           note.TurnID,
				Model:            model,
				InputTokens:      countValue(total.Input),
				CachedTokens:     countValue(total.Cached),
				OutputTokens:     countValue(total.Output),
				ReasoningTokens:  countValue(total.Reasoning),
			},
		}
	case limitUpdate:
		return note.limits(msg.quotaKey())
	case "model/rerouted":
		if note.ToModel == "" || d.thread == "" {
			return nil
		}
		// The program is an explicit per-turn choice. A provider notification
		// changes attribution for this turn only, never the saved selection.
		if d.cfg.Model == SolDaybreak {
			d.reroutedTurn, d.model = note.TurnID, note.ToModel
			return nil
		}
		if note.ToModel != d.model {
			d.model = note.ToModel
			return []session.Event{session.Started{SessionID: d.thread, Model: d.model}}
		}
	case "error":
		if note.WillRetry {
			return []session.Event{session.Notice{Kind: session.NoticeAPIRetry, Text: note.Error.Message, Line: raw}}
		}
		d.state(note.TurnID).failure = note.Error
		return []session.Event{
			note.Error.assistantError(),
			session.Notice{Kind: session.NoticeInformational, Text: note.Error.Message, Line: raw},
		}
	case "warning", "configWarning", "guardianWarning":
		return []session.Event{session.Notice{Kind: session.NoticeInformational, Text: note.Message, Line: raw}}
	}
	return nil
}

func (quota window) reading(slot string, reached bool) session.RateLimit {
	const percent, minute = 100, 60
	limit := session.RateLimit{Kind: "codex-" + slot, Slot: slot}
	if quota.Minutes > 0 && quota.Minutes <= math.MaxInt64/minute {
		limit.Kind += fmt.Sprintf("-%dm", quota.Minutes)
		limit.DurationSeconds = new(quota.Minutes * minute)
	}
	if quota.Used != nil && *quota.Used >= 0 && *quota.Used <= percent {
		limit.Utilization = new(*quota.Used / percent)
		// A full window can still serve requests on credits. Only an explicit
		// limit signal turns that measurement into a rejection.
		limit.Limited = new(reached && *quota.Used == percent)
		limit.Status = "allowed"
		if *limit.Limited {
			limit.Status = statusRejected
		}
	}
	if quota.ResetsAt > 0 {
		limit.ResetsAt = time.Unix(quota.ResetsAt, 0)
	}
	return limit
}

func (n notification) limits(key session.QuotaKey) []session.Event {
	var events []session.Event
	rejected := false
	if reached := n.RateLimits.Spend; reached != nil {
		// The backend's spend flag is authoritative: rounding can put the
		// displayed remaining percentage at zero below the actual cap.
		limit := session.RateLimit{Kind: "spend", Slot: "spend", QuotaKey: key, Status: "allowed", Limited: reached}
		if *reached {
			limit.Status = statusRejected
			rejected = true
		}
		if quota := n.RateLimits.Individual; quota != nil && quota.ResetsAt > 0 {
			limit.ResetsAt = time.Unix(quota.ResetsAt, 0)
		}
		events = append(events, limit)
	}
	for index, quota := range []*window{n.RateLimits.Primary, n.RateLimits.Secondary} {
		if quota == nil {
			continue
		}
		kind := "primary"
		if index > 0 {
			kind = "secondary"
		}
		limit := quota.reading(kind, n.RateLimits.Reached != "")
		limit.QuotaKey = key
		if limit.Utilization == nil && limit.DurationSeconds == nil && limit.ResetsAt.IsZero() {
			continue
		}
		rejected = rejected || limit.Status == statusRejected
		events = append(events, limit)
	}
	if !rejected && n.RateLimits.Reached != "" {
		events = append(events, session.RateLimit{
			Kind: n.RateLimits.Reached, Slot: n.RateLimits.Reached, QuotaKey: key,
			Status: statusRejected, Limited: new(true),
		})
	}
	return events
}

func (t *turn) compaction(raw []byte) []session.Event {
	if t.compacted {
		return nil
	}
	t.compacted = true
	return []session.Event{session.Notice{Kind: session.NoticeCompaction, Text: "context compacted", Line: raw}}
}

type item struct {
	Type      string          `json:"type"`
	ID        string          `json:"id"`
	ClientID  string          `json:"clientId"`
	Text      string          `json:"text"`
	Phase     string          `json:"phase"`
	Summary   []string        `json:"summary"`
	Content   json.RawMessage `json:"content"`
	Command   string          `json:"command"`
	Cwd       string          `json:"cwd"`
	Output    json.RawMessage `json:"aggregatedOutput"`
	ExitCode  int             `json:"exitCode"`
	Changes   []change        `json:"changes"`
	Server    string          `json:"server"`
	Tool      string          `json:"tool"`
	Arguments json.RawMessage `json:"arguments"`
	Result    json.RawMessage `json:"result"`
	Error     json.RawMessage `json:"error"`
	Status    string          `json:"status"`
}

type change struct {
	Path string `json:"path"`
	Diff string `json:"diff"`
	Kind struct {
		Type string `json:"type"`
	} `json:"kind"`
}

func (d *Driver) itemEvents(note notification, done bool, raw []byte) []session.Event {
	value := note.Item
	switch value.Type {
	case userMessage:
		var retired []session.Event
		if current := d.turns[note.TurnID]; current != nil && !done {
			retired = current.abandon()
		}
		return append(retired, d.accept(note.TurnID, value.ClientID)...)
	case agentMessage, "plan":
		if !done {
			return nil
		}
		if value.Type == agentMessage {
			current := d.state(note.TurnID)
			current.closeStream(value.ID)
			current.message(value)
		}
		return []session.Event{
			session.Block{Kind: session.BlockText, Role: assistant, MessageID: value.ID, Text: value.Text},
		}
	case "reasoning":
		if !done {
			return nil
		}
		if current := d.turns[note.TurnID]; current != nil {
			current.closeStream(value.ID)
		}
		return value.reasoning()
	case "contextCompaction":
		if done {
			return d.state(note.TurnID).compaction(raw)
		}
		return nil
	case commandExecution, fileChange, "mcpToolCall":
		return value.toolEvents(done)
	default:
		return unknown(raw, fmt.Errorf("codex: unrecognized item %q", value.Type))
	}
}

func (value item) reasoning() []session.Event {
	parts := value.Summary
	if len(parts) == 0 && len(value.Content) > 0 {
		if err := json.Unmarshal(value.Content, &parts); err != nil {
			return unknown(value.Content, fmt.Errorf("codex: reasoning: %w", err))
		}
	}
	return []session.Event{
		session.Block{
			Kind:      session.BlockThinking,
			Role:      assistant,
			MessageID: value.ID,
			Text:      strings.Join(parts, "\n"),
		},
	}
}

func (value item) toolEvents(done bool) []session.Event {
	call := session.Block{
		Role:      assistant,
		Kind:      session.BlockToolCall,
		MessageID: value.ID,
		ToolUseID: value.ID,
		Name:      value.Type,
	}
	result := session.Block{
		Role:      "user",
		Kind:      session.BlockToolResult,
		ToolUseID: value.ID,
		IsError:   value.Status != statusCompleted,
	}
	switch value.Type {
	case commandExecution:
		call.Action = session.ActionCommand
		call.Input = encode(object{"command": value.Command, "cwd": value.Cwd})
		result.Content = value.Output
		result.IsError = result.IsError || value.ExitCode != 0
	case fileChange:
		call.Action = session.ActionEdit
		call.Input = encode(object{"changes": value.Changes})
		result.Content = encode(value.Status)
		if done && !result.IsError {
			result.Added, result.Removed = edits(value.Changes)
		}
	case "mcpToolCall":
		call.Action = session.ActionMCP
		call.Name = value.Server + "." + value.Tool
		call.Input = value.Arguments
		result.Content = value.Result
		if len(value.Error) > 0 && string(value.Error) != "null" {
			result.IsError = true
			result.Content = value.Error
		}
	}
	if done {
		result.Action = call.Action
		result.Name = call.Name
		return []session.Event{result}
	}
	start := session.ToolCallStarted{Action: call.Action, MessageID: value.ID, ToolUseID: value.ID, Name: call.Name}
	return []session.Event{start, call}
}

func encode(value any) json.RawMessage {
	data, err := json.Marshal(value)
	if err != nil {
		return nil
	}
	return data
}

// Codex sends the full file for an addition or deletion, and a unified diff for an update.
func edits(changes []change) (added, removed int64) {
	for _, patch := range changes {
		for line := range strings.SplitAfterSeq(patch.Diff, "\n") {
			if line == "" {
				continue
			}
			switch patch.Kind.Type {
			case "add":
				added++
			case "delete":
				removed++
			case "update":
				if strings.HasPrefix(line, "+") && !strings.HasPrefix(line, "+++ ") {
					added++
				}
				if strings.HasPrefix(line, "-") && !strings.HasPrefix(line, "--- ") {
					removed++
				}
			}
		}
	}
	return added, removed
}

func countValue(n *int64) int64 {
	if n != nil {
		return *n
	}
	return 0
}
