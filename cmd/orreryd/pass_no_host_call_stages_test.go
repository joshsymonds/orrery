package main

import (
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/build"
	"github.com/joshsymonds/orrery/internal/store"
)

// Synthetic names and values only. Each stage's epics run on the controller's own host, over repositories under
// t.TempDir(), so each host call a stage makes reaches the controller's node (controllerNodeFleet), whose host orreryd wraps with the guard.
const (
	passStageDesign    = "orrery-2c3d4e5/design-pass-held"
	passStageHeld      = "orrery-2c3d4e5/pass-held"
	passStageFrom      = "orrery-2c3d4e5/pass-held-predecessor"
	passStageWriter    = "conversation-pass-held"
	passStageRedCost   = "orrery-2c3d4e5/pass-red-cost"
	passStageIntegrate = "orrery-2c3d4e5/pass-integrate"
	// passStageBatch names the host call that prepares an integrate batch, as hostCallName names it.
	passStageBatch = "work integrate"
)

// TestPassNoHostCallStages checks that the interpreter's pass makes no host call in each stage an epic passes through:
// held, red and cost, building and integrating. TestPassNoHostCallPlannerAndParkTurns covers planning. Each subtest
// starts orreryd over the controller's host, wired as the wired rig is, with the guard's log and the recorder of the
// pass's host calls. Each waits on a signal that the stage has run, and checks that orreryd logged no guard line and
// the recorder saw no call on the pass.
func TestPassNoHostCallStages(t *testing.T) {
	t.Parallel()
	t.Run("held", func(t *testing.T) {
		t.Parallel()
		rig := startStageRig(t, seedPassHeld, passStageHeld, passStageFrom)
		if err := rig.st.EndEpic(t.Context(), passStageFrom, "released", "Released.", nil,
			time.Unix(passWiringStamp, 0)); err != nil {
			t.Fatalf("release %s: %v", passStageFrom, err)
		}
		awaitPassWiring(t, rig, "the held epic's cost run to pass",
			func() bool { return passedRun(rig.state(t, passStageHeld).runs, passCostPath) })
		rig.assertStageQuiet(t)
	})

	t.Run("red_and_cost", func(t *testing.T) {
		t.Parallel()
		rig := startStageRig(t, seedPassRedCost, passStageRedCost)
		awaitPassWiring(t, rig, "the red_and_cost epic's cost run to pass",
			func() bool { return passedRun(rig.state(t, passStageRedCost).runs, passCostPath) })
		rig.assertStageQuiet(t)
	})

	t.Run("building", func(t *testing.T) {
		t.Parallel()
		rig := startStageRig(t, seedPassBuilding, buildWiringEpic)
		awaitPassWiring(t, rig, "the building epic to create its branch and park", func() bool {
			row := rig.state(t, buildWiringEpic).row
			return row.Branch == "created" && row.Parked != ""
		})
		rig.assertStageQuiet(t)
	})

	t.Run("integrating", func(t *testing.T) {
		t.Parallel()
		rig := startStageRig(t, seedPassIntegrate, passStageIntegrate)
		call := awaitOpenCall(t, rig, passStageIntegrate, passStageBatch)
		rig.hostEnded(t, passStageIntegrate, call.Seq)
		rig.assertStageQuiet(t)
	})
}

// startStageRig starts orreryd over the controller's host, wired as startPassRig wires it: its Hosts are guarded, and
// its guard log and the recorder of the pass's host calls are kept. seed stores the epics of the stage before the
// controller starts, so its start pass reads them, and epics are the stage's epics, which a failed wait names. Its
// clock never fires, so no node wait runs on a real clock.
func startStageRig(t *testing.T, seed func(t *testing.T, st *store.Store), epics ...string) *passRig {
	t.Helper()
	st, getenv, path := openEventWakeStore(t)
	seed(t, st)
	rig := &passRig{
		st: st, storePath: path, logs: &logBuffer{}, recorder: &passCallRecorder{}, controllers: epics,
	}
	opts := options{
		socket:    filepath.Join(getenv("XDG_STATE_HOME"), "orreryd.sock"),
		nodeClock: newRestartClock(make(chan struct{}, 1)),
		hostWrap:  rig.recorder.wrap,
	}
	rig.wake = passWake(t, st, &opts)
	opts.fleet = controllerNodeFleet(t, st, passWiringController, opts, getenv)
	logger := slog.New(slog.NewTextHandler(rig.logs, nil))
	host, err := startSessions(t.Context(), opts, passWiringController, st, &recordingRouter{}, logger, getenv)
	if err != nil {
		t.Fatalf("startSessions: %v", err)
	}
	rig.host = host
	rig.stop = sync.OnceValue(host.stop)
	t.Cleanup(func() {
		if err := rig.stop(); err != nil {
			t.Errorf("stop sessions: %v", err)
		}
	})
	return rig
}

