package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/vada/internal/enginehost"
	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
	"github.com/joshsymonds/vada/internal/gen/vada/engine/v1/enginev1connect"
	"github.com/joshsymonds/vada/internal/protocol"
)

// deliverySession is a session id the controller assigns to a delivery role.
const deliverySession = "d311beef0123456789abcdef01234567"

// deliveryCall is one RPC the Delivery fake received.
type deliveryCall struct {
	method string
	msg    proto.Message
	header http.Header
}

// deliveryFake is a private Delivery service. It records each call and answers it with invented data, or with the error
// fail returns for the call's number, counted from 1. A held fake reports each Act on entered and answers it once
// release closes.
type deliveryFake struct {
	enginev1connect.UnimplementedDeliveryHandler
	mu      sync.Mutex
	calls   []deliveryCall
	fail    func(call int) error
	entered chan struct{}
	release chan struct{}
}

func (f *deliveryFake) record(method string, msg proto.Message, header http.Header) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, deliveryCall{method: method, msg: proto.Clone(msg), header: header.Clone()})
	if f.fail != nil {
		return f.fail(len(f.calls))
	}
	return nil
}

// take returns the calls received since the last take and forgets them.
func (f *deliveryFake) take() []deliveryCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	calls := f.calls
	f.calls = nil
	return calls
}

func (f *deliveryFake) Agree(
	_ context.Context, req *connect.Request[v1.AgreeRequest],
) (*connect.Response[v1.AgreeResponse], error) {
	if err := f.record("Agree", req.Msg, req.Header()); err != nil {
		return nil, err
	}
	return connect.NewResponse(agreeAnswer()), nil
}

func (f *deliveryFake) Control(
	_ context.Context, req *connect.Request[v1.ControlRequest],
) (*connect.Response[v1.ControlResponse], error) {
	if err := f.record("Control", req.Msg, req.Header()); err != nil {
		return nil, err
	}
	return connect.NewResponse(controlAnswer()), nil
}

func (f *deliveryFake) Guide(
	_ context.Context, req *connect.Request[v1.GuideRequest],
) (*connect.Response[v1.GuideResponse], error) {
	if err := f.record("Guide", req.Msg, req.Header()); err != nil {
		return nil, err
	}
	return connect.NewResponse(guideAnswer()), nil
}

func guideAnswer() *v1.GuideResponse {
	return &v1.GuideResponse{Proposal: &v1.GuideProposal{Path: ".vada/delivery.md", Patch: "+# Delivery\n"}}
}

func (f *deliveryFake) Act(
	ctx context.Context, req *connect.Request[v1.ActRequest],
) (*connect.Response[v1.ActResponse], error) {
	if err := f.record("Act", req.Msg, req.Header()); err != nil {
		return nil, err
	}
	if f.release != nil {
		f.entered <- struct{}{}
		select {
		case <-f.release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return connect.NewResponse(actAnswer()), nil
}

func (f *deliveryFake) Inspect(
	_ context.Context, req *connect.Request[v1.InspectRequest],
) (*connect.Response[v1.InspectResponse], error) {
	if err := f.record("Inspect", req.Msg, req.Header()); err != nil {
		return nil, err
	}
	return connect.NewResponse(inspectAnswer()), nil
}

func agreeAnswer() *v1.AgreeResponse { return &v1.AgreeResponse{DesignId: "list", Generation: 2} }

func controlAnswer() *v1.ControlResponse { return &v1.ControlResponse{Version: 9} }

func actAnswer() *v1.ActResponse {
	return &v1.ActResponse{Id: "obs-1", Version: 7, Observation: &v1.Observation{
		Id: "obs-1", ExitCode: proto.Int32(0), Evidence: &v1.Evidence{Text: "a <b> & c"},
	}}
}

func inspectAnswer() *v1.InspectResponse {
	return &v1.InspectResponse{Version: 7, Design: &v1.Design{
		Generation: 2, Execution: v1.ExecutionIntent_EXECUTION_INTENT_ACTIVE,
	}}
}

// startDelivery serves fake on a private sessions.sock and returns the daemon socket path that --socket names.
func startDelivery(t *testing.T, fake *deliveryFake) string {
	t.Helper()
	dir := t.TempDir()
	ln, err := enginehost.Listen(filepath.Join(dir, "sessions.sock"))
	if err != nil {
		t.Fatalf("enginehost.Listen: %v", err)
	}
	mux := http.NewServeMux()
	mux.Handle(enginev1connect.NewDeliveryHandler(fake))
	srv := &http.Server{Handler: mux}
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ln) }()
	t.Cleanup(func() {
		if err := srv.Close(); err != nil {
			t.Errorf("close session server: %v", err)
		}
		if err := <-done; !errors.Is(err, http.ErrServerClosed) {
			t.Errorf("serve session socket: %v", err)
		}
	})
	return filepath.Join(dir, "vadad.sock")
}

