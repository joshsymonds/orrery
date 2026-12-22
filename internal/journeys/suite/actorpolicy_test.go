package suite

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/build"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/observe"
	"github.com/joshsymonds/orrery/internal/journeys/peer"
)

// R6 in the delivery: the writer (implementer) and the read-only proof verifier the successful delivery actually runs.
// observeParticipant records, after each of their scripted turns, what the launch gave the executable and what it
// returned. policyChecks compares that with production resolution of the world's isolated role file (deliveryRoles),
// with the participant's own command effects and with the Director's wakes. Gateway token usage is the routing
// group's proof and is not repeated here.

// participantEvent names the Protocol event observeParticipant records, phase end, from source peer.
const participantEvent = "participant"

// participantFact is one participant turn as its executable received and answered it, without prompt or reply text.
type participantFact struct {
	Role, Caller, Attempt, Harness, Model string
	// Policy is the launch's effective policy, nil when the launch reported none.
	Policy *peer.Policy
	// Keys are the structured return's top-level keys, sorted, and Status its status field.
	Keys   []string
	Status string
	// Echoed is set when the reply text the turn answered with is its structured return.
	Echoed bool
}

// observeParticipant records t, a finished implementer, verifier or release integrator turn that answered reply. It
// keeps the return's keys and status, never its values, and fails when the turn has no recorder or no structured object
// to return.
func observeParticipant(t *turn, reply string) error {
	if t.rec == nil {
		return errors.New("participant turn has no recorder")
	}
	var ret map[string]json.RawMessage
	if err := json.Unmarshal(t.Structured, &ret); err != nil {
		return fmt.Errorf("participant return: %w", err)
	}
	fact := participantFact{
		Role: t.role, Caller: t.Caller, Attempt: t.Attempt, Harness: t.Harness, Model: t.Model, Policy: t.Policy,
		Keys: slices.Sorted(maps.Keys(ret)), Echoed: reply == string(t.Structured),
	}
	if status, ok := ret["status"]; ok {
		if err := json.Unmarshal(status, &fact.Status); err != nil {
			return fmt.Errorf("participant status: %w", err)
		}
	}
	return routeEmit(t.rec, journeys.Event{
		Source: "peer", Kind: journeys.Protocol, Name: participantEvent, Phase: "end",
		Role: t.role, Attempt: t.Attempt, Harness: t.Harness, Model: t.Model,
	}, fact)
}

func policyRequired() []string {
	return []string{
		"participant-roles", "participant-route", "participant-policy", "participant-schema",
		"participant-tools", "participant-return", "participant-recipient",
	}
}

func policyLaunch(role string) peer.Policy {
	return peer.Policy{Agent: role, PermissionMode: "bypassPermissions", MCP: []string{"orrery"}, ShellTool: true}
}

// policyObserved is one participant fact with the event that carried it.
type policyObserved struct {
	participantFact
	at journeys.Event
}

// policyView is what the participant checks read of a delivery's events: each participant fact with the event that
// carried it, the Director's wakes, and each process's turn outcomes and commands keyed by policyKey. broken is set
// when any fact does not decode.
type policyView struct {
	facts    []policyObserved
	wakes    [][]byte
	ends     map[string][]string
	commands map[string][]journeys.Event
	broken   bool
}

// policyKey names the process of a peer event: its role and attempt.
func policyKey(e journeys.Event) string {
	return e.Role + "/" + e.Attempt
}

// policyRead reads the peer events of a delivery into a policyView.
func policyRead(events []journeys.Event) policyView {
	v := policyView{ends: map[string][]string{}, commands: map[string][]journeys.Event{}}
	for _, e := range events {
		if e.Source != "peer" {
			continue
		}
		key := policyKey(e)
		switch {
		case e.Kind == journeys.Protocol && e.Name == participantEvent:
			var f participantFact
			if json.Unmarshal(e.Data, &f) != nil {
				v.broken = true
			}
			v.facts = append(v.facts, policyObserved{f, e})
		case e.Kind == journeys.Prompt && e.Name == "turn" && e.Phase == "start" && e.Role == "director":
			v.wakes = append(v.wakes, e.Data)
		case e.Kind == journeys.Prompt && e.Name == "turn" && e.Phase == "end":
			v.ends[key] = append(v.ends[key], e.Outcome)
		case e.Kind == journeys.Command:
			v.commands[key] = append(v.commands[key], e)
		}
	}
	return v
}

