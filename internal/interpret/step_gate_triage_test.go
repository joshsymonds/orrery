package interpret

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/store"
)

// The epic, the writing step whose gate failed, and that step's task label the step gate triage tests run under, and the
// id of the triage step the fake Steps starts.
const (
	stepGateEpic       = "orrery-1a2b3c4/epic-gate"
	stepGateStep       = "0123456789abcdef0123456789abcdef"
	stepGateTask       = "T3"
	stepGateTriageStep = "fedcba9876543210fedcba9876543210"
)

// stepGateStderr is the stderr of a failed step gate: a test that failed, and the line that says where.
const stepGateStderr = "running check\n--- FAIL: TestGate (0.01s)\n    gate_test.go:12: the gate broke here\nFAIL\n"

// stepGateFlake is the return of a triage step that rules the failure a flake, quoting the line of stepGateStderr that
// says where the gate broke.
const stepGateFlake = `{"status":"done","verdict":"flake","evidence":"gate_test.go:12: the gate broke here",` +
	`"citation":"","reason":"the test is racy"}`

// stepGateFakeSteps is the Steps a step gate's triage starts its triage step through. It records each start, refuses it
// when err is set, and ends the triage step with end and result: a subscription on the step is offered that end at once.
type stepGateFakeSteps struct {
	starts []enginehost.StepStart
	err    error
	end    string
	result string
}

// Start records start, and refuses it when the fake has an error.
func (f *stepGateFakeSteps) Start(_ context.Context, start enginehost.StepStart) (string, error) {
	f.starts = append(f.starts, start)
	if f.err != nil {
		return "", f.err
	}
	return stepGateTriageStep, nil
}

// Subscribe returns a subscription on ids, offered the triage step's end at once.
func (f *stepGateFakeSteps) Subscribe(_ context.Context, ids []string) (*enginehost.StepSubscription, error) {
	sub := enginehost.NewStepSubscription(ids)
	for _, id := range ids {
		sub.Offer(store.StepRow{ID: id, End: f.end, Status: f.end, Result: f.result})
	}
	return sub, nil
}

// stepGateRig is a store holding an epic over a repository, and a writing step whose gate failed on a commit that changes
// one file over the step's base. Its triage runs over the fake steps.
type stepGateRig struct {
	s      *store.Store
	repo   string
	base   string
	commit string
	steps  *stepGateFakeSteps
	triage *StepGateTriage
}

// newStepGateRig returns a rig whose triage reads its role from getenv, and whose triage step ends with end and result.
func newStepGateRig(t *testing.T, getenv func(string) string, end, result string) *stepGateRig {
	t.Helper()
	ctx := context.Background()
	s, _ := openNodeStore(t)
	repo, base := nodeRepo(t)
	nodeWrite(t, repo, "pkg/gate.go", "package pkg\n")
	nodeGit(t, repo, "add", "pkg/gate.go")
	nodeGit(t, repo, "commit", "-q", "-m", "change the gate's package")
	commit := nodeGit(t, repo, "rev-parse", "HEAD")
	if err := s.CreateEpic(ctx, store.ChangeRow{
		ID: stepGateEpic, Repository: repo, Base: base, Title: "Gate a step", Phase: runPhase,
		Created: runClock(), Changed: runClock(),
	}); err != nil {
		t.Fatalf("CreateEpic: %v", err)
	}
	ops := []store.EngineOp{store.StepAdd{
		ID: stepGateStep, Agent: "impl-agent", Prompt: "implement", Schema: "{}", Workspace: repo, Revision: base,
		DoneValue: "done", Epic: stepGateEpic, Task: stepGateTask,
	}}
	if err := s.ApplyEngine(ctx, ops, runClock()); err != nil {
		t.Fatalf("store step %s: %v", stepGateStep, err)
	}
	steps := &stepGateFakeSteps{end: end, result: result}
	triage := NewStepGateTriage(s, hostexec.LocalHosts(), getenv)
	triage.SetSteps(steps)
	return &stepGateRig{s: s, repo: repo, base: base, commit: commit, steps: steps, triage: triage}
}

