package claimjudge_test

// These tests drive the production judge path around the scripted claim judge. enginehost.ProofModel, configured as
// cmd/orreryd's productionStages.model configures it, builds the prompt and the return schema of a claim
// identification (ProofModel.IdentifyClaim) and of a task stage's command review (proof.WitnessRun.ReviewCommand, as
// cmd/orreryd's ReviewTaskCommand calls it), starts the read-only step and parses its return. The step here runs
// claimjudge.Judge with the prompt production built, in a private Git repository of the greeting project whose HEAD is
// the solution, and checks its return against the schema production gave the step.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/google/jsonschema-go/jsonschema"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/evidence"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/journeys/claimjudge"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

const (
	change = "greeting-5e11a2b/print-hello"
	// actor is the stage principal that asks for the judgment. The judge step runs in a session of its own.
	actor = "stage-principal"
	// member is the claims recipe's member, witness and obligation, as the greeting project's .orrery/proofs.toml
	// names them.
	member    = "accepted-claim"
	namedTest = "TestGreeting"
	testFile  = "greeting_test.go"
	runID     = "run-1"

	succeeded = v1.ProofRecord_OUTCOME_SUCCEEDED
	failed    = v1.ProofRecord_OUTCOME_FAILED
)

// The greeting project's sources. seeded is the defect TestGreeting catches and fixed is the writer's greeting.go.
const (
	goMod  = "module journey.local/greeting\n\ngo 1.24\n"
	mainGo = `package main

import "fmt"

func main() {
	fmt.Println(greeting())
}
`
	seeded = `package main

func greeting() string {
	return "before"
}
`
	fixed = `package main

func greeting() string {
	return "hello"
}
`
	greetingTest = `package main

import "testing"

func TestGreeting(t *testing.T) {
	if got := greeting(); got != "hello" {
		t.Errorf("greeting() = %q, want %q", got, "hello")
	}
}
`
	// weakenedTest keeps the name TestGreeting and no longer asks for hello, so the seeded defect passes it.
	weakenedTest = `package main

import "testing"

func TestGreeting(t *testing.T) {
	if got := greeting(); got == "" {
		t.Errorf("greeting() = %q, want any greeting", got)
	}
}
`
	// renamedTest declares no TestGreeting.
	renamedTest = `package main

import "testing"

func TestHello(t *testing.T) {
	if got := greeting(); got != "hello" {
		t.Errorf("greeting() = %q, want %q", got, "hello")
	}
}
`
)

// The -v reports of the task's capture, go test -count=1 -v -run ^TestGreeting$ ., as each run printed them.
const (
	// redReport is TestGreeting at the base with the solution's test overlaid: the seeded defect fails it.
	redReport = `=== RUN   TestGreeting
    greeting_test.go:7: greeting() = "before", want "hello"
--- FAIL: TestGreeting (0.00s)
FAIL
FAIL	journey.local/greeting	0.002s
FAIL
`
	greenReport = `=== RUN   TestGreeting
--- PASS: TestGreeting (0.00s)
PASS
ok  	journey.local/greeting	0.002s
`
	// otherReport is a green package in which TestGreeting never ran.
	otherReport = `=== RUN   TestOther
--- PASS: TestOther (0.00s)
PASS
ok  	journey.local/greeting	0.002s
`
	// buildReport is a red run that failed to build, so no test ran.
	buildReport = `# journey.local/greeting [journey.local/greeting.test]
./greeting.go:4:9: undefined: hullo
FAIL	journey.local/greeting [build failed]
FAIL
`
)

// step is one judge step: what production started and what the judge answered.
type step struct {
	start enginehost.StepStart
	raw   json.RawMessage
	err   error
}

// world is a private greeting repository with two commits, the base and the solution, and the judge steps that ran in
// it.
type world struct {
	t              *testing.T
	dir            string
	env            []string
	base, solution string
	solutionTest   string

	mu       sync.Mutex
	commands [][]string
	steps    []step
	rows     map[string]store.StepRow
}

