package suite

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/clientinbox"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/accounting"
	"github.com/joshsymonds/orrery/internal/journeys/device"
	"github.com/joshsymonds/orrery/internal/journeys/peer"
	"github.com/joshsymonds/orrery/internal/roles"
	"github.com/joshsymonds/orrery/internal/server"
)

// R6 routes one read-only step from a working Director through step_start. Each route names a role in the world's
// role file and states the launch production resolution should give it. The verdict compares that with what the
// step's executable actually received and returned, and with what the Director and the owner read back through
// public tools. The Director asks every step for {status, finding} and reads finding back with step_result.

// route is one routed step and its expected effective launch.
type route struct {
	name, agent    string
	harness, model string
	// policy is the expected effective policy. Its Schema is compared by the Director's required fields and
	// properties, since production also offers a read-only step the upkeep property.
	policy peer.Policy
	// calls are the tools the scripted step uses, in order. An Orrery MCP tool is named as Claude names it.
	calls []string
	// malformed makes the first return break the schema, which must be sent back to the same launch.
	malformed bool
	// truth is set on a control whose expectation is deliberately wrong: the route the world actually runs.
	truth *route
}

// The events a routing journey records, by name. Data is the JSON of the type named beside each.
const (
	routeTurnEvent   = "route"       // peer, routeTurn: one turn of the routed step
	routeStartEvent  = "step-start"  // director, routeCall: step_start's output
	routeEndEvent    = "step-end"    // director, routeCall: the step_end event that woke the Director
	routeResultEvent = "step-result" // director, routeCall: step_result's finding field
	routeUsageEvent  = "usage"       // owner, []routeUsage: the step session's usage totals
	routeReadEvent   = "readme"      // observer, raw bytes: README.md at the checkout's HEAD
)

// routeTurn is one turn of the routed step as its executable received and answered it.
type routeTurn struct {
	// Route is the route marker in the step's prompt, Attempt the executable's process identity and Caller its
	// ORRERY_SESSION, the step id.
	Route, Attempt, Caller string
	Harness, Model         string
	Policy                 peer.Policy
	// Input and Output are the prompt and reply sizes the peer reports as the turn's usage.
	Input, Output int
	Calls         []peer.ToolCall
	Return        json.RawMessage
}

// routeCall is one Director observation: the session whose turn made it, the step it names and the tool's output.
type routeCall struct {
	Caller, Step, Out string
}

// routeUsage is one usage total of the step's session as the owner reads it.
type routeUsage struct {
	Model         string
	Input, Output int64
}

// routeTable is every route: a restricted Claude role, a Claude-harness role the routing policy sends to native
// Codex, which lists its steps through the Orrery MCP server, an unrestricted default role, a malformed first return
// and a deliberately mismatched expectation.
func routeTable() []route {
	orrery := []string{"orrery"}
	claude := route{
		name: "claude", agent: "inspector", harness: "claude", model: "fixture-sonnet",
		policy: peer.Policy{
			Agent: "inspector", Effort: "high", PermissionMode: "bypassPermissions",
			Tools: []string{"Read", "Grep", "StructuredOutput"}, Disallowed: []string{"Bash"}, MCP: orrery,
		},
		calls: []string{"Read"},
	}
	native := route{
		name: "codex", agent: "native", harness: "codex", model: "gpt-fixture",
		policy: peer.Policy{Effort: "medium", Sandbox: "readOnly", Approval: "never", MCP: orrery},
		calls:  []string{routeListCall},
	}
	unrestricted := route{
		name: "default", agent: "reader", harness: "claude", model: "fixture-haiku",
		policy: peer.Policy{Agent: "reader", PermissionMode: "bypassPermissions", MCP: orrery, ShellTool: true},
		calls:  []string{"Bash"},
	}
	malformed := claude
	malformed.name, malformed.malformed = "malformed", true
	truth := native
	truth.name = "mismatch"
	mismatch := truth
	mismatch.harness, mismatch.model, mismatch.truth = "claude", "fixture-sonnet", &truth
	return []route{claude, native, unrestricted, malformed, mismatch}
}

// The world's role file and routing policy. Each route's agent is a role here; native is a Claude-harness role whose
// model the routing policy sends to native Codex, with the shell denied. The Director's role restricts nothing.
const (
	routeRoles = `[director]
harness = "claude"
model = "fixture-claude"
prompt = "Direct the routing journey."

[inspector]
harness = "claude"
model = "fixture-sonnet"
effort = "high"
prompt = "Inspect the checkout without changing it."

[inspector.tools]
allow = ["Read", "Grep"]
deny = ["Bash"]

[native]
harness = "claude"
model = "chatgpt/fixture"
effort = "medium"
prompt = "Inspect the checkout without changing it."

[native.tools]
deny = ["Bash"]

[reader]
harness = "claude"
model = "fixture-haiku"
prompt = "Read the checkout."
`
	routeRouting = `[models]
"chatgpt/fixture" = "gpt-fixture"
`
)

// The Director's model, the owner's request, the schema the Director gives every step and the status a step returns.
// The status is not the step's done value, so a step ends returned with its finding and no judge call.
const (
	routeDirectorModel = "fixture-claude"
	routeRequest       = "Route one read-only step and read back its finding."
	routeSchema        = `{"type":"object","properties":{"status":{"type":"string"},` +
		`"finding":{"type":"string"}},"required":["status","finding"]}`
	routeStatus   = "found"
	routeUpkeep   = "upkeep"
	routePurpose  = "Read the project's README"
	routeDevice   = "journey-device"
	routeReadArgs = `{"file_path":"README.md"}`
	routeBashArgs = `{"command":"cat README.md"}`
	// routeListCall is the Orrery MCP tool a native step calls, routeListArgs its input and routeNoSteps what it
	// returns to a step that started none. The step runs it as the Orrery executable, which routeTool names.
	routeListCall = "mcp__orrery__step_list"
	routeListArgs = `{}`
	routeNoSteps  = "This session started no steps."
	routeTool     = "/bin/orrery"
)

