package interpret

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/store"
)

// The migrations the collision tests' project declares, and the paths of its migrations: the one the base holds, the
// one origin's main adds after it, and the one the epic or its task adds with the same version, and that one renumbered
// after origin's.
const (
	collisionProject = "[migrations]\ngoose = \"db/migrations\"\n"
	collisionBase    = "db/migrations/00001_base.sql"
	collisionOrigin  = "db/migrations/00002_origin.sql"
	collisionEpic    = "db/migrations/00002_epic.sql"
	collisionMoved   = "db/migrations/00003_epic.sql"
)

// collisionWire is the migration part of a release run's Result as the tests read it from the store.
type collisionWire struct {
	mergeWire
	Branch     string   `json:"branch"`
	Migrations string   `json:"migrations"`
	Collisions []string `json:"collisions"`
}

// declareMigrations commits the project file that declares the collision tests' migrations, and their base migration,
// to main in repo, and leaves main checked out. It returns the commit.
func declareMigrations(t *testing.T, repo string) string {
	t.Helper()
	nodeWrite(t, repo, ".orrery/project.toml", collisionProject)
	nodeWrite(t, repo, collisionBase, "-- base\n")
	nodeGit(t, repo, "add", ".orrery/project.toml", collisionBase)
	nodeGit(t, repo, "commit", "-q", "-m", "declare migrations")
	return nodeGit(t, repo, "rev-parse", "HEAD")
}

// collisionLines are the Migration collisions lines of a candidate whose collisionEpic takes the version of origin's
// collisionOrigin, renumbered after it.
func collisionLines(side string) []string {
	return []string{
		"- " + collisionEpic + " collides with origin's " + collisionOrigin + ": both are version 2",
		"Renumber " + side + "'s new migrations, in order:",
		"- " + collisionEpic + " to " + collisionMoved,
		"Rename each file with git mv, change every reference to its old name or version, make again what the " +
			"repository generates from its migrations, and list each changed path in other_changes.",
	}
}

// renumbered moves collisionEpic to collisionMoved in the worktree wt and amends HEAD with the move, so HEAD keeps its
// parents and message. It returns the amended HEAD.
func renumbered(t *testing.T, wt string) string {
	t.Helper()
	nodeGit(t, wt, "mv", collisionEpic, collisionMoved)
	nodeGit(t, wt, "commit", "-q", "--amend", "--no-edit")
	return nodeGit(t, wt, "rev-parse", "HEAD")
}

// renumberChanges are the other_changes of a return that renumbered collisionEpic, keyed as the integrator named by
// key lists them: its old path and its new one.
func renumberChanges(key string) []map[string]any {
	return []map[string]any{
		{"path": collisionEpic, key: "renumbered after origin's 00002_origin.sql"},
		{"path": collisionMoved, key: "renumbered after origin's 00002_origin.sql"},
	}
}

// The release reviewer must see the controller's result for the corrected commit.
func startMigrationRelease(w *releaseWorld, base, tip string) {
	w.t.Helper()
	w.gates = alwaysLintGates()
	w.reviewerList = defaultReleaseReviewer(w.t, true)
	w.reviewerList[0].GateOutput = true
	w.runner.reviewers = EpicReviewers{Agreement: baselineReader{body: `{"intent":"Preserve both migrations"}`}}
	w.createEpicOn(releaseFlow, base, runEpic, store.PhaseClean, tagStep())
	activateMerge(w, tip)
	if log := w.pass(); log != "" {
		w.t.Fatal(log)
	}
}

