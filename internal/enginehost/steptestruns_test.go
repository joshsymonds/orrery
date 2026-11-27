package enginehost

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/gates"
	"github.com/joshsymonds/orrery/internal/store"
)

// testRunsStart is the commit the gate step of these tests starts at, which a request that names no revision runs at.
const testRunsStart = "abc1230000000000000000000000000000000000"

// testRunsCommand and testRunsOther are the commands the gate in these tests asks to have run.
const (
	testRunsCommand = "go test ./internal/thing"
	testRunsOther   = "go vet ./internal/thing"
)

// fakeTestRuns is a stepTestRuns over a map of checks by id. Run stores a check that is not stored and records it as
// started, and returns the stored check of an id it holds, as NodeChecks does, and Stored reads the map. Await ends a running check with end, and
// returns any other check as stored. advance, when set, is called by each Await of a running check, so a test moves its
// clock by the time the run took. awaiting, when set, is signaled at each Await of a running check, which then waits
// for release or for ctx to end. ends, when set, gives the ends of the checks in the order they are awaited, the last
// standing for every one after it, in place of end.
type fakeTestRuns struct {
	mu       sync.Mutex
	checks   map[string]store.NodeCheck
	started  []store.NodeCheck
	end      store.NodeCheckEnd
	ends     []store.NodeCheckEnd
	advance  func()
	awaiting chan struct{}
	release  chan struct{}
}

func newFakeTestRuns(end store.NodeCheckEnd) *fakeTestRuns {
	return &fakeTestRuns{checks: map[string]store.NodeCheck{}, end: end}
}

func (f *fakeTestRuns) Run(_ context.Context, check store.NodeCheck) (store.NodeCheck, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if stored, ok := f.checks[check.ID]; ok {
		return stored, nil
	}
	check.State = store.NodeRunning
	if check.NotRun != "" {
		check.State = store.NodeEnded
	} else {
		f.started = append(f.started, check)
	}
	f.checks[check.ID] = check
	return check, nil
}

func (f *fakeTestRuns) Await(ctx context.Context, id string) (store.NodeCheck, error) {
	f.mu.Lock()
	check := f.checks[id]
	f.mu.Unlock()
	if check.State != store.NodeRunning {
		return check, nil
	}
	if f.awaiting != nil {
		f.awaiting <- struct{}{}
		select {
		case <-f.release:
		case <-ctx.Done():
			return store.NodeCheck{}, ctx.Err()
		}
	}
	if f.advance != nil {
		f.advance()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	end := f.end
	if len(f.ends) > 0 {
		end = f.ends[0]
		if len(f.ends) > 1 {
			f.ends = f.ends[1:]
		}
	}
	check.State = store.NodeEnded
	check.Exit, check.Stdout, check.Stderr, check.KeyLines = end.Exit, end.Stdout, end.Stderr, end.KeyLines
	f.checks[id] = check
	return check, nil
}

func (f *fakeTestRuns) Stored(_ context.Context, id string) (store.NodeCheck, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	check, ok := f.checks[id]
	return check, ok, nil
}

// startedChecks returns a copy of the checks Run started.
func (f *fakeTestRuns) startedChecks() []store.NodeCheck {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]store.NodeCheck(nil), f.started...)
}

// testRunsReturn returns a done verdict return of results that asks for the test runs of requests, each a command and
// a revision.
func testRunsReturn(t *testing.T, results []verdictTestEntry, requests ...testRunRequest) json.RawMessage {
	t.Helper()
	raw := verdictTestJSON(t, "done", results, nil)
	var root map[string]json.RawMessage
	if err := json.Unmarshal(raw, &root); err != nil {
		t.Fatalf("decode verdict return: %v", err)
	}
	if requests == nil {
		requests = []testRunRequest{}
	}
	encoded, err := json.Marshal(requests)
	if err != nil {
		t.Fatalf("encode requests: %v", err)
	}
	root[testRunRequestsKey] = encoded
	out, err := json.Marshal(root)
	if err != nil {
		t.Fatalf("encode verdict return: %v", err)
	}
	return out
}

// testRunsUndetermined returns the results of a return that cannot judge the first assertion yet.
func testRunsUndetermined() []verdictTestEntry {
	return []verdictTestEntry{
		verdictTestResult(verdictTestMust, gates.KindMust, "undetermined"),
		verdictTestResult(verdictTestMustNot, gates.KindMustNot, "holds"),
	}
}