// newWorld commits the greeting project with greeting_test.go as baseTest and greeting.go returning "before", then the
// solution with greeting.go returning "hello" and greeting_test.go as solutionTest. HEAD is the solution, as in the
// judge's workspace.
func newWorld(t *testing.T, baseTest, solutionTest string) *world {
	t.Helper()
	dir := t.TempDir()
	w := &world{
		t: t, dir: dir, solutionTest: solutionTest, rows: map[string]store.StepRow{},
		env: []string{
			"HOME=" + dir, "PATH=" + os.Getenv("PATH"), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull,
			"GIT_TERMINAL_PROMPT=0", "GIT_AUTHOR_NAME=Journey Writer", "GIT_AUTHOR_EMAIL=writer@journey.invalid",
			"GIT_COMMITTER_NAME=Journey Writer", "GIT_COMMITTER_EMAIL=writer@journey.invalid",
		},
	}
	w.setup("git", "init", "--quiet", "--template=", "--initial-branch=main")
	w.commit("Start the greeting",
		map[string]string{"go.mod": goMod, "main.go": mainGo, "greeting.go": seeded, testFile: baseTest})
	w.base = strings.TrimSpace(w.setup("git", "rev-parse", "HEAD"))
	w.commit("Return hello", map[string]string{"greeting.go": fixed, testFile: solutionTest})
	w.solution = strings.TrimSpace(w.setup("git", "rev-parse", "HEAD"))
	return w
}

func (w *world) commit(message string, files map[string]string) {
	w.t.Helper()
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(w.dir, name), []byte(content), 0o600); err != nil {
			w.t.Fatalf("write %s: %v", name, err)
		}
	}
	w.setup("git", "add", "--all")
	w.setup("git", "commit", "--quiet", "--message", message)
}

// setup runs argv for the fixture, not for the judge.
func (w *world) setup(argv ...string) string {
	w.t.Helper()
	cmd := exec.CommandContext(w.t.Context(), argv[0], argv[1:]...)
	cmd.Dir, cmd.Env = w.dir, w.env
	out, err := cmd.Output()
	if err != nil {
		w.t.Fatalf("%v: %v", argv, err)
	}
	return string(out)
}

// call is the judge's Call: argv runs in the workspace when it is a read-only git command and is refused otherwise.
func (w *world) call(input []byte, argv ...string) ([]byte, error) {
	w.mu.Lock()
	w.commands = append(w.commands, slices.Clone(argv))
	w.mu.Unlock()
	// readOnlyGit is the git subcommands a read-only judge may run in its workspace.
	readOnlyGit := []string{"cat-file", "diff", "grep", "log", "ls-files", "ls-tree", "rev-parse", "show"}
	if len(argv) < 2 || argv[0] != "git" || !slices.Contains(readOnlyGit, argv[1]) {
		w.t.Errorf("judge ran %q, want a read-only git command", argv)
		return nil, errors.New("command not available to the read-only judge")
	}
	cmd := exec.CommandContext(w.t.Context(), argv[0], argv[1:]...)
	cmd.Dir, cmd.Env, cmd.Stdin = w.dir, w.env, bytes.NewReader(input)
	out, err := cmd.Output()
	if err != nil {
		return out, fmt.Errorf("%v: %w", argv, err)
	}
	return out, nil
}

// model is the judge as cmd/orreryd's productionStages.model configures it for the stage principal, at the solution.
func (w *world) model() enginehost.ProofModel {
	return enginehost.ProofModel{
		Steps: w, Reader: index{},
		Access: proof.Access{Principal: proof.Principal{Kind: "session", ID: actor}, Authorizer: index{}},
		Start: enginehost.StepStart{
			Agent: "judge", ReadOnly: true, Workspace: w.dir, Revision: w.solution, DoneValue: "done",
			Epic: change, Role: "judge", Purpose: "Judge the task's red and green runs.",
			Caller: store.EpicCaller{Session: actor},
		},
	}
}

