package suite

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/build"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/peer"
	"github.com/joshsymonds/orrery/internal/journeys/workflow"
)

// R6's stored pre-native writer and read-only verifier, judged from synthetic traces. The world (native_roles_test.go)
// runs the successful delivery with its role file's implementer and verifier in the pre-native form: harness "claude",
// a chatgpt/fixture-<role> model, no tools table, and the implementer keeping its writer_guide. Its routing.toml sends
// both models to native Codex and sets no writer, so the Plan's stored task writer is what selects the writer.
//
// Contract for green, beside the world:
//
//	nativeRolesTurnEvent     = "native-turn"   // peer, nativeRoleTurn: one writer or verifier turn on Codex
//	nativeRolesStepsEvent    = "native-steps"  // owner, []nativeStep: the participant steps as production stores them
//	nativeRolesTaskEvent     = "native-task"   // director, nativeTask: change_get part=task task=T1
//	nativeRolesResolvedEvent = "native-roles"  // observer, nativeResolution: the installed files through package roles
//	nativeRolesCommitEvent   = "native-commit" // observer, nativeCommit: the writer's commit in the observer's repo
//
//	type nativeRoleTurn struct {
//		Attempt, Caller, Harness, Model string
//		Startup       legacyStartup   // legacyStartupOf(t.Args)
//		Policy        peer.Policy     // *t.Policy: the thread and turn the app-server was given
//		Before, After nativeTree      // the step's checkout around the scripted work
//		Commands      []legacyCommand // every argv the scripted participant ran, with its outcome
//		Return        json.RawMessage
//	}
//	type nativeTree struct{ Head, Status string }   // git rev-parse HEAD; git status --porcelain
//	type nativeStep struct {                          // Epics.Get, or step_status where a step is not listed
//		ID, Agent string
//		ReadOnly  bool
//	}
//	type nativeTask struct{ ID, Writer, PlannedWriter, Base string }
//	type nativeResolution struct {
//		Roles  []nativeRole // at least implementer and verifier, from roles.ReadFile
//		Writer string       // roles.ReadRouting(...).Writer
//	}
//	type nativeRole struct {
//		Name, Harness, Model, WriterGuide string
//		Allow, Deny                       []string
//		RoutedHarness, RoutedModel        string // Routing.Route(Harness, Model)
//	}
//	type nativeCommit struct {
//		Commit, Parent string   // the writer's returned commit; git rev-parse COMMIT^
//		Files          []string // git diff --name-only PARENT COMMIT
//	}
//
//	func nativeRolesRequired() []string                         // exactly nativeTraceChecks(), in any order
//	func nativeRolesVerdict(events []journeys.Event) []journeys.Check
//	func nativeRolesRoute(delivered journeys.Scenario) journeys.Scenario
//
// legacyStartup gains Hooks (features.hooks=true) and LanguageHook (a hooks.PostToolUse option whose command runs
// language-hook); legacyStartupOf reads both, a later option overriding an earlier one. A turn's role is the stored
// step's Agent joined by Caller, never the world's guess from its harness. Any undecodable fact fails every check.

const (
	nativeTraceWriterStep   = "2123456789abcdef0123456789abcdef"
	nativeTraceVerifyStep   = "3123456789abcdef0123456789abcdef"
	nativeTraceReviewSchema = `{"type":"object","additionalProperties":false,"properties":{
"status":{"type":"string","enum":["done"]},"reason":{"type":"string"},
"claims":{"type":"array"},"challenges":{"type":"array"}},"required":["status","reason","claims","challenges"]}`
	nativeTraceBase   = "1111111111111111111111111111111111111111"
	nativeTraceCommit = "3333333333333333333333333333333333333333"
	nativeTraceGuide  = "Implement a bounded change to the greeting."
	// The two -c values production adds to a writable Codex step to run the language hook after apply_patch
	// (holderhost.codexArgs).
	nativeTraceHook = `hooks.PostToolUse=[{matcher="apply_patch",hooks=[{type="command",` +
		`command="exec \"$ORRERY_LANGUAGE_TOOL\" language-hook"}]}]`
	nativeTraceTrust = `hooks.state={"/<session-flags>/config.toml:post_tool_use:0:0"=` +
		`{trusted_hash="sha256:b93b513fb8d98d8a87f31224bb3f61fdadaa2f190afe18e1c3ed8400f136f020"}}`
)

