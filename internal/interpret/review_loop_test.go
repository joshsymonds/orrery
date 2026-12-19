package interpret

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/workflow"
)

// reviewLoopFlow pins the review, correction and conclusion nodes. The initial plan takes the creation trigger
// before the first fix plan claims its ledger trigger. The workflow stops at conclusion so a clean epic stalls there.
const reviewLoopFlow = `name: review-loop
nodes:
  - id: plan
    kind: plan
    body:
      - id: build
        kind: build
      - id: integrate
        kind: integrate
  - id: review
    kind: review
  - id: correct
    loop:
      max: 2
      until: closure.passed
      spent: continue
    body:
      - id: fix
        kind: plan
        body:
          - id: rebuild
            kind: build
          - id: reintegrate
            kind: integrate
      - id: closure
        kind: closure
  - id: conclude
    kind: conclude
`

// Review a different revision from the initial base so checking the wrong end of the change is observable.
const (
	reviewLoopPhase    = "built"
	reviewLoopRevision = "abcdef0123456789abcdef0123456789abcdef01"
	reviewLoopReview   = "review"
	reviewLoopPasses   = 30
)

// The causes of the triggers the planner turns of the test epic claim, in turn order: the epic's creation, then each fix
// plan's ledger trigger. A ledger names the findings still open in its round, and the cases that confirm one share it.
const (
	reviewLoopCreatedCause  = "epic created"
	reviewLoopFindingLine   = "security-1 (security): claim: the claim; citation: a.go:1; location: a.go; evidence: the evidence; reason: a reason"
	reviewLoopRoundOneCause = "ledger round 1: open findings to correct\n" + reviewLoopFindingLine
	reviewLoopRoundTwoCause = "ledger round 2: open findings to correct\n" + reviewLoopFindingLine
	// reviewLoopCleanStallCause is the cause of the stall park of the clean epic: its workflow has no release node, so
	// once it ends clean nothing runs, and the stall park wakes the planner.
	reviewLoopCleanStallCause = "no progress since the last pass; phase clean; running node runs: none; " +
		"no plan run was running\nno plan run is running, and none starts: every node run has ended without " +
		"failing, so the walk is at the workflow's end\nopen tasks: none"
	// reviewLoopCleanStallWakeCause is the cause of the one stall that wakes the planner holding that stall park, which
	// nothing else wakes; the stall after it finds nothing changed and wakes it no more.
	reviewLoopCleanStallWakeCause = "no progress since the last pass; phase clean; running node runs: none\nthe epic " +
		"holds its stall park, which no pending trigger wakes: the turn that answered it took an action that did not " +
		"end it; the park: no progress since the last pass; phase clean; running node runs: none; no plan run was " +
		"running\nno plan run is running, and none starts: every node run has ended without failing, so the walk is " +
		"at the workflow's end\nopen tasks: none"
	reviewLoopOpenGapCause = "gap open:security-1: security-1: open after 2 rounds\nverdicts:\n- security: fails\n" +
		"- tests: holds\nledger:\n- security-1 (security): confirmed: claim: the claim; reason: a reason\n" +
		"  closure round 1: open: checked\n  closure round 2: open: checked"
	// reviewLoopStallPark is the stall park's reason of an epic that rests in review after its gap round's turn moved
	// nothing: the epic is correcting, its conclusion still runs, and no plan run is running. The stall park is a planner
	// park, so the planner is woken for it with the park's trigger (reviewLoopStallWakeCause).
	reviewLoopStallPark = "no progress since the last pass; phase correcting; running node runs: conclude; " +
		"no plan run was running\nno plan run is running, and one starts only when the walk reaches a plan node; the walk " +
		"waits at: conclude (conclude, running); no run there is one a retry reruns, so no retry moves the walk\n" +
		"open tasks: none"
	// reviewLoopStallParkRounds is reviewLoopStallPark for an epic whose gap was given two rounds that failed, so the
	// walk also waits at each round's closure.
	reviewLoopStallParkRounds = "no progress since the last pass; phase correcting; running node runs: conclude; " +
		"no plan run was running\nno plan run is running, and one starts only when the walk reaches a plan node; the walk " +
		"waits at: conclude (conclude, running), correct@1/closure (closure, ended failed), correct@2/closure (closure, " +
		"ended failed); no run there is one a retry reruns, so no retry moves the walk\nopen tasks: none"
	// reviewLoopStallWakeCause is the cause of the stall that wakes the planner holding the stall park reviewLoopStallPark,
	// which nothing else wakes.
	reviewLoopStallWakeCause = "no progress since the last pass; phase correcting; running node runs: conclude\nthe epic " +
		"holds its stall park, which no pending trigger wakes: the turn that answered it took an action that did not end " +
		"it; the park: " + reviewLoopStallPark
	// reviewLoopStallWakeRoundsCause is reviewLoopStallWakeCause for reviewLoopStallParkRounds.
	reviewLoopStallWakeRoundsCause = "no progress since the last pass; phase correcting; running node runs: conclude\n" +
		"the epic holds its stall park, which no pending trigger wakes: the turn that answered it took an action that did " +
		"not end it; the park: " + reviewLoopStallParkRounds
)

