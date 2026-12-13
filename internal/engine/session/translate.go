package session

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/engine/wire"
	"github.com/joshsymonds/orrery/internal/protocol"
)

// Wire spellings of the message roles, content blocks, stream events and deltas the translator reads.
const (
	roleAssistant = "assistant"
	roleUser      = "user"

	contentText       = "text"
	contentThinking   = "thinking"
	contentToolUse    = "tool_use"
	contentToolResult = "tool_result"

	streamMessageStart   = "message_start"
	streamBlockStart     = "content_block_start"
	streamBlockDelta     = "content_block_delta"
	deltaText            = "text_delta"
	deltaThinking        = "thinking_delta"
	deltaInputJSON       = "input_json_delta"
	deltaSignature       = "signature_delta"
	controlRequest       = "control_request"
	controlResponse      = "control_response"
	controlCancelRequest = "control_cancel_request"

	subtypeCanUseTool   = "can_use_tool"
	toolAskUserQuestion = "AskUserQuestion"
	outcomeSuccess      = "success"
)

// translator turns the stdout lines of one session into events. It remembers the message id that
// each parent tool use id streams under, so that a delta names the message it belongs to.
type translator struct {
	messages map[string]string
}

func newTranslator() *translator {
	return &translator{messages: make(map[string]string)}
}

// translate returns the events one stdout line carries, in order. A line that does not decode or fit
// the declared messages yields one Unknown, and translation goes on with the next line. Control
// responses and the messages that carry no event yield none.
func (t *translator) translate(line []byte) []Event {
	var message wire.SDKMessage
	if err := json.Unmarshal(line, &message); err != nil {
		return unknownLine(line, err)
	}
	variant, err := message.Variant()
	if err != nil {
		return unknownLine(line, err)
	}
	events, err := t.variantEvents(variant, line)
	if err != nil {
		return unknownLine(line, err)
	}
	return events
}

// unknownLine returns the one Unknown a line that was not translated becomes. The copy keeps the event
// independent of the caller's buffer.
func unknownLine(line []byte, err error) []Event {
	return []Event{Unknown{Line: bytes.Clone(line), Err: err}}
}

func (t *translator) variantEvents(variant wire.SDKMessageVariant, line []byte) ([]Event, error) {
	switch message := variant.(type) {
	case wire.SDKSystemMessage:
		return []Event{Started{
			Model:          message.Model,
			SessionID:      message.SessionID,
			PermissionMode: message.PermissionMode,
			Agents:         message.Agents,
			Tools:          message.Tools,
		}}, nil
	case wire.SDKAssistantMessage:
		return assistantEvents(message)
	case wire.SDKUserMessage:
		return userEvents(message)
	case wire.SDKPartialAssistantMessage:
		return t.streamEvents(message)
	case wire.SDKResultSuccess:
		ended := turnEnded(message.SDKResultMessage, message.Result)
		ended.StructuredOutput = structuredOutput(message.StructuredOutput)
		ended.Error = turnError(message.IsError, message.Result)
		return []Event{ended}, nil
	case wire.SDKResultError:
		ended := turnEnded(message.SDKResultMessage, "")
		ended.Error = turnError(message.IsError, strings.Join(message.Errors, "; "))
		return []Event{ended}, nil
	case wire.UnknownMessage:
		return undeclaredEvents(message.Raw)
	default:
		return reportEvents(variant, line), nil
	}
}