// everyAt reports whether there is a fact and ok holds for each, given its position among the facts.
func (v policyView) everyAt(ok func(int, policyObserved) bool) bool {
	if len(v.facts) == 0 {
		return false
	}
	for i, f := range v.facts {
		if !ok(i, f) {
			return false
		}
	}
	return true
}

func (v policyView) every(ok func(policyObserved) bool) bool {
	return v.everyAt(func(_ int, f policyObserved) bool { return ok(f) })
}

// ran reports whether f is the fact of the process that carried it, a step other than the Director's, and every turn
// of that process ended ok.
func (v policyView) ran(f policyObserved) bool {
	outcomes := v.ends[policyKey(f.at)]
	return f.Role == f.at.Role && f.Attempt != "" && f.Attempt == f.at.Attempt && f.Caller != "" &&
		f.Caller != sessionID && len(outcomes) > 0 &&
		!slices.ContainsFunc(outcomes, func(o string) bool { return o != "ok" })
}

// unannounced reports whether no Director wake delivered f's step end.
func (v policyView) unannounced(f policyObserved) bool {
	return !slices.ContainsFunc(v.wakes, func(w []byte) bool {
		return bytes.Contains(w, []byte(`id="step:`+f.Caller+`"`))
	})
}

// judged returns checks, each failed when a fact did not decode.
func (v policyView) judged(checks []journeys.Check) []journeys.Check {
	if v.broken {
		for i := range checks {
			checks[i].Pass = false
		}
	}
	return checks
}

// policyRouted reports whether f ran on its role's fixture model under Claude, as its events also say.
func policyRouted(f policyObserved) bool {
	return f.Harness == "claude" && f.Model == "fixture-"+f.Role && f.at.Harness == f.Harness && f.at.Model == f.Model
}

// policyPermitted reports whether f's launch reported its role's production policy.
func policyPermitted(f policyObserved) bool {
	return f.Policy != nil && routePolicy(*f.Policy, policyLaunch(f.Role))
}

// policyChecks judges the participant facts among a delivery's events against each one's own process: its turns'
// ends, its commands and the Director's wakes. Every check fails when any fact does not decode.
func policyChecks(events []journeys.Event) []journeys.Check {
	return acceptanceChecks(events, true)
}

func acceptanceChecks(events []journeys.Event, engineered bool) []journeys.Check {
	v := policyRead(events)
	present := func(role string) bool {
		return slices.ContainsFunc(v.facts, func(f policyObserved) bool { return f.Role == role })
	}
	return v.judged([]journeys.Check{
		{Name: "participant-roles", Pass: present("implementer") == engineered && present("verifier") &&
			v.every(func(f policyObserved) bool {
				return (f.Role == "implementer" || f.Role == "verifier") && v.ran(f)
			})},
		{Name: "participant-route", Pass: v.every(policyRouted)},
		{Name: "participant-policy", Pass: v.every(policyPermitted)},
		{Name: "participant-schema", Pass: v.every(func(f policyObserved) bool {
			return f.Policy != nil && policyOffered(f.Policy.Schema, f.Role)
		})},
		{Name: "participant-tools", Pass: v.every(func(f policyObserved) bool {
			return policyTooled(v.commands[policyKey(f.at)], f.Role)
		})},
		{Name: "participant-return", Pass: v.every(policyReturned)},
		{Name: "participant-recipient", Pass: len(v.wakes) > 0 && v.every(v.unannounced)},
	})
}

// policyOffered reports whether a participant was offered its production schema with the upkeep array added: the
// implementer exactly build.ImplementerSchema, the verifier a proof judgment that can only complete, closed to other
// properties and requiring its status and reason.
func policyOffered(raw json.RawMessage, role string) bool {
	if role == "implementer" {
		return policyExtends(raw, build.ImplementerSchema)
	}
	offered, ok := policyBase(raw)
	if !ok {
		return false
	}
	properties, _ := offered["properties"].(map[string]any)
	required, _ := offered["required"].([]any)
	return role == "verifier" && offered["type"] == "object" && offered["additionalProperties"] == false &&
		reflect.DeepEqual(properties["status"], map[string]any{"type": "string", "enum": []any{"done"}}) &&
		reflect.DeepEqual(properties["reason"], map[string]any{"type": "string"}) &&
		slices.Contains(required, "status") && slices.Contains(required, "reason")
}

