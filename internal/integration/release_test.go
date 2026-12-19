package integration_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/joshsymonds/orrery/internal/build"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	publicv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/journeys/project"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/store/pgtest"
	"github.com/joshsymonds/orrery/internal/storetest"
	"github.com/joshsymonds/orrery/internal/waittest"
)

// The tests in this file run a release of a clean epic through the real orreryd, with the fake claude in place of claude
// and a bare local origin for the epic's repository. Each release step and the judge run as steps, and the tests wait on
// the rows those steps and the release write. They live in internal/integration because they start the orreryd binary
// and read the store over its socket, which crosses the packages the release runs in.

// releaseRole and judgeRole are the roles a release step and the judge start under. A step's agent is the name of its
// role, which the role file defines.
const (
	releaseRole = "release"
	judgeRole   = "judge"
)

// releasedPhase is the phase a release whose judge passed ends the epic in.
const releasedPhase = "released"

// releaseStepText is the step the tests release. Its text holds RELEASEDONE, which the fake claude answers with one
// commit and a done return. releaseStepFails is a step whose text holds no keyword, so the fake answers it with no
// structured return and the step does not end done.
const (
	releaseStepText  = "RELEASEDONE tag the release"
	releaseStepFails = "tag the release"
)

// releaseThen is the promise the judge checks. It holds no keyword, because the release step's prompt carries it too,
// so a keyword here would have the fake claude answer the release step as a judge.
const releaseThen = "the release is tagged on main"

// releaseEvidence is the evidence the fake claude returns for RELEASEDONE. It holds JUDGERELEASED, so the judge is
// reached through the step's evidence, which only the judge's prompt carries.
const releaseEvidence = "fake release evidence JUDGERELEASED"

// releaseWorktrees and releaseWorktreeName are the directory under the state directory that holds one directory per
// release step, and the worktree under it a writing release step runs in.
const (
	releaseWorktrees    = "release-worktrees"
	releaseWorktreeName = "wt"
)

// releaseNodesText is the workflow the release tests pin: one release node at the top level.
const releaseNodesText = "name: " + nodesName + "\nnodes:\n  - id: release\n    kind: release\n"

// newReleaseRig returns the nodes rig with the role file the release defines, a bare origin of the repository, and the
// epic branch at the base. The fake claude writes its files into the worktrees, so the repository's info/exclude
// ignores them.
func newReleaseRig(t *testing.T) *buildRig {
	t.Helper()
	r := newNodesRig(t)
	stepReadoptWrite(t, filepath.Join(r.f.root, "config", "orrery", "role-definitions.toml"),
		roleDefinitionsText(releaseRole, judgeRole, evidenceKillAgent, "planner"))
	claude := filepath.Join(r.f.root, "home", ".claude")
	r.f.env = append(r.f.env, "CLAUDE_CONFIG_DIR="+claude)
	stepReadoptWrite(t, filepath.Join(r.repo, ".git", "info", "exclude"), "fakeclaude.*\n")
	for name, contents := range project.Files() {
		path := filepath.Join(r.repo, name)
		if name == ".orrery/project.toml" {
			pools, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			contents = string(pools) + "\n" + contents
		}
		stepReadoptWrite(t, path, contents)
		if strings.HasPrefix(contents, "#!") {
			if err := os.Chmod(path, 0700); err != nil {
				t.Fatal(err)
			}
		}
	}
	stepReadoptGit(t, r.repo, "add", "-A")
	stepReadoptGit(t, r.repo, "commit", "-qm", "declare the release checks")
	origin := filepath.Join(r.f.root, "origin.git")
	stepReadoptGit(t, r.f.root, "clone", "-q", "--bare", r.repo, origin)
	stepReadoptGit(t, r.repo, "remote", "add", "origin", origin)
	stepReadoptWrite(t, filepath.Join(r.repo, "greeting.go"), project.Fixed)
	stepReadoptGit(t, r.repo, "commit", "-qam", "fix the greeting")
	r.base = stepReadoptGit(t, r.repo, "rev-parse", "HEAD")
	stepReadoptGit(t, r.repo, "update-ref", build.BranchRef(buildRigEpic), r.base)
	return r
}