// reportEvents returns the notice, background task or task event a declared message reports. The other
// declared messages yield none.
func reportEvents(variant wire.SDKMessageVariant, line []byte) []Event {
	switch message := variant.(type) {
	case wire.SDKCompactBoundaryMessage:
		return noticeEvents(NoticeCompaction, message.CompactMetadata.Trigger, line)
	case wire.SDKAPIRetryMessage:
		return noticeEvents(NoticeAPIRetry, message.Error, line)
	case wire.SDKAuthStatusMessage:
		return noticeEvents(NoticeAuthStatus, authStatusText(message), line)
	case wire.SDKInformationalMessage:
		return noticeEvents(NoticeInformational, message.Content, line)
	case wire.SDKHookResponseMessage:
		return hookResponseEvents(message, line)
	case wire.SDKBackgroundTasksChangedMessage:
		return []Event{backgroundTasks(message.Tasks)}
	case wire.SDKTaskStartedMessage:
		return []Event{TaskStarted{
			TaskID:       message.TaskID,
			ToolUseID:    derefString(message.ToolUseID),
			Description:  message.Description,
			TaskType:     derefString(message.TaskType),
			SubagentType: derefString(message.SubagentType),
		}}
	case wire.SDKTaskProgressMessage:
		return []Event{TaskProgress{
			TaskID:       message.TaskID,
			ToolUseID:    derefString(message.ToolUseID),
			Description:  message.Description,
			SubagentType: derefString(message.SubagentType),
			LastTool:     derefString(message.LastToolName),
			Summary:      derefString(message.Summary),
		}}
	case wire.SDKTaskNotificationMessage:
		return []Event{TaskEnded{
			TaskID:    message.TaskID,
			ToolUseID: derefString(message.ToolUseID),
			Status:    message.Status,
			Summary:   message.Summary,
		}}
	case wire.SDKRateLimitEvent:
		return []Event{rateLimitEvent(message.RateLimitInfo)}
	case wire.SDKCommandLifecycleMessage:
		return []Event{Lifecycle{CommandUUID: message.CommandUUID, State: LifecycleState(message.State)}}
	default:
		return nil
	}
}

// rateLimitEvent returns the RateLimit a rate-limit state reports. Kind is empty when the state gives no
// rate-limit type, and ResetsAt is the zero time when it gives no reset; a reset keeps its whole seconds.
func rateLimitEvent(info wire.SDKRateLimitInfo) RateLimit {
	limit := RateLimit{Status: info.Status}
	if info.RateLimitType != nil {
		limit.Kind = *info.RateLimitType
	}
	if info.ResetsAt != nil {
		limit.ResetsAt = time.Unix(int64(*info.ResetsAt), 0)
	}
	return limit
}

// noticeEvents returns the one Notice of a kind, with its text and a copy of the line it came from.
func noticeEvents(kind NoticeKind, text string, line []byte) []Event {
	return []Event{Notice{Kind: kind, Text: text, Line: bytes.Clone(line)}}
}

// authStatusText returns the error of an auth status, or else its output lines joined by newlines.
func authStatusText(message wire.SDKAuthStatusMessage) string {
	if message.Error != nil {
		return *message.Error
	}
	return strings.Join(message.Output, "\n")
}

// hookResponseEvents reports a hook whose outcome is not success, by its name. A successful hook
// yields none.
func hookResponseEvents(message wire.SDKHookResponseMessage, line []byte) []Event {
	if message.Outcome == outcomeSuccess {
		return nil
	}
	return noticeEvents(NoticeHookFailed, message.HookName, line)
}

func backgroundTasks(tasks []wire.SDKBackgroundTask) BackgroundTasks {
	converted := make([]BackgroundTask, 0, len(tasks))
	for _, task := range tasks {
		converted = append(converted, BackgroundTask{
			TaskID:      task.TaskID,
			TaskType:    task.TaskType,
			Description: task.Description,
		})
	}
	return BackgroundTasks{Tasks: converted}
}

// undeclaredEvents returns the events of a line the wire package does not declare. A control request
// and a control cancel become their events, a control response yields none, and any other line is an
// error that names its type and subtype.
func undeclaredEvents(raw json.RawMessage) ([]Event, error) {
	var head struct {
		Type    string `json:"type"`
		Subtype string `json:"subtype"`
	}
	if err := json.Unmarshal(raw, &head); err != nil {
		return nil, fmt.Errorf("decode undeclared message head: %w", err)
	}
	switch head.Type {
	case controlRequest:
		return controlRequestEvents(raw)
	case controlCancelRequest:
		return cancelEvents(raw)
	case controlResponse:
		return nil, nil
	case "result":
		return undeclaredResultEvents(raw)
	}
	return nil, fmt.Errorf("undeclared stream-json message type %q subtype %q", head.Type, head.Subtype)
}