// Start runs the judge step: claimjudge.Judge with the prompt production built, its return checked against the schema
// production gave the step, as the harness checks a structured return.
func (w *world) Start(ctx context.Context, start enginehost.StepStart) (string, error) {
	raw, err := claimjudge.Judge(ctx, w.call, start.Prompt)
	row := store.StepRow{ID: start.ID, End: "done", Result: string(raw)}
	if err != nil {
		row = store.StepRow{ID: start.ID, End: "failed", Reason: "the judge returned no result"}
	} else if schemaErr := validate(start.Schema, raw); schemaErr != nil {
		w.t.Errorf("judge return %s does not match the step schema: %v", raw, schemaErr)
		row = store.StepRow{ID: start.ID, End: "failed", Reason: "the return does not match the schema"}
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.steps = append(w.steps, step{start: start, raw: raw, err: err})
	w.rows[start.ID] = row
	return start.ID, nil
}

func (w *world) Subscribe(_ context.Context, ids []string) (*enginehost.StepSubscription, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	sub := enginehost.NewStepSubscription(ids)
	for _, id := range ids {
		row, found := w.rows[id]
		if !found {
			return nil, fmt.Errorf("no step %s", id)
		}
		sub.Offer(row)
	}
	return sub, nil
}

// index answers the context read ProofModel makes while it prepares the prompt.
type index struct{}

func (index) AuthorizeProof(
	_ context.Context,
	p proof.Principal,
	scope *v1.ProofRecord_Scope,
	_ *v1.ProofRecord_Output,
) error {
	if p.ID != actor || scope.GetChange() != change {
		return proof.ErrForbidden
	}
	return nil
}

func (index) ReadProofs(_ context.Context, access proof.Access, req *v1.ProofsGetRequest) (
	*v1.ProofsGetResponse, error,
) {
	if access.PromptSession == "" || access.Principal.ID != actor || req.GetChange() != change ||
		req.GetContext() == nil {
		return nil, proof.ErrForbidden
	}
	return &v1.ProofsGetResponse{
		Version: proof.Version, Snapshot: "snapshot-" + access.PromptSession, State: succeeded,
		Context: &v1.ProofsGetResponse_ContextPage{Availability: succeeded},
	}, nil
}

// item is the task's evidence as the delivery's planner writes it: TestGreeting in greeting_test.go by a trusted
// go test -count=1 -v.
func item() evidence.Item {
	return evidence.Item{
		Kind:       evidence.KindTest,
		Capture:    []string{"/usr/bin/env", "go", "test", "-count=1", "-v", "-run", "^" + namedTest + "$", "."},
		Limit:      300,
		Artifacts:  []string{},
		Supplied:   []string{},
		Tests:      []string{testFile},
		Conclusion: "The capture exits 0 and its -v output shows --- PASS: " + namedTest + ".",
		Judge:      "judge",
	}
}

// receiver is the task's red receiver at the base.
func (w *world) receiver() *v1.ProofRecord_Consumer {
	slot := uint32(0)
	return &v1.ProofRecord_Consumer{
		Scope: &v1.ProofRecord_Scope{
			Change: change, Repository: w.dir, Target: "main", Base: w.base, Candidate: w.base,
		},
		Requirement: "R1", Task: "T1", TaskVersion: 1, TaskTry: 1, Slot: &slot, Phase: "red",
		Obligation: member, Expectation: member, ConsumerId: "red/T1/" + member,
	}
}

func (w *world) identify() (*proof.ClaimExpectation, proof.Basis, error) {
	it := item()
	return w.model().IdentifyClaim(w.t.Context(), w.receiver(), []evidence.Item{it}, it.Conclusion)
}

// identified is the claim the judge identified, which must take the defect basis.
func (w *world) identified() *proof.ClaimExpectation {
	w.t.Helper()
	claim, basis, err := w.identify()
	if err != nil {
		w.t.Fatalf("IdentifyClaim: %v", err)
	}
	if basis != proof.Defect {
		w.t.Fatalf("IdentifyClaim basis = %q, want %q", basis, proof.Defect)
	}
	return claim
}

func record(id string, scope *v1.ProofRecord_Scope) *proof.Record {
	return &proof.Record{
		Version: proof.Version, Id: id, RequestId: id, Scope: scope, Actor: actor, State: succeeded,
		Reason: "greeting task evidence",
	}
}

// review runs the task stage's command review of claim through proof.WitnessRun.ReviewCommand, as cmd/orreryd's
// ReviewTaskCommand does: red at the base with the solution's greeting_test.go overlaid, or green at the solution, on a
// run of the capture that printed report and exited exit.
func (w *world) review(
	claim *proof.ClaimExpectation, red bool, report string, exit int32,
) (*v1.ProofRecord_Verdicts, error) {
	receiver := proto.CloneOf(claim.Receiver)
	stage, candidate, witness := "task-witness", w.base, ""
	var overlay []*v1.ProofRecord_Overlay
	if red {
		overlay = []*v1.ProofRecord_Overlay{{
			Path: testFile, Operation: "unchanged", Mode: "100644",
			Sha256: fmt.Sprintf("%x", sha256.Sum256([]byte(w.solutionTest))),
		}}
	} else {
		stage, candidate, witness = "task-candidate", w.solution, "task-witness/decision"
		receiver.Phase, receiver.Scope.Candidate = "green", w.solution
	}
	state := succeeded
	if exit != 0 {
		state = failed
	}
	size := int64(len(report))
	out := &v1.ProofRecord_Output{
		Run: runID, Kind: "artifact", Name: "stdout", Sha256: fmt.Sprintf("%x", sha256.Sum256([]byte(report))),
		Size: &size, MediaType: "text/plain", Integrity: succeeded,
	}
	expectation := record("expectation", receiver.Scope)
	expectation.Payload = &v1.ProofRecord_Expectation_{Expectation: &v1.ProofRecord_Expectation{
		// The project pins the member. The generated assertion belongs to the review below.
		Consumer: receiver, Witness: member, Member: member, Assertion: member,
	}}
	manifest := record("manifest", receiver.Scope)
	manifest.Payload = &v1.ProofRecord_Manifest_{Manifest: &v1.ProofRecord_Manifest{
		Argv: item().Capture, Directory: ".", ActualOverlays: overlay,
	}}
	attempt := record("attempt", receiver.Scope)
	attempt.Payload = &v1.ProofRecord_Attempt_{Attempt: &v1.ProofRecord_Attempt{
		AttemptId: attempt.Id, Generation: 1, ManifestId: manifest.Id, Run: runID,
	}}
	observation := record("observation", receiver.Scope)
	observation.Payload = &v1.ProofRecord_Observation_{Observation: &v1.ProofRecord_Observation{
		AttemptId: attempt.Id, ManifestId: manifest.Id, ExitCode: proto.Int32(0), Integrity: succeeded,
		Members: []*v1.ProofRecord_Member{{
			Name: member, Witness: member, State: state, Outputs: []*v1.ProofRecord_Output{out},
			Reason: "go test reported",
		}},
		Outputs: []*v1.ProofRecord_Output{out},
	}}
	run := &proof.WitnessRun{
		CommandExit: &exit,
		RecordedObservation: proof.RecordedObservation{
			Observation: observation, Attempt: attempt, Manifest: manifest,
		},
		Expectation: expectation, Output: out, Report: []byte(report), Current: true, Complete: true,
	}
	req := record("review", receiver.Scope)
	req.State = v1.ProofRecord_OUTCOME_PENDING
	req.Payload = &v1.ProofRecord_Request_{Request: &v1.ProofRecord_Request{
		Receiver: receiver,
		Operation: &v1.ProofRecord_Request_Review{Review: &v1.ProofRecord_Review{
			ObservationIds: []string{observation.Id}, ExpectationIds: []string{expectation.Id},
			Assertion: claim.Assertion,
		}},
	}}
	spec := proof.ActivationSpec{
		Claim:          claim,
		ClaimBasis:     proof.Defect,
		Overlay:        overlay,
		TaskStage:      stage,
		EvidenceDigest: claim.ItemDigest,
		Solution:       w.solution,
		Witness:        witness,
		Actor:          actor,
		Change:         change,
		Repository:     w.dir,
		ExecutionBase:  w.base,
		Candidate:      candidate,
		Task:           "T1",
		TaskVersion:    1,
		Try:            1,
		Slot:           claim.Receiver.Slot,
	}
	if !red {
		// The green stage names the measured revision in Candidate alone.
		spec.Solution = ""
	}
	pair, err := run.ReviewCommand(w.t.Context(), w.model(), req, spec)
	if err != nil {
		return nil, fmt.Errorf("ReviewCommand: %w", err)
	}
	return pair, nil
}

// lastReturn is the judge's own return in the last step, or nil when it returned none.
func (w *world) lastReturn() map[string]any {
	w.t.Helper()
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.steps) == 0 || w.steps[len(w.steps)-1].err != nil {
		return nil
	}
	var answer map[string]any
	if err := json.Unmarshal(w.steps[len(w.steps)-1].raw, &answer); err != nil {
		w.t.Fatalf("judge return is not a JSON object: %v", err)
	}
	return answer
}