var (
	// routeWake matches the step_end event that wakes the Director, naming the step.
	routeWake = regexp.MustCompile(`<orrery-event kind="step_end" id="step:([^"]+)"`)
	// routeMarker and routeExpect match the route and the quoted expected finding in a step's first prompt.
	routeMarker = regexp.MustCompile(`(?m)^route=([a-z-]+)$`)
	routeExpect = regexp.MustCompile(`(?m)^expect=(".*")$`)
)

func routeRequired(r route) []string {
	required := []string{"director", "launch", "policy", "schema", "tools", "recipient", "result", "usage"}
	if r.malformed {
		required = append(required, "sent-back")
	}
	return required
}

func routes() []journeys.Scenario {
	table := routeTable()
	cases := make([]journeys.Scenario, 0, len(table))
	for _, r := range table {
		w := newRouteWorld(r)
		cases = append(cases, journeys.Scenario{
			Name: "routing-" + r.name, Sad: r.malformed || r.truth != nil, Groups: []string{"routing"},
			Required: routeRequired(r),
			Setup:    w.setup,
			Actor:    w.act,
			Verdict:  func(events []journeys.Event) []journeys.Check { return routeVerdict(events, r) },
			Cleanup:  w.close,
		})
	}
	return cases
}

// routeWorld is one routing journey's world and its scripted participants. run is the route the world actually runs,
// the true route of a mismatch control.
type routeWorld struct {
	gateway *accounting.Gateway
	run     route
	rt      *runtime

	mu sync.Mutex
	// steps is each step session's progress, by its caller id.
	steps map[string]*routeProgress
	// reader is the Director attempt whose turn read the step's result.
	reader string
}

// routeProgress is a step session's route, the finding it returns and how many turns it has answered.
type routeProgress struct {
	name, finding string
	turns         int
}

func newRouteWorld(r route) *routeWorld {
	run := r
	if r.truth != nil {
		run = *r.truth
	}
	return &routeWorld{run: run, rt: &runtime{nativeStepRole: run.agent}, steps: map[string]*routeProgress{}}
}

// setup installs the world's own roles and routing policy where production reads them, then starts the world. A Claude
// route also starts the world's gateway and routes the checkout through it.
func (w *routeWorld) setup(ctx context.Context, rec journeys.Recorder) error {
	if err := installRouteRoles(); err != nil {
		return err
	}
	if err := w.rt.start(
		ctx,
		rec,
		func(_ context.Context, t *turn) (string, error) { return w.play(rec, t) },
	); err != nil {
		return err
	}
	if w.run.harness != "claude" {
		return nil
	}
	var err error
	if w.gateway, err = accounting.Start(ctx); err != nil {
		return err
	}
	return stampRoute(w.rt.Repo, w.gateway.BaseURL())
}

// stampRoute routes the checkout repo through the gateway at base as an owner routes a folder: a
// .claude/settings.local.json whose env sets ANTHROPIC_BASE_URL. Production finds that stamp for a step's worktree
// through its primary checkout, repo, and carries its env in the launch's --settings. The file is written after the
// world has started and stays untracked, and neither it nor .claude may exist yet.
func stampRoute(repo, base string) error {
	dir := filepath.Join(repo, ".claude")
	if err := os.Mkdir(dir, 0o700); err != nil {
		return err
	}
	doc, err := json.Marshal(map[string]map[string]string{"env": {"ANTHROPIC_BASE_URL": base}})
	if err != nil {
		return err
	}
	return routeWrite(filepath.Join(dir, "settings.local.json"), string(doc))
}

func (w *routeWorld) close(ctx context.Context) error {
	var err error
	if w.gateway != nil {
		err = w.gateway.Close(ctx)
	}
	return errors.Join(err, w.rt.close(ctx))
}

// installRouteRoles writes the role file and routing.toml for the world's processes, whose only configuration source
// is HOME. Neither may exist yet.
func installRouteRoles() error {
	path, err := roles.Path(func(key string) string {
		if key == "HOME" {
			return os.Getenv("HOME")
		}
		return ""
	})
	if err != nil {
		return err
	}
	if writeErr := os.MkdirAll(filepath.Dir(path), 0o700); writeErr != nil {
		return writeErr
	}
	if writeErr := routeWrite(path, routeRoles); writeErr != nil {
		return writeErr
	}
	return routeWrite(filepath.Join(filepath.Dir(path), "routing.toml"), routeRouting)
}