type releaseDeclaration struct{ object string }

func (d releaseDeclaration) ReadProofBlob(_ context.Context, _, _, _, path string) (string, []byte, bool, error) {
	return d.object, []byte(project.Files()[proof.DeclarationPath]), path == proof.DeclarationPath, nil
}

// Seed an accepted single-Change delivery and the completed integration that
// the independent release reviewer reads before the first writing step.
func seedReleaseEpic(t *testing.T, r *buildRig, steps ...store.EpicReleaseStep) {
	t.Helper()
	ctx := t.Context()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	st, err := store.Open(ctx, r.f.dbPath, storetest.NoSync())
	check(err)
	at := time.Unix(evidenceKillAt, 0)
	actor := seedEvidenceDirector(t, st, r.repo)
	const design = "release-test"
	const agreement = "build-0123456/release"
	const claim = "TestGreeting passes: greeting() returns hello"
	base := stepReadoptGit(t, r.repo, "rev-parse", "HEAD^")
	spec := &v1.EpicContract{
		Id:         agreement,
		Repository: r.repo,
		Title:      "Ship the release",
		Intent:     "run a release through real steps",
		Care:       "severe",
		Base:       base,
		Requirements: []*v1.EpicRequirement{
			{
				Id:   "R1",
				Text: claim,
				Item: &v1.EvidenceItem{
					Kind:       "test",
					Tests:      []string{"greeting_test.go"},
					Capture:    []string{"/usr/bin/env", "go", "test", "-count=1", "-v", "-run", "^TestGreeting$", "."},
					Limit:      60,
					Judge:      evidenceKillAgent,
					Conclusion: claim,
				},
			},
		},
	}
	check(st.CreateDesign(ctx, store.Design{ID: design, Title: spec.Title, Conversation: actor, Created: at}))
	body, err := protojson.Marshal(spec)
	check(err)
	check(st.ProposeContractInDesign(ctx, design, agreement, store.ContractVersion{
		Repository: r.repo, Title: spec.Title, Care: spec.Care, Body: string(body), Writer: actor, At: at.Unix()}))
	spec.Id = buildRigEpic
	body, err = protojson.Marshal(spec)
	check(err)
	member := &publicv1.DeliveryChange{
		Workflow:      nodesName,
		Id:            buildRigEpic,
		Repository:    r.repo,
		Host:          testHost,
		Base:          base,
		Title:         spec.Title,
		Target:        "main",
		Reason:        claim,
		Owns:          []string{"R1"},
		Specification: string(body),
	}
	request := &publicv1.DeliveryDecideRequest{
		Action:   "plan",
		Contract: agreement,
		Version:  1,
		Reason:   claim,
		Proposed: &publicv1.DeliveryPlan{Changes: []*publicv1.DeliveryChange{member}},
	}
	stage := func(context.Context, string, []string) (store.AcceptedOpen, error) { return store.AcceptedOpen{}, nil }
	_, err = st.DecideDelivery(ctx, request, "director", actor, at, nil, stage)
	check(err)
	object := func(path string) string { return stepReadoptGit(t, r.repo, "rev-parse", base+":"+path) }
	pin, err := proof.Resolve(
		ctx,
		releaseDeclaration{object(proof.DeclarationPath)},
		proof.ResolveRequest{Repository: r.repo, Host: testHost, Base: base, Authority: agreement},
	)
	check(err)
	stages, err := proof.PinStages(pin, object(proof.StagePolicyPath), []byte(project.Files()[proof.StagePolicyPath]))
	check(err)
	req := store.RequirementOf(spec.Requirements[0])
	row := store.ChangeRow{
		Gates:        []store.EpicGate{{Name: "check", Argv: req.Item.Capture, Limit: req.Item.Limit}},
		ID:           buildRigEpic,
		Host:         testHost,
		Repository:   r.repo,
		Base:         base,
		Title:        spec.Title,
		Approved:     "approved text",
		Intent:       spec.Intent,
		Care:         spec.Care,
		Approach:     "release steps",
		ReleaseThen:  releaseThen,
		Checks:       "just check",
		Phase:        "accepted",
		Created:      at,
		Changed:      at,
		Workflow:     nodesPin(t, releaseNodesText),
		ReleaseSteps: steps,
		Requirements: []store.ChangeRequirement{
			req,
		},
		Exclusions:  []string{buildRigExclusion},
		Decisions:   []store.EpicDecision{{Text: buildRigDecision}},
		ProofPin:    pin,
		ProofStages: stages,
	}
	request.Action, request.Plan, request.Proposed = "begin", 1, nil
	_, err = st.DecideDelivery(ctx, request, "owner", "", at, []store.ChangeRow{row}, stage)
	check(err)
	_, err = st.ClaimTurn(ctx, buildRigEpic, at)
	check(err)
	turn := store.PlannerTurnResult{
		Outline: "Fix greeting", Outcome: "complete",
		Tasks: []store.EpicTaskInput{{
			Title: "Fix greeting", Deliverable: "hello", Files: []string{"greeting.go"},
			Requirements: []string{req.ID}, Gate: "check", Evidence: req.Item,
		}},
	}
	check(st.CompleteTurn(ctx, buildRigEpic, 1, turn, at))
	accepted := store.TaskBuild{Stage: build.StageVerify, Attempt: 1, Base: base, Revision: r.base}
	check(st.SetTaskBuild(ctx, buildRigEpic, 1, store.TaskBuild{}, accepted))
	check(st.AcceptTask(ctx, buildRigEpic, 1, accepted, "reviewed"))
	run := store.NodeRun{
		Path:    "integrate",
		Node:    "integrate",
		Kind:    "integrate",
		ID:      store.NodeRunID(buildRigEpic, "integrate", 0, ""),
		Attempt: 1,
	}
	check(st.StartNodes(ctx, buildRigEpic, []store.NodeRun{run}, nil, at))
	check(st.PrepareNode(ctx, buildRigEpic, run.Path, 1, r.base, ""))
	check(st.RecordNodeResult(ctx, buildRigEpic, run.Path, 1, `{"verification":{"turn":1,"step":"planner"}}`))
	capture := func(id, path, revision string, exit int, output string) {
		receipt := store.NodeCheck{
			ID: id, Epic: buildRigEpic, Path: path, Revision: revision, Argv: req.Item.Capture, Limit: req.Item.Limit,
		}
		check(st.AddNodeCheck(ctx, receipt, at))
		check(st.EndNodeCheck(ctx, id, store.NodeCheckEnd{Exit: exit, Stdout: output}, at))
	}
	capture("red", store.OrdinaryReceiptPath(1, 0, "red", 0), base, 1, "--- FAIL: TestGreeting\n")
	capture("green", store.OrdinaryReceiptPath(1, 0, "green", 0), r.base, 0, "--- PASS: TestGreeting\n")
	capture(store.NodeWorkID(run.ID, 1, "repro R1"), run.Path, base, 1, "--- FAIL: TestGreeting\n")
	end := store.BatchEnd{Path: run.Path, Attempt: run.Attempt, Outcome: "passed"}
	check(st.EndBatch(ctx, buildRigEpic, end, nil, at))
	freezeReviewRow(t, r.f.dbPath, buildRigEpic, r.base)
	check(st.EndEpic(ctx, buildRigEpic, store.PhaseClean, "", nil, at))
	check(st.Close())
}