func reviewRenumberedMigration(w *releaseWorld, tip, origin, moved string, ret map[string]any) {
	w.t.Helper()
	id := w.integratorID()
	w.endStep(id, "done", "done", ret)
	if log := w.pass(); log != "" {
		w.t.Fatal(log)
	}
	flow := w.flowOf(runEpic)
	requirePendingMergeJournal(w.t, flow.Releases, tip)
	if len(flow.Checks) != 1 || flow.Checks[0].Revision != moved || flow.Checks[0].State != store.NodeRunning ||
		w.releaseStepStarted(w.reviewID()) || w.releaseStepStarted(w.stepID(1)) {
		w.t.Fatalf("want only a pending gate on %s, got checks %+v and releases %+v", moved, flow.Checks, flow.Releases)
	}
	w.passMergeGate(id, moved)
	if calls := w.fakes.checks.calls; len(calls) != 1 {
		w.t.Fatalf("want one gate on the renumbered commit, got %+v", calls)
	}
	candidates := releaseRunsOf(w.flowOf(runEpic).Releases, store.ReleasePartCandidate)
	if len(candidates) != 1 || !candidates[0].Passed || candidates[0].Start != tip ||
		candidates[0].Head != moved || !slices.Equal(candidates[0].Commits, []string{moved}) {
		w.t.Fatalf("candidate runs = %+v, want the renumber %s made on the tip %s", candidates, moved, tip)
	}
	files := nodeGit(w.t, w.repo, "ls-tree", "-r", "--name-only", moved, "db/migrations")
	if files != strings.Join([]string{collisionBase, collisionOrigin, collisionMoved}, "\n") {
		w.t.Fatalf("unexpected migration paths on %s: %s", moved, files)
	}
	for path, source := range map[string]string{
		collisionOrigin: origin + ":" + collisionOrigin,
		collisionMoved:  tip + ":" + collisionEpic,
	} {
		got := nodeGit(w.t, w.repo, "rev-parse", moved+":"+path)
		if want := nodeGit(w.t, w.repo, "rev-parse", source); got != want {
			w.t.Errorf("migration %s has blob %s, want %s from %s", path, got, want, source)
		}
	}
	review := w.started(w.reviewID())
	if !review.ReadOnly || review.Revision != moved || review.AgentGate == nil ||
		review.AgentGate.Name != releaseReviewerName ||
		!strings.Contains(review.Prompt, origin+".."+moved) ||
		!strings.Contains(review.Prompt, "Preserve both migrations") ||
		!strings.Contains(review.Prompt, "lint on "+moved) ||
		w.releaseStepStarted(w.stepID(1)) {
		w.t.Fatalf("want independent review of %s with the merge gate before publication, got %+v", moved, review)
	}
}

// TestReleaseMigrationCollisionBriefsTheIntegrator: origin's main and the epic's tip each add a migration of version 2
// under the directory origin's project file declares, and git merges the two with no conflict. The prepare records the
// directory and the collision with its renumber, and the release integrator's prompt carries them under Migration
// collisions. A commit of git's merge as it stands is refused for the collision; the same merge with the epic's
// migration renumbered passes, and is recorded as the candidate.
func TestReleaseMigrationCollisionBriefsTheIntegrator(t *testing.T) {
	t.Parallel()
	w := newReleaseWorld(t, &recordingEnding{})
	base := declareMigrations(t, w.repo)
	remote := mergeRemote(t, w.repo)
	tip := nodeEpicBranch(t, w.repo, collisionEpic)
	origin := mergeOriginCommit(t, remote, collisionOrigin)
	startMigrationRelease(w, base, tip)

	run := runAt(t, w.s, releaseNodePath)
	var got collisionWire
	if err := json.Unmarshal([]byte(run.Result), &got); err != nil {
		t.Fatalf("Result %q: %v", run.Result, err)
	}
	if !got.Behind || got.Tip != tip || got.Origin != origin || got.Candidate != "" ||
		got.Migrations != "db/migrations" || !slices.Equal(got.Collisions, collisionLines(sideCandidate)) {
		t.Fatalf("Result = %+v, want the tip behind origin with the collision of %s and its renumber", got,
			collisionEpic)
	}
	id := w.integratorID()
	prompt := w.started(id).Prompt
	requireSections(t, prompt, integratorSections()...)
	want := "\n## Migration collisions\n" + strings.Join(collisionLines(sideCandidate), "\n") + "\n"
	if !strings.Contains(prompt, want) {
		t.Errorf("prompt lacks %q:\n%s", want, prompt)
	}

	wt := w.worktree()
	merge := w.commitCleanMerge()
	failures := w.checkReturn(id, cleanReturn(merge))
	if want := "migrations: " + collisionEpic + " collides with origin's " + collisionOrigin; len(failures) != 1 ||
		!strings.HasPrefix(failures[0], want) {
		t.Errorf("return check of the merge with the collision = %q, want the one line %q", failures, want)
	}
	moved := renumbered(t, wt)
	ret := cleanReturn(moved)
	ret["other_changes"] = renumberChanges("change")
	ret["evidence"] = "Origin keeps version 2 and the new migration follows it at version 3."
	if failures = w.checkReturn(id, ret); len(failures) != 0 {
		t.Fatalf("return check of the renumbered merge = %q, want no failure", failures)
	}
	reviewRenumberedMigration(w, tip, origin, moved, ret)
	w.endStep(w.reviewID(), "done", "done", map[string]any{"status": "done"})
	if log := w.pass(); log != "" {
		t.Fatal(log)
	}
	if step := w.started(w.stepID(1)); step.Revision != moved {
		t.Fatalf("release step started at %s, want reviewed commit %s", step.Revision, moved)
	}
}