// policyExtends reports whether raw is exactly schema with the upkeep array production adds to a step with an epic.
func policyExtends(raw json.RawMessage, schema string) bool {
	offered, ok := policyBase(raw)
	var base map[string]any
	return ok && json.Unmarshal([]byte(schema), &base) == nil && reflect.DeepEqual(offered, base)
}

// policyBase decodes raw without its upkeep array, and reports whether raw offered one.
func policyBase(raw json.RawMessage) (map[string]any, bool) {
	var offered map[string]any
	if json.Unmarshal(raw, &offered) != nil {
		return nil, false
	}
	properties, _ := offered["properties"].(map[string]any)
	upkeep, _ := properties["upkeep"].(map[string]any)
	if upkeep["type"] != "array" {
		return nil, false
	}
	delete(properties, "upkeep")
	return offered, true
}

// policyTooled reports whether a participant's process ran at least one command, every one succeeded and, for the
// verifier, every one only read.
func policyTooled(commands []journeys.Event, role string) bool {
	allowed := func(journeys.Event) bool { return true }
	if role == "verifier" {
		allowed = verifierRead
	}
	return policyRan(commands, allowed)
}

// policyRan reports whether a process ran at least one command, allowed accepts every one and every one succeeded.
func policyRan(commands []journeys.Event, allowed func(journeys.Event) bool) bool {
	ended := 0
	for _, c := range commands {
		if !allowed(c) {
			return false
		}
		if c.Phase == "end" {
			if c.Outcome != "ok" {
				return false
			}
			ended++
		}
	}
	return ended > 0
}

// Match the reads issued by selection, witness and claimjudge. In particular,
// git show can write a file when passed options. Require a full revision.
func verifierRead(c journeys.Event) bool {
	argv := strings.Split(string(c.Data), "\x00")
	if c.Name == "orrery" {
		return slices.Equal(argv, []string{"/bin/orrery", "tool", "proof_get"}) ||
			slices.Equal(argv, []string{"/bin/orrery", "tool", "plan_get"})
	}
	if c.Name != "git" || len(argv) < 3 || argv[0] != "git" {
		return false
	}
	switch argv[1] {
	case "merge-base":
		return len(argv) == 5 && argv[2] == "--is-ancestor" && findingCommitID.MatchString(argv[3]) &&
			findingCommitID.MatchString(argv[4])
	case "diff":
		return len(argv) == 7 && argv[2] == "--name-only" && argv[3] == "--no-renames" &&
			findingCommitID.MatchString(argv[4]) &&
			findingCommitID.MatchString(argv[5]) &&
			argv[6] == "--"
	case "show":
		rev, file, ok := strings.Cut(argv[2], ":")
		return len(argv) == 3 && ok && file != "" && findingCommitID.MatchString(rev)
	case "rev-parse":
		rev, ok := strings.CutSuffix(argv[len(argv)-1], "^{commit}")
		return len(argv) == 4 && argv[2] == "--verify" && ok && (rev == "HEAD" || findingCommitID.MatchString(rev))
	case "ls-tree":
		return len(argv) == 6 && (argv[2] == "--name-only" && findingCommitID.MatchString(argv[3]) && argv[4] == "--" ||
			slices.Equal(argv[2:5], []string{"-r", "--name-only", "-z"}) && findingCommitID.MatchString(argv[5]))
	}
	return false
}

// policyReturned reports whether a participant answered done with its structured return as its reply, using only
// offered properties and every required one.
func policyReturned(f policyObserved) bool {
	return policyReturnedAs(f, "done")
}

// policyReturnedAs is policyReturned for a participant that must answer status.
func policyReturnedAs(f policyObserved, status string) bool {
	var offered struct {
		Properties map[string]json.RawMessage `json:"properties"`
		Required   []string                   `json:"required"`
	}
	if f.Policy == nil || f.Status != status || !f.Echoed || json.Unmarshal(f.Policy.Schema, &offered) != nil {
		return false
	}
	for _, key := range f.Keys {
		if _, ok := offered.Properties[key]; !ok {
			return false
		}
	}
	return !slices.ContainsFunc(offered.Required, func(r string) bool { return !slices.Contains(f.Keys, r) })
}

