package suite

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"

	"github.com/joshsymonds/orrery/internal/build"

	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/peer"
	"github.com/joshsymonds/orrery/internal/journeys/workflow"
	"github.com/joshsymonds/orrery/internal/roles"
)

// R6's stored pre-native writer and read-only verifier: the events the world records and the verdict that judges
// them. nativeRolesExpected names each participant role's pre-native model, which the world's role file stores on
// harness "claude", and the native model its routing.toml sends that model to.

// The events a native roles case records. Data is the JSON of the type beside each.
const (
	nativeRolesTurnEvent     = "native-turn"   // peer, nativeRoleTurn: one writer or verifier turn on Codex
	nativeRolesStepsEvent    = "native-steps"  // owner, []nativeStep: the participant steps as production stores them
	nativeRolesTaskEvent     = "native-task"   // director, nativeTask: change_get part=task task=T1
	nativeRolesResolvedEvent = "native-roles"  // observer, nativeResolution: the installed files through package roles
	nativeRolesCommitEvent   = "native-commit" // observer, nativeCommit: the writer's commit in the observer's repo
)

const (
	// nativeRolesVerifier is the read-only verifier role the delivery's proof runs under.
	nativeRolesVerifier = "verifier"
	// nativeRolesTask is the Plan's one task, whose stored writer selects the writer.
	nativeRolesTask = "T1"
)

// nativeRoleTurn is one writer or verifier turn as its Codex executable received and answered it. Startup is read
// from the launch argv by legacyStartupOf, Policy from the thread and turn the app-server was given, Before and After
// from the step's checkout around the scripted work, and Commands are every argv the participant ran.
type nativeRoleTurn struct {
	Attempt, Caller, Harness, Model string
	Startup                         legacyStartup
	Policy                          peer.Policy
	Before, After                   nativeTree
	Commands                        []legacyCommand
	Return                          json.RawMessage
}

// nativeTree is a checkout's `git rev-parse HEAD` and `git status --porcelain`.
type nativeTree struct{ Head, Status string }

// nativeStep is one participant step as Epics.Get stores it, or step_status where a step is not listed.
type nativeStep struct {
	ID, Agent string
	ReadOnly  bool
}

// nativeTask is the Plan's task as change_get part=task returns it.
type nativeTask struct{ ID, Writer, PlannedWriter, Base string }

// nativeResolution is the world's installed role file read by roles.ReadFile, holding at least the implementer and
// the verifier, and the Writer of roles.ReadRouting.
type nativeResolution struct {
	Roles  []nativeRole
	Writer string
}

// nativeRole is one role of the role file, with RoutedHarness and RoutedModel from Routing.Route(Harness, Model).
type nativeRole struct {
	Name, Harness, Model, WriterGuide string
	Allow, Deny                       []string
	RoutedHarness, RoutedModel        string
}

// nativeCommit is the writer's returned commit in the observer's own repository: its `git rev-parse COMMIT^` and
// `git diff --name-only PARENT COMMIT`.
type nativeCommit struct {
	Commit, Parent string
	Files          []string
}

// nativeExpect is what one participant role is expected to be: its pre-native model, the native model routing sends
// it to, whether it is the writable writer, and the startup and thread policy production launches it with.
type nativeExpect struct {
	model, native string
	writer        bool
	startup       legacyStartup
	policy        peer.Policy
}

// nativeRolesExpected is keyed by role name. The writer runs writable with hooks and the language hook; the verifier
// runs read-only without hooks. Neither configures effort, an allow list or a denial.
func nativeRolesExpected() map[string]nativeExpect {
	orrery := []string{"orrery"}
	return map[string]nativeExpect{
		workflow.Writer: {
			model: "chatgpt/fixture-" + workflow.Writer, native: "gpt-fixture-" + workflow.Writer, writer: true,
			startup: legacyStartup{
				Sandbox: "danger-full-access", Approval: "never", MCP: true, Hooks: true, LanguageHook: true,
			},
			policy: peer.Policy{Sandbox: "dangerFullAccess", Approval: "never", MCP: orrery, ShellTool: true},
		},
		nativeRolesVerifier: {
			model: "chatgpt/fixture-" + nativeRolesVerifier, native: "gpt-fixture-" + nativeRolesVerifier,
			startup: legacyStartup{Sandbox: "read-only", Approval: "never", MCP: true},
			policy:  peer.Policy{Sandbox: "readOnly", Approval: "never", MCP: orrery, ShellTool: true},
		},
	}
}

