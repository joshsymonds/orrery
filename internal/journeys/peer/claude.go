package peer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/joshsymonds/orrery/internal/engine/transport"
	"github.com/joshsymonds/orrery/internal/engine/wire"
)

// Stream-json spellings the Claude peer writes more than twice.
const (
	keyType    = "type"
	keySubtype = "subtype"
	keySession = "session_id"
	keyModel   = "model"
	keyMessage = "message"
	keyText    = "text"
	keyIndex   = "index"
	keyUsage   = "usage"
	keyStop    = "stop_reason"
	keyParent  = "parent_tool_use_id"
	streamJSON = "stream-json"
)

// object is one JSON object of a frame, spelled as the wire spells it.
type object = map[string]any

// claude serves Claude Code's stream-json protocol for one launch: its session id, the model and permission mode it
// was launched with, its working directory, and whether it streams partial messages.
type claude struct {
	writer
	turn    func(context.Context, Request) (Reply, error)
	args    []string
	session string
	model   string
	mode    string
	cwd     string
	partial bool
}

// newClaude reads the launch from args as claude does. It requires stream-json input and output, takes the session id
// from --resume or makes a fresh one, and runs in the permission mode default when none is given.
func newClaude(args []string, out io.Writer, turn func(context.Context, Request) (Reply, error)) (*claude, error) {
	flags := make(map[string]string)
	partial := false
	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == "--include-partial-messages":
			partial = true
		case claudeTakesValue(args[i]):
			if i+1 == len(args) {
				return nil, fmt.Errorf("peer: claude flag %s has no value", args[i])
			}
			flags[args[i]] = args[i+1]
			i++
		}
	}
	if flags["--input-format"] != streamJSON || flags["--output-format"] != streamJSON {
		return nil, errors.New("peer: claude was not launched with stream-json input and output")
	}
	cwd, err := os.Getwd()
	if err != nil {
		return nil, fmt.Errorf("peer: claude working directory: %w", err)
	}
	session := flags["--resume"]
	if session == "" {
		if session, err = transport.RandomUUID(); err != nil {
			return nil, fmt.Errorf("peer: claude session id: %w", err)
		}
	}
	mode := flags["--permission-mode"]
	if mode == "" {
		mode = "default"
	}
	return &claude{
		writer:  writer{out: out},
		turn:    turn,
		args:    args,
		session: session,
		model:   flags["--model"],
		mode:    mode,
		cwd:     cwd,
		partial: partial,
	}, nil
}

// claudeTakesValue reports whether flag is a claude flag production passes with a value, so that its value is never
// read as a flag.
func claudeTakesValue(flag string) bool {
	switch flag {
	case "--input-format", "--output-format", "--permission-prompt-tool", "--permission-mode", "--settings",
		"--resume", "--model", "--effort", "--append-system-prompt", "--tools", "--disallowedTools", "--agents",
		"--agent", "--mcp-config", "--json-schema":
		return true
	}
	return false
}

func (c *claude) handle(ctx context.Context, line []byte) error {
	var head struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(line, &head); err != nil {
		return fmt.Errorf("peer: claude input is not JSON (%T)", err)
	}
	switch head.Type {
	case "control_request":
		return c.control(line)
	case "user":
		return c.prompt(ctx, line)
	}
	// Claude writes nothing for any other input, such as the host's reply to a control request.
	return nil
}

// control answers initialize with the session's settings and refuses any other control request with Claude's error
// reply, so that no host call waits on a request the peer does not serve.
func (c *claude) control(line []byte) error {
	var envelope wire.SDKControlRequest
	if err := wire.UnmarshalControlJSON(line, &envelope); err != nil {
		return fmt.Errorf("peer: claude control request: %w", err)
	}
	var body struct {
		Subtype string `json:"subtype"`
	}
	if err := json.Unmarshal(envelope.Request, &body); err != nil {
		return fmt.Errorf("peer: claude control request body: %w", err)
	}
	response := object{keySubtype: "success", "request_id": envelope.RequestID, "response": object{
		"commands": []any{}, "agents": []any{}, "current_permission_mode": c.mode,
	}}
	if body.Subtype != "initialize" {
		response = object{
			keySubtype:   "error",
			"request_id": envelope.RequestID,
			"error":      "the journey peer does not serve control request " + body.Subtype,
		}
	}
	return c.send(object{keyType: "control_response", "response": response})
}

// prompt runs one user message as a turn: the message queued and started, the session's init, the backend's answer,
// the message completed, the result and the session idle, as Claude writes them.
func (c *claude) prompt(ctx context.Context, line []byte) error {
	user, err := decodeUser(line)
	if err != nil {
		return err
	}
	var answered []string
	var opening []any
	if user.UUID != nil && *user.UUID != "" {
		answered = []string{*user.UUID}
		opening = append(opening, c.lifecycle(*user.UUID, "queued"), c.lifecycle(*user.UUID, "started"))
	}
	if sendErr := c.send(append(opening, c.system("init", object{
		"cwd": c.cwd, keyModel: c.model, "permissionMode": c.mode, "tools": []any{}, "mcp_servers": []any{},
		"slash_commands": []any{}, "skills": []any{}, "plugins": []any{}, "apiKeySource": "none",
		"claude_code_version": peerVersion, "output_style": "default",
	}))...); sendErr != nil {
		return sendErr
	}
	text := userText(user.Message.Content)
	reply, err := c.turn(ctx, Request{
		Harness: claudeHarness, Model: c.model, Prompt: text, Session: c.session, Args: slices.Clone(c.args),
	})
	if err != nil {
		return fmt.Errorf("peer: claude turn: %w", err)
	}
	return c.end(reply, answered, len(text))
}

