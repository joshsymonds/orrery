package stepmcp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/cli"
	"github.com/joshsymonds/orrery/internal/enginehost"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/roles"
	"github.com/joshsymonds/orrery/internal/store"
)

// waitCall is one Wait the daemon received, with the timeout it converted from seconds.
type waitCall struct {
	ids     []string
	timeout time.Duration
}

// fakeSteps answers the step commands with the configured values and records each call.
type fakeSteps struct {
	mu       sync.Mutex
	starts   []enginehost.StepStart
	stops    []string
	statuses []string
	waits    []waitCall
	resumes  []string
	startID  string
	row      store.StepRow
	ended    *store.StepRow
	rows     []store.StepRow
	err      error
}

func (f *fakeSteps) Start(_ context.Context, start enginehost.StepStart) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.starts = append(f.starts, start)
	return f.startID, f.err
}

func (f *fakeSteps) Stop(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stops = append(f.stops, id)
	return f.err
}

func (f *fakeSteps) Status(_ context.Context, id string) (store.StepRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.statuses = append(f.statuses, id)
	return f.row, f.err
}

func (f *fakeSteps) Wait(
	_ context.Context,
	ids []string,
	timeout time.Duration,
) (*store.StepRow, []store.StepRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.waits = append(f.waits, waitCall{ids: slices.Clone(ids), timeout: timeout})
	return f.ended, f.rows, f.err
}

func (f *fakeSteps) List(context.Context, string, string) ([]store.StepRow, error) {
	return nil, errors.New("stepmcp test: List is not expected")
}

func (f *fakeSteps) Listings(context.Context, string, string) ([]store.StepListing, error) {
	return nil, errors.New("stepmcp test: Listings is not expected")
}

func (f *fakeSteps) RunningListings(context.Context, string, string) ([]store.StepListing, map[string]int, error) {
	return nil, nil, errors.New("stepmcp test: RunningListings is not expected")
}

func (f *fakeSteps) Hold(context.Context, string) error {
	return errors.New("stepmcp test: Hold is not expected")
}

// Held is called by Status to report the row, and the row is not held.
func (f *fakeSteps) Held(string) bool {
	return false
}

func (f *fakeSteps) Nudge(context.Context, string, string) error {
	return errors.New("stepmcp test: Nudge is not expected")
}

func (f *fakeSteps) Resume(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.resumes = append(f.resumes, id)
	return f.err
}

// fakeCalls is a copy of what the fake recorded.
type fakeCalls struct {
	starts   []enginehost.StepStart
	stops    []string
	statuses []string
	waits    []waitCall
	resumes  []string
}

func (f *fakeSteps) calls() fakeCalls {
	f.mu.Lock()
	defer f.mu.Unlock()
	return fakeCalls{
		starts:   slices.Clone(f.starts),
		stops:    slices.Clone(f.stops),
		statuses: slices.Clone(f.statuses),
		waits:    slices.Clone(f.waits),
		resumes:  slices.Clone(f.resumes),
	}
}

// fullRow is a step row with every field set.
func fullRow() store.StepRow {
	return store.StepRow{
		ID:        "s1",
		Agent:     "reviewer",
		Prompt:    "check the change",
		Schema:    `{"type":"object"}`,
		Workspace: "/work",
		Revision:  "abc123",
		Worktree:  "/wt/s1",
		DoneValue: "pass",
		ReadOnly:  true,
		Started:   time.Unix(1700000000, 0),
		Checks: []store.StepCheck{
			{
				Round: 1, Name: "gate", OK: false, Detail: "exit 1", Stdout: "red\n", Stderr: "err-tail\n",
				Log: "/state/gates/logs/s1/round-1.log",
			},
			{Round: 2, Name: "gate", OK: true, Detail: "", Stdout: "green\n"},
		},
		Result: "all good",
		Status: "pass",
		End:    "done",
		Reason: "returned",
		Ended:  time.Unix(1700000600, 0),
	}
}