const (
	policyImplementerStep = "1123456789abcdef0123456789abcdef"
	policyVerifierStep    = "fedcba9876543210fedcba9876543210"
	// policyVerifierSchema is a review schema as enginehost.ProofModel offers it to a read-only step, with upkeep.
	policyVerifierSchema = `{"type":"object","additionalProperties":false,"properties":{` +
		`"status":{"type":"string","enum":["done"]},"reason":{"type":"string"},` +
		`"uncertainties":{"type":"array","items":{"type":"string"}},"execution":{"type":"string"},` +
		`"upkeep":{"type":"array"}},"required":["status","reason","uncertainties","execution"]}`
)

// policyFacts is one correct implementer turn and one correct verifier turn.
func policyFacts(t *testing.T) []participantFact {
	t.Helper()
	launch := func(role string, schema json.RawMessage) *peer.Policy {
		return &peer.Policy{
			Agent: role, PermissionMode: "bypassPermissions", MCP: []string{"orrery"}, ShellTool: true, Schema: schema,
		}
	}
	return []participantFact{
		{
			Role: "implementer", Caller: policyImplementerStep, Attempt: "process-11", Harness: "claude",
			Model: "fixture-implementer", Policy: launch("implementer", policyUpkeep(t, build.ImplementerSchema)),
			Keys: []string{"status"}, Status: "done", Echoed: true,
		},
		{
			Role: "verifier", Caller: policyVerifierStep, Attempt: "process-12", Harness: "claude",
			Model: "fixture-verifier", Policy: launch("verifier", json.RawMessage(policyVerifierSchema)),
			Keys: []string{"execution", "reason", "status", "uncertainties"}, Status: "done", Echoed: true,
		},
	}
}

// policyUpkeep is base with the upkeep property production offers a step with an epic.
func policyUpkeep(t *testing.T, base string) json.RawMessage {
	t.Helper()
	var schema map[string]any
	if err := json.Unmarshal([]byte(base), &schema); err != nil {
		t.Fatal(err)
	}
	properties, ok := schema["properties"].(map[string]any)
	if !ok {
		t.Fatal("schema has no properties")
	}
	properties["upkeep"] = map[string]any{"type": "array"}
	return routeJSON(t, schema)
}

// policyTrace is the focused slice of a delivery these checks read: one Director wake, each participant's fact, its
// command effects and its turn's end.
func policyTrace(t *testing.T) []journeys.Event {
	t.Helper()
	events := []journeys.Event{{
		Source: "peer", Kind: journeys.Prompt, Name: "turn", Phase: "start", Role: "director", Attempt: "process-10",
		Data: []byte(`<orrery-event kind="tell" id="epic:c1:tell:1">`),
	}}
	commands := map[string][]string{"implementer": {"git", "tee"}, "verifier": {"orrery", "git"}}
	for _, f := range policyFacts(t) {
		at := journeys.Event{Source: "peer", Role: f.Role, Attempt: f.Attempt}
		for _, name := range commands[f.Role] {
			start, end := at, at
			start.Kind, start.Name, start.Phase = journeys.Command, name, "start"
			end.Kind, end.Name, end.Phase, end.Outcome = journeys.Command, name, "end", "ok"
			if f.Role == "verifier" {
				data := []byte("/bin/orrery\x00tool\x00proof_get")
				if name == "git" {
					data = []byte("git\x00show\x00" + strings.Repeat("a", 40) + ":hello.go")
				}
				start.Data, end.Data = data, data
			}
			events = append(events, start, end)
		}
		fact, done := at, at
		fact.Kind, fact.Name, fact.Phase, fact.Data = journeys.Protocol, participantEvent, "end", routeJSON(t, f)
		fact.Harness, fact.Model = f.Harness, f.Model
		done.Kind, done.Name, done.Phase, done.Outcome = journeys.Prompt, "turn", "end", "ok"
		done.Harness, done.Model = f.Harness, f.Model
		events = append(events, fact, done)
	}
	return events
}

// policyEdit changes every event match selects; policyDrop removes them.
func policyEdit(match func(journeys.Event) bool, f func(*journeys.Event)) routeEdit {
	return func(t *testing.T, events []journeys.Event) []journeys.Event {
		t.Helper()
		out := slices.Clone(events)
		for i := range out {
			if match(out[i]) {
				f(&out[i])
			}
		}
		return out
	}
}

