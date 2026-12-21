package build

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/node"
	"github.com/joshsymonds/orrery/internal/store"
)

// The fixed facts of the exceptional-run tests: the epic's repository and stored base, the step a ruling starts, and
// the clock the Runner reads.
const (
	excEpicID = "epic-1"
	excRepo   = "/work/orrery"
	excBase   = "b5e1c0de"
	excStepID = "ruling-step"
	excGrant  = "grant-7"
	excAgent  = "orchestrator"
)

// excNow returns the clock of the Runner in these tests, which the run's twelve minutes of running end at.
func excNow() time.Time {
	return time.Date(2026, 12, 6, 15, 0, 0, 0, time.UTC)
}

// excAllChoices returns the four choices a run for a task offers.
func excAllChoices() []enginehost.ExceptionalChoice {
	return []enginehost.ExceptionalChoice{
		enginehost.ExceptionalLetRun, enginehost.ExceptionalRerun, enginehost.ExceptionalMove,
		enginehost.ExceptionalStop,
	}
}

// excCalls is the order the run control and the store were called in, across one ruling.
type excCalls struct{ log []string }

func (c *excCalls) add(call string) { c.log = append(c.log, call) }

// excStore is the Store of an exceptional-run test: it holds one epic whose task 3 is open at its base, records each
// decision the epic gains, and records each try a ruling ends. Calls it does not make panic, since its Store is nil.
// stopped is the process run a stop ended, which the test records once the ruling waits for it (recordStopped), and
// granted is the newest process run of the grant, which the test records for a run that ended on its own (recordGranted).
type excStore struct {
	Store
	calls *excCalls
	epic  store.ChangeRow
	ends  []excEnd

	mu      sync.Mutex
	stopped *store.ProcessRun
	granted *store.ProcessRun
}

// StoppedRun returns the process run the test recorded as the stop's, and whether it has recorded one.
func (s *excStore) StoppedRun(_ context.Context, _ string) (store.ProcessRun, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped == nil {
		return store.ProcessRun{}, false, nil
	}
	return *s.stopped, true, nil
}

// GrantRun returns the process run the test recorded as the grant's newest, and whether it has recorded one.
func (s *excStore) GrantRun(_ context.Context, _ string) (store.ProcessRun, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.granted == nil {
		return store.ProcessRun{}, false, nil
	}
	return *s.granted, true, nil
}

// recordStopped records run as the process run the stop ended, as the store records it once the run's end is written.
func (s *excStore) recordStopped(run store.ProcessRun) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stopped = &run
}

// recordGranted records run as the grant's newest process run, as the store holds it once the run has ended.
func (s *excStore) recordGranted(run store.ProcessRun) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.granted = &run
}

// excEnd is one EndTry a ruling made: the build the try moved from and to, the failure it ended with, and the decision.
type excEnd struct {
	from, to store.TaskBuild
	move     store.RungMove
	park     string
	decision *store.TaskDecision
}

// Epic returns the test's epic, as the store holds it now.
func (s *excStore) Epic(_ context.Context, _ string) (store.ChangeRow, error) {
	return s.epic, nil
}

// RecordDecision appends decision to the epic's decisions.
func (s *excStore) RecordDecision(_ context.Context, _ string, decision store.TaskDecision, _ time.Time) error {
	s.calls.add("RecordDecision")
	s.epic.Decisions = append(s.epic.Decisions, store.EpicDecision{ID: decision.ID, Text: decision.Text})
	return nil
}

// EndTry records the try's end, and appends its decision to the epic's decisions, as the store does in the same write.
func (s *excStore) EndTry(
	_ context.Context, _ string, _ int64, from, to store.TaskBuild, move store.RungMove, park string,
	decision *store.TaskDecision, _ time.Time,
) error {
	s.calls.add("EndTry")
	s.ends = append(s.ends, excEnd{from: from, to: to, move: move, park: park, decision: decision})
	if decision != nil {
		s.epic.Decisions = append(s.epic.Decisions, store.EpicDecision{ID: decision.ID, Text: decision.Text})
	}
	return nil
}

// excRuns is the run control of an exceptional-run test: it records each ruling the run control carries out. The grant
// runs until the test ends it (endGrant), as a granted run does until its call ends.
type excRuns struct {
	calls *excCalls

	mu    sync.Mutex
	ended bool

	stops []grants.RunStop
	looks []excLook
}

// Running reports whether the test's grant still runs, which it does until the test ends it.
func (r *excRuns) Running(string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return !r.ended
}