// TestReleaseMigrationCollisionInTheTipStartsTheIntegrator: the epic's tip already holds origin's main, and both add a
// migration of version 2, so the tip itself cannot ship. The prepare records no candidate: it records origin's commit
// with the tip not behind, and the collision. The release integrator starts on the tip with no merge in progress, its
// prompt saying origin's commit is already in the tip and giving the renumber's message. A commit on the tip alone
// that renumbers the epic's migration passes, and is recorded as the candidate; one with origin's commit as a second
// parent is refused for its shape. The reviewer can still stop release over a stale reference after lint passes.
func TestReleaseMigrationCollisionInTheTipStartsTheIntegrator(t *testing.T) {
	t.Parallel()
	w := newReleaseWorld(t, &recordingEnding{})
	base := declareMigrations(t, w.repo)
	remote := mergeRemote(t, w.repo)
	origin := mergeOriginCommit(t, remote, collisionOrigin)
	nodeGit(t, w.repo, "pull", "-q", "--ff-only", "origin", "main")
	nodeGit(t, w.repo, "checkout", "-q", "-b", nodeBranchName)
	nodeWrite(t, w.repo, collisionEpic, "-- epic\n")
	nodeWrite(t, w.repo, "db/manifest", collisionEpic+"\n")
	nodeGit(t, w.repo, "add", collisionEpic, "db/manifest")
	nodeGit(t, w.repo, "commit", "-q", "-m", "list the migration for deployment")
	tip := nodeGit(t, w.repo, "rev-parse", "HEAD")
	nodeGit(t, w.repo, "checkout", "-q", "main")
	startMigrationRelease(w, base, tip)

	run := runAt(t, w.s, releaseNodePath)
	var got collisionWire
	if err := json.Unmarshal([]byte(run.Result), &got); err != nil {
		t.Fatalf("Result %q: %v", run.Result, err)
	}
	if got.Behind || got.Tip != tip || got.Origin != origin || got.Branch != "refs/heads/main" || got.Candidate != "" ||
		run.Revision != "" || !slices.Equal(got.Collisions, collisionLines(sideCandidate)) {
		t.Fatalf("Result = %+v with revision %q, want the tip holding origin's commit, the collision and no "+
			"candidate", got, run.Revision)
	}
	id := w.integratorID()
	start := w.started(id)
	wt := w.worktree()
	if head := nodeGit(t, wt, "rev-parse", "HEAD"); head != tip || start.Revision != tip {
		t.Errorf("worktree HEAD = %s and start revision %s, want the tip %s", head, start.Revision, tip)
	}
	mergeHead := nodeGit(t, wt, "rev-parse", "--path-format=absolute", "--git-path", "MERGE_HEAD")
	if _, err := os.Stat(filepath.Clean(mergeHead)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("stat %s = %v, want no merge in progress", mergeHead, err)
	}
	for _, want := range []string{
		"Origin's commit: " + origin + " from origin's refs/heads/main, already in the release tip, so there is no " +
			"merge and no MERGE_HEAD",
		"Commit message: " + renumberMessage(tip, origin),
		"\n## Migration collisions\n- " + collisionEpic + " collides with origin's " + collisionOrigin,
	} {
		if !strings.Contains(start.Prompt, want) {
			t.Errorf("prompt lacks %q:\n%s", want, start.Prompt)
		}
	}

	nodeGit(t, wt, "mv", collisionEpic, collisionMoved)
	nodeGit(t, wt, "commit", "-q", "-m", renumberMessage(tip, origin))
	moved := nodeGit(t, wt, "rev-parse", "HEAD")
	ret := cleanReturn(moved)
	ret["other_changes"] = renumberChanges("change")
	ret["evidence"] = "Origin keeps version 2 and the new migration follows it at version 3."
	if failures := w.checkReturn(id, ret); len(failures) != 0 {
		t.Fatalf("return check of the renumber = %q, want no failure", failures)
	}

	shaped := nodeGit(t, wt, "commit-tree", moved+"^{tree}", "-p", tip, "-p", origin, "-m", "two parents")
	nodeGit(t, wt, "reset", "-q", "--soft", shaped)
	if failures := w.checkReturn(id, cleanReturn(shaped)); !hasLine(failures, "parents: commit "+shaped) {
		t.Errorf("return check of a commit with origin's commit as a parent = %q, want a parents line", failures)
	}
	nodeGit(t, wt, "reset", "-q", "--soft", moved)

	reviewRenumberedMigration(w, tip, origin, moved, ret)
	if got := nodeGit(t, w.repo, "show", moved+":db/manifest"); got != collisionEpic {
		t.Fatalf("expected stale manifest entry %s, got %s", collisionEpic, got)
	}
	const claim = "The deployment manifest still references " + collisionEpic
	w.endStep(w.reviewID(), "gate_failed", "done", map[string]any{
		"status":   "done",
		"findings": []map[string]string{{"claim": claim}},
		"results":  []map[string]string{{"result": "fails"}},
	})
	if log := w.pass(); log != "" {
		t.Fatal(log)
	}
	flow := w.flowOf(runEpic)
	reviews := releaseRunsOf(flow.Releases, store.ReleasePartReview)
	if len(reviews) != 1 || reviews[0].Head != moved || reviews[0].Passed ||
		!strings.Contains(reviews[0].Reason, claim) ||
		flow.Epic.Phase != store.PhaseStopped ||
		w.releaseStepStarted(w.stepID(1)) {
		t.Fatalf("review finding must stop release of %s before step one: %+v", moved, reviews)
	}
}