func policyDrop(match func(journeys.Event) bool) routeEdit {
	return func(t *testing.T, events []journeys.Event) []journeys.Event {
		t.Helper()
		return slices.DeleteFunc(slices.Clone(events), match)
	}
}

func TestPolicyChecksAcceptHeadInspection(t *testing.T) {
	t.Parallel()
	if !verifierRead(journeys.Event{Name: "git", Data: []byte("git\x00rev-parse\x00--verify\x00HEAD^{commit}")}) {
		t.Error("claimjudge could not resolve the checkout's HEAD")
	}
}

func TestPolicyChecksAcceptTheDeliveredParticipants(t *testing.T) {
	t.Parallel()
	if err := journeys.Verify(policyRequired(), policyChecks(policyTrace(t))); err != nil {
		t.Fatal(err)
	}
}

func TestPolicyChecksRejectDepartures(t *testing.T) {
	t.Parallel()
	fact := func(role string, f func(*participantFact)) routeEdit {
		return editEvents(participantEvent, func(x *participantFact) {
			if x.Role == role {
				f(x)
			}
		})
	}
	of := func(role string, kind journeys.Kind, name, phase string) func(journeys.Event) bool {
		return func(e journeys.Event) bool {
			return e.Role == role && e.Kind == kind && e.Name == name && (phase == "" || e.Phase == phase)
		}
	}
	wake := func(step string) routeEdit {
		return policyEdit(of("director", journeys.Prompt, "turn", "start"), func(e *journeys.Event) {
			e.Data = []byte(`<orrery-event kind="step_end" id="step:` + step + `">`)
		})
	}
	type fx = participantFact
	names := policyRequired()
	roles, route, settings, schema, tools, returned, recipient :=
		names[0], names[1], names[2], names[3], names[4], names[5], names[6]
	writerFact, verifierFact := of("implementer", journeys.Protocol, participantEvent, ""),
		of("verifier", journeys.Protocol, participantEvent, "")
	for _, tc := range []struct {
		name, check string
		edit        routeEdit
	}{
		{"writer unobserved", roles, policyDrop(writerFact)},
		{"verifier unobserved", roles, policyDrop(verifierFact)},
		{"Director's session", roles, fact("verifier", func(x *fx) { x.Caller = sessionID })},
		{"other process", roles, fact("implementer", func(x *fx) { x.Attempt = "process-9" })},
		{"turn failed", roles, policyEdit(of("verifier", journeys.Prompt, "turn", "end"),
			func(e *journeys.Event) { e.Outcome = "failed" })},
		{"other model", route, fact("implementer", func(x *fx) { x.Model = "fixture-judge" })},
		{"other harness", route, fact("verifier", func(x *fx) { x.Harness = "codex" })},
		{"other agent", settings, fact("implementer", func(x *fx) { x.Policy.Agent = "judge" })},
		{"shell denied", settings, fact("verifier", func(x *fx) {
			x.Policy.Disallowed, x.Policy.ShellTool = []string{"Bash"}, false
		})},
		{"tools narrowed", settings, fact("implementer", func(x *fx) { x.Policy.Tools = []string{} })},
		{"orrery tools lost", settings, fact("verifier", func(x *fx) { x.Policy.MCP = nil })},
		{"permission asked", settings, fact("implementer", func(x *fx) { x.Policy.PermissionMode = "default" })},
		{"resumed", settings, fact("verifier", func(x *fx) { x.Policy.Resumed = true })},
		{"policy unreported", settings, fact("implementer", func(x *fx) { x.Policy = nil })},
		{"writer schema narrowed", schema, fact("implementer", func(x *fx) {
			x.Policy.Schema = policyUpkeep(t, narrowSchema)
		})},
		{"upkeep not offered", schema, fact("implementer", func(x *fx) {
			x.Policy.Schema = json.RawMessage(build.ImplementerSchema)
		})},
		{"verifier schema lost", schema, fact("verifier", func(x *fx) { x.Policy.Schema = nil })},
		{"verifier may block", schema, fact("verifier", func(x *fx) {
			widened := strings.Replace(policyVerifierSchema, `["done"]`, `["done","blocked"]`, 1)
			x.Policy.Schema = json.RawMessage(widened)
		})},
		{"git writes under the same tool name", tools, policyEdit(of("verifier", journeys.Command, "git", ""),
			func(e *journeys.Event) { e.Data = []byte("git\x00commit\x00-m\x00wrong") })},
		{"git read redirected to a file", tools, policyEdit(of("verifier", journeys.Command, "git", ""),
			func(e *journeys.Event) { e.Data = []byte("git\x00show\x00--output=hello.go") })},
		{"verifier starts a step", tools, policyEdit(of("verifier", journeys.Command, "orrery", ""),
			func(e *journeys.Event) { e.Data = []byte("/bin/orrery\x00tool\x00step_start") })},
		{"verifier wrote", tools, policyEdit(of("verifier", journeys.Command, "git", ""),
			func(e *journeys.Event) { e.Name = "tee" })},
		{"command failed", tools, policyEdit(of("verifier", journeys.Command, "orrery", "end"),
			func(e *journeys.Event) { e.Outcome = "failed" })},
		{"writer ran nothing", tools, policyDrop(func(e journeys.Event) bool {
			return e.Role == "implementer" && e.Kind == journeys.Command
		})},
		{"blocked", returned, fact("implementer", func(x *fx) { x.Status = "blocked" })},
		{"reply differs", returned, fact("verifier", func(x *fx) { x.Echoed = false })},
		{"unoffered commit", returned, fact("implementer", func(x *fx) { x.Keys = []string{"commit", "status"} })},
		{"unoffered key", returned, fact("verifier", func(x *fx) { x.Keys = append(x.Keys, "verdict") })},
		{"verdict woke Director", recipient, wake(policyVerifierStep)},
		{"writer woke Director", recipient, wake(policyImplementerStep)},
	} {
		checks := policyChecks(tc.edit(t, policyTrace(t)))
		if !slices.ContainsFunc(checks, func(c journeys.Check) bool { return c.Name == tc.check && !c.Pass }) {
			t.Errorf("%s: %s not rejected", tc.name, tc.check)
		}
	}
	broken := policyEdit(func(e journeys.Event) bool { return e.Name == participantEvent },
		func(e *journeys.Event) { e.Data = []byte("{") })
	checks := policyChecks(broken(t, policyTrace(t)))
	if len(checks) != len(names) || slices.ContainsFunc(checks, func(c journeys.Check) bool { return c.Pass }) {
		t.Errorf("undecodable fact accepted: %+v", checks)
	}
}