// endGrant ends the test's grant, as its call ends: it no longer runs.
func (r *excRuns) endGrant() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ended = true
}

// excLook is one LookAgain: the grant looked at again and the delay before it.
type excLook struct {
	grant string
	after time.Duration
}

// StopRun records the stop.
func (r *excRuns) StopRun(stop grants.RunStop) error {
	r.calls.add("StopRun")
	r.stops = append(r.stops, stop)
	return nil
}

// LookAgain records the look.
func (r *excRuns) LookAgain(grant string, after time.Duration) error {
	r.calls.add("LookAgain")
	r.looks = append(r.looks, excLook{grant: grant, after: after})
	return nil
}

// excSteps is the Steps of an exceptional-run test: each Start is sent to starts, and each Status reads the row the
// test holds for the ruling step. The step runs until the test finishes it.
type excSteps struct {
	Steps
	starts chan enginehost.StepStart
	mu     sync.Mutex
	row    store.StepRow
}

// Start sends start to the test and starts the ruling step as running.
func (s *excSteps) Start(_ context.Context, start enginehost.StepStart) (string, error) {
	s.mu.Lock()
	s.row = store.StepRow{ID: excStepID}
	s.mu.Unlock()
	s.starts <- start
	return excStepID, nil
}

// Status returns the ruling step's row as the test holds it.
func (s *excSteps) Status(_ context.Context, id string) (store.StepRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if id != excStepID {
		return store.StepRow{}, store.ErrNoStep
	}
	return s.row, nil
}

// finish ends the ruling step with row.
func (s *excSteps) finish(row store.StepRow) {
	s.mu.Lock()
	defer s.mu.Unlock()
	row.ID = excStepID
	s.row = row
}

// excFixture is a Runner an exceptional-run test runs with. Its wait is armed through armed, which the test runs when
// it wants the ruling to read its step again.
type excFixture struct {
	t      *testing.T
	runner *Runner
	steps  *excSteps
	store  *excStore
	runs   *excRuns
	calls  *excCalls
	armed  chan func()
}

// newExcFixture returns newExcFixtureRoles with the orchestrator role the rulings run under.
func newExcFixture(t *testing.T) *excFixture {
	t.Helper()
	return newExcFixtureRoles(t, excAgent)
}

// newExcFixtureRoles returns a Runner whose store holds the test's epic, whose role file defines the roles named, and
// whose run control and steps record what they are asked to do.
func newExcFixtureRoles(t *testing.T, names ...string) *excFixture {
	t.Helper()
	calls := &excCalls{}
	fx := &excFixture{
		t:     t,
		steps: &excSteps{starts: make(chan enginehost.StepStart, 4)},
		store: &excStore{calls: calls, epic: excEpic()},
		runs:  &excRuns{calls: calls},
		calls: calls,
		armed: make(chan func(), 4),
	}
	config := t.TempDir()
	writeTestRoles(t, config, names...)
	fx.runner = New(Config{
		Store: fx.store, Steps: fx.steps, Runs: fx.runs, Hosts: hostexec.LocalHosts(),
		Getenv: func(name string) string {
			if name == "XDG_CONFIG_HOME" {
				return config
			}
			return ""
		},
		Now: excNow,
	})
	fx.runner.afterFunc = func(_ time.Duration, wake func()) { fx.armed <- wake }
	return fx
}

// excEpic returns the test's epic: task 3, open at its base with nothing built yet.
func excEpic() store.ChangeRow {
	return store.ChangeRow{
		ID: excEpicID, Repository: excRepo, StoredBase: excBase, Host: "orrery-a",
		Tasks: []store.ChangeTask{
			{
				Seq:         3,
				Title:       "Start the steps",
				Deliverable: "Start each step once.",
				Files:       []string{"internal/steps.go"},
				Gate:        "go-test",
				Status:      taskOpen,
				Build:       store.TaskBuild{Stage: StageImplement, Attempt: 1, Base: excBase, Revision: excBase},
			},
		},
	}
}