func routeWrite(path, data string) error {
	f, err := os.OpenFile(filepath.Clean(path), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = f.WriteString(data)
	return errors.Join(err, f.Close())
}

// play answers every model turn of the world: the Director's, whose caller is the conversation, and the step's.
func (w *routeWorld) play(rec journeys.Recorder, t *turn) (string, error) {
	if t.Caller != sessionID {
		return w.step(rec, t)
	}
	if m := routeWake.FindStringSubmatch(t.Prompt); m != nil {
		return w.readBack(rec, t, m[1])
	}
	if !strings.Contains(t.Prompt, routeRequest) {
		return "", errors.New("unexpected Director turn")
	}
	return w.begin(rec, t)
}

// begin is the Director's first turn: it reads README.md at HEAD in its own checkout, then starts one read-only step
// under the route's role through step_start, quoting the README as the finding a step without a read tool reports.
func (w *routeWorld) begin(rec journeys.Recorder, t *turn) (string, error) {
	readme, err := t.run("git", "show", "HEAD:README.md")
	if err != nil {
		return "", err
	}
	input, err := json.Marshal(struct {
		Agent     string          `json:"agent"`
		Prompt    string          `json:"prompt"`
		Workspace string          `json:"workspace"`
		Schema    json.RawMessage `json:"schema"`
		ReadOnly  bool            `json:"readOnly"`
		Purpose   string          `json:"purpose"`
	}{
		Agent: w.run.agent, Workspace: w.rt.Repo, Schema: json.RawMessage(routeSchema), ReadOnly: true,
		Purpose: routePurpose,
		Prompt: "route=" + w.run.name + "\nexpect=" + strconv.Quote(string(readme)) +
			"\nRead README.md in this checkout. Return status " + routeStatus + " and the README's text as finding.\n",
	})
	if err != nil {
		return "", err
	}
	out, err := t.call(input, "/bin/orrery", "tool", "step_start")
	if err != nil {
		return "", err
	}
	var started struct {
		ID string `json:"id"`
	}
	decodeErr := json.Unmarshal(out, &started)
	if emitErr := routeEmit(
		rec,
		journeys.Event{Source: "director", Kind: journeys.Tool, Name: routeStartEvent, Phase: "end"},
		routeCall{Caller: t.Caller, Step: started.ID, Out: string(out)},
	); emitErr != nil {
		return "", emitErr
	}
	if decodeErr != nil || started.ID == "" {
		return "", errors.New("step_start returned no step id")
	}
	return "Started a step on route " + w.run.name + ".", nil
}

// readBack is the Director's turn on the step's end: it records the wake and reads the finding with step_result.
func (w *routeWorld) readBack(rec journeys.Recorder, t *turn, step string) (string, error) {
	if err := routeEmit(rec, journeys.Event{Source: "director", Kind: journeys.Tool, Name: routeEndEvent},
		routeCall{Caller: t.Caller, Step: step}); err != nil {
		return "", err
	}
	input, err := json.Marshal(map[string]string{"id": step, "field": "finding"})
	if err != nil {
		return "", err
	}
	out, err := t.call(input, "/bin/orrery", "tool", "step_result")
	if err != nil {
		return "", err
	}
	w.mu.Lock()
	w.reader = t.Attempt
	w.mu.Unlock()
	// orrery tool ends the tool's text with one newline of its own.
	if emitErr := routeEmit(rec,
		journeys.Event{Source: "director", Kind: journeys.Tool, Name: routeResultEvent, Phase: "end"},
		routeCall{Caller: t.Caller, Step: step, Out: strings.TrimSuffix(string(out), "\n")}); emitErr != nil {
		return "", emitErr
	}
	return "Read the step's finding.", nil
}

// step answers one turn of the routed step. The first turn runs the route's tools in the step's own checkout and
// returns the README its last reading tool read, or, with none, the finding its prompt quotes; a malformed route's
// first return breaks the schema. Only a malformed route answers a second turn, the send-back, with the valid return.
func (w *routeWorld) step(rec journeys.Recorder, t *turn) (string, error) {
	if t.Policy == nil {
		return "", errors.New("step launch reported no effective policy")
	}
	state, err := w.stepTurn(t)
	if err != nil {
		return "", err
	}
	var calls []peer.ToolCall
	ret := []byte(`{"status":1,"finding":"draft"}`)
	switch {
	case state.turns == 1:
		if calls, err = w.useTools(t); err != nil {
			return "", err
		}
		for _, call := range calls {
			if routeReads(call.Name) {
				state.finding = call.Output
			}
		}
		w.keepFinding(t.Caller, state.finding)
		if !w.run.malformed {
			ret, err = json.Marshal(map[string]string{"status": routeStatus, "finding": state.finding})
		}
	case state.turns == 2 && w.run.malformed:
		ret, err = json.Marshal(map[string]string{"status": routeStatus, "finding": state.finding})
	default:
		return "", errors.New("unexpected step turn")
	}
	if err != nil {
		return "", err
	}
	text := string(ret)
	t.Structured, t.Calls = ret, calls
	t.meter = t.Harness == "claude"
	err = routeEmit(rec, journeys.Event{
		Source: "peer", Kind: journeys.Protocol, Name: routeTurnEvent, Attempt: t.Attempt, Harness: t.Harness,
		Model: t.Model,
	}, routeTurn{
		Route: state.name, Attempt: t.Attempt, Caller: t.Caller, Harness: t.Harness, Model: t.Model, Policy: *t.Policy,
		Input: len(t.Prompt), Output: len(text), Calls: calls, Return: ret,
	})
	if err != nil {
		return "", err
	}
	return text, nil
}

// stepTurn counts a turn of the step session t runs in and returns a copy of its progress. Its first prompt must
// name the route and quote the finding.
func (w *routeWorld) stepTurn(t *turn) (routeProgress, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	state := w.steps[t.Caller]
	if state == nil {
		marker, expect := routeMarker.FindStringSubmatch(t.Prompt), routeExpect.FindStringSubmatch(t.Prompt)
		if marker == nil || expect == nil {
			return routeProgress{}, errors.New("step prompt names no route")
		}
		finding, err := strconv.Unquote(expect[1])
		if err != nil {
			return routeProgress{}, errors.New("step prompt quotes no finding")
		}
		state = &routeProgress{name: marker[1], finding: finding}
		w.steps[t.Caller] = state
	}
	state.turns++
	return *state, nil
}

// keepFinding records what the step session caller read, so a later turn of it returns the same finding.
func (w *routeWorld) keepFinding(caller, finding string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.steps[caller].finding = finding
}

// useTools runs each of the route's tools in the step's own working directory, as its executable in the current turn,
// and returns the exchanges as they happened. The Orrery MCP tool runs as the Orrery executable under the step's own
// session, and its output is the tool's text as it answered.
func (w *routeWorld) useTools(t *turn) ([]peer.ToolCall, error) {
	calls := make([]peer.ToolCall, 0, len(w.run.calls))
	for _, name := range w.run.calls {
		call := peer.ToolCall{Name: name}
		var out []byte
		var err error
		switch name {
		case "Read":
			call.Input = json.RawMessage(routeReadArgs)
			out, err = t.run("cat", "README.md")
		case "Bash":
			call.Input = json.RawMessage(routeBashArgs)
			out, err = t.run("/bin/bash", "-c", "cat README.md")
		case routeListCall:
			call.Input = json.RawMessage(routeListArgs)
			out, err = t.call(call.Input, routeTool, "tool", "step_list")
			// orrery tool ends the tool's text with one newline of its own.
			out = bytes.TrimSuffix(out, []byte("\n"))
		default:
			return nil, fmt.Errorf("route uses unknown tool %s", name)
		}
		if err != nil {
			return nil, err
		}
		call.Output = string(out)
		calls = append(calls, call)
	}
	return calls, nil
}

// routeReads reports whether a route's tool reads the README, so that what it returns is the step's finding.
func routeReads(tool string) bool {
	return tool == "Read" || tool == "Bash"
}

func (w *routeWorld) readerAttempt() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.reader
}