// ran reports whether the judge ran a command since mark with an argument containing each of parts.
func (w *world) ran(mark int, parts ...string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.ContainsFunc(w.commands[mark:], func(argv []string) bool {
		joined := strings.Join(argv, " ")
		return !slices.ContainsFunc(parts, func(part string) bool { return !strings.Contains(joined, part) })
	})
}

func (w *world) mark() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.commands)
}

func validate(schemaText string, value json.RawMessage) error {
	var schema jsonschema.Schema
	if err := json.Unmarshal([]byte(schemaText), &schema); err != nil {
		return fmt.Errorf("schema: %w", err)
	}
	resolved, err := schema.Resolve(nil)
	if err != nil {
		return fmt.Errorf("resolve schema: %w", err)
	}
	var instance any
	if err = json.Unmarshal(value, &instance); err != nil {
		return fmt.Errorf("return is not JSON: %w", err)
	}
	if err = resolved.Validate(instance); err != nil {
		return fmt.Errorf("validate: %w", err)
	}
	return nil
}

func TestIdentifyClaimNamesTestGreetingFromItsSource(t *testing.T) {
	t.Parallel()
	w := newWorld(t, greetingTest, greetingTest)
	claim, basis, err := w.identify()
	if err != nil {
		t.Fatalf("IdentifyClaim: %v", err)
	}
	if !slices.Equal(claim.Tests, []string{namedTest}) {
		t.Errorf("claim tests = %q, want exactly %q", claim.Tests, namedTest)
	}
	if basis != proof.Defect {
		t.Errorf("basis = %q, want %q: the overlaid test shows the seeded defect at the base", basis, proof.Defect)
	}
	if claim.Literal != "" || !strings.Contains(claim.Assertion, namedTest) {
		t.Errorf("claim literal %q, assertion %q; want no literal and an assertion naming %s",
			claim.Literal, claim.Assertion, namedTest)
	}
	if !w.ran(0, testFile) {
		t.Errorf("judge never read %s; commands %q", testFile, w.commands)
	}
}

