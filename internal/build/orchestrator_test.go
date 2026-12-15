package build

import (
	"encoding/json"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/google/jsonschema-go/jsonschema"

	"github.com/joshsymonds/orrery/internal/roles"
	"github.com/joshsymonds/orrery/internal/store"
)

// orchImplStep is the id of the implementer step whose request the orchestrate tests decide.
const orchImplStep = "impl-step"

// orchReturned is the implementer step that ended returned blocked, which the orchestrate tests decide.
func orchReturned() *store.StepRow {
	return &store.StepRow{
		ID: orchImplStep, End: endReturned, Status: "needs_context",
		Result: `{"status":"needs_context","summary":"the spec is short",` +
			`"declared_files":[{"path":"b.go","reason":"the spec needs it"}]}`,
	}
}

// orchBuild is task 3's build at orchestrate on the implementer step orchImplStep, with decisions made.
func orchBuild(decisions int64) store.TaskBuild {
	return store.TaskBuild{
		Stage: StageOrchestrate, Base: decideBranch, Attempt: 1, Rerun: 2, Step: orchImplStep, RedRun: "red-run",
		Decisions: decisions,
	}
}

// handOffFor returns the park reason a fail decision of the return ret, made on view, hands the task to the planner with.
func handOffFor(view View, ret string) string {
	parsed, _ := parseOrchestratorReturn(ret)
	return handOffText(view, parsed)
}

// orchView returns the view of task 3, owning a.go, at orchestrate with decisions made, whose orchestrator step is step,
// among peers.
func orchView(decisions int64, step *store.StepRow, peers ...Peer) View {
	task := store.ChangeTask{Seq: 3, Files: []string{"a.go"}, Status: taskOpen, Build: orchBuild(decisions)}
	return View{
		Epic: decideEpic, Task: task, Step: step, Returned: orchReturned(),
		Peers: append([]Peer{{Task: task, State: Pending}}, peers...),
	}
}

// orchDone returns the orchestrator's step ended done with the return ret.
func orchDone(ret string) *store.StepRow {
	return &store.StepRow{ID: "orch-step", End: endDone, Status: statusDone, Result: ret}
}

// orchKey returns the decision key of the orchestrator return ret carried out on view.
func orchKey(t *testing.T, view View, ret string) string {
	t.Helper()
	parsed, ok := parseOrchestratorReturn(ret)
	if !ok {
		t.Fatalf("return %s does not decode", ret)
	}
	return decisionKey(view, parsed)
}

// openPeer returns open task seq owning files, at implement.
func openPeer(seq int64, files ...string) Peer {
	return Peer{
		Task: store.ChangeTask{
			Seq:    seq,
			Status: taskOpen,
			Files:  files,
			Build:  store.TaskBuild{Stage: StageImplement},
		},
		State: Pending,
	}
}

// acceptedPeer returns accepted task seq, pending integration, whose change touched changed.
func acceptedPeer(seq int64, changed ...string) Peer {
	return Peer{Task: store.ChangeTask{Seq: seq, Status: taskDone, Files: changed}, State: Pending, Changed: changed}
}

// emptyVersion returns the version of a return that changes nothing: every field the schema requires, empty.
func emptyVersion() map[string]any {
	return map[string]any{
		"changed": []string{}, "deliverable": "", "files": []string{}, "remove": []string{}, "test_changes": []string{},
		"gate": "", "evidence": map[string]any{
			"capture": []string{}, "limit": 0, "artifacts": []string{}, "supplied": []string{}, "conclusion": "",
			"judge": "", "kind": "", "tests": []string{},
		},
	}
}

// versionWith returns the version emptyVersion gives, with the fields given set.
func versionWith(fields map[string]any) map[string]any {
	version := emptyVersion()
	maps.Copy(version, fields)
	return version
}

// filesVersion returns a version that adds files to the task: it changes files, and names them.
func filesVersion(files ...string) map[string]any {
	return versionWith(map[string]any{"changed": []string{"files"}, "files": files})
}

// orchReturn renders an orchestrator return with every field the schema requires, from the fields given.
func orchReturn(t *testing.T, fields map[string]any) string {
	t.Helper()
	ret := map[string]any{
		"status": "done", "evidence": "a.go:3 calls b", "decision": "", "version": emptyVersion(),
		"writer": "", "after_tasks": []int64{}, "failure": "", "needs_files": []string{}, "reason": "the code says so",
		"question": map[string]any{
			"label": "", "text": "", "choices": []any{}, "recommended": "", "why": "", "confidence": "",
			"catastrophe": "",
		},
	}
	for key, value := range fields {
		ret[key] = value
	}
	if decision, _ := ret["decision"].(string); (decision == decisionRerun || decision == decisionGrant ||
		decision == decisionReBrief) && ret["writer"] == "" {
		ret["writer"] = writerImplementer
	}
	data, err := json.Marshal(ret)
	if err != nil {
		t.Fatalf("encode return: %v", err)
	}
	return string(data)
}

// askQuestion is a question an ask may put to the owner.
func askQuestion() map[string]any {
	return map[string]any{
		"label": "capture-broken", "text": "R1's capture exits 2 as written", "recommended": "edit",
		"choices":    []map[string]string{{"id": "edit", "does": "edit the contract"}, {"id": "end", "does": "end it"}},
		"why":        "nothing in the epic can change the capture",
		"confidence": "high", "catastrophe": "contract-cannot-hold",
	}
}

func TestOrchestratorSchemaAcceptsEachDecisionAndUsesTheEngineSubset(t *testing.T) {
	t.Parallel()
	var schema jsonschema.Schema
	if err := json.Unmarshal([]byte(OrchestratorSchema), &schema); err != nil {
		t.Fatalf("OrchestratorSchema is not a schema: %v", err)
	}
	resolved, err := schema.Resolve(nil)
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	for _, ret := range []string{
		orchReturn(t, map[string]any{"decision": "rerun", "writer": recoveryProfile}),
		orchReturn(t, map[string]any{
			"decision": "rerun", "after_tasks": []int64{2},
			"version": versionWith(map[string]any{"changed": []string{"gate"}, "gate": "check"}),
		}),
		orchReturn(t, map[string]any{"decision": "grant", "version": filesVersion("b.go")}),
		orchReturn(t, map[string]any{"decision": "re_brief", "version": versionWith(map[string]any{
			"changed": []string{"files"}, "files": []string{"c.go"}, "remove": []string{"a.go"},
		})}),
		orchReturn(t, map[string]any{"decision": "fail", "failure": "f", "needs_files": []string{"b.go"}}),
		orchReturn(t, map[string]any{"decision": "ask", "question": askQuestion()}),
		orchReturn(t, map[string]any{"status": "blocked"}),
	} {
		var instance any
		if err := json.Unmarshal([]byte(ret), &instance); err != nil {
			t.Fatal(err)
		}
		if err := resolved.Validate(instance); err != nil {
			t.Errorf("schema refused %s: %v", ret, err)
		}
	}
	if strings.Contains(OrchestratorSchema, "anyOf") || strings.Contains(OrchestratorSchema, "oneOf") {
		t.Error("schema uses a keyword outside the engine's subset")
	}
}

