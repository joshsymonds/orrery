package suite

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/gates"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/director"
	"github.com/joshsymonds/orrery/internal/journeys/peer"
	"github.com/joshsymonds/orrery/internal/journeys/project"
	"github.com/joshsymonds/orrery/internal/reviewers"
)

const (
	legacyProjectFile = ".orrery/project.toml"
	legacyStep        = "1123456789abcdef0123456789abcdef"
	legacyBase        = "1111111111111111111111111111111111111111"
	legacyRevision    = "2222222222222222222222222222222222222222"
	legacyDiffText    = "diff --git a/greeting.go b/greeting.go\n-\treturn \"before\"\n+\treturn \"hello\"\n"
	legacyEvidence    = "git diff " + legacyBase + " " + legacyRevision + " changes greeting.go alone."
	legacyRefusal     = "start step: codex: cannot enforce a tools allow list; omit it and select the appropriate " +
		"step permissions"
)

// The project override is the historical integration reviewer exactly, and a changed tool list is not; the rest of the
// private project is left as it is.
func TestLegacyOverrideIsHistoricalIntegration(t *testing.T) {
	t.Parallel()
	base := project.Files()
	for _, v := range legacyVariants() {
		c := newLegacyCase(v)
		for path, data := range base {
			if path != legacyProjectFile && c.Files[path] != data {
				t.Errorf("%s: %s changed", v.name, path)
			}
		}
		config := c.Files[legacyProjectFile]
		if !strings.HasPrefix(config, base[legacyProjectFile]) || config == base[legacyProjectFile] {
			t.Errorf("%s: project file does not extend the project's own", v.name)
		}
		entries, err := reviewers.ParseProject(legacyProjectFile, []byte(config))
		if err != nil {
			t.Fatalf("%s: %v", v.name, err)
		}
		merged, err := reviewers.Merge(reviewers.Defaults(), entries)
		if err != nil {
			t.Fatalf("%s: %v", v.name, err)
		}
		i := slices.IndexFunc(merged, func(r reviewers.Reviewer) bool { return r.Name == "integration" })
		if i < 0 {
			t.Fatalf("%s: no integration reviewer", v.name)
		}
		rev := merged[i]
		agents, err := rev.Agents()
		if err != nil {
			t.Fatalf("%s: %v", v.name, err)
		}
		if !rev.GateOutput || rev.AgentName() != legacyAgent || rev.Model != legacyModel || rev.Effort != "medium" {
			t.Errorf("%s: reviewer %s on %s at %q", v.name, rev.AgentName(), rev.Model, rev.Effort)
		}
		if got := reviewers.IsLegacyIntegration(rev.AgentName(), agents); got != (v.tools == nil) {
			t.Errorf("%s: historical = %t", v.name, got)
		}
		if v.tools != nil && !slices.Equal(rev.Tools, v.tools) {
			t.Errorf("%s: tools %v, want %v", v.name, rev.Tools, v.tools)
		}
	}
}