// nativeTraceChecks is every check the variant requires.
func nativeTraceChecks() []string {
	return []string{
		"native-roles", "native-writer-stored", "native-launch", "native-startup", "native-policy",
		"native-writer-commit", "native-verifier-unchanged", "native-return", "native-schema", "native-reads",
	}
}

// nativeRolesTrace is what a correct world records: the routed pre-native roles, the stored writer, one writable
// writer turn that commits, and one read-only integrated review covering both release claims.
func nativeRolesTrace(t *testing.T) []journeys.Event {
	t.Helper()
	orrery := []string{"orrery"}
	resolution := nativeResolution{Roles: []nativeRole{
		{
			Name:          workflow.Writer,
			Harness:       "claude",
			Model:         "chatgpt/fixture-implementer",
			WriterGuide:   nativeTraceGuide,
			RoutedHarness: "codex",
			RoutedModel:   "gpt-fixture-implementer",
		},
		{
			Name: "verifier", Harness: "claude", Model: "chatgpt/fixture-verifier",
			RoutedHarness: "codex", RoutedModel: "gpt-fixture-verifier",
		},
	}}
	task := nativeTask{ID: "T1", Writer: workflow.Writer, PlannedWriter: workflow.Writer, Base: nativeTraceBase}
	writer := nativeRoleTurn{
		Attempt: "process-21",
		Caller:  nativeTraceWriterStep,
		Harness: "codex",
		Model:   "gpt-fixture-implementer",
		Startup: legacyStartup{
			Sandbox: "danger-full-access", Approval: "never", MCP: true, Hooks: true, LanguageHook: true,
		},
		Policy: peer.Policy{
			Schema:    nativeTraceSchema(t, build.ImplementerSchema),
			Sandbox:   "dangerFullAccess",
			Approval:  "never",
			MCP:       orrery,
			ShellTool: true,
		},
		Before: nativeTree{Head: nativeTraceBase},
		After:  nativeTree{Head: nativeTraceCommit},
		Commands: []legacyCommand{
			{Argv: []string{"git", "add", "--", workflow.GreetingFile, workflow.TestFile}},
			{
				Argv: []string{
					"git",
					"commit",
					"--quiet",
					"--message",
					"Rewrite " + workflow.GreetingFile + " for the task",
				},
			},
		},
		Return: routeJSON(t, map[string]string{
			"status": "done", "summary": "Committed the greeting.", "commit": nativeTraceCommit,
		}),
	}
	verifier := nativeRoleTurn{
		Attempt: "process-22",
		Caller:  nativeTraceVerifyStep,
		Harness: "codex",
		Model:   "gpt-fixture-verifier",
		Startup: legacyStartup{Sandbox: "read-only", Approval: "never", MCP: true},
		Policy: peer.Policy{
			Schema:    nativeTraceSchema(t, nativeTraceReviewSchema),
			Sandbox:   "readOnly",
			Approval:  "never",
			MCP:       orrery,
			ShellTool: true,
		},
		Before: nativeTree{Head: nativeTraceCommit},
		After:  nativeTree{Head: nativeTraceCommit},
		Commands: []legacyCommand{
			{Argv: []string{"/bin/orrery", "tool", "proof_get"}},
			{Argv: []string{"git", "diff", "--name-only", "--no-renames", nativeTraceBase, nativeTraceCommit, "--"}},
			{Argv: []string{"git", "show", nativeTraceCommit + ":" + workflow.GreetingFile}, Output: workflow.Fixed},
		},
		Return: routeJSON(t, ordinaryReturn{
			Status: "done", Reason: "Both release claims hold.", Challenges: ordinaryTestChallenges(false),
			Claims: []ordinaryRuling{
				{Index: 1, Action: "SUCCEEDED", Execution: "SUCCEEDED", Assertion: "SUCCEEDED"},
				{Index: 2, Action: "SUCCEEDED", Execution: "SUCCEEDED", Assertion: "SUCCEEDED"},
			},
		}),
	}
	events := []journeys.Event{
		{Source: "observer", Kind: journeys.Protocol, Name: nativeRolesResolvedEvent, Phase: "end",
			Data: routeJSON(t, resolution)},
		{Source: "director", Kind: journeys.Tool, Name: nativeRolesTaskEvent, Phase: "end", Data: routeJSON(t, task)},
	}
	for _, x := range []nativeRoleTurn{
		writer, verifier,
	} {
		events = append(events, journeys.Event{
			Source: "peer", Kind: journeys.Protocol, Name: nativeRolesTurnEvent, Phase: "end", Attempt: x.Attempt,
			Harness: x.Harness, Model: x.Model, Data: routeJSON(t, x),
		})
	}
	return append(events,
		journeys.Event{Source: "observer", Kind: journeys.Command, Name: nativeRolesCommitEvent, Phase: "end",
			Data: routeJSON(t, nativeCommit{
				Commit: nativeTraceCommit,
				Parent: nativeTraceBase,
				Files:  []string{workflow.GreetingFile, workflow.TestFile},
			})},
		journeys.Event{Source: "owner", Kind: journeys.Protocol, Name: nativeRolesStepsEvent, Phase: "end",
			Data: routeJSON(t, []nativeStep{
				{ID: nativeTraceWriterStep, Agent: workflow.Writer},
				{ID: nativeTraceVerifyStep, Agent: "verifier", ReadOnly: true},
			})},
	)
}