// freezeReviewRow stores the review of epic id as frozen at revision in the store file at path, the row a review
// leaves on an epic that ended clean. It writes the row directly: a review run's freeze also sets the epic's phase to
// reviewing, which the release epic is not in.
func freezeReviewRow(t *testing.T, path, id, revision string) {
	t.Helper()
	pgtest.Populate(t, path, "INSERT INTO epic_reviews (epic, frozen) VALUES ($1, $2)", id, revision)
}

// releaseEpic returns the rig's epic as the Epics service reports it, with its release runs and its tells.
func (r *buildRig) releaseEpic(t *testing.T) *v1.StoredEpic {
	t.Helper()
	resp, err := r.epics().GetEpic(t.Context(), connect.NewRequest(&v1.GetEpicRequest{
		Id:      buildRigEpic,
		History: true,
	}))
	if err != nil {
		t.Fatalf("get epic %s: %v", buildRigEpic, err)
	}
	return resp.Msg.GetEpic()
}

// releaseRunOf returns the release run of part at position in epic, and whether epic holds one.
func releaseRunOf(epic *v1.StoredEpic, part string, position int64) (*v1.EpicReleaseRun, bool) {
	for _, run := range epic.GetReleases() {
		if run.GetPart() == part && run.GetPosition() == position {
			return run, true
		}
	}
	return nil, false
}

