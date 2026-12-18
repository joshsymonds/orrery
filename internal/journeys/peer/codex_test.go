package peer

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/engine/codex"
	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/engine/transport"
	"github.com/joshsymonds/orrery/internal/exectest"
)

// TestMain gives the package a private CODEX_HOME, where the Codex peer keeps its threads as Codex does, and keeps the
// developer's provider settings and credentials away from every test.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "orrery-peer-")
	if err != nil {
		fmt.Fprintf(os.Stderr, "peer tests: %v\n", err)
		os.Exit(1)
	}
	code := 1
	if guard, isolateErr := exectest.IsolateProviders(dir); isolateErr != nil {
		fmt.Fprintf(os.Stderr, "peer tests: isolate providers: %v\n", isolateErr)
	} else {
		code = guard.Check(m.Run())
	}
	if err = os.RemoveAll(dir); err != nil {
		fmt.Fprintf(os.Stderr, "peer tests: remove %s: %v\n", dir, err)
		code = 1
	}
	os.Exit(code)
}

// The production Codex driver completes the app-server handshake with the peer, starts or resumes a thread under the
// launch's sandbox, and runs a conversation: each prompt reaches the backend once with the thread's identity, the
// app-server argv and the policy the turn took effect under, and the reply returns as the final answer with usage.
func TestCodexPeerServesProductionDriver(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		cfg     codex.Config
		args    []string
		sandbox string
		policy  Policy
	}{
		"fresh reviewer": {
			cfg:     codex.Config{Model: "fixture-codex", ReadOnly: true},
			args:    codexLaunch(),
			sandbox: "readOnly",
			policy:  Policy{Sandbox: "readOnly", Approval: codex.ApprovalPolicy, ShellTool: true},
		},
		"resumed writer": {
			cfg:     codex.Config{Model: "fixture-codex", Resume: "fixture-thread"},
			args:    append(codexLaunch(), "-c", `model_reasoning_effort="low"`),
			sandbox: "dangerFullAccess",
			policy: Policy{
				Effort: "low", Sandbox: "dangerFullAccess", Approval: codex.ApprovalPolicy,
				ShellTool: true, Resumed: true,
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			cfg := tc.cfg
			cfg.Dir = t.TempDir()
			cfg.Instructions = "fixture instructions"
			rec := &recorder{reply: Reply{Text: fixtureAnswer}}
			c := openCodex(t, cfg, tc.args, rec.turn)

			if err := c.prompt("p1", fixturePrompt); err != nil {
				t.Fatal(err)
			}
			first := turnEvents(t, c.lines)
			started := only[session.Started](t, first)
			if started.SessionID == "" || cfg.Resume != "" && started.SessionID != cfg.Resume ||
				started.Model != "fixture-codex" || started.PermissionMode != tc.sandbox {
				t.Fatalf("started: %+v", started)
			}
			ended := only[session.TurnEnded](t, first)
			if ended.IsError || ended.Subtype != "completed" || ended.Result != fixtureAnswer ||
				!slices.Equal(ended.Answered, []string{"p1"}) || ended.Unanswered != 0 {
				t.Fatalf("turn end: %+v", ended)
			}
			if !slices.Equal(assistantTexts(first), []string{fixtureAnswer}) {
				t.Fatalf("assistant text: %q", assistantTexts(first))
			}
			if states := lifecycleOf(first, "p1"); !slices.Equal(
				states,
				[]session.LifecycleState{session.LifecycleStarted, session.LifecycleCompleted},
			) {
				t.Fatalf("prompt lifecycle: %v", states)
			}
			usage := usageOf(t, first)
			if usage.ThreadID != started.SessionID || usage.TurnID == "" || usage.Model != "fixture-codex" {
				t.Fatalf("usage: %+v", usage)
			}

			if err := c.prompt("p2", "fixture follow-up"); err != nil {
				t.Fatal(err)
			}
			second := turnEvents(t, c.lines)
			if end := only[session.TurnEnded](t, second); !slices.Equal(end.Answered, []string{"p2"}) ||
				end.Result != fixtureAnswer {
				t.Fatalf("second turn end: %+v", end)
			}
			if next := usageOf(t, second); next.TurnID == usage.TurnID {
				t.Fatal("second turn reused the first turn's id")
			}

			policy := tc.policy
			want := []Request{
				{
					Harness: "codex",
					Model:   "fixture-codex",
					Prompt:  fixturePrompt,
					Session: started.SessionID,
					Args:    tc.args,
					Policy:  &policy,
				},
				{
					Harness: "codex",
					Model:   "fixture-codex",
					Prompt:  "fixture follow-up",
					Session: started.SessionID,
					Args:    tc.args,
					Policy:  &policy,
				},
			}
			if got := rec.requests(); !reflect.DeepEqual(got, want) {
				t.Fatalf("backend requests:\n got %+v\nwant %+v", got, want)
			}
			awaitCleanExit(t, c)
		})
	}
}