// runVadaCommand runs `vada --socket DAEMON ARGS...` with stdin on a retry clock that costs no time.
func runVadaCommand(
	t *testing.T, getenv func(string) string, daemon, stdin string, args ...string,
) toolRun {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := runWithClock(append([]string{"--socket", daemon}, args...), toolStdin(t, stdin), &stdout, &stderr,
		getenv, newRetryClock())
	return toolRun{code: code, stdout: stdout.String(), stderr: stderr.String()}
}

// requireOneCall checks that calls is one call of method carrying want, and returns it.
func requireOneCall(t *testing.T, calls []deliveryCall, method string, want proto.Message) deliveryCall {
	t.Helper()
	if len(calls) != 1 || calls[0].method != method {
		t.Fatalf("the Delivery service received %+v, want one %s", calls, method)
	}
	if !proto.Equal(calls[0].msg, want) {
		t.Fatalf("%s received %v, want %v", method, calls[0].msg, want)
	}
	return calls[0]
}

// requireJSONMessage checks that text is one compact protojson object that decodes to want.
func requireJSONMessage(t *testing.T, text string, want proto.Message) {
	t.Helper()
	got := want.ProtoReflect().New().Interface()
	if err := protojson.Unmarshal([]byte(text), got); err != nil {
		t.Fatalf("result %q is not protojson: %v", text, err)
	}
	if !proto.Equal(got, want) {
		t.Fatalf("result = %v, want %v", got, want)
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, []byte(text)); err != nil || compact.String() != strings.TrimSpace(text) {
		t.Errorf("result %q is not compact JSON", text)
	}
}

// ownerOperation is one owner command with its input, the request the service must receive and its answer.
type ownerOperation struct {
	verb, method, input string
	request, answer     proto.Message
}

func ownerOperations() []ownerOperation {
	return []ownerOperation{
		{
			verb: "agree", method: "Agree",
			input: `{"operationId":"agree-1","designId":"list","intent":"Render lists","expectedGeneration":"1",
				"blueprints":[{"id":"empty","expected":"prints []"}],"authorizeWork":true,
				"destinations":["/home/user/project/out"],"profiles":{"engineer":"opus"}}`,
			request: &v1.AgreeRequest{
				OperationId: "agree-1", DesignId: "list", Intent: "Render lists", ExpectedGeneration: 1,
				Blueprints: []*v1.Blueprint{{Id: "empty", Expected: "prints []"}}, AuthorizeWork: true,
				Destinations: []string{"/home/user/project/out"}, Profiles: map[string]string{"engineer": "opus"},
			},
			answer: agreeAnswer(),
		},
		{
			verb: "control", method: "Control",
			input: `{"operationId":"pause-1","designId":"list","generation":2,"execution":"EXECUTION_INTENT_PAUSED"}`,
			request: &v1.ControlRequest{
				OperationId: "pause-1", DesignId: "list", Generation: 2,
				Action: &v1.ControlRequest_Execution{Execution: v1.ExecutionIntent_EXECUTION_INTENT_PAUSED},
			},
			answer: controlAnswer(),
		},
		{
			verb: "inspect", method: "Inspect",
			input:   `{"designId":"list","part":"history","afterVersion":"4"}`,
			request: &v1.InspectRequest{DesignId: "list", Part: "history", AfterVersion: 4},
			answer:  inspectAnswer(),
		},
		{
			verb: "guide", method: "Guide",
			input:   `{"repository":"/srv/app","revision":"feature","proposal":"# Delivery"}`,
			request: &v1.GuideRequest{Repository: "/srv/app", Revision: "feature", Proposal: "# Delivery"},
			answer:  guideAnswer(),
		},
	}
}

// TestDeliveryCommandCarriesOwnerOperations runs each owner command from a tmux pane. The service receives the request
// stdin holds and the pane that made it, and stdout holds the answer.
func TestDeliveryCommandCarriesOwnerOperations(t *testing.T) {
	t.Parallel()
	for _, op := range ownerOperations() {
		t.Run(op.verb, func(t *testing.T) {
			t.Parallel()
			fake := &deliveryFake{}
			getenv := envFrom(map[string]string{"TMUX": "/tmp/tmux-1000/vada-test,4242,0", "TMUX_PANE": "%3"})
			got := runVadaCommand(t, getenv, startDelivery(t, fake), op.input, "delivery", op.verb)
			if got.code != exitOK || got.stderr != "" {
				t.Fatalf("exit %d stderr %q, want exit %d and no stderr", got.code, got.stderr, exitOK)
			}
			call := requireOneCall(t, fake.take(), op.method, op.request)
			if pane := call.header.Get(protocol.HeaderTmuxPane); pane != "%3" {
				t.Errorf("%s = %q, want %%3", protocol.HeaderTmuxPane, pane)
			}
			requireJSONMessage(t, got.stdout, op.answer)
		})
	}
}