// undeclaredResultEvents returns the one TurnEnded of a result line whose subtype the wire package does
// not declare. It keeps the subtype, the error flag, the terminal reason and the error text the line gives:
// the errors it lists joined with "; " when it lists any, as an error result does, else its result text.
func undeclaredResultEvents(raw json.RawMessage) ([]Event, error) {
	var result struct {
		Subtype          string   `json:"subtype"`
		IsError          bool     `json:"isError"        wire:"is_error"`
		TerminalReason   *string  `json:"terminalReason" wire:"terminal_reason"`
		UserMessageUUIDs []string `json:"userMessageUuids,omitempty" wire:"user_message_uuids"`
		Result           string   `json:"result"`
		Errors           []string `json:"errors"`
	}
	if err := wire.UnmarshalControlJSON(raw, &result); err != nil {
		return nil, fmt.Errorf("decode undeclared result: %w", err)
	}
	ended := TurnEnded{Subtype: result.Subtype, IsError: result.IsError, Answered: result.UserMessageUUIDs}
	if result.TerminalReason != nil {
		ended.TerminalReason = *result.TerminalReason
	}
	text := result.Result
	if len(result.Errors) > 0 {
		text = strings.Join(result.Errors, "; ")
	}
	ended.Error = turnError(result.IsError, text)
	return []Event{ended}, nil
}

// turnError returns text as the error text of a turn that ended in error, and empty for a turn that did not.
func turnError(isError bool, text string) string {
	if !isError {
		return ""
	}
	return text
}

// controlRequestEvents returns the Request a control_request envelope makes of its host. A request
// without a request id cannot be answered, so it is an error.
func controlRequestEvents(raw json.RawMessage) ([]Event, error) {
	var envelope wire.SDKControlRequest
	if err := wire.UnmarshalControlJSON(raw, &envelope); err != nil {
		return nil, fmt.Errorf("decode control_request: %w", err)
	}
	if envelope.RequestID == "" {
		return nil, errors.New("control_request carries no request id")
	}
	return []Event{requestOf(envelope.RequestID, envelope.Request)}, nil
}

// requestOf returns the Request for the body of a control request. A can_use_tool body that decodes is
// a question when its tool is AskUserQuestion and a permission request otherwise. A question the host
// cannot answer (see answerableQuestion) is refused, and so is any other body, of kind other, so that
// the session declines it instead of waiting on it.
func requestOf(requestID string, body json.RawMessage) Request {
	subtype := bodySubtype(body)
	if subtype == subtypeCanUseTool {
		var permission wire.SDKControlPermissionRequest
		if err := wire.UnmarshalControlJSON(body, &permission); err == nil {
			return permissionRequest(requestID, permission)
		}
	}
	return Request{Kind: RequestOther, RequestID: requestID, Subtype: subtype, Refused: true}
}

// bodySubtype returns the subtype a control request body names, or empty when the body does not read.
func bodySubtype(body json.RawMessage) string {
	var head struct {
		Subtype string `json:"subtype"`
	}
	if err := json.Unmarshal(body, &head); err != nil {
		return ""
	}
	return head.Subtype
}

func permissionRequest(requestID string, permission wire.SDKControlPermissionRequest) Request {
	request := Request{
		Kind:      RequestPermission,
		RequestID: requestID,
		ToolUseID: permission.ToolUseID,
		ToolName:  permission.ToolName,
		Subtype:   permission.Subtype,
		Input:     permission.Input,
	}
	if permission.ToolName == toolAskUserQuestion {
		request.Kind = RequestQuestion
		if _, err := answerableQuestion(permission.Input); err != nil {
			request.Refused = true
		}
	}
	return request
}

