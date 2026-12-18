package peer

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/engine/transport"
	"github.com/joshsymonds/orrery/internal/engine/wire"
	"github.com/joshsymonds/orrery/internal/roles"
	"github.com/joshsymonds/orrery/internal/stamp"
)

// The production Claude session runs a conversation against the peer: each prompt reaches the backend once with the
// launch's identity and argv, and the reply comes back as Claude's own stream-json turn.
func TestClaudePeerServesProductionSession(t *testing.T) {
	t.Parallel()
	for name, resume := range map[string]string{"fresh": "", "resumed": "fixture-saved-session"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			cfg := claudeConfig(t)
			cfg.Resume = resume
			args := claudeArgs(t, cfg)
			rec := &recorder{reply: Reply{Text: fixtureAnswer}}
			c := openClaude(t, cfg, rec.turn)

			if err := c.prompt("p1", fixturePrompt); err != nil {
				t.Fatal(err)
			}
			first := turnEvents(t, c.lines)
			started := only[session.Started](t, first)
			if started.SessionID == "" || resume != "" && started.SessionID != resume ||
				started.Model != "fixture-claude" || started.PermissionMode != "default" {
				t.Fatalf("started: %+v", started)
			}
			ended := only[session.TurnEnded](t, first)
			if ended.IsError || ended.Subtype != "success" || ended.Result != fixtureAnswer ||
				!slices.Equal(ended.Answered, []string{"p1"}) || ended.Unanswered != 0 {
				t.Fatalf("turn end: %+v", ended)
			}
			if !slices.Equal(assistantTexts(first), []string{fixtureAnswer}) {
				t.Fatalf("assistant text: %q", assistantTexts(first))
			}
			if states := lifecycleOf(first, "p1"); !slices.Contains(states, session.LifecycleStarted) ||
				!slices.Contains(states, session.LifecycleCompleted) {
				t.Fatalf("prompt lifecycle: %v", states)
			}

			if err := c.prompt("p2", "fixture follow-up"); err != nil {
				t.Fatal(err)
			}
			second := only[session.TurnEnded](t, turnEvents(t, c.lines))
			if !slices.Equal(second.Answered, []string{"p2"}) || second.Result != fixtureAnswer {
				t.Fatalf("second turn end: %+v", second)
			}

			want := []Request{
				{
					Harness: "claude",
					Model:   "fixture-claude",
					Prompt:  fixturePrompt,
					Session: started.SessionID,
					Args:    args,
				},
				{
					Harness: "claude",
					Model:   "fixture-claude",
					Prompt:  "fixture follow-up",
					Session: started.SessionID,
					Args:    args,
				},
			}
			if got := rec.requests(); !reflect.DeepEqual(got, want) {
				t.Fatalf("backend requests:\n got %+v\nwant %+v", got, want)
			}
			awaitCleanExit(t, c)
		})
	}
}