// verdictSchema is a closed step schema, which the driver sends to Codex unchanged as the turn's outputSchema.
const verdictSchema = `{"type":"object","properties":{"verdict":{"type":"string","enum":["pass","fail"]}},` +
	`"required":["verdict"],"additionalProperties":false}`

// stepLaunch is the app-server argv production gives a read-only step denied the shell: the scoped Orrery MCP server
// and a reasoning baseline that the turn's own effort overrides.
func stepLaunch() []string {
	return append(codexLaunch(),
		"-c", `model_reasoning_effort="low"`,
		"-c", "features.shell_tool=false",
		"-c", `mcp_servers.orrery.command="/fixture/orrery"`,
		"-c", `mcp_servers.orrery.args=["mcp","--step"]`,
		"-c", "mcp_servers.orrery.required=true",
	)
}

// A step turn tells the backend the policy it took effect under: the turn's effort over the launch baseline, its
// sandbox, approval and outputSchema, the launch's MCP servers and the shell denial. The backend's tool exchanges come
// back to the production driver as the launch server's MCP tool calls, and its structured return as the step's
// structured output.
func TestCodexPeerStepTurn(t *testing.T) {
	t.Parallel()
	cfg := codex.Config{
		Dir: t.TempDir(), Model: "fixture-codex", Effort: "high", Schema: verdictSchema, Step: true, ReadOnly: true,
	}
	// One call is named as Claude names an MCP tool and one as Codex does; both reach the driver as Codex's.
	calls := []ToolCall{
		{Name: "mcp__orrery__step_list", Input: json.RawMessage(`{"scope":"mine"}`), Output: "fixture steps"},
		{
			Name:   "orrery.step_get",
			Input:  json.RawMessage(`{"id":"fixture-step"}`),
			Output: "fixture denial",
			Failed: true,
		},
	}
	names := []string{"orrery.step_list", "orrery.step_get"}
	rec := &recorder{reply: Reply{Structured: json.RawMessage(`{"verdict":"pass"}`), Calls: calls}}
	c := openCodex(t, cfg, stepLaunch(), rec.turn)
	if err := c.prompt("p1", fixturePrompt); err != nil {
		t.Fatal(err)
	}
	events := turnEvents(t, c.lines)

	got := rec.requests()
	if len(got) != 1 || got[0].Policy == nil {
		t.Fatalf("backend requests: %+v", got)
	}
	policy := *got[0].Policy
	if !jsonEqual(policy.Schema, verdictSchema) {
		t.Fatalf("policy schema %s, want the turn's outputSchema %s", policy.Schema, verdictSchema)
	}
	policy.Schema = nil
	if want := (Policy{
		Effort: "high", Sandbox: "readOnly", Approval: codex.ApprovalPolicy, MCP: []string{"orrery"},
	}); !reflect.DeepEqual(policy, want) {
		t.Fatalf("policy:\n got %+v\nwant %+v", policy, want)
	}

	ended := only[session.TurnEnded](t, events)
	if ended.IsError || !jsonEqual(ended.StructuredOutput, `{"verdict":"pass"}`) {
		t.Fatalf("step return: %+v", ended)
	}

	var invoked []session.Block
	results := make(map[string]session.Block)
	for _, event := range events {
		if block, ok := event.(session.Block); ok && block.Kind == session.BlockToolCall {
			invoked = append(invoked, block)
		} else if ok && block.Kind == session.BlockToolResult {
			results[block.ToolUseID] = block
		}
	}
	if len(invoked) != len(calls) || len(results) != len(calls) {
		t.Fatalf("tool frames: %d calls and %d results for %d exchanges", len(invoked), len(results), len(calls))
	}
	for i, call := range calls {
		block, result := invoked[i], results[invoked[i].ToolUseID]
		if block.Name != names[i] || block.Action != session.ActionMCP ||
			!jsonEqual(block.Input, string(call.Input)) {
			t.Fatalf("tool call %d: %+v", i, block)
		}
		var content struct {
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
			Message string `json:"message"`
		}
		if err := json.Unmarshal(result.Content, &content); err != nil || result.IsError != call.Failed {
			t.Fatalf("tool result %d: %+v", i, result)
		}
		text := content.Message
		if !call.Failed && len(content.Content) == 1 && content.Content[0].Type == "text" {
			text = content.Content[0].Text
		}
		if text != call.Output {
			t.Fatalf("tool result %d carries %s, want %q", i, result.Content, call.Output)
		}
	}
	awaitCleanExit(t, c)
}