func cancelEvents(raw json.RawMessage) ([]Event, error) {
	var envelope wire.SDKControlCancelRequest
	if err := wire.UnmarshalControlJSON(raw, &envelope); err != nil {
		return nil, fmt.Errorf("decode control_cancel_request: %w", err)
	}
	return []Event{RequestCancelled{RequestID: envelope.RequestID}}, nil
}

func turnEnded(result wire.SDKResultMessage, text string) TurnEnded {
	ended := TurnEnded{
		Subtype:  result.Subtype,
		IsError:  result.IsError,
		Result:   text,
		Answered: result.UserMessageUUIDs,
	}
	if result.TerminalReason != nil {
		ended.TerminalReason = *result.TerminalReason
	}
	if result.Origin != nil {
		ended.Origin = result.Origin.Kind
	}
	return ended
}

// structuredOutput returns a copy of the structured return a success result carries. An absent or JSON
// null return is nil.
func structuredOutput(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return nil
	}
	return bytes.Clone(raw)
}

// assistantEvents returns the AssistantError of a message that carries an API error, ahead of its block
// events. Every block of such a message carries that error as its APIError. A message without an error yields
// its block events alone, with no APIError.
func assistantEvents(message wire.SDKAssistantMessage) ([]Event, error) {
	base := Block{
		Role:            roleAssistant,
		MessageID:       message.Message.ID,
		ParentToolUseID: derefString(message.ParentToolUseID),
	}
	if message.Error != nil {
		base.APIError = *message.Error
	}
	blocks, err := blockEvents(message.Message.Content, base, assistantBlock)
	if err != nil {
		return nil, err
	}
	if message.Error == nil {
		return blocks, nil
	}
	return append([]Event{AssistantError{Error: *message.Error}}, blocks...), nil
}

func userEvents(message wire.SDKUserMessage) ([]Event, error) {
	parent := derefString(message.ParentToolUseID)
	if message.Message.Content.Text != nil {
		return []Event{Block{
			Kind:            BlockText,
			Role:            roleUser,
			ParentToolUseID: parent,
			Text:            *message.Message.Content.Text,
		}}, nil
	}
	base := Block{Role: roleUser, ParentToolUseID: parent}
	base.Added, base.Removed = toolResultCounts(message)
	return blockEvents(message.Message.Content.Blocks, base, userBlock)
}

// toolResultCounts returns the lines a user message's tool result added and removed. Only a message whose
// content is exactly one tool_result block that is not an error counts; any other message gives 0, 0.
func toolResultCounts(message wire.SDKUserMessage) (added, removed int64) {
	blocks := message.Message.Content.Blocks
	if len(blocks) != 1 || blocks[0].Type != contentToolResult || (blocks[0].IsError != nil && *blocks[0].IsError) {
		return 0, 0
	}
	return protocol.PatchLineCounts(message.ToolUseResult)
}

// blockEvents returns one Block per content block, in order. Each block starts from base and takes its
// own fields from build; the first block build rejects fails the whole line.
func blockEvents(
	content []wire.ContentBlock,
	base Block,
	build func(wire.ContentBlock, Block) (Block, error),
) ([]Event, error) {
	events := make([]Event, 0, len(content))
	for _, item := range content {
		block, err := build(item, base)
		if err != nil {
			return nil, err
		}
		events = append(events, block)
	}
	return events, nil
}

// claudeToolAction classifies Claude's native names at the wire boundary. Both the start and the
// completed input block carry the action, while their name stays as the harness reported it.
func claudeToolAction(name string) ToolAction {
	switch name {
	case "Bash":
		return ActionCommand
	case "Edit", "Write", "MultiEdit", "NotebookEdit":
		return ActionEdit
	}
	if strings.HasPrefix(name, "mcp__") {
		return ActionMCP
	}
	return ""
}

// IsCommand reports whether the tool runs a command. Only events without an action need the
// historical Claude spelling; a named MCP tool must not override its driver-supplied action.
func (action ToolAction) IsCommand(name string) bool {
	return action == ActionCommand || (action == "" && claudeToolAction(name) == ActionCommand)
}