// runningRow is a step that has not ended.
func runningRow(id string) store.StepRow {
	return store.StepRow{
		ID:        id,
		Agent:     "reviewer",
		Workspace: "/work",
		Started:   time.Unix(1700000000, 0),
	}
}

// limitedRow is a running step that a usage limit holds until 1700003600.
func limitedRow(id string) store.StepRow {
	row := runningRow(id)
	row.LoopLimited = true
	row.LoopLimitKind = "usage"
	row.LoopLimitResets = time.Unix(1700003600, 0)
	return row
}

// daemonSession is the session the test client runs in, the caller every step_start it makes names.
const daemonSession = "session-7"

// startDaemon serves steps on a socket in a temporary directory and returns a client that dials it the way the session
// client does, in the session daemonSession: each call carries it as its caller.
func startDaemon(t *testing.T, steps enginehost.StepCommands) enginev1connect.StepsClient {
	t.Helper()
	return startDaemonWithEnv(t, steps, func(name string) string {
		if name == protocol.EnvSession {
			return daemonSession
		}
		return ""
	})
}

// startDaemonWithEnv is startDaemon with a client whose environment is getenv, which CallerInterceptor stamps each call
// with.
func startDaemonWithEnv(
	t *testing.T, steps enginehost.StepCommands, getenv func(string) string,
) enginev1connect.StepsClient {
	t.Helper()
	path := filepath.Join(t.TempDir(), "sessions.sock")
	ln, err := enginehost.Listen(path)
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- enginehost.Serve(ctx, ln, nil, steps, nil, nil, nil, nil, nil, nil, nil) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("Serve: %v", err)
		}
	})
	return enginev1connect.NewStepsClient(cli.SessionHTTPClient(path), cli.SessionBaseURL,
		connect.WithInterceptors(CallerInterceptor(getenv)))
}

// rpcReply is one JSON-RPC response read from the server.
type rpcReply struct {
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// peer drives one MCP connection over in-memory pipes.
type peer struct {
	t           *testing.T
	input       *io.PipeWriter
	outputRead  *io.PipeReader
	output      *json.Decoder
	nextRequest int
}

// newPeer serves an MCP server built over steps and epics and completes the handshake.
func newPeer(t *testing.T, steps enginev1connect.StepsClient, epics enginev1connect.EpicsClient) *peer {
	t.Helper()
	return newPeerWithEvidence(t, steps, epics, nil)
}

// newPeerWithEvidence serves an MCP server built over steps, epics and evidence and completes the handshake.
func newPeerWithEvidence(
	t *testing.T,
	steps enginev1connect.StepsClient,
	epics enginev1connect.EpicsClient,
	evidence enginev1connect.EvidenceClient,
	opts ...Option,
) *peer {
	t.Helper()
	server, err := NewServer(steps, epics, nil, evidence, opts...)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	serverInput, clientInput := io.Pipe()
	outputRead, serverOutput := io.Pipe()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- server.Serve(ctx, serverInput, serverOutput) }()
	t.Cleanup(func() {
		cancel()
		_ = clientInput.Close()
		_ = outputRead.Close()
		if err := <-done; err != nil {
			t.Errorf("Serve: %v", err)
		}
	})
	p := &peer{
		t: t, input: clientInput, outputRead: outputRead,
		output: json.NewDecoder(bufio.NewReader(outputRead)),
	}
	p.call("initialize", map[string]any{
		"protocolVersion": "2025-11-25",
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]string{"name": "test", "version": "1"},
	})
	p.send(map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"})
	return p
}

func (p *peer) send(message any) {
	p.t.Helper()
	line, err := json.Marshal(message)
	if err != nil {
		p.t.Fatalf("marshal request: %v", err)
	}
	if _, err := p.input.Write(append(line, '\n')); err != nil {
		p.t.Fatalf("write request: %v", err)
	}
}