// excRun returns a granted run of task 3 of the test's epic that is past its failure point, with the choices given.
func excRun(choices ...enginehost.ExceptionalChoice) enginehost.ExceptionalRun {
	since := excNow().Add(-12 * time.Minute)
	exit, killed := 0, false
	return enginehost.ExceptionalRun{
		Host: "orrery-a",
		Run: grants.BoardRun{
			Grant: excGrant, Epic: excEpicID, Ref: "step-1", Task: "T3", Repository: excRepo,
			Workspace: excRepo + "/implement", Command: []string{"go", "test", "./..."}, Since: since,
			Limit: 30 * time.Minute, Machine: "orrery-a-box", Normal: 2 * time.Minute, NormalRuns: 7,
			Point: 4 * time.Minute, Disaster: 25 * time.Minute, Mark: grants.MarkFailure,
		},
		Purpose: "Run the package tests",
		History: []store.ProcessRun{{
			Host: "orrery-a", Started: excNow().Add(-time.Hour), RunUsec: (2 * time.Minute).Microseconds(),
			Exit: &exit, Killed: &killed,
		}},
		Newest:   "--- FAIL: TestSteps",
		KeyLines: []string{"=== RUN TestSteps", "--- FAIL: TestSteps"},
		Load:     node.Load{LoadPercent: 92, MemoryPercent: 40},
		Choices:  choices,
	}
}

// excDone is a ruling step that ended done with result as its return.
func excDone(result string) store.StepRow {
	return store.StepRow{End: endDone, Result: result}
}

// excRule runs Exceptional on run in a goroutine, waits for the ruling to start its step and then to wait on it, ends
// the step with end, and lets the ruling carry on. It returns the step's start and what Exceptional returned.
func (fx *excFixture) excRule(run enginehost.ExceptionalRun, end store.StepRow) (enginehost.StepStart, error) {
	fx.t.Helper()
	result := make(chan error, 1)
	go func() { result <- fx.runner.Exceptional(context.Background(), run) }()
	start := fx.awaitStart(result)
	wake := fx.awaitWake(result)
	fx.steps.finish(end)
	wake()
	return start, <-result
}

// awaitStart returns the start of the ruling step. It fails the test when Exceptional returns before it starts a step.
func (fx *excFixture) awaitStart(result <-chan error) enginehost.StepStart {
	fx.t.Helper()
	select {
	case start := <-fx.steps.starts:
		return start
	case err := <-result:
		fx.t.Fatalf("Exceptional returned %v before it started a ruling step", err)
		return enginehost.StepStart{}
	}
}

// awaitWake returns the wake the ruling arms for its next read of the step. It fails the test when Exceptional returns
// before it arms one.
func (fx *excFixture) awaitWake(result <-chan error) func() {
	fx.t.Helper()
	select {
	case wake := <-fx.armed:
		return wake
	case err := <-result:
		fx.t.Fatalf("Exceptional returned %v before it waited on its ruling step", err)
		return nil
	}
}

// excDecisions returns the decisions of the test's epic, in the order they were recorded.
func (fx *excFixture) excDecisions() []store.EpicDecision {
	return fx.store.epic.Decisions
}

// A ruling prefers exceptional, then orchestrator, then planner, even when later choices are also defined.
func TestExceptionalRulingRunsUnderItsOwnRole(t *testing.T) {
	t.Parallel()
	cases := []struct {
		defined []string
		want    string
	}{
		{[]string{"exceptional", "orchestrator", "planner"}, "exceptional"},
		{[]string{"orchestrator", "planner"}, "orchestrator"},
		{[]string{"planner"}, "planner"},
	}
	for _, tc := range cases {
		t.Run(tc.want, func(t *testing.T) {
			t.Parallel()
			fx := newExcFixtureRoles(t, tc.defined...)
			start, err := fx.excRule(excRun(excAllChoices()...), excDone(
				`{"choice":"let_run","reason":"its output still moves on","nextCheckSeconds":300}`,
			))
			if err != nil {
				t.Fatalf("Exceptional = %v, want nil", err)
			}
			if start.Agent != tc.want {
				t.Errorf("ruling step agent = %q, want %q", start.Agent, tc.want)
			}
		})
	}
}

// excSchemaChoices returns the choices a ruling's schema offers.
func excSchemaChoices(t *testing.T, schema string) []string {
	t.Helper()
	var offered struct {
		Properties struct {
			Choice struct {
				Enum []string `json:"enum"`
			} `json:"choice"`
		} `json:"properties"`
	}
	if err := json.Unmarshal([]byte(schema), &offered); err != nil {
		t.Fatalf("schema %s does not decode: %v", schema, err)
	}
	return offered.Properties.Choice.Enum
}