// passReleaseUntil signals daemon, which runs with --flow-ticks at ack, to run its flow one pass at a time until done
// reports true, as passUntil does. what names the state it waits for. It has no deadline of its own: each pass is
// awaited in ack, and an orreryd that exits fails the test from its watcher, which the next pass's wait ends on.
func (r *buildRig) passReleaseUntil(
	t *testing.T,
	daemon *orreryProcess,
	ack, what string,
	done func(*v1.StoredEpic) bool,
) {
	t.Helper()
	for {
		epic := r.releaseEpic(t)
		if done(epic) {
			break
		}
		if epic.GetPhase() == store.PhaseStopped || epic.GetParked() != "" {
			t.Fatalf("waiting for %s, release stopped: %s", what, epic.GetParked())
		}
		stopIfFailed(t)
		r.signalPass(t, daemon, ack)
	}
	t.Logf("reached %s", what)
}

func (r *buildRig) awaitReleaseStep(t *testing.T, daemon *orreryProcess, ack, role string) *v1.Step {
	t.Helper()
	var found *v1.Step
	r.passReleaseUntil(t, daemon, ack, role+" step to start", func(*v1.StoredEpic) bool {
		for _, s := range r.epicSteps(t) {
			if s.GetAgent() == role {
				found = s
				return true
			}
		}
		return false
	})
	return found
}

// TestReleaseRunsStepsThroughRealOrreryd proves that orreryd runs a clean epic's release through real steps. Its release
// step is an unowned writing step in a worktree under the state directory. The store holds the step's end and its one
// commit before the judge starts, the judge's end is done, and the epic then ends released with one tell.
func TestReleaseRunsStepsThroughRealOrreryd(t *testing.T) {
	r := newReleaseRig(t)
	seedReleaseEpic(t, r, store.EpicReleaseStep{Step: releaseStepText, Target: "main", Undo: "none"})
	daemon, ack := r.startPassDaemon(t, "first")
	t.Cleanup(func() { clearHolders(t, r.stateDir) })

	step := r.awaitReleaseStep(t, daemon, ack, releaseRole)
	wt := filepath.Join(r.stateDir, releaseWorktrees, step.GetId(), releaseWorktreeName)
	if step.GetAgent() != releaseRole || step.GetReadOnly() || step.GetTask() != "" ||
		step.GetEpic() != buildRigEpic || step.GetRevision() != r.base || step.GetWorkspace() != wt {
		t.Fatalf("release step %+v, want an unowned writing step under role %s at base %s in worktree %s",
			step, releaseRole, r.base, wt)
	}
	stdin := filepath.Join(wt, "fakeclaude.stdin")
	waittest.Until(t, daemon.done, "the release step's prompt reaching its fake claude", func() bool {
		return fileContains(t, stdin, releaseStepText)
	})
	if !fileContains(t, filepath.Join(wt, "fakeclaude.args"), "--agent "+releaseRole) {
		t.Fatalf("fake claude was not started with --agent %s", releaseRole)
	}
	stepReadoptTouch(t, filepath.Join(wt, "fakeclaude.release"))
	r.awaitEnd(t, daemon, step.GetId())
	if end := r.stepRow(t, step.GetId()).GetEnd(); end != "done" {
		t.Fatalf("release step %s ended %q, want done", step.GetId(), end)
	}

	judge := r.awaitReleaseStep(t, daemon, ack, judgeRole)
	run, ok := releaseRunOf(r.releaseEpic(t), store.ReleasePartStep, 1)
	if !ok || !run.GetPassed() || run.GetEnd() != "done" || run.GetEvidence() != releaseEvidence ||
		len(run.GetCommits()) != 1 || run.GetHead() != run.GetCommits()[0] || run.GetHead() == r.base {
		t.Fatalf("release step 1 %+v when the judge started, want passed at one new commit with its evidence", run)
	}

	if judge.GetAgent() != judgeRole || !judge.GetReadOnly() || judge.GetRevision() != r.base ||
		judge.GetEpic() != buildRigEpic {
		t.Fatalf("judge step %+v, want a read-only step under role %s at base %s", judge, judgeRole, r.base)
	}
	t.Run("the judge's prompt carries the step's evidence", func(t *testing.T) {
		judgeStdin := filepath.Join(judge.GetWorktree(), "fakeclaude.stdin")
		waittest.Until(t, daemon.done, "the judge's prompt carrying the evidence and postcondition", func() bool {
			return fileContains(t, judgeStdin, releaseEvidence) && fileContains(t, judgeStdin, releaseThen)
		})
	})
	stepReadoptTouch(t, filepath.Join(judge.GetWorktree(), "fakeclaude.release"))
	r.awaitEnd(t, daemon, judge.GetId())
	r.passReleaseUntil(t, daemon, ack, "the judge's run to be recorded", func(epic *v1.StoredEpic) bool {
		_, recorded := releaseRunOf(epic, store.ReleasePartJudge, 0)
		return recorded
	})
	judged, _ := releaseRunOf(r.releaseEpic(t), store.ReleasePartJudge, 0)
	if !judged.GetPassed() || judged.GetEnd() != "done" {
		t.Fatalf("judge run %+v, want ended done and passed", judged)
	}

	// orreryd's Ending is the store's EndEpic: the passed judge ends the epic released with one tell that names no gap.
	r.passReleaseUntil(t, daemon, ack, "the judge's ending to release the epic", func(epic *v1.StoredEpic) bool {
		return epic.GetPhase() == releasedPhase
	})
	released := r.releaseEpic(t)
	if released.GetPhase() != releasedPhase {
		t.Fatalf("epic phase %q after the judge passed, want %q", released.GetPhase(), releasedPhase)
	}
	endings := 0
	for _, tell := range released.GetTells() {
		if tell.GetText() == "Released. No gaps." {
			endings++
		}
	}
	if endings != 1 {
		t.Fatalf("tells %+v hold %d endings, want one", released.GetTells(), endings)
	}
	wantExit(t, daemon.stop(t), 0)
}