// assertStageQuiet stops orreryd, which returns once no pass is under way and no drive runs, so the stage's pass has
// ended, and then fails the test for each host call the pass made.
func (rig *passRig) assertStageQuiet(t *testing.T) {
	t.Helper()
	if err := rig.stop(); err != nil {
		t.Errorf("stop sessions: %v", err)
	}
	rig.assertNoPassCall(t)
}

// awaitOpenCall waits until epic has an open host call whose name starts with prefix, and returns that call as it was
// read.
func awaitOpenCall(t *testing.T, rig *passRig, epic, prefix string) store.HostCall {
	t.Helper()
	var call store.HostCall
	what := fmt.Sprintf("the open host call of %s, whose name starts with %q", epic, prefix)
	awaitPassWiring(t, rig, what, func() bool {
		s := rig.state(t, epic)
		call = s.call
		return s.open && strings.HasPrefix(s.call.Call, prefix)
	})
	return call
}

// seedPassHeld stores passStageHeld, a contract's epic held behind passStageFrom, its predecessor, which is accepted
// and has not shipped. Both are in one design, and the predecessor's epic is accepted over a repository whose origin
// the held start fetches. The test ships the predecessor once the controller runs, which starts the held epic.
func seedPassHeld(t *testing.T, st *store.Store) {
	t.Helper()
	ctx := t.Context()
	created := time.Unix(passWiringStamp, 0)
	repo, base := buildWiringRepo(t)
	origin := filepath.Join(t.TempDir(), "origin.git")
	buildWiringGit(t, repo, "clone", "-q", "--bare", repo, origin)
	buildWiringGit(t, repo, "remote", "add", "origin", origin)
	if err := st.CreateDesign(ctx, store.Design{
		ID: passStageDesign, Title: "Held start", Conversation: passStageWriter, Created: created,
	}); err != nil {
		t.Fatalf("create design %s: %v", passStageDesign, err)
	}
	passStageContract(t, st, passStageFrom, repo, created)
	passStageEpic(t, st, passStageFrom, repo, base, created)
	passStageContract(t, st, passStageHeld, repo, created)
	if err := st.AddDesignEdge(ctx, passStageDesign, passStageHeld, passStageFrom, "", created); err != nil {
		t.Fatalf("add design edge after %s: %v", passStageFrom, err)
	}
	passStageEpic(t, st, passStageHeld, repo, "", created)
}

// passStageContract proposes and accepts the contract id in passStageDesign over repo.
func passStageContract(t *testing.T, st *store.Store, id, repo string, created time.Time) {
	t.Helper()
	ctx := t.Context()
	if err := st.ProposeContractInDesign(ctx, passStageDesign, id, store.ContractVersion{
		Version: 1, Repository: repo, Title: "Contract " + id, Care: "serious", Body: "{}",
		Words: "Propose the contract", Writer: passStageWriter, At: created.Unix(),
	}); err != nil {
		t.Fatalf("propose contract %s: %v", id, err)
	}
	if err := st.AcceptContract(ctx, id, store.ContractChange{
		Words: "Accept the contract", At: created.Unix() + 1,
	}); err != nil {
		t.Fatalf("accept contract %s: %v", id, err)
	}
}

// passStageEpic stores the contract epic id on the controller over repo at base. It is held when a predecessor has not
// shipped, so an epic with an empty base is held until its start fetches origin.
func passStageEpic(t *testing.T, st *store.Store, id, repo, base string, created time.Time) {
	t.Helper()
	if err := st.CreateContractEpic(t.Context(), store.ChangeRow{
		ID:          id,
		Host:        passWiringController,
		Repository:  repo,
		Base:        base,
		Title:       "Run the flow",
		Approved:    "approved text",
		Intent:      "plan the next tasks",
		Care:        "serious",
		Approach:    "one planner turn",
		ReleaseThen: "release it",
		Checks:      "just check",
		Phase:       "accepted",
		Created:     created,
		Changed:     created,
		PhaseAt:     created,
		Requirements: []store.ChangeRequirement{
			{ID: "R1", Text: "the flow runs", Evidence: "wiring test", Kind: "test"},
		},
	}, 1); err != nil {
		t.Fatalf("create contract epic %s: %v", id, err)
	}
}