// TestExceptionalRunWakesOrchestratorPromptHoldsContext: a run past its failure point wakes one read-only step under
// the orchestrator role's agent, at the epic's stored base. Its prompt opens with the role text, which says what the
// step rules on, and holds the task's spec and each fact of the run, and its schema offers only the run's choices.
func TestExceptionalRunWakesOrchestratorPromptHoldsContext(t *testing.T) {
	t.Parallel()
	fx := newExcFixture(t)
	start, err := fx.excRule(excRun(excAllChoices()...), excDone(
		`{"choice":"let_run","reason":"its output still moves on","nextCheckSeconds":300}`,
	))
	if err != nil {
		t.Fatalf("Exceptional = %v, want nil", err)
	}
	if start.Agent != excAgent || !start.ReadOnly || !start.Unjudged || start.Epic != excEpicID ||
		start.Workspace != excRepo || start.Revision != excBase || start.Task != "T3" {
		t.Errorf("ruling step = agent %q read-only %t unjudged %t epic %q workspace %q revision %q task %q, want the "+
			"orchestrator's agent, read-only and unjudged in the epic's repository at its stored base",
			start.Agent, start.ReadOnly, start.Unjudged, start.Epic, start.Workspace, start.Revision, start.Task)
	}
	if !strings.HasPrefix(start.Prompt, strings.TrimRight(exceptionalRole, "\n")) {
		t.Errorf("prompt does not open with the ruling's role text")
	}
	for _, want := range []string{
		"Wall time alone cannot tell a slow run from a stuck one",
		"Letting the run go on is a choice",
		"Deliverable: Start each step once.",
		"Files: internal/steps.go",
		"Gate: go-test",
		"Evidence item: ",
		"Machine: orrery-a-box",
		"Mark: failure, past its failure point",
		"Started 2026-12-06T14:48:00Z, running for 12m0s",
		"Limit: 30m0s",
		"Failure point 4m0s after its start, disaster point 25m0s after its start",
		"Normal run time: 2m0s, the median of 7 runs of this command",
		"Purpose: Run the package tests",
		"- started 2026-12-06T14:00:00Z on orrery-a, ran 2m0s, exit 0",
		"--- FAIL: TestSteps",
		"=== RUN TestSteps",
		"orrery-a: load 92.0%, memory 40.0%",
		"Offered: let_run, rerun, move, stop",
	} {
		if !strings.Contains(start.Prompt, want) {
			t.Errorf("prompt does not hold %q", want)
		}
	}
	if got := excSchemaChoices(t, start.Schema); !slices.Equal(got, []string{"let_run", "rerun", "move", "stop"}) {
		t.Errorf("schema offers %q, want the run's four choices", got)
	}
}

// TestExceptionalRunChoicesOrchestratorLetRun: let_run looks at the run again once its delay has passed, and records
// the ruling as the task's decision, with the reason.
func TestExceptionalRunChoicesOrchestratorLetRun(t *testing.T) {
	t.Parallel()
	fx := newExcFixture(t)
	if _, err := fx.excRule(excRun(excAllChoices()...), excDone(
		`{"choice":"let_run","reason":"its output still moves on","nextCheckSeconds":300}`,
	)); err != nil {
		t.Fatalf("Exceptional = %v, want nil", err)
	}
	if want := []excLook{{grant: excGrant, after: 5 * time.Minute}}; !slices.Equal(fx.runs.looks, want) {
		t.Errorf("looks = %+v, want %+v", fx.runs.looks, want)
	}
	if len(fx.runs.stops) != 0 {
		t.Errorf("stops = %+v, want none: a let_run stops nothing", fx.runs.stops)
	}
	decisions := fx.excDecisions()
	if len(decisions) != 1 || decisions[0].ID != "T3-run-1" ||
		!strings.Contains(decisions[0].Text, excGrant) || !strings.Contains(decisions[0].Text, "5m0s") ||
		!strings.Contains(decisions[0].Text, "its output still moves on") {
		t.Errorf("decisions = %+v, want one T3-run-1 naming the run, its look and the reason", decisions)
	}
}

// TestExceptionalRunChoicesOrchestratorRerun: rerun stops the run with no host, so it reruns on its own host, and
// records the ruling as the task's decision.
func TestExceptionalRunChoicesOrchestratorRerun(t *testing.T) {
	t.Parallel()
	fx := newExcFixture(t)
	if _, err := fx.excRule(excRun(excAllChoices()...), excDone(
		`{"choice":"rerun","reason":"the host was loaded by another run"}`,
	)); err != nil {
		t.Fatalf("Exceptional = %v, want nil", err)
	}
	want := []grants.RunStop{{Grant: excGrant, Reason: "the host was loaded by another run"}}
	if !slices.Equal(fx.runs.stops, want) {
		t.Errorf("stops = %+v, want %+v: a rerun stops the run with no host", fx.runs.stops, want)
	}
	if len(fx.runs.looks) != 0 {
		t.Errorf("looks = %+v, want none", fx.runs.looks)
	}
	decisions := fx.excDecisions()
	if len(decisions) != 1 || decisions[0].ID != "T3-run-1" ||
		!strings.Contains(decisions[0].Text, "reruns on its own host") ||
		!strings.Contains(decisions[0].Text, "the host was loaded by another run") {
		t.Errorf("decisions = %+v, want one T3-run-1 naming the rerun and its reason", decisions)
	}
}

