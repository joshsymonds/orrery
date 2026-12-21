package integration_test

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/build"
	"github.com/joshsymonds/orrery/internal/cli"
	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/gates"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
	"github.com/joshsymonds/orrery/internal/storetest"
)

// The build tests run a planned task's implementer step through the real orreryd, with the fake claude in place of
// claude. The epic is seeded in the store before orreryd starts. Its one task is at the baseline check at its base,
// so the first step the build starts is the implementer's. The roles file names the implementer's agent. The agent is
// a user agent under HOME, because the task worktree sits under the state directory, and no project folder above that
// worktree is under HOME.

// buildRigEpic is the epic the build tests run. Its repository id and slug are synthetic.
const buildRigEpic = "build-0123456/implement-e2e"

// buildRigRole is the role the role file defines for the implementer. The implementer starts under this name, so a role
// file that does not define it leaves the start without a role.
const buildRigRole = "implementer"

// buildRigMarker is the word the fake claude answers with a done return. The task's deliverable carries it, so the
// implementer's brief is the prompt the fake answers.
const buildRigMarker = "ENGINEERDONE"

// The synthetic texts the epic and its task carry. The brief test checks each of them in the prompt the fake reads.
const (
	buildRigTitle       = "Wire the build"
	buildRigDeliverable = "the build runs when the fake claude reads " + buildRigMarker
	buildRigFile        = "wiring.go"
	buildRigGate        = "check"
	buildRigRequirement = "the build runs"
	buildRigExclusion   = "Do not change the store schema"
	buildRigDecision    = "Use one implementer per task"
)

// roleDefinitionsText returns a role-definitions file that gives each of names the claude harness and nothing else: one
// table per name, in the order given.
func roleDefinitionsText(names ...string) string {
	tables := make([]string, 0, len(names))
	for _, name := range names {
		tables = append(tables, fmt.Sprintf("[%q]\nharness = \"claude\"\n", name))
	}
	return strings.Join(tables, "\n")
}

// The baseline fails on the missing owned file. The scripted writer commits the staged implementation.
const buildRigCheck = `if ! test -f wiring.go; then
	echo 'missing wiring.go'
	exit 1
fi
grep -Fx 'package wiring' wiring.go
`

func finishBuildChange(t *testing.T, dir string) {
	t.Helper()
	stepReadoptWrite(t, filepath.Join(dir, buildRigFile), "package wiring\n")
	stepReadoptGit(t, dir, "add", buildRigFile)
	stepReadoptTouch(t, filepath.Join(dir, "fakeclaude.release"))
}

// buildRig is a repository under HOME with one commit, and a store seeded with one planned task whose build is on
// red at that commit. stateDir is the directory orreryd keeps its task worktrees and holders under.
type buildRig struct {
	f        *engineFixture
	scope    string
	stateDir string
	repo     string
	base     string
}