// A tool call is attributed only to an MCP server the launch configured and the call names, as Claude names it
// (mcp__server__tool) or as Codex does (server.tool). A call naming no configured server is on none of the launch's
// servers, even when the launch has only one.
func TestCodexOptionsAttributeCallsToNamedServers(t *testing.T) {
	t.Parallel()
	step, bare := launchOptions(stepLaunch()), launchOptions(codexLaunch())
	for _, tc := range []struct {
		opts         codexOptions
		name         string
		server, tool string
	}{
		{step, "mcp__orrery__step_list", "orrery", "step_list"},
		{step, "orrery.step_list", "orrery", "step_list"},
		{step, "step_list", "", ""},
		{step, "Read", "", ""},
		{step, "Bash", "", ""},
		{step, "mcp__other__step_list", "", ""},
		{step, "other.step_list", "", ""},
		{step, "mcp__orrery__", "", ""},
		{bare, "mcp__orrery__step_list", "", ""},
		{bare, "orrery.step_list", "", ""},
	} {
		server, tool, ok := tc.opts.server(tc.name)
		if ok != (tc.server != "") || server != tc.server || tool != tc.tool {
			t.Errorf("%q on %v: server %q tool %q ok %t, want %q %q", tc.name, tc.opts.mcp, server, tool, ok,
				tc.server, tc.tool)
		}
	}
}

// The peer answers the account read a native holder makes with a synthetic ChatGPT account the holder can stamp usage
// with, refuses a token refresh, and lists the MCP servers its launch configured. None of these reaches the backend.
func TestCodexPeerAnswersAccountAndMCPStatus(t *testing.T) {
	t.Parallel()
	rec := &recorder{}
	p := startPeer(t, "codex", stepLaunch(), rec.turn)
	out := bufio.NewReader(p.stdout)
	call := func(id, method, params string) (json.RawMessage, *rpcError) {
		t.Helper()
		if _, err := io.WriteString(
			p.stdin,
			`{"id":"`+id+`","method":"`+method+`","params":`+params+"}\n",
		); err != nil {
			t.Fatal(err)
		}
		line, err := out.ReadBytes('\n')
		if err != nil {
			t.Fatalf("no reply to %s: %v", method, err)
		}
		var reply struct {
			ID     string          `json:"id"`
			Result json.RawMessage `json:"result"`
			Error  *rpcError       `json:"error"`
		}
		if err = json.Unmarshal(line, &reply); err != nil || reply.ID != id {
			t.Fatalf("reply to %s: %s", method, line)
		}
		return reply.Result, reply.Error
	}

	if _, failure := call("i", "initialize", `{"clientInfo":{"name":"fixture","version":"0"}}`); failure != nil {
		t.Fatalf("initialize: %+v", failure)
	}
	result, failure := call("a1", "account/read", `{"refreshToken":false}`)
	var account struct {
		Account struct {
			Type string `json:"type"`
		} `json:"account"`
		User    string `json:"userId"`
		Routing struct {
			Workspace string `json:"chatgptAccountId"`
		} `json:"workspaceRouting"`
	}
	if failure != nil || json.Unmarshal(result, &account) != nil || account.Account.Type != "chatgpt" ||
		strings.TrimSpace(account.User) == "" || strings.TrimSpace(account.Routing.Workspace) == "" {
		t.Fatalf("account: %s, %+v", result, failure)
	}
	if _, failure = call("a2", "account/read", `{"refreshToken":true}`); failure == nil {
		t.Fatal("the peer answered a token refresh")
	}
	result, failure = call("m1", "mcpServerStatus/list", `{}`)
	var status struct {
		Data []struct {
			Name string `json:"name"`
		} `json:"data"`
		Next json.RawMessage `json:"nextCursor"`
	}
	if failure != nil || json.Unmarshal(result, &status) != nil || len(status.Data) != 1 ||
		status.Data[0].Name != "orrery" || string(status.Next) != "null" {
		t.Fatalf("MCP status: %s, %+v", result, failure)
	}
	if len(rec.requests()) != 0 {
		t.Fatal("an account or status read reached the backend as a turn")
	}
	if err := p.stdin.Close(); err != nil {
		t.Fatal(err)
	}
	if err := p.Wait(); err != nil {
		t.Fatalf("shutdown at stdin end: %v", err)
	}
}