// TestReleaseTipWithoutCollisionIsTheCandidate: a tip that holds origin's main and adds a migration after origin's
// newest is the candidate at once, with the declared directory recorded and no collision.
func TestReleaseTipWithoutCollisionIsTheCandidate(t *testing.T) {
	t.Parallel()
	w := newReleaseWorld(t, &recordingEnding{})
	base := declareMigrations(t, w.repo)
	remote := mergeRemote(t, w.repo)
	mergeOriginCommit(t, remote, collisionOrigin)
	nodeGit(t, w.repo, "pull", "-q", "--ff-only", "origin", "main")
	tip := nodeEpicBranch(t, w.repo, collisionMoved)
	w.runner.reviewers = NewEpicReviewers()
	w.reviewerList = defaultReleaseReviewer(t, true)
	w.createEpicOn(releaseFlow, base, runEpic, store.PhaseClean, tagStep())
	activateMerge(w, tip)
	if log := w.pass(); log != "" {
		t.Fatal(log)
	}

	run := runAt(t, w.s, releaseNodePath)
	var got collisionWire
	if err := json.Unmarshal([]byte(run.Result), &got); err != nil {
		t.Fatalf("Result %q: %v", run.Result, err)
	}
	if got.Candidate != tip || got.Origin != "" || got.Migrations != "db/migrations" || len(got.Collisions) != 0 ||
		run.Revision != tip {
		t.Errorf("Result = %+v with revision %q, want the tip %s as the candidate with no collision", got,
			run.Revision, tip)
	}
	if len(w.integratorStarts()) != 0 || len(w.fakes.checks.calls) != 0 {
		t.Error("collision-free tip triggered a merge or merge gate")
	}
	review := w.started(w.reviewID())
	if !review.ReadOnly || review.Revision != tip || w.releaseStepStarted(w.stepID(1)) {
		t.Fatalf("want review of the unchanged tip before release, got %+v", review)
	}
}

// collisionBatch is the integrate run's Result as the collision test reads it from the store: its tasks and the
// migration check it made.
type collisionBatch struct {
	Composed []struct {
		Task int64 `json:"task"`
	} `json:"composed"`
	LeftOut []struct {
		Task      int64    `json:"task"`
		Reason    string   `json:"reason"`
		Conflicts []string `json:"conflicts"`
	} `json:"leftOut"`
	Migrations struct {
		Dir    string `json:"dir"`
		Origin string `json:"origin"`
	} `json:"migrations"`
}