// The returns the test steps keep: a reviewer's gate return with one finding, a verifier's return confirming it, and a
// closure verifier's return with the result the format is filled with.
const (
	reviewLoopFindingReturn = `{"status":"done","findings":[{"id":"f1","claim":"the claim","citation":"a.go:1",` +
		`"location":"a.go","evidence":"the evidence","verify_by":"the check"}]}`
	reviewLoopVerifyReturn = `{"status":"done","results":[{"evidence":"a reason","result":"confirmed"}]}`
	reviewLoopCloseFormat  = `{"status":"done","results":[{"evidence":"checked","result":"%s"}]}`
)

// reviewLoopGapFailure is the reason of each costly end a reviewer's tries give in the gap case.
const reviewLoopGapFailure = "lint gate crashed"

// reviewLoopEnd is how the agent of one step of the loop ends it: the node run path and part the step is for, the end,
// status and reason the step gets, and the return it keeps, which is empty when it keeps none.
type reviewLoopEnd struct {
	path, part, end, status, reason, result string
}

// reviewLoopOutcome is what one case's drive left in the store: the store, the epic's review and phase, the causes of the
// triggers its planner turns claimed in turn order, the tells the epic holds, and the reviewers the review started in start
// order.
type reviewLoopOutcome struct {
	s         *store.Store
	review    store.Review
	phase     string
	causes    []string
	tells     []string
	reviewers []string
}

// reviewLoopReviewers stands in for the reviewers service with two reviewers: security, which verifies its findings, and
// tests, which does not. It records each start as reviewWorkReviewers does.
type reviewLoopReviewers struct {
	*reviewWorkReviewers
}

// Epic returns the two reviewers in merged order.
func (*reviewLoopReviewers) Epic(store.ChangeRow) []kinds.Reviewer {
	return []kinds.Reviewer{{Name: "security", Verify: true}, {Name: "tests"}}
}

// reviewLoopSteps stands in for the step service. It stores each step it starts as a step row labeled with its epic and
// the path of its node run, as the step service labels it, so the review reads the step's end. It records each start.
type reviewLoopSteps struct {
	store *store.Store
	calls []enginehost.StepStart
}

// Start records start and stores its step row under its id, labeled with its epic and task.
func (f *reviewLoopSteps) Start(ctx context.Context, start enginehost.StepStart) (string, error) {
	f.calls = append(f.calls, start)
	err := f.store.ApplyEngine(ctx, []store.EngineOp{store.StepAdd{
		ID: start.ID, Agent: start.Agent, Prompt: start.Prompt, Schema: start.Schema, Workspace: start.Workspace,
		Revision: start.Revision, DoneValue: "done", ReadOnly: start.ReadOnly, Epic: start.Epic, Task: start.Task,
	}}, runClock())
	if err != nil {
		return "", fmt.Errorf("store step %s: %w", start.ID, err)
	}
	return start.ID, nil
}

// reviewLoopHoldsScript returns the answers of a loop whose two reviewers both hold.
func reviewLoopHoldsScript() []reviewLoopEnd {
	return []reviewLoopEnd{
		{path: reviewLoopReview, part: "reviewer 1", end: "done", status: "done"},
		{path: reviewLoopReview, part: "reviewer 2", end: "done", status: "done"},
	}
}

// reviewLoopFindingScript returns the answers of a loop whose security reviewer raises one finding that its verifier
// confirms, and whose tests reviewer holds. Its closure verifier answers in each round with the results given, in order.
func reviewLoopFindingScript(closures ...string) []reviewLoopEnd {
	script := make([]reviewLoopEnd, 0, len(closures)+3)
	script = append(
		script,
		reviewLoopEnd{
			path:   reviewLoopReview,
			part:   "reviewer 1",
			end:    "gate_failed",
			status: "done",
			result: reviewLoopFindingReturn,
		},
		reviewLoopEnd{
			path:   reviewLoopReview,
			part:   "verify 1 1",
			end:    "done",
			status: "done",
			result: reviewLoopVerifyReturn,
		},
		reviewLoopEnd{path: reviewLoopReview, part: "reviewer 2", end: "done", status: "done"},
	)
	for round, result := range closures {
		script = append(script, reviewLoopCloseEnd(round+1, result))
	}
	return script
}

