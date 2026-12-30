package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/joshsymonds/vada/internal/engine/session"
	"github.com/joshsymonds/vada/internal/engine/transport"
)

const (
	startTurn = "start"
	steerTurn = "steer"
)

// A steer and the original prompt can be accepted by the same turn. JSON-RPC
// responses identify that turn even when item/completed omits the user item.
type turn struct {
	prompts   []string
	streaming []string
	answer    string
	final     bool
	failure   turnError
	compacted bool
}

// Codex can accept a steer while the interrupted answer is still streaming.
// The user item marks when that input actually enters the conversation.
// Retire only items still unfinished in this turn at that boundary.
func (t *turn) stream(id string) {
	if t != nil && id != "" && !slices.Contains(t.streaming, id) {
		t.streaming = append(t.streaming, id)
	}
}

func (t *turn) closeStream(id string) {
	if i := slices.Index(t.streaming, id); i >= 0 {
		t.streaming = slices.Delete(t.streaming, i, i+1)
	}
}

func (t *turn) abandon() []session.Event {
	events := make([]session.Event, 0, len(t.streaming))
	for _, id := range t.streaming {
		events = append(events, session.TextAbandoned{MessageID: id})
	}
	t.streaming = nil
	return events
}

type turnError struct {
	Message string          `json:"message"`
	Info    json.RawMessage `json:"codexErrorInfo"`
}

type wireTurn struct {
	ID     string    `json:"id"`
	Status string    `json:"status"`
	Error  turnError `json:"error"`
	Items  []item    `json:"items"`
}

func (d *Driver) state(id string) *turn {
	if d.turns[id] == nil {
		d.turns[id] = &turn{}
	}
	return d.turns[id]
}

// Applied reports receipt by this holder or a user item proved by the resumed thread.
func (d *Driver) Applied(id string) bool {
	d.writeMu.Lock()
	defer d.writeMu.Unlock()
	return d.written[id]
}

// ExpectPrompt counts the prompt while the host records it, before Prompt.
func (d *Driver) ExpectPrompt(id string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.Applied(id) {
		d.open[id] = ""
	}
}

// DropPrompt forgets a send that failed before reaching the holder.
func (d *Driver) DropPrompt(id string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.open, id)
	if len(d.open)+d.owed == 0 {
		d.interruptPending = false
	}
}

// UnansweredPrompts includes uncompleted writes from the previous controller.
func (d *Driver) UnansweredPrompts() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.open) + d.owed
}

// Prompt uses the holder write id verbatim. The separate RPC id also encodes
// the method so replay reconstructs the association without another turn/start.
func (d *Driver) Prompt(id, text string) error {
	if id == "" || d.cfg.Drain {
		return errors.New("codex: cannot prompt without a live thread and a write id")
	}
	d.mu.Lock()
	if d.Applied(id) {
		d.mu.Unlock()
		return nil
	}
	active := d.active
	kind := startTurn
	if active != "" {
		kind = steerTurn
	}
	d.open[id] = kind
	d.mu.Unlock()
	params := object{"threadId": d.thread, "clientUserMessageId": id, "input": []object{{"type": "text", "text": text}}}
	if active != "" {
		params["expectedTurnId"] = active
	} else {
		d.setTurnOptions(params)
	}
	if err := d.rpc(id, kind+":"+id, "turn/"+kind, params); err != nil {
		d.DropPrompt(id)
		return err
	}
	return nil
}

func (d *Driver) setTurnOptions(params object) {
	// A held thread may predate the current launch policy. A steer joins
	// work in flight; only a new turn can apply the controller's policy.
	params["sandboxPolicy"] = object{"type": d.cfg.sandboxType()}
	params["approvalPolicy"] = ApprovalPolicy
	if d.cfg.Model == SolDaybreak {
		params["model"] = SolModel
		params["cyberAccessProgram"] = "daybreakBlue"
	}
	if d.cfg.Effort != "" {
		params["effort"] = d.cfg.Effort
	}
	if d.output != nil {
		params["outputSchema"] = d.output.wire
	} else if d.cfg.Schema != "" {
		params["outputSchema"] = json.RawMessage(d.cfg.Schema)
	}
}