func TestOrchestratorDecidesAgainstTheOwnersBaseline(t *testing.T) {
	t.Parallel()
	for _, phrase := range []string{
		"2026-12-12", "plan_get", "ownerBody", "pendingSeq", "plan_decide", "cumulative",
		"first safe use", "afterRelease", "parallel",
		"meaningfully changed or threatened", "wildly out of scope", "plan set to acceptedPlan and no version",
		`{"id":"repo/ui"}`, "plan_decide revise", "updated Change specification", "neither change_amend nor amend_evidence",
	} {
		if !strings.Contains(OrchestratorRole, phrase) {
			t.Errorf("missing %q", phrase)
		}
	}
	question := askQuestion()
	question["catastrophe"] = "The only available implementation drops offline access promised by R3."
	raw := orchReturn(t, map[string]any{"decision": "ask", "question": question})
	var schema jsonschema.Schema
	if err := json.Unmarshal([]byte(OrchestratorSchema), &schema); err != nil {
		t.Fatal(err)
	}
	resolved, err := schema.Resolve(nil)
	if err != nil {
		t.Fatal(err)
	}
	var instance any
	if err := json.Unmarshal([]byte(raw), &instance); err != nil {
		t.Fatal(err)
	}
	if err := resolved.Validate(instance); err != nil {
		t.Fatal(err)
	}
	check := OrchestratorCheck(store.ChangeTask{}, nil, recoveryRoles())
	if got := check(t.Context(), json.RawMessage(raw)); len(got) != 0 {
		t.Fatal(got)
	}
	question["catastrophe"] = " "
	blank := orchReturn(t, map[string]any{"decision": "ask", "question": question})
	if got := check(t.Context(), json.RawMessage(blank)); len(got) != 1 || got[0] != "question.catastrophe: empty" {
		t.Fatal(got)
	}
}