// TestDeliveryCommandIsRefusedInsideASession checks that no session Vada started, a delivery role's or any other,
// acts as the owner. The refusal says what remains possible, and nothing is sent.
func TestDeliveryCommandIsRefusedInsideASession(t *testing.T) {
	t.Parallel()
	for _, session := range []string{deliverySession, "session-7"} {
		for _, op := range ownerOperations() {
			t.Run(session+" "+op.verb, func(t *testing.T) {
				t.Parallel()
				fake := &deliveryFake{}
				getenv := envFrom(map[string]string{protocol.EnvSession: session})
				got := runVadaCommand(t, getenv, startDelivery(t, fake), op.input, "delivery", op.verb)
				if got.code != exitFailure || got.stdout != "" {
					t.Fatalf("exit %d stdout %q, want exit %d and no stdout", got.code, got.stdout, exitFailure)
				}
				if !strings.Contains(got.stderr, "owner") || !strings.Contains(got.stderr, "vada tool") {
					t.Errorf("stderr %q does not name the owner and what a session can run", got.stderr)
				}
				if calls := fake.take(); len(calls) != 0 {
					t.Errorf("the Delivery service received %+v, want nothing", calls)
				}
			})
		}
	}
}

// TestDeliveryCommandRefusesBadInput gives the owner commands command lines and requests that no operation reads. Each
// exits 2 naming the fault, and nothing is sent.
func TestDeliveryCommandRefusesBadInput(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, stdin string
		args        []string
		want        string
	}{
		{name: "no verb", want: "agree|control|guide|inspect"},
		{name: "act is a role's", args: []string{"act"}, stdin: `{}`, want: "agree|control|guide|inspect"},
		{name: "extra argument", args: []string{"inspect", "list"}, stdin: `{}`, want: "stdin"},
		{name: "not an object", args: []string{"inspect"}, stdin: `[]`, want: "inspect"},
		{name: "unknown field", args: []string{"agree"}, stdin: `{"operationId":"a","itent":"x"}`, want: "itent"},
		{
			name: "duplicate field", args: []string{"agree"},
			stdin: `{"operationId":"a","intent":"x","intent":"y"}`, want: "intent",
		},
		{
			name: "two actions", args: []string{"control"},
			stdin: `{"operationId":"a","stop":"x","retry":"y"}`, want: "action",
		},
		{name: "trailing text", args: []string{"inspect"}, stdin: `{} {}`, want: "inspect"},
		{name: "agreement without a key", args: []string{"agree"}, stdin: `{"designId":"list"}`, want: "operationId"},
		{name: "recovery of nothing", args: []string{"recover"}, want: "recover EXECUTION"},
		{name: "unknown recovery", args: []string{"recover", "one", "--force"}, want: "recover EXECUTION"},
		{name: "control without a key", args: []string{"control"}, stdin: `{"stop":"x"}`, want: "operationId"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fake := &deliveryFake{}
			got := runVadaCommand(t, envFrom(nil), startDelivery(t, fake), tc.stdin,
				append([]string{"delivery"}, tc.args...)...)
			message, _, _ := strings.Cut(got.stderr, "\n")
			if got.code != exitUsage || got.stdout != "" || !strings.Contains(message, tc.want) ||
				strings.Contains(message, "unknown subcommand") {
				t.Fatalf("exit %d stdout %q message %q, want exit %d, no stdout and %q", got.code, got.stdout,
					message, exitUsage, tc.want)
			}
			if calls := fake.take(); len(calls) != 0 {
				t.Errorf("the Delivery service received %+v, want nothing", calls)
			}
		})
	}
}

// TestDeliveryRecoverNeedsNoController asks for a command on a host where nothing listens. It is answered from the state
// directory, and a session cannot ask.
func TestDeliveryRecoverNeedsNoController(t *testing.T) {
	t.Parallel()
	state := map[string]string{"HOME": t.TempDir(), "XDG_STATE_HOME": t.TempDir()}
	nowhere := filepath.Join(t.TempDir(), "vadad.sock")
	got := runVadaCommand(t, envFrom(state), nowhere, "", "delivery", "recover", "operation-1")
	if got.code != exitFailure || !strings.Contains(got.stderr, `no guarded command "operation-1" on this host`) {
		t.Fatalf("exit %d stderr %q", got.code, got.stderr)
	}
	state[protocol.EnvSession] = "session-7"
	got = runVadaCommand(t, envFrom(state), nowhere, "", "delivery", "recover", "operation-1", "--restore")
	if got.code != exitFailure || !strings.Contains(got.stderr, "only the owner") {
		t.Fatalf("exit %d stderr %q", got.code, got.stderr)
	}
}