// TestReleaseStepNotDoneStopsRelease proves that a release step whose end is not done stops the release: the epic is
// stopped and parked with a park reason that names step 1 by number and target, and adds that reason as its one tell,
// since the planner answers a release step's stop.
func TestReleaseStepNotDoneStopsRelease(t *testing.T) {
	t.Parallel()
	r := newReleaseRig(t)
	seedReleaseEpic(t, r, store.EpicReleaseStep{Step: releaseStepFails, Target: "main", Undo: "none"})
	daemon, ack := r.startPassDaemon(t, "first")
	t.Cleanup(func() { clearHolders(t, r.stateDir) })

	step := r.awaitReleaseStep(t, daemon, ack, releaseRole)
	r.awaitEnd(t, daemon, step.GetId())
	if end := r.stepRow(t, step.GetId()).GetEnd(); end == "done" {
		t.Fatalf("release step %s ended done, want a step that does not end done", step.GetId())
	}

	r.passReleaseUntil(t, daemon, ack, "the release to stop", func(epic *v1.StoredEpic) bool {
		return epic.GetPhase() == store.PhaseStopped
	})
	epic := r.releaseEpic(t)
	run, ok := releaseRunOf(epic, store.ReleasePartStep, 1)
	if !ok || run.GetPassed() || run.GetEnd() == "done" {
		t.Fatalf("release step 1 %+v, want recorded failed", run)
	}
	if named := "release step 1 (target main) failed:"; !strings.Contains(epic.GetParked(), named) {
		t.Fatalf("park reason %q does not name step 1 by number and target %q", epic.GetParked(), named)
	}
	if tells := epic.GetTells(); len(tells) != 1 || tells[0].GetText() != epic.GetParked() {
		t.Fatalf(
			"tells %+v, want the one tell of the park reason %q: the planner answers a release step's stop",
			tells,
			epic.GetParked(),
		)
	}
	wantExit(t, daemon.stop(t), 0)
}