// seedPassRedCost stores passStageRedCost, an accepted epic on the controller over its own repository, so its red and
// cost runs pass at its base.
func seedPassRedCost(t *testing.T, st *store.Store) {
	t.Helper()
	repo, base := buildWiringRepo(t)
	createPassEpic(t, st, passStageRedCost, passWiringController, repo, base, time.Unix(passWiringStamp, 0))
}

// seedPassBuilding stores the synthetic epic of the build wiring test, planned with its one task at the implement
// stage. Its build starts from that plan, and the epic parks when no role file names its implementer.
func seedPassBuilding(t *testing.T, st *store.Store) {
	t.Helper()
	ctx := t.Context()
	repo, base := buildWiringRepo(t)
	createBuildWiringEpic(t, st, repo, base)
	planBuildWiringTask(t, st)
	epic, err := st.Epic(ctx, buildWiringEpic)
	if err != nil {
		t.Fatalf("read epic: %v", err)
	}
	task := epic.Tasks[0]
	if err := st.SetTaskBuild(ctx, buildWiringEpic, task.Seq, task.Build, store.TaskBuild{
		Stage: build.StageImplement, Base: base, Attempt: 1,
	}); err != nil {
		t.Fatalf("set task build: %v", err)
	}
}

// seedPassIntegrate stores passStageIntegrate, an accepted epic on the controller whose workflow has a build and an
// integrate node in its plan. Its red and cost runs end passed, its plan's turn is completed with one task, and that
// task is accepted as done, so the plan's integrate node starts a batch of it.
func seedPassIntegrate(t *testing.T, st *store.Store) {
	t.Helper()
	ctx := t.Context()
	created := time.Unix(passWiringStamp, 0)
	repo, base := buildWiringRepo(t)
	if err := st.CreateEpic(ctx, store.ChangeRow{
		ID: passStageIntegrate, Host: passWiringController, Repository: repo, Base: base, Title: "Integrate the task",
		Approved: "approved text", Intent: "build the next task", Care: "serious", Approach: "one implementer",
		ReleaseThen: "release it", Checks: "just check", Phase: "accepted", Created: created, Changed: created,
		Workflow: routingWorkflow(t),
	}); err != nil {
		t.Fatalf("create epic %s: %v", passStageIntegrate, err)
	}
	runs := []store.NodeRun{
		{Path: "red", ID: store.NodeRunID(passStageIntegrate, "red", 0, "start"), Node: "red", Kind: "evidence",
			Started: created},
		{Path: "cost", ID: store.NodeRunID(passStageIntegrate, "cost", 0, "start"), Node: "cost", Kind: "cost",
			Started: created},
		{Path: "plan", ID: store.NodeRunID(passStageIntegrate, "plan", 0, "start"), Node: "plan", Kind: "plan",
			Started: created},
	}
	if err := st.StartNodes(ctx, passStageIntegrate, runs, nil, created); err != nil {
		t.Fatalf("start node runs of %s: %v", passStageIntegrate, err)
	}
	if err := st.EndNodes(ctx, passStageIntegrate, []store.NodeEnd{
		{Path: "red", Outcome: "passed"}, {Path: "cost", Outcome: "passed"},
	}, created); err != nil {
		t.Fatalf("end the red and cost node runs of %s: %v", passStageIntegrate, err)
	}
	if _, err := st.ClaimTurn(ctx, passStageIntegrate, created); err != nil {
		t.Fatalf("claim turn of %s: %v", passStageIntegrate, err)
	}
	if err := st.CompleteTurn(ctx, passStageIntegrate, 1, routingPlan(nil, false), created); err != nil {
		t.Fatalf("complete turn of %s: %v", passStageIntegrate, err)
	}
	epic, err := st.Epic(ctx, passStageIntegrate)
	if err != nil {
		t.Fatalf("read epic %s: %v", passStageIntegrate, err)
	}
	if len(epic.Tasks) != 1 {
		t.Fatalf("epic %s has %d tasks, want 1", passStageIntegrate, len(epic.Tasks))
	}
	task := epic.Tasks[0]
	done := store.TaskBuild{Stage: build.StageImplement, Base: base, Attempt: 1}
	if err := st.SetTaskBuild(ctx, passStageIntegrate, task.Seq, task.Build, done); err != nil {
		t.Fatalf("set task build of %s: %v", passStageIntegrate, err)
	}
	if err := st.AcceptTask(ctx, passStageIntegrate, task.Seq, done, "reviewed"); err != nil {
		t.Fatalf("accept task of %s: %v", passStageIntegrate, err)
	}
}