// A step launched as production launches one runs its --agent from the --agents definitions: claude's init names the
// agent, lists the definition's tools with StructuredOutput only where the definition allows it, and runs the
// definition's model. The backend sees the policy the executable actually received. The scripted tool exchanges stream
// in order before the answer, and the structured return reaches the turn end as the result's structured_output.
func TestClaudePeerRunsAStepAsItsAgent(t *testing.T) {
	t.Parallel()
	const (
		schema = `{"type":"object","properties":{"status":{"type":"string"}},"required":["status"]}`
		mcp    = `{"mcpServers":{"orrery":{"type":"stdio","command":"/bin/orrery","args":["mcp","--step"]}}}`
		custom = `{"fixture-custom":{"description":"fixture","prompt":"fixture custom prompt",` +
			`"model":"fixture-custom-model","tools":["Read"]}}`
	)
	agent, agents, err := session.StepAgents(roles.Role{
		Name: "fixture-reviewer", Harness: roles.HarnessClaude, Model: "fixture-step-model", Effort: "high",
		Prompt: "fixture role prompt", Allow: []string{"Read", "Grep"}, Deny: []string{"Bash"},
	}, true)
	if err != nil {
		t.Fatal(err)
	}
	rendered := Policy{
		Agent: agent, Effort: "high", PermissionMode: "bypassPermissions",
		Tools: []string{"Read", "Grep", "StructuredOutput"}, Disallowed: []string{"Bash"},
		MCP: []string{"orrery"}, Schema: json.RawMessage(schema),
	}
	resumed := rendered
	resumed.Resumed = true
	cases := map[string]struct {
		agents, resume, model string
		policy                Policy
		returns               bool
	}{
		"rendered role": {
			agents: agents, model: "fixture-step-model", policy: rendered, returns: true,
		},
		"resumed": {
			agents: agents, resume: "fixture-saved-step", model: "fixture-step-model", policy: resumed, returns: true,
		},
		"custom definition without the return tool": {
			agents: custom, model: "fixture-custom-model", policy: Policy{
				Agent: "fixture-custom", PermissionMode: "bypassPermissions", Tools: []string{"Read"},
				MCP: []string{"orrery"}, Schema: json.RawMessage(schema),
			},
		},
	}
	calls := []ToolCall{
		{Name: "Read", Input: json.RawMessage(`{"file_path":"README.md"}`), Output: "fixture readme"},
		{Name: "Grep", Input: json.RawMessage(`{"pattern":"fixture"}`), Output: "fixture grep failure", Failed: true},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			cfg := claudeConfig(t)
			cfg.Model, cfg.PermissionMode, cfg.Resume = "", "bypassPermissions", tc.resume
			cfg.Agent, cfg.Agents, cfg.Effort = tc.policy.Agent, tc.agents, tc.policy.Effort
			cfg.MCPConfig, cfg.Schema = mcp, schema
			reply := Reply{Text: fixtureAnswer, Calls: calls}
			if tc.returns {
				reply.Structured = json.RawMessage(`{"status":"done"}`)
			}
			rec := &recorder{reply: reply}
			c := openClaude(t, cfg, rec.turn)
			if err := c.prompt("s1", fixturePrompt); err != nil {
				t.Fatal(err)
			}
			events := turnEvents(t, c.lines)

			started := only[session.Started](t, events)
			listed := func(tool string) bool { return slices.Contains(started.Tools, tool) }
			unlisted := func(tool string) bool { return !listed(tool) }
			if !slices.Contains(started.Agents, tc.policy.Agent) || started.Model != tc.model ||
				tc.resume != "" && started.SessionID != tc.resume || listed("StructuredOutput") != tc.returns ||
				slices.ContainsFunc(tc.policy.Tools, unlisted) || slices.ContainsFunc(tc.policy.Disallowed, listed) {
				t.Fatalf("init: %+v", started)
			}
			if got := only[session.TurnEnded](t, events).StructuredOutput; string(got) != string(reply.Structured) {
				t.Fatalf("structured output %s, want %s", got, reply.Structured)
			}

			var trail, callIDs, resultIDs []string
			for _, event := range events {
				switch ev := event.(type) {
				case session.Block:
					switch {
					case ev.Kind == session.BlockToolCall:
						trail = append(trail, "call "+ev.Name+" "+string(ev.Input))
						callIDs = append(callIDs, ev.ToolUseID)
					case ev.Kind == session.BlockToolResult:
						var output string
						if err := json.Unmarshal(ev.Content, &output); err != nil {
							t.Fatalf("tool result content %s: %v", ev.Content, err)
						}
						trail = append(trail, fmt.Sprintf("result %s failed=%t", output, ev.IsError))
						resultIDs = append(resultIDs, ev.ToolUseID)
					case ev.Kind == session.BlockText && ev.Role == "assistant":
						trail = append(trail, "answer "+ev.Text)
					}
				case session.TurnEnded:
					trail = append(trail, "end")
				}
			}
			want := []string{
				`call Read {"file_path":"README.md"}`, "result fixture readme failed=false",
				`call Grep {"pattern":"fixture"}`, "result fixture grep failure failed=true",
				"answer " + fixtureAnswer, "end",
			}
			if !slices.Equal(trail, want) || !slices.Equal(callIDs, resultIDs) || slices.Contains(callIDs, "") ||
				len(callIDs) != 2 || callIDs[0] == callIDs[1] {
				t.Fatalf("turn trail %q with call ids %q and result ids %q, want %q", trail, callIDs, resultIDs, want)
			}

			wantRequests := []Request{{
				Harness: "claude", Model: tc.model, Prompt: fixturePrompt, Session: started.SessionID,
				Args: claudeArgs(t, cfg), Policy: &tc.policy,
			}}
			if got := rec.requests(); !reflect.DeepEqual(got, wantRequests) {
				t.Fatalf("backend requests:\n got %+v\nwant %+v", got, wantRequests)
			}
			awaitCleanExit(t, c)
		})
	}
}