// newTestRunsFixture returns a verdict fixture whose agent gate step starts at testRunsStart and runs its test runs on
// runs. configure, when set, changes the step's config further.
func newTestRunsFixture(t *testing.T, runs stepTestRuns, configure func(*stepRunConfig)) *stepLoopFixture {
	t.Helper()
	gate := stepAgentGate("reviewer")
	return newStepDoneFixture(t, func(cfg *stepRunConfig) {
		cfg.schema = gates.VerdictSchema
		cfg.doneValue = stepDefaultDone
		cfg.agentGate = &gate
		cfg.start = testRunsStart

		cfg.checks = runs
		if configure != nil {
			configure(cfg)
		}
	})
}

// TestGateTestRunsRunAsNodeChecksAndRejudge: a return that asks for a test run has it run as a node check of the step,
// `sh -c COMMAND` at the step's commit within the gate's limit, and the session is sent its output to judge again. The
// return that judges with it ends the step.
func TestGateTestRunsRunAsNodeChecksAndRejudge(t *testing.T) {
	t.Parallel()
	runs := newFakeTestRuns(store.NodeCheckEnd{Exit: 1, Stdout: "--- FAIL: TestThing\n", KeyLines: []string{"FAIL"}})
	f := newTestRunsFixture(t, runs, nil)
	_, done := f.start(t)

	f.run.Return(session.TurnEnded{
		StructuredOutput: testRunsReturn(t, testRunsUndetermined(), testRunRequest{Command: testRunsCommand}),
	})
	f.run.Return(session.TurnEnded{StructuredOutput: testRunsReturn(t, verdictTestHolds())})
	waitRunEnd(t, done)

	started := runs.startedChecks()
	want := store.NodeCheck{
		ID: testRunID(stepLoopID, testRunsCommand, testRunsStart, 0), Step: stepLoopID,
		Path: testRunPath(stepLoopID, 1), Revision: testRunsStart, Argv: []string{"sh", "-c", testRunsCommand},
		Limit: 300, State: store.NodeRunning,
	}
	if len(started) != 1 || !reflect.DeepEqual(started[0], want) {
		t.Fatalf("started checks = %+v, want the one check %+v", started, want)
	}
	prompts := f.sessions.continuedPrompts()
	if len(prompts) != 1 {
		t.Fatalf("Continue called %d times, want 1 with the test run's output", len(prompts))
	}
	for _, part := range []string{
		"Test run 1: " + testRunsCommand, "Revision: " + testRunsStart, "Exit: 1", "Key lines:\nFAIL",
		"Stdout (newest bytes):\n--- FAIL: TestThing", "Judge every assertion again",
	} {
		if !strings.Contains(prompts[0].Text, part) {
			t.Errorf("test run prompt lacks %q:\n%s", part, prompts[0].Text)
		}
	}
	if prompts[0].Sender != store.PromptSenderEngine || prompts[0].Round != 1 {
		t.Errorf(
			"test run prompt sender %q round %d, want the engine's for round 1",
			prompts[0].Sender,
			prompts[0].Round,
		)
	}
	row := f.row(t)
	if row.End != stepLoopEndDone || row.Reason != "" {
		t.Fatalf("end = %q reason %q, want done once the re-judged return holds", row.End, row.Reason)
	}
}

// thingFailed returns the output of a run of testRunsCommand whose TestThing failed after took, as go test prints it.
func thingFailed(took, pkgTook, addr string) store.NodeCheckEnd {
	return store.NodeCheckEnd{
		Exit: 1,
		Stdout: "=== RUN   TestThing\n    thing_test.go:12: got " + addr + ", want nil\n--- FAIL: TestThing (" + took +
			")\nFAIL\nFAIL\texample.test/internal/thing\t" + pkgTook + "\n",
		KeyLines: []string{"--- FAIL: TestThing (" + took + ")", "FAIL\texample.test/internal/thing\t" + pkgTook},
	}
}

// thingPassed is the output of a run of testRunsCommand that passed.
func thingPassed() store.NodeCheckEnd {
	return store.NodeCheckEnd{Stdout: "ok  \texample.test/internal/thing\t0.412s\n"}
}