// failure returns the failed gate of the rig's step: a gate named check that exited 1, with the output stepGateStderr.
func (r *stepGateRig) failure() enginehost.StepGateFailure {
	return enginehost.StepGateFailure{
		Step: stepGateStep, Epic: stepGateEpic, Task: stepGateTask, Commit: r.commit, Gate: "check",
		Check: store.StepCheck{Name: "gate", Detail: "gate exited 1", Stderr: stepGateStderr}, Sign: "sign",
	}
}

// onlyStepGateStart returns the one triage start steps recorded, failing the test when there is not exactly one.
func onlyStepGateStart(t *testing.T, steps *stepGateFakeSteps) enginehost.StepStart {
	t.Helper()
	if len(steps.starts) != 1 {
		t.Fatalf("triage starts = %d, want one", len(steps.starts))
	}
	return steps.starts[0]
}

// TestStepGateTriageWiredStartsATriageThatStatesTheGate: a failed gate of a writing step starts one read-only triage step
// at the gate's commit, under the triage role's agent and labeled with the step's task. Its prompt names the gate, what
// ended it, the change from the step's base and the gate's tails, and its return check holds a quote to the gate's output.
func TestStepGateTriageWiredStartsATriageThatStatesTheGate(t *testing.T) {
	t.Parallel()
	rig := newStepGateRig(t, roleFile(t, claudeRole(roleTriage)), "done", stepGateFlake)
	if _, err := rig.triage.TriageStepGate(context.Background(), rig.failure()); err != nil {
		t.Fatalf("TriageStepGate = %v, want the verdict its triage gave", err)
	}
	start := onlyStepGateStart(t, rig.steps)
	if start.Agent != roleTriage || !start.ReadOnly || start.Workspace != rig.repo ||
		strings.Contains(start.Schema, `"identity"`) || !strings.Contains(start.Schema, `"item"`) ||
		start.Revision != rig.commit || start.Epic != stepGateEpic || start.Task != stepGateTask ||
		start.ReturnCheck == nil {
		t.Errorf("start = %+v, want a read-only triage step at %s under %s labeled %s with a return check",
			start, rig.commit, roleTriage, stepGateTask)
	}
	for _, want := range []string{
		"The gate check ran at commit " + rig.commit + ", in step " + stepGateStep + ".\n",
		"It ended: gate exited 1.\n",
		"git diff --stat " + rig.base + " " + rig.commit + ":\n",
		"pkg/gate.go",
		"### stderr\n```\n" + strings.TrimRight(stepGateStderr, "\n") + "\n```\n",
	} {
		if !strings.Contains(start.Prompt, want) {
			t.Errorf("prompt lacks %q:\n%s", want, start.Prompt)
		}
	}
	for _, unwanted := range []string{"first run of this gate", "No run of the same command at the base", "identity:"} {
		if strings.Contains(start.Prompt, unwanted) {
			t.Errorf("prompt holds %q, which a step gate's facts do not state:\n%s", unwanted, start.Prompt)
		}
	}
	quoted := json.RawMessage(`{"status":"done","verdict":"flake","evidence":"gate_test.go:12: the gate broke here",` +
		`"citation":"","reason":"racy"}`)
	if failures := start.ReturnCheck(t.Context(), quoted); len(failures) != 0 {
		t.Errorf("return check of a quote the gate's output holds = %q, want none", failures)
	}
	paraphrase := json.RawMessage(`{"status":"done","verdict":"flake","evidence":"the test was racy",` +
		`"citation":"","reason":"racy"}`)
	if failures := start.ReturnCheck(t.Context(), paraphrase); len(failures) != 1 {
		t.Errorf("return check of a paraphrase = %q, want one failure", failures)
	}
}

