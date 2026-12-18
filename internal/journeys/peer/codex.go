package peer

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/joshsymonds/orrery/internal/engine/transport"
)

// The JSON-RPC error codes the Codex peer answers with.
const (
	rpcInvalidRequest = -32600
	rpcNoMethod       = -32601
	rpcInvalidParams  = -32602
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
		Type     string `json:"type"`
		ID       string `json:"id"`
		ClientID string `json:"clientId,omitempty"`
		Text     string `json:"text,omitempty"`
		Phase    string `json:"phase,omitempty"`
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
)

// codexServer serves the Codex app-server protocol for one launch and the one thread it runs, with the thread's running
// token totals.
type codexServer struct {
	writer
	turn          func(context.Context, Request) (Reply, error)
	args          []string
	ready         bool
	thread, model string
	input, output int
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
		c.ready = true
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
	case "turn/start":
		return c.prompt(ctx, msg.ID, msg.Params)
	}
	return c.refuse(msg.ID, rpcNoMethod, "the journey peer does not serve "+msg.Method)
}

// open starts or resumes the launch's one thread under the model, directory and policies the request names, and
// answers with the thread as the app-server does. A request the peer cannot carry out is refused.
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
	sandbox := sandboxType(params.Sandbox)
	switch {
	case c.thread != "":
		return c.refuse(id, rpcInvalidRequest, "the journey peer serves one thread")
	case sandbox == "":
		return c.refuse(id, rpcInvalidParams, "unsupported sandbox "+params.Sandbox)
	case params.Model == "":
		return c.refuse(id, rpcInvalidParams, "the journey peer needs a model")
	case resume && params.ThreadID == "":
		return c.refuse(id, rpcInvalidParams, "no thread to resume")
	}
	thread := params.ThreadID
	if !resume {
		var err error
		if thread, err = transport.RandomUUID(); err != nil {
			return fmt.Errorf("peer: codex thread id: %w", err)
		}
	}
	c.thread, c.model = thread, params.Model
	var result threadResult
	result.Thread.ID, result.Thread.Turns = thread, []codexTurn{}
	result.Model, result.Cwd, result.Approval, result.Sandbox.Type = params.Model, params.Cwd, params.Approval, sandbox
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

// prompt runs one turn/start as a turn: its receipt, the turn started, the user message taken in, the backend's
// answer, the usage and the turn completed, as the app-server writes them.
func (c *codexServer) prompt(ctx context.Context, id, raw json.RawMessage) error {
	var params struct {
		ThreadID string `json:"threadId"`
		ClientID string `json:"clientUserMessageId"`
		Input    []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"input"`
	}
	if err := json.Unmarshal(raw, &params); err != nil || c.thread == "" || params.ThreadID != c.thread {
		return c.refuse(id, rpcInvalidParams, "turn for an unknown thread")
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
	running := codexTurn{ID: turnID, Status: "inProgress", Items: []codexItem{}}
	user := codexItem{Type: "userMessage", ID: turnID + "-user", ClientID: params.ClientID}
	if sendErr := c.send(
		rpcFrame{ID: id, Result: turnResult{Turn: running}},
		c.note("turn/started", codexParams{Turn: &running}),
		c.note("item/started", codexParams{TurnID: turnID, Item: &user}),
		c.note("item/completed", codexParams{TurnID: turnID, Item: &user}),
	); sendErr != nil {
		return sendErr
	}
	reply, err := c.turn(ctx, Request{
		Harness: codexHarness, Model: c.model, Prompt: text, Session: c.thread, Args: slices.Clone(c.args),
	})
	if err != nil {
		return fmt.Errorf("peer: codex turn: %w", err)
	}
	return c.end(turnID, len(text), reply)
}

// end ends turn turnID with reply: the final answer unless the turn failed, the token usage of the turn and of the
// thread so far, and the turn completed or failed with the reply's text. input is the size of the prompt.
func (c *codexServer) end(turnID string, input int, reply Reply) error {
	done := codexTurn{ID: turnID, Status: completed, Items: []codexItem{}}
	var frames []any
	output := 0
	if reply.Fail {
		done.Status, done.Error = "failed", &turnFailure{Message: reply.Text}
	} else {
		output = len(reply.Text)
		answer := codexItem{Type: "agentMessage", ID: turnID + "-answer", Phase: "final_answer"}
		final := answer
		final.Text = reply.Text
		frames = append(frames,
			c.note("item/started", codexParams{TurnID: turnID, Item: &answer}),
			c.note("item/agentMessage/delta", codexParams{TurnID: turnID, ItemID: answer.ID, Delta: reply.Text}),
			c.note("item/completed", codexParams{TurnID: turnID, Item: &final}),
		)
	}
	c.input, c.output = c.input+input, c.output+output
	usage := codexUsage{Total: tokens(c.input, c.output), Last: tokens(input, output)}
	return c.send(append(frames,
		c.note("thread/tokenUsage/updated", codexParams{TurnID: turnID, TokenUsage: &usage}),
		c.note("turn/completed", codexParams{Turn: &done}),
	)...)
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