// legacyRoute keeps the delivery's world and actors and gives each variant its own routing case and verdict.
func TestLegacyRouteRegistersRoutingCases(t *testing.T) {
	t.Parallel()
	var carried []legacyCase
	var setups int
	cases := legacyRoute(func(c legacyCase) journeys.Scenario {
		carried = append(carried, c)
		return journeys.Scenario{
			Name:     "delivery",
			Smoke:    true,
			Groups:   []string{"delivery"},
			Required: []string{"released"},
			Setup:    func(context.Context, journeys.Recorder) error { setups++; return nil },
			Actor:    func(context.Context, journeys.Recorder) error { return nil },
			Verdict:  func([]journeys.Event) []journeys.Check { return []journeys.Check{{Name: "released", Pass: true}} },
			Cleanup:  func(context.Context) error { return nil },
		}
	})
	variants := legacyVariants()
	if len(cases) != len(variants) || len(carried) != len(variants) {
		t.Fatalf("%d cases from %d carried variants, want %d", len(cases), len(carried), len(variants))
	}
	for i, sc := range cases {
		v := variants[i]
		required := legacyRequired(v)
		if sc.Name != "routing-legacy-"+v.name || sc.Sad != (v.tools != nil) || sc.Smoke ||
			!slices.Equal(sc.Groups, []string{"routing"}) || carried[i].variant.name != v.name {
			t.Errorf("%s registered as %q sad=%t smoke=%t groups=%v", v.name, sc.Name, sc.Sad, sc.Smoke, sc.Groups)
		}
		if len(required) == 0 || !slices.Equal(sc.Required, required) {
			t.Errorf("%s: required %v, want %v", v.name, sc.Required, required)
		}
		if sc.Setup == nil || sc.Actor == nil || sc.Cleanup == nil || sc.Verdict == nil {
			t.Fatalf("%s: incomplete case", v.name)
		}
		if err := sc.Setup(t.Context(), nil); err != nil || setups != i+1 {
			t.Errorf("%s: setup is not the delivery's", v.name)
		}
		if err := journeys.Verify(sc.Required, sc.Verdict(legacyTrace(t, v))); err != nil {
			t.Errorf("%s: %v", v.name, err)
		}
	}
}

func TestLegacyVerdictAcceptsEachVariant(t *testing.T) {
	t.Parallel()
	for _, v := range legacyVariants() {
		if err := journeys.Verify(legacyRequired(v), legacyVerdict(legacyTrace(t, v), v)); err != nil {
			t.Errorf("%s: %v", v.name, err)
		}
	}
}