// newBuildRig builds the rig under the fixture's root: the roles file and the agent, the repository, and the seeded
// store.
func newBuildRig(t *testing.T) *buildRig {
	t.Helper()
	f, scope, _ := scopedFixture(t)
	home := filepath.Join(f.root, "home")
	if err := os.Mkdir(home, 0o700); err != nil {
		t.Fatalf("make home: %v", err)
	}
	config := filepath.Join(f.root, "config")
	f.env = append(f.env,
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
		"XDG_CONFIG_HOME="+config, "CLAUDE_CONFIG_DIR="+filepath.Join(home, ".claude"),
	)
	stepReadoptWrite(t, filepath.Join(config, "orrery", "role-definitions.toml"),
		roleDefinitionsText(buildRigRole))

	repo := filepath.Join(home, "repo")
	stepReadoptGit(t, home, "init", "-q", "-b", "main", repo)
	// The fake claude writes its files into the worktree, so they are ignored and the step's clean check passes.
	stepReadoptWrite(t, filepath.Join(repo, ".gitignore"), "fakeclaude.*\n")
	stepReadoptWrite(t, filepath.Join(repo, "README"), "base\n")
	stepReadoptWrite(t, filepath.Join(repo, "check-build"), buildRigCheck)
	// The gate takes its one member of the default pool, which the project file declares for this host.
	host := testHost
	stepReadoptWrite(t, filepath.Join(repo, ".orrery", "project.toml"), fmt.Sprintf(
		"[pools.%s]\nhost = %q\ncap = 1\nmembers = [\"m1\"]\n"+
			"wake = [%q, \"-c\", \"exit 0\"]\nwake_limit = 60\n"+
			"status = [%q, \"-c\", \"exit 0\"]\nstatus_limit = 60\n"+
			"admit = [%q, \"-c\", \"exit 0\"]\nadmit_limit = 60\n",
		gates.DefaultPool, host, f.shell, f.shell, f.shell))
	stepReadoptGit(t, repo, "add", "-A")
	stepReadoptGit(t, repo, "commit", "-q", "-m", "base")
	r := &buildRig{
		f:        f,
		scope:    scope,
		stateDir: filepath.Dir(f.dbPath),
		repo:     repo,
		base:     stepReadoptGit(t, repo, "rev-parse", "HEAD"),
	}
	r.seed(t)
	return r
}

// seed stores the epic over the rig's repository with one planned task, then sets the task's build to red at the
// base. The planner's turn is claimed and completed here, so no planner trigger is pending when orreryd starts.
func (r *buildRig) seed(t *testing.T) {
	t.Helper()
	ctx := t.Context()
	st, err := store.Open(ctx, r.f.dbPath, storetest.NoSync())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	created := time.Unix(1700000000, 0)
	if err = st.CreateEpic(ctx, store.ChangeRow{
		ID:          buildRigEpic,
		Repository:  r.repo,
		Base:        r.base,
		Title:       "Build end to end",
		Approved:    "approved text",
		Intent:      "run one task's implementer step",
		Care:        "severe",
		Approach:    "one implementer",
		ReleaseThen: "release it",
		Checks:      "just check",
		Phase:       "accepted",
		Created:     created,
		Changed:     created,
		Gates: []store.EpicGate{{
			Name: buildRigGate, Argv: []string{r.f.shell, "-c", "exit 0"}, Limit: 60,
		}},
		Requirements: []store.ChangeRequirement{
			{ID: "R1", Text: buildRigRequirement, Evidence: "build test", Kind: "test"},
		},
		Exclusions: []string{buildRigExclusion},
		Decisions:  []store.EpicDecision{{Text: buildRigDecision}},
	}); err != nil {
		t.Fatalf("create epic: %v", err)
	}
	if _, err = st.ClaimTurn(ctx, buildRigEpic, created); err != nil {
		t.Fatalf("claim turn: %v", err)
	}
	if err = st.CompleteTurn(ctx, buildRigEpic, 1, buildRigPlan(), created); err != nil {
		t.Fatalf("complete turn: %v", err)
	}
	epic, err := st.Epic(ctx, buildRigEpic)
	if err != nil {
		t.Fatalf("read epic: %v", err)
	}
	if len(epic.Tasks) != 1 {
		t.Fatalf("epic %s has %d tasks, want 1", buildRigEpic, len(epic.Tasks))
	}
	task := epic.Tasks[0]
	if err = st.SetTaskBuild(ctx, buildRigEpic, task.Seq, task.Build, store.TaskBuild{
		Stage: build.StageRed, Base: r.base, Attempt: 1,
	}); err != nil {
		t.Fatalf("set task build: %v", err)
	}
	if err = st.Close(); err != nil {
		t.Fatalf("close store: %v", err)
	}
}