// nativeRolesRoute keeps the delivery world's setup, actor and cleanup and gives it its own name, routing group,
// required checks and verdict.
func nativeRolesRoute(delivered journeys.Scenario) journeys.Scenario {
	sc := delivered
	sc.Name, sc.Smoke, sc.Sad = "routing-native-roles", false, false
	sc.Groups, sc.Required, sc.Verdict = []string{"routing"}, nativeRolesRequired(), nativeRolesVerdict
	return sc
}

// nativeRolesJudge is one required check and how an observed trace passes it.
type nativeRolesJudge struct {
	name string
	pass func(nativeRolesView) bool
}

func nativeRolesJudges() []nativeRolesJudge {
	return []nativeRolesJudge{
		{"native-roles", nativeRolesView.resolved},
		{"native-writer-stored", nativeRolesView.stored},
		{"native-launch", nativeRolesView.launched},
		{"native-startup", nativeRolesView.started},
		{"native-policy", nativeRolesView.policied},
		{"native-writer-commit", nativeRolesView.committed},
		{"native-verifier-unchanged", nativeRolesView.unchanged},
		{"native-return", nativeRolesView.returned},
		{"native-schema", nativeRolesView.schemas},
		{"native-reads", nativeRolesView.reads},
	}
}

func nativeRolesRequired() []string {
	judges := nativeRolesJudges()
	names := make([]string, 0, len(judges))
	for _, j := range judges {
		names = append(names, j.name)
	}
	return names
}

// nativeRolesVerdict judges a native roles trace. Any undecodable fact fails every check.
func nativeRolesVerdict(events []journeys.Event) []journeys.Check {
	v := nativeRolesObserve(events)
	judges := nativeRolesJudges()
	checks := make([]journeys.Check, 0, len(judges))
	for _, j := range judges {
		checks = append(checks, journeys.Check{Name: j.name, Pass: !v.broken && j.pass(v)})
	}
	return checks
}

// nativeRolesView is what a native roles case observed; broken is set when any of its events does not decode.
type nativeRolesView struct {
	starts      []string
	turns       []nativeRoleTurn
	steps       [][]nativeStep
	tasks       []nativeTask
	resolutions []nativeResolution
	commits     []nativeCommit
	broken      bool
}

func nativeRolesObserve(events []journeys.Event) nativeRolesView {
	var v nativeRolesView
	for _, e := range events {
		var err error
		switch {
		case e.Source == "peer" && e.Kind == journeys.Process && e.Name == "model" && e.Phase == "start" &&
			e.Harness == roles.HarnessCodex:
			// Codex only learns the routed model after startup. Join by process attempt.
			v.starts = append(v.starts, e.Attempt)
		case e.Source == "peer" && e.Name == nativeRolesTurnEvent:
			err = routeAppend(e.Data, &v.turns)
		case e.Source == "owner" && e.Name == nativeRolesStepsEvent:
			err = routeAppend(e.Data, &v.steps)
		case e.Source == "director" && e.Name == nativeRolesTaskEvent:
			err = routeAppend(e.Data, &v.tasks)
		case e.Source == "observer" && e.Name == nativeRolesResolvedEvent:
			err = routeAppend(e.Data, &v.resolutions)
		case e.Source == "observer" && e.Name == nativeRolesCommitEvent:
			err = routeAppend(e.Data, &v.commits)
		}
		if err != nil {
			v.broken = true
		}
	}
	return v
}

// step returns the stored step called id from the one steps event.
func (v nativeRolesView) step(id string) (nativeStep, bool) {
	if len(v.steps) != 1 || id == "" {
		return nativeStep{}, false
	}
	i := slices.IndexFunc(v.steps[0], func(s nativeStep) bool { return s.ID == id })
	if i < 0 {
		return nativeStep{}, false
	}
	return v.steps[0][i], true
}