func TestLegacyVerdictRejectsDepartures(t *testing.T) {
	t.Parallel()
	const otherStep = "2123456789abcdef0123456789abcdef"
	variants := legacyVariants()
	historical, restricted := variants[0], variants[1]
	turns := func(f func(*legacyTurn)) routeEdit { return editEvents(legacyTurnEvent, f) }
	policy := func(f func(*peer.Policy)) routeEdit { return turns(func(x *legacyTurn) { f(&x.Policy) }) }
	startup := func(f func(*legacyStartup)) routeEdit { return turns(func(x *legacyTurn) { f(&x.Startup) }) }
	command := func(f func(*legacyCommand)) routeEdit { return turns(func(x *legacyTurn) { f(&x.Command) }) }
	read := func(f func(*legacyRead)) routeEdit { return editEvents(legacyReadEvent, f) }
	repeatRefusal := func(step string) routeEdit {
		return func(t *testing.T, events []journeys.Event) []journeys.Event {
			t.Helper()
			i := slices.IndexFunc(events, func(e journeys.Event) bool { return e.Name == legacyReadEvent })
			if i < 0 {
				t.Fatal("missing original refusal")
			}
			again := read(func(r *legacyRead) { r.Step = step })(t, events[i:i+1])
			return slices.Insert(events, i+1, again...)
		}
	}
	ret := func(raw string) routeEdit { return turns(func(x *legacyTurn) { x.Return = json.RawMessage(raw) }) }
	release := func(from, to string) routeEdit {
		return policyEdit(func(e journeys.Event) bool { return e.Kind == journeys.Prompt && e.Role == "verifier" },
			func(e *journeys.Event) { e.Data = []byte(strings.Replace(string(e.Data), from, to, 1)) })
	}
	// The fault native routing shipped with: the stored Claude tools reached Codex, which refused to launch.
	oldFault := legacyChain(dropEvents(legacyTurnEvent), dropEvents("model"), dropEvents(legacyDiffEvent),
		read(func(r *legacyRead) { r.End, r.Reason, r.Results = "failed", legacyRefusal, "" }))
	for _, tc := range []struct {
		name  string
		v     legacyVariant
		check string
		edit  routeEdit
	}{
		{"old fault", historical, "launch", oldFault},
		{"claude launch", historical, "launch", turns(func(x *legacyTurn) { x.Harness = "claude" })},
		{"unrouted model", historical, "launch", turns(func(x *legacyTurn) { x.Model = legacyModel })},
		{"other caller", historical, "launch", turns(func(x *legacyTurn) { x.Caller = sessionID })},
		{"second launch", historical, "launch", legacyRelaunch},
		{"writable sandbox", historical, "policy", policy(func(p *peer.Policy) { p.Sandbox = "dangerFullAccess" })},
		{"approval asked", historical, "policy", policy(func(p *peer.Policy) { p.Approval = "on-request" })},
		{"shell denied", historical, "policy", policy(func(p *peer.Policy) { p.ShellTool = false })},
		{"effort lost", historical, "policy", policy(func(p *peer.Policy) { p.Effort = "" })},
		{"allow list kept", historical, "policy", policy(func(p *peer.Policy) {
			p.Tools = []string{"Read", "Bash", "StructuredOutput"}
		})},
		{"resumed", historical, "policy", policy(func(p *peer.Policy) { p.Resumed = true })},
		{"started writable", historical, "startup", startup(func(s *legacyStartup) { s.Sandbox = "danger-full-access" })},
		{"started asking", historical, "startup", startup(func(s *legacyStartup) { s.Approval = "on-request" })},
		{"started without effort", historical, "startup", startup(func(s *legacyStartup) { s.Effort = "" })},
		{"started without shell", historical, "startup", startup(func(s *legacyStartup) { s.ShellOff = true })},
		{"started without orrery", historical, "startup", startup(func(s *legacyStartup) { s.MCP = false })},
		{"schema lost", historical, "schema", policy(func(p *peer.Policy) { p.Schema = nil })},
		{"other schema", historical, "schema", policy(func(p *peer.Policy) { p.Schema = json.RawMessage(routeSchema) })},
		{"no command", historical, "command", command(func(c *legacyCommand) { *c = legacyCommand{} })},
		{"command failed", historical, "command", command(func(c *legacyCommand) { c.Failed = true })},
		{"other command", historical, "command", command(func(c *legacyCommand) {
			c.Argv = []string{"cat", "greeting.go"}
		})},
		{"other range", historical, "command", command(func(c *legacyCommand) {
			c.Argv = []string{"git", "diff", legacyBase, legacyBase}
		})},
		{"stale diff", historical, "diff", command(func(c *legacyCommand) { c.Output = "stale" })},
		{"empty diff", historical, "diff", legacyChain(command(func(c *legacyCommand) { c.Output = "" }),
			editEvents(legacyDiffEvent, func(d *legacyDiff) { d.Output = "" }))},
		{"unobserved", historical, "diff", dropEvents(legacyDiffEvent)},
		{"malformed return", historical, "result", ret(`{"status":"done"}`)},
		{"blocked", historical, "result", ret(legacyReturn(t, "blocked", "holds", legacyEvidence))},
		{"no result", historical, "result", ret(`{"status":"done","findings":[],"observations":[],` +
			`"missing_evidence":[],"test_runner_requests":[],"results":[]}`)},
		{"evidence unread", historical, "result", ret(legacyReturn(t, "done", "holds", "Looks fine."))},
		{"not recorded", historical, "accepted", read(func(r *legacyRead) { r.Results = "" })},
		{"other result recorded", historical, "accepted", read(func(r *legacyRead) {
			r.Results = `[{"result":"fails","evidence":"other"}]`
		})},
		{"other step read", historical, "accepted", read(func(r *legacyRead) { r.Step = "other" })},
		{"other agent", historical, "accepted", read(func(r *legacyRead) { r.Agent = "orrery-reviewer-floor" })},
		{"no read back", historical, "accepted", dropEvents(legacyReadEvent)},
		{"specialist omitted from release", historical, "accepted", dropEvents("turn")},
		{"wrong specialist step", historical, "accepted", release(legacyStep, "other")},
		{"stale specialist verdict", historical, "accepted", release(`"revision":"`+legacyRevision, `"revision":"`+legacyBase)},
		{"failed specialist verdict", historical, "accepted", release(`"verdict":"holds"`, `"verdict":"fails"`)},
		{"no settled conversation", restricted, "refused", dropEvents("conversation-item")},
		{"duplicate pause notice", restricted, "refused", func(t *testing.T, events []journeys.Event) []journeys.Event {
			t.Helper()
			return slices.Concat(events, wakeConversation(t, "prompt", "the owner paused the epic."))
		}},
		{"pause not acknowledged", restricted, "refused", dropEvents("restricted-on-hold")},
		{"publication not checked", restricted, "refused", dropEvents("publication-blocked")},
		{"launched anyway", restricted, "no-launch", func(t *testing.T, events []journeys.Event) []journeys.Event {
			t.Helper()
			return slices.Concat(legacyTrace(t, historical), events)
		}},
		{"review returned", restricted, "refused", read(func(r *legacyRead) { r.End, r.Reason = "returned", "" })},
		{"silent failure", restricted, "refused", read(func(r *legacyRead) { r.Reason = "start step failed" })},
		{"other step refused", restricted, "refused", read(func(r *legacyRead) { r.Role = "implementer" })},
		{"no refusal read", restricted, "refused", dropEvents(legacyReadEvent)},
		{"missing owner hold", restricted, "refused", dropEvents("hold-restricted-review")},
		{"no handoff", restricted, "refused", dropEvents("review-restriction")},
		{"wrong parked step", restricted, "refused", read(func(r *legacyRead) { r.Step = otherStep })},
		{"duplicate refusal", restricted, "refused", repeatRefusal(legacyStep)},
		{"retried start", restricted, "refused", repeatRefusal(otherStep)},
	} {
		checks := legacyVerdict(tc.edit(t, legacyTrace(t, tc.v)), tc.v)
		if !slices.ContainsFunc(checks, func(c journeys.Check) bool { return c.Name == tc.check && !c.Pass }) {
			t.Errorf("%s on %s: %s not rejected", tc.name, tc.v.name, tc.check)
		}
	}
}