// TestGateTestRunsAskedAgainRunUntilTheirOutputRepeats is the no-progress backstop: a return that asks again for a
// run it was sent the output of runs it again, so a gate can recheck a flaky test, and once two runs of the command at
// the commit showed the same failure, their timings, addresses and ids aside, asking again runs nothing and the
// verdict stands. An undetermined one ends gate_failed with that fact in its reason, for the model that owns the
// gate's outcome.
func TestGateTestRunsAskedAgainRunUntilTheirOutputRepeats(t *testing.T) {
	t.Parallel()
	runs := newFakeTestRuns(store.NodeCheckEnd{})
	runs.ends = []store.NodeCheckEnd{
		thingFailed("0.03s", "0.031s", "0xc0001a2b40"), thingFailed("1.20s", "1.204s", "0xc000ff0010"),
	}
	f := newTestRunsFixture(t, runs, nil)
	_, done := f.start(t)
	request := testRunRequest{Command: testRunsCommand}

	for range 3 {
		f.run.Return(session.TurnEnded{StructuredOutput: testRunsReturn(t, testRunsUndetermined(), request)})
	}
	waitRunEnd(t, done)

	started := runs.startedChecks()
	if len(started) != 2 || started[1].ID != testRunID(stepLoopID, testRunsCommand, testRunsStart, 1) {
		t.Errorf("started %+v, want the first run and its rerun, and nothing once they repeated", started)
	}
	if got := len(f.sessions.continuedTexts()); got != 2 {
		t.Errorf("Continue called %d times, want 2: the third ask is not sent back", got)
	}
	row := f.row(t)
	wantReason := "undetermined: " + verdictTestMust + "; it asked again for test runs whose runs at the same " +
		"commits had already shown the same output twice, so they were not run again: \"" + testRunsCommand +
		"\" at " + testRunsStart
	if row.End != stepLoopEndGateFailed || row.Reason != wantReason {
		t.Fatalf("end = %q reason %q, want gate_failed with reason %q", row.End, row.Reason, wantReason)
	}
}

// TestGateTestRunsFlakyRunsAgainUntilAnOutcomeComesBack: a run whose rerun showed another outcome, a failure and then a
// pass, runs again when asked, and stops only once a run shows an outcome an earlier run of it showed, here the
// failure of the first, not the one just before it.
func TestGateTestRunsFlakyRunsAgainUntilAnOutcomeComesBack(t *testing.T) {
	t.Parallel()
	runs := newFakeTestRuns(store.NodeCheckEnd{})
	runs.ends = []store.NodeCheckEnd{
		thingFailed("0.03s", "0.031s", "0xc0001a2b40"), thingPassed(), thingFailed("2.71s", "2.9s", "0xc00a0b0c0d"),
	}
	f := newTestRunsFixture(t, runs, nil)
	_, done := f.start(t)
	request := testRunRequest{Command: testRunsCommand}

	for range 4 {
		f.run.Return(session.TurnEnded{StructuredOutput: testRunsReturn(t, testRunsUndetermined(), request)})
	}
	waitRunEnd(t, done)

	if got := len(runs.startedChecks()); got != 3 {
		t.Errorf("started %d checks, want 3: fail, pass, then the fail again, which stops it", got)
	}
	if got := len(f.sessions.continuedTexts()); got != 3 {
		t.Errorf("Continue called %d times, want 3", got)
	}
	if row := f.row(t); row.End != stepLoopEndGateFailed || !strings.Contains(row.Reason, "not run again") {
		t.Fatalf("end = %q reason %q, want gate_failed saying the run was not run again", row.End, row.Reason)
	}
}

// TestGateTestRunsRepeatThatHoldsEndsDone: the backstop lets a verdict stand as returned, so a return whose results
// all hold and that asks for a run whose output already repeated ends done.
func TestGateTestRunsRepeatThatHoldsEndsDone(t *testing.T) {
	t.Parallel()
	runs := newFakeTestRuns(store.NodeCheckEnd{})
	f := newTestRunsFixture(t, runs, nil)
	_, done := f.start(t)
	request := testRunRequest{Command: testRunsCommand}

	f.run.Return(session.TurnEnded{StructuredOutput: testRunsReturn(t, testRunsUndetermined(), request)})
	f.run.Return(session.TurnEnded{StructuredOutput: testRunsReturn(t, testRunsUndetermined(), request)})
	f.run.Return(session.TurnEnded{StructuredOutput: testRunsReturn(t, verdictTestHolds(), request)})
	waitRunEnd(t, done)

	if row := f.row(t); row.End != stepLoopEndDone || row.Reason != "" {
		t.Fatalf("end = %q reason %q, want done: the verdict stands", row.End, row.Reason)
	}
}