// role joins x to the stored step its Caller ran under and returns what that step's agent is expected to be.
func (v nativeRolesView) role(x nativeRoleTurn) (nativeStep, nativeExpect, bool) {
	s, stored := v.step(x.Caller)
	e, known := nativeRolesExpected()[s.Agent]
	return s, e, stored && known
}

// turnsOf returns the turns that ran under a stored step of agent.
func (v nativeRolesView) turnsOf(agent string) []nativeRoleTurn {
	var turns []nativeRoleTurn
	for _, x := range v.turns {
		if s, stored := v.step(x.Caller); stored && s.Agent == agent {
			turns = append(turns, x)
		}
	}
	return turns
}

// everyTurn reports whether there is a turn and each one ran under a participant step and satisfies ok.
func (v nativeRolesView) everyTurn(ok func(nativeRoleTurn, nativeExpect) bool) bool {
	return len(v.turns) > 0 && !slices.ContainsFunc(v.turns, func(x nativeRoleTurn) bool {
		_, e, known := v.role(x)
		return !known || !ok(x, e)
	})
}

// resolved reports whether the installed role file holds each participant role once in the pre-native form and
// routing sends it to its native model without choosing the writer.
func (v nativeRolesView) resolved() bool {
	if len(v.resolutions) != 1 || v.resolutions[0].Writer != "" {
		return false
	}
	for name, e := range nativeRolesExpected() {
		var found []nativeRole
		for _, r := range v.resolutions[0].Roles {
			if r.Name == name {
				found = append(found, r)
			}
		}
		if len(found) != 1 {
			return false
		}
		r := found[0]
		if r.Harness != roles.HarnessClaude || r.Model != e.model || len(r.Allow) > 0 || len(r.Deny) > 0 ||
			(r.WriterGuide != "") != e.writer || r.RoutedHarness != roles.HarnessCodex || r.RoutedModel != e.native {
			return false
		}
	}
	return true
}

// stored reports whether the task stores the writer the planner chose and a turn ran under a step of that writer.
func (v nativeRolesView) stored() bool {
	if len(v.tasks) != 1 {
		return false
	}
	t := v.tasks[0]
	return t.ID == nativeRolesTask && t.Writer == workflow.Writer && t.PlannedWriter == t.Writer &&
		len(v.turnsOf(t.Writer)) > 0
}

// launched reports whether one writer turn and one integrated verifier turn ran, each once from its own process under
// its own stored step, on native Codex and its role's routed model, with only the writer's step writable.
func (v nativeRolesView) launched() bool {
	if len(v.starts) != 2 || len(v.steps) != 1 || len(v.steps[0]) != 2 ||
		len(v.turnsOf(workflow.Writer)) != 1 || len(v.turnsOf(nativeRolesVerifier)) != 1 {
		return false
	}
	callers := make(map[string]bool, len(v.turns))
	attempts := make(map[string]bool, len(v.turns))
	for _, x := range v.turns {
		s, e, known := v.role(x)
		if !known || x.Attempt == "" || !slices.Contains(v.starts, x.Attempt) ||
			callers[x.Caller] || attempts[x.Attempt] || s.ReadOnly == e.writer ||
			x.Harness != roles.HarnessCodex || x.Model != e.native {
			return false
		}
		callers[x.Caller], attempts[x.Attempt] = true, true
	}
	return true
}

func (v nativeRolesView) started() bool {
	return v.everyTurn(func(x nativeRoleTurn, e nativeExpect) bool { return x.Startup == e.startup })
}

func (v nativeRolesView) policied() bool {
	return v.everyTurn(func(x nativeRoleTurn, e nativeExpect) bool { return routePolicy(x.Policy, e.policy) })
}