// reviewLoopCloseEnd returns the answer of the closure verifier of the finding in round, which closes or leaves it open
// as result says.
func reviewLoopCloseEnd(round int, result string) reviewLoopEnd {
	return reviewLoopEnd{
		path: fmt.Sprintf("correct@%d/closure", round), part: "close security-1", end: "done", status: "done",
		result: fmt.Sprintf(reviewLoopCloseFormat, result),
	}
}

// reviewLoopCostlyScript returns the answers of a loop whose security reviewer's two tries both end failed the same way,
// so it gives no verdict, and whose tests reviewer holds.
func reviewLoopCostlyScript() []reviewLoopEnd {
	return []reviewLoopEnd{
		{path: reviewLoopReview, part: "reviewer 1", end: "failed", status: "failed", reason: reviewLoopGapFailure},
		{
			path:   reviewLoopReview,
			part:   "reviewer 1 try 2",
			end:    "failed",
			status: "failed",
			reason: reviewLoopGapFailure,
		},
		{path: reviewLoopReview, part: "reviewer 2", end: "done", status: "done"},
	}
}

// reviewLoopRestartScript returns the answers of a loop whose security reviewer's first two tries the engine restarts,
// and whose third try holds, and whose tests reviewer holds.
func reviewLoopRestartScript() []reviewLoopEnd {
	return []reviewLoopEnd{
		{path: reviewLoopReview, part: "reviewer 1", end: "engine_restarted"},
		{path: reviewLoopReview, part: "reviewer 1 try 2", end: "failed", status: "failed", reason: "exit 2"},
		{path: reviewLoopReview, part: "reviewer 1 try 3", end: "engine_restarted"},
		{path: reviewLoopReview, part: "reviewer 1 try 4", end: "done", status: "done"},
		{path: reviewLoopReview, part: "reviewer 2", end: "done", status: "done"},
	}
}

// createReviewLoopEpic starts the review fixture with a passed integration. The creation trigger is still pending,
// so each case can drive its own first plan without manufacturing review verdicts or ledger entries.
func createReviewLoopEpic(t *testing.T, s *store.Store) {
	t.Helper()
	read := func(string) ([]byte, bool, error) { return []byte(reviewLoopFlow), true, nil }
	pinned, err := workflow.Load("review-loop", read)
	if err != nil {
		t.Fatalf("Load review-loop: %v", err)
	}
	if err = s.CreateEpic(context.Background(), store.ChangeRow{
		ID: runEpic, Repository: runRepo, Base: runBase, Title: "Run the review loop", Phase: reviewLoopPhase,
		Created: runClock(), Changed: runClock(),
		Workflow: store.EpicWorkflow{
			Name: pinned.Name, Text: pinned.Text, SHA256: pinned.SHA256, Nodes: pinnedNodes(pinned.Workflow.Nodes, ""),
		},
	}); err != nil {
		t.Fatalf("CreateEpic: %v", err)
	}
	reviewWorkPassIntegration(t, s, reviewWorkIntegration(t, s, reviewLoopRevision))
}

// reviewLoopFlowOf returns the test epic as its flow reads from the store.
func reviewLoopFlowOf(t *testing.T, s *store.Store) store.EpicFlow {
	t.Helper()
	flow, err := s.EpicFlow(context.Background(), runEpic)
	if err != nil {
		t.Fatalf("EpicFlow: %v", err)
	}
	return flow
}

// reviewLoopRunAt returns the node run at path among runs, and whether there is one.
func reviewLoopRunAt(runs []store.NodeRun, path string) (store.NodeRun, bool) {
	i := slices.IndexFunc(runs, func(run store.NodeRun) bool { return run.Path == path })
	if i < 0 {
		return store.NodeRun{}, false
	}
	return runs[i], true
}

// reviewLoopAnswer ends each running step the script names with the end, status, reason and return the script gives it,
// as the step's agent would. A step whose node run has not started yet is left for a later answer.
func reviewLoopAnswer(t *testing.T, s *store.Store, script []reviewLoopEnd) {
	t.Helper()
	running := make(map[string]bool)
	for _, step := range reviewLoopFlowOf(t, s).Steps {
		running[step.ID] = step.End == ""
	}
	runs := runsOf(t, s)
	for _, answer := range script {
		run, ok := reviewLoopRunAt(runs, answer.path)
		if !ok {
			continue
		}
		id := store.NodeWorkID(run.ID, run.Attempt, answer.part)
		if !running[id] {
			continue
		}
		ops := []store.EngineOp{store.StepEnd{ID: id, End: answer.end, Status: answer.status, Reason: answer.reason}}
		if answer.result != "" {
			ops = append([]store.EngineOp{store.StepReturn{ID: id, Result: answer.result}}, ops...)
		}
		if err := s.ApplyEngine(context.Background(), ops, runClock()); err != nil {
			t.Fatalf("answer step %s: %v", id, err)
		}
	}
}

