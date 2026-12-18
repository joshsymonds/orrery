package peer

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/joshsymonds/orrery/internal/engine/transport"
	"github.com/joshsymonds/orrery/internal/engine/wire"
)

// Stream-json spellings the Claude peer writes more than twice.
const (
	keyContent = "content"
	keyIsError = "is_error"
	userType   = "user"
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

// The tools claude runs a shell through and returns a --json-schema result through.
const (
	shellTool            = "Bash"
	structuredOutputTool = "StructuredOutput"
)

// baseURLVar is the variable that routes Claude's requests.
const baseURLVar = "ANTHROPIC_BASE_URL"

// claude serves Claude Code's stream-json protocol for one launch: its session id, the model and permission mode it
// runs, its working directory, whether it streams partial messages, the agents and tools its init lists, for a step's
// --agent the effective policy each turn reports, and the base URL the launch resolved.
type claude struct {
	writer
	turn    func(context.Context, Request) (Reply, error)
	args    []string
	session string
	model   string
	mode    string
	cwd     string
	partial bool
	agents  []string
	tools   []string
	policy  *Policy
	baseURL string
}

// agentDefinition is what an --agents definition gives the agent it defines, in Claude's own field names.
type agentDefinition struct {
	Model           string   `json:"model"`
	Effort          string   `json:"effort"`
	Tools           []string `json:"tools"`
	DisallowedTools []string `json:"disallowedTools"`
}

// newClaude reads the launch from args, in the process environment getenv reads, as claude does. It requires
// stream-json input and output, takes the session id from --resume or makes a fresh one, and runs in the permission
// mode default when none is given.
func newClaude(
	args []string,
	getenv func(string) string,
	out io.Writer,
	turn func(context.Context, Request) (Reply, error),
) (*claude, error) {
	flags := make(map[string]string)
	partial := false
	for tail := args; len(tail) != 0; {
		flag := tail[0]
		tail = tail[1:]
		switch {
		case flag == "--include-partial-messages":
			partial = true
		case claudeTakesValue(flag):
			if len(tail) == 0 {
				return nil, fmt.Errorf("peer: claude flag %s has no value", flag)
			}
			flags[flag] = tail[0]
			tail = tail[1:]
		}
	}
	if flags["--input-format"] != streamJSON || flags["--output-format"] != streamJSON {
		return nil, errors.New("peer: claude was not launched with stream-json input and output")
	}
	baseURL, err := launchBaseURL(flags["--settings"], getenv)
	if err != nil {
		return nil, err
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
	c := &claude{
		writer:  writer{out: out},
		turn:    turn,
		args:    args,
		session: session,
		mode:    mode,
		cwd:     cwd,
		partial: partial,
		baseURL: baseURL,
	}
	if launchErr := c.launch(flags); launchErr != nil {
		return nil, launchErr
	}
	return c, nil
}

// launch sets what the launch's flags give the session. The --agent's definition in --agents names the model when no
// --model does and the effort when no --effort does, and restricts the tools to its own, within --tools when both are
// given. Both lists of disallowed tools apply. The init lists each permitted tool and StructuredOutput only with a
// schema; an unrestricted launch lists no built-in tool. A launch with --agent is a step and reports its Policy.
func (c *claude) launch(flags map[string]string) error {
	var defs map[string]agentDefinition
	if raw := flags["--agents"]; raw != "" {
		if err := json.Unmarshal([]byte(raw), &defs); err != nil {
			return fmt.Errorf("peer: claude --agents is not an object of definitions (%T)", err)
		}
		c.agents = slices.Sorted(maps.Keys(defs))
	}
	// Claude applies a definition only to the agent --agent names; no agent is named by the empty string.
	agent := flags["--agent"]
	def := defs[agent]
	if def.Model == "inherit" {
		def.Model = ""
	}
	c.model = cmp.Or(flags["--model"], def.Model)
	schema, err := launchSchema(flags["--json-schema"])
	if err != nil {
		return err
	}
	mcp, err := mcpServers(flags["--mcp-config"])
	if err != nil {
		return err
	}
	allowed, disallowed := toolPolicy(def, flags)
	c.tools = listedTools(allowed, disallowed, schema != nil)
	if agent == "" {
		return nil
	}
	c.policy = &Policy{
		Agent:          agent,
		Effort:         cmp.Or(flags["--effort"], def.Effort),
		PermissionMode: c.mode,
		Tools:          allowed,
		Disallowed:     disallowed,
		MCP:            mcp,
		Schema:         schema,
		ShellTool:      permits(allowed, disallowed, shellTool),
		Resumed:        flags["--resume"] != "",
	}
	return nil
}

// launchBaseURL returns the ANTHROPIC_BASE_URL a launch's requests go to, as claude resolves it: the env of the
// --settings document, which claude applies over its process environment, and otherwise the process environment
// getenv reads. It is "" when neither sets one. Production passes the settings document itself, never a path, so the
// peer reads no file. A document that is not a settings object with an env of strings is refused, and the refusal
// quotes nothing of it.
func launchBaseURL(settings string, getenv func(string) string) (string, error) {
	if settings != "" {
		var doc struct {
			Env map[string]string `json:"env"`
		}
		if err := json.Unmarshal([]byte(settings), &doc); err != nil {
			return "", fmt.Errorf("peer: claude --settings is not a settings document (%T)", err)
		}
		if base, ok := doc.Env[baseURLVar]; ok {
			return base, nil
		}
	}
	return getenv(baseURLVar), nil
}

// launchSchema returns the --json-schema a launch returns its result in, or nil without one.
func launchSchema(raw string) (json.RawMessage, error) {
	if raw == "" {
		return nil, nil
	}
	if !json.Valid([]byte(raw)) {
		return nil, errors.New("peer: claude --json-schema is not JSON")
	}
	return json.RawMessage(raw), nil
}

// mcpServers returns the names of the servers an --mcp-config document configures, sorted, or nil without one.
func mcpServers(raw string) ([]string, error) {
	if raw == "" {
		return nil, nil
	}
	var config struct {
		Servers map[string]json.RawMessage `json:"mcpServers"`
	}
	if err := json.Unmarshal([]byte(raw), &config); err != nil {
		return nil, fmt.Errorf("peer: claude --mcp-config is not an MCP config (%T)", err)
	}
	return slices.Sorted(maps.Keys(config.Servers)), nil
}

// toolPolicy returns the tools a launch allows, nil for every tool, and the tools it refuses: def's tools within
// --tools, and def's refusals then those of --disallowedTools.
func toolPolicy(def agentDefinition, flags map[string]string) (allowed, disallowed []string) {
	allowed = def.Tools
	if list, set := flags["--tools"]; set {
		given := toolList(list)
		if allowed == nil {
			allowed = given
		} else {
			allowed = slices.DeleteFunc(slices.Clone(allowed), func(tool string) bool {
				return !slices.Contains(given, tool)
			})
		}
	}
	for _, tool := range append(slices.Clone(def.DisallowedTools), toolList(flags["--disallowedTools"])...) {
		if !slices.Contains(disallowed, tool) {
			disallowed = append(disallowed, tool)
		}
	}
	return allowed, disallowed
}

// listedTools returns the tools claude's init lists: each permitted tool, with StructuredOutput only when the launch
// has a schema. The peer does not enumerate built-in tools, so an unrestricted launch lists StructuredOutput alone.
func listedTools(allowed, disallowed []string, schema bool) []string {
	candidates := allowed
	if candidates == nil && schema {
		candidates = []string{structuredOutputTool}
	}
	listed := []string{}
	for _, tool := range candidates {
		if permits(allowed, disallowed, tool) && (schema || tool != structuredOutputTool) {
			listed = append(listed, tool)
		}
	}
	return listed
}

// permits reports whether a launch that allows allowed, nil for every tool, and refuses disallowed may use tool.
func permits(allowed, disallowed []string, tool string) bool {
	return !slices.Contains(disallowed, tool) && (allowed == nil || slices.Contains(allowed, tool))
}

// toolList reads a comma-separated tool flag. An empty flag is an empty list, which permits no tool.
func toolList(flag string) []string {
	if flag == "" {
		return []string{}
	}
	return strings.Split(flag, ",")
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
	case userType:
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
	settings := object{
		"cwd": c.cwd, keyModel: c.model, "permissionMode": c.mode, "tools": c.tools, "mcp_servers": []any{},
		"slash_commands": []any{}, "skills": []any{}, "plugins": []any{}, "apiKeySource": "none",
		"claude_code_version": peerVersion, "output_style": "default",
	}
	if c.agents != nil {
		settings["agents"] = c.agents
	}
	if sendErr := c.send(append(opening, c.system("init", settings))...); sendErr != nil {
		return sendErr
	}
	text := userText(user.Message.Content)
	request := Request{
		Harness: claudeHarness, Model: c.model, Prompt: text, Session: c.session, Args: slices.Clone(c.args),
		BaseURL: c.baseURL,
	}
	if c.policy != nil {
		policy := *c.policy
		request.Policy = &policy
	}
	reply, err := c.turn(ctx, request)
	if err != nil {
		return fmt.Errorf("peer: claude turn: %w", err)
	}
	if reply.Hold {
		return nil
	}
	return c.end(reply, answered, len(text))
}

// end ends a turn with reply: its tool exchanges in order, the answer unless the turn failed, each answered message
// completed, the result with its usage and any structured return, and the session idle. input is the size of the
// prompt.
func (c *claude) end(reply Reply, answered []string, input int) error {
	var frames []any
	for _, call := range reply.Calls {
		exchange, err := c.exchange(call, input)
		if err != nil {
			return err
		}
		frames = append(frames, exchange...)
	}
	output := 0
	if !reply.Fail {
		answer, err := c.assistant(
			object{keyType: keyText, keyText: reply.Text},
			object{keyType: keyText, keyText: ""},
			object{keyType: "text_delta", keyText: reply.Text},
			"end_turn", input, len(reply.Text),
		)
		if err != nil {
			return err
		}
		frames, output = append(frames, answer...), len(reply.Text)
	}
	for _, id := range answered {
		frames = append(frames, c.lifecycle(id, completed))
	}
	reason := completed
	if reply.Fail {
		reason = "api_error"
	}
	result := object{
		keyType: "result", keySubtype: "success", keyIsError: reply.Fail, "result": reply.Text,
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
	if len(reply.Structured) > 0 {
		result["structured_output"] = reply.Structured
	}
	return c.send(append(frames, result, c.system("session_state_changed", object{"state": "idle"}))...)
}

// exchange returns the frames of one tool exchange: the assistant's tool_use as a message of its own, then the
// tool_result Claude feeds back as a user message under the same id. input is the size of the prompt.
func (c *claude) exchange(call ToolCall, input int) ([]any, error) {
	id, err := transport.RandomUUID()
	if err != nil {
		return nil, fmt.Errorf("peer: claude tool use id: %w", err)
	}
	id = "toolu_" + id
	args := call.Input
	if len(args) == 0 {
		args = json.RawMessage(`{}`)
	}
	use, err := c.assistant(
		object{keyType: "tool_use", "id": id, keyName: call.Name, "input": args},
		object{keyType: "tool_use", "id": id, keyName: call.Name, "input": object{}},
		object{keyType: "input_json_delta", "partial_json": string(args)},
		"tool_use", input, len(args),
	)
	if err != nil {
		return nil, err
	}
	uuid, err := transport.RandomUUID()
	if err != nil {
		return nil, fmt.Errorf("peer: claude tool result id: %w", err)
	}
	return append(use, object{
		keyType: userType, keyMessage: object{"role": userType, keyContent: []any{object{
			keyType: "tool_result", "tool_use_id": id, keyContent: call.Output, keyIsError: call.Failed,
		}}},
		keyParent: nil, keySession: c.session, "uuid": uuid,
	}), nil
}

// assistant returns the frames of an assistant message holding block: the finished message, inside its stream events
// when the launch asked for partial messages. start is the block as its stream opens, delta its streamed content, stop
// the message's stop reason, input the size of the prompt and output the size of the block.
func (c *claude) assistant(block, start, delta object, stop string, input, output int) ([]any, error) {
	id, err := transport.RandomUUID()
	if err != nil {
		return nil, fmt.Errorf("peer: claude message id: %w", err)
	}
	message := func(content []any, output int) object {
		return object{
			"id": "msg_" + id, keyType: keyMessage, "role": "assistant", keyModel: c.model, keyContent: content,
			keyStop: nil, "stop_sequence": nil, keyUsage: claudeUsage(input, output),
		}
	}
	finished := object{
		keyType:    "assistant",
		keyMessage: message([]any{block}, output),
		keyParent:  nil,
		keySession: c.session,
	}
	if !c.partial {
		return []any{finished}, nil
	}
	return []any{
		c.stream(object{keyType: "message_start", keyMessage: message([]any{}, 0)}),
		c.stream(object{keyType: "content_block_start", keyIndex: 0, "content_block": start}),
		c.stream(object{keyType: "content_block_delta", keyIndex: 0, "delta": delta}),
		finished,
		c.stream(object{keyType: "content_block_stop", keyIndex: 0}),
		c.stream(object{
			keyType:  "message_delta",
			"delta":  object{keyStop: stop, "stop_sequence": nil},
			keyUsage: object{"output_tokens": output},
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
