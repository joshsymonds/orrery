package integration_test

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/build"
	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/planner"
	"github.com/joshsymonds/orrery/internal/reviewers"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/store/pgtest"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
	"github.com/joshsymonds/orrery/internal/storetest"
)

// The tests in this file run a plan's integrate node through the real orreryd. The epic is seeded in the store with one
// planner turn that completed with outcome complete and one accepted task built on the base, so the integrate node starts
// at once and no planner or implementer step runs. The epic's one Done gate blocks on a release file, and each run of it
// appends a line to a file outside the repository, which the tests count. The tests SIGKILL orreryd and restart it over
// the same store. A gate whose holder is cleared while orreryd is down cannot be re-adopted, so it ends lost.

// A completed planner turn supplies the integration decision used across restarts.
const integratePlannerStep = "integration-planner"
const integrateKillText = "name: " + nodesName + "\nnodes:\n  - id: plan\n    kind: plan\n    body:\n" +
	"      - id: build\n        kind: build\n      - id: integrate\n        kind: integrate\n"

// integrateKillGate is the name of the epic's Done gate, and integrateKillKind the kind of the integrate node run.
const (
	integrateKillGate = "check"
	integrateKillKind = "integrate"
)

// integrateKillFile is the file the accepted task changes, and integrateKillDonePart, integrateKillRerunPart and
// integrateKillThirdPart are the parts the Done gate's check, its rerun and the rerun after that are stored under.
const (
	integrateKillFile      = "feature.txt"
	integrateKillDonePart  = "done 1"
	integrateKillRerunPart = "done 1 rerun"
	integrateKillThirdPart = "done 1 rerun rerun"
)

// integrateKillTaskCommit commits integrateKillFile on a branch from the base in repo, and returns the commit. The
// repository's checkout is left on main, at the base.
func integrateKillTaskCommit(t *testing.T, repo string) string {
	t.Helper()
	stepReadoptGit(t, repo, "checkout", "-q", "-b", "task")
	stepReadoptWrite(t, filepath.Join(repo, integrateKillFile), "the accepted task\n")
	stepReadoptGit(t, repo, "add", "-A")
	stepReadoptGit(t, repo, "commit", "-q", "-m", "accepted task")
	revision := stepReadoptGit(t, repo, "rev-parse", "HEAD")
	stepReadoptGit(t, repo, "checkout", "-q", "main")
	return revision
}