// TestStepGateTriageWiredReturnsTheVerdictAndReasonOfTheTriage: the verdict and reason the triage step's done return gives
// are the verdict and reason the gate's failure is ruled by.
func TestStepGateTriageWiredReturnsTheVerdictAndReasonOfTheTriage(t *testing.T) {
	t.Parallel()
	rig := newStepGateRig(t, roleFile(t, claudeRole(roleTriage)), "done", stepGateFlake)
	got, err := rig.triage.TriageStepGate(context.Background(), rig.failure())
	if err != nil {
		t.Fatalf("TriageStepGate = %v, want the verdict its triage gave", err)
	}
	if got.Verdict != kinds.TriageFlake || got.Reason != "the test is racy" || got.Item != 0 {
		t.Errorf("verdict = %+v, want flake for the reason the triage gave, naming no item", got)
	}
}

// TestStepGateTriageWiredChangeVerdictIsReturned: a change verdict that cites the failing line is returned as a change,
// with the reason the triage gave, so the round is sent back with it.
func TestStepGateTriageWiredChangeVerdictIsReturned(t *testing.T) {
	t.Parallel()
	result := `{"status":"done","verdict":"change","evidence":"","citation":"--- FAIL: TestGate (0.01s)",` +
		`"reason":"the test fails on the change"}`
	rig := newStepGateRig(t, roleFile(t, claudeRole(roleTriage)), "done", result)
	got, err := rig.triage.TriageStepGate(context.Background(), rig.failure())
	if err != nil {
		t.Fatalf("TriageStepGate = %v, want the verdict its triage gave", err)
	}
	if got.Verdict != kinds.TriageChange || got.Reason != "the test fails on the change" {
		t.Errorf("verdict = %+v, want change for the reason the triage gave", got)
	}
}

// TestStepGateTriageWiredNamedOpenItemIsReturned: a triage that names an open item of the epic's failure ledger returns
// that item's id, which the occurrence joins.
func TestStepGateTriageWiredNamedOpenItemIsReturned(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	rig := newStepGateRig(t, roleFile(t, claudeRole(roleTriage)), "done", "")
	if err := rig.s.RecordFailure(ctx, store.FailureRecord{
		Epic:   stepGateEpic,
		Source: "earlier-gate",
		Commit: rig.base,
		Ruling: kinds.TriageFlake,
		Identity: store.FailureIdentity{
			Sign:        "check exit 1",
			Kind:        store.FailureKindOther,
			Description: "the gate broke",
		},
	}, runClock()); err != nil {
		t.Fatalf("RecordFailure: %v", err)
	}
	items, err := rig.s.FailureItems(ctx, store.FailureFilter{Repository: rig.repo, Open: true})
	if err != nil || len(items) != 1 {
		t.Fatalf("open FailureItems = %+v, %v; want one open item", items, err)
	}
	rig.steps.result = fmt.Sprintf(
		`{"status":"done","verdict":"flake","evidence":"gate_test.go:12: the gate broke here",`+
			`"citation":"","reason":"racy","item":%d}`,
		items[0].ID,
	)
	got, err := rig.triage.TriageStepGate(ctx, rig.failure())
	if err != nil {
		t.Fatalf("TriageStepGate = %v, want the verdict its triage gave", err)
	}
	if got.Item != items[0].ID {
		t.Errorf("item = %d, want the open item %d the triage named", got.Item, items[0].ID)
	}
}

// TestStepGateTriageWiredNoDoneReturnIsAnError: a triage step that ends without a done return gives no verdict, which is
// an error, so the round is sent back as it would be with no triage.
func TestStepGateTriageWiredNoDoneReturnIsAnError(t *testing.T) {
	t.Parallel()
	rig := newStepGateRig(t, roleFile(t, claudeRole(roleTriage)), "failed", "")
	if _, err := rig.triage.TriageStepGate(context.Background(), rig.failure()); err == nil {
		t.Fatal("TriageStepGate = nil error, want an error for a triage step that gave no verdict")
	}
}