// TestIntegrateMigrationCollisionWithTheBatchBase: an earlier batch of the epic put its 00002_marks.sql in the batch base,
// and origin's main has not used version 2. Task 1 adds 00002_epic.sql, a second file of that version, which goose
// refuses beside the first, so the batch leaves task 1 out for the collision with the epic's file, with the renumber
// after it, and composes task 2.
func TestIntegrateMigrationCollisionWithTheBatchBase(t *testing.T) {
	t.Parallel()
	var origin string
	const marks = "db/migrations/00002_marks.sql"
	w := newIntegrateWorld(t, madeBy(func(t *testing.T) (string, string) {
		t.Helper()
		repo, _ := nodeRepo(t)
		declareMigrations(t, repo)
		remote := mergeRemote(t, repo)
		origin = mergeOriginCommit(t, remote, "notes.txt")
		nodeWrite(t, repo, marks, "-- marks\n")
		nodeGit(t, repo, "add", marks)
		nodeGit(t, repo, "commit", "-q", "-m", "the epic's earlier migration")
		return repo, nodeGit(t, repo, "rev-parse", "HEAD")
	}))
	w.mergeIdentity()
	w.runner.stateDir = t.TempDir()
	w.runner.getenv = integratorRoles(t)
	first := w.commit(w.base, collisionEpic, "-- epic\n")
	second := w.commit(w.base, "b.go", "two\n")
	w.pass()
	w.planTurn()
	w.accept(1, w.base, first)
	w.accept(2, w.base, second)
	w.pass()

	run := runAt(t, w.s, integrateBatch)
	var batch collisionBatch
	if err := json.Unmarshal([]byte(run.Result), &batch); err != nil {
		t.Fatalf("Result %q: %v", run.Result, err)
	}
	wantReason := "T1 adds a migration whose version another file uses, on origin's main " + origin +
		" or in the batch base: 00002_epic.sql collides with the epic's 00002_marks.sql; " +
		"renumber the task's new migrations to 00003 in order"
	if len(batch.Composed) != 1 || batch.Composed[0].Task != 2 || len(batch.LeftOut) != 1 ||
		batch.LeftOut[0].Task != 1 || batch.LeftOut[0].Reason != wantReason ||
		!slices.Equal(batch.LeftOut[0].Conflicts, []string{collisionEpic}) {
		t.Fatalf("batch = %+v, want task 2 composed and task 1 left out with %q", batch, wantReason)
	}
}