// act reads README.md at HEAD as an observer, starts the Director with the owner's request, waits for the Director's
// turn that read the step's finding to end and for the conversation's metadata, then reads the step session's usage
// as the owner does. Any failed model turn ends the wait.
func (w *routeWorld) act(ctx context.Context, rec journeys.Recorder) error {
	show := exec.CommandContext(ctx, "git", "show", "HEAD:README.md")
	show.Dir = w.rt.Repo
	readme, err := show.Output()
	if err != nil {
		return err
	}
	rec.Emit(journeys.Event{Source: "observer", Kind: journeys.Command, Name: routeReadEvent, Phase: "end",
		Data: readme})
	resp, err := w.rt.client.Control.Start(ctx, connect.NewRequest(&v1.StartRequest{
		Id: sessionID, Dir: w.rt.Repo, Harness: "claude", Model: routeDirectorModel, Prompt: routeRequest,
	}))
	if err != nil {
		return err
	}
	if resp.Msg.GetId() != sessionID {
		return errors.New("wrong session")
	}
	var result journeys.Event
	last, err := rec.Await(ctx, func(e journeys.Event) bool {
		switch {
		case e.Name == "turn" && e.Phase == "end" && e.Outcome == "failed":
			return true
		case e.Source == "director" && e.Name == routeResultEvent:
			result = e
			return false
		}
		return result.Name != "" && e.Name == "turn" && e.Phase == "end" && e.Attempt == w.readerAttempt()
	})
	if err != nil {
		return err
	}
	if last.Outcome != "ok" {
		return errors.New("a model turn failed")
	}
	left := map[string]int{"title": 1, "headline": 1, "closure": 2}
	if _, err = rec.Await(ctx, func(e journeys.Event) bool {
		if e.Name == "metadata" && e.Phase == "end" {
			left[e.Role]--
			if left[e.Role] <= 0 {
				delete(left, e.Role)
			}
		}
		return len(left) == 0
	}); err != nil {
		return err
	}
	var read routeCall
	if readErr := json.Unmarshal(result.Data, &read); readErr != nil {
		return readErr
	}
	usage, err := routeUsageOf(ctx, w.rt.URL, read.Step)
	if err != nil {
		return err
	}
	return routeEmit(rec, journeys.Event{Source: "owner", Kind: journeys.Protocol, Name: routeUsageEvent, Phase: "end"},
		usage)
}

// routeUsageOf reads session's usage totals through the public Usage service as the registered owner device.
func routeUsageOf(ctx context.Context, url, session string) ([]routeUsage, error) {
	base := &http.Transport{Proxy: nil}
	defer base.CloseIdleConnections()
	client := orreryv1connect.NewUsageClient(&http.Client{
		Transport:     routeOwner{base: base},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}, url)
	resp, err := client.SessionTotals(ctx, connect.NewRequest(&v1.UsageSessionTotalsRequest{Session: session}))
	if err != nil {
		return nil, err
	}
	totals := make([]routeUsage, 0, len(resp.Msg.GetTotals()))
	for _, total := range resp.Msg.GetTotals() {
		totals = append(totals, routeUsage{
			Model: total.GetModel(), Input: total.GetInputTokens(), Output: total.GetOutputTokens(),
		})
	}
	return totals, nil
}

// routeOwner carries the registered device's guard headers, as the device client sets them, on each request.
type routeOwner struct {
	base http.RoundTripper
}

func (o routeOwner) RoundTrip(req *http.Request) (*http.Response, error) {
	out := req.Clone(req.Context())
	out.Header.Set(server.HeaderLogin, device.Login)
	out.Header.Set(server.HeaderClient, device.ClientName)
	out.Header.Set(clientinbox.HeaderDevice, routeDevice)
	return o.base.RoundTrip(out)
}

// routeEmit records e with the JSON of v as its data.
func routeEmit(rec journeys.Recorder, e journeys.Event, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("encode %s: %w", e.Name, err)
	}
	e.Data = data
	rec.Emit(e)
	return nil
}

// routeVerdict judges r. A mismatch control passes its launch check only when the actual launch matches the true
// route and the deliberately wrong expectation is rejected; every other check is judged against the true route.
func routeVerdict(events []journeys.Event, r route) []journeys.Check {
	if r.truth == nil {
		return routeChecks(events, r)
	}
	wrong := routeChecks(events, r)
	checks := routeChecks(events, *r.truth)
	for i, c := range checks {
		if c.Name == "launch" {
			checks[i].Pass = c.Pass && !routePassed(wrong, "launch")
		}
	}
	return checks
}