// integrateKillSeed stores the rig's epic pinned to the integrate workflow, with gate as its one Done gate. The epic has
// one completed planner turn and one accepted task, whose build is at a commit of its own on the base. The epic branch
// starts at the base.
func integrateKillSeed(t *testing.T, r *buildRig, gate store.EpicGate, workflow string, review ...reviewers.Reviewer) {
	t.Helper()
	ctx := t.Context()
	stepReadoptWrite(t, filepath.Join(r.repo, "check-feature"),
		"test -f feature.txt || { echo 'missing feature.txt'; exit 1; }\ngrep -Fx 'the accepted task' feature.txt\n")
	stepReadoptGit(t, r.repo, "add", "check-feature")
	stepReadoptGit(t, r.repo, "commit", "-qm", "test for the integrated feature")
	r.base = stepReadoptGit(t, r.repo, "rev-parse", "HEAD")
	revision := integrateKillTaskCommit(t, r.repo)
	item := evidence.Item{
		Kind: evidence.KindTest, Tests: []string{"check-feature"}, Capture: []string{"/bin/sh", "check-feature"},
		Limit: 60, Conclusion: "The accepted task is present", Judge: "verifier",
	}
	storetest.Seed(t, r.f.dbPath)
	st, err := store.Open(ctx, r.f.dbPath, storetest.NoSync())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	created := time.Unix(1700000000, 0)
	if err = st.CreateEpic(ctx, store.ChangeRow{
		ID:          buildRigEpic,
		Repository:  r.repo,
		Base:        r.base,
		Title:       "Integrate an accepted task",
		Approved:    "approved text",
		Intent:      "compose and integrate one accepted task",
		Care:        "severe",
		Approach:    "one integrate node",
		ReleaseThen: "release it",
		Checks:      "just check",
		Phase:       "accepted",
		Created:     created,
		Changed:     created,
		Workflow:    nodesPin(t, workflow),
		Reviewers:   review,
		Gates:       []store.EpicGate{gate},
		DoneGates:   []string{gate.Name},
		Requirements: []store.ChangeRequirement{
			{ID: "R1", Text: item.Conclusion, Item: item},
		},
		Exclusions: []string{buildRigExclusion},
		Decisions:  []store.EpicDecision{{Text: buildRigDecision}},
	}); err != nil {
		t.Fatalf("create epic: %v", err)
	}
	if _, err = st.ClaimTurn(ctx, buildRigEpic, created); err != nil {
		t.Fatalf("claim turn: %v", err)
	}
	selection := fmt.Sprintf(`{"gates":[{"gate":%q,"run":true,"reason":"check the integrated candidate"}],
		"reproductions":[{"requirement":"R1","run":true,"reason":"show that the base lacks feature.txt"}]}`, gate.Name)
	planned := planner.Task{
		Writer: "implementer", WriterReason: "A single local file needs only the ordinary writer.",
		Title: buildRigTitle, Deliverable: buildRigDeliverable, Files: []string{integrateKillFile},
		Requirements: []string{"R1"}, Contributes: []string{}, TestChanges: []string{},
		Gate: gate.Name, Evidence: item,
	}
	spec, err := json.Marshal(&planned)
	if err != nil {
		t.Fatal(err)
	}
	result := fmt.Sprintf(`{"status":"done","decisions":[],"tasks":[%s],
		"questions":[],"actions":[],"outcome":"complete","verification":%q}`, spec, selection)
	if err = st.ApplyEngine(ctx, []store.EngineOp{
		store.StepAdd{
			ID:       integratePlannerStep,
			Epic:     buildRigEpic,
			Agent:    "planner",
			Schema:   planner.Schema,
			ReadOnly: true,
		},
		store.StepReturn{ID: integratePlannerStep, Result: result},
		store.StepEnd{ID: integratePlannerStep, End: "done", Status: "done"},
	}, created); err != nil {
		t.Fatal(err)
	}
	if err = st.SetTurnStep(ctx, buildRigEpic, 1, integratePlannerStep); err != nil {
		t.Fatal(err)
	}
	if err = st.CompleteTurn(ctx, buildRigEpic, 1, store.PlannerTurnResult{
		Outline: "one accepted task",
		Outcome: "complete",
		Tasks: []store.EpicTaskInput{{
			Writer: planned.Writer, WriterReason: planned.WriterReason,
			Title:        buildRigTitle,
			Deliverable:  buildRigDeliverable,
			Files:        []string{integrateKillFile},
			Requirements: []string{"R1"},
			Gate:         gate.Name,
			Evidence:     item,
		}},
	}, created); err != nil {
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
	accepted := store.TaskBuild{Stage: build.StageVerify, Base: r.base, Attempt: 1, Revision: revision}
	if err = st.SetTaskBuild(ctx, buildRigEpic, task.Seq, task.Build, accepted); err != nil {
		t.Fatalf("set task build: %v", err)
	}
	if err = st.AcceptTask(ctx, buildRigEpic, task.Seq, accepted, "reviewed"); err != nil {
		t.Fatalf("accept task: %v", err)
	}
	if err = build.CreateBranch(ctx, hostexec.NewLocal(), r.repo, buildRigEpic, r.base); err != nil {
		t.Fatalf("create epic branch: %v", err)
	}
	if err = st.Close(); err != nil {
		t.Fatalf("close store: %v", err)
	}
}

// integrateKillGateOf returns the epic's Done gate: a command that appends a line to lines each time it runs, then holds
// until release exists.
func integrateKillGateOf(shell, lines, release string) store.EpicGate {
	// Respond to the holder's first stop signal after the daemon is killed.
	// The lost-gate test needs the holder gone, including on the second crash.
	script := fmt.Sprintf(
		"trap 'exit 0' QUIT; echo run >> '%s'; while [ ! -e '%s' ]; do sleep 0.05; done",
		lines,
		release,
	)
	return store.EpicGate{Name: integrateKillGate, Argv: []string{shell, "-c", script}, Limit: 60}
}

// integrateRun returns the integrate node run of the rig's epic, failing the test when the epic holds none.
func (r *buildRig) integrateRun(t *testing.T) sqlcgen.EpicNodeRun {
	t.Helper()
	for _, run := range r.nodeRuns(t) {
		if run.Kind == integrateKillKind {
			return run
		}
	}
	t.Fatalf("epic %s holds no integrate node run", buildRigEpic)
	return sqlcgen.EpicNodeRun{}
}

// integrateKillCheckID returns the id of the Done gate's check of run, and integrateKillRerunID the id of its rerun.
func integrateKillCheckID(run sqlcgen.EpicNodeRun) string {
	return store.NodeWorkID(run.ID, run.Attempt, integrateKillDonePart)
}

func integrateKillRerunID(run sqlcgen.EpicNodeRun) string {
	return store.NodeWorkID(run.ID, run.Attempt, integrateKillRerunPart)
}

func integrateKillThirdID(run sqlcgen.EpicNodeRun) string {
	return store.NodeWorkID(run.ID, run.Attempt, integrateKillThirdPart)
}

// checkRows returns the node checks the store holds for the rig's epic.
func (r *buildRig) checkRows(t *testing.T) []sqlcgen.EpicNodeCheck {
	t.Helper()
	var checks []sqlcgen.EpicNodeCheck
	r.readStore(t, func(q *sqlcgen.Queries) error {
		var err error
		checks, err = q.ListEpicNodeChecks(t.Context(), buildRigEpic)
		return err
	})
	return checks
}

// storedEpic returns the rig's epic row as the store holds it.
func (r *buildRig) storedEpic(t *testing.T) sqlcgen.Epic {
	t.Helper()
	var epic sqlcgen.Epic
	r.readStore(t, func(q *sqlcgen.Queries) error {
		var err error
		epic, err = q.GetEpic(t.Context(), buildRigEpic)
		return err
	})
	return epic
}

// triggerCauses returns the causes of the triggers the rig's epic holds, in any state.
func (r *buildRig) triggerCauses(t *testing.T) []string {
	t.Helper()
	var causes []string
	r.readStore(t, func(q *sqlcgen.Queries) error {
		triggers, err := q.ListEpicTriggers(t.Context(), buildRigEpic)
		for _, trigger := range triggers {
			causes = append(causes, trigger.Cause)
		}
		return err
	})
	return causes
}

// readStore runs read against a read-only handle on the rig's store. The handle is closed at once, so orreryd keeps the
// file it writes.
func (r *buildRig) readStore(t *testing.T, read func(q *sqlcgen.Queries) error) {
	t.Helper()
	db := r.openReadOnlyStore(t)
	readErr := read(sqlcgen.New(db))
	if closeErr := db.Close(); closeErr != nil {
		t.Fatalf("close store read-only: %v", closeErr)
	}
	if readErr != nil {
		t.Fatalf("read store: %v", readErr)
	}
}

// pinnedCandidates returns the commits the candidate refs of the rig's epic point at, one per ref.
func (r *buildRig) pinnedCandidates(t *testing.T) []string {
	t.Helper()
	out := stepReadoptGit(t, r.repo, "for-each-ref", "--format=%(objectname)",
		"refs/orrery/"+build.Slug(buildRigEpic)+"/candidate/")
	if out == "" {
		return nil
	}
	return strings.Split(out, "\n")
}

// branchTip returns the commit the rig's epic branch is at.
func (r *buildRig) branchTip(t *testing.T) string {
	t.Helper()
	return stepReadoptGit(t, r.repo, "rev-parse", "--verify", build.BranchRef(buildRigEpic))
}

func (r *buildRig) awaitIntegrationGate(t *testing.T, daemon *orreryProcess, ack, lines string) {
	t.Helper()
	r.passUntil(t, daemon, ack, func() bool {
		for _, run := range r.nodeRuns(t) {
			if run.Kind == integrateKillKind && run.State != store.NodeRunning {
				t.Fatalf("integration ended before the gate started: %+v", run)
			}
		}
		return gateRunCount(t, lines) == 1
	})
}

// TestIntegrateKillDoneGateReadoptedOnce proves that orreryd killed while the epic's Done gate runs re-adopts the gate
// under its holder after the restart. The gate is not run again, its check stays one row, and once the gate is released
// the integrate node passes and moves the epic to the same candidate commit the first orreryd pinned.
func TestIntegrateKillDoneGateReadoptedOnce(t *testing.T) {
	t.Parallel()
	checkGateReadoption(t, false)
}

// A cutover preserves the active Change, its node and host call journal, but
// discards even undelivered work. The first pass must free the orphaned call
// and adopt the live gate without starting it a second time.
func TestIntegrateAfterInboxCutover(t *testing.T) {
	t.Parallel()
	checkGateReadoption(t, true)
}

func checkGateReadoption(t *testing.T, clearInbox bool) {
	t.Helper()
	r := newNodesRig(t)
	lines := filepath.Join(r.f.root, "gate.lines")
	release := filepath.Join(r.f.root, "gate.release")
	integrateKillSeed(t, r, integrateKillGateOf(r.f.shell, lines, release), integrateKillText)
	r.f.nodeClock = newClockDriver(t)
	daemon, ack := r.startPassDaemon(t, "first")
	t.Cleanup(func() { clearHolders(t, r.stateDir) })
	// A gate still held at the end of a failed test exits at once, so its holder is not left waiting.
	t.Cleanup(func() { stepReadoptTouch(t, release) })
	r.awaitIntegrationGate(t, daemon, ack, lines)
	pinned := r.pinnedCandidates(t)
	if len(pinned) != 1 {
		t.Fatalf("candidate refs before the kill = %d, want 1", len(pinned))
	}
	run := r.integrateRun(t)
	doneID := integrateKillCheckID(run)
	reproID := store.NodeWorkID(run.ID, run.Attempt, "repro R1")

	killOrreryd(t, daemon)
	if clearInbox {
		db := pgtest.Admin(t, r.f.dbPath)
		defer db.Close()
		pgtest.Exec(t, db, `INSERT INTO epic_host_calls(epic,seq,call,host,started_at)
            SELECT $1,coalesce(max(seq),0)+1,'stat','fixture-host',1700000000
            FROM epic_host_calls WHERE epic=$1`, buildRigEpic)
		pgtest.Exec(t, db, `INSERT INTO host_inbox(host,kind,work,queued,owner_epic,owner_seq)
            SELECT host,1,''::bytea,started_at,epic,seq FROM epic_host_calls
            WHERE epic=$1 AND outcome=''`, buildRigEpic)
		result, err := pgtest.ExecContext(t.Context(), db, "DELETE FROM host_inbox")
		if err != nil {
			t.Fatal(err)
		}
		if n, err := result.RowsAffected(); err != nil || n < 1 {
			t.Fatalf("cleared %d items: %v", n, err)
		}
	}
	restarted, restartedAck := r.startDrivenPassDaemon(t, "restarted", newClockDriver(t))
	if n := gateRunCount(t, lines); n != 1 {
		t.Fatalf("gate lines after the restart = %d, want 1", n)
	}
	if checks := r.checkRows(t); len(checks) != 1 || checks[0].ID != doneID || checks[0].State != store.NodeRunning {
		t.Fatalf("node checks after the restart = %+v, want the one running Done gate check", checks)
	}

	stepReadoptTouch(t, release)
	waitUntil(t, func() bool { return r.checkEnded(t, doneID) })
	r.passUntil(t, restarted, restartedAck, func() bool { return r.integrateRun(t).State == store.NodeEnded })
	if run := r.integrateRun(t); run.State != store.NodeEnded || run.Outcome != "passed" {
		t.Fatalf("integrate run %q with outcome %q, want ended passed; output %q", run.State, run.Outcome, run.Output)
	}
	if turn := kinds.GoverningVerification(r.integrateRun(t).Result).Turn; turn != 1 {
		t.Fatalf("integration used planner turn %d after restart, want 1", turn)
	}
	if n := gateRunCount(t, lines); n != 1 {
		t.Fatalf("gate lines after the gate ended = %d, want 1", n)
	}
	checks := r.checkRows(t)
	if len(checks) != 2 {
		t.Fatalf("node checks after integration = %+v, want one Done gate and one reproduction", checks)
	}
	for _, check := range checks {
		if check.State != store.NodeEnded || check.NotRun != "" || check.TimedOut != 0 || check.Stopped != "" {
			t.Fatalf("incomplete integration check: %+v", check)
		}
		switch check.ID {
		case doneID:
			if check.Revision != pinned[0] || check.Exit != 0 {
				t.Fatalf("Done gate = %+v, want passed at candidate %s", check, pinned[0])
			}
		case reproID:
			if check.Revision == "" || check.Revision == pinned[0] || check.Exit != 1 ||
				check.Stdout != "missing feature.txt\n" {
				t.Fatalf("R1 reproduction = %+v, want the missing feature on the base", check)
			}
		default:
			t.Fatalf("unexpected integration check: %+v", check)
		}
	}
	if got := r.pinnedCandidates(t); len(got) != 1 || got[0] != pinned[0] {
		t.Fatalf("candidate refs after the batch = %v, want only %s", got, pinned[0])
	}
	if epic := r.storedEpic(t); epic.StoredBase != pinned[0] {
		t.Fatalf("stored base = %s, want the candidate %s", epic.StoredBase, pinned[0])
	}
	if tip := r.branchTip(t); tip != pinned[0] {
		t.Fatalf("epic branch = %s, want the candidate %s", tip, pinned[0])
	}
	if clearInbox {
		db := openStoreReadOnly(t, r.f.dbPath)
		defer db.Close()
		var outcome string
		if err := db.QueryRowContext(t.Context(), `SELECT outcome FROM epic_host_calls WHERE epic=$1 AND call='stat' AND host='fixture-host' AND started_at=1700000000 ORDER BY seq DESC LIMIT 1`, buildRigEpic).
			Scan(&outcome); err != nil ||
			outcome != "failed" {
			t.Fatalf("orphaned host call outcome=%q: %v", outcome, err)
		}
	}
	wantExit(t, restarted.stop(t), 0)
}

// TestIntegrateKillLostDoneGateRerunsThenHandsToThePlanner proves that a Done gate whose holder is cleared while
// orreryd is down ends lost at the restart and runs again as its rerun, since a loss at a restart is never the change's
// doing, and that a rerun lost at a second restart in a row, at the same commit with no run between them getting
// further, is not run again: the gate may be what takes orreryd down, so the batch fails with that fact, which the
// planner reads, and no third run of the gate starts.
func TestIntegrateKillLostDoneGateRerunsThenHandsToThePlanner(t *testing.T) {
	t.Parallel()
	r := newNodesRig(t)
	lines := filepath.Join(r.f.root, "gate.lines")
	release := filepath.Join(r.f.root, "gate.release")
	integrateKillSeed(t, r, integrateKillGateOf(r.f.shell, lines, release), integrateKillText)
	r.f.nodeClock = newClockDriver(t)
	daemon, ack := r.startPassDaemon(t, "first")
	t.Cleanup(func() { clearHolders(t, r.stateDir) })
	t.Cleanup(func() { stepReadoptTouch(t, release) })
	r.awaitIntegrationGate(t, daemon, ack, lines)
	run := r.integrateRun(t)
	doneID, rerunID, thirdID := integrateKillCheckID(run), integrateKillRerunID(run), integrateKillThirdID(run)

	killOrreryd(t, daemon)
	clearHolders(t, r.stateDir)
	restarted, restartedAck := r.startDrivenPassDaemon(t, "restarted", newClockDriver(t))
	waitUntil(t, func() bool { return r.checkEnded(t, doneID) })
	if lost := r.checkNotRun(t, doneID); lost != store.LostAtRestart {
		t.Fatalf("Done gate check not run = %q after the restart, want %q", lost, store.LostAtRestart)
	}
	r.signalPass(t, restarted, restartedAck)
	if !slices.ContainsFunc(r.checkRows(t), func(check sqlcgen.EpicNodeCheck) bool { return check.ID == rerunID }) {
		t.Fatalf("no Done gate rerun stored by the pass after the check was lost")
	}
	waitUntil(t, func() bool { return gateRunCount(t, lines) == 2 })

	killOrreryd(t, restarted)
	clearHolders(t, r.stateDir)
	again, againAck := r.startDrivenPassDaemon(t, "again", newClockDriver(t))
	waitUntil(t, func() bool { return r.checkEnded(t, rerunID) })
	if lost := r.checkNotRun(t, rerunID); lost != store.LostAtRestart {
		t.Fatalf("Done gate rerun not run = %q after the second restart, want %q", lost, store.LostAtRestart)
	}
	r.passUntil(t, again, againAck, func() bool { return r.integrateRun(t).State == store.NodeEnded })
	if slices.ContainsFunc(r.checkRows(t), func(check sqlcgen.EpicNodeCheck) bool { return check.ID == thirdID }) {
		t.Fatalf("a third Done gate run was stored after two losses in a row, want none")
	}
	ended := r.integrateRun(t)
	if ended.State != store.NodeEnded || ended.Outcome != "failed" ||
		!strings.Contains(ended.Output, "it may be what takes orreryd down") {
		t.Fatalf("integrate run %q with outcome %q and output %q, want ended failed saying the gate may take orreryd "+
			"down", ended.State, ended.Outcome, ended.Output)
	}
	if n := gateRunCount(t, lines); n != 2 {
		t.Fatalf("gate lines after the second loss = %d, want 2", n)
	}
	wantExit(t, again.stop(t), 0)
}

// checkNotRun returns the NotRun of the node check id, or "" when the store holds no such check.
func (r *buildRig) checkNotRun(t *testing.T, id string) string {
	t.Helper()
	for _, check := range r.checkRows(t) {
		if check.ID == id {
			return check.NotRun
		}
	}
	return ""
}
