package peer

import (
	"encoding/json"
	"reflect"
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/engine/transport"
	"github.com/joshsymonds/orrery/internal/engine/wire"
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