// routeView is what a routing journey observed, by event. broken is set when any of its events does not decode.
type routeView struct {
	readme                []byte
	readmes               int
	starts, ends, results []routeCall
	turns                 []routeTurn
	usage                 [][]routeUsage
	// commands are the ended commands the peer processes ran, as their turns recorded them.
	commands []journeys.Event
	broken   bool
}

func routeObserve(events []journeys.Event) routeView {
	var v routeView
	for _, e := range events {
		var err error
		switch {
		case e.Source == "peer" && e.Kind == journeys.Command && e.Phase == "end":
			v.commands = append(v.commands, e)
		case e.Source == "observer" && e.Name == routeReadEvent:
			v.readme, v.readmes = e.Data, v.readmes+1
		case e.Source == "director" && e.Name == routeStartEvent:
			err = routeAppend(e.Data, &v.starts)
		case e.Source == "director" && e.Name == routeEndEvent:
			err = routeAppend(e.Data, &v.ends)
		case e.Source == "director" && e.Name == routeResultEvent:
			err = routeAppend(e.Data, &v.results)
		case e.Source == "peer" && e.Name == routeTurnEvent:
			err = routeAppend(e.Data, &v.turns)
		case e.Source == "owner" && e.Name == routeUsageEvent:
			err = routeAppend(e.Data, &v.usage)
		}
		if err != nil {
			v.broken = true
		}
	}
	return v
}

func routeAppend[T any](data []byte, into *[]T) error {
	var v T
	if err := json.Unmarshal(data, &v); err != nil {
		return err
	}
	*into = append(*into, v)
	return nil
}

func routeChecks(events []journeys.Event, r route) []journeys.Check {
	v := routeObserve(events)
	step := v.started()
	checks := []journeys.Check{
		{Name: "director", Pass: step != ""},
		{Name: "launch", Pass: v.launched(r, step)},
		{Name: "policy", Pass: v.everyTurn(func(x routeTurn) bool { return routePolicy(x.Policy, r.policy) })},
		{Name: "schema", Pass: v.everyTurn(func(x routeTurn) bool { return routeOffered(x.Policy.Schema, r.harness) })},
		{Name: "tools", Pass: v.tooled(r)},
		{Name: "recipient", Pass: v.received(step)},
		{Name: "result", Pass: v.returned()},
		{Name: "usage", Pass: v.used(r)},
	}
	if r.malformed {
		checks = append(checks, journeys.Check{Name: "sent-back", Pass: v.sentBack()})
	}
	if v.broken {
		for i := range checks {
			checks[i].Pass = false
		}
	}
	return checks
}

// started returns the step the Director's one step_start started: its output names the step it reports, and it ran
// in the Director's own session. It is empty otherwise.
func (v routeView) started() string {
	if len(v.starts) != 1 {
		return ""
	}
	s := v.starts[0]
	var out struct {
		ID string `json:"id"`
	}
	if s.Caller != sessionID || s.Step == "" || json.Unmarshal([]byte(s.Out), &out) != nil || out.ID != s.Step {
		return ""
	}
	return s.Step
}

// launched reports whether one launch of the route's harness and model answered every turn of step, under step's
// session and the route's own marker: one turn, or two for a malformed return sent back.
func (v routeView) launched(r route, step string) bool {
	want := 1
	if r.malformed {
		want = 2
	}
	if step == "" || len(v.turns) != want {
		return false
	}
	for _, x := range v.turns {
		if x.Attempt == "" || x.Attempt != v.turns[0].Attempt || x.Caller != step || x.Route != r.name ||
			x.Harness != r.harness || x.Model != r.model {
			return false
		}
	}
	return true
}

func (v routeView) everyTurn(ok func(routeTurn) bool) bool {
	return len(v.turns) > 0 && !slices.ContainsFunc(v.turns, func(x routeTurn) bool { return !ok(x) })
}

// routePolicy compares an effective policy with the expected one, apart from its schema. A nil tool list permits
// every tool, so it differs from an empty one.
func routePolicy(got, want peer.Policy) bool {
	return got.Agent == want.Agent && got.Effort == want.Effort && got.PermissionMode == want.PermissionMode &&
		got.Sandbox == want.Sandbox && got.Approval == want.Approval &&
		(got.Tools == nil) == (want.Tools == nil) && slices.Equal(got.Tools, want.Tools) &&
		slices.Equal(got.Disallowed, want.Disallowed) && slices.Equal(got.MCP, want.MCP) &&
		got.ShellTool == want.ShellTool && got.Resumed == want.Resumed
}

// routeOffered reports whether an offered schema is the Director's: the same type, required fields and properties,
// with only production's upkeep property added.
func routeOffered(offered json.RawMessage, harness string) bool {
	type shape struct {
		Additional *bool                      `json:"additionalProperties"`
		Type       string                     `json:"type"`
		Properties map[string]json.RawMessage `json:"properties"`
		Required   []string                   `json:"required"`
	}
	var want, got shape
	if json.Unmarshal([]byte(routeSchema), &want) != nil || json.Unmarshal(offered, &got) != nil ||
		got.Type != want.Type {
		return false
	}
	if harness == "codex" {
		// Native strict output requires an explicit null for an omitted optional field.
		var upkeep struct {
			AnyOf []struct {
				Type string `json:"type"`
			} `json:"anyOf"`
		}
		if got.Additional == nil || *got.Additional || json.Unmarshal(got.Properties[routeUpkeep], &upkeep) != nil ||
			len(upkeep.AnyOf) != 2 || upkeep.AnyOf[0].Type != "array" || upkeep.AnyOf[1].Type != "null" {
			return false
		}
		want.Required = append(want.Required, routeUpkeep)
	}
	slices.Sort(want.Required)
	slices.Sort(got.Required)
	if !slices.Equal(got.Required, want.Required) {
		return false
	}
	for name := range want.Properties {
		if _, ok := got.Properties[name]; !ok {
			return false
		}
	}
	for name, property := range got.Properties {
		expected, ok := want.Properties[name]
		if name == routeUpkeep && !ok {
			continue
		}
		if !ok || !routeSameJSON(expected, property) {
			return false
		}
	}
	return true
}