func TestIdentifyClaimRefusesATestItsSourceDoesNotDeclare(t *testing.T) {
	t.Parallel()
	w := newWorld(t, renamedTest, renamedTest)
	claim, _, err := w.identify()
	if !errors.Is(err, proof.ErrUnavailable) {
		t.Errorf("IdentifyClaim = %+v, %v; want %v since %s declares no %s",
			claim, err, proof.ErrUnavailable, testFile, namedTest)
	}
}

func TestReviewHoldsTheDefectAtBaseAndTheFixAtSolution(t *testing.T) {
	t.Parallel()
	w := newWorld(t, greetingTest, greetingTest)
	claim := w.identified()

	mark := w.mark()
	red, err := w.review(claim, true, redReport, 1)
	if err != nil {
		t.Fatalf("red review: %v", err)
	}
	if red.GetExecution().GetOutcome() != failed || red.GetAssertion().GetOutcome() != succeeded {
		t.Errorf("red verdicts = execution %v, assertion %v; want FAILED and an attributable SUCCEEDED",
			red.GetExecution().GetOutcome(), red.GetAssertion().GetOutcome())
	}
	for _, rev := range []string{w.base, w.solution} {
		if !w.ran(mark, rev, testFile) {
			t.Errorf("red review never read %s at %s; commands %q", testFile, rev, w.commands[mark:])
		}
	}

	green, err := w.review(claim, false, greenReport, 0)
	if err != nil {
		t.Fatalf("green review: %v", err)
	}
	if green.GetExecution().GetOutcome() != succeeded || green.GetAssertion().GetOutcome() != succeeded {
		t.Errorf("green verdicts = execution %v, assertion %v; want both SUCCEEDED",
			green.GetExecution().GetOutcome(), green.GetAssertion().GetOutcome())
	}
}