// TestIntegrateMigrationCollisionGoesToTheTaskIntegrator: the epic's base declares its migrations, and origin's main
// has added a migration of version 2 since. Task 1 adds another of version 2 and task 2 changes other code. The batch
// composes task 2 and leaves task 1 out for the collision, naming it and the renumber, with its migration as its
// conflict, and records the origin commit it checked against. Task 1's task integrator round starts on the merge, which
// has no conflict, and its prompt carries the collision under Migration collisions. A merged commit that keeps the
// collision is refused; one that renumbers the migration passes, and the round is recorded merged.
func TestIntegrateMigrationCollisionGoesToTheTaskIntegrator(t *testing.T) {
	t.Parallel()
	var remote, origin string
	w := newIntegrateWorld(t, madeBy(func(t *testing.T) (string, string) {
		t.Helper()
		repo, _ := nodeRepo(t)
		base := declareMigrations(t, repo)
		remote = mergeRemote(t, repo)
		origin = mergeOriginCommit(t, remote, collisionOrigin)
		return repo, base
	}))
	w.mergeIdentity()
	w.runner.stateDir = t.TempDir()
	w.runner.getenv = integratorRoles(t)
	first := w.commit(w.base, collisionEpic, "-- epic\n")
	second := w.commit(w.base, "b.go", "two\n")
	w.pass()
	w.planTurn()
	w.accept(1, w.base, first)
	w.accept(2, w.base, second)
	w.pass()

	run := runAt(t, w.s, integrateBatch)
	var batch collisionBatch
	if err := json.Unmarshal([]byte(run.Result), &batch); err != nil {
		t.Fatalf("Result %q: %v", run.Result, err)
	}
	wantReason := "T1 adds a migration whose version another file uses, on origin's main " + origin +
		" or in the batch base: " +
		"00002_epic.sql collides with origin's 00002_origin.sql; renumber the task's new migrations to 00003 in order"
	if len(batch.Composed) != 1 || batch.Composed[0].Task != 2 || len(batch.LeftOut) != 1 ||
		batch.LeftOut[0].Task != 1 || batch.LeftOut[0].Reason != wantReason ||
		!slices.Equal(batch.LeftOut[0].Conflicts, []string{collisionEpic}) ||
		batch.Migrations.Dir != "db/migrations" || batch.Migrations.Origin != origin {
		t.Fatalf("batch = %+v, want task 2 composed and task 1 left out with %q, checked against %s", batch,
			wantReason, origin)
	}

	id := workID(t, w.s, integrateBatch, "task integrator T1 1")
	i := slices.IndexFunc(w.fakes.steps.calls, func(start enginehost.StepStart) bool { return start.ID == id })
	if i < 0 {
		t.Fatalf("no task integrator round of task 1 among %+v", w.fakes.steps.calls)
	}
	start := w.fakes.steps.calls[i]
	if unmerged := nodeGit(t, start.Workspace, "ls-files", "-u"); unmerged != "" {
		t.Errorf("unmerged paths = %q, want none: task 1 merges with no conflict", unmerged)
	}
	if want := "\n## Migration collisions\n" + strings.Join(collisionLines(sideTask), "\n") +
		"\n\n## Previous attempt\n"; !strings.Contains(start.Prompt, want) {
		t.Errorf("prompt lacks %q:\n%s", want, start.Prompt)
	}

	nodeGit(t, start.Workspace, "commit", "-q", "-m", taskMergeMessage(1, first))
	kept := nodeGit(t, start.Workspace, "rev-parse", "HEAD")
	merged := func(commit string, changes []map[string]any) []string {
		encoded, err := json.Marshal(map[string]any{
			"status": "done", "verdict": "merged", "commit": commit, "explanation": "task 1 merged",
			"other_changes": changes,
		})
		if err != nil {
			t.Fatalf("encode return: %v", err)
		}
		return start.ReturnCheck(t.Context(), encoded)
	}
	failures := merged(kept, []map[string]any{})
	if want := "migrations: " + collisionEpic + " collides with origin's " + collisionOrigin; len(failures) != 1 ||
		!strings.HasPrefix(failures[0], want) {
		t.Errorf("return check of the merge with the collision = %q, want the one line %q", failures, want)
	}
	moved := renumbered(t, start.Workspace)
	if failures = merged(moved, renumberChanges("reason")); len(failures) != 0 {
		t.Fatalf("return check of the renumbered merge = %q, want no failure", failures)
	}
	endTaskStep(t, w.s, id, "done", "done", map[string]any{
		"status": "done", "verdict": "merged", "commit": moved, "explanation": "task 1 merged",
		"other_changes": renumberChanges("reason"),
	})
	w.pass()
	flow, err := w.s.EpicFlow(t.Context(), runEpic)
	if err != nil {
		t.Fatalf("EpicFlow: %v", err)
	}
	j := slices.IndexFunc(flow.Rounds, func(record store.IntegrateRound) bool {
		return record.Task == 1 && record.Round == 1
	})
	if j < 0 || flow.Rounds[j].Verdict != "merged" || flow.Rounds[j].Head != moved {
		t.Fatalf("rounds = %+v, want round 1 of task 1 merged at the renumbered %s", flow.Rounds, moved)
	}
	if len(flow.Checks) != 1 || flow.Checks[0].Gate != integrateDoneGate || flow.Checks[0].Revision != moved ||
		flow.Checks[0].State != store.NodeRunning || flow.Rounds[j].Outcome != "" {
		t.Fatalf("expected a pending gate on the renumbered task before composition: %+v", flow.Checks)
	}
	nodeEndCheck(t, w.s, flow.Checks[0].ID, 0, "")
	w.pass()
	if got := w.candidate(integrateBatch); got != moved {
		t.Fatalf("batch checks %s, want renumbered merge %s", got, moved)
	}
	w.endGate(integrateBatch, 0, "")
	w.pass()
	if tip := w.git("rev-parse", integrateBranch); tip != moved || epicOf(t, w.s).StoredBase != moved {
		t.Fatalf("branch at %s, want branch and stored base at %s", tip, moved)
	}
	files := w.git("ls-tree", "-r", "--name-only", moved, "db/migrations")
	if files != collisionBase+"\n"+collisionMoved {
		t.Errorf("integrated migrations = %q, want base and renumbered task", files)
	}
}