// TestDeliveryCommandReportsARefusalOnce checks that a controller refusal is printed whole with exit 1, and that the
// refused operation is not repeated.
func TestDeliveryCommandReportsARefusalOnce(t *testing.T) {
	t.Parallel()
	for _, op := range ownerOperations() {
		t.Run(op.verb, func(t *testing.T) {
			t.Parallel()
			fake := &deliveryFake{fail: func(int) error {
				return connect.NewError(connect.CodeFailedPrecondition, errors.New("generation 3 is current"))
			}}
			got := runVadaCommand(t, envFrom(nil), startDelivery(t, fake), op.input, "delivery", op.verb)
			if got.code != exitFailure || got.stdout != "" || !strings.Contains(got.stderr, "generation 3 is current") {
				t.Fatalf("exit %d stdout %q stderr %q, want exit %d and the refusal", got.code, got.stdout,
					got.stderr, exitFailure)
			}
			requireOneCall(t, fake.take(), op.method, op.request)
		})
	}
}

// requireRepeated checks that the service received the same request twice, under the same key.
func requireRepeated(t *testing.T, calls []deliveryCall, method string, want proto.Message) {
	t.Helper()
	if len(calls) != 2 {
		t.Fatalf("the Delivery service received %d calls, want the lost call and its repeat", len(calls))
	}
	for i := range calls {
		requireOneCall(t, calls[i:i+1], method, want)
	}
}

// unavailableOnce fails the first call as a controller that is restarting.
func unavailableOnce(call int) error {
	if call == 1 {
		return connect.NewError(connect.CodeUnavailable, errors.New("restarting"))
	}
	return nil
}

// TestDeliveryCommandRepeatsALostCallUnderItsKey checks that an owner command outlives a controller restart by sending
// the same request again.
func TestDeliveryCommandRepeatsALostCallUnderItsKey(t *testing.T) {
	t.Parallel()
	for _, op := range ownerOperations() {
		t.Run(op.verb, func(t *testing.T) {
			t.Parallel()
			fake := &deliveryFake{fail: unavailableOnce}
			got := runVadaCommand(t, envFrom(nil), startDelivery(t, fake), op.input, "delivery", op.verb)
			if got.code != exitOK {
				t.Fatalf("exit %d stderr %q, want exit %d", got.code, got.stderr, exitOK)
			}
			requireRepeated(t, fake.take(), op.method, op.request)
		})
	}
}