// buildRigPlan is the planner's return for the one task, task 1. It touches one file, covers R1, and builds at
// buildRigGate.
func buildRigPlan() store.PlannerTurnResult {
	return store.PlannerTurnResult{
		Tasks: []store.EpicTaskInput{{
			Title:        buildRigTitle,
			Deliverable:  buildRigDeliverable,
			Files:        []string{buildRigFile},
			Requirements: []string{"R1"},
			Gate:         buildRigGate,
			Evidence: evidence.Item{
				Kind: evidence.KindTest, Tests: []string{"check-build"}, Capture: []string{"/bin/sh", "check-build"},
				Limit: 60, Conclusion: buildRigRequirement, Judge: "verifier",
			},
		}},
		Outline: "One task",
		Outcome: "the build runs",
	}
}

// stepID returns the id of task 1's implementer step at attempt 1, the id orreryd derives for it.
func (r *buildRig) stepID() string {
	return build.StepID(buildRigEpic, 1, build.StageImplement, 1, 0, 0, 0)
}

// stepDir returns the worktree the implementer step of task 1 runs in: the task's implement worktree under the task
// worktrees of the state directory, which every implementer step of the task shares.
func (r *buildRig) stepDir() string {
	return build.ImplementWorktree(r.stateDir, buildRigEpic, store.ChangeTask{Seq: 1})
}

// epics returns the Epics client of the session socket.
func (r *buildRig) epics() enginev1connect.EpicsClient {
	return enginev1connect.NewEpicsClient(r.f.client, cli.SessionBaseURL)
}

// steps returns the Steps client of the session socket.
func (r *buildRig) steps() enginev1connect.StepsClient {
	return enginev1connect.NewStepsClient(r.f.client, cli.SessionBaseURL)
}

// epic returns the epic as the Epics service reports it.
func (r *buildRig) epic(t *testing.T) *v1.StoredEpic {
	t.Helper()
	resp, err := r.epics().GetEpic(t.Context(), connect.NewRequest(&v1.GetEpicRequest{Id: buildRigEpic}))
	if err != nil {
		t.Fatalf("get epic %s: %v", buildRigEpic, err)
	}
	return resp.Msg.GetEpic()
}

// task returns task 1 of the epic as the Epics service reports it, with its build.
func (r *buildRig) task(t *testing.T) *v1.EpicTask {
	t.Helper()
	tasks := r.epic(t).GetTasks()
	if len(tasks) != 1 {
		t.Fatalf("epic %s has %d tasks, want 1", buildRigEpic, len(tasks))
	}
	return tasks[0]
}

// awaitStep runs daemon's flow, a pass at a time, until task 1 holds step id as its build's current step.
func (r *buildRig) awaitStep(t *testing.T, daemon *orreryProcess, ack string, id string) {
	t.Helper()
	r.passUntil(t, daemon, ack, func() bool { return r.taskAlive(t).GetStep() == id })
}

// Drive the task to green, then wait for the controller to record the candidate check.
// The restart must keep the failing baseline and run the same check once at the writer's commit.
func (r *buildRig) awaitGreen(t *testing.T, daemon *orreryProcess, ack string) {
	t.Helper()
	r.passUntil(t, daemon, ack, func() bool { return r.taskAlive(t).GetStage() == build.StageGreen })
	candidate := r.task(t).GetRevision()
	receipts := func() []sqlcgen.EpicNodeCheck {
		return slices.DeleteFunc(r.checkRows(t), func(row sqlcgen.EpicNodeCheck) bool {
			return !strings.HasPrefix(row.Path, "T1/")
		})
	}
	r.passUntil(t, daemon, ack, func() bool {
		r.taskAlive(t)
		return len(receipts()) >= 2
	})
	waitUntil(t, func() bool {
		checks := receipts()
		if len(checks) != 2 {
			t.Fatalf("want one baseline and one candidate check, got %+v", checks)
		}
		red, green := checks[0], checks[1]
		if green.Revision == r.base {
			red, green = green, red
		}
		if green.State != store.NodeEnded {
			return false
		}
		if red.Revision != r.base || red.Exit != 1 || strings.TrimSpace(red.Stdout) != "missing wiring.go" ||
			green.Revision != candidate || green.Exit != 0 || strings.TrimSpace(green.Stdout) != "package wiring" ||
			green.Argv != red.Argv || red.NotRun != "" || green.NotRun != "" || red.TimedOut != 0 || green.TimedOut != 0 {
			t.Fatalf("unexpected baseline and candidate checks: %+v", checks)
		}
		return true
	})
}