// A later process resuming the thread reconciles carried prompts against the history the earlier process recorded.
// The production driver reads it through thread/items/list across pages, so no prompt the thread already took is
// sent again, even the oldest, and only the new prompt reaches the backend.
func TestCodexPeerResumesRecordedHistoryAcrossPages(t *testing.T) {
	t.Parallel()
	// More prompts than the driver asks for in one page, so the oldest lies on a later page.
	const taken = 33
	cfg := codex.Config{Dir: t.TempDir(), Model: "fixture-codex", ReadOnly: true}
	first := &recorder{reply: Reply{Text: fixtureAnswer}}
	before := openCodex(t, cfg, codexLaunch(), first.turn)
	var thread string
	for i := range taken {
		if err := before.prompt(fmt.Sprintf("p%02d", i), fixturePrompt); err != nil {
			t.Fatal(err)
		}
		events := turnEvents(t, before.lines)
		if i == 0 {
			thread = only[session.Started](t, events).SessionID
		}
	}
	awaitCleanExit(t, before)

	cfg.Resume, cfg.ReconcileHistory = thread, true
	second := &recorder{reply: Reply{Text: fixtureAnswer}}
	after := openCodex(t, cfg, codexLaunch(), second.turn)
	for i := range taken {
		if err := after.prompt(fmt.Sprintf("p%02d", i), fixturePrompt); err != nil {
			t.Fatal(err)
		}
	}
	if err := after.prompt("next", "fixture follow-up"); err != nil {
		t.Fatal(err)
	}
	// After the resumed thread starts, each history page is a line with no live events, up to the new turn's receipt.
	pages, resumed := 0, false
	for line := range after.lines {
		if !resumed {
			resumed = slices.ContainsFunc(line.Events, func(event session.Event) bool {
				started, ok := event.(session.Started)
				return ok && started.SessionID == thread
			})
			continue
		}
		if len(line.Events) > 0 {
			break
		}
		pages++
	}
	ended := only[session.TurnEnded](t, turnEvents(t, after.lines))
	if !resumed || pages < 2 || !slices.Equal(ended.Answered, []string{"next"}) {
		t.Fatalf("resumed %t over %d history pages, then answered %v", resumed, pages, ended.Answered)
	}
	got := second.requests()
	if len(got) != 1 || got[0].Prompt != "fixture follow-up" || got[0].Session != thread ||
		got[0].Policy == nil || !got[0].Policy.Resumed {
		t.Fatalf("resumed backend requests: %+v", got)
	}
	awaitCleanExit(t, after)
}

// History a fixture attaches to a thread in the Codex home reconciles as a recorded one does: the production driver
// resuming the thread reads it across pages and sends none of its prompts again.
func TestCodexPeerResumesAttachedHistory(t *testing.T) {
	t.Parallel()
	id, err := transport.RandomUUID()
	if err != nil {
		t.Fatal(err)
	}
	thread := "fixture-attached-" + id
	carried := make([]string, 40)
	for i := range carried {
		carried[i] = fmt.Sprintf("carried-%02d", i)
	}
	if err = RecordCodexHistory(os.Getenv("CODEX_HOME"), thread, carried...); err != nil {
		t.Fatal(err)
	}
	cfg := codex.Config{
		Dir: t.TempDir(), Model: "fixture-codex", ReadOnly: true, Resume: thread, ReconcileHistory: true,
	}
	rec := &recorder{reply: Reply{Text: fixtureAnswer}}
	c := openCodex(t, cfg, codexLaunch(), rec.turn)
	for _, prompt := range carried {
		if err = c.prompt(prompt, fixturePrompt); err != nil {
			t.Fatal(err)
		}
	}
	if err = c.prompt("next", "fixture follow-up"); err != nil {
		t.Fatal(err)
	}
	ended := only[session.TurnEnded](t, turnEvents(t, c.lines))
	got := rec.requests()
	if !slices.Equal(ended.Answered, []string{"next"}) || len(got) != 1 || got[0].Prompt != "fixture follow-up" ||
		got[0].Session != thread {
		t.Fatalf("answered %v after attached history; backend requests %+v", ended.Answered, got)
	}
	awaitCleanExit(t, c)
}