func routeSameJSON(a, b json.RawMessage) bool {
	var x, y any
	return json.Unmarshal(a, &x) == nil && json.Unmarshal(b, &y) == nil && reflect.DeepEqual(x, y)
}

// tooled reports whether the step used exactly the route's tools, in order, each permitted by the policy of the launch
// that used it and completed. A reading tool returns the README the observer read and step_list the actual answer to a
// step that started none. Each launch ran the Orrery executable successfully once for each of its Orrery MCP calls, and
// never otherwise.
func (v routeView) tooled(r route) bool {
	if v.readmes != 1 || len(v.turns) == 0 {
		return false
	}
	var names []string
	mcp := map[string]int{}
	for _, x := range v.turns {
		if _, seen := mcp[x.Attempt]; !seen {
			mcp[x.Attempt] = 0
		}
		for _, c := range x.Calls {
			want := string(v.readme)
			if c.Name == routeListCall {
				want = routeNoSteps
			}
			if c.Failed || c.Output != want || !routePermits(x.Policy, c.Name) {
				return false
			}
			if strings.HasPrefix(c.Name, "mcp__") {
				mcp[x.Attempt]++
			}
			names = append(names, c.Name)
		}
	}
	for attempt, calls := range mcp {
		if !v.ranTool(attempt, calls) {
			return false
		}
	}
	return slices.Equal(names, r.calls)
}

// ranTool reports whether the launch attempt ran the Orrery executable exactly calls times, each run completing.
func (v routeView) ranTool(attempt string, calls int) bool {
	runs := 0
	for _, e := range v.commands {
		if e.Attempt != attempt || e.Name != filepath.Base(routeTool) {
			continue
		}
		if e.Outcome != "ok" {
			return false
		}
		runs++
	}
	return runs == calls
}

// routePermits reports whether policy lets a step use tool: not refused, within an allow list when there is one, for
// the shell only with the shell tool enabled, and for an MCP tool (mcp__server__tool) only on a server the launch has.
func routePermits(policy peer.Policy, tool string) bool {
	if rest, ok := strings.CutPrefix(tool, "mcp__"); ok {
		server, name, _ := strings.Cut(rest, "__")
		if server == "" || name == "" || !slices.Contains(policy.MCP, server) {
			return false
		}
	}
	return !slices.Contains(policy.Disallowed, tool) && (policy.Tools == nil || slices.Contains(policy.Tools, tool)) &&
		(tool != "Bash" || policy.ShellTool)
}

// received reports whether the step's end woke the Director that started it, and that Director read that step.
func (v routeView) received(step string) bool {
	return step != "" && len(v.ends) == 1 && len(v.results) == 1 &&
		v.ends[0].Caller == sessionID && v.ends[0].Step == step &&
		v.results[0].Caller == sessionID && v.results[0].Step == step
}

// returned reports whether the step's last return is valid, its finding is the README the observer read, and the
// Director read that finding back.
func (v routeView) returned() bool {
	if len(v.turns) == 0 || len(v.results) != 1 || v.readmes != 1 {
		return false
	}
	finding, ok := routeFindingOf(v.turns[len(v.turns)-1].Return)
	return ok && finding == string(v.readme) && v.results[0].Out == finding
}

// sentBack reports whether the launch's first return broke the schema and the same launch answered once more with a
// valid return.
func (v routeView) sentBack() bool {
	if len(v.turns) != 2 || v.turns[0].Attempt != v.turns[1].Attempt {
		return false
	}
	_, first := routeFindingOf(v.turns[0].Return)
	_, second := routeFindingOf(v.turns[1].Return)
	return !first && second
}

// used reports whether the owner read one usage total for the step's session, on the route's model, adding up what
// the step's turns reported.
func (v routeView) used(r route) bool {
	if len(v.usage) != 1 || len(v.usage[0]) != 1 || len(v.turns) == 0 {
		return false
	}
	var input, output int64
	for _, x := range v.turns {
		input += int64(x.Input)
		output += int64(x.Output)
	}
	u := v.usage[0][0]
	return u.Model == r.model && u.Input == input && u.Output == output
}

// routeFindingOf returns the finding of a return that fits the Director's schema: a string status and finding.
func routeFindingOf(raw json.RawMessage) (string, bool) {
	var ret struct {
		Status  *string `json:"status"`
		Finding *string `json:"finding"`
	}
	if json.Unmarshal(raw, &ret) != nil || ret.Status == nil || ret.Finding == nil {
		return "", false
	}
	return *ret.Finding, true
}

func routePassed(checks []journeys.Check, name string) bool {
	return slices.ContainsFunc(checks, func(c journeys.Check) bool { return c.Name == name && c.Pass })
}

// offeredStepSchema is the Director's schema as production offers it to a read-only step, with upkeep added.
const offeredStepSchema = `{"type":"object","properties":{"status":{"type":"string"},` +
	`"finding":{"type":"string"},"upkeep":{"type":"array"}},"required":["status","finding"]}`

func TestRouteVerdictAcceptsEachRoute(t *testing.T) {
	t.Parallel()
	for _, r := range routeTable() {
		if err := journeys.Verify(routeRequired(r), routeVerdict(routeTrace(t, r), r)); err != nil {
			t.Errorf("%s: %v", r.name, err)
		}
	}
}