func assistantBlock(item wire.ContentBlock, base Block) (Block, error) {
	switch item.Type {
	case contentText:
		base.Kind, base.Text = BlockText, item.Text
	case contentThinking:
		base.Kind, base.Text = BlockThinking, item.Thinking
	case contentToolUse:
		base.Kind, base.ToolUseID, base.Name, base.Input = BlockToolCall, item.ID, item.Name, item.Input
		base.Action = claudeToolAction(item.Name)
	default:
		return Block{}, fmt.Errorf("undeclared assistant content block type %q", item.Type)
	}
	return base, nil
}

func userBlock(item wire.ContentBlock, base Block) (Block, error) {
	switch item.Type {
	case contentText:
		base.Kind, base.Text = BlockText, item.Text
	case contentToolResult:
		base.Kind, base.ToolUseID, base.Content = BlockToolResult, item.ToolUseID, item.Content
		base.IsError = item.IsError != nil && *item.IsError
	default:
		return Block{}, fmt.Errorf("undeclared user content block type %q", item.Type)
	}
	return base, nil
}

func (t *translator) streamEvents(message wire.SDKPartialAssistantMessage) ([]Event, error) {
	parent := derefString(message.ParentToolUseID)
	event := message.Event
	switch event.Type {
	case streamMessageStart:
		if event.Message == nil {
			return nil, errors.New("message_start carries no message")
		}
		t.messages[parent] = event.Message.ID
		return nil, nil
	case streamBlockStart:
		return t.blockStartEvents(event, parent)
	case streamBlockDelta:
		return t.deltaEvents(event, parent)
	default:
		return nil, nil
	}
}

// blockStartEvents reports a tool call's start. A text or thinking block starts silently, because its
// deltas carry its text.
func (t *translator) blockStartEvents(event wire.BetaRawMessageStreamEvent, parent string) ([]Event, error) {
	block := event.ContentBlock
	if block == nil {
		return nil, errors.New("content_block_start carries no content block")
	}
	switch block.Type {
	case contentText, contentThinking:
		return nil, nil
	case contentToolUse:
		index, err := blockIndex(event)
		if err != nil {
			return nil, err
		}
		return []Event{ToolCallStarted{
			MessageID:       t.messages[parent],
			Index:           index,
			ParentToolUseID: parent,
			ToolUseID:       block.ID,
			Name:            block.Name,
			Action:          claudeToolAction(block.Name),
		}}, nil
	default:
		return nil, fmt.Errorf("undeclared stream content block type %q", block.Type)
	}
}

// deltaEvents reports streamed text and thinking. Input JSON and signatures are partial or secret
// material, so they yield nothing.
func (t *translator) deltaEvents(event wire.BetaRawMessageStreamEvent, parent string) ([]Event, error) {
	if event.Delta == nil {
		return nil, errors.New("content_block_delta carries no delta")
	}
	switch event.Delta.Type {
	case deltaText, deltaThinking:
		return t.textEvents(event, parent)
	case deltaInputJSON, deltaSignature:
		return nil, nil
	default:
		return nil, fmt.Errorf("undeclared stream delta type %q", event.Delta.Type)
	}
}

func (t *translator) textEvents(event wire.BetaRawMessageStreamEvent, parent string) ([]Event, error) {
	index, err := blockIndex(event)
	if err != nil {
		return nil, err
	}
	if event.Delta.Type == deltaThinking {
		return []Event{ThinkingDelta{
			MessageID:       t.messages[parent],
			Index:           index,
			ParentToolUseID: parent,
			Text:            event.Delta.Thinking,
		}}, nil
	}
	return []Event{TextDelta{
		MessageID:       t.messages[parent],
		Index:           index,
		ParentToolUseID: parent,
		Text:            event.Delta.Text,
	}}, nil
}

func blockIndex(event wire.BetaRawMessageStreamEvent) (int, error) {
	if event.Index == nil {
		return 0, fmt.Errorf("stream event %q carries no block index", event.Type)
	}
	return *event.Index, nil
}

func derefString(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}
