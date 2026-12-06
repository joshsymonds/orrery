package build

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/store"
)

// keepsSessionReason is the watch evidence the held implementer step of these tests carries.
const keepsSessionReason = "the owned test asserts the old shape and the spec keeps it"

// errSessionRefused is what a sessionSteps returns for a call the engine refuses.
var errSessionRefused = errors.New("engine refused the call")

// sessionSteps is the engine's side of a step its escalation holds, over the passSteps that records the calls. An end
// ends the held step escalated with its evidence as reason, and a resume clears its hold, as the engine does.
// endRefused and resumeRefused make the engine refuse that call: it returns an error and leaves the step as it was.
type sessionSteps struct {
	*passSteps
	endRefused, resumeRefused bool
}

// EndEscalated ends the held step id escalated, with the evidence its hold keeps as reason, unless the end is refused.
func (s sessionSteps) EndEscalated(ctx context.Context, id string) error {
	if s.endRefused {
		return errSessionRefused
	}
	row := s.rows[id]
	row.End, row.Reason, row.LoopEscalated = enginehost.EndEscalated, row.LoopEscalated, ""
	s.rows[id] = row
	return s.passSteps.EndEscalated(ctx, id)
}

// ResumeEscalated clears the hold of step id, which then runs on with the text as its nudge, unless the resume is
// refused.
func (s sessionSteps) ResumeEscalated(ctx context.Context, id, text string) error {
	if s.resumeRefused {
		return errSessionRefused
	}
	row := s.rows[id]
	row.LoopEscalated = ""
	s.rows[id] = row
	return s.passSteps.ResumeEscalated(ctx, id, text)
}

// withSteps replaces the Steps of f's runner with steps, over the same store, evidence and state directory.
func (f *passFixture) withSteps(steps Steps) {
	f.runner = New(Config{
		Store: f.store, Steps: steps, Evidence: f.evidence, Getenv: f.getenv, StateDir: f.stateDir, Now: passClock,
	})
}

// keepsSessionFixture returns a fixture whose task 1 has its implementer step at attempt 1 held by an escalation with
// the watch evidence reason, after one pass: the build is at orchestrate on that held step, and its orchestrator turn
// is started. Its steps are a sessionSteps. It returns the fixture and the held step's id.
func keepsSessionFixture(t *testing.T, reason string) (*passFixture, string) {
	t.Helper()
	f := newPassFixture(t)
	f.withSteps(sessionSteps{passSteps: f.steps})
	f.writeRoles("orchestrator = \"" + orchAgent + "\"\nplanner = \"" + plannerAgent + "\"\n")
	guardStartImplementer(f)
	step := passStep(StageImplement, 1, 0)
	f.steps.rows[step] = store.StepRow{
		ID: step, LoopEscalated: reason, Workspace: f.steps.rows[step].Workspace, Schema: ImplementerSchema,
	}
	f.pass()
	if build := f.task().Build; build.Stage != StageOrchestrate || build.Step != step {
		t.Fatalf("build = %+v, want orchestrate on the held step %s", build, step)
	}
	if f.startCount(orchID(0, 0)) != 1 {
		t.Fatalf("orchestrator started %d times, want once", f.startCount(orchID(0, 0)))
	}
	return f, step
}

// TestEscalateKeepsSessionConvergingRulingResumes: an orchestrator's rerun by the implementer that changes nothing and
// waits on no task, on a request its escalation holds, resumes the held session with the ruling as its nudge. The build
// returns to implement on the same step and rerun, no step starts, no spec version is stored, and the decision is
// recorded as the request's. The resumed step then waits for its own end.
func TestEscalateKeepsSessionConvergingRulingResumes(t *testing.T) {
	t.Parallel()
	const ruling = "the step is converging on the owned test, so keep its session"
	f, step := keepsSessionFixture(t, keepsSessionReason)
	starts, versions := len(f.steps.starts), len(f.task().Versions)
	f.endOrchestrator(orchID(0, 0), orchReturn(t, map[string]any{
		"decision": "rerun", "writer": writerImplementer, "reason": ruling,
	}))
	f.pass()
	if want := []escalationCall{{id: step, text: "The orchestrator ruled: " + ruling}}; !reflect.DeepEqual(
		f.steps.escalations, want,
	) {
		t.Fatalf("escalation calls = %+v, want the resume %+v alone", f.steps.escalations, want)
	}
	build := f.task().Build
	if build.Stage != StageImplement || build.Step != step || build.Rerun != 0 || build.Held != "" {
		t.Fatalf("build = %+v, want implement on the held step %s at rerun 0", build, step)
	}
	epic := f.epic()
	last := epic.Decisions[len(epic.Decisions)-1]
	if last.ID != "T1-request-1" || last.Text != "T1 rerun (escalated): "+ruling {
		t.Errorf("last decision = %s %q, want T1-request-1 recording the ruling", last.ID, last.Text)
	}
	if got := len(f.task().Versions); got != versions {
		t.Errorf("versions = %d, want %d: a ruling that changes no spec stores no version", got, versions)
	}
	if got := len(f.steps.starts); got != starts {
		t.Errorf("the ruling started %d steps, want none: the session goes on", got-starts)
	}
}