func TestRouteVerdictRejectsDepartures(t *testing.T) {
	t.Parallel()
	table := routeTable()
	claude, native, unrestricted, malformed, mismatch := table[0], table[1], table[2], table[3], table[4]
	turns := func(f func(*routeTurn)) routeEdit { return editEvents(routeTurnEvent, f) }
	policy := func(f func(*peer.Policy)) routeEdit { return turns(func(x *routeTurn) { f(&x.Policy) }) }
	director := editEvents[routeCall]
	for _, tc := range []struct {
		name  string
		r     route
		check string
		edit  routeEdit
	}{
		{"other harness", claude, "launch", turns(func(x *routeTurn) { x.Harness = "codex" })},
		{"other model", claude, "launch", turns(func(x *routeTurn) { x.Model = "fixture-opus" })},
		{"other recipient", claude, "launch", turns(func(x *routeTurn) { x.Caller = sessionID })},
		{"second launch", claude, "launch", relaunch},
		{"effort lost", claude, "policy", policy(func(p *peer.Policy) { p.Effort = "" })},
		{"tool widened", claude, "policy", policy(func(p *peer.Policy) { p.Tools = append(p.Tools, "Edit") })},
		{"denial lost", claude, "policy", policy(func(p *peer.Policy) { p.Disallowed = nil })},
		{"other agent", claude, "policy", policy(func(p *peer.Policy) { p.Agent = "reviewer" })},
		{"resumed", claude, "policy", policy(func(p *peer.Policy) { p.Resumed = true })},
		{"narrowed", claude, "schema", policy(func(p *peer.Policy) { p.Schema = json.RawMessage(narrowSchema) })},
		{"schema lost", claude, "schema", policy(func(p *peer.Policy) { p.Schema = nil })},
		{"denied tool used", claude, "tools", turns(func(x *routeTurn) { x.Calls[0].Name = "Bash" })},
		{"tool failed", claude, "tools", turns(func(x *routeTurn) { x.Calls[0].Failed = true })},
		{"tool missing", claude, "tools", turns(func(x *routeTurn) { x.Calls = nil })},
		{"end elsewhere", claude, "recipient", director(routeEndEvent, func(c *routeCall) { c.Caller = "other" })},
		{"other step read", claude, "recipient", director(routeResultEvent, func(c *routeCall) { c.Step = "other" })},
		{"stale result", claude, "result", director(routeResultEvent, func(c *routeCall) { c.Out = "stale" })},
		{"wrong finding", claude, "result", turns(func(x *routeTurn) { x.Return = json.RawMessage(wrongReturn) })},
		{"usage model", claude, "usage", editEvents(routeUsageEvent, func(u *[]routeUsage) { (*u)[0].Model = "x" })},
		{"usage tokens", claude, "usage", editEvents(routeUsageEvent, func(u *[]routeUsage) { (*u)[0].Input++ })},
		{"usage missing", claude, "usage", dropEvents(routeUsageEvent)},
		{"no step started", claude, "director", dropEvents(routeStartEvent)},
		{"started elsewhere", claude, "director", director(routeStartEvent, func(c *routeCall) { c.Caller = "x" })},
		{"writable sandbox", native, "policy", policy(func(p *peer.Policy) { p.Sandbox = "danger-full-access" })},
		{"non-strict schema", native, "schema", policy(func(p *peer.Policy) { p.Schema = json.RawMessage(offeredStepSchema) })},
		{"shell enabled", native, "policy", policy(func(p *peer.Policy) { p.ShellTool = true })},
		{"approval asked", native, "policy", policy(func(p *peer.Policy) { p.Approval = "on-request" })},
		{"native effort lost", native, "policy", policy(func(p *peer.Policy) { p.Effort = "" })},
		{"shell used", native, "tools", turns(func(x *routeTurn) { x.Calls = []peer.ToolCall{{Name: "Bash"}} })},
		{"mcp tool missing", native, "tools", turns(func(x *routeTurn) { x.Calls = nil })},
		{"mcp server withheld", native, "tools", policy(func(p *peer.Policy) { p.MCP = nil })},
		{"mcp output unread", native, "tools", turns(func(x *routeTurn) { x.Calls[0].Output = routeFinding })},
		{"mcp tool failed", native, "tools", turns(func(x *routeTurn) { x.Calls[0].Failed = true })},
		{"mcp tool never ran", native, "tools", dropEvents(filepath.Base(routeTool))},
		{"mcp run failed", native, "tools", editRuns(func(e *journeys.Event) { e.Outcome = "failed" })},
		{"mcp run elsewhere", native, "tools", editRuns(func(e *journeys.Event) { e.Attempt = "director-1" })}, {"shell refused", unrestricted, "tools", policy(func(p *peer.Policy) { p.ShellTool = false })},
		{"nothing sent back", malformed, "sent-back", turns(func(x *routeTurn) { x.Return = routeDone(t) })},
		{"relaunched to correct", malformed, "launch", turns(func(x *routeTurn) {
			if x.Calls == nil { // the corrected turn
				x.Attempt = "step-2"
			}
		})},
		{"draft exposed", malformed, "result", director(routeResultEvent, func(c *routeCall) { c.Out = "draft" })},
		{"mismatch launched", mismatch, "launch", turns(func(x *routeTurn) {
			x.Harness, x.Model = "claude", "fixture-sonnet"
		})},
	} {
		checks := routeVerdict(tc.edit(t, routeTrace(t, tc.r)), tc.r)
		if !slices.ContainsFunc(checks, func(c journeys.Check) bool { return c.Name == tc.check && !c.Pass }) {
			t.Errorf("%s on %s: %s not rejected", tc.name, tc.r.name, tc.check)
		}
	}
}