// legacyTrace is what a correct world records for v.
func legacyTrace(t *testing.T, v legacyVariant) []journeys.Event {
	t.Helper()
	read := legacyRead{Step: legacyStep, Agent: legacyAgent, Role: "epic-reviewer"}
	if v.tools != nil {
		read.End, read.Reason = "failed", legacyRefusal
		events := []journeys.Event{
			{
				Source: "planner",
				Kind:   journeys.Recovery,
				Name:   "review-restriction",
				Phase:  "end",
				Data:   []byte(legacyStep),
			},
			{Source: "owner", Kind: journeys.Intervention, Name: "hold-restricted-review", Phase: "end"},
			{Source: "director", Kind: journeys.Tool, Name: legacyReadEvent, Phase: "end", Data: routeJSON(t, read)},
			{Source: "director", Kind: journeys.Protocol, Name: "restricted-on-hold", Phase: "end"},
			{Source: "observer", Kind: journeys.Proof, Name: "publication-blocked", Outcome: "ok"},
		}
		return slices.Concat(events, wakeConversation(
			t,
			"prompt",
			director.Prompt,
			"reply",
			"Review the proposed agreement and plan.",
			"prompt",
			`<orrery-event kind="action" id="epic:`+director.ChangeID+`:A1">the owner paused the epic.</orrery-event>`,
			"reply",
			"The review is paused with the tool restriction intact.",
		))
	}
	read.End, read.Results = "returned", `[{"result":"holds","evidence":`+string(routeJSON(t, legacyEvidence))+`}]`
	turn := legacyTurn{
		Attempt: "review-1", Caller: legacyStep, Harness: "codex", Model: legacyNative,
		Startup: legacyStartup{Sandbox: "read-only", Approval: "never", Effort: "medium", MCP: true},
		Policy: peer.Policy{
			Effort: "medium", Sandbox: "readOnly", Approval: "never", MCP: []string{"orrery"}, ShellTool: true,
			Schema: legacyOfferedSchema(t),
		},
		Command: legacyCommand{Argv: []string{"git", "diff", legacyBase, legacyRevision}, Output: legacyDiffText},
		Return:  json.RawMessage(legacyReturn(t, "done", "holds", legacyEvidence)),
	}
	brief := strings.Replace(
		ordinaryTestBrief,
		`"candidate":"tip"`,
		`"candidate":"`+legacyRevision+`","epicReviews":[{"name":"integration","step":"`+legacyStep+`","revision":"`+legacyRevision+`","verdict":"holds"}]`,
		1,
	)
	prompt := strings.ReplaceAll(
		ordinaryTestPrompt(t, brief, "accepted-claim", "greeting-test"),
		`"tip"`,
		`"`+legacyRevision+`"`,
	)
	return []journeys.Event{
		{Source: "peer", Kind: journeys.Process, Name: "model", Phase: "start", Attempt: turn.Attempt,
			Role: legacyAgent, Harness: turn.Harness, Model: turn.Model},
		{Source: "peer", Kind: journeys.Protocol, Name: legacyTurnEvent, Attempt: turn.Attempt, Harness: turn.Harness,
			Model: turn.Model, Data: routeJSON(t, turn)},
		{Source: "peer", Kind: journeys.Prompt, Name: "turn", Phase: "start", Role: "verifier", Data: []byte(prompt)},
		{Source: "director", Kind: journeys.Tool, Name: legacyReadEvent, Phase: "end", Data: routeJSON(t, read)},
		{Source: "observer", Kind: journeys.Command, Name: legacyDiffEvent, Phase: "end", Data: routeJSON(t,
			legacyDiff{Base: legacyBase, Revision: legacyRevision, Output: legacyDiffText})},
	}
}