// The peer answers Claude's initialize control request under its id before any turn, and ends a turn with a result
// that carries usage for the launched model, then reports the session idle.
func TestClaudePeerFrames(t *testing.T) {
	t.Parallel()
	cfg := claudeConfig(t)
	rec := &recorder{reply: Reply{Text: fixtureAnswer}}
	p := startPeer(t, "claude", claudeArgs(t, cfg), rec.turn)
	stream := transport.New(p.stdin, p.stdout, transport.WithRawLines())
	t.Cleanup(func() { stream.Close() })
	read := func() []byte {
		t.Helper()
		line, ok := <-stream.Lines()
		if !ok {
			t.Fatalf("peer output ended: %v", <-stream.Done())
		}
		return line
	}

	if err := stream.SendInitialize("orrery-initialize", nil); err != nil {
		t.Fatal(err)
	}
	var control struct {
		Type     string `json:"type"`
		Response struct {
			Subtype   string          `json:"subtype"`
			RequestID string          `json:"request_id"`
			Response  json.RawMessage `json:"response"`
		} `json:"response"`
	}
	if err := json.Unmarshal(read(), &control); err != nil {
		t.Fatal(err)
	}
	if control.Type != "control_response" || control.Response.Subtype != "success" ||
		control.Response.RequestID != "orrery-initialize" || len(control.Response.Response) == 0 ||
		control.Response.Response[0] != '{' {
		t.Fatalf("initialize reply: %+v", control)
	}
	if len(rec.requests()) != 0 {
		t.Fatal("initialize reached the backend as a turn")
	}

	if err := stream.SendUserMessageWithUUID("u1", fixturePrompt); err != nil {
		t.Fatal(err)
	}
	var (
		opened *wire.SDKSystemMessage
		result *wire.SDKResultSuccess
		raw    []byte
	)
	for result == nil {
		line := read()
		switch got := decodeFrame(t, line).(type) {
		case wire.SDKSystemMessage:
			opened = &got
		case wire.SDKResultSuccess:
			result, raw = &got, line
		}
	}
	if opened == nil || opened.SessionID == "" || opened.Model != "fixture-claude" {
		t.Fatalf("missing or wrong system init before the result: %+v", opened)
	}
	if result.SessionID != opened.SessionID || result.Subtype != "success" || result.IsError ||
		result.Result != fixtureAnswer || !slices.Equal(result.UserMessageUUIDs, []string{"u1"}) {
		t.Fatalf("result: %+v", result)
	}
	var usage struct {
		Usage map[string]json.RawMessage `json:"usage"`
	}
	if err := json.Unmarshal(raw, &usage); err != nil {
		t.Fatal(err)
	}
	if _, ok := result.ModelUsage["fixture-claude"]; !ok || usage.Usage["input_tokens"] == nil ||
		usage.Usage["output_tokens"] == nil {
		t.Fatalf("result usage: %s", raw)
	}
	var idle *wire.SDKSessionStateChangedMessage
	for idle == nil {
		switch got := decodeFrame(t, read()).(type) {
		case wire.SDKSessionStateChangedMessage:
			idle = &got
		case wire.SDKResultSuccess, wire.SDKResultError, wire.SDKAssistantMessage:
			t.Fatalf("turn output after the result: %T", got)
		}
	}
	if idle.State != "idle" || idle.SessionID != opened.SessionID {
		t.Fatalf("idle: %+v", idle)
	}

	if err := p.stdin.Close(); err != nil {
		t.Fatal(err)
	}
	<-p.done
	if p.err != nil {
		t.Fatalf("shutdown at stdin end: %v", p.err)
	}
}

// decodeFrame reads one stdout line through the production wire decoder. A control response is undeclared there, so
// it decodes as UnknownMessage; any other undeclared line fails.
func decodeFrame(t *testing.T, line []byte) any {
	t.Helper()
	var message wire.SDKMessage
	if err := json.Unmarshal(line, &message); err != nil {
		t.Fatalf("undecodable frame: %v", err)
	}
	variant, err := message.Variant()
	if err != nil {
		t.Fatalf("frame does not fit the wire: %v", err)
	}
	if unknown, ok := variant.(wire.UnknownMessage); ok {
		var head struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(unknown.Raw, &head) != nil || head.Type != "control_response" {
			t.Fatalf("undeclared frame type %q", head.Type)
		}
	}
	return variant
}

func TestClaudeHoldDoesNotFinishTheTurn(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	args := []string{"--input-format", "stream-json", "--output-format", "stream-json"}
	c, err := newClaude(
		args,
		noEnv,
		&out,
		func(context.Context, Request) (Reply, error) { return Reply{Hold: true}, nil },
	)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.prompt(
		t.Context(),
		[]byte(`{"type":"user","uuid":"a","message":{"role":"user","content":"hold"}}`),
	); err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(out.Bytes(), []byte(`"started"`)) || bytes.Contains(out.Bytes(), []byte(`"result"`)) ||
		bytes.Contains(out.Bytes(), []byte(`"completed"`)) {
		t.Fatal("a held prompt must start without a completion or result")
	}
}