// TestEscalateKeepsSessionSpecChangeEndsIt: a re_brief on a request its escalation holds ends the held step first, as
// an escalated step is ended, and no resume is sent. The build then starts the next step as an implementer's rerun does.
func TestEscalateKeepsSessionSpecChangeEndsIt(t *testing.T) {
	t.Parallel()
	f, step := keepsSessionFixture(t, keepsSessionReason)
	f.endOrchestrator(orchID(0, 0), orchReturn(t, map[string]any{
		"decision": "re_brief", "writer": writerImplementer, "reason": "the spec keeps the old shape",
		"version": versionWith(map[string]any{
			"changed": []string{"deliverable"}, "deliverable": "Build the thing without the old shape",
		}),
	}))
	f.pass()
	if want := []escalationCall{{id: step, end: true}}; !reflect.DeepEqual(f.steps.escalations, want) {
		t.Fatalf("escalation calls = %+v, want the end %+v alone", f.steps.escalations, want)
	}
	if build := f.task().Build; build.Stage != StageImplement || build.Rerun != 1 {
		t.Fatalf("build = %+v, want implement at rerun 1", build)
	}
	next := StepID(passEpic, 1, StageImplement, 1, 1, 0, 0)
	if got := f.startCount(next); got != 1 {
		t.Errorf("the next implementer step started %d times, want once", got)
	}
}

// TestEscalateKeepsSessionBlockedReturnEndsIt: a blocked return of the orchestrator on a request its escalation holds
// ends the held step first, as an escalated step is ended, and hands the undecided request to the planner: no resume is
// sent, and the build holds parked on the orchestrate unit.
func TestEscalateKeepsSessionBlockedReturnEndsIt(t *testing.T) {
	t.Parallel()
	f, step := keepsSessionFixture(t, keepsSessionReason)
	f.blockOrchestrator(orchID(0, 0), "the prompt does not say which field the spec means")
	f.pass()
	if want := []escalationCall{{id: step, end: true}}; !reflect.DeepEqual(f.steps.escalations, want) {
		t.Fatalf("escalation calls = %+v, want the end %+v alone", f.steps.escalations, want)
	}
	build := f.task().Build
	if build.Stage != StageOrchestrate || build.Step != step || build.Held != HeldParked {
		t.Errorf("build = %+v, want the request held parked at orchestrate on %s", build, step)
	}
	if !f.task().Park.Parked() {
		t.Errorf("task is not parked for the planner")
	}
}

// TestEscalateKeepsSessionResumedStepStoresTheRulingOnly: when an earlier pass already resumed the held step, its hold
// is cleared and it runs on, so a ruling that the request still decides resumes nothing again. The build returns to
// implement on the same step, with the decision stored, and no step is nudged or started.
func TestEscalateKeepsSessionResumedStepStoresTheRulingOnly(t *testing.T) {
	t.Parallel()
	f, step := keepsSessionFixture(t, keepsSessionReason)
	f.steps.rows[step] = store.StepRow{ID: step, Workspace: f.steps.rows[step].Workspace, Schema: ImplementerSchema}
	starts := len(f.steps.starts)
	f.endOrchestrator(orchID(0, 0), orchReturn(t, map[string]any{
		"decision": "rerun", "writer": writerImplementer, "reason": "the session keeps its work",
	}))
	f.pass()
	if len(f.steps.escalations) != 0 {
		t.Errorf("escalation calls = %+v, want none: the step is no longer held", f.steps.escalations)
	}
	if got := len(f.steps.starts); got != starts {
		t.Errorf("the ruling started %d steps, want none", got-starts)
	}
	if build := f.task().Build; build.Stage != StageImplement || build.Step != step || build.Rerun != 0 {
		t.Errorf("build = %+v, want implement on %s at rerun 0", build, step)
	}
}

// TestEscalateKeepsSessionRefusedCallWaitsForTheNextPass: when the engine refuses the end of a held step, or its
// resume, the ruling is carried out no further: nothing is stored, no decision is recorded, and the request stays as it
// was for the next pass.
func TestEscalateKeepsSessionRefusedCallWaitsForTheNextPass(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		ruling map[string]any
		refuse sessionSteps
	}{
		{
			name: "end",
			ruling: map[string]any{
				"decision": "re_brief", "writer": writerImplementer, "reason": "the spec keeps the old shape",
				"version": versionWith(map[string]any{
					"changed": []string{"deliverable"}, "deliverable": "Build the thing without the old shape",
				}),
			},
			refuse: sessionSteps{endRefused: true},
		},
		{
			name: "resume",
			ruling: map[string]any{
				"decision": "rerun", "writer": writerImplementer, "reason": "the step is converging",
			},
			refuse: sessionSteps{resumeRefused: true},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f, _ := keepsSessionFixture(t, keepsSessionReason)
			f.endOrchestrator(orchID(0, 0), orchReturn(t, tc.ruling))
			before := f.task().Build
			decisions := len(f.epic().Decisions)
			refuse := tc.refuse
			refuse.passSteps = f.steps
			f.withSteps(refuse)
			f.pass()
			if got := f.task().Build; !reflect.DeepEqual(got, before) {
				t.Errorf("build = %+v, want it unchanged at %+v", got, before)
			}
			if got := len(f.epic().Decisions); got != decisions {
				t.Errorf("decisions = %d, want %d: a refused call records no decision", got, decisions)
			}
			if len(f.steps.escalations) != 0 {
				t.Errorf("escalation calls = %+v, want none: the engine refused each", f.steps.escalations)
			}
		})
	}
}