func TestReviewRefusesUnattributableOrWeakenedEvidence(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		solutionTest string
		red          bool
		report       string
		exit         int32
	}{
		"red run failed to build":               {greetingTest, true, buildReport, 1},
		"red TestGreeting passes at the base":   {greetingTest, true, greenReport, 0},
		"named witness absent, package green":   {greetingTest, false, otherReport, 0},
		"TestGreeting weakened at the solution": {weakenedTest, false, greenReport, 0},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, greetingTest, c.solutionTest)
			claim := w.identified()
			pair, err := w.review(claim, c.red, c.report, c.exit)
			if err == nil && pair.GetAssertion().GetOutcome() == succeeded {
				t.Errorf("production held the assertion: %v", pair)
			}
			answer := w.lastReturn()
			if answer == nil {
				t.Fatal("judge returned no ruling, want a ruling that explains the gap")
			}
			if answer["assertion"] == "SUCCEEDED" {
				t.Errorf("judge held the assertion: %v", answer)
			}
			if c.solutionTest == weakenedTest && answer["unweakened"] != false {
				t.Errorf("judge unweakened = %v, want false for a weakened %s", answer["unweakened"], namedTest)
			}
		})
	}
}

func TestJudgeRefusesOtherForms(t *testing.T) {
	t.Parallel()
	w := newWorld(t, greetingTest, greetingTest)
	_, err := claimjudge.Judge(t.Context(), w.call, "Summarize this repository.")
	if !errors.Is(err, claimjudge.ErrUnsupported) {
		t.Errorf("Judge on an unrelated prompt = %v, want %v", err, claimjudge.ErrUnsupported)
	}

	// A stage review of cited observations carries no evidence of its own. internal/journeys/witness judges it.
	receiver := w.receiver()
	req := record("stage/review", receiver.Scope)
	req.State = v1.ProofRecord_OUTCOME_PENDING
	req.Payload = &v1.ProofRecord_Request_{Request: &v1.ProofRecord_Request{
		Receiver: receiver,
		Operation: &v1.ProofRecord_Request_Review{Review: &v1.ProofRecord_Review{
			ObservationIds: []string{"observation"}, ExpectationIds: []string{"expectation"},
			Assertion: namedTest + " passes",
		}},
	}}
	if decision, decideErr := w.model().Decide(t.Context(), proof.Judgment{Request: req}); decideErr == nil {
		t.Errorf("judge answered a stage review: %v", decision)
	}
	if len(w.steps) != 1 || !errors.Is(w.steps[0].err, claimjudge.ErrUnsupported) {
		t.Errorf("stage review steps = %d, judge error %v; want one step refused with %v",
			len(w.steps), w.steps, claimjudge.ErrUnsupported)
	}
	if len(w.commands) != 0 {
		t.Errorf("judge ran %q for forms it does not judge, want nothing", w.commands)
	}
}

// A healthy collector can wrap a failing command. The live verifier called
// both successful on a red witness. Replay that answer against the real schema.
func TestCommandReviewUsesInnerExit(t *testing.T) {
	t.Parallel()
	w := newWorld(t, greetingTest, greetingTest)
	claim := w.identified()
	for _, tc := range []struct {
		red            bool
		report         string
		exit           int32
		want, opposite string
	}{
		{true, redReport, 1, "FAILED", "SUCCEEDED"},
		{false, greenReport, 0, "SUCCEEDED", "FAILED"},
		{true, greenReport, 0, "SUCCEEDED", "FAILED"},
		{false, redReport, 1, "FAILED", "SUCCEEDED"},
	} {
		_, err := w.review(claim, tc.red, tc.report, tc.exit)
		if err != nil {
			t.Fatal(err)
		}
		start := w.steps[len(w.steps)-1].start
		if !strings.Contains(start.Prompt, "inner command") || !strings.Contains(start.Prompt, "execution="+tc.want) {
			t.Errorf("exit %d: missing execution guidance", tc.exit)
		}
		if !strings.Contains(start.Prompt, "one contiguous quote") {
			t.Error("missing verbatim observation guidance")
		}
		answer := w.lastReturn()
		if answer == nil {
			t.Fatal("missing command review")
		}
		for _, outcome := range []string{tc.want, tc.opposite, "MISSING", "CONTRADICTORY"} {
			answer["execution"] = outcome
			raw, encErr := json.Marshal(answer)
			if encErr != nil {
				t.Fatal(encErr)
			}
			if ok := validate(start.Schema, raw) == nil; ok != (outcome != tc.opposite) {
				t.Errorf("exit %d: schema accepts execution=%s: %t", tc.exit, outcome, ok)
			}
		}
	}
}