// CancelQueued never claims to withdraw an input already submitted to the native turn.
func (d *Driver) CancelQueued(ctx context.Context, _ string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, fmt.Errorf("codex: cancel: %w", err)
	}
	return false, nil
}

// InterruptCancelQueued interrupts the turn. There is no separate queue for steers.
func (d *Driver) InterruptCancelQueued(ctx context.Context) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("codex: interrupt: %w", err)
	}
	return nil, d.Interrupt()
}

// Interrupt targets the server's turn id, deferring until its receipt when the
// request has been submitted but turn/started has not arrived.
func (d *Driver) Interrupt() error {
	d.mu.Lock()
	id := d.active
	if id == "" {
		d.interruptPending = len(d.open)+d.owed > 0
	}
	d.mu.Unlock()
	if id == "" {
		return nil
	}
	return d.interrupt(id)
}

// InterruptTurn pins the matching server turn before releasing mu. Unlike
// Interrupt it cannot defer to the next activation, even with open prompts.
func (d *Driver) InterruptTurn(writes []string) (bool, error) {
	d.mu.Lock()
	id := d.active
	matched := slices.ContainsFunc(writes, func(write string) bool {
		return slices.Contains(d.activePrompts, write)
	})
	d.mu.Unlock()
	if id == "" || !matched {
		return false, nil
	}
	err := d.interrupt(id)
	return err == nil, err
}

func (d *Driver) interrupt(id string) error {
	key, err := transport.RandomUUID()
	if err != nil {
		return fmt.Errorf("codex: interrupt id: %w", err)
	}
	return d.rpc(key, "interrupt:"+key, "turn/interrupt", object{"threadId": d.thread, "turnId": id})
}

func (d *Driver) activate(id string) []session.Event {
	d.mu.Lock()
	d.active = id
	d.activePrompts = d.turns[id].prompts
	interrupt := d.interruptPending
	d.interruptPending = false
	d.mu.Unlock()
	if interrupt && !d.replaying {
		if err := d.interrupt(id); err != nil {
			return []session.Event{session.Notice{Kind: session.NoticeInformational, Text: err.Error()}}
		}
	}
	return nil
}

func (d *Driver) response(id string, msg envelope, raw []byte) []session.Event {
	method, key, _ := strings.Cut(id, ":")
	if (method != startTurn && method != steerTurn) || key == "" {
		if msg.Error != nil {
			return []session.Event{
				session.Notice{Kind: session.NoticeInformational, Text: msg.Error.Message, Line: raw},
			}
		}
		return nil
	}
	if !d.outstanding(key, method) {
		return nil
	}
	if msg.Error != nil {
		return d.refused(key, msg.Error.Message)
	}
	var reply struct {
		Turn   wireTurn `json:"turn"`
		TurnID string   `json:"turnId"`
	}
	if err := json.Unmarshal(msg.Result, &reply); err != nil {
		return d.refused(key, "invalid turn receipt: "+err.Error())
	}
	target := reply.Turn.ID
	if method == steerTurn {
		target = reply.TurnID
	}
	if target == "" {
		return d.refused(key, "missing turn id in "+method+" receipt")
	}
	return d.accept(target, key)
}

// A late receipt (including one after a userMessage already settled the
// prompt) must not install the previous turn as the next steer target.
func (d *Driver) outstanding(key, method string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if sent, ok := d.open[key]; ok {
		return sent != "" && (method == "" || sent == method)
	}
	return d.replaying || d.cfg.Drain || d.owed > 0
}

func (d *Driver) accept(target, key string) []session.Event {
	if key == "" || target == "" || !d.outstanding(key, "") {
		return nil
	}
	current := d.state(target)
	if slices.Contains(current.prompts, key) {
		return nil
	}
	current.prompts = append(current.prompts, key)
	events := d.activate(target)
	return append(events, session.Lifecycle{CommandUUID: key, State: session.LifecycleStarted})
}

// SubmissionRefused ends a step without inviting the provider to retry the rejected submission.
const SubmissionRefused = "submission_refused"