// TestExceptionalRunChoicesOrchestratorMove: move stops the run with the host the ruling names, so the rerun runs
// there, and records the ruling as the task's decision.
func TestExceptionalRunChoicesOrchestratorMove(t *testing.T) {
	t.Parallel()
	fx := newExcFixture(t)
	if _, err := fx.excRule(excRun(excAllChoices()...), excDone(
		`{"choice":"move","reason":"orrery-a is loaded and orrery-b is idle","host":"orrery-b"}`,
	)); err != nil {
		t.Fatalf("Exceptional = %v, want nil", err)
	}
	want := []grants.RunStop{{Grant: excGrant, Host: "orrery-b", Reason: "orrery-a is loaded and orrery-b is idle"}}
	if !slices.Equal(fx.runs.stops, want) {
		t.Errorf("stops = %+v, want %+v: a move stops the run with the host it names", fx.runs.stops, want)
	}
	decisions := fx.excDecisions()
	if len(decisions) != 1 || decisions[0].ID != "T3-run-1" || !strings.Contains(decisions[0].Text, "orrery-b") {
		t.Errorf("decisions = %+v, want one T3-run-1 naming the host", decisions)
	}
}

// excStopTry runs Exceptional on the task's run, whose step returns a stop with reason, and carries the stop out. It
// records stopped as the process run the stop ended once the ruling waits for it, and returns the try the stop ended.
// It fails the test unless the try is not ended before stopped is recorded, and ends once it is.
func (fx *excFixture) excStopTry(reason string, stopped store.ProcessRun) excEnd {
	fx.t.Helper()
	result := make(chan error, 1)
	go func() { result <- fx.runner.Exceptional(context.Background(), excRun(excAllChoices()...)) }()
	fx.awaitStart(result)
	wake := fx.awaitWake(result)
	fx.steps.finish(excDone(`{"choice":"stop","reason":"` + reason + `"}`))
	wake()
	armed := fx.awaitWake(result)
	if len(fx.store.ends) != 0 {
		fx.t.Fatalf("the try ended before the stopped run's end was recorded")
	}
	fx.store.recordStopped(stopped)
	armed()
	if err := <-result; err != nil {
		fx.t.Fatalf("Exceptional = %v, want nil", err)
	}
	if len(fx.store.ends) != 1 {
		fx.t.Fatalf("EndTry calls = %d, want 1", len(fx.store.ends))
	}
	return fx.store.ends[0]
}

// TestRulingStopTaskStopEndsRunAndTry: a stop ends the run for good, and its task's try ends only once the stopped
// run's end is recorded. The try fails with the reason, the stopped run's key lines and its newest output, and the
// planner is handed the task with the same in its park. The decision is written with the try.
func TestRulingStopTaskStopEndsRunAndTry(t *testing.T) {
	t.Parallel()
	fx := newExcFixture(t)
	const reason = "the run hangs on a fifo nothing writes"
	end := fx.excStopTry(reason, store.ProcessRun{
		KeyLines: []string{"=== RUN TestFifo"}, Stdout: "waiting on the fifo", Stderr: "warning: no writer",
	})
	want := []grants.RunStop{{Grant: excGrant, End: true, Reason: reason}}
	if !slices.Equal(fx.runs.stops, want) {
		t.Errorf("stops = %+v, want %+v: a stop ends the run", fx.runs.stops, want)
	}
	if got, want := fx.calls.log, []string{"StopRun", "EndTry"}; !slices.Equal(got, want) {
		t.Errorf("calls = %q, want %q: the run stops before the try ends", got, want)
	}
	if end.to.Stage != StageOrchestrate || !strings.HasPrefix(end.to.Failure, reason) {
		t.Errorf(
			"try moved to stage %q failure %q, want the orchestrate unit failing with the reason",
			end.to.Stage,
			end.to.Failure,
		)
	}
	for _, text := range []string{"=== RUN TestFifo", "waiting on the fifo", "warning: no writer"} {
		if !strings.Contains(end.to.Failure, text) || !strings.Contains(end.park, text) {
			t.Errorf("failure %q or park %q lacks the stopped run's %q", end.to.Failure, end.park, text)
		}
	}
	if end.move.MovedBy != store.MovedByFailDecision || !strings.Contains(end.park, reason) {
		t.Errorf("try moved by %q parked %q, want fail_decision handing the task to the planner with the reason",
			end.move.MovedBy, end.park)
	}
	if end.decision == nil || end.decision.ID != "T3-run-1" || !strings.Contains(end.decision.Text, reason) {
		t.Errorf("try decision = %+v, want T3-run-1 naming the reason", end.decision)
	}
}