// A held turn is taken into the thread with nothing written for it, so the production driver never sees its receipt and
// the prompt stays owed when the process ends. A later process resuming the thread, with history attached after the held
// prompt, reads it across pages, which the peer records under the process that answered each, and never sends the held
// prompt again.
func TestCodexPeerHoldsATakenPromptUntilAResumeReconcilesIt(t *testing.T) {
	t.Parallel()
	cfg := codex.Config{Dir: t.TempDir(), Model: "fixture-codex", ReadOnly: true}
	taken := make(chan Request, 1)
	before := openCodex(t, cfg, codexLaunch(), func(_ context.Context, req Request) (Reply, error) {
		taken <- req
		return Reply{Text: fixtureAnswer, Hold: true}, nil
	})
	if err := before.prompt("held", fixturePrompt); err != nil {
		t.Fatal(err)
	}
	thread := (<-taken).Session
	events := exitEvents(t, before)
	if started := only[session.Started](t, events); started.SessionID != thread {
		t.Fatalf("held turn ran in thread %q, the driver started %q", thread, started.SessionID)
	}
	if states := lifecycleOf(events, "held"); len(states) != 0 {
		t.Fatalf("the driver learned of the held prompt: %v", states)
	}
	if slices.ContainsFunc(events, func(event session.Event) bool {
		_, ended := event.(session.TurnEnded)
		return ended
	}) {
		t.Fatal("the held turn ended")
	}
	home := os.Getenv("CODEX_HOME")
	if pages, err := CodexHistoryPages(home, thread); err != nil || len(pages) != 0 {
		t.Fatalf("history pages before any resume: %+v, %v", pages, err)
	}

	filler := make([]string, 40)
	for i := range filler {
		filler[i] = fmt.Sprintf("filler-%02d", i)
	}
	if err := RecordCodexHistory(home, thread, filler...); err != nil {
		t.Fatal(err)
	}
	cfg.Resume, cfg.ReconcileHistory = thread, true
	rec := &recorder{reply: Reply{Text: fixtureAnswer}}
	after := openCodex(t, cfg, codexLaunch(), rec.turn)
	if err := after.prompt("held", fixturePrompt); err != nil {
		t.Fatal(err)
	}
	if err := after.prompt("next", "fixture follow-up"); err != nil {
		t.Fatal(err)
	}
	ended := only[session.TurnEnded](t, turnEvents(t, after.lines))
	got := rec.requests()
	if !slices.Equal(ended.Answered, []string{"next"}) || len(got) != 1 || got[0].Prompt != "fixture follow-up" ||
		got[0].Session != thread || got[0].Policy == nil || !got[0].Policy.Resumed {
		t.Fatalf("answered %v after the held prompt; backend requests %+v", ended.Answered, got)
	}

	pages, err := CodexHistoryPages(home, thread)
	if err != nil {
		t.Fatal(err)
	}
	var cursor *string
	items := 0
	for i, page := range pages {
		last := i == len(pages)-1
		if page.Process != os.Getpid() || !samePageCursor(page.Cursor, cursor) || (page.Next == nil) != last {
			t.Fatalf("history page %d of %d: %+v after cursor %v", i, len(pages), page, cursor)
		}
		cursor, items = page.Next, items+page.Items
	}
	if len(pages) < 2 || items != 1+len(filler) {
		t.Fatalf("%d history pages served %d items, want several serving %d", len(pages), items, 1+len(filler))
	}
	awaitCleanExit(t, after)
}

// samePageCursor reports whether two history cursors are both absent or both name the same position.
func samePageCursor(a, b *string) bool {
	return (a == nil) == (b == nil) && (a == nil || *a == *b)
}

// exitEvents closes the peer's stdin, as a holder's shutdown does, and returns every event the production driver
// reports up to its exit, which must be clean. A frame the driver could not read fails the test.
func exitEvents(t *testing.T, c conversation) []session.Event {
	t.Helper()
	if err := c.process.stdin.Close(); err != nil {
		t.Fatal(err)
	}
	var events []session.Event
	for line := range c.lines {
		for _, event := range line.Events {
			events = append(events, event)
			switch got := event.(type) {
			case session.Unknown:
				t.Fatalf("production driver could not read a peer frame: %v", got.Err)
			case session.Exited:
				if got.ExitErr != nil {
					t.Fatalf("peer exit: %v", got.ExitErr)
				}
				return events
			}
		}
	}
	t.Fatal("lines closed without an exit")
	return nil
}

// jsonEqual reports whether got and want are the same JSON value.
func jsonEqual(got []byte, want string) bool {
	var a, b any
	return json.Unmarshal(got, &a) == nil && json.Unmarshal([]byte(want), &b) == nil && reflect.DeepEqual(a, b)
}

// usageOf returns the last usage report of a turn, requiring at least one.
func usageOf(t *testing.T, events []session.Event) session.Usage {
	t.Helper()
	var reports []session.Usage
	for _, event := range events {
		if got, ok := event.(session.Usage); ok {
			reports = append(reports, got)
		}
	}
	if len(reports) == 0 {
		t.Fatal("turn reported no usage")
	}
	return reports[len(reports)-1]
}
