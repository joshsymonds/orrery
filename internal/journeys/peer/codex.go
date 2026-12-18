package peer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/joshsymonds/orrery/internal/engine/transport"
)

// The JSON-RPC error codes the Codex peer answers with.
const (
	rpcInvalidRequest = -32600
	rpcNoMethod       = -32601
	rpcInvalidParams  = -32602
)

// Codex item types and item notifications the peer writes more than once.
const (
	userItem      = "userMessage"
	mcpItem       = "mcpToolCall"
	itemStarted   = "item/started"
	itemCompleted = "item/completed"
)

// The synthetic ChatGPT account every Codex peer reports, which a native holder stamps usage with.
const (
	peerUser      = "journey-peer-user"
	peerWorkspace = "journey-peer-workspace"
)

// Codex app-server frames, spelled as the app-server writes them.
type (
	rpcFrame struct {
		ID     json.RawMessage `json:"id,omitempty"`
		Method string          `json:"method,omitempty"`
		Params *codexParams    `json:"params,omitempty"`
		Result any             `json:"result,omitempty"`
		Error  *rpcError       `json:"error,omitempty"`
	}
	rpcError struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	}
	codexParams struct {
		ThreadID   string      `json:"threadId"`
		TurnID     string      `json:"turnId,omitempty"`
		Turn       *codexTurn  `json:"turn,omitempty"`
		Item       *codexItem  `json:"item,omitempty"`
		ItemID     string      `json:"itemId,omitempty"`
		Delta      string      `json:"delta,omitempty"`
		TokenUsage *codexUsage `json:"tokenUsage,omitempty"`
	}
	codexTurn struct {
		ID     string       `json:"id"`
		Status string       `json:"status"`
		Items  []codexItem  `json:"items"`
		Error  *turnFailure `json:"error"`
	}
	turnFailure struct {
		Message string `json:"message"`
	}
	codexItem struct {
		Type      string          `json:"type"`
		ID        string          `json:"id"`
		ClientID  string          `json:"clientId,omitempty"`
		Text      string          `json:"text,omitempty"`
		Phase     string          `json:"phase,omitempty"`
		Server    string          `json:"server,omitempty"`
		Tool      string          `json:"tool,omitempty"`
		Status    string          `json:"status,omitempty"`
		Arguments json.RawMessage `json:"arguments,omitempty"`
		Result    *mcpResult      `json:"result,omitempty"`
		Error     *turnFailure    `json:"error,omitempty"`
	}
	mcpResult struct {
		Content    []mcpText       `json:"content"`
		Structured json.RawMessage `json:"structuredContent"`
	}
	mcpText struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	codexUsage struct {
		Total codexTokens `json:"total"`
		Last  codexTokens `json:"last"`
	}
	codexTokens struct {
		Input     int `json:"inputTokens"`
		Cached    int `json:"cachedInputTokens"`
		Output    int `json:"outputTokens"`
		Reasoning int `json:"reasoningOutputTokens"`
		Total     int `json:"totalTokens"`
	}
	initializeResult struct {
		UserAgent string `json:"userAgent"`
	}
	threadResult struct {
		Thread struct {
			ID    string      `json:"id"`
			Turns []codexTurn `json:"turns"`
		} `json:"thread"`
		Model    string `json:"model"`
		Cwd      string `json:"cwd"`
		Approval string `json:"approvalPolicy"`
		Sandbox  struct {
			Type string `json:"type"`
		} `json:"sandbox"`
	}
	turnResult struct {
		Turn codexTurn `json:"turn"`
	}
	// turnParams is a turn/start: its thread and prompt, the overrides Codex keeps for this and later turns, and the
	// outputSchema of this turn alone.
	turnParams struct {
		ThreadID string `json:"threadId"`
		ClientID string `json:"clientUserMessageId"`
		Input    []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"input"`
		Model    string `json:"model"`
		Effort   string `json:"effort"`
		Approval string `json:"approvalPolicy"`
		Sandbox  *struct {
			Type string `json:"type"`
		} `json:"sandboxPolicy"`
		Schema json.RawMessage `json:"outputSchema"`
	}
	historyEntry struct {
		Item codexItem `json:"item"`
	}
	historyPage struct {
		Data []historyEntry `json:"data"`
		Next *string        `json:"nextCursor"`
	}
)

// codexServer serves the Codex app-server protocol for one launch and the one thread it runs: the launch's -c
// options, the Codex home that keeps the thread's history, the policy in effect after the latest turn's overrides and
// the thread's running token totals.
type codexServer struct {
	writer
	turn                      func(context.Context, Request) (Reply, error)
	args                      []string
	launch                    codexOptions
	ready, resumed            bool
	home, thread, model       string
	effort, sandbox, approval string
	input, output             int
}

func (c *codexServer) handle(ctx context.Context, line []byte) error {
	var msg struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Params json.RawMessage `json:"params"`
	}
	if err := json.Unmarshal(line, &msg); err != nil {
		return fmt.Errorf("peer: codex input is not JSON (%T)", err)
	}
	// A notification, such as initialized, needs no answer, and the peer asks nothing a response could answer.
	if len(msg.ID) == 0 || msg.Method == "" {
		return nil
	}
	if msg.Method == "initialize" {
		c.ready, c.launch = true, launchOptions(c.args)
		c.effort = c.launch.effort
		return c.send(rpcFrame{ID: msg.ID, Result: initializeResult{UserAgent: peerVersion}})
	}
	if !c.ready {
		return c.refuse(msg.ID, rpcInvalidRequest, "not initialized")
	}
	switch msg.Method {
	case "thread/start":
		return c.open(msg.ID, msg.Params, false)
	case "thread/resume":
		return c.open(msg.ID, msg.Params, true)
	case "thread/items/list":
		return c.list(msg.ID, msg.Params)
	case "turn/start":
		return c.prompt(ctx, msg.ID, msg.Params)
	case "account/read":
		return c.account(msg.ID, msg.Params)
	case "mcpServerStatus/list":
		return c.send(rpcFrame{ID: msg.ID, Result: c.mcpStatus()})
	}
	return c.refuse(msg.ID, rpcNoMethod, "the journey peer does not serve "+msg.Method)
}

// open starts or resumes the launch's one thread under the model, directory and policies the request names, or the
// launch's sandbox and approval where it names none, and answers with the thread as the app-server does. A request
// the peer cannot carry out is refused. A resumed thread keeps the history earlier processes recorded under
// CODEX_HOME; one never recorded resumes empty.
func (c *codexServer) open(id, raw json.RawMessage, resume bool) error {
	var params struct {
		ThreadID string `json:"threadId"`
		Model    string `json:"model"`
		Cwd      string `json:"cwd"`
		Sandbox  string `json:"sandbox"`
		Approval string `json:"approvalPolicy"`
	}
	if err := json.Unmarshal(raw, &params); err != nil {
		return c.refuse(id, rpcInvalidParams, "unreadable thread params")
	}
	sandbox, approval := c.launch.sandbox, c.launch.approval
	if params.Sandbox != "" {
		sandbox = sandboxType(params.Sandbox)
	}
	if params.Approval != "" {
		approval = params.Approval
	}
	switch {
	case c.thread != "":
		return c.refuse(id, rpcInvalidRequest, "the journey peer serves one thread")
	case sandbox == "":
		return c.refuse(id, rpcInvalidParams, "unsupported sandbox "+params.Sandbox)
	case params.Model == "":
		return c.refuse(id, rpcInvalidParams, "the journey peer needs a model")
	case resume && !validThread(params.ThreadID):
		return c.refuse(id, rpcInvalidParams, "no thread to resume")
	}
	// Codex would fall back to the user's own home. The peer never does.
	home := os.Getenv("CODEX_HOME")
	if !filepath.IsAbs(home) {
		return errors.New("peer: codex needs an absolute CODEX_HOME for its threads")
	}
	thread := params.ThreadID
	if !resume {
		var err error
		if thread, err = transport.RandomUUID(); err != nil {
			return fmt.Errorf("peer: codex thread id: %w", err)
		}
	}
	c.home, c.thread, c.model, c.resumed = home, thread, params.Model, resume
	c.sandbox, c.approval = sandbox, approval
	var result threadResult
	result.Thread.ID, result.Thread.Turns = thread, []codexTurn{}
	result.Model, result.Cwd, result.Approval, result.Sandbox.Type = params.Model, params.Cwd, approval, sandbox
	return c.send(rpcFrame{ID: id, Result: result})
}

// sandboxType is the tagged sandbox policy a thread reply carries for the sandbox mode a request names, or empty for
// a mode Codex does not have.
func sandboxType(mode string) string {
	switch mode {
	case "read-only":
		return "readOnly"
	case "workspace-write":
		return "workspaceWrite"
	case "danger-full-access":
		return "dangerFullAccess"
	}
	return ""
}

// list answers thread/items/list with one page of the thread's recorded items, newest first, and the cursor of the
// next older page. A cursor is the count of items older than its page, so it stays valid as the thread grows. Each page
// is recorded as this process answered it before the answer is written (see CodexHistoryPages).
func (c *codexServer) list(id, raw json.RawMessage) error {
	var params struct {
		ThreadID string  `json:"threadId"`
		Cursor   *string `json:"cursor"`
		Limit    int     `json:"limit"`
		Sort     string  `json:"sortDirection"`
	}
	if err := json.Unmarshal(raw, &params); err != nil || c.thread == "" || params.ThreadID != c.thread {
		return c.refuse(id, rpcInvalidParams, "history of an unknown thread")
	}
	if params.Sort != "desc" {
		return c.refuse(id, rpcInvalidParams, "the journey peer lists history newest first only")
	}
	items, err := readHistory(c.home, c.thread)
	if err != nil {
		return err
	}
	end := len(items)
	if params.Cursor != nil {
		at, convErr := strconv.Atoi(*params.Cursor)
		if convErr != nil || at <= 0 || at > len(items) {
			return c.refuse(id, rpcInvalidParams, "invalid history cursor")
		}
		end = at
	}
	start := 0
	if params.Limit > 0 {
		start = max(0, end-params.Limit)
	}
	page := historyPage{Data: make([]historyEntry, 0, end-start)}
	for i := end - 1; i >= start; i-- {
		page.Data = append(page.Data, historyEntry{Item: items[i]})
	}
	if start > 0 {
		next := strconv.Itoa(start)
		page.Next = &next
	}
	if pageErr := recordPage(c.home, c.thread, HistoryPage{
		Process: os.Getpid(), Cursor: params.Cursor, Next: page.Next, Items: len(page.Data),
	}); pageErr != nil {
		return pageErr
	}
	return c.send(rpcFrame{ID: id, Result: page})
}

// account answers the account read a native holder makes with the peer's synthetic ChatGPT account. The peer holds
// no token, so it refuses a refresh.
func (c *codexServer) account(id, raw json.RawMessage) error {
	var params struct {
		Refresh bool `json:"refreshToken"`
	}
	if len(raw) > 0 && json.Unmarshal(raw, &params) != nil {
		return c.refuse(id, rpcInvalidParams, "unreadable account params")
	}
	if params.Refresh {
		return c.refuse(id, rpcInvalidRequest, "the journey peer has no token to refresh")
	}
	return c.send(rpcFrame{ID: id, Result: object{
		"account":            object{keyType: "chatgpt"},
		"requiresOpenaiAuth": true,
		"userId":             peerUser,
		"workspaceRouting":   object{"chatgptAccountId": peerWorkspace},
	}})
}

// mcpStatus lists the MCP servers the launch configured, in one page.
func (c *codexServer) mcpStatus() object {
	servers := make([]object, 0, len(c.launch.mcp))
	for _, name := range c.launch.mcp {
		servers = append(servers, object{
			keyName: name, "tools": object{}, "resources": []any{}, "resourceTemplates": []any{},
			"authStatus": "unsupported",
		})
	}
	return object{"data": servers, "nextCursor": nil}
}

// prompt runs one turn/start. The thread takes the user message into its history first, and the backend then answers
// the turn, learning the policy it runs under. The answer is written as the app-server writes a turn: its receipt, the
// turn started, the user message taken in, the backend's answer, the usage and the turn completed. A held answer writes
// nothing, so the driver never learns that the thread took the prompt (see Reply.Hold).
func (c *codexServer) prompt(ctx context.Context, id, raw json.RawMessage) error {
	var params turnParams
	if err := json.Unmarshal(raw, &params); err != nil || c.thread == "" || params.ThreadID != c.thread {
		return c.refuse(id, rpcInvalidParams, "turn for an unknown thread")
	}
	policy, refusal := c.apply(params)
	if policy == nil {
		return c.refuse(id, rpcInvalidParams, refusal)
	}
	parts := make([]string, 0, len(params.Input))
	for _, input := range params.Input {
		if input.Type == keyText {
			parts = append(parts, input.Text)
		}
	}
	text := strings.Join(parts, "\n")
	turnID, err := transport.RandomUUID()
	if err != nil {
		return fmt.Errorf("peer: codex turn id: %w", err)
	}
	user := codexItem{Type: userItem, ID: turnID + "-user", ClientID: params.ClientID}
	if historyErr := appendHistory(c.home, c.thread, []codexItem{user}); historyErr != nil {
		return historyErr
	}
	reply, err := c.turn(ctx, Request{
		Harness: codexHarness, Model: c.model, Prompt: text, Session: c.thread, Args: slices.Clone(c.args),
		Policy: policy,
	})
	if err != nil {
		return fmt.Errorf("peer: codex turn: %w", err)
	}
	if reply.Hold {
		return nil
	}
	running := codexTurn{ID: turnID, Status: "inProgress", Items: []codexItem{}}
	if sendErr := c.send(
		rpcFrame{ID: id, Result: turnResult{Turn: running}},
		c.note("turn/started", codexParams{Turn: &running}),
		c.note(itemStarted, codexParams{TurnID: turnID, Item: &user}),
		c.note(itemCompleted, codexParams{TurnID: turnID, Item: &user}),
	); sendErr != nil {
		return sendErr
	}
	return c.end(turnID, len(text), reply)
}

// apply takes a turn's overrides into the thread, which Codex keeps for later turns, and returns the policy the turn
// runs under, or nil and why the turn is refused.
func (c *codexServer) apply(params turnParams) (*Policy, string) {
	if params.Sandbox != nil {
		switch params.Sandbox.Type {
		case "readOnly", "workspaceWrite", "dangerFullAccess":
			c.sandbox = params.Sandbox.Type
		default:
			return nil, "unsupported sandbox policy " + params.Sandbox.Type
		}
	}
	if params.Model != "" {
		c.model = params.Model
	}
	if params.Effort != "" {
		c.effort = params.Effort
	}
	if params.Approval != "" {
		c.approval = params.Approval
	}
	schema := params.Schema
	if string(schema) == "null" {
		schema = nil
	}
	return &Policy{
		Effort: c.effort, Sandbox: c.sandbox, Approval: c.approval, MCP: slices.Clone(c.launch.mcp),
		Schema: schema, ShellTool: c.launch.shell, Resumed: c.resumed,
	}, ""
}

// end ends turn turnID with reply: its MCP tool calls, the final answer unless the turn failed, the token usage of the
// turn and of the thread so far, and the turn completed or failed with the reply's text. A structured return is the
// final answer, as Codex answers under an outputSchema. input is the size of the prompt.
func (c *codexServer) end(turnID string, input int, reply Reply) error {
	frames, recorded, err := c.toolFrames(turnID, reply.Calls)
	if err != nil {
		return err
	}
	done := codexTurn{ID: turnID, Status: completed, Items: []codexItem{}}
	output := 0
	if reply.Fail {
		done.Status, done.Error = "failed", &turnFailure{Message: reply.Text}
	} else {
		text := reply.Text
		if len(reply.Structured) > 0 {
			text = string(reply.Structured)
		}
		output = len(text)
		answer := codexItem{Type: "agentMessage", ID: turnID + "-answer", Phase: "final_answer"}
		final := answer
		final.Text = text
		recorded = append(recorded, answer)
		frames = append(frames,
			c.note(itemStarted, codexParams{TurnID: turnID, Item: &answer}),
			c.note("item/agentMessage/delta", codexParams{TurnID: turnID, ItemID: answer.ID, Delta: text}),
			c.note(itemCompleted, codexParams{TurnID: turnID, Item: &final}),
		)
	}
	if historyErr := appendHistory(c.home, c.thread, recorded); historyErr != nil {
		return historyErr
	}
	c.input, c.output = c.input+input, c.output+output
	usage := codexUsage{Total: tokens(c.input, c.output), Last: tokens(input, output)}
	return c.send(append(frames,
		c.note("thread/tokenUsage/updated", codexParams{TurnID: turnID, TokenUsage: &usage}),
		c.note("turn/completed", codexParams{Turn: &done}),
	)...)
}

// toolFrames returns the frames of the MCP tool calls of turn turnID, each started and then completed with its output
// or failed with it as the error, and the items to record in the thread's history. A call names its tool and one of
// the launch's MCP servers, as "mcp__server__tool" or "server.tool".
func (c *codexServer) toolFrames(turnID string, calls []ToolCall) ([]any, []codexItem, error) {
	frames := make([]any, 0, 2*len(calls))
	items := make([]codexItem, 0, len(calls))
	for i, call := range calls {
		server, tool, ok := c.launch.server(call.Name)
		if !ok {
			return nil, nil, fmt.Errorf("peer: codex tool %q is on no MCP server of the launch", call.Name)
		}
		arguments := call.Input
		if len(arguments) == 0 {
			arguments = json.RawMessage("{}")
		}
		running := codexItem{
			Type: mcpItem, ID: fmt.Sprintf("%s-tool-%d", turnID, i), Server: server, Tool: tool,
			Status: "inProgress", Arguments: arguments,
		}
		finished := running
		if call.Failed {
			finished.Status, finished.Error = "failed", &turnFailure{Message: call.Output}
		} else {
			finished.Status = completed
			finished.Result = &mcpResult{Content: []mcpText{{Type: keyText, Text: call.Output}}}
		}
		frames = append(frames,
			c.note(itemStarted, codexParams{TurnID: turnID, Item: &running}),
			c.note(itemCompleted, codexParams{TurnID: turnID, Item: &finished}),
		)
		items = append(items, running)
	}
	return frames, items, nil
}

// tokens is a token count. The peer counts the bytes of the prompt and of the answer.
func tokens(input, output int) codexTokens {
	return codexTokens{Input: input, Output: output, Total: input + output}
}

func (c *codexServer) note(method string, params codexParams) rpcFrame {
	params.ThreadID = c.thread
	return rpcFrame{Method: method, Params: &params}
}

func (c *codexServer) refuse(id json.RawMessage, code int, message string) error {
	return c.send(rpcFrame{ID: id, Error: &rpcError{Code: code, Message: message}})
}

// codexOptions is what the app-server's -c options set that the peer reports: the reasoning effort baseline, the
// sandbox and approval defaults, the MCP servers in the order configured and whether the shell tool is on.
type codexOptions struct {
	effort, sandbox, approval string
	mcp                       []string
	shell                     bool
}

// launchOptions reads the -c options of an app-server argv as Codex does. A later option overrides an earlier one.
func launchOptions(args []string) codexOptions {
	opts := codexOptions{shell: true}
	for i := 0; i < len(args)-1; i++ {
		if args[i] != "-c" && args[i] != "--config" {
			continue
		}
		i++
		key, value, _ := strings.Cut(args[i], "=")
		key, value = strings.TrimSpace(key), tomlValue(value)
		switch {
		case key == "model_reasoning_effort":
			opts.effort = value
		case key == "sandbox_mode":
			opts.sandbox = sandboxType(value)
		case key == "approval_policy":
			opts.approval = value
		case key == "features.shell_tool":
			opts.shell = value != "false"
		case strings.HasPrefix(key, "mcp_servers."):
			name, _, _ := strings.Cut(strings.TrimPrefix(key, "mcp_servers."), ".")
			if name != "" && !slices.Contains(opts.mcp, name) {
				opts.mcp = append(opts.mcp, name)
			}
		}
	}
	return opts
}

// tomlValue is a -c value as Codex reads it: a quoted string unquoted, and any other value as written.
func tomlValue(raw string) string {
	raw = strings.TrimSpace(raw)
	var text string
	if json.Unmarshal([]byte(raw), &text) == nil {
		return text
	}
	return raw
}

// server resolves a tool call's name to the configured MCP server it names and the tool on it. A call names its server
// as Claude names an MCP tool (mcp__server__tool) or as Codex does (server.tool). Where server names nest, the longest
// configured name the call names is its server. Any other name is on none of the launch's servers.
func (o codexOptions) server(name string) (string, string, bool) {
	var server, tool string
	for _, candidate := range o.mcp {
		for _, prefix := range []string{"mcp__" + candidate + "__", candidate + "."} {
			rest, found := strings.CutPrefix(name, prefix)
			if found && rest != "" && len(candidate) > len(server) {
				server, tool = candidate, rest
			}
		}
	}
	return server, tool, server != ""
}