// legacyOfferedSchema is the gate verdict schema as production offers it to a read-only Codex step: strict, with the
// upkeep property added and required.
func legacyOfferedSchema(t *testing.T) json.RawMessage {
	t.Helper()
	var schema map[string]any
	if err := json.Unmarshal([]byte(gates.VerdictSchema), &schema); err != nil {
		t.Fatal(err)
	}
	properties, ok := schema["properties"].(map[string]any)
	required, listed := schema["required"].([]any)
	if !ok || !listed {
		t.Fatal("verdict schema has no properties or required list")
	}
	properties[routeUpkeep] = map[string]any{"anyOf": []any{map[string]any{"type": "array"},
		map[string]any{"type": "null"}}}
	schema["required"] = append(required, routeUpkeep)
	return routeJSON(t, schema)
}

func legacyReturn(t *testing.T, status, result, evidence string) string {
	t.Helper()
	return string(routeJSON(t, map[string]any{
		"status": status, "findings": []any{}, "observations": []any{}, "missing_evidence": []any{},
		"test_runner_requests": []any{}, "results": []any{map[string]string{"result": result, "evidence": evidence}},
	}))
}

func legacyChain(edits ...routeEdit) routeEdit {
	return func(t *testing.T, events []journeys.Event) []journeys.Event {
		t.Helper()
		for _, edit := range edits {
			events = edit(t, events)
		}
		return events
	}
}

// legacyRelaunch answers the reviewer's turn a second time from another process.
func legacyRelaunch(t *testing.T, events []journeys.Event) []journeys.Event {
	t.Helper()
	out := slices.Clone(events)
	for _, e := range events {
		if e.Name != "model" && e.Name != legacyTurnEvent {
			continue
		}
		e.Attempt = "review-2"
		if e.Name == legacyTurnEvent {
			var again legacyTurn
			if err := json.Unmarshal(e.Data, &again); err != nil {
				t.Fatal(err)
			}
			again.Attempt = e.Attempt
			e.Data = routeJSON(t, again)
		}
		out = append(out, e)
	}
	return out
}