// TestStepGateTriageWiredRefusedStartIsAnError: a triage that does not start gives no verdict, which is an error.
func TestStepGateTriageWiredRefusedStartIsAnError(t *testing.T) {
	t.Parallel()
	rig := newStepGateRig(t, roleFile(t, claudeRole(roleTriage)), "done", stepGateFlake)
	rig.steps.err = errors.New("the steps refuse the start")
	if _, err := rig.triage.TriageStepGate(context.Background(), rig.failure()); err == nil {
		t.Fatal("TriageStepGate = nil error, want an error for a triage that did not start")
	}
}

// TestStepGateTriageWiredUnresolvedRoleIsAnError: a triage whose role file cannot be read does not start, which is an
// error, and no step is started.
func TestStepGateTriageWiredUnresolvedRoleIsAnError(t *testing.T) {
	t.Parallel()
	rig := newStepGateRig(t, func(string) string { return "" }, "done", stepGateFlake)
	if _, err := rig.triage.TriageStepGate(context.Background(), rig.failure()); err == nil {
		t.Fatal("TriageStepGate = nil error, want an error for a triage whose role does not resolve")
	}
	if len(rig.steps.starts) != 0 {
		t.Errorf("starts = %d, want none when the role does not resolve", len(rig.steps.starts))
	}
}

// TestGateSendBackKeyLinesReachTheTriage: a failed gate whose key lines the check kept from its whole output, which its
// tails do not hold, gives the triage those key lines. The prompt states them, and a quote of one of them is one the
// return check holds to the gate's output.
func TestGateSendBackKeyLinesReachTheTriage(t *testing.T) {
	t.Parallel()
	rig := newStepGateRig(t, roleFile(t, claudeRole(roleTriage)), "done", stepGateFlake)
	failure := rig.failure()
	failure.Check = store.StepCheck{
		Name: "gate", Detail: "gate exited 2", Stderr: stepGateStderr,
		KeyLines: []string{"panic: test timed out after 10m0s", "running tests:", "\tTestHungGate (10m0s)"},
	}
	if _, err := rig.triage.TriageStepGate(context.Background(), failure); err != nil {
		t.Fatalf("TriageStepGate = %v, want the verdict its triage gave", err)
	}
	start := onlyStepGateStart(t, rig.steps)
	if !strings.Contains(start.Prompt, "TestHungGate (10m0s)") {
		t.Errorf("prompt does not state the key line of the whole output:\n%s", start.Prompt)
	}
	quoted := json.RawMessage(`{"status":"done","verdict":"flake","evidence":"TestHungGate (10m0s)",` +
		`"citation":"","reason":"the test hung"}`)
	if failures := start.ReturnCheck(t.Context(), quoted); len(failures) != 0 {
		t.Errorf("return check of a quote of the whole output's key line = %q, want none", failures)
	}
}

func TestSiblingRefreshGateTriage(t *testing.T) {
	t.Parallel()
	rig := newStepGateRig(t, roleFile(t, claudeRole(roleTriage)), "done", stepGateFlake)
	ctx := t.Context()
	epic, err := rig.s.Epic(ctx, stepGateEpic)
	if err != nil {
		t.Fatal(err)
	}
	step, err := rig.s.Step(ctx, stepGateStep)
	if err != nil {
		t.Fatal(err)
	}
	nodeGit(t, rig.repo, "checkout", "-q", "--detach", rig.base)
	nodeWrite(t, rig.repo, "pkg/fixture.go", "package pkg\n")
	nodeGit(t, rig.repo, "add", "pkg/fixture.go")
	nodeGit(t, rig.repo, "commit", "-qm", "repair sibling fixture")
	epic.Candidate = nodeGit(t, rig.repo, "rev-parse", "HEAD")
	facts, err := rig.triage.facts(ctx, epic, step, rig.failure())
	if err != nil {
		t.Fatal(err)
	}
	prompt := triagePrompt(facts)
	for _, want := range []string{epic.Candidate, "change_get", "needs_context", "pkg/fixture.go"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("triage missing %q", want)
		}
	}
}
