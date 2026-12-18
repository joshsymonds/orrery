// Package peer runs scripted stand-ins for the claude and codex executables. Each speaks its harness's production
// protocol on stdin and stdout, Claude Code's stream-json and the Codex app-server's JSON-RPC, so the production drivers
// talk to it as to the real binary. Every prompt becomes one turn the caller's backend answers, and the answer returns
// as the harness's own turn, with its usage and result.
package peer

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
)

// The harnesses a peer stands in for, by the executable's name.
const (
	claudeHarness = "claude"
	codexHarness  = "codex"
)

// peerVersion is the version a peer reports for itself where the harness reports its own.
const keyName = "name"

const peerVersion = "orrery-journey-peer"

// completed is how both protocols spell a finished prompt or turn.
const completed = "completed"

// Request is one turn a peer asks its backend to answer: the harness, the model the launch or thread runs, the
// prompt's text, the session or thread id the turn runs in and the arguments the peer was launched with.
type Request struct {
	Harness string   `json:"harness"`
	Model   string   `json:"model"`
	Prompt  string   `json:"prompt"`
	Session string   `json:"session"`
	Args    []string `json:"args"`
	Policy  *Policy  `json:"policy,omitempty"`
	// BaseURL is the ANTHROPIC_BASE_URL a Claude launch resolved, "" for none. It stays in the peer's process: no
	// encoding of a Request carries it.
	BaseURL string `json:"-"`
}

// Reply is the backend's answer to a turn: the text the model answers with or, when Fail is set, the error text the
// turn ends with. Hold answers nothing at all: the Codex peer has taken the prompt into its thread and writes neither a
// receipt nor any turn frame for it, as an app-server whose holder is lost before the driver reads the receipt. The
// Claude peer likewise leaves the prompt outstanding without a result.
type Reply struct {
	Text       string          `json:"text"`
	Fail       bool            `json:"fail"`
	Hold       bool            `json:"hold,omitempty"`
	Structured json.RawMessage `json:"structured,omitempty"`
	Calls      []ToolCall      `json:"calls,omitempty"`
}

// Main runs the peer for harness, "claude" or "codex", as that executable launched with this process's arguments and
// environment. It reads the harness protocol from in, writes it to out and asks turn to answer each prompt. It returns
// nil once in ends, and an error when harness is unknown, a frame cannot be read or written, turn fails or ctx ends. No
// error it returns quotes a prompt.
func Main(
	ctx context.Context,
	harness string,
	in io.Reader,
	out io.Writer,
	turn func(context.Context, Request) (Reply, error),
) error {
	return run(ctx, harness, os.Args[1:], os.Getenv, in, out, turn)
}

// handler serves one input line of a harness protocol.
type handler interface {
	handle(ctx context.Context, line []byte) error
}

// run is Main with the launch arguments args and the process environment getenv reads. It serves in line by line until
// in ends. ctx is checked between lines and bounds each turn; a holder ends a peer that waits for input by closing its
// stdin.
func run(
	ctx context.Context,
	harness string,
	args []string,
	getenv func(string) string,
	in io.Reader,
	out io.Writer,
	turn func(context.Context, Request) (Reply, error),
) error {
	var serve handler
	switch harness {
	case claudeHarness:
		launch, err := newClaude(args, getenv, out, turn)
		if err != nil {
			return err
		}
		serve = launch
	case codexHarness:
		serve = &codexServer{writer: writer{out: out}, turn: turn, args: args}
	default:
		return fmt.Errorf("peer: unknown harness %q", harness)
	}
	if turn == nil {
		return errors.New("peer: no turn backend")
	}
	lines := bufio.NewReader(in)
	for {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("peer: %w", err)
		}
		line, readErr := lines.ReadBytes('\n')
		if len(bytes.TrimSpace(line)) > 0 {
			if err := serve.handle(ctx, line); err != nil {
				return err
			}
		}
		if errors.Is(readErr, io.EOF) {
			return nil
		}
		if readErr != nil {
			return fmt.Errorf("peer: read input: %w", readErr)
		}
	}
}

// writer writes frames to the harness's stdout, one JSON line each.
type writer struct {
	out io.Writer
}

func (w writer) send(frames ...any) error {
	for _, frame := range frames {
		data, err := json.Marshal(frame)
		if err != nil {
			return fmt.Errorf("peer: encode frame: %w", err)
		}
		if _, err = w.out.Write(append(data, '\n')); err != nil {
			return fmt.Errorf("peer: write frame: %w", err)
		}
	}
	return nil
}

// Policy carries the effective settings the executable received, not the
// expected values configured by a scenario. It stays inside the fixture.
type Policy struct {
	Agent, Effort, PermissionMode, Sandbox, Approval string
	Tools, Disallowed, MCP                           []string
	Schema                                           json.RawMessage
	ShellTool, Resumed                               bool
}

// ToolCall describes a completed tool exchange observed by the peer.
type ToolCall struct {
	Name   string
	Input  json.RawMessage
	Output string
	Failed bool
}