// call sends a request and returns its response. It has no deadline of its own.
func (p *peer) call(method string, params any) rpcReply {
	p.t.Helper()
	p.nextRequest++
	p.send(map[string]any{"jsonrpc": "2.0", "id": p.nextRequest, "method": method, "params": params})
	var reply rpcReply
	if err := p.output.Decode(&reply); err != nil {
		p.t.Fatalf("read %s reply: %v", method, err)
	}
	return reply
}

// toolOutcome is the single text block of a tool result and whether the tool reported an error.
type toolOutcome struct {
	text    string
	isError bool
}

// tool calls a tool with arguments as a JSON object text.
func (p *peer) tool(name, arguments string) toolOutcome {
	p.t.Helper()
	reply := p.call("tools/call", map[string]any{"name": name, "arguments": json.RawMessage(arguments)})
	if reply.Error != nil {
		p.t.Fatalf("tools/call %s: JSON-RPC error %d: %s", name, reply.Error.Code, reply.Error.Message)
	}
	var result struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		IsError bool `json:"isError"`
	}
	if err := json.Unmarshal(reply.Result, &result); err != nil {
		p.t.Fatalf("decode tools/call %s result: %v", name, err)
	}
	if len(result.Content) != 1 || result.Content[0].Type != "text" {
		p.t.Fatalf("tools/call %s content = %+v, want one text block", name, result.Content)
	}
	return toolOutcome{text: result.Content[0].Text, isError: result.IsError}
}

// decodeObject decodes a JSON object text.
func decodeObject(t *testing.T, text string) map[string]any {
	t.Helper()
	var object map[string]any
	if err := json.Unmarshal([]byte(text), &object); err != nil || object == nil {
		t.Fatalf("result %q is not a JSON object: %v", text, err)
	}
	return object
}