func TestObserveParticipantRecordsTheLaunchWithoutItsText(t *testing.T) {
	t.Parallel()
	if observeParticipant(&turn{}, "") == nil {
		t.Error("turn without a recorder accepted")
	}
	want := policyFacts(t)[1]
	rec := observe.New()
	ret := json.RawMessage(`{"status":"done","reason":"private-reason","uncertainties":[],"execution":"SUCCEEDED"}`)
	tr := &turn{rec: rec, role: want.Role, Structured: ret, request: request{
		Caller: want.Caller, Attempt: want.Attempt,
		Request: peer.Request{Harness: want.Harness, Model: want.Model, Prompt: "private-prompt", Policy: want.Policy},
	}}
	for _, reply := range []string{string(ret), "other"} {
		if err := observeParticipant(tr, reply); err != nil {
			t.Fatal(err)
		}
	}
	got := rec.Snapshot()
	if len(got) != 2 {
		t.Fatalf("recorded %d events, want 2", len(got))
	}
	for i, e := range got {
		var fact participantFact
		if e.Source != "peer" || e.Kind != journeys.Protocol || e.Name != participantEvent || e.Phase != "end" ||
			e.Role != want.Role || e.Attempt != want.Attempt || e.Harness != want.Harness || e.Model != want.Model ||
			json.Unmarshal(e.Data, &fact) != nil {
			t.Fatalf("event %d is not the participant's fact", i)
		}
		want.Echoed = i == 0
		if !bytes.Equal(routeJSON(t, fact), routeJSON(t, want)) {
			t.Errorf("event %d records %+v, want %+v", i, fact, want)
		}
		for _, private := range []string{"private-prompt", "private-reason", "SUCCEEDED", "other"} {
			if bytes.Contains(e.Data, []byte(private)) {
				t.Errorf("event %d records the turn's text", i)
			}
		}
	}
}