func TestOrchestratorCheckShape(t *testing.T) {
	t.Parallel()
	task := store.ChangeTask{Seq: 3, Files: []string{"a.go"}, Status: taskOpen}
	check := OrchestratorCheck(task, []Peer{{Task: task}}, recoveryRoles())
	cases := []struct {
		name string
		ret  string
		want []string
	}{
		{
			"a rerun changing its deliverable and a reason passes",
			orchReturn(t, map[string]any{"decision": "rerun", "version": versionWith(map[string]any{
				"changed": []string{"deliverable"}, "deliverable": "d",
			})}),
			nil,
		},
		{
			"a rerun naming files and a failure is refused per field",
			orchReturn(t, map[string]any{"decision": "rerun", "version": filesVersion("b.go"), "failure": "f"}),
			[]string{"version.changed: files named on a rerun", "failure: not empty on rerun"},
		},
		{
			"a rerun adding files its changed list does not name is refused",
			orchReturn(t, map[string]any{"decision": "rerun", "version": versionWith(map[string]any{
				"files": []string{"b.go"},
			})}),
			[]string{"version.files: not empty when changed does not name it"},
		},
		{
			"a rerun choosing an eligible profile passes",
			orchReturn(t, map[string]any{"decision": "rerun", "writer": recoveryProfile}),
			nil,
		},
		{
			"a rerun naming a decision role is refused",
			orchReturn(t, map[string]any{"decision": "rerun", "writer": "planner"}),
			[]string{`writer: role "planner" is not a writer profile`},
		},
		{
			"a fail with a version and after_tasks is refused",
			orchReturn(t, map[string]any{
				"decision": "fail", "failure": "f", "after_tasks": []int64{2},
				"version": versionWith(map[string]any{"changed": []string{"gate"}, "gate": "check"}),
			}),
			[]string{"version: not empty on fail", "after_tasks: not empty on fail"},
		},
		{
			"a fail with no failure is refused",
			orchReturn(t, map[string]any{"decision": "fail"}),
			[]string{"failure: empty"},
		},
		{
			"an ask with no catastrophe and one choice is refused",
			orchReturn(t, map[string]any{"decision": "ask", "question": map[string]any{
				"label": "q", "text": "t", "choices": []map[string]string{{"id": "a", "does": "d"}},
				"recommended": "a", "why": "w", "confidence": "low", "catastrophe": "",
			}}),
			[]string{
				"question.catastrophe: empty",
				"question.choices: fewer than two choices",
			},
		},
		{
			"an ask offering other is refused",
			orchReturn(t, map[string]any{"decision": "ask", "question": map[string]any{
				"label": "q", "text": "t", "recommended": "a", "why": "w", "confidence": "low",
				"catastrophe": "cannot-proceed",
				"choices":     []map[string]string{{"id": "a", "does": "d"}, {"id": "other", "does": "d"}},
			}}),
			[]string{"question.choices[1].id: other is offered by orrery"},
		},
		{"a full ask passes", orchReturn(t, map[string]any{"decision": "ask", "question": askQuestion()}), nil},
		{
			"a done return with no decision and no reason is refused",
			orchReturn(t, map[string]any{"reason": ""}),
			[]string{"reason: empty", "decision: empty on a done return"},
		},
		{
			"a blocked return naming a decision is refused",
			orchReturn(t, map[string]any{"status": "blocked", "decision": "rerun"}),
			[]string{"decision: not empty on a blocked return"},
		},
		{"a blocked return with evidence passes", orchReturn(t, map[string]any{"status": "blocked"}), nil},
		{"a return that does not decode is refused", `{"status":7}`, nil},
	}
	for _, tc := range cases {
		got := check(t.Context(), json.RawMessage(tc.ret))
		if tc.name == "a return that does not decode is refused" {
			if len(got) != 1 || !strings.HasPrefix(got[0], "orchestrator return: ") {
				t.Errorf("%s: check = %q, want one decode refusal", tc.name, got)
			}
			continue
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s: check = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestOrchestratorCheckRefusesStateTheEngineCannotCarryOut(t *testing.T) {
	t.Parallel()
	task := store.ChangeTask{Seq: 3, Files: []string{"a.go"}, Status: taskOpen}
	failed := Peer{Task: store.ChangeTask{Seq: 6, Status: "failed"}, State: Lost, Why: "failed"}
	integrated := Peer{Task: store.ChangeTask{Seq: 7, Status: taskDone}, State: Integrated, Composed: "c7"}
	waiter := openPeer(8, "w.go")
	waiter.Task.Build.Held, waiter.Task.Build.After = HeldWaiting, "3"
	chained := openPeer(9, "x.go")
	chained.Task.Build.Held, chained.Task.Build.After = HeldWaiting, "8"
	stale := openPeer(10, "y.go")
	stale.Task.Build.After = "3"
	peers := []Peer{
		{Task: task}, openPeer(4, "owned.go"), acceptedPeer(5, "changed.go"), failed, integrated, waiter, chained,
		stale,
	}
	check := OrchestratorCheck(task, peers, recoveryRoles())
	cases := []struct {
		name string
		ret  map[string]any
		want []string
	}{
		{
			"after_tasks naming this task, no task, a failed and one twice; an integrated task is accepted",
			map[string]any{"decision": "rerun", "after_tasks": []int64{3, 42, 6, 7, 4, 4}},
			[]string{
				"after_tasks[0]: T3 is this task",
				"after_tasks[1]: T42 is not a task of this epic",
				"after_tasks[2]: T6 is neither open nor accepted and waiting to be integrated",
				"after_tasks[5]: T4 is named twice",
			},
		},
		{
			"after_tasks that wait on this task directly or through another are a cycle",
			map[string]any{"decision": "rerun", "after_tasks": []int64{8, 9}},
			[]string{"after_tasks[0]: T8 waits on this task", "after_tasks[1]: T9 waits on this task"},
		},
		{
			"a task that once waited on this task but waits no longer is no cycle",
			map[string]any{"decision": "rerun", "after_tasks": []int64{10}},
			nil,
		},
		{
			"open and accepted pending tasks may be waited for",
			map[string]any{"decision": "rerun", "after_tasks": []int64{4, 5}},
			nil,
		},
		{
			"a grant of a refused path, the task's own file, a held file and one named twice",
			map[string]any{"decision": "grant", "version": filesVersion(
				".git/config", "a.go", "owned.go", "changed.go", "free.go", "free.go",
			)},
			[]string{
				"version.files[0]: .git/config is refused: inside a .git directory",
				"version.files[1]: a.go is already one of the task's files",
				"version.files[5]: free.go is named twice",
			},
		},
		{
			"a grant of held files behind their holders passes",
			map[string]any{
				"decision": "grant", "version": filesVersion("owned.go", "changed.go", "free.go"),
				"after_tasks": []int64{4, 5},
			},
			nil,
		},
		{
			"a fail is not checked against state",
			map[string]any{"decision": "fail", "failure": "f", "needs_files": []string{"owned.go"}},
			nil,
		},
	}
	for _, tc := range cases {
		if got := check(t.Context(), json.RawMessage(orchReturn(t, tc.ret))); !slices.Equal(got, tc.want) {
			t.Errorf("%s: check = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestDecideRoutesRequestsToTheOrchestrator(t *testing.T) {
	t.Parallel()
	implement := store.TaskBuild{
		Stage: StageImplement, Base: decideBranch, Attempt: 1, Rerun: 1, Step: orchImplStep,
		RedRun: "red-run", NoVerdicts: withSeen("", "impl-step-0", "earlier-key"),
	}
	orchestrating := implement
	orchestrating.Stage = StageOrchestrate
	orchestrating.NoVerdicts = ""
	ownedOnly := &store.StepRow{
		ID:     orchImplStep,
		End:    endChecksFailed,
		Reason: "owned: b.go is not owned",
		Checks: []store.StepCheck{
			{Round: 3, Name: "gate", OK: false},
			{Round: 4, Name: "head", OK: true}, {Round: 4, Name: "clean", OK: true},
			{Round: 4, Name: checkOwned, OK: false, Detail: "b.go is not owned"},
		},
	}
	ownedAndClean := &store.StepRow{
		ID:     orchImplStep,
		End:    endChecksFailed,
		Reason: "owned; clean",
		Checks: []store.StepCheck{
			{Round: 4, Name: "clean", OK: false}, {Round: 4, Name: checkOwned, OK: false},
		},
	}
	const spentBothFailure = "checks_failed: owned; clean"
	decidedThrice := implement
	decidedThrice.Decisions = 3
	orchestratingAgain := decidedThrice
	orchestratingAgain.Stage = StageOrchestrate
	orchestratingAgain.NoVerdicts = ""
	runDecideCases(t, Decide, []decideCase{
		{
			name: "blocked moves to orchestrate",
			view: View{Epic: decideEpic, Task: store.ChangeTask{Seq: 3, Build: implement}, Step: &store.StepRow{
				ID: orchImplStep, End: endReturned, Status: "blocked", Result: `{"status":"blocked","summary":"s"}`,
			}},
			want: Action{Kind: ActMove, Next: orchestrating},
		},
		{
			name: "checks_failed whose last round failed only owned moves to orchestrate",
			view: View{Epic: decideEpic, Task: store.ChangeTask{Seq: 3, Build: implement}, Step: ownedOnly},
			want: Action{Kind: ActMove, Next: orchestrating},
		},
		{
			name: "checks_failed failing owned and another check spends the attempt",
			view: View{Epic: decideEpic, Task: store.ChangeTask{Seq: 3, Build: implement}, Step: ownedAndClean},
			want: Action{Kind: ActFail, Reason: spentBothFailure},
		},
		{
			name: "checks_failed failing only owned after three decisions moves to orchestrate for a fourth",
			view: View{Epic: decideEpic, Task: store.ChangeTask{Seq: 3, Build: decidedThrice}, Step: ownedOnly},
			want: Action{Kind: ActMove, Next: orchestratingAgain},
		},
	})
}

func TestDecideOrchestrate(t *testing.T) {
	t.Parallel()
	rerun := orchBuild(0)
	rerun.Stage, rerun.Rerun, rerun.Step, rerun.Decisions = StageImplement, 3, "", 1
	rerun.Failure = "returned needs_context: the spec is short; the orchestrator granted none"
	grantedRerun := rerun
	grantedRerun.Failure = "returned needs_context: the spec is short; the orchestrator granted b.go"
	waiting := rerun
	waiting.Held, waiting.After = HeldWaiting, "4,5"
	waitingOnFour := rerun
	waitingOnFour.Held, waitingOnFour.After = HeldWaiting, "4"
	asked := orchBuild(0)
	asked.Held, asked.Decisions = HeldAsked, 1
	restarted := orchBuild(1)
	restarted.Rerun = 3
	stopped := orchBuild(1)
	stopped.Held = HeldStopped
	deliverable := "The thing holds: thing.go:3 names the field."
	rerunRet := orchReturn(t, map[string]any{"decision": "rerun", "version": versionWith(map[string]any{
		"changed": []string{"deliverable"}, "deliverable": deliverable,
	})})
	waitRet := orchReturn(t, map[string]any{"decision": "rerun", "after_tasks": []int64{4, 5}})
	grantRet := orchReturn(t, map[string]any{"decision": "grant", "version": filesVersion("b.go")})
	nothing := store.TaskVersionInput{
		Source: store.SourceOrchestrator, Step: "orch-step", Reason: "the code says so", Files: []string{},
		Remove: []string{},
	}
	redone := nothing
	redone.Deliverable = &deliverable
	granted := nothing
	granted.Files = []string{"b.go"}
	failRet := orchReturn(t, map[string]any{
		"decision": "fail", "failure": "The task's files cannot hold its deliverable.", "needs_files": []string{"b.go"},
	})
	askRet := orchReturn(t, map[string]any{"decision": "ask", "question": askQuestion()})
	cycleRet := orchReturn(t, map[string]any{"decision": "rerun", "after_tasks": []int64{8}})
	waiter := openPeer(8)
	waiter.Task.Build.Held, waiter.Task.Build.After = HeldWaiting, "3"
	question := store.EpicQuestionInput{
		Label: "capture-broken", Text: "T3 (contract-cannot-hold): R1's capture exits 2 as written",
		Choices:     []store.EpicChoice{{ID: "edit", Does: "edit the contract"}, {ID: "end", Does: "end it"}},
		Recommended: "edit", Why: "nothing in the epic can change the capture", Confidence: "high",
	}
	integratedFour := Peer{Task: store.ChangeTask{Seq: 4, Status: taskDone}, State: Integrated, Composed: "c4"}
	waitFourRet := orchReturn(t, map[string]any{"decision": "rerun", "after_tasks": []int64{4}})
	rerun.Decided = withSeen("", "T3-request-1", orchKey(t, orchView(0, orchDone(rerunRet)), rerunRet))
	waiting.Decided = withSeen("", "T3-request-1", orchKey(t, orchView(0, orchDone(waitRet)), waitRet))
	grantedRerun.Decided = withSeen("", "T3-request-1", orchKey(t, orchView(0, orchDone(grantRet)), grantRet))
	waitingOnFour.Decided = withSeen("", "T3-request-1",
		orchKey(t, orchView(0, orchDone(waitFourRet)), waitFourRet))
	// noDecision returns the build an orchestrator step of view that decided nothing, ending end or refused for
	// refusals, reruns the orchestrator with: the unit's next rerun, with the end's key added.
	noDecision := func(view View, end string, refusals ...string) store.TaskBuild {
		next := view.Task.Build
		next.Rerun++
		next.NoVerdicts = withSeen(next.NoVerdicts, view.Step.ID, orchestratorNoDecisionKey(view, end, refusals))
		return next
	}
	cycled := orchView(0, orchDone(cycleRet), waiter)
	lostWait := orchView(0, orchDone(orchReturn(t, map[string]any{
		"decision": "rerun", "after_tasks": []int64{4},
	})), Peer{Task: store.ChangeTask{Seq: 4, Status: taskFailed}, State: Lost, Why: "failed"})
	undecodable := orchView(0, orchDone("not json"))
	failedStep := orchView(0, &store.StepRow{ID: "orch-step", End: "failed", Reason: "claude exited"})
	failedAgain := orchView(0, &store.StepRow{ID: "orch-step-2", End: "failed", Reason: "claude exited again"})
	failedAgain.Task.Build = noDecision(failedStep, "failed")
	silentAfter := orchView(0, &store.StepRow{ID: "orch-step-2", End: "silent", Reason: "no event for ten minutes"})
	silentAfter.Task.Build = noDecision(failedStep, "failed")
	repeatedPark := failedAgain.Task.Build
	repeatedPark.Held = HeldParked
	repeatedReason := "T3 orchestrator orch-step-2 ended failed with no decision to carry out (claude exited again), " +
		"as orch-step did on the same request and state, so the request is undecided, orreryd does not run the " +
		"orchestrator again until the park is retried, and no try was ended; retry_task T3 runs the orchestrator " +
		"again, and fail_task ends the task as a gap. The request: returned needs_context: the spec is short"
	parked := orchBuild(0)
	parked.Held = HeldParked
	blockedReason := "T3 orchestrator orch-step returned blocked, so the implementer's request is undecided and no " +
		"try was ended; retry_task T3 runs the orchestrator again with this turn's decisions in its prompt, and " +
		"fail_task ends the task as a gap. It lacks: a.go:3 calls b. The request: returned needs_context: the spec is short"
	blockedReturned := orchView(0, &store.StepRow{
		ID: "orch-step", End: endReturned, Status: statusBlocked,
		Result: orchReturn(t, map[string]any{"status": "blocked"}),
	})
	runDecideCases(t, Decide, []decideCase{
		{
			name: "no step starts the orchestrator under its derived id",
			view: orchView(0, nil),
			want: Action{
				Kind: ActStartStep, Unit: StageOrchestrate, ID: StepID(decideEpic, 3, StageOrchestrate, 1, 2, 0, 0),
			},
		},
		{
			name: "no step while paused waits",
			view: func() View { v := orchView(0, nil); v.Paused = true; return v }(),
			want: Action{Kind: ActNone},
		},
		{
			name: "no step with three decisions made starts a fourth orchestrator under its derived id",
			view: orchView(3, nil),
			want: Action{
				Kind: ActStartStep, Unit: StageOrchestrate, ID: StepID(decideEpic, 3, StageOrchestrate, 1, 2, 3, 0),
			},
		},
		{
			name: "a running step waits",
			view: orchView(0, &store.StepRow{ID: "orch-step"}),
			want: Action{Kind: ActNone},
		},
		{
			name: "rerun moves to implement at the next rerun with its version, counting the decision",
			view: orchView(0, orchDone(rerunRet)),
			want: Action{
				Kind: ActDecide, Next: rerun, Version: redone,
				Decision: &store.TaskDecision{
					ID: "T3-request-1", Text: "T3 rerun: the code says so", Refused: []string{"b.go"},
				},
			},
		},
		{
			name: "rerun after open tasks holds the build waiting on them",
			view: orchView(0, orchDone(waitRet), openPeer(4), acceptedPeer(5)),
			want: Action{
				Kind: ActDecide, Next: waiting, Version: nothing,
				Decision: &store.TaskDecision{
					ID: "T3-request-1", Text: "T3 rerun after T4, T5: the code says so", Refused: []string{"b.go"},
				},
			},
		},
		{
			name: "grant carries its files",
			view: orchView(0, orchDone(grantRet)),
			want: Action{
				Kind: ActDecide, Next: grantedRerun, Version: granted,
				Decision: &store.TaskDecision{ID: "T3-request-1", Text: "T3 grant b.go: the code says so"},
			},
		},
		{
			name: "fail fails the task with the orchestrator's failure and needs_files",
			view: orchView(1, orchDone(failRet)),
			want: Action{
				Kind: ActFail, Reason: "The task's files cannot hold its deliverable.", NeedsFiles: []string{"b.go"},
				Decision: &store.TaskDecision{
					ID: "T3-request-2", Text: "T3 fail: the code says so", Refused: []string{"b.go"},
				},
				Move: store.RungMove{MovedBy: store.MovedByFailDecision},
				Park: handOffFor(orchView(1, orchDone(failRet)), failRet),
			},
		},
		{
			name: "ask holds the build asked with the question naming its catastrophe",
			view: orchView(0, orchDone(askRet)),
			want: Action{
				Kind:     ActAsk,
				Next:     asked,
				Reason:   question.Text,
				Question: &question,
				Decision: &store.TaskDecision{
					ID:   "T3-request-1",
					Text: "T3 ask (contract-cannot-hold): the code says so",
				},
			},
		},
		{
			name: "a wait that became a cycle while the step ran decides nothing and reruns the orchestrator",
			view: cycled,
			want: Action{
				Kind: ActMove, Next: noDecision(cycled, endDone, "after_tasks[0]: T8 waits on this task"),
			},
		},
		{
			name: "a wait for a task integrated while the step ran is carried out, and resolves on the next pass",
			view: orchView(0, orchDone(waitFourRet), integratedFour),
			want: Action{
				Kind: ActDecide, Next: waitingOnFour, Version: nothing,
				Decision: &store.TaskDecision{
					ID: "T3-request-1", Text: "T3 rerun after T4: the code says so", Refused: []string{"b.go"},
				},
			},
		},
		{
			name: "a wait for a task that failed while the step ran decides nothing and reruns the orchestrator",
			view: lostWait,
			want: Action{Kind: ActMove, Next: noDecision(lostWait, endDone,
				"after_tasks[0]: T4 is neither open nor accepted and waiting to be integrated")},
		},
		{
			name: "a blocked return parks the task for the planner with what it lacks, and climbs no rung",
			view: blockedReturned,
			want: Action{Kind: ActPark, Next: parked, Reason: blockedReason},
		},
		{
			name: "a blocked return on a step that ended done parks the same way",
			view: orchView(0, orchDone(orchReturn(t, map[string]any{"status": "blocked"}))),
			want: Action{Kind: ActPark, Next: parked, Reason: blockedReason},
		},
		{
			name: "a return that does not decode decides nothing and reruns the orchestrator, ending no try",
			view: undecodable,
			want: Action{Kind: ActMove, Next: noDecision(undecodable, endDone)},
		},
		{
			name: "a failed step decides nothing and reruns the orchestrator, ending no try",
			view: failedStep,
			want: Action{Kind: ActMove, Next: noDecision(failedStep, "failed")},
		},
		{
			name: "a silent step after a failed one ended otherwise and reruns the orchestrator again",
			view: silentAfter,
			want: Action{Kind: ActMove, Next: noDecision(silentAfter, "silent")},
		},
		{
			name: "a failed step after a failed one on the same request parks for the planner, ending no try",
			view: failedAgain,
			want: Action{Kind: ActPark, Next: repeatedPark, Reason: repeatedReason},
		},
		{
			name: "a step the engine ended on a restart reruns the unit",
			view: orchView(1, &store.StepRow{ID: "orch-step", End: endEngineRestarted}),
			want: restartedRerun(restarted),
		},
		{
			name: "a stopped step holds the build stopped",
			view: orchView(1, &store.StepRow{ID: "orch-step", End: endStopped}),
			want: Action{Kind: ActPause, Next: stopped},
		},
	})
}

// TestDecideOrchestrateFallbackForAnOwnedCheckSpendsTheAttempt: the request's fallback, which names the request in a
// decision's record and in a park, spends the attempt for an implementer step that failed only its owned check.
func TestDecideOrchestrateFallbackForAnOwnedCheckSpendsTheAttempt(t *testing.T) {
	t.Parallel()
	view := orchView(0, &store.StepRow{ID: "orch-step", End: "failed", Reason: "claude exited"})
	view.Returned = &store.StepRow{ID: orchImplStep, End: endChecksFailed, Reason: "owned: b.go"}
	if got, want := requestFallback(
		view,
	), (Action{Kind: ActFail, Reason: "checks_failed: owned: b.go"}); !reflect.DeepEqual(
		got,
		want,
	) {
		t.Errorf("requestFallback of an owned-only request = %+v, want %+v", got, want)
	}
}

// TestDecideOrchestrateHandsARepeatedDecisionToThePlanner: a rerun, grant or re-brief that would send the implementer
// back exactly as any decision orreryd carried out since the task last parked did is not carried out: the task parks
// for the planner with that fact, naming the decision it repeats, counting no decision and spending no rung. The same
// decision after a new commit, another request, another rung or another spec is carried out.
func TestDecideOrchestrateHandsARepeatedDecisionToThePlanner(t *testing.T) {
	t.Parallel()
	rerunRet := orchReturn(t, map[string]any{"decision": "rerun"})
	grantRet := orchReturn(t, map[string]any{"decision": "grant", "version": filesVersion("b.go")})
	// decided returns the view of a build that carried out ret at head c1 as T3-request-1, now deciding ret again at head.
	decided := func(ret, head string) View {
		view := orchView(1, orchDone(ret))
		view.Head, view.Tree = "c1", "tree-c1"
		view.Task.Build.Decided = withSeen("", "T3-request-1", orchKey(t, view, ret))
		view.Head, view.Tree = head, "tree-"+head
		return view
	}
	parked := orchBuild(1)
	parked.Held = HeldParked
	repeat := decided(rerunRet, "c1")
	parked.Decided = repeat.Task.Build.Decided
	want := Action{Kind: ActPark, Next: parked, Reason: "T3 orchestrator orch-step returned rerun on the same state " +
		"as T3-request-1, the rerun orreryd carried out since the task last parked, so it was not carried out: the " +
		"implementer would run again under the same spec, at the same tree tree-c1, after the same request. retry_task " +
		"T3 runs the orchestrator again with this turn's decisions in its prompt and carries out its decision even when " +
		"it repeats, and fail_task ends the task as a gap. The request: returned needs_context: the spec is short"}
	if got := Decide(repeat); !reflect.DeepEqual(got, want) {
		t.Errorf("the same rerun at the same commit = %+v, want %+v", got, want)
	}
	// A rerun at c1 after reruns at c1 and then c2 repeats the first, not the last, so it parks too.
	alternating := decided(rerunRet, "c2")
	alternating.Task.Build.Decided = withSeen(alternating.Task.Build.Decided, "T3-request-2",
		orchKey(t, alternating, rerunRet))
	alternating.Head, alternating.Tree = "c1", "tree-c1"
	if got := Decide(alternating); got.Kind != ActPark || !strings.Contains(got.Reason, "as T3-request-1, the rerun") {
		t.Errorf("a rerun at c1 after reruns at c1 and c2 = %v %q, want a park naming T3-request-1", got.Kind,
			got.Reason)
	}
	// An amend or an empty commit moves HEAD and leaves the tree: no change, so the rerun parks too.
	amended := decided(rerunRet, "c2")
	amended.Tree = "tree-c1"
	if got := Decide(amended); got.Kind != ActPark {
		t.Errorf("the same rerun at a new commit with the same tree = %v, want a park", got.Kind)
	}
	if got := Decide(decided(grantRet, "c1")); got.Kind != ActPark || got.Next.Decisions != 1 {
		t.Errorf("the same grant at the same commit = %v with %d decisions, want a park counting none", got.Kind,
			got.Next.Decisions)
	}
	moved := map[string]View{
		"a new commit": decided(rerunRet, "c2"),
		"another request": func() View {
			view := decided(rerunRet, "c1")
			view.Returned = &store.StepRow{
				ID: orchImplStep, End: endReturned, Status: "needs_context",
				Result: `{"status":"needs_context","summary":"the spec is short","declared_files":` +
					`[{"path":"c.go","reason":"the spec needs it"}]}`,
			}
			return view
		}(),
		"another tree": func() View {
			view := decided(rerunRet, "c2")
			return view
		}(),
		"another spec": func() View {
			view := decided(rerunRet, "c1")
			view.Task.Deliverable = "a new deliverable"
			return view
		}(),
		"another decision": func() View {
			view := decided(rerunRet, "c1")
			view.Step = orchDone(orchReturn(t, map[string]any{"decision": "rerun", "version": versionWith(
				map[string]any{"changed": []string{"deliverable"}, "deliverable": "read b.go:3"},
			)}))
			return view
		}(),
	}
	for name, view := range moved {
		got := Decide(view)
		if got.Kind != ActDecide || got.Next.Decisions != 2 || got.Next.Decided == view.Task.Build.Decided {
			t.Errorf("the rerun after %s = %v with %d decisions, want it carried out under a new key", name, got.Kind,
				got.Next.Decisions)
		}
	}
	// The summary is the implementer's wording of the same request, and is not compared.
	reworded := decided(rerunRet, "c1")
	reworded.Returned = &store.StepRow{
		ID: orchImplStep, End: endReturned, Status: "needs_context",
		Result: `{"status":"needs_context","summary":"the spec is still short",` +
			`"declared_files":[{"path":"b.go","reason":"the spec needs it"}]}`,
	}
	if got := Decide(reworded); got.Kind != ActPark {
		t.Errorf("the same rerun after a reworded request = %v, want a park", got.Kind)
	}
	// A checks_failed request's reason numbers its rounds, which differ between two runs that fail the owned check
	// alike, so the request is compared by its failed checks, not its reason.
	ownedRequest := func(reason string) *store.StepRow {
		return &store.StepRow{
			ID: orchImplStep, End: endChecksFailed, Reason: reason,
			Checks: []store.StepCheck{{Round: 2, Name: checkOwned, Detail: "b.go is not owned"}},
		}
	}
	renumbered := decided(rerunRet, "c1")
	renumbered.Returned = ownedRequest("round 3 repeated round 2: owned: b.go is not owned")
	renumbered.Task.Build.Decided = withSeen("", "T3-request-1", orchKey(t, renumbered, rerunRet))
	renumbered.Returned = ownedRequest("round 2 repeated round 1: owned: b.go is not owned")
	if got := Decide(renumbered); got.Kind != ActPark {
		t.Errorf("the same rerun after an owned-only request whose rounds are numbered otherwise = %v, want a park",
			got.Kind)
	}
}

func TestDecideOrchestrateWithoutTheImplementerStepFails(t *testing.T) {
	t.Parallel()
	view := orchView(0, &store.StepRow{ID: "orch-step", End: "failed", Reason: "claude exited"})
	view.Returned = nil
	runDecideCases(t, Decide, []decideCase{{
		name: "a missing implementer step fails the task", view: view,
		want: Action{Kind: ActFail, Reason: "orchestrate: the implementer's step impl-step is not stored"},
	}})
}

// An orchestrator that did not start settles nothing: its unit reruns free under its next rerun, so the request is
// decided by an orchestrator once one starts, and the task climbs no rung.
func TestStartFaultOfOrchestrateRerunsTheOrchestrator(t *testing.T) {
	t.Parallel()
	view := orchView(0, nil)
	got := startFault(view, errGitRefused)
	next := view.Task.Build
	next.Rerun++
	want := Action{Kind: ActFault, Next: next, Fault: &store.TaskFault{
		Position: buildPosition(view.Task, next), Keys: []string{"orchestrate start"},
		Wait: faultWait,
	}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("startFault = %+v, want %+v", got, want)
	}
}

func TestDecideWaitAndAsked(t *testing.T) {
	t.Parallel()
	waiting := store.TaskBuild{
		Stage: StageImplement, Base: "old-base", Attempt: 1, Rerun: 3, Held: HeldWaiting, After: "4,5", Decisions: 1,
	}
	resumed := waiting
	resumed.Held, resumed.Base = "", "new-base"
	wait := func(peers ...Peer) View {
		return View{
			Epic: decideEpic, NewBase: "new-base", Peers: peers,
			Task: store.ChangeTask{Seq: 3, Status: taskOpen, Build: waiting},
		}
	}
	integrated := func(seq int64) Peer {
		return Peer{Task: store.ChangeTask{Seq: seq, Status: taskDone}, State: Integrated, Composed: "c"}
	}
	asked := store.TaskBuild{Stage: StageOrchestrate, Held: HeldAsked, Question: 7, Decisions: 1, Step: orchImplStep}
	released := asked
	released.Held, released.Question = "", 0
	runDecideCases(t, Decide, []decideCase{
		{
			name: "a task waited for still open waits",
			view: wait(openPeer(4), integrated(5)),
			want: Action{Kind: ActNone},
		},
		{
			name: "a task waited for that is accepted and not yet integrated waits",
			view: wait(integrated(4), acceptedPeer(5)), want: Action{Kind: ActNone},
		},
		{
			name: "every task waited for integrated resumes on the new base, keeping After",
			view: wait(integrated(4), integrated(5)),
			want: Action{Kind: ActResume, Next: resumed, Revision: "new-base"},
		},
		{
			name: "a waited task that failed keeps the build waiting, and wakes the planner with the loss",
			view: wait(
				Peer{Task: store.ChangeTask{Seq: 4, Status: "failed"}, State: Lost, Why: "failed"},
				integrated(5),
			),
			want: lostWait(t, waiting, store.ChangeTask{Seq: 4, Status: "failed"}, "failed",
				"T3 waits after T4 (after_tasks), which failed"),
		},
		{
			name: "a waited task left out of its batch keeps the build waiting while another is still pending",
			view: wait(openPeer(4), Peer{
				Task: store.ChangeTask{
					Seq:    5,
					Status: taskDone,
				},
				State: Lost,
				Why:   "was left out of its batch: overlap",
			}),
			want: lostWait(t, waiting, store.ChangeTask{Seq: 5, Status: taskDone}, "was left out of its batch: overlap",
				"T3 waits after T5 (after_tasks), which was left out of its batch: overlap"),
		},
		{
			name: "a waited task that is not stored keeps the build waiting, and wakes the planner",
			view: wait(integrated(4)),
			want: lostWait(t, waiting, store.ChangeTask{Seq: 5}, "is not a task of the epic",
				"T3 waits after T5 (after_tasks), which is not a task of the epic"),
		},
		{
			name: "a loss whose trigger the epic holds has woken the planner: the build waits, moving nothing",
			view: func() View {
				v := wait(Peer{Task: store.ChangeTask{Seq: 4, Status: "failed"}, State: Lost, Why: "failed"},
					integrated(5))
				v.Task.Build.Failure = "T3 waits after T4 (after_tasks), which failed"
				v.Woken = []string{afterLost(v, store.ChangeTask{Seq: 4, Status: "failed"}, "failed").ID}
				return v
			}(),
			want: Action{Kind: ActNone},
		},
		{
			name: "a loss again for the same reason after the task was reopened wakes the planner again",
			view: func() View {
				v := wait(Peer{Task: store.ChangeTask{Seq: 4, Status: "failed", Generation: 1}, State: Lost,
					Why: "failed"}, integrated(5))
				v.Task.Build.Failure = "T3 waits after T4 (after_tasks), which failed"
				v.Woken = []string{afterLost(v, store.ChangeTask{Seq: 4, Status: "failed"}, "failed").ID}
				return v
			}(),
			want: func() Action {
				reopened := waiting
				reopened.Failure = "T3 waits after T4 (after_tasks), which failed"
				trigger := afterLost(View{Epic: decideEpic, Task: store.ChangeTask{Seq: 3, Build: reopened}},
					store.ChangeTask{Seq: 4, Status: "failed", Generation: 1}, "failed")
				return Action{Kind: ActMove, Next: reopened, Triggers: []store.NodeTrigger{trigger}}
			}(),
		},
		{
			name: "a build whose waited tasks were all lost resumes on the new base",
			view: func() View {
				v := wait()
				v.Task.Build.After = ""
				return v
			}(),
			want: Action{Kind: ActResume, Next: func() store.TaskBuild {
				b := resumed
				b.After = ""
				return b
			}(), Revision: "new-base"},
		},
		{
			name: "a paused epic does not resume",
			view: func() View { v := wait(integrated(4), integrated(5)); v.Paused = true; return v }(),
			want: Action{Kind: ActNone},
		},
		{
			name: "an open question waits",
			view: View{Epic: decideEpic, Task: store.ChangeTask{Seq: 3, Build: asked}},
			want: Action{Kind: ActNone},
		},
		{
			name: "an answered question releases the build to orchestrate again",
			view: View{Epic: decideEpic, Answered: true, Task: store.ChangeTask{Seq: 3, Build: asked}},
			want: Action{Kind: ActMove, Next: released},
		},
	})
}

// lostMove returns waiting as a lost dependency moves it: still held waiting, now on after, with cause added to its
// failure.
// lostWait returns the move of a build waiting as waiting, for task 3 of decideEpic, on dep, which is lost for why: the
// build keeps waiting, with its failure gaining cause, and one trigger with that cause, under the lost-dependency id
// scheme, wakes the planner.
func lostWait(t *testing.T, waiting store.TaskBuild, dep store.ChangeTask, why, cause string) Action {
	t.Helper()
	trigger := afterLost(View{Epic: decideEpic, Task: store.ChangeTask{Seq: 3, Build: waiting}}, dep, why)
	if trigger.Cause != cause || !strings.HasPrefix(trigger.ID, "lost:") {
		t.Fatalf("afterLost = %+v, want the cause %q under a lost: id", trigger, cause)
	}
	next := waiting
	next.Failure = joinFailure(waiting.Failure, cause)
	return Action{Kind: ActMove, Next: next, Triggers: []store.NodeTrigger{trigger}}
}

func TestIntegrationOfReadsTheBatchThatClaimedTheTask(t *testing.T) {
	t.Parallel()
	result := `{"composed":[{"task":1,"commit":"c1"}],"leftOut":[{"task":2,"reason":"T2 overlaps T1 at a.go"}]}`
	runs := []store.NodeRun{
		{Path: "plan/S2/integrate", State: store.NodeEnded, Result: result},
		{Path: "plan/S5/integrate", State: store.NodeRunning, Result: `{"composed":[{"task":5,"commit":"c5"}]}`},
		{Path: "plan/S6/integrate", State: store.NodeEnded, Result: "not json"},
	}
	cases := []struct {
		task  store.ChangeTask
		state Integration
		why   string
	}{
		{store.ChangeTask{Seq: 1, Status: taskDone, Batch: "plan/S2/integrate"}, Integrated, ""},
		{store.ChangeTask{Seq: 2, Status: taskDone, Batch: "plan/S2/integrate"}, Lost,
			"was left out of its batch: T2 overlaps T1 at a.go"},
		{store.ChangeTask{Seq: 3, Status: taskFailed}, Lost, "failed"},
		{store.ChangeTask{Seq: 4, Status: taskDone}, Pending, ""},
		{store.ChangeTask{Seq: 5, Status: taskDone, Batch: "plan/S5/integrate"}, Pending, ""},
		{store.ChangeTask{Seq: 6, Status: taskDone, Batch: "plan/S6/integrate"}, Lost,
			"was claimed by a batch whose result does not decode"},
		{store.ChangeTask{Seq: 7, Status: taskOpen}, Pending, ""},
	}
	for _, tc := range cases {
		got := integrationOf(tc.task, runs)
		if got.State != tc.state || got.Why != tc.why {
			t.Errorf("T%d: integration %d (%q), want %d (%q)", tc.task.Seq, got.State, got.Why, tc.state, tc.why)
		}
	}
}

func TestAfterSeqsRoundTripsAndSkipsJunk(t *testing.T) {
	t.Parallel()
	if got := AfterSeqs(afterText([]int64{4, 12})); !slices.Equal(got, []int64{4, 12}) {
		t.Errorf("AfterSeqs(afterText) = %v, want [4 12]", got)
	}
	if got := AfterSeqs(""); len(got) != 0 {
		t.Errorf("AfterSeqs(\"\") = %v, want none", got)
	}
	if got := AfterSeqs("x,3"); !slices.Equal(got, []int64{3}) {
		t.Errorf("AfterSeqs(x,3) = %v, want [3]", got)
	}
}

func TestOrchestratorCheckGrantsAHeldFileWithOrWithoutItsHolders(t *testing.T) {
	t.Parallel()
	task := store.ChangeTask{Seq: 3, Files: []string{"a.go"}, Status: taskOpen}
	behind := openPeer(1, "shared.go")
	behind.Task.Build.Held, behind.Task.Build.After = HeldWaiting, "2"
	peers := []Peer{{Task: task}, behind, openPeer(2, "shared.go")}
	check := OrchestratorCheck(task, peers, recoveryRoles())
	grant := func(after ...int64) []string {
		return check(t.Context(), json.RawMessage(orchReturn(t, map[string]any{
			"decision": "grant", "version": filesVersion("shared.go"), "after_tasks": after,
		})))
	}
	for _, after := range [][]int64{nil, {2}, {1, 2}} {
		if got := grant(after...); len(got) != 0 {
			t.Errorf("grant behind %v = %q, want none", after, got)
		}
	}
}

func TestOrchestratorCheckAcceptsAnAskAfterAnyNumberOfDecisions(t *testing.T) {
	t.Parallel()
	ask := json.RawMessage(orchReturn(t, map[string]any{"decision": "ask", "question": askQuestion()}))
	for _, decisions := range []int64{0, 2, 3, 9} {
		task := store.ChangeTask{Seq: 3, Status: taskOpen, Build: store.TaskBuild{Decisions: decisions}}
		if got := OrchestratorCheck(task, []Peer{{Task: task}}, recoveryRoles())(t.Context(), ask); len(got) != 0 {
			t.Errorf("ask after %d decisions: check = %q, want none", decisions, got)
		}
	}
}

func TestAnsweredFollowsReplacementsToTheirAnswerOrTheirOvertaking(t *testing.T) {
	t.Parallel()
	questions := []store.EpicQuestion{
		{Seq: 1, State: store.QuestionReplaced, ReplacedBy: 2},
		{Seq: 2, State: store.QuestionOpen},
		{Seq: 3, State: store.QuestionReplaced, ReplacedBy: 4},
		{Seq: 4, State: store.QuestionAnswered, Choice: "edit"},
		{Seq: 5, State: store.QuestionAnswered},
		{Seq: 6, State: store.QuestionOvertaken},
		{Seq: 7, State: store.QuestionReplaced, ReplacedBy: 6},
	}
	for seq, want := range map[int64]bool{1: false, 2: false, 3: true, 5: true, 6: true, 7: true, 9: true} {
		if got := answered(questions, seq); got != want {
			t.Errorf("answered(Q%d) = %v, want %v", seq, got, want)
		}
	}
}

// TestOrchestratorRoleSaysDecisionsAndGrantsAreCarriedOutEachTime: the role text says an implementer declares the files
// it changes beyond its list, which become the task's own, carries out every grant and every decision however
// many came before, hands only an exact repeat of a decision carried out since the last park or ask to the planner,
// runs again a turn that decided nothing until it repeats, and sends a blocked return to the planner; it names no count
// of decisions or re-briefs.
func TestOrchestratorRoleSaysDecisionsAndGrantsAreCarriedOutEachTime(t *testing.T) {
	t.Parallel()
	for _, want := range []string{
		"An implementer declares each file it changes beyond the task's list in declared_files, with its reason, and " +
			"that file becomes the task's own.",
		"orreryd carries out every grant that adds files, however many came before",
		"orreryd carries out every decision you return, however many came before, except a rerun, grant or " +
			"re_brief that would send the implementer back exactly as one it carried out since the task last parked " +
			"or asked did",
		"That one is not carried out, and orreryd hands the task to the planner with that fact.",
		"A turn that ends with no decision, or whose decision orreryd refuses when it carries it out because the " +
			"state changed while it ran, ends no try: orreryd runs you again on the state as it is then",
		"A turn that ends as an earlier one on the same request or failure did, the same way or refused alike, hands " +
			"the task to the planner.",
		"A blocked return decides nothing and ends no try: orreryd wakes the planner with your evidence",
	} {
		if !strings.Contains(OrchestratorRole, want) {
			t.Errorf("orchestrator role does not say %q", want)
		}
	}
	for _, old := range []string{
		"orreryd allows three decisions", "as the task's third", "one re_brief per failure", "the one it last carried out",
		"orreryd grants a needs_context return the files it names by rule",
	} {
		if strings.Contains(OrchestratorRole, old) {
			t.Errorf("orchestrator role still says %q", old)
		}
	}
}

func recoveryRoles() roles.File {
	return roles.File{
		Roles: map[string]roles.Role{
			recoveryProfile: {Name: recoveryProfile, WriterGuide: "whole features"},
			"planner":       {Name: "planner"},
		},
	}
}

func TestRecoveryKeyUsesEffectiveProfile(t *testing.T) {
	t.Parallel()
	view := orchView(0, nil)
	ret := orchestratorReturn{Decision: decisionRerun, Writer: writerImplementer}
	first := decisionKey(view, ret)
	ret.Writer = recoveryProfile
	changed := decisionKey(view, ret)
	if first == changed {
		t.Fatal("writer handoff counted as repeated work")
	}
	view.Task.Writer = recoveryProfile
	ret.Writer = writerImplementer
	if decisionKey(view, ret) != changed {
		t.Fatal("keeping current writer counted as a different decision")
	}
}