func TestToolsListNamesEveryStepEpicEvidenceAndContractTool(t *testing.T) {
	p := newPeerWithEvidence(t, startDaemon(t, &fakeSteps{}), &fakeEpics{}, &fakeEvidence{})

	reply := p.call("tools/list", map[string]any{})
	var listed struct {
		Tools []struct {
			Name        string         `json:"name"`
			InputSchema map[string]any `json:"inputSchema"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(reply.Result, &listed); err != nil {
		t.Fatalf("decode tools/list: %v", err)
	}
	names := make([]string, 0, len(listed.Tools))
	for _, tool := range listed.Tools {
		names = append(names, tool.Name)
		if tool.InputSchema["type"] != "object" || tool.InputSchema["additionalProperties"] != false {
			t.Errorf("tool %s schema = %v, want type object and additionalProperties false",
				tool.Name, tool.InputSchema)
		}
		if _, ok := tool.InputSchema["required"]; !ok {
			t.Errorf("tool %s schema has no required list", tool.Name)
		}
	}
	want := []string{
		"change_amend",
		"change_answer",
		"change_close",
		"change_create",
		"change_escalate",
		"change_follow",
		"change_get",
		"change_kick",
		"change_list",
		"change_pause",
		"change_release",
		"change_resume",
		"change_retry",
		"change_shipping",
		"change_steer",
		"change_stop",
		"change_take_main",
		"change_upgrade_proof",
		"command_metrics",
		"command_result", "command_start", "command_wait",
		"contract_accept",
		"contract_draft",
		"contract_get",
		"contract_keep",
		"contract_list",
		"contract_propose",
		"contract_propose_working",
		"contract_reopen",
		"contract_revise",
		"contract_row",
		"contract_set_aside",
		"contract_strike",
		"cron_delete",
		"cron_list",
		"design_answer",
		"design_approach",
		"design_ask",
		"design_choose",
		"design_create",
		"design_delegate",
		"design_dispose",
		"design_get",
		"design_guide",
		"design_idea",
		"design_list",
		"design_order",
		"design_reply",
		"design_reproduce",
		"design_research",
		"design_stage",
		"design_steelman",
		"evidence_attach",
		"evidence_capture",
		"evidence_captures",
		"evidence_get",
		"evidence_leave",
		"evidence_list",
		"evidence_run",
		"failure_get",
		"failure_list",
		"failure_set",
		"fleet_receipt_get",
		"machine_history",
		"machine_now",
		"model_list",
		"plan_decide",
		"plan_get",
		"proof_get",
		"run_estimates",
		"step_check",
		"step_list",
		"step_result",
		"step_resume",
		"step_start",
		"step_status",
		"step_stop",
		"warden_board",
	}
	slices.Sort(names)
	if !slices.Equal(names, want) {
		t.Fatalf("tools/list names = %v, want %v", names, want)
	}
}

func TestStepStartSubscriptionWorkers(t *testing.T) {
	fake := &fakeSteps{startID: "0123456789abcdef0123456789abcdef"}
	p := newPeer(t, startDaemon(t, fake), nil)
	t.Setenv("ORRERY_MODEL_CATALOG", `{"antigravity":[{"id":"gemini-4-neon-low"}],"muse":[{"id":"muse-ember-1.1"}]}`)
	catalog := p.tool("model_list", `{}`)
	if catalog.isError || !strings.Contains(catalog.text, "gemini-4-neon-low") ||
		!strings.Contains(catalog.text, "muse-ember-1.1") {
		t.Fatal(catalog.text)
	}
	for _, args := range []string{
		`{"harness":"antigravity","model":"gemini-4-neon-low","workspace":"/work","prompt":"Review the diff","readOnly":true}`,
		`{"harness":"muse","model":"muse-ember-1.1","effort":"medium","ownedPaths":["parser.go"],"prompt":"Fix parser","workspace":"/work"}`,
	} {
		if result := p.tool("step_start", args); result.isError {
			t.Fatal(result.text)
		}
	}
	calls := fake.calls().starts
	if len(calls) != 2 || !calls[0].ReadOnly || calls[1].ReadOnly ||
		!slices.Equal(calls[1].Owned, []string{"parser.go"}) {
		t.Fatalf("assignments %+v", calls)
	}
	for i, call := range calls {
		var defs map[string]roles.Inline
		if err := json.Unmarshal([]byte(call.Agents), &defs); err != nil {
			t.Fatal(err)
		}
		role := defs[call.Agent]
		if role.Model != []string{"gemini-4-neon-low", "muse-ember-1.1"}[i] ||
			role.Harness != []string{"antigravity", "muse"}[i] ||
			role.Effort != []string{"", "medium"}[i] ||
			call.Schema == "" ||
			call.Caller.Session != daemonSession {
			t.Fatalf("worker %d: %+v", i, call)
		}
	}
}

func TestStepStartDeliversEveryFieldAndReturnsID(t *testing.T) {
	fake := &fakeSteps{startID: "0123456789abcdef0123456789abcdef"}
	p := newPeer(t, startDaemon(t, fake), nil)

	outcome := p.tool("step_start", `{
		"agent": "reviewer",
		"prompt": "check the change",
		"workspace": "/work",
		"schema": {"type":"object"},
		"revision": "abc123",
		"doneValue": "pass",
		"readOnly": true,
		"ownedPaths": ["a.go", "b/c.go"],
		"gateName": "lint",
		"gatesFile": "/repo/gates.toml",
		"epic": "repo-1/epic-one",
		"task": "task-two"
	}`)

	if outcome.isError {
		t.Fatalf("step_start reported an error: %s", outcome.text)
	}
	wantResult := map[string]any{"id": fake.startID, "next": startedNext}
	if got := decodeObject(t, outcome.text); !reflect.DeepEqual(got, wantResult) {
		t.Fatalf("step_start result = %v, want %v", got, wantResult)
	}
	want := []enginehost.StepStart{{
		Agent:     "reviewer",
		Prompt:    "check the change",
		Schema:    `{"type":"object"}`,
		Workspace: "/work",
		Revision:  "abc123",
		ReadOnly:  true,
		Owned:     []string{"a.go", "b/c.go"},
		GateName:  "lint",
		GatesFile: "/repo/gates.toml",
		DoneValue: "pass",
		Epic:      "repo-1/epic-one",
		Task:      "task-two",
		Caller:    store.EpicCaller{Session: daemonSession},
	}}
	if got := fake.calls().starts; !reflect.DeepEqual(got, want) {
		t.Fatalf("step_start reached the daemon as %+v, want %+v", got, want)
	}
}

func TestStepStartWithoutLabelsReachesTheDaemonUnlabelled(t *testing.T) {
	fake := &fakeSteps{startID: "0123456789abcdef0123456789abcdef"}
	p := newPeer(t, startDaemon(t, fake), nil)

	outcome := p.tool("step_start", `{
		"agent": "reviewer",
		"prompt": "check the change",
		"workspace": "/work",
		"schema": {"type":"object"}
	}`)

	if outcome.isError {
		t.Fatalf("step_start reported an error: %s", outcome.text)
	}
	starts := fake.calls().starts
	if len(starts) != 1 {
		t.Fatalf("step_start reached the daemon %d times, want once", len(starts))
	}
	if starts[0].Epic != "" || starts[0].Task != "" {
		t.Fatalf("unlabelled step_start reached the daemon with epic %q and task %q, want both empty",
			starts[0].Epic, starts[0].Task)
	}
}

func TestStepStartSchemaListsLabelsAsOptionalStrings(t *testing.T) {
	p := newPeer(t, startDaemon(t, &fakeSteps{}), nil)

	reply := p.call("tools/list", map[string]any{})
	var listed struct {
		Tools []struct {
			Name        string `json:"name"`
			InputSchema struct {
				Properties map[string]struct {
					Type string `json:"type"`
				} `json:"properties"`
				Required []string `json:"required"`
			} `json:"inputSchema"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(reply.Result, &listed); err != nil {
		t.Fatalf("decode tools/list: %v", err)
	}
	found := false
	for _, tool := range listed.Tools {
		if tool.Name != "step_start" {
			continue
		}
		found = true
		for _, field := range []string{"epic", "task"} {
			if got := tool.InputSchema.Properties[field].Type; got != "string" {
				t.Errorf("step_start %s type = %q, want string", field, got)
			}
			if slices.Contains(tool.InputSchema.Required, field) {
				t.Errorf("step_start schema requires %s, want it optional", field)
			}
		}
	}
	if !found {
		t.Fatal("tools/list has no step_start tool")
	}
}

func TestStepStartRequiresOnlyPromptAndWorkspace(t *testing.T) {
	p := newPeer(t, startDaemon(t, &fakeSteps{}), nil)

	reply := p.call("tools/list", map[string]any{})
	var listed struct {
		Tools []struct {
			Name        string `json:"name"`
			InputSchema struct {
				Properties map[string]json.RawMessage `json:"properties"`
				Required   []string                   `json:"required"`
			} `json:"inputSchema"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(reply.Result, &listed); err != nil {
		t.Fatalf("decode tools/list: %v", err)
	}
	found := false
	for _, tool := range listed.Tools {
		if tool.Name != "step_start" {
			continue
		}
		found = true
		if want := []string{"prompt", "workspace"}; !slices.Equal(tool.InputSchema.Required, want) {
			t.Errorf("step_start requires %v, want exactly %v", tool.InputSchema.Required, want)
		}
		for _, field := range []string{"agent", "schema"} {
			if _, ok := tool.InputSchema.Properties[field]; !ok {
				t.Errorf("step_start schema has no %s property", field)
			}
		}
	}
	if !found {
		t.Fatal("tools/list has no step_start tool")
	}
}

func TestStepStartWithoutAgentAndSchemaReachesTheDaemon(t *testing.T) {
	fake := &fakeSteps{startID: "0123456789abcdef0123456789abcdef"}
	p := newPeer(t, startDaemon(t, fake), nil)

	outcome := p.tool("step_start", `{
		"prompt": "check the change",
		"workspace": "/work",
		"gateName": "lint",
		"gatesFile": "/repo/gates.toml"
	}`)

	if outcome.isError {
		t.Fatalf("step_start reported an error: %s", outcome.text)
	}
	wantResult := map[string]any{"id": fake.startID, "next": startedNext}
	if got := decodeObject(t, outcome.text); !reflect.DeepEqual(got, wantResult) {
		t.Fatalf("step_start result = %v, want %v", got, wantResult)
	}
	want := []enginehost.StepStart{{
		Prompt:    "check the change",
		Workspace: "/work",
		GateName:  "lint",
		GatesFile: "/repo/gates.toml",
		Caller:    store.EpicCaller{Session: daemonSession},
	}}
	if got := fake.calls().starts; !reflect.DeepEqual(got, want) {
		t.Fatalf("step_start reached the daemon as %+v, want %+v", got, want)
	}
}

func TestStepStartRefusedByDaemonReadsAsCodeAndMessage(t *testing.T) {
	fake := &fakeSteps{err: fmt.Errorf("%w: gate lint is not declared", enginehost.ErrBadGate)}
	p := newPeer(t, startDaemon(t, fake), nil)

	outcome := p.tool("step_start", `{"prompt":"check the change","workspace":"/work","gateName":"lint"}`)

	if !outcome.isError {
		t.Fatalf("step_start returned %q without isError", outcome.text)
	}
	want := "invalid_argument: step gate is refused: gate lint is not declared"
	if outcome.text != want {
		t.Fatalf("step_start error text = %q, want %q", outcome.text, want)
	}
}

func TestStepStatusAndStopReachTheDaemonByID(t *testing.T) {
	fake := &fakeSteps{row: fullRow()}
	p := newPeer(t, startDaemon(t, fake), nil)

	status := p.tool("step_status", `{"id":"s1"}`)
	if status.isError {
		t.Fatalf("step_status reported an error: %s", status.text)
	}
	wantStep := map[string]any{
		"id":          "s1",
		"agent":       "reviewer",
		"end":         "done",
		"status":      "pass",
		"stage":       "",
		"doing":       "",
		"epic":        "",
		"task":        "",
		"started":     float64(1700000000),
		"ended":       float64(1700000600),
		"limited":     false,
		"limitKind":   "",
		"limitResets": float64(0),
		"reason":      "returned",
		"checks": []any{
			map[string]any{"round": float64(1), "name": "gate", "ok": false},
			map[string]any{"round": float64(2), "name": "gate", "ok": true},
		},
	}
	if got := decodeObject(t, status.text); !reflect.DeepEqual(got, wantStep) {
		t.Fatalf("step_status result = %v, want %v", got, wantStep)
	}

	stop := p.tool("step_stop", `{"id":"s9"}`)
	if stop.isError {
		t.Fatalf("step_stop reported an error: %s", stop.text)
	}
	if got := decodeObject(t, stop.text); !reflect.DeepEqual(got, map[string]any{"id": "s9", "stopped": true}) {
		t.Fatalf("step_stop result = %v, want id s9 stopped", got)
	}

	calls := fake.calls()
	if !slices.Equal(calls.statuses, []string{"s1"}) {
		t.Fatalf("step_status reached the daemon with ids %v, want [s1]", calls.statuses)
	}
	if !slices.Equal(calls.stops, []string{"s9"}) {
		t.Fatalf("step_stop reached the daemon with ids %v, want [s9]", calls.stops)
	}
}

func TestStepStatusShowsWhetherAStepIsLimitedWithItsKindAndReset(t *testing.T) {
	cases := []struct {
		name string
		row  store.StepRow
		want map[string]any
	}{
		{
			name: "running step is not limited",
			row:  runningRow("s1"),
			want: map[string]any{"limited": false, "limitKind": "", "limitResets": float64(0)},
		},
		{
			name: "limited step shows its kind and reset",
			row:  limitedRow("s1"),
			want: map[string]any{"limited": true, "limitKind": "usage", "limitResets": float64(1700003600)},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := newPeer(t, startDaemon(t, &fakeSteps{row: tc.row}), nil)

			outcome := p.tool("step_status", `{"id":"s1"}`)
			if outcome.isError {
				t.Fatalf("step_status reported an error: %s", outcome.text)
			}
			got := decodeObject(t, outcome.text)
			for key, want := range tc.want {
				if got[key] != want {
					t.Errorf("step_status %s = %v, want %v", key, got[key], want)
				}
			}
		})
	}
}

func TestStepResumeResumesALimitedStepOnce(t *testing.T) {
	fake := &fakeSteps{}
	p := newPeer(t, startDaemon(t, fake), nil)

	outcome := p.tool("step_resume", `{"id":"s1"}`)

	if outcome.isError {
		t.Fatalf("step_resume reported an error: %s", outcome.text)
	}
	if got := decodeObject(t, outcome.text); !reflect.DeepEqual(got, map[string]any{"id": "s1", "resumed": true}) {
		t.Fatalf("step_resume result = %v, want id s1 resumed", got)
	}
	if got := fake.calls().resumes; !slices.Equal(got, []string{"s1"}) {
		t.Fatalf("step_resume reached the daemon with ids %v, want [s1] once", got)
	}
}

func TestDaemonErrorsReadAsCodeAndMessageToolErrors(t *testing.T) {
	cases := []struct {
		name string
		err  error
		tool string
		args string
		want string
	}{
		{
			name: "unknown id", err: store.ErrNoStep, tool: "step_status",
			args: `{"id":"nope"}`, want: "not_found: no step",
		},
		{
			name: "unknown id on stop", err: store.ErrNoStep, tool: "step_stop",
			args: `{"id":"nope"}`, want: "not_found: no step",
		},
		{
			name: "step not limited on resume", err: enginehost.ErrStepNotLimited, tool: "step_resume",
			args: `{"id":"s1"}`, want: "failed_precondition: step is not limited",
		},
		{
			name: "other failure", err: errors.New("disk on fire"), tool: "step_status",
			args: `{"id":"s1"}`, want: "internal: disk on fire",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := newPeer(t, startDaemon(t, &fakeSteps{err: tc.err}), nil)

			outcome := p.tool(tc.tool, tc.args)
			if !outcome.isError {
				t.Fatalf("%s returned %q without isError", tc.tool, outcome.text)
			}
			if outcome.text != tc.want {
				t.Fatalf("%s error text = %q, want %q", tc.tool, outcome.text, tc.want)
			}
		})
	}
}

func TestBadArgumentsAreToolErrorsAndServerKeepsServing(t *testing.T) {
	fake := &fakeSteps{row: fullRow()}
	p := newPeer(t, startDaemon(t, fake), nil)

	bad := []struct {
		name string
		tool string
		args string
		want string
	}{
		{
			name: "start prompt wrong type",
			tool: "step_start",
			args: `{"agent":"a","prompt":3,"workspace":"/w","schema":{}}`,
			want: "prompt",
		},
		{
			name: "start schema is a string",
			tool: "step_start",
			args: `{"agent":"a","prompt":"p","workspace":"/w","schema":"{}"}`,
			want: "schema must be a JSON object",
		},
		{
			name: "start schema is an array",
			tool: "step_start",
			args: `{"agent":"a","prompt":"p","workspace":"/w","schema":[]}`,
			want: "schema must be a JSON object",
		},
		{
			name: "start schema null",
			tool: "step_start",
			args: `{"agent":"a","prompt":"p","workspace":"/w","schema":null}`,
			want: "schema must be a JSON object",
		},
		{
			name: "start unknown key",
			tool: "step_start",
			args: `{"agent":"a","prompt":"p","workspace":"/w","schema":{},"bogus":1}`,
			want: `unknown field "bogus"`,
		},
		{
			name: "start gate argv refused by key",
			tool: "step_start",
			args: `{"agent":"a","prompt":"p","workspace":"/w","schema":{},"gate":["go","test"]}`,
			want: `unknown field "gate"`,
		},
		{
			name: "start gate limit refused by key",
			tool: "step_start",
			args: `{"agent":"a","prompt":"p","workspace":"/w","schema":{},"gateLimitSeconds":90}`,
			want: `unknown field "gateLimitSeconds"`,
		},
		{
			name: "start gateName as number",
			tool: "step_start",
			args: `{"agent":"a","prompt":"p","workspace":"/w","schema":{},"gateName":7}`,
			want: "gateName",
		},
		{
			name: "start gatesFile as number",
			tool: "step_start",
			args: `{"agent":"a","prompt":"p","workspace":"/w","schema":{},"gatesFile":7}`,
			want: "gatesFile",
		},
		{
			name: "start readOnly as text",
			tool: "step_start",
			args: `{"agent":"a","prompt":"p","workspace":"/w","schema":{},"readOnly":"yes"}`,
			want: "readOnly",
		},
		{name: "status missing id", tool: "step_status", args: `{}`, want: "id is required"},
		{name: "status empty id", tool: "step_status", args: `{"id":""}`, want: "id is required"},
		{name: "stop empty id", tool: "step_stop", args: `{"id":""}`, want: "id is required"},
		{name: "stop id wrong type", tool: "step_stop", args: `{"id":7}`, want: "id"},
		{name: "resume empty id", tool: "step_resume", args: `{"id":""}`, want: "id is required"},
		{name: "resume missing id", tool: "step_resume", args: `{}`, want: "id is required"},
	}
	for _, tc := range bad {
		t.Run(tc.name, func(t *testing.T) {
			outcome := p.tool(tc.tool, tc.args)
			if !outcome.isError {
				t.Fatalf("%s returned %q without isError", tc.tool, outcome.text)
			}
			if !strings.Contains(outcome.text, tc.want) {
				t.Fatalf("%s error = %q, want it to contain %q", tc.tool, outcome.text, tc.want)
			}
		})
	}
	if got := fake.calls(); len(got.starts)+len(got.stops)+len(got.statuses)+len(got.waits) != 0 {
		t.Fatalf("bad arguments reached the daemon: %+v", got)
	}

	outcome := p.tool("step_status", `{"id":"s1"}`)
	if outcome.isError {
		t.Fatalf("server stopped serving after bad arguments: %s", outcome.text)
	}
}

// resumeRetrySteps is the Steps service of the resume retry test. Its first ResumeStep answers Unavailable and every
// later one succeeds.
type resumeRetrySteps struct {
	enginev1connect.UnimplementedStepsHandler

	mu    sync.Mutex
	calls int
}

func (s *resumeRetrySteps) ResumeStep(
	context.Context,
	*connect.Request[v1.ResumeStepRequest],
) (*connect.Response[v1.ResumeStepResponse], error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	if s.calls == 1 {
		return nil, connect.NewError(connect.CodeUnavailable, errors.New("orreryd is restarting"))
	}
	return connect.NewResponse(&v1.ResumeStepResponse{}), nil
}

// A resume that meets Unavailable once succeeds on the retry.
func TestStepResumeRetriesOnceAfterUnavailable(t *testing.T) {
	clock := newTestClock()
	service := &resumeRetrySteps{}
	p := startRetryPeer(t, stepsHandler(service), clock)

	outcome := p.tool("step_resume", `{"id":"s1"}`)
	if outcome.isError {
		t.Fatalf("step_resume reported an error: %s", outcome.text)
	}
	if got := decodeObject(t, outcome.text); !reflect.DeepEqual(got, map[string]any{"id": "s1", "resumed": true}) {
		t.Fatalf("step_resume result = %v, want id s1 resumed", got)
	}
	service.mu.Lock()
	calls := service.calls
	service.mu.Unlock()
	if calls != 2 {
		t.Errorf("ResumeStep calls = %d, want 2: the Unavailable call is retried once", calls)
	}
	if got := clock.waitCount(); got != 1 {
		t.Errorf("retry waits = %d, want 1", got)
	}
}

func (f *fakeSteps) StopForPause(ctx context.Context, id string) error { return f.Stop(ctx, id) }