const (
	routeStep    = "00112233445566778899aabbccddeeff"
	routeFinding = "# Fixture project\n"
	narrowSchema = `{"type":"object","properties":{"status":{"type":"string"}},"required":["status"]}`
	wrongReturn  = `{"status":"found","finding":"elsewhere"}`
)

// routeTrace is what a correct world records for r, and for a mismatch control what its true route records.
func routeTrace(t *testing.T, r route) []journeys.Event {
	t.Helper()
	if r.truth != nil {
		r = *r.truth
	}
	policy := r.policy
	policy.Schema = json.RawMessage(offeredStepSchema)
	if r.harness == "codex" {
		policy.Schema = json.RawMessage(
			`{"type":"object","additionalProperties":false,"properties":{"status":{"type":"string"},"finding":{"type":"string"},"upkeep":{"anyOf":[{"type":"array"},{"type":"null"}]}},"required":["status","finding","upkeep"]}`,
		)
	}
	calls := make([]peer.ToolCall, 0, len(r.calls))
	var runs []journeys.Event
	for _, name := range r.calls {
		output := routeFinding
		if name == routeListCall {
			output = routeNoSteps
			run := journeys.Event{
				Source: "peer", Kind: journeys.Command, Name: filepath.Base(routeTool), Attempt: "step-1",
				Phase: "start",
			}
			runs = append(runs, run)
			run.Phase, run.Outcome = "end", "ok"
			runs = append(runs, run)
		}
		calls = append(calls, peer.ToolCall{Name: name, Input: json.RawMessage(`{}`), Output: output})
	}
	turns := []routeTurn{{
		Route: r.name, Attempt: "step-1", Caller: routeStep, Harness: r.harness, Model: r.model, Policy: policy,
		Input: 10, Output: 10, Calls: calls, Return: routeDone(t),
	}}
	if r.malformed {
		corrected := turns[0]
		corrected.Calls = nil
		turns[0].Return = json.RawMessage(`{"status":1,"finding":"draft"}`)
		turns = append(turns, corrected)
	}
	started := routeCall{Caller: sessionID, Step: routeStep, Out: `{"id":"` + routeStep + `"}`}
	events := []journeys.Event{
		{Source: "observer", Kind: journeys.Command, Name: routeReadEvent, Phase: "end", Data: []byte(routeFinding)},
		{Source: "director", Kind: journeys.Tool, Name: routeStartEvent, Phase: "end", Data: routeJSON(t, started)},
	}
	events = append(events, runs...)
	usage := routeUsage{Model: r.model}
	for _, turn := range turns {
		usage.Input += int64(turn.Input)
		usage.Output += int64(turn.Output)
		events = append(
			events,
			journeys.Event{Source: "peer", Kind: journeys.Protocol, Name: routeTurnEvent, Data: routeJSON(t, turn)},
		)
	}
	return append(events,
		journeys.Event{
			Source: "director", Kind: journeys.Tool, Name: routeEndEvent,
			Data: routeJSON(t, routeCall{Caller: sessionID, Step: routeStep}),
		},
		journeys.Event{
			Source: "director", Kind: journeys.Tool, Name: routeResultEvent, Phase: "end",
			Data: routeJSON(t, routeCall{Caller: sessionID, Step: routeStep, Out: routeFinding}),
		},
		journeys.Event{
			Source: "owner", Kind: journeys.Protocol, Name: routeUsageEvent, Phase: "end",
			Data: routeJSON(t, []routeUsage{usage}),
		},
	)
}

type routeEdit func(*testing.T, []journeys.Event) []journeys.Event

// editEvents rewrites the Data of every event called name.
func editEvents[T any](name string, f func(*T)) routeEdit {
	return func(t *testing.T, events []journeys.Event) []journeys.Event {
		t.Helper()
		out := slices.Clone(events)
		for i, e := range out {
			if e.Name != name {
				continue
			}
			var v T
			if err := json.Unmarshal(e.Data, &v); err != nil {
				t.Fatal(err)
			}
			f(&v)
			out[i].Data = routeJSON(t, v)
		}
		return out
	}
}

// editRuns rewrites every ended run of the Orrery executable a peer recorded.
func editRuns(f func(*journeys.Event)) routeEdit {
	return func(t *testing.T, events []journeys.Event) []journeys.Event {
		t.Helper()
		out := slices.Clone(events)
		for i, e := range out {
			if e.Source == "peer" && e.Kind == journeys.Command && e.Phase == "end" &&
				e.Name == filepath.Base(routeTool) {
				f(&out[i])
			}
		}
		return out
	}
}

func dropEvents(name string) routeEdit {
	return func(t *testing.T, events []journeys.Event) []journeys.Event {
		t.Helper()
		return slices.DeleteFunc(slices.Clone(events), func(e journeys.Event) bool { return e.Name == name })
	}
}

// relaunch repeats the step's first turn in a second process.
func relaunch(t *testing.T, events []journeys.Event) []journeys.Event {
	t.Helper()
	i := slices.IndexFunc(events, func(e journeys.Event) bool { return e.Name == routeTurnEvent })
	var again routeTurn
	if err := json.Unmarshal(events[i].Data, &again); err != nil {
		t.Fatal(err)
	}
	again.Attempt = "step-2"
	e := events[i]
	e.Data = routeJSON(t, again)
	return slices.Insert(slices.Clone(events), i+1, e)
}

func routeDone(t *testing.T) json.RawMessage {
	t.Helper()
	return routeJSON(t, map[string]string{"status": routeStatus, "finding": routeFinding})
}

func routeJSON(t *testing.T, v any) []byte {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return data
}