func TestNativeRolesVerdictAcceptsTheRoutedParticipants(t *testing.T) {
	t.Parallel()
	required := nativeRolesRequired()
	if !slices.Equal(slices.Sorted(slices.Values(required)), slices.Sorted(slices.Values(nativeTraceChecks()))) {
		t.Fatalf("required %v, want %v", required, nativeTraceChecks())
	}
	if err := journeys.Verify(required, nativeRolesVerdict(nativeRolesTrace(t))); err != nil {
		t.Fatal(err)
	}
}

func TestNativeRolesVerdictRejectsDepartures(t *testing.T) {
	t.Parallel()
	writerTurn := func(f func(*nativeRoleTurn)) routeEdit { return nativeTurnOf(nativeTraceWriterStep, f) }
	verifierTurn := func(f func(*nativeRoleTurn)) routeEdit { return nativeTurnOf(nativeTraceVerifyStep, f) }
	role := func(name string, f func(*nativeRole)) routeEdit {
		return editEvents(nativeRolesResolvedEvent, func(r *nativeResolution) {
			for i := range r.Roles {
				if r.Roles[i].Name == name {
					f(&r.Roles[i])
				}
			}
		})
	}
	step := func(id string, f func(*nativeStep)) routeEdit {
		return editEvents(nativeRolesStepsEvent, func(s *[]nativeStep) {
			for i := range *s {
				if (*s)[i].ID == id {
					f(&(*s)[i])
				}
			}
		})
	}
	task := func(f func(*nativeTask)) routeEdit { return editEvents(nativeRolesTaskEvent, f) }
	commit := func(f func(*nativeCommit)) routeEdit { return editEvents(nativeRolesCommitEvent, f) }
	ret := func(raw string) func(*nativeRoleTurn) {
		return func(x *nativeRoleTurn) { x.Return = json.RawMessage(raw) }
	}
	checks := nativeTraceChecks()
	roles, stored, launch, startup, policy, committed, unchanged, returned :=
		checks[0], checks[1], checks[2], checks[3], checks[4], checks[5], checks[6], checks[7]
	for _, tc := range []struct {
		name, check string
		edit        routeEdit
	}{
		{"writer schema missing", "native-schema", writerTurn(func(x *nativeRoleTurn) { x.Policy.Schema = nil })},
		{"verifier schema missing", "native-schema", verifierTurn(func(x *nativeRoleTurn) { x.Policy.Schema = nil })},
		{"non-strict writer", "native-schema", writerTurn(func(x *nativeRoleTurn) { x.Policy.Schema = policyUpkeep(t, build.ImplementerSchema) })},
		{"non-strict verifier", "native-schema", verifierTurn(func(x *nativeRoleTurn) { x.Policy.Schema = json.RawMessage(nativeTraceReviewSchema) })},
		{"stage verdict schema", "native-schema", verifierTurn(func(x *nativeRoleTurn) { x.Policy.Schema = nativeTraceSchema(t, policyVerifierSchema) })},
		{"no proof read", "native-reads", verifierTurn(func(x *nativeRoleTurn) { x.Commands = x.Commands[1:] })},
		{"no diff read", "native-reads", verifierTurn(func(x *nativeRoleTurn) { x.Commands = x.Commands[:1] })},
		{"verifier did no work", "native-reads", verifierTurn(func(x *nativeRoleTurn) { x.Commands = nil })},
		{"verifier wrote", "native-reads", verifierTurn(func(x *nativeRoleTurn) { x.Commands[0].Argv = []string{"git", "commit"} })},
		{"verifier read failed", "native-reads", verifierTurn(func(x *nativeRoleTurn) { x.Commands[0].Failed = true })},
		// The role file is the pre-native form, and production routes it to native Codex.
		{"writer stored as current Codex role", roles, role(workflow.Writer, func(r *nativeRole) {
			r.Harness, r.Model = "codex", "gpt-fixture-implementer"
		})},
		{"verifier on a Claude model", roles, role("verifier", func(r *nativeRole) { r.Model = "fixture-verifier" })},
		{"verifier left on Claude", roles, role("verifier", func(r *nativeRole) {
			r.RoutedHarness, r.RoutedModel = "claude", "chatgpt/fixture-verifier"
		})},
		{"writer routed elsewhere", roles, role(workflow.Writer, func(r *nativeRole) { r.RoutedModel = "gpt-fixture" })},
		{"verifier allow list", roles, role("verifier", func(r *nativeRole) { r.Allow = []string{"Read"} })},
		{"writer shell denied", roles, role(workflow.Writer, func(r *nativeRole) { r.Deny = []string{"Bash"} })},
		{"writer guide lost", roles, role(workflow.Writer, func(r *nativeRole) { r.WriterGuide = "" })},
		{"verifier undefined", roles, editEvents(nativeRolesResolvedEvent, func(r *nativeResolution) {
			r.Roles = slices.DeleteFunc(r.Roles, func(x nativeRole) bool { return x.Name == "verifier" })
		})},
		{"routing overrides the writer", roles, editEvents(nativeRolesResolvedEvent, func(r *nativeResolution) {
			r.Writer = workflow.Writer
		})},
		{"roles unresolved", roles, dropEvents(nativeRolesResolvedEvent)},
		// The Plan stores the writer the planner chose, and production started that writer.
		{"writer planned before profiles", stored, task(func(x *nativeTask) { x.Writer, x.PlannedWriter = "", "" })},
		{"writer replaced", stored, task(func(x *nativeTask) { x.Writer = "fixture-writer" })},
		{"other task", stored, task(func(x *nativeTask) { x.ID = "T2" })},
		{"writer step under another role", stored, step(nativeTraceWriterStep, func(s *nativeStep) {
			s.Agent = "fixture-writer"
		})},
		{"task unread", stored, dropEvents(nativeRolesTaskEvent)},
		// Each participant ran once per step on its routed native model, under a step production stored.
		{"writer on Claude", launch, writerTurn(func(x *nativeRoleTurn) { x.Harness = "claude" })},
		{"verifier launched on Claude", launch, verifierTurn(func(x *nativeRoleTurn) {
			x.Harness, x.Model = "claude", "chatgpt/fixture-verifier"
		})},
		{"writer unrouted model", launch, writerTurn(func(x *nativeRoleTurn) { x.Model = "chatgpt/fixture-implementer" })},
		{"verifier on writer model", launch, verifierTurn(func(x *nativeRoleTurn) { x.Model = "gpt-fixture-implementer" })},
		{"unstored caller", launch, verifierTurn(func(x *nativeRoleTurn) { x.Caller = sessionID })},
		{"writer step read-only", launch, step(nativeTraceWriterStep, func(s *nativeStep) { s.ReadOnly = true })},
		{"verifier step writable", launch, step(nativeTraceVerifyStep, func(s *nativeStep) { s.ReadOnly = false })},
		{"no writer turn", launch, nativeDropTurn(nativeTraceWriterStep)},
		{"no verifier turn", launch, nativeDropTurn(nativeTraceVerifyStep)},
		{"extra verifier step", launch, editEvents(nativeRolesStepsEvent, func(steps *[]nativeStep) {
			*steps = append(*steps, nativeStep{ID: "unexpected", Agent: "verifier", ReadOnly: true})
		})},
		{"writer relaunched", launch, nativeRelaunch(nativeTraceWriterStep)},
		{"steps unread", launch, dropEvents(nativeRolesStepsEvent)},
		// The launch argv carries each role's sandbox and hooks.
		{"verifier started writable", startup, verifierTurn(func(x *nativeRoleTurn) {
			x.Startup.Sandbox = "danger-full-access"
		})},
		{"verifier started workspace-write", startup, verifierTurn(func(x *nativeRoleTurn) {
			x.Startup.Sandbox = "workspace-write"
		})},
		{"verifier hooks on", startup, verifierTurn(func(x *nativeRoleTurn) { x.Startup.Hooks = true })},
		{"verifier language hook", startup, verifierTurn(func(x *nativeRoleTurn) { x.Startup.LanguageHook = true })},
		{"writer started read-only", startup, writerTurn(func(x *nativeRoleTurn) {
			x.Startup.Sandbox, x.Startup.Hooks, x.Startup.LanguageHook = "read-only", false, false
		})},
		{"writer hooks off", startup, writerTurn(func(x *nativeRoleTurn) { x.Startup.Hooks = false })},
		{"writer without language hook", startup, writerTurn(func(x *nativeRoleTurn) { x.Startup.LanguageHook = false })},
		{"writer shell off", startup, writerTurn(func(x *nativeRoleTurn) { x.Startup.ShellOff = true })},
		{"verifier asks approval", startup, verifierTurn(func(x *nativeRoleTurn) { x.Startup.Approval = "on-request" })},
		{"orrery optional", startup, writerTurn(func(x *nativeRoleTurn) { x.Startup.MCP = false })},
		{"effort invented", startup, verifierTurn(func(x *nativeRoleTurn) { x.Startup.Effort = "high" })},
		// The thread and turn carry the same sandbox the argv set.
		{"verifier thread full access", policy, verifierTurn(func(x *nativeRoleTurn) {
			x.Policy.Sandbox = "dangerFullAccess"
		})},
		{"verifier thread workspace write", policy, verifierTurn(func(x *nativeRoleTurn) {
			x.Policy.Sandbox = "workspaceWrite"
		})},
		{"writer thread read-only", policy, writerTurn(func(x *nativeRoleTurn) { x.Policy.Sandbox = "readOnly" })},
		{"writer approval asked", policy, writerTurn(func(x *nativeRoleTurn) { x.Policy.Approval = "on-request" })},
		{"verifier allow list kept", policy, verifierTurn(func(x *nativeRoleTurn) {
			x.Policy.Tools = []string{"Read", "StructuredOutput"}
		})},
		{"verifier shell refused", policy, verifierTurn(func(x *nativeRoleTurn) { x.Policy.ShellTool = false })},
		{"writer orrery lost", policy, writerTurn(func(x *nativeRoleTurn) { x.Policy.MCP = nil })},
		{"verifier resumed", policy, verifierTurn(func(x *nativeRoleTurn) { x.Policy.Resumed = true })},
		// The writer committed the task's files on the stored base, and returned that commit.
		{"writer committed nothing", committed, writerTurn(func(x *nativeRoleTurn) { x.After.Head = nativeTraceBase })},
		{"writer left changes", committed, writerTurn(func(x *nativeRoleTurn) { x.After.Status = " M greeting.go" })},
		{"writer off the base", committed, writerTurn(func(x *nativeRoleTurn) {
			x.Before.Head = "5555555555555555555555555555555555555555"
		})},
		{"commit failed", committed, writerTurn(func(x *nativeRoleTurn) { x.Commands[1].Failed = true })},
		{"no commit run", committed, writerTurn(func(x *nativeRoleTurn) { x.Commands = x.Commands[:1] })},
		{"other commit returned", committed, writerTurn(ret(
			`{"status":"done","summary":"Committed.","commit":"6666666666666666666666666666666666666666"}`))},
		{"commit unobserved", committed, dropEvents(nativeRolesCommitEvent)},
		{"observed elsewhere", committed, commit(func(c *nativeCommit) {
			c.Commit = "6666666666666666666666666666666666666666"
		})},
		{"other parent", committed, commit(func(c *nativeCommit) {
			c.Parent = "5555555555555555555555555555555555555555"
		})},
		{"other files", committed, commit(func(c *nativeCommit) { c.Files = []string{workflow.GreetingFile} })},
		// Every read-only verifier left its checkout as it found it.
		{"verifier committed", unchanged, verifierTurn(func(x *nativeRoleTurn) {
			x.After.Head = "6666666666666666666666666666666666666666"
		})},
		{"verifier edited", unchanged, verifierTurn(func(x *nativeRoleTurn) { x.After.Status = " M greeting.go" })},
		{"verifier unmeasured", unchanged, verifierTurn(func(x *nativeRoleTurn) {
			x.Before, x.After = nativeTree{}, nativeTree{}
		})},
		// Each participant answered done; the writer's return names a commit.
		{"writer blocked", returned, writerTurn(ret(
			`{"status":"blocked","summary":"Stuck.","commit":"` + nativeTraceCommit + `"}`))},
		{"writer named no commit", returned, writerTurn(ret(`{"status":"done","summary":"Committed."}`))},
		{"single stage return", returned, verifierTurn(ret(`{"status":"done","reason":"One test passed.","execution":"SUCCEEDED"}`))},
		{"verifier without status", returned, verifierTurn(ret(`{"reason":"TestGreeting passes."}`))},
		{"verifier malformed", returned, verifierTurn(ret(`"done"`))},
	} {
		if !slices.Contains(checks, tc.check) {
			t.Fatalf("%s: unknown check %s", tc.name, tc.check)
		}
		got := nativeRolesVerdict(tc.edit(t, nativeRolesTrace(t)))
		if !slices.ContainsFunc(got, func(c journeys.Check) bool { return c.Name == tc.check && !c.Pass }) {
			t.Errorf("%s: %s not rejected", tc.name, tc.check)
		}
	}
	for _, name := range []string{
		nativeRolesTurnEvent, nativeRolesStepsEvent, nativeRolesTaskEvent, nativeRolesResolvedEvent,
		nativeRolesCommitEvent,
	} {
		broken := policyEdit(func(e journeys.Event) bool { return e.Name == name },
			func(e *journeys.Event) { e.Data = []byte("{") })
		got := nativeRolesVerdict(broken(t, nativeRolesTrace(t)))
		if len(got) != len(checks) || slices.ContainsFunc(got, func(c journeys.Check) bool { return c.Pass }) {
			t.Errorf("undecodable %s accepted: %+v", name, got)
		}
	}
}