func (d *Driver) refused(key, message string) []session.Event {
	events := []session.Event{session.Lifecycle{CommandUUID: key, State: session.LifecycleDiscarded}}
	if d.cfg.Model == SolDaybreak {
		// A refused submission has no provider text block. Keep the reason in the transcript and owner notice.
		events = append(events, session.Block{
			Kind: session.BlockText, Role: assistant, MessageID: "refused-" + key,
			IsError: true, APIError: statusRejected, Text: "Codex refused this submission. " + message,
		})
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	remaining := d.answerLocked([]string{key})
	// A rejected steer ends no turn. In particular it must not advance the
	// replay cursor past the turn that is still producing output.
	if d.active != "" {
		return append(events, session.Notice{Kind: session.NoticeInformational, Text: message})
	}
	d.interruptPending = false
	ended := session.TurnEnded{
		IsError: true, Subtype: "failed", TerminalReason: statusRejected,
		Error: message, Answered: []string{key}, Unanswered: remaining,
	}
	if d.cfg.Step && d.cfg.Model == SolDaybreak {
		// A restored step reads Result and TerminalReason from the durable turn end.
		ended.TerminalReason, ended.Result = SubmissionRefused, message
	}
	return append(events, ended)
}

func (d *Driver) answerLocked(ids []string) int {
	if d.replaying {
		return 0
	}
	for _, id := range ids {
		if _, ok := d.open[id]; ok {
			delete(d.open, id)
		} else if d.owed > 0 {
			d.owed--
		}
	}
	return len(d.open) + d.owed
}

func (t *turn) message(value item) {
	switch value.Phase {
	case "final_answer":
		t.answer = value.Text
		t.final = true
	case "":
		if !t.final {
			t.answer = value.Text
		}
	}
}

// A completion advances the host replay cursor past the entire turn. Never
// move it for a malformed, stale or nonterminal notification.
func (d *Driver) validEnd(result wireTurn) bool {
	switch result.Status {
	case statusCompleted, "failed", "interrupted":
		return result.ID != "" && (result.ID == d.active || d.turns[result.ID] != nil)
	default:
		return false
	}
}

func (d *Driver) finish(result wireTurn) []session.Event {
	current := d.state(result.ID)
	delete(d.turns, result.ID)
	for _, value := range result.Items {
		switch value.Type {
		case agentMessage:
			current.message(value)
		case userMessage:
			if value.ClientID != "" && !slices.Contains(current.prompts, value.ClientID) {
				current.prompts = append(current.prompts, value.ClientID)
			}
		}
	}
	d.mu.Lock()
	if result.ID == d.active {
		d.active = ""
		d.activePrompts = nil
		clear(d.requests)
	}
	unanswered := d.answerLocked(current.prompts)
	d.mu.Unlock()
	end := session.TurnEnded{
		Subtype:        result.Status,
		TerminalReason: result.Status,
		Answered:       current.prompts,
		Unanswered:     unanswered,
	}
	var events []session.Event
	for _, id := range current.prompts {
		events = append(events, session.Lifecycle{CommandUUID: id, State: session.LifecycleCompleted})
	}
	if result.Status == statusCompleted {
		end.Result = current.answer
		if d.cfg.Schema != "" && json.Valid([]byte(current.answer)) {
			end.StructuredOutput = d.output.result(current.answer)
		}
		return append(events, end)
	}
	return current.failed(end, result.Error, events)
}

func (t *turn) failed(end session.TurnEnded, failure turnError, events []session.Event) []session.Event {
	end.IsError = true
	if failure.Message == "" {
		failure = t.failure
	}
	end.Error = failure.Message
	if end.Error == "" {
		end.Error = "codex turn " + end.Subtype
	}
	if failure.Message != "" && t.failure.Message == "" {
		events = append(events, failure.assistantError())
	}
	if string(failure.Info) == `"contextWindowExceeded"` {
		end.TerminalReason = "prompt_too_long"
	}
	return append(events, end)
}

func (e turnError) assistantError() session.AssistantError {
	code := strings.Trim(string(e.Info), `"`)
	switch code {
	case "usageLimitExceeded", "rateLimitExceeded":
		code = "rate_limit"
	case "":
		code = e.Message
	}
	return session.AssistantError{Error: code}
}