// TestGateTestRunsWithANewRequestRunOnlyTheNewOne: a return that asks for a run whose output already repeated and a
// new one runs only the new one, and sends both outputs back, the earlier one marked as not run again.
func TestGateTestRunsWithANewRequestRunOnlyTheNewOne(t *testing.T) {
	t.Parallel()
	runs := newFakeTestRuns(store.NodeCheckEnd{Exit: 0, Stdout: "ok\n"})
	f := newTestRunsFixture(t, runs, nil)
	_, done := f.start(t)
	first := testRunRequest{Command: testRunsCommand}
	second := testRunRequest{Command: testRunsOther}

	f.run.Return(session.TurnEnded{StructuredOutput: testRunsReturn(t, testRunsUndetermined(), first)})
	f.run.Return(session.TurnEnded{StructuredOutput: testRunsReturn(t, testRunsUndetermined(), first)})
	f.run.Return(session.TurnEnded{StructuredOutput: testRunsReturn(t, testRunsUndetermined(), first, second)})
	f.run.Return(session.TurnEnded{StructuredOutput: testRunsReturn(t, verdictTestHolds())})
	waitRunEnd(t, done)

	started := runs.startedChecks()
	if len(started) != 3 || testRunCommand(started[2].Argv) != testRunsOther ||
		started[2].Path != testRunPath(stepLoopID, 3) {
		t.Fatalf("started checks = %+v, want the first command in rounds 1 and 2 and the second in round 3", started)
	}
	texts := f.sessions.continuedTexts()
	if len(texts) != 3 {
		t.Fatalf("Continue called %d times, want 3", len(texts))
	}
	const marked = "had already shown the same output twice"
	for _, part := range []string{"Test run 1: " + testRunsCommand, marked, "Test run 2: " + testRunsOther} {
		if !strings.Contains(texts[2], part) {
			t.Errorf("round 3 test run prompt lacks %q:\n%s", part, texts[2])
		}
	}
	if strings.Count(texts[2], marked) != 1 {
		t.Errorf("round 3 prompt marks other than the one repeated run:\n%s", texts[2])
	}
}

// TestGateTestRunsAtARevision: a request's revision is resolved in the step's worktree, so the check runs at its
// commit; a revision that does not resolve is a check that did not run, with why, which the gate is told.
func TestGateTestRunsAtARevision(t *testing.T) {
	t.Parallel()
	dir, start := stepDoneRepo(t)
	runs := newFakeTestRuns(store.NodeCheckEnd{})
	f := newTestRunsFixture(t, runs, func(cfg *stepRunConfig) { cfg.dir = dir })
	_, done := f.start(t)

	f.run.Return(session.TurnEnded{StructuredOutput: testRunsReturn(t, testRunsUndetermined(),
		testRunRequest{Command: testRunsCommand, Revision: "HEAD"},
		testRunRequest{Command: testRunsOther, Revision: "no-such-ref"},
	)})
	f.run.Return(session.TurnEnded{StructuredOutput: testRunsReturn(t, verdictTestHolds())})
	waitRunEnd(t, done)

	started := runs.startedChecks()
	if len(started) != 1 || started[0].Revision != start {
		t.Fatalf("started checks = %+v, want the HEAD request at %s", started, start)
	}
	texts := f.sessions.continuedTexts()
	if len(texts) != 1 || !strings.Contains(texts[0], "Did not run: revision no-such-ref does not resolve") {
		t.Fatalf("Continue texts = %q, want the unresolved revision named as not run", texts)
	}
}