// nativeRolesRoute keeps the delivery world's setup, actor and cleanup and gives it its own routing case and verdict.
func TestNativeRolesRouteRegistersRoutingCase(t *testing.T) {
	t.Parallel()
	var ran []string
	sc := nativeRolesRoute(journeys.Scenario{
		Name: "delivery-proposal", Smoke: true, Groups: []string{"delivery", "routing"}, Required: []string{"released"},
		Setup:   func(context.Context, journeys.Recorder) error { ran = append(ran, "setup"); return nil },
		Actor:   func(context.Context, journeys.Recorder) error { ran = append(ran, "actor"); return nil },
		Verdict: func([]journeys.Event) []journeys.Check { return []journeys.Check{{Name: "released", Pass: true}} },
		Cleanup: func(context.Context) error { ran = append(ran, "cleanup"); return nil },
	})
	if sc.Name != "routing-native-roles" || sc.Smoke || sc.Sad || !slices.Equal(sc.Groups, []string{"routing"}) {
		t.Errorf("registered as %q smoke=%t sad=%t groups=%v", sc.Name, sc.Smoke, sc.Sad, sc.Groups)
	}
	if !slices.Equal(sc.Required, nativeRolesRequired()) {
		t.Errorf("required %v, want %v", sc.Required, nativeRolesRequired())
	}
	if sc.Setup == nil || sc.Actor == nil || sc.Verdict == nil || sc.Cleanup == nil {
		t.Fatal("incomplete case")
	}
	if sc.Setup(t.Context(), nil) != nil || sc.Actor(t.Context(), nil) != nil || sc.Cleanup(t.Context()) != nil ||
		!slices.Equal(ran, []string{"setup", "actor", "cleanup"}) {
		t.Errorf("world not carried: ran %v", ran)
	}
	if err := journeys.Verify(sc.Required, sc.Verdict(nativeRolesTrace(t))); err != nil {
		t.Errorf("correct trace: %v", err)
	}
	if journeys.Verify(sc.Required, sc.Verdict(nil)) == nil {
		t.Error("empty trace accepted")
	}
}