// committed reports whether the writer, starting on the task's stored base, ran git commit without a failed command,
// left a clean checkout at a new HEAD and returned that commit, and the observer sees it as the task's files on the
// base.
func (v nativeRolesView) committed() bool {
	writers := v.turnsOf(workflow.Writer)
	if len(writers) != 1 || len(v.tasks) != 1 || len(v.commits) != 1 {
		return false
	}
	w, base, c := writers[0], v.tasks[0].Base, v.commits[0]
	ret, ok := nativeReturnOf(w.Return)
	files := []string{workflow.GreetingFile, workflow.TestFile}
	return ok && base != "" && w.Before.Head == base && w.After.Head != base && w.After.Status == "" &&
		ret.Commit == w.After.Head && c.Commit == ret.Commit && c.Parent == base &&
		slices.Equal(slices.Sorted(slices.Values(c.Files)), slices.Sorted(slices.Values(files))) &&
		nativeCommitted(w.Commands)
}

// unchanged reports whether every verifier measured a clean checkout and left it at the same HEAD, still clean.
func (v nativeRolesView) unchanged() bool {
	verifiers := v.turnsOf(nativeRolesVerifier)
	return len(verifiers) > 0 && !slices.ContainsFunc(verifiers, func(x nativeRoleTurn) bool {
		return x.Before.Head == "" || x.Before.Status != "" || x.After != x.Before
	})
}

// returned reports whether every participant returned done, the writer naming a commit.
func (v nativeRolesView) returned() bool {
	return v.everyTurn(func(x nativeRoleTurn, e nativeExpect) bool {
		ret, ok := nativeReturnOf(x.Return)
		if !ok || ret.Status != "done" {
			return false
		}
		if e.writer {
			return ret.Commit != ""
		}
		var review ordinaryReturn
		if json.Unmarshal(x.Return, &review) != nil || review.Reason == "" ||
			len(review.Claims) != len(ordinaryObligations()) || len(review.Challenges) == 0 {
			return false
		}
		for i, claim := range review.Claims {
			if claim.Index != i+1 || claim.Action != "SUCCEEDED" || claim.Execution != "SUCCEEDED" ||
				claim.Assertion != "SUCCEEDED" || len(claim.ReviewUncertainties) > 0 {
				return false
			}
		}
		return !slices.ContainsFunc(review.Challenges, func(c ordinaryChallenge) bool { return c.Blocking })
	})
}

// nativeReturn is the part of a participant's structured return the verdict reads.
type nativeReturn struct {
	Status string `json:"status"`
	Commit string `json:"commit"`
}

func nativeReturnOf(raw json.RawMessage) (nativeReturn, bool) {
	var ret nativeReturn
	err := json.Unmarshal(raw, &ret)
	return ret, err == nil
}

// nativeCommitted reports whether the writer ran git commit and none of its commands failed.
func nativeCommitted(commands []legacyCommand) bool {
	return slices.ContainsFunc(commands, func(c legacyCommand) bool {
		return len(c.Argv) > 1 && c.Argv[0] == "git" && c.Argv[1] == "commit"
	}) && !slices.ContainsFunc(commands, func(c legacyCommand) bool { return c.Failed })
}

func (v nativeRolesView) schemas() bool {
	return v.everyTurn(func(x nativeRoleTurn, e nativeExpect) bool {
		if e.writer {
			return strictOffer(x.Policy.Schema, build.ImplementerSchema)
		}
		// The integrated reviewer must receive both claim verdicts and independent challenges.
		return strictOffer(x.Policy.Schema, `{
            "required":["status","reason","claims","challenges"],
            "properties":{"status":{"type":"string","enum":["done"]},"reason":{"type":"string"},
                          "claims":{"type":"array"},"challenges":{"type":"array"}}
        }`)
	})
}

func (v nativeRolesView) reads() bool {
	return v.everyTurn(func(x nativeRoleTurn, e nativeExpect) bool {
		if e.writer {
			return true
		}
		var proof, diff bool
		for _, cmd := range x.Commands {
			if cmd.Failed || len(cmd.Argv) == 0 ||
				!verifierRead(
					journeys.Event{Name: filepath.Base(cmd.Argv[0]), Data: []byte(strings.Join(cmd.Argv, "\x00"))},
				) {
				return false
			}
			proof = proof || cmd.Argv[0] == "/bin/orrery"
			diff = diff || cmd.Argv[0] == "git" && cmd.Argv[1] == "diff" && cmd.Argv[5] == x.Before.Head
		}
		return proof && diff
	})
}