// TestRulingStopTaskNoOutputKept: a stopped run whose holder left no exit record kept no output, so its task's try fails
// with the reason and says that no output was kept. A stopped run that kept nothing, and has no output flag, fails with
// the reason alone.
func TestRulingStopTaskNoOutputKept(t *testing.T) {
	t.Parallel()
	const reason = "the run was stopped before its holder wrote an exit record"
	t.Run("no output flag", func(t *testing.T) {
		t.Parallel()
		end := newExcFixture(t).excStopTry(reason, store.ProcessRun{NoOutput: true})
		want := reason + "\nNo output was kept from the stopped run."
		if end.to.Failure != want || !strings.Contains(end.park, want) {
			t.Errorf("failure %q park %q, want %q: the reason and that no output was kept",
				end.to.Failure, end.park, want)
		}
	})
	t.Run("nothing kept", func(t *testing.T) {
		t.Parallel()
		end := newExcFixture(t).excStopTry(reason, store.ProcessRun{})
		if end.to.Failure != reason || !strings.Contains(end.park, reason) {
			t.Errorf("failure %q park %q, want the reason alone %q", end.to.Failure, end.park, reason)
		}
	})
}

// TestRulingStopTaskSendBackRefused: a return that names send_back is refused, and the refusal names stop as the choice
// that takes its place: a stop ends the run now and hands the task to the planner.
func TestRulingStopTaskSendBackRefused(t *testing.T) {
	t.Parallel()
	fx := newExcFixture(t)
	start, err := fx.excRule(excRun(excAllChoices()...), excDone(
		`{"choice":"let_run","reason":"its output still moves on","nextCheckSeconds":300}`,
	))
	if err != nil {
		t.Fatalf("Exceptional = %v, want nil", err)
	}
	want := []string{"send_back is no longer a choice: stop ends the run now and hands the task to the planner"}
	refused := start.ReturnCheck(t.Context(), json.RawMessage(`{"choice":"send_back","reason":"r"}`))
	if !slices.Equal(refused, want) {
		t.Errorf("refusals of send_back = %q, want %q", refused, want)
	}
}

// TestRulingStopTaskDocDescribesStop: the ruling's role text says what stop is for and what happens next, and names
// send_back nowhere.
func TestRulingStopTaskDocDescribesStop(t *testing.T) {
	t.Parallel()
	for _, want := range []string{
		"- stop: the run is ended now as stopped, and nothing reruns it.",
		"broken, whoever broke it, and not when it is only slow.",
		"It keeps its output.",
		"or with your reason alone when no output was kept.",
		"A node check that a ruling stops ends as stopped by a ruling",
		"A stop of an integrate's reproduction ends it unjudged, as a kill at its limit does, and its integrate goes on.",
	} {
		if !strings.Contains(exceptionalRole, want) {
			t.Errorf("role text does not hold %q", want)
		}
	}
	if strings.Contains(exceptionalRole, "send_back") {
		t.Errorf("role text still names send_back")
	}
}