// taskAlive returns task 1, failing the test at once when the task has failed: a failed task starts no step and
// reaches no stage, so a wait on either would never end.
func (r *buildRig) taskAlive(t *testing.T) *v1.EpicTask {
	t.Helper()
	task := r.task(t)
	if task.GetStatus() == "failed" {
		t.Fatalf("task 1 failed while the test waited on it: %q", task.GetFailure())
	}
	return task
}

// passUntil signals daemon, which runs with --flow-ticks at ack, to run its flow one pass at a time until done reports
// true. Each pass is awaited in ack, so done reads the store after the pass's writes. A pass that has nothing to do
// changes nothing, so the loop also waits for work outside the flow, such as a fake claude's turn. It has no deadline
// of its own.
func (r *buildRig) passUntil(t *testing.T, daemon *orreryProcess, ack string, done func() bool) {
	t.Helper()
	for !done() {
		r.signalPass(t, daemon, ack)
	}
}

// taskSteps returns the labeled steps of task 1, oldest first, as ListSteps reports them.
func (r *buildRig) taskSteps(t *testing.T) []*v1.Step {
	t.Helper()
	resp, err := r.steps().ListSteps(t.Context(), connect.NewRequest(&v1.ListStepsRequest{
		Epic: buildRigEpic,
		Task: "T1",
	}))
	if err != nil {
		t.Fatalf("list steps of task 1: %v", err)
	}
	return resp.Msg.GetSteps()
}

// stepRow returns the row of step id as the Steps service reports it.
func (r *buildRig) stepRow(t *testing.T, id string) *v1.Step {
	t.Helper()
	resp, err := r.steps().StepStatus(t.Context(), connect.NewRequest(&v1.StepStatusRequest{Id: id}))
	if err != nil {
		t.Fatalf("read step %s: %v", id, err)
	}
	return resp.Msg.GetStep()
}

// awaitEnd waits until step id, which daemon runs, has ended, and returns its row (see awaitStepEnd).
func (r *buildRig) awaitEnd(t *testing.T, daemon *orreryProcess, id string) *v1.Step {
	t.Helper()
	return awaitStepEnd(t, daemon, r.steps(), id)
}

// awaitStepEnd polls steps until step id has ended, and returns its row. daemon is the orreryd that runs the step, the
// one producer of its end: the wait fails, naming daemon's log, once daemon has exited with the step still open, and
// when a read fails. It has no deadline of its own; a wait the test binary's timeout ends leaves daemon's log on disk.
func awaitStepEnd(
	t *testing.T, daemon *orreryProcess, steps enginev1connect.StepsClient, id string,
) *v1.Step {
	t.Helper()
	ticker := time.NewTicker(pollEvery)
	defer ticker.Stop()
	for {
		resp, err := steps.StepStatus(t.Context(), connect.NewRequest(&v1.StepStatusRequest{Id: id}))
		if err != nil {
			t.Fatalf("read step %s: %v; %s log %s", id, err, daemon.name, daemon.logPath)
		}
		if step := resp.Msg.GetStep(); step.GetEnd() != "" {
			return step
		}
		select {
		case <-daemon.done:
			t.Fatalf("step %s never ended: %s exited first (%v); log %s",
				id, daemon.name, daemon.waitErr, daemon.logPath)
		case <-ticker.C:
		}
		stopIfFailed(t)
	}
}

// pause pauses the epic. A paused epic starts no evidence run, so a task whose build reaches green stays at green.
func (r *buildRig) pause(t *testing.T) {
	t.Helper()
	if _, err := r.epics().
		PauseEpic(t.Context(), connect.NewRequest(&v1.PauseEpicRequest{Id: buildRigEpic})); err != nil {
		t.Fatalf("pause epic %s: %v", buildRigEpic, err)
	}
}