// noEnv is a process environment that sets nothing, so no test reads the environment it inherited.
func noEnv(string) string { return "" }

// A step's route is its folder stamp. Production carries the stamp's env in the launch's --settings and never in the
// process environment, and Claude applies the --settings env over its process environment. The peer resolves
// ANTHROPIC_BASE_URL the same way and gives the turn the result, with the empty string for no route. It never writes the
// base URL to the launch's output. Each document is the one production builds for that launch.
func TestClaudePeerResolvesTheLaunchBaseURL(t *testing.T) {
	t.Parallel()
	const (
		stamped   = "http://127.0.0.1:4801"
		inherited = "http://127.0.0.1:4802"
		baseURL   = "ANTHROPIC_BASE_URL"
	)
	home, dir := t.TempDir(), t.TempDir()
	step := func(env map[string]string) string {
		t.Helper()
		memory := filepath.Join(home, ".claude", "CLAUDE.md")
		settings, err := stamp.LanguageSettings(
			stamp.Settings(false, env, []string{memory}), "/bin/orrery", home, dir, true,
		)
		if err != nil {
			t.Fatal(err)
		}
		return settings
	}
	process := map[string]string{baseURL: inherited}
	for _, tc := range []struct {
		name, settings string
		env            map[string]string
		want           string
	}{
		{"stamped step", step(map[string]string{baseURL: stamped, "FIXTURE": "x"}), process, stamped},
		{"stamped session", stamp.HeadlessSettings(map[string]string{baseURL: stamped}, "/bin/orrery"), nil, stamped},
		{"unstamped step", step(nil), process, inherited},
		{"stamp env without a route", step(map[string]string{"FIXTURE": "x"}), process, inherited},
		{"no settings", "", process, inherited},
		{"no route anywhere", step(nil), nil, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cfg := claudeConfig(t)
			cfg.Settings = tc.settings
			var out bytes.Buffer
			rec := &recorder{reply: Reply{Text: fixtureAnswer}}
			c, err := newClaude(claudeArgs(t, cfg), func(key string) string { return tc.env[key] }, &out, rec.turn)
			if err != nil {
				t.Fatal(err)
			}
			if err = c.prompt(
				t.Context(),
				[]byte(`{"type":"user","uuid":"u1","message":{"role":"user","content":"fixture prompt"}}`),
			); err != nil {
				t.Fatal(err)
			}
			got := rec.requests()
			if len(got) != 1 || got[0].BaseURL != tc.want {
				t.Fatalf("turns %+v, want one with base URL %q", got, tc.want)
			}
			if bytes.Contains(out.Bytes(), []byte(stamped)) || bytes.Contains(out.Bytes(), []byte(inherited)) {
				t.Fatal("the launch's output carries its base URL")
			}
		})
	}
}

// A --settings the peer cannot read as a settings document fails the launch before any turn, and the error quotes
// nothing from it. The peer reads no file, so a path is refused: production passes the document itself.
func TestClaudePeerRefusesUnreadableSettings(t *testing.T) {
	t.Parallel()
	const secret = "fixture-secret"
	for name, settings := range map[string]string{
		"not JSON":           `{"env":{"ANTHROPIC_BASE_URL":"http://` + secret,
		"not an object":      `["http://` + secret + `"]`,
		"env not an object":  `{"env":"ANTHROPIC_BASE_URL=http://` + secret + `"}`,
		"route not a string": `{"env":{"ANTHROPIC_BASE_URL":["http://` + secret + `"]}}`,
		"a path":             "/home/" + secret + "/.claude/settings.json",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			cfg := claudeConfig(t)
			cfg.Settings = settings
			var out bytes.Buffer
			rec := &recorder{reply: Reply{Text: fixtureAnswer}}
			c, err := newClaude(claudeArgs(t, cfg), noEnv, &out, rec.turn)
			if err == nil || c != nil {
				t.Fatalf("launch with unreadable settings started: %v", err)
			}
			if strings.Contains(err.Error(), secret) {
				t.Fatal("the refusal quotes the settings")
			}
			if out.Len() != 0 || len(rec.requests()) != 0 {
				t.Fatal("a refused launch wrote output or ran a turn")
			}
		})
	}
}