// reviewLoopPlanTurn claims the planner turn the test epic waits on, if it waits on one, and completes it with a plan of
// no task. A turn a gap round woke declares each gap its gap triggers give it, as a planner that plans nothing for a gap
// must (planner.checkGapCall). It returns the cause of each trigger the turn claimed, and none when the epic waits on no
// turn.
func reviewLoopPlanTurn(t *testing.T, s *store.Store) []string {
	t.Helper()
	return reviewLoopCompleteTurn(t, s, true)
}

// reviewLoopUnmovedTurn is reviewLoopPlanTurn for a planner that declares no gap: the turn completes with a plan of no
// task, so a gap round's turn moves nothing and the gap is left live but not due.
func reviewLoopUnmovedTurn(t *testing.T, s *store.Store) []string {
	t.Helper()
	return reviewLoopCompleteTurn(t, s, false)
}

// reviewLoopCompleteTurn claims the planner turn the test epic waits on and completes it with a plan of no task, which
// declares each gap its gap triggers give when declare is set. It returns the cause of each trigger the turn claimed.
func reviewLoopCompleteTurn(t *testing.T, s *store.Store, declare bool) []string {
	t.Helper()
	ctx := context.Background()
	turn, err := s.ClaimTurn(ctx, runEpic, runClock())
	if errors.Is(err, store.ErrNotClaimable) {
		return nil
	}
	if err != nil {
		t.Fatalf("ClaimTurn: %v", err)
	}
	triggers, err := s.TurnTriggers(ctx, runEpic, turn.Seq)
	if err != nil {
		t.Fatalf("TurnTriggers of turn %d: %v", turn.Seq, err)
	}
	causes := make([]string, 0, len(triggers))
	plan := store.PlannerTurnResult{Decisions: []string{}, Outline: "no task", Outcome: "complete"}
	for _, trigger := range triggers {
		causes = append(causes, trigger.Cause)
		if key, ok := reviewLoopGapKey(trigger); ok && declare {
			plan.Unresolvable = append(plan.Unresolvable, store.GapDeclaration{
				Gap: key, Reason: reviewLoopDeclared, Recommended: store.ChoiceCorrect,
			})
		}
	}
	if err = s.CompleteTurn(ctx, runEpic, turn.Seq, plan, runClock()); err != nil {
		t.Fatalf("CompleteTurn of turn %d: %v", turn.Seq, err)
	}
	return causes
}

// reviewLoopDeclared is the reason reviewLoopPlanTurn declares each gap it is given with.
const reviewLoopDeclared = "the test's planner declares the gap"

// reviewLoopGapKey returns the key of the gap that trigger, a gap round's trigger, gives its turn: the text between
// "gap " and the first ": " of its cause's first line. It reports false for any other trigger.
func reviewLoopGapKey(trigger store.EpicTrigger) (string, bool) {
	if !strings.HasPrefix(trigger.ID, gapTriggerPrefix) {
		return "", false
	}
	rest, ok := strings.CutPrefix(trigger.Cause, "gap ")
	if !ok {
		return "", false
	}
	key, _, ok := strings.Cut(rest, ": ")
	return key, ok
}

// reviewLoopTurn completes the planner turn the test epic waits on, if it waits on one, and returns the cause of each
// trigger the turn claimed. reviewLoopPlanTurn is the one most cases use.
type reviewLoopTurn func(t *testing.T, s *store.Store) []string

// reviewLoopDrive passes runner over the test epic, answers the steps of script, and completes each planner turn the epic
// waits on with turn, until a round of those changes nothing. It returns the causes of the triggers the turns claimed, in
// turn order.
func reviewLoopDrive(
	t *testing.T, s *store.Store, runner *Runner, script []reviewLoopEnd, turn reviewLoopTurn,
) []string {
	t.Helper()
	var causes []string
	// Nothing writes between one pass's last read of the flow and the next pass, so that read is the next one's before.
	before := reviewLoopFlowOf(t, s)
	for range reviewLoopPasses {
		runner.passSettled(context.Background())
		reviewLoopAnswer(t, s, script)
		causes = append(causes, turn(t, s)...)
		after := reviewLoopFlowOf(t, s)
		if reflect.DeepEqual(after, before) {
			return causes
		}
		before = after
	}
	t.Fatalf("the flow still changes after %d passes", reviewLoopPasses)
	return nil
}

// reviewLoopCase creates the test epic, drives its review loop with the answers of script, and returns what the store then
// holds of it. Each planner turn completes with no task (reviewLoopPlanTurn).
func reviewLoopCase(t *testing.T, script []reviewLoopEnd) reviewLoopOutcome {
	t.Helper()
	return reviewLoopCaseWith(t, script, reviewLoopPlanTurn)
}