// legacyStartupOf reads the hooks a Codex launch enables, from argv as holderhost.codexArgs spells it.
func TestLegacyStartupOfReadsNativeHooks(t *testing.T) {
	t.Parallel()
	launch := func(readOnly bool) []string {
		sandbox, hooks := `sandbox_mode="danger-full-access"`, "features.hooks=true"
		if readOnly {
			sandbox, hooks = `sandbox_mode="read-only"`, "features.hooks=false"
		}
		args := []string{
			"app-server", "--stdio", "-c", "agents.enabled=false", "-c", "features.multi_agent_v2=false",
			"-c", "features.apps=false", "-c", "features.plugins=false", "-c", hooks, "-c", `approval_policy="never"`,
			"-c", sandbox, "-c", `mcp_servers.orrery.required=true`,
			"-c", `mcp_servers.orrery.default_tools_approval_mode="approve"`,
		}
		if !readOnly {
			args = append(args, "-c", nativeTraceHook, "-c", nativeTraceTrust)
		}
		return args
	}
	for _, tc := range []struct {
		name string
		args []string
		want legacyStartup
	}{
		{"writer", launch(false), legacyStartup{
			Sandbox: "danger-full-access", Approval: "never", MCP: true, Hooks: true, LanguageHook: true,
		}},
		{"read-only", launch(true), legacyStartup{Sandbox: "read-only", Approval: "never", MCP: true}},
		{"hooks overridden", append(launch(false), "-c", "features.hooks=false"), legacyStartup{
			Sandbox: "danger-full-access", Approval: "never", MCP: true, LanguageHook: true,
		}},
		{"other hook", append(launch(true), "-c", `hooks.PostToolUse=[{matcher="apply_patch",hooks=[]}]`),
			legacyStartup{Sandbox: "read-only", Approval: "never", MCP: true}},
	} {
		if got := legacyStartupOf(tc.args); got != tc.want {
			t.Errorf("%s: %+v, want %+v", tc.name, got, tc.want)
		}
	}
}

