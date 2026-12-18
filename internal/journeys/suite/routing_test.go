package suite

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/peer"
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
	// calls are the tools the scripted step uses, in order.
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

var errRouteUnbuilt = errors.New("routing journey not built")

// routeTable is every route: a restricted Claude role, a Claude-harness role the routing policy sends to native
// Codex, an unrestricted default role, a malformed first return and a deliberately mismatched expectation.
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
		policy: peer.Policy{Effort: "medium", Sandbox: "read-only", Approval: "never", MCP: orrery},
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
		cases = append(cases, journeys.Scenario{
			Name: "routing-" + r.name, Sad: r.malformed || r.truth != nil, Groups: []string{"routing"},
			Required: routeRequired(r),
			Setup:    func(context.Context, journeys.Recorder) error { return errRouteUnbuilt },
			Actor:    func(context.Context, journeys.Recorder) error { return errRouteUnbuilt },
			Verdict:  func(events []journeys.Event) []journeys.Check { return routeVerdict(events, r) },
			Cleanup:  func(context.Context) error { return nil },
		})
	}
	return cases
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

// routeChecks is a stub: every check fails until the verdict is written.
func routeChecks(_ []journeys.Event, r route) []journeys.Check {
	required := routeRequired(r)
	checks := make([]journeys.Check, 0, len(required))
	for _, name := range required {
		checks = append(checks, journeys.Check{Name: name})
	}
	return checks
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
	director := func(name string, f func(*routeCall)) routeEdit { return editEvents(name, f) }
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
		{"shell enabled", native, "policy", policy(func(p *peer.Policy) { p.ShellTool = true })},
		{"approval asked", native, "policy", policy(func(p *peer.Policy) { p.Approval = "on-request" })},
		{"native effort lost", native, "policy", policy(func(p *peer.Policy) { p.Effort = "" })},
		{"shell used", native, "tools", turns(func(x *routeTurn) { x.Calls = []peer.ToolCall{{Name: "Bash"}} })},
		{"shell refused", unrestricted, "tools", policy(func(p *peer.Policy) { p.ShellTool = false })},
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
	wrongReturn  = `{"status":"done","finding":"elsewhere"}`
)

// routeTrace is what a correct world records for r, and for a mismatch control what its true route records.
func routeTrace(t *testing.T, r route) []journeys.Event {
	t.Helper()
	if r.truth != nil {
		r = *r.truth
	}
	policy := r.policy
	policy.Schema = json.RawMessage(offeredStepSchema)
	calls := make([]peer.ToolCall, 0, len(r.calls))
	for _, name := range r.calls {
		calls = append(calls, peer.ToolCall{Name: name, Input: json.RawMessage(`{}`), Output: routeFinding})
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
	return routeJSON(t, map[string]string{"status": "done", "finding": routeFinding})
}

func routeJSON(t *testing.T, v any) []byte {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return data
}