// TestExceptionalRunNoChoiceStopsNothing: a ruling step that ends with no choice is recorded as no choice with why, and
// nothing is stopped. The next ruling on the task is numbered after it.
func TestExceptionalRunNoChoiceStopsNothing(t *testing.T) {
	t.Parallel()
	fx := newExcFixture(t)
	run := excRun(excAllChoices()...)
	if _, err := fx.excRule(run, store.StepRow{End: "stopped", Reason: "the owner stopped the step"}); err != nil {
		t.Fatalf("Exceptional with no choice = %v, want nil", err)
	}
	if len(fx.runs.stops) != 0 || len(fx.runs.looks) != 0 || len(fx.store.ends) != 0 {
		t.Errorf(
			"stops %+v looks %+v tries ended %d, want nothing stopped",
			fx.runs.stops,
			fx.runs.looks,
			len(fx.store.ends),
		)
	}
	decisions := fx.excDecisions()
	if len(decisions) != 1 || decisions[0].ID != "T3-run-1" ||
		!strings.Contains(decisions[0].Text, "made no choice, so nothing is stopped") ||
		!strings.Contains(decisions[0].Text, "the step ended stopped: the owner stopped the step") {
		t.Fatalf("decisions = %+v, want one T3-run-1 recording no choice with why", decisions)
	}
	if _, err := fx.excRule(
		run,
		excDone(`{"choice":"let_run","reason":"it is moving","nextCheckSeconds":60}`),
	); err != nil {
		t.Fatalf("second Exceptional = %v, want nil", err)
	}
	if decisions := fx.excDecisions(); len(decisions) != 2 || decisions[1].ID != "T3-run-2" {
		t.Errorf("decisions = %+v, want the second ruling recorded as T3-run-2", decisions)
	}
}

// TestRulingStopTaskOffersStopOnlyForATask: a run for no task is offered no stop, since no try of a task ends, and its
// ruling is recorded under run-<k>.
func TestRulingStopTaskOffersStopOnlyForATask(t *testing.T) {
	t.Parallel()
	fx := newExcFixture(t)
	run := excRun(excAllChoices()...)
	run.Run.Task = ""
	start, err := fx.excRule(run, excDone(`{"choice":"let_run","reason":"it is moving","nextCheckSeconds":60}`))
	if err != nil {
		t.Fatalf("Exceptional = %v, want nil", err)
	}
	if got := excSchemaChoices(t, start.Schema); !slices.Equal(got, []string{"let_run", "rerun", "move"}) {
		t.Errorf("schema offers %q, want the run's choices without stop", got)
	}
	if decisions := fx.excDecisions(); len(decisions) != 1 || decisions[0].ID != "run-1" {
		t.Errorf("decisions = %+v, want the ruling recorded as run-1", decisions)
	}
}

// TestExceptionalRunReturnCheckRefusesChoicesNotOffered: the return check refuses a choice the run does not offer, a
// let_run with no delay above zero, an empty reason, and a move to the run's own host, and accepts a ruling it offers.
func TestExceptionalRunReturnCheckRefusesChoicesNotOffered(t *testing.T) {
	t.Parallel()
	fx := newExcFixture(t)
	start, err := fx.excRule(
		excRun(enginehost.ExceptionalLetRun, enginehost.ExceptionalRerun, enginehost.ExceptionalMove),
		excDone(`{"choice":"let_run","reason":"its output still moves on","nextCheckSeconds":300}`),
	)
	if err != nil {
		t.Fatalf("Exceptional = %v, want nil", err)
	}
	for _, tc := range []struct{ name, ret, refusal string }{
		{"stop is not offered", `{"choice":"stop","reason":"r"}`, "not one the run offers"},
		{"let_run names no delay", `{"choice":"let_run","reason":"r","nextCheckSeconds":0}`, "nextCheckSeconds 0"},
		{"reason is empty", `{"choice":"rerun","reason":" "}`, "reason is empty"},
		{"move names the run's own host", `{"choice":"move","reason":"r","host":"orrery-a"}`, "the run's own host"},
	} {
		got := start.ReturnCheck(t.Context(), json.RawMessage(tc.ret))
		if !strings.Contains(strings.Join(got, ";"), tc.refusal) {
			t.Errorf("%s: refusals %q, want one naming %q", tc.name, got, tc.refusal)
		}
	}
	move := json.RawMessage(`{"choice":"move","reason":"r","host":"orrery-b"}`)
	if got := start.ReturnCheck(t.Context(), move); len(got) != 0 {
		t.Errorf("a move to another host is refused: %q", got)
	}
}

// TestExceptionalRunSecondCallMergesIntoRunningRuling: while a grant's ruling is under way, a call for the grant gets
// that ruling rather than claiming one of its own, so one step rules on the run. Once the ruling is released, the grant
// can be ruled on again.
func TestExceptionalRunSecondCallMergesIntoRunningRuling(t *testing.T) {
	t.Parallel()
	fx := newExcFixture(t)
	first, claimed := fx.runner.claimRuling(excGrant)
	if !claimed {
		t.Fatalf("first claim of grant %s was not claimed", excGrant)
	}
	second, claimed := fx.runner.claimRuling(excGrant)
	if claimed || second != first {
		t.Errorf("second claim = %p claimed %t, want the first ruling %p unclaimed", second, claimed, first)
	}
	fx.runner.releaseRuling(excGrant)
	if _, claimed := fx.runner.claimRuling(excGrant); !claimed {
		t.Errorf("claim after release was not claimed, want a new ruling")
	}
}