// reviewLoopCaseWith is reviewLoopCase with each planner turn completed by turn.
func reviewLoopCaseWith(t *testing.T, script []reviewLoopEnd, turn reviewLoopTurn) reviewLoopOutcome {
	t.Helper()
	s, path := openNodeStore(t)
	createReviewLoopEpic(t, s)
	reviewers := &reviewLoopReviewers{reviewWorkReviewers: &reviewWorkReviewers{}}
	runner := New(Config{
		Store: s, Planner: &fakePlanner{}, Builder: &fakeBuilder{}, Steps: &reviewLoopSteps{store: s},
		Reviewers: reviewers, Ending: s, Getenv: reviewWorkGetenv(t), Now: runClock,
	})
	causes := reviewLoopDrive(t, s, runner, script, turn)
	review, err := s.EpicReview(context.Background(), runEpic)
	if err != nil {
		t.Fatalf("EpicReview: %v", err)
	}
	if review.Frozen != reviewLoopRevision {
		t.Errorf("review froze at %q, want integrated revision %q", review.Frozen, reviewLoopRevision)
	}
	started := make([]string, 0, len(reviewers.calls))
	for _, call := range reviewers.calls {
		if call.base != runBase || call.revision != reviewLoopRevision {
			t.Errorf(
				"%s reviewed %s..%s, want %s..%s",
				call.name,
				call.base,
				call.revision,
				runBase,
				reviewLoopRevision,
			)
		}
		started = append(started, call.name)
	}
	return reviewLoopOutcome{
		s: s, review: review, phase: epicOf(t, s).Phase, causes: causes, tells: nodeTells(t, path), reviewers: started,
	}
}

// reviewLoopWantEnd fails the test unless the epic of got is in phase and its tells hold body.
func reviewLoopWantEnd(t *testing.T, got reviewLoopOutcome, phase, body string) {
	t.Helper()
	if got.phase != phase {
		t.Errorf("epic phase = %q, want %q", got.phase, phase)
	}
	if !slices.Contains(got.tells, body) {
		t.Errorf("epic tells = %q, want %q among them", got.tells, body)
	}
}

// reviewLoopWantPhase fails the test unless the epic of got is in phase.
func reviewLoopWantPhase(t *testing.T, got reviewLoopOutcome, phase string) {
	t.Helper()
	if got.phase != phase {
		t.Errorf("epic phase = %q, want %q", got.phase, phase)
	}
}

// reviewLoopWantStallPark fails the test unless the epic of got is parked with the stall park, which the stall check gives
// an epic at rest that no plan run is working on.
func reviewLoopWantStallPark(t *testing.T, got reviewLoopOutcome) {
	t.Helper()
	if park := epicOf(t, got.s).ParkClass; park != store.ParkClassStall {
		t.Errorf("park class = %q, want the stall park %q", park, store.ParkClassStall)
	}
}

// reviewLoopWantClean fails the test unless the epic of got is clean. A clean ending adds no tell (store.Store.EndEpic),
// so there is no body to look for.
func reviewLoopWantClean(t *testing.T, got reviewLoopOutcome) {
	t.Helper()
	if got.phase != "clean" {
		t.Errorf("epic phase = %q, want clean", got.phase)
	}
}

// reviewLoopWantCauses fails the test unless the planner turns claimed the triggers with causes, in turn order.
func reviewLoopWantCauses(t *testing.T, got reviewLoopOutcome, causes []string) {
	t.Helper()
	if !reflect.DeepEqual(got.causes, causes) {
		t.Errorf("turn causes = %q, want %q", got.causes, causes)
	}
}

// reviewLoopWantStarts fails the test unless the review started the reviewers of want, each as many times as it appears
// in want. The order of the starts is the runner's, so the names are compared sorted.
func reviewLoopWantStarts(t *testing.T, got reviewLoopOutcome, want []string) {
	t.Helper()
	started, expected := slices.Clone(got.reviewers), slices.Clone(want)
	slices.Sort(started)
	slices.Sort(expected)
	if !reflect.DeepEqual(started, expected) {
		t.Errorf("reviewer starts = %q, want %q", got.reviewers, want)
	}
}