// TestGateTestRunsDoNotCountTowardTheGateLimit: the time the engine spends on the gate's test runs moves on the start
// the gate's limit counts from, and the loop state stores it with the prompt that sends their output.
func TestGateTestRunsDoNotCountTowardTheGateLimit(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	now := time.Unix(1700000000, 0)
	clock := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	runs := newFakeTestRuns(store.NodeCheckEnd{})
	runs.advance = func() {
		mu.Lock()
		defer mu.Unlock()
		now = now.Add(20 * time.Minute)
	}
	f := newTestRunsFixture(t, runs, func(cfg *stepRunConfig) { cfg.now = clock })
	started := f.run.started
	_, done := f.start(t)

	f.run.Return(session.TurnEnded{
		StructuredOutput: testRunsReturn(t, testRunsUndetermined(), testRunRequest{Command: testRunsCommand}),
	})
	f.run.Return(session.TurnEnded{StructuredOutput: testRunsReturn(t, verdictTestHolds())})
	waitRunEnd(t, done)

	prompts := f.sessions.continuedPrompts()
	if len(prompts) != 1 || prompts[0].Loop == nil {
		t.Fatalf("prompts = %+v, want one carrying the loop state", prompts)
	}
	if want := started.Add(20 * time.Minute); !prompts[0].Loop.GateFrom.Equal(want) {
		t.Errorf(
			"stored gate limit start = %v, want %v: the 20 minutes of test runs do not count",
			prompts[0].Loop.GateFrom,
			want,
		)
	}
}

// TestGateTestRunsRefuseOwnerActionsAndStopEndsThem: while the test runs run, the loop takes no owner action, and the
// end of its context leaves the step open with no end stored, as a stop or a shutdown does.
func TestGateTestRunsRefuseOwnerActionsAndStopEndsThem(t *testing.T) {
	t.Parallel()
	runs := newFakeTestRuns(store.NodeCheckEnd{})
	runs.awaiting, runs.release = make(chan struct{}), make(chan struct{})
	f := newTestRunsFixture(t, runs, nil)
	cancel, done := f.start(t)

	f.run.Return(session.TurnEnded{
		StructuredOutput: testRunsReturn(t, testRunsUndetermined(), testRunRequest{Command: testRunsCommand}),
	})
	<-runs.awaiting
	err := f.run.do(t.Context(), func(context.Context) error { return nil })
	if !errors.Is(err, ErrStepGating) {
		t.Errorf("owner action during the test runs = %v, want ErrStepGating", err)
	}
	cancel()
	waitRunEnd(t, done)

	if row := f.row(t); row.End != "" {
		t.Errorf("end = %q, want none stored: the step's end is left to its stop or a restart", row.End)
	}
	if got := len(f.sessions.continuedTexts()); got != 0 {
		t.Errorf("Continue called %d times, want 0", got)
	}
}

// TestGateTestRunsWithoutNodeChecksEndByTheVerdict: a step with no node checks runs no test runs, and its return ends
// by its verdict, which says they were not run.
func TestGateTestRunsWithoutNodeChecksEndByTheVerdict(t *testing.T) {
	t.Parallel()
	f := newTestRunsFixture(t, nil, nil)
	_, done := f.start(t)

	f.run.Return(session.TurnEnded{
		StructuredOutput: testRunsReturn(t, testRunsUndetermined(), testRunRequest{Command: testRunsCommand}),
	})
	waitRunEnd(t, done)

	row := f.row(t)
	want := "undetermined: " + verdictTestMust + "; its test runs were not run: this engine runs no node checks"
	if row.End != stepLoopEndGateFailed || row.Reason != want {
		t.Fatalf("end = %q reason %q, want gate_failed with reason %q", row.End, row.Reason, want)
	}
}

func TestTestRunIDIsTheSameForTheSameRequestAtTheSameCommit(t *testing.T) {
	t.Parallel()
	id := testRunID(stepLoopID, testRunsCommand, testRunsStart, 0)
	if err := checkID(id); err != nil {
		t.Fatalf("testRunID = %q, which a node check refuses: %v", id, err)
	}
	if again := testRunID(stepLoopID, testRunsCommand, testRunsStart, 0); again != id {
		t.Errorf("testRunID of the same request = %q, want %q", again, id)
	}
	for _, other := range []string{
		testRunID("4123456789abcdef0123456789abcdef", testRunsCommand, testRunsStart, 0),
		testRunID(stepLoopID, testRunsOther, testRunsStart, 0),
		testRunID(stepLoopID, testRunsCommand, "def4560000000000000000000000000000000000", 0),
		testRunID(stepLoopID, testRunsCommand, testRunsStart, 1),
	} {
		if other == id {
			t.Errorf("testRunID of another step, command, commit or run = %q, the same id", other)
		}
	}
}