// mcpToolNames returns the tools that `vada mcp ARGS...` serves a session with getenv as its environment.
func mcpToolNames(t *testing.T, getenv func(string) string, daemon string, args ...string) []string {
	t.Helper()
	cmd := startCallerRun(t, getenv, append([]string{"--socket", daemon, "mcp"}, args...)...)
	cmd.send(mcpInitialize)
	requireResult(t, cmd.receive(), 1)
	cmd.send(mcpInitialized)
	cmd.send(mcpList)
	var listed struct {
		Tools []struct {
			Name string `json:"name"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(requireResult(t, cmd.receive(), 2), &listed); err != nil {
		t.Fatalf("decode tools/list: %v", err)
	}
	if code := cmd.finish(); code != exitOK {
		t.Fatalf("vada mcp exit = %d, want %d; stderr %q", code, exitOK, cmd.stderr.String())
	}
	names := make([]string, 0, len(listed.Tools))
	for _, tool := range listed.Tools {
		names = append(names, tool.Name)
	}
	return names
}

// commandToolNames returns the tools that `vada tool --help` lists.
func commandToolNames(t *testing.T, getenv func(string) string, daemon string) []string {
	t.Helper()
	got := runToolCommand(t, getenv, daemon, "", "--help")
	if got.code != exitOK {
		t.Fatalf("vada tool --help exit = %d; stderr %q", got.code, got.stderr)
	}
	var names []string
	for line := range strings.Lines(got.stdout) {
		name, _, _ := strings.Cut(line, "\t")
		names = append(names, name)
	}
	return names
}

// TestDeliverySessionGetsOnlyTheDeliveryTools checks that a delivery session is served the two delivery tools and no
// other, whichever way its provider starts the server, and cannot start a step.
func TestDeliverySessionGetsOnlyTheDeliveryTools(t *testing.T) {
	t.Parallel()
	getenv := envFrom(map[string]string{protocol.EnvSession: deliverySession})
	daemon := startToolDaemon(t, &toolFake{})
	want := []string{"delivery_act", "delivery_inspect"}
	for _, args := range [][]string{nil, {"--step"}} {
		if got := mcpToolNames(t, getenv, daemon, args...); !slices.Equal(got, want) {
			t.Errorf("vada mcp %v serves %v, want %v", args, got, want)
		}
	}
	if got := commandToolNames(t, getenv, daemon); !slices.Equal(got, want) {
		t.Errorf("vada tool --help lists %v, want %v", got, want)
	}
	if got := runToolCommand(t, getenv, daemon, stepStartArgs(t), "step_start"); got.code != exitUsage {
		t.Errorf("vada tool step_start exit = %d stdout %q, want exit %d", got.code, got.stdout, exitUsage)
	}
}

// TestOtherSessionsKeepTheStandaloneTools checks the standalone tools and the additional Design tools
// available only to held conversations.
func TestOtherSessionsKeepTheStandaloneTools(t *testing.T) {
	t.Parallel()
	daemon := startToolDaemon(t, &toolFake{})
	for name, session := range map[string]string{
		"none":         "",
		"named":        "session-7",
		"other prefix": "0" + deliverySession[1:],
		"short":        deliverySession[:31],
		"long":         deliverySession + "0",
		"upper case":   strings.ToUpper(deliverySession),
		"upper tail":   deliverySession[:31] + "F",
		"not hex":      deliverySession[:31] + "g",
		"newline":      deliverySession + "\n",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			getenv := envFrom(map[string]string{protocol.EnvSession: session})
			full := mcpToolNames(t, getenv, daemon)
			step := mcpToolNames(t, getenv, daemon, "--step")
			for _, names := range [][]string{full, step, commandToolNames(t, getenv, daemon)} {
				conversation := session != "" && slices.Contains(names, "cron_list")
				var delivery []string
				for _, tool := range names {
					if strings.HasPrefix(tool, "delivery_") {
						delivery = append(delivery, tool)
					}
				}
				var want []string
				if conversation {
					want = []string{
						"delivery_act",
						"delivery_control",
						"delivery_director_inspect",
						"delivery_guide",
						"delivery_inspect",
						"delivery_submit",
					}
				}
				if !slices.Contains(names, "step_start") || !slices.Equal(delivery, want) {
					t.Errorf("tools = %v, want standalone tools and %v", names, want)
				}
			}
			if !slices.Contains(full, "cron_list") || slices.Contains(step, "cron_list") {
				t.Errorf("mcp serves %v and mcp --step %v, want cron_list in the first alone", full, step)
			}
		})
	}
}

// roleCall is one delivery tool call with its arguments, the request the service must receive and its answer.
type roleCall struct {
	name, tool, method, args string
	request, answer          proto.Message
}

// servedParts returns the parts that delivery_inspect says it reads when it refuses another one.
func servedParts(t *testing.T, getenv func(string) string, daemon string) []string {
	t.Helper()
	got := runToolCommand(t, getenv, daemon, `{"designId":"list","part":"transcript"}`, "delivery_inspect")
	_, list, found := strings.Cut(got.stdout+got.stderr, "is none of ")
	parts := strings.Split(strings.TrimSpace(list), ", ")
	if !found || !slices.Contains(parts, "index") || !slices.Contains(parts, "assurance") {
		t.Fatalf("the refusal of an unknown part lists %q: %s%s", parts, got.stdout, got.stderr)
	}
	return parts
}

// roleCalls returns one call for each of the parts that delivery_inspect reads and one for each action delivery_act
// takes.
func roleCalls(t *testing.T, parts []string) []roleCall {
	t.Helper()
	calls := make(
		[]roleCall,
		0,
		len(parts)+(&v1.ActRequest{}).ProtoReflect().Descriptor().Oneofs().Get(0).Fields().Len(),
	)
	for _, part := range parts {
		calls = append(calls, roleCall{
			name: part, tool: "delivery_inspect", method: "Inspect",
			args:    `{"designId":"list","part":"` + part + `","id":"c1"}`,
			request: &v1.InspectRequest{DesignId: "list", Part: part, Id: "c1"}, answer: inspectAnswer(),
		})
	}
	evidence := `{"text":"seen","blueprints":["b"],"observations":["o"],"limitations":"one host",` +
		`"subject":{"kind":"SUBJECT_KIND_CANDIDATE","id":"k1"}}`
	for action, value := range map[string]string{
		"commission":      `{"id":"c1","objective":"x","blueprints":["b"],"owned":["a"],"revision":"r","target":"Accepted"}`,
		"delegate":        `{"id":"a1","title":"t","brief":"x","owned":["a"],"base":"r"}`,
		"submit":          `{"id":"k1","changes":["c1"],"inputs":["i"],"base":"r","package":{"digest":"sha256:0","size":"1"}}`,
		"observe":         evidence,
		"finding":         evidence,
		"note":            `"context"`,
		"wait":            `{"event":"device","detail":"phone"}`,
		"ask":             `{"event":"q1","detail":"which?"}`,
		"resolve":         `{"finding":"f1","explanation":"fixed","observations":["o"]}`,
		"fulfill":         `{"releases":["r1"],"observations":["o"],"explanation":"works","limitations":"none"}`,
		"correct":         `{"change":"c1","finding":"f1"}`,
		"guide":           `{"change":"c1","detail":"Integration owns full checks"}`,
		"publish":         `"k1"`,
		"capture":         `{"argv":["./check"],"blueprints":["b"],"release":"r1","destination":"d","revision":"r"}`,
		"answer":          `{"event":"q1","detail":"that"}`,
		"acknowledge":     `"n1"`,
		"assess":          `{"assignment":"a1","explanation":"reuse"}`,
		"consult":         `"Review signed numbers"`,
		"retain":          `{"subject":{"kind":"SUBJECT_KIND_CANDIDATE","id":"fixed"},"explanation":"Independent work"}`,
		"retryCheck":      `"check/fixed/0"`,
		"retryReview":     `"fixed"`,
		"retryChecks":     `{"candidates":["fixed"]}`,
		"retryAttempt":    `"first"`,
		"stopAttempt":     `"check/fixed/0"`,
		"stopBatch":       `"batch-id"`,
		"expectations":    `"Preserve unattended operation."`,
		"scopeReport":     `{"concerns":[{"subjects":["1"],"basis":"unattended","counterexample":"prompts for input"}]}`,
		"claim":           `{"failure":"incorrect output","anchor":"empty","reproduce":"./list"}`,
		"verdict":         `{"finding":"f1","result":"confirmed","evidence":"printed null"}`,
		"discovery":       `{"candidate":"fixed","risk":"missing coverage"}`,
		"relate":          `{"kind":"companion","change":"c1","withDesign":"notes","withChange":"n1","reason":"one announcement"}`,
		"request":         `"k1"`,
		"rollout":         `{"candidate":"k1","reason":"smoke fails","rollback":["d"]}`,
		"refreshGuidance": `{"reason":"New trigger","path":"docs/deploy.md","use":"main","reassess":["d"],"resume":["e"]}`,
		"plan": `{"outcome":"every host runs it","steps":[{"id":"s1","action":"dispatch","resources":["d"],` +
			`"requires":["ready"]}],"claims":[{"id":"ready","expected":"smoke passes"}],"reason":"The guide says so"}`,
		"assure":  `{"claim":"ready","standing":"met","explanation":"smoke passed","observations":["o"]}`,
		"confirm": `{"destination":"service:api","observation":"live","explanation":"Exact revision","health":"healthy"}`,
		"audience": `{"source":"the enrolled hosts","members":[{"target":"laptop","state":"AUDIENCE_STATE_REQUIRED",` +
			`"offline":true,"destinations":["/srv/laptop/app"]}]}`,
		"transition": `{"id":"api","reason":"The guide says so","deadlineSeconds":600,"retrySeconds":5,"startSeconds":120,` +
			`"expires":1798200000000,"evidence":["o"],"after":["canary"],"apply":{"binding":"deploy","args":["api"]},` +
			`"changes":[{"kind":"service","id":"api","action":"deploy","expect":"v1","desired":"v2","indirect":true,` +
			`"read":{"binding":"version","args":["api"]},"pattern":"(v.*)","emptyIsAbsent":true}],` +
			`"probes":[{"name":"smoke","run":{"binding":"check"},"expect":"ok"}],"recovery":{"withinSeconds":60,` +
			`"health":{"name":"up","run":{"binding":"check"}},"restore":{"binding":"back"},` +
			`"compatible":{"name":"old","run":{"binding":"fits"}}}}`,
	} {
		args := `{"operationId":"op-1","designId":"list","generation":2,"` + action + `":` + value + `}`
		request := &v1.ActRequest{}
		if err := protojson.Unmarshal([]byte(args), request); err != nil {
			t.Fatalf("%s arguments: %v", action, err)
		}
		calls = append(calls, roleCall{
			name: action, tool: "delivery_act", method: "Act", args: args, request: request, answer: actAnswer(),
		})
	}
	if len(calls) != cap(calls) {
		t.Fatalf("there are %d role calls, want one for each of the %d parts and actions", len(calls), cap(calls))
	}
	return calls
}

// TestDeliveryToolsCarryRoleCalls makes every role call over MCP and as vada tool. Each reaches the service as the
// request its arguments spell, from the delivery session, and answers with the response as protojson.
func TestDeliveryToolsCarryRoleCalls(t *testing.T) {
	t.Parallel()
	fake := &deliveryFake{}
	daemon := startDelivery(t, fake)
	getenv := envFrom(map[string]string{
		protocol.EnvSession: deliverySession, "TMUX": "/tmp/tmux-1000/vada-test,4242,0", "TMUX_PANE": "%3",
	})
	cmd := startCallerRun(t, getenv, "--socket", daemon, "mcp", "--step")
	cmd.send(mcpInitialize)
	requireResult(t, cmd.receive(), 1)
	cmd.send(mcpInitialized)
	for i, call := range roleCalls(t, servedParts(t, getenv, daemon)) {
		reply := callMCPTool(t, cmd, i+firstToolCallID, call.tool, json.RawMessage(call.args))
		if reply.isError {
			t.Fatalf("%s %s over MCP: %s", call.tool, call.name, reply.text)
		}
		overMCP := requireOneCall(t, fake.take(), call.method, call.request)
		requireJSONMessage(t, reply.text, call.answer)

		got := runToolCommand(t, getenv, daemon, call.args, call.tool)
		if got.code != exitOK || got.stdout != reply.text+"\n" {
			t.Fatalf("vada tool %s %s: exit %d stdout %q stderr %q, want exit %d and %q", call.tool, call.name,
				got.code, got.stdout, got.stderr, exitOK, reply.text)
		}
		asCommand := requireOneCall(t, fake.take(), call.method, call.request)
		for _, made := range []deliveryCall{overMCP, asCommand} {
			if session := made.header.Get(protocol.HeaderSession); session != deliverySession {
				t.Errorf("%s %s: %s = %q, want %q", call.tool, call.name, protocol.HeaderSession, session,
					deliverySession)
			}
			if pane := made.header.Get(protocol.HeaderTmuxPane); pane != "" {
				t.Errorf("%s %s: %s = %q, want none", call.tool, call.name, protocol.HeaderTmuxPane, pane)
			}
		}
	}
	if code := cmd.finish(); code != exitOK {
		t.Fatalf("vada mcp exit = %d, want %d; stderr %q", code, exitOK, cmd.stderr.String())
	}
}

// TestDeliveryToolsRefuseArgumentsOutsideTheirSchema checks that a call the schema does not admit is a tool error that
// names the fault, and that nothing is sent.
func TestDeliveryToolsRefuseArgumentsOutsideTheirSchema(t *testing.T) {
	t.Parallel()
	tests := []struct{ name, tool, args, want string }{
		{"unknown part", "delivery_inspect", `{"designId":"list","part":"transcript"}`, "releases"},
		{"no part", "delivery_inspect", `{"designId":"list"}`, "part"},
		{"no design to inspect", "delivery_inspect", `{"part":"index"}`, "designId"},
		{"unknown inspect field", "delivery_inspect", `{"designId":"list","part":"index","limit":3}`, "limit"},
		{"no operation", "delivery_act", `{"designId":"list","generation":1,"note":"x"}`, "operationId"},
		{"no design", "delivery_act", `{"operationId":"a","generation":1,"note":"x"}`, "designId"},
		{"no generation", "delivery_act", `{"operationId":"a","designId":"list","note":"x"}`, "generation"},
		{"no action", "delivery_act", `{"operationId":"a","designId":"list","generation":1}`, "commission"},
		{
			"two actions", "delivery_act",
			`{"operationId":"a","designId":"list","generation":1,"note":"x","publish":"k1"}`, "action",
		},
		{
			"asserted authority", "delivery_act",
			`{"operationId":"a","designId":"list","generation":1,"actor":"owner","note":"x"}`, "actor",
		},
		{
			"unknown nested field", "delivery_act",
			`{"operationId":"a","designId":"list","generation":1,"correct":{"change":"c","why":"x"}}`, "why",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fake := &deliveryFake{}
			getenv := envFrom(map[string]string{protocol.EnvSession: deliverySession})
			got := runToolCommand(t, getenv, startDelivery(t, fake), tc.args, tc.tool)
			if got.code != exitFailure || got.stdout != "" || !strings.Contains(got.stderr, tc.want) {
				t.Fatalf("exit %d stdout %q stderr %q, want exit %d and %q", got.code, got.stdout, got.stderr,
					exitFailure, tc.want)
			}
			if calls := fake.take(); len(calls) != 0 {
				t.Errorf("the Delivery service received %+v, want nothing", calls)
			}
		})
	}
}

// TestDeliveryToolRepeatsALostCallUnderItsKey checks that a call outlives a controller restart by sending the
// same request again, and that a refusal is sent once and reaches the model whole.
func TestDeliveryToolRepeatsALostCallUnderItsKey(t *testing.T) {
	t.Parallel()
	for _, session := range []string{deliverySession, "conversation"} {
		t.Run(session, func(t *testing.T) {
			t.Parallel()
			checkDeliveryRetries(t, session)
		})
	}
}

func checkDeliveryRetries(t *testing.T, session string) {
	t.Helper()
	getenv := envFrom(map[string]string{protocol.EnvSession: session})
	inspect := "delivery_inspect"
	if session == "conversation" {
		inspect = "delivery_director_inspect"
	}
	for _, call := range []roleCall{
		{
			tool: "delivery_act", method: "Act",
			args: `{"operationId":"op-1","designId":"list","generation":"2","note":"x"}`,
			request: &v1.ActRequest{
				OperationId: "op-1", DesignId: "list", Generation: 2, Action: &v1.ActRequest_Note{Note: "x"},
			},
		},
		{
			tool: inspect, method: "Inspect", args: `{"designId":"list","part":"index"}`,
			request: &v1.InspectRequest{DesignId: "list", Part: "index"},
		},
	} {
		t.Run(call.tool, func(t *testing.T) {
			t.Parallel()
			fake := &deliveryFake{fail: unavailableOnce}
			got := runVadaCommand(t, getenv, startDelivery(t, fake), call.args, "tool", call.tool)
			if got.code != exitOK {
				t.Fatalf("exit %d stderr %q, want exit %d", got.code, got.stderr, exitOK)
			}
			requireRepeated(t, fake.take(), call.method, call.request)

			refusing := &deliveryFake{fail: func(int) error {
				return connect.NewError(connect.CodePermissionDenied, errors.New("another Engineer owns c1"))
			}}
			got = runVadaCommand(t, getenv, startDelivery(t, refusing), call.args, "tool", call.tool)
			if got.code != exitFailure || !strings.Contains(got.stderr, "another Engineer owns c1") {
				t.Fatalf("exit %d stderr %q, want exit %d and the refusal", got.code, got.stderr, exitFailure)
			}
			requireOneCall(t, refusing.take(), call.method, call.request)
		})
	}
}

// TestDeliveryActOutlivesItsCancellation cancels a delivery_act the controller is carrying out. The call finishes, so
// the model learns what was recorded.
func TestDeliveryActOutlivesItsCancellation(t *testing.T) {
	t.Parallel()
	fake := &deliveryFake{entered: make(chan struct{}, 1), release: make(chan struct{})}
	getenv := envFrom(map[string]string{protocol.EnvSession: deliverySession})
	cmd := startCallerRun(t, getenv, "--socket", startDelivery(t, fake), "mcp")
	cmd.send(mcpInitialize)
	requireResult(t, cmd.receive(), 1)
	cmd.send(mcpInitialized)
	cmd.send(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"delivery_act","arguments":` +
		`{"operationId":"op-1","designId":"list","generation":2,"note":"x"}}}`)
	entered := make(chan mcpReply, 1)
	go func() {
		// A server without the tool answers at once, and never enters the service.
		line, err := cmd.lines.ReadBytes('\n')
		var reply mcpReply
		if err == nil {
			err = json.Unmarshal(line, &reply)
		}
		if err != nil {
			t.Errorf("read the reply after the call: %v", err)
		}
		entered <- reply
	}()
	select {
	case <-fake.entered:
	case reply := <-entered:
		t.Fatalf("delivery_act never reached the service: %+v", reply)
	}
	cmd.send(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":2}}`)
	// The server reads in order, so its answer to the ping follows the cancellation.
	cmd.send(`{"jsonrpc":"2.0","id":3,"method":"ping"}`)
	requireResult(t, <-entered, 3)
	close(fake.release)
	var called struct {
		IsError bool `json:"isError"`
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
	}
	if err := json.Unmarshal(requireResult(t, cmd.receive(), 2), &called); err != nil {
		t.Fatalf("decode the reply: %v", err)
	}
	if called.IsError || len(called.Content) != 1 {
		t.Fatalf("the canceled delivery_act answered %+v, want its result", called)
	}
	requireJSONMessage(t, called.Content[0].Text, actAnswer())
	if code := cmd.finish(); code != exitOK {
		t.Fatalf("vada mcp exit = %d, want %d; stderr %q", code, exitOK, cmd.stderr.String())
	}
}

func TestDeliveryTell(t *testing.T) {
	t.Parallel()
	fake := &deliveryFake{}
	result := runVadaCommand(
		t,
		envFrom(nil),
		startDelivery(t, fake),
		"What happens for empty input?",
		"delivery",
		"tell",
		"list",
		"2",
		"clarify",
	)
	if result.code != exitOK {
		t.Fatal(result.stderr)
	}
	requireOneCall(
		t,
		fake.take(),
		"Control",
		&v1.ControlRequest{
			DesignId:    "list",
			Generation:  2,
			OperationId: "clarify",
			Action:      &v1.ControlRequest_Message{Message: "What happens for empty input?"},
		},
	)
}

func TestDeliveryRoleToolChoices(t *testing.T) {
	for _, tc := range []struct{ tag, yes, no string }{
		{"d1", "fulfill", "publish"}, {"e1", "submit", "commission"}, {"a1", "observe", "fulfill"},
		{"e2", "consult", "submit"}, {"a2", "finding", "consult"}, {"b1", "publish", "fulfill"},
	} {
		t.Run(tc.tag, func(t *testing.T) {
			session := "d311beef" + tc.tag + strings.Repeat("0", 22)
			table, err := newToolTable(
				globals{daemonSocket: "/tmp/private.sock"},
				envFrom(map[string]string{protocol.EnvSession: session}),
			)
			if err != nil {
				t.Fatal(err)
			}
			if _, ok := table.Lookup("delivery_submit"); ok != (tc.tag == "d1") {
				t.Fatalf("submission offered to %s: %t", tc.tag, ok)
			}
			for _, tool := range table.Tools() {
				if tool.Name != "delivery_act" {
					continue
				}
				var schema struct{ Properties map[string]json.RawMessage }
				if err = json.Unmarshal(tool.InputSchema, &schema); err != nil {
					t.Fatal(err)
				}
				if schema.Properties[tc.yes] == nil || schema.Properties[tc.no] != nil ||
					schema.Properties["wait"] == nil ||
					schema.Properties["acknowledge"] == nil {
					t.Fatalf("need %s, should omit %s", tc.yes, tc.no)
				}
				return
			}
			t.Fatal("missing actions")
		})
	}
}