// TestReviewLoopAllHoldsEndsCleanWithoutARound: when both reviewers hold, the review ends with no finding and no gap, so
// the correction loop has nothing to correct: no round runs, no fix plan is woken, and the epic ends clean at its
// stored base.
func TestReviewLoopAllHoldsEndsCleanWithoutARound(t *testing.T) {
	t.Parallel()
	got := reviewLoopCase(t, reviewLoopHoldsScript())

	want := []store.ReviewVerdict{
		{Position: 1, Reviewer: "security", Step: workID(t, got.s, reviewLoopReview, "reviewer 1"), Verdict: "holds"},
		{Position: 2, Reviewer: "tests", Step: workID(t, got.s, reviewLoopReview, "reviewer 2"), Verdict: "holds"},
	}
	if !reflect.DeepEqual(got.review.Verdicts, want) {
		t.Errorf("verdicts = %+v, want %+v", got.review.Verdicts, want)
	}
	if len(got.review.Ledger) != 0 {
		t.Errorf("ledger = %+v, want none", got.review.Ledger)
	}
	if len(got.review.Rounds) != 0 {
		t.Errorf("rounds = %+v, want none: a clean review leaves no round to correct", got.review.Rounds)
	}
	if got.review.Clean != reviewLoopRevision {
		t.Errorf("clean revision = %q, want %q", got.review.Clean, reviewLoopRevision)
	}
	reviewLoopWantStarts(t, got, []string{"security", "tests"})
	reviewLoopWantCauses(
		t,
		got,
		[]string{
			reviewLoopCreatedCause,
			reviewLoopCleanStallCause,
			reviewLoopCleanStallWakeCause,
		},
	)
	reviewLoopWantClean(t, got)
}

// TestReviewLoopClosedFindingEndsCleanInRoundOne: a finding the security reviewer raises and its verifier confirms is
// woken into the round one fix plan, and its closure in that round closes it, so the loop passes and the epic ends clean
// after one round.
func TestReviewLoopClosedFindingEndsCleanInRoundOne(t *testing.T) {
	t.Parallel()
	got := reviewLoopCase(t, reviewLoopFindingScript("closed"))

	for _, unit := range []struct{ path, part, agent string }{
		{reviewLoopReview, "reviewer 1", "reviewer-security"},
		{reviewLoopReview, "reviewer 2", "reviewer-tests"},
		{reviewLoopReview, "verify 1 1", reviewVerifierRole},
		{"correct@1/closure", "close security-1", reviewVerifierRole},
	} {
		id := workID(t, got.s, unit.path, unit.part)
		step, err := got.s.Step(t.Context(), id)
		if err != nil {
			t.Fatalf("read %s step %s: %v", unit.part, id, err)
		}
		if step.Agent != unit.agent || !step.ReadOnly || step.Revision != reviewLoopRevision {
			t.Errorf("%s ran as %q at %q (read-only %t), want read-only %s at %s",
				unit.part, step.Agent, step.Revision, step.ReadOnly, unit.agent, reviewLoopRevision)
		}
	}

	want := []store.ReviewVerdict{
		{Position: 1, Reviewer: "security", Step: workID(t, got.s, reviewLoopReview, "reviewer 1"), Verdict: "fails"},
		{Position: 2, Reviewer: "tests", Step: workID(t, got.s, reviewLoopReview, "reviewer 2"), Verdict: "holds"},
	}
	if !reflect.DeepEqual(got.review.Verdicts, want) {
		t.Errorf("verdicts = %+v, want %+v", got.review.Verdicts, want)
	}
	wantLedger := []store.LedgerFinding{
		{
			ID:       "security-1",
			Position: 1,
			Reviewer: "security",
			Finding:  "f1",
			Claim:    "the claim",
			Citation: "a.go:1",
			Location: "a.go",
			Evidence: "the evidence",
			VerifyBy: "the check",
			Step:     workID(t, got.s, reviewLoopReview, "verify 1 1"),
			Result:   "confirmed",
			Reason:   "a reason",
			Closures: []store.Closure{{
				Finding: "security-1", Round: 1, Step: workID(t, got.s, "correct@1/closure", "close security-1"),
				Result: "closed", Reason: "checked",
			}},
		},
	}
	if !reflect.DeepEqual(got.review.Ledger, wantLedger) {
		t.Errorf("ledger = %+v, want %+v", got.review.Ledger, wantLedger)
	}
	wantRounds := []store.ReviewRound{{Round: 1, Revision: reviewLoopRevision, Outcome: "passed"}}
	if !reflect.DeepEqual(got.review.Rounds, wantRounds) {
		t.Errorf("rounds = %+v, want %+v", got.review.Rounds, wantRounds)
	}
	if got.review.Clean != reviewLoopRevision {
		t.Errorf("clean revision = %q, want %q", got.review.Clean, reviewLoopRevision)
	}
	reviewLoopWantCauses(t, got, []string{
		reviewLoopCreatedCause, reviewLoopRoundOneCause, reviewLoopCleanStallCause, reviewLoopCleanStallWakeCause,
	})
	reviewLoopWantClean(t, got)
}