// end ends a turn with reply: the answer unless the turn failed, each answered message completed, the result with
// its usage, and the session idle. input is the size of the prompt.
func (c *claude) end(reply Reply, answered []string, input int) error {
	var frames []any
	output := 0
	if !reply.Fail {
		answer, err := c.answer(reply.Text, input)
		if err != nil {
			return err
		}
		frames, output = answer, len(reply.Text)
	}
	for _, id := range answered {
		frames = append(frames, c.lifecycle(id, completed))
	}
	reason := completed
	if reply.Fail {
		reason = "api_error"
	}
	result := object{
		keyType: "result", keySubtype: "success", "is_error": reply.Fail, "result": reply.Text,
		"duration_ms": 0, "duration_api_ms": 0, "num_turns": 1, keyStop: "end_turn", keySession: c.session,
		"total_cost_usd": 0, keyUsage: claudeUsage(input, output), "modelUsage": object{c.model: object{
			"inputTokens": input, "outputTokens": output, "cacheReadInputTokens": 0, "cacheCreationInputTokens": 0,
			"webSearchRequests": 0, "costUSD": 0, "contextWindow": 0, "maxOutputTokens": 0,
		}},
		"permission_denials": []any{}, "terminal_reason": reason,
	}
	if len(answered) > 0 {
		result["user_message_uuids"] = answered
	}
	return c.send(append(frames, result, c.system("session_state_changed", object{"state": "idle"}))...)
}

// answer returns the frames of the assistant message that answers with text: the finished message, inside its
// stream events when the launch asked for partial messages. input is the size of the prompt.
func (c *claude) answer(text string, input int) ([]any, error) {
	id, err := transport.RandomUUID()
	if err != nil {
		return nil, fmt.Errorf("peer: claude message id: %w", err)
	}
	message := func(content []any, output int) object {
		return object{
			"id": "msg_" + id, keyType: keyMessage, "role": "assistant", keyModel: c.model, "content": content,
			keyStop: nil, "stop_sequence": nil, keyUsage: claudeUsage(input, output),
		}
	}
	finished := object{
		keyType:    "assistant",
		keyMessage: message([]any{object{keyType: keyText, keyText: text}}, len(text)),
		keyParent:  nil,
		keySession: c.session,
	}
	if !c.partial {
		return []any{finished}, nil
	}
	block := object{keyType: keyText, keyText: ""}
	return []any{
		c.stream(object{keyType: "message_start", keyMessage: message([]any{}, 0)}),
		c.stream(object{keyType: "content_block_start", keyIndex: 0, "content_block": block}),
		c.stream(object{
			keyType:  "content_block_delta",
			keyIndex: 0,
			"delta":  object{keyType: "text_delta", keyText: text},
		}),
		finished,
		c.stream(object{keyType: "content_block_stop", keyIndex: 0}),
		c.stream(object{
			keyType:  "message_delta",
			"delta":  object{keyStop: "end_turn", "stop_sequence": nil},
			keyUsage: object{"output_tokens": len(text)},
		}),
		c.stream(object{keyType: "message_stop"}),
	}, nil
}

func (c *claude) system(subtype string, fields object) object {
	fields[keyType], fields[keySubtype], fields[keySession] = "system", subtype, c.session
	return fields
}

func (c *claude) lifecycle(id, state string) object {
	return object{keyType: "command_lifecycle", "command_uuid": id, "state": state, keySession: c.session}
}

func (c *claude) stream(event object) object {
	return object{keyType: "stream_event", "event": event, keyParent: nil, keySession: c.session}
}

// claudeUsage is the token usage of a message or turn. The peer counts the bytes of the prompt and of the answer.
func claudeUsage(input, output int) object {
	return object{
		"input_tokens": input, "output_tokens": output,
		"cache_creation_input_tokens": 0, "cache_read_input_tokens": 0,
	}
}

// decodeUser reads a user message through the production wire decoder. Its errors name only the decoder's error type,
// since the line holds the prompt.
func decodeUser(line []byte) (wire.SDKUserMessage, error) {
	var message wire.SDKMessage
	if err := json.Unmarshal(line, &message); err != nil {
		return wire.SDKUserMessage{}, fmt.Errorf("peer: claude user message is not JSON (%T)", err)
	}
	variant, err := message.Variant()
	if err != nil {
		return wire.SDKUserMessage{}, fmt.Errorf("peer: claude user message does not fit the wire (%T)", err)
	}
	user, ok := variant.(wire.SDKUserMessage)
	if !ok {
		return wire.SDKUserMessage{}, fmt.Errorf("peer: claude input %T is not a user message", variant)
	}
	return user, nil
}

// userText is the prompt a user message's content carries: its text, or its text blocks joined by newlines.
func userText(content wire.MessageContent) string {
	if content.Text != nil {
		return *content.Text
	}
	parts := make([]string, 0, len(content.Blocks))
	for _, block := range content.Blocks {
		if block.Type == keyText {
			parts = append(parts, block.Text)
		}
	}
	return strings.Join(parts, "\n")
}