// nativeTurnOf edits the turns whose caller is step.
func nativeTurnOf(step string, f func(*nativeRoleTurn)) routeEdit {
	return editEvents(nativeRolesTurnEvent, func(x *nativeRoleTurn) {
		if x.Caller == step {
			f(x)
		}
	})
}

// nativeDropTurn removes the turns whose caller is step.
func nativeDropTurn(step string) routeEdit {
	return func(t *testing.T, events []journeys.Event) []journeys.Event {
		t.Helper()
		return slices.DeleteFunc(slices.Clone(events), func(e journeys.Event) bool {
			var x nativeRoleTurn
			return e.Name == nativeRolesTurnEvent && json.Unmarshal(e.Data, &x) == nil && x.Caller == step
		})
	}
}

// nativeRelaunch answers step's turn a second time from another process.
func nativeRelaunch(step string) routeEdit {
	return func(t *testing.T, events []journeys.Event) []journeys.Event {
		t.Helper()
		out := slices.Clone(events)
		for _, e := range events {
			var x nativeRoleTurn
			if e.Name != nativeRolesTurnEvent || json.Unmarshal(e.Data, &x) != nil || x.Caller != step {
				continue
			}
			x.Attempt = "process-29"
			e.Attempt, e.Data = x.Attempt, routeJSON(t, x)
			out = append(out, e)
		}
		return out
	}
}

// Construct a strict example independently of the production Codex adapter.
func nativeTraceSchema(t *testing.T, base string) json.RawMessage {
	t.Helper()
	var schema map[string]any
	if err := json.Unmarshal(policyUpkeep(t, base), &schema); err != nil {
		t.Fatal(err)
	}
	required, listed := schema["required"].([]any)
	properties, ok := schema["properties"].(map[string]any)
	if !listed || !ok {
		t.Fatal("missing required fields or properties")
	}
	for key, prop := range properties {
		if !slices.Contains(required, any(key)) {
			properties[key] = map[string]any{"anyOf": []any{prop, map[string]string{"type": "null"}}}
			required = append(required, key)
		}
	}
	schema["required"] = required
	return routeJSON(t, schema)
}