// TestReviewLoopFindingOpenAfterTwoRoundsParksAfterUnmovedGapRound: a confirmed finding that its closure leaves open in
// both rounds wakes a fix plan in each round. Once the rounds run out, the finding's gap gets one gap round, whose planner
// turn moves nothing, so no second round starts. The epic is not ended: it rests in review, and the stall check parks it.
func TestReviewLoopFindingOpenAfterTwoRoundsParksAfterUnmovedGapRound(t *testing.T) {
	t.Parallel()
	got := reviewLoopCaseWith(t, reviewLoopFindingScript("open", "open"), reviewLoopUnmovedTurn)

	wantRounds := []store.ReviewRound{
		{Round: 1, Revision: reviewLoopRevision, Outcome: "failed"},
		{Round: 2, Revision: reviewLoopRevision, Outcome: "failed"},
	}
	if !reflect.DeepEqual(got.review.Rounds, wantRounds) {
		t.Errorf("rounds = %+v, want %+v", got.review.Rounds, wantRounds)
	}
	if len(got.review.Ledger) != 1 || got.review.Ledger[0].ID != "security-1" {
		t.Fatalf("ledger = %+v, want the one finding security-1", got.review.Ledger)
	}
	closures := got.review.Ledger[0].Closures
	if len(closures) != 2 || closures[0].Result != "open" || closures[1].Result != "open" {
		t.Errorf("closures of security-1 = %+v, want open in both rounds", closures)
	}
	if got.review.Clean != "" {
		t.Errorf("clean revision = %q, want none", got.review.Clean)
	}
	reviewLoopWantCauses(t, got, []string{
		reviewLoopCreatedCause, reviewLoopRoundOneCause, reviewLoopRoundTwoCause, reviewLoopOpenGapCause,
		reviewLoopStallParkRounds, reviewLoopStallWakeRoundsCause,
	})
	reviewLoopWantPhase(t, got, "correcting")
	reviewLoopWantStallPark(t, got)
}

// TestReviewLoopFindingOpenAfterTwoRoundsEndsWithGaps: a confirmed finding that its closure leaves open in both rounds
// wakes a fix plan in each round. Once the rounds run out, the finding's gap gets a gap round, whose turn declares it,
// and the epic ends ended_with_gaps, naming the finding.
func TestReviewLoopFindingOpenAfterTwoRoundsEndsWithGaps(t *testing.T) {
	t.Parallel()
	got := reviewLoopCase(t, reviewLoopFindingScript("open", "open"))

	wantRounds := []store.ReviewRound{
		{Round: 1, Revision: reviewLoopRevision, Outcome: "failed"},
		{Round: 2, Revision: reviewLoopRevision, Outcome: "failed"},
	}
	if !reflect.DeepEqual(got.review.Rounds, wantRounds) {
		t.Errorf("rounds = %+v, want %+v", got.review.Rounds, wantRounds)
	}
	if len(got.review.Ledger) != 1 || got.review.Ledger[0].ID != "security-1" {
		t.Fatalf("ledger = %+v, want the one finding security-1", got.review.Ledger)
	}
	closures := got.review.Ledger[0].Closures
	if len(closures) != 2 || closures[0].Result != "open" || closures[1].Result != "open" {
		t.Errorf("closures of security-1 = %+v, want open in both rounds", closures)
	}
	if got.review.Clean != "" {
		t.Errorf("clean revision = %q, want none", got.review.Clean)
	}
	reviewLoopWantCauses(t, got, []string{
		reviewLoopCreatedCause, reviewLoopRoundOneCause, reviewLoopRoundTwoCause, reviewLoopOpenGapCause,
	})
	reviewLoopWantEnd(t, got, "ended_with_gaps",
		kinds.EndingBody("ended_with_gaps", []string{"security-1: open after 2 rounds"}, nil))
}