func TestExceptionalScopedFields(t *testing.T) {
	choices := []enginehost.ExceptionalChoice{enginehost.ExceptionalRerun, enginehost.ExceptionalLetRun}
	schema, err := exceptionalSchema(choices)
	if err != nil || strings.Contains(schema, `"host"`) {
		t.Errorf("host offered without move %s %v", schema, err)
	}
	check := exceptionalCheck(enginehost.ExceptionalRun{}, choices, nil)
	for _, raw := range []string{
		`{"status":"done","choice":"rerun","reason":"retry","host":""}`,
		`{"status":"done","choice":"rerun","reason":"retry","nextCheckSeconds":0}`,
		`{"status":"done","choice":"let_run","reason":"moving","nextCheckSeconds":60,"host":"elsewhere"}`,
	} {
		if len(check(t.Context(), []byte(raw))) == 0 {
			t.Error("accepted", raw)
		}
	}
}

const storedExceptionalOffer = `{"type":"object","additionalProperties":false,"required":["status","choice","reason"],` +
	`"properties":{` +
	`"status":{"type":"string","enum":["done"],"description":"done, once the choice is returned"},` +
	`"choice":{"type":"string","enum":["rerun"],"description":"the choice carried out on the run"},` +
	`"reason":{"type":"string","description":"why the run is ruled on so, which is recorded as the epic's decision"},` +
	`"nextCheckSeconds":{"type":"integer",` +
	`"description":"for a continuing run: the seconds until it is looked at again, above zero"},` +
	`"host":{"type":"string","description":"for move: the host the run reruns on, which is not its own"}}}`

func TestExceptionalStoredOffer(t *testing.T) {
	fx := newExcFixture(t)
	row := excDone(`{"status":"done","choice":"rerun","reason":"transient","host":"","nextCheckSeconds":0}`)
	row.Schema = storedExceptionalOffer
	if _, err := fx.excRule(excRun(enginehost.ExceptionalRerun), row); err != nil {
		t.Fatal(err)
	}
	want := []grants.RunStop{{Grant: excGrant, Reason: "transient"}}
	if !slices.Equal(fx.runs.stops, want) {
		t.Fatalf("stops = %v, want %v, decisions = %+v", fx.runs.stops, want, fx.excDecisions())
	}
}

func TestExceptionalStoredOfferLimits(t *testing.T) {
	current, err := exceptionalSchema(excAllChoices())
	if err != nil {
		t.Fatal(err)
	}
	minimal := excDone(`{"status":"done","choice":"rerun","reason":"transient"}`)
	minimal.Schema = current
	if _, why := rulingOfStep(minimal); why != "" {
		t.Fatal(why)
	}
	const rerun = `{"status":"done","choice":"rerun","reason":"transient","host":"","nextCheckSeconds":0}`
	for _, tc := range []struct{ schema, result string }{
		{current, rerun},
		{"", rerun},
		{storedExceptionalOffer, strings.Replace(rerun, `"host":""`, `"host":"elsewhere"`, 1)},
		{storedExceptionalOffer, strings.Replace(rerun, ":0", ":60", 1)},
		{storedExceptionalOffer, `{"status":"done","choice":"stop","reason":"broken"}`},
	} {
		row := excDone(tc.result)
		row.Schema = tc.schema
		if _, why := rulingOfStep(row); why == "" {
			t.Error("accepted", tc.result)
		}
	}

	row := excDone(`{"status":"done","choice":"let_run","reason":"progress","host":"","nextCheckSeconds":60}`)
	row.Schema = strings.Replace(storedExceptionalOffer, `["rerun"]`, `["let_run","rerun"]`, 1)
	fx := newExcFixture(t)
	if _, err = fx.excRule(excRun(enginehost.ExceptionalLetRun, enginehost.ExceptionalRerun), row); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(fx.runs.looks, []excLook{{grant: excGrant, after: time.Minute}}) {
		t.Fatalf("looks = %+v, want one minute", fx.runs.looks)
	}

	fx = newExcFixture(t)
	if _, err = fx.excRule(excRun(enginehost.ExceptionalRerun), row); err == nil || len(fx.runs.looks) != 0 {
		t.Fatal("stored offer authorized a choice the run did not offer")
	}
}