// TestReviewLoopCostlyReviewerParksAfterUnmovedGapRound: a reviewer whose two tries end the same way in a row gives a gap,
// which the review keeps as its verdict, with a reason that names both steps. The reviewer is started once more than the
// others, its second try is the last, and the gap gets one gap round, whose planner turn moves nothing. No second round
// starts, so the epic is not ended: it rests in review, and the stall check parks it.
func TestReviewLoopCostlyReviewerParksAfterUnmovedGapRound(t *testing.T) {
	t.Parallel()
	got := reviewLoopCaseWith(t, reviewLoopCostlyScript(), reviewLoopUnmovedTurn)

	reason := "reviewer 1 ended as an earlier try did, with no change: failed: " + reviewLoopGapFailure +
		" (step " + workID(t, got.s, reviewLoopReview, "reviewer 1") + ", then step " +
		workID(t, got.s, reviewLoopReview, "reviewer 1 try 2") + ")"
	gapCause := "ledger round 1: no open findings; gaps to reconcile\ngap reviewer:security: reviewer security: " + reason
	gapRoundCause := "gap reviewer:security: reviewer security: " + reason + "\nverdicts:\n- security: gap: " + reason +
		"\n- tests: holds\nledger: empty"
	want := []store.ReviewVerdict{
		{
			Position: 1, Reviewer: "security", Step: workID(t, got.s, reviewLoopReview, "reviewer 1 try 2"),
			Verdict: "gap", Reason: reason,
		},
		{Position: 2, Reviewer: "tests", Step: workID(t, got.s, reviewLoopReview, "reviewer 2"), Verdict: "holds"},
	}
	if !reflect.DeepEqual(got.review.Verdicts, want) {
		t.Errorf("verdicts = %+v, want %+v", got.review.Verdicts, want)
	}
	reviewLoopWantStarts(t, got, []string{"security", "security", "tests"})
	reviewLoopWantCauses(t, got, []string{
		reviewLoopCreatedCause, gapCause, gapRoundCause, reviewLoopStallPark, reviewLoopStallWakeCause,
	})
	reviewLoopWantPhase(t, got, "correcting")
	reviewLoopWantStallPark(t, got)
}

// TestReviewLoopCostlyReviewerEndsWithGap: a reviewer whose two tries end the same way in a row gives a gap, which the
// review keeps as its verdict, with a reason that names both steps. The reviewer is started once more than the others,
// its second try is the last, and the gap gets a gap round, whose turn declares it, after which the epic ends
// ended_with_gaps naming the reviewer. The ledger trigger and each gap round's cause carry the gap's reason.
func TestReviewLoopCostlyReviewerEndsWithGap(t *testing.T) {
	t.Parallel()
	got := reviewLoopCase(t, reviewLoopCostlyScript())

	reason := "reviewer 1 ended as an earlier try did, with no change: failed: " + reviewLoopGapFailure +
		" (step " + workID(t, got.s, reviewLoopReview, "reviewer 1") + ", then step " +
		workID(t, got.s, reviewLoopReview, "reviewer 1 try 2") + ")"
	gapCause := "ledger round 1: no open findings; gaps to reconcile\ngap reviewer:security: reviewer security: " + reason
	gapRoundCause := "gap reviewer:security: reviewer security: " + reason + "\nverdicts:\n- security: gap: " + reason +
		"\n- tests: holds\nledger: empty"
	want := []store.ReviewVerdict{
		{
			Position: 1, Reviewer: "security", Step: workID(t, got.s, reviewLoopReview, "reviewer 1 try 2"),
			Verdict: "gap", Reason: reason,
		},
		{Position: 2, Reviewer: "tests", Step: workID(t, got.s, reviewLoopReview, "reviewer 2"), Verdict: "holds"},
	}
	if !reflect.DeepEqual(got.review.Verdicts, want) {
		t.Errorf("verdicts = %+v, want %+v", got.review.Verdicts, want)
	}
	reviewLoopWantStarts(t, got, []string{"security", "security", "tests"})
	reviewLoopWantCauses(t, got, []string{
		reviewLoopCreatedCause, gapCause, gapRoundCause,
	})
	reviewLoopWantEnd(t, got, "ended_with_gaps",
		kinds.EndingBody("ended_with_gaps", []string{"reviewer security: " + reason}, nil))
}

// TestReviewLoopRestartedReviewerRerunsFreeAndEndsClean: a reviewer step the engine restarts reruns without a cost. A
// restart, a costly end, a second restart, which another end separates from the first, and then a holding fourth try
// still end the review with the reviewer holding, so the epic ends clean.
func TestReviewLoopRestartedReviewerRerunsFreeAndEndsClean(t *testing.T) {
	t.Parallel()
	got := reviewLoopCase(t, reviewLoopRestartScript())

	want := []store.ReviewVerdict{
		{
			Position: 1, Reviewer: "security", Step: workID(t, got.s, reviewLoopReview, "reviewer 1 try 4"),
			Verdict: "holds",
		},
		{Position: 2, Reviewer: "tests", Step: workID(t, got.s, reviewLoopReview, "reviewer 2"), Verdict: "holds"},
	}
	if !reflect.DeepEqual(got.review.Verdicts, want) {
		t.Errorf("verdicts = %+v, want %+v", got.review.Verdicts, want)
	}
	reviewLoopWantStarts(t, got, []string{"security", "security", "security", "security", "tests"})
	if got.review.Clean != reviewLoopRevision {
		t.Errorf("clean revision = %q, want %q", got.review.Clean, reviewLoopRevision)
	}
	reviewLoopWantCauses(
		t,
		got,
		[]string{
			reviewLoopCreatedCause,
			reviewLoopCleanStallCause,
			reviewLoopCleanStallWakeCause,
		},
	)
	reviewLoopWantClean(t, got)
}
