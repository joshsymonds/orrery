package integration_test

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/cli"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	publicv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

// Run the committed test through a gatherer and interrupt its verifier while it holds
// the result. Restart on the same store and require the same process and one verdict.

// evidenceKillEpic is the id of the epic the test creates. Its repository prefix has the form a contract requires.
const evidenceKillEpic = "evidence-0123456/kill-test"

// evidenceKillAgreement is the agreement the single execution proves.
const evidenceKillAgreement = "evidence-0123456/judgment"

// evidenceKillAt is the unix time of the contract proposal.
const evidenceKillAt = 1700000000

// evidenceKillConclusion is the conclusion of the item, which is the one assertion the judge checks. The fake claude's
// JUDGEHOLDS case answers it, and the judge's prompt names it.
const evidenceKillConclusion = "JUDGEHOLDS"

// evidenceKillAgent is the agent the judge runs as. The role file of the rig defines it, as a step's agent is a role the
// role file defines, so the judge's step starts.
const evidenceKillAgent = "verifier"

const evidenceStages = `version=1
[[bindings]]
stage="release"
scope={required=true, phases=["green","claim"]}
[[bindings]]
stage="fulfillment"
scope={required=true, phases=["green","claim"]}
`

const evidenceDeclaration = `version=1
[[recipes]]
id="readme"
argv=["/bin/sh","check-readme"]
directory="."
members=[{id="contents",selector="base"}]
[[obligations]]
id="readme-check"
recipe="readme"
scope={required=true,phases=["green"]}
witnesses=[{id="contents",member="contents",assertion="The README check succeeds"}]
[[obligations]]
id="readme-claim"
recipe="readme"
scope={required=true,phases=["claim"]}
witnesses=[{id="base",member="contents",assertion="The reviewed README contains the base marker"}]
`

func verifierTest(script, conclusion string) *v1.EvidenceItem {
	return &v1.EvidenceItem{
		Kind: "test", Tests: []string{script}, Capture: []string{"/bin/sh", script},
		Limit: 60, Conclusion: conclusion, Judge: evidenceKillAgent,
	}
}

// The repository workflow leaves R1's green run to the test so it can interrupt the verifier.
const (
	evidenceKillWorkflow     = "plan-build"
	evidenceKillWorkflowText = "name: plan-build\nnodes:\n  - id: plan\n    kind: plan\n    body:\n" +
		"      - id: build\n        kind: build\n"
)

// evidenceKillRig is a repository whose project file declares the default gate pool, with the base commit an epic
// starts from.
type evidenceKillRig struct {
	f        *engineFixture
	scope    string
	stateDir string
	repo     string
	base     string
}

// newEvidenceKillRig builds the rig under the fixture's root. The repository ignores the fake claude's files, so they
// never show as changes to it, and it holds the project file and the commit the epic starts from.
func newEvidenceKillRig(t *testing.T) *evidenceKillRig {
	t.Helper()
	f, scope, _ := scopedFixture(t)
	// The judge's claude runs with this HOME, so it must exist.
	if err := os.Mkdir(filepath.Join(f.root, "home"), 0o700); err != nil {
		t.Fatalf("make home: %v", err)
	}
	// The machine's pool file would join the project's pools, and it may define the default gate pool too. The test
	// config directory does not exist, so the project file alone defines the pools.
	f.env = append(f.env, "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
		"XDG_CONFIG_HOME="+filepath.Join(f.root, "config"))
	stepReadoptWrite(t, filepath.Join(f.root, "config", "orrery", "role-definitions.toml"),
		roleDefinitionsText(evidenceKillAgent, "evidence"))
	host := testHost

	repo := filepath.Join(f.root, "repo")
	stepReadoptGit(t, f.root, "init", "-q", "-b", "main", repo)
	stepReadoptWrite(t, filepath.Join(repo, ".gitignore"), "fakeclaude.*\n")
	stepReadoptWrite(t, filepath.Join(repo, "README"), "base\n")
	stepReadoptWrite(t, filepath.Join(repo, "check-readme"), "grep -Fx base README\n")
	stepReadoptWrite(t, filepath.Join(repo, proof.DeclarationPath), evidenceDeclaration)
	stepReadoptWrite(t, filepath.Join(repo, proof.StagePolicyPath), evidenceStages)
	stepReadoptWrite(
		t,
		filepath.Join(repo, ".orrery", "workflows", evidenceKillWorkflow+".yaml"),
		evidenceKillWorkflowText,
	)
	stepReadoptWrite(t, filepath.Join(repo, ".orrery", "project.toml"), fmt.Sprintf(
		"[pools.gate]\nhost = %q\ncap = 1\nmembers = [\"m1\"]\n"+
			"wake = [%q, \"-c\", \"exit 0\"]\nwake_limit = 60\n"+
			"status = [%q, \"-c\", \"exit 0\"]\nstatus_limit = 60\n"+
			"admit = [%q, \"-c\", \"exit 0\"]\nadmit_limit = 60\n",
		host, f.shell, f.shell, f.shell))
	stepReadoptGit(t, repo, "add", "-A")
	stepReadoptGit(t, repo, "commit", "-q", "-m", "base")

	rig := &evidenceKillRig{
		f:        f,
		scope:    scope,
		stateDir: filepath.Dir(f.dbPath),
		repo:     repo,
		base:     stepReadoptGit(t, repo, "rev-parse", "HEAD"),
	}
	// A holder still held at the end of a failed test is cleared, after every daemon has stopped. A failed run can start
	// judge steps the test never names, so every holder in the state directory is cleared, not only those the test names.
	t.Cleanup(func() { clearHolders(t, rig.stateDir) })
	return rig
}

// clearHolders clears every holder under the state directory: the steps' holders and the gates' holders. The state
// directory is the test's own, so each holder in it is one the test started.
func clearHolders(t *testing.T, stateDir string) {
	t.Helper()
	for _, dir := range []string{filepath.Join(stateDir, "holders"), filepath.Join(stateDir, "gates", "holders")} {
		entries, err := os.ReadDir(dir)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			t.Fatalf("read holders %s: %v", dir, err)
		}
		for _, entry := range entries {
			clearHolder(t, filepath.Join(dir, entry.Name()))
		}
	}
}

// evidence returns the Evidence client of the session socket.
func (r *evidenceKillRig) evidence() enginev1connect.EvidenceClient {
	return enginev1connect.NewEvidenceClient(r.f.client, cli.SessionBaseURL)
}

// epics returns the Epics client of the session socket.
func (r *evidenceKillRig) epics() enginev1connect.EpicsClient {
	return enginev1connect.NewEpicsClient(r.f.client, cli.SessionBaseURL)
}

// steps returns the Steps client of the session socket.
func (r *evidenceKillRig) steps() enginev1connect.StepsClient {
	return enginev1connect.NewStepsClient(r.f.client, cli.SessionBaseURL)
}

// seedEvidenceDirector dates the working conversation to the freshly created repository, not the earlier agreement.
// Otherwise the daemon's first tidy can prune the idle Director before Plan preparation resolves its caller.
func seedEvidenceDirector(t *testing.T, st *store.Store, repo string) string {
	t.Helper()
	info, err := os.Stat(repo)
	if err != nil {
		t.Fatal(err)
	}
	writer := store.EngineAdd{ID: "evidence-director", Dir: repo, State: "idle", Host: testHost}
	if err := st.ApplyEngine(t.Context(), []store.EngineOp{writer}, info.ModTime()); err != nil {
		t.Fatal(err)
	}
	return writer.ID
}

func TestEvidenceDirectorSurvivesPrune(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "store.db")
	storetest.Seed(t, path)
	st, err := store.Open(ctx, path, storetest.NoSync())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Error(err)
		}
	})
	repo := t.TempDir()
	activity := time.Unix(evidenceKillAt, 0).Add(store.EventRetention + time.Second)
	if err := os.Chtimes(repo, activity, activity); err != nil {
		t.Fatal(err)
	}
	director := seedEvidenceDirector(t, st, repo)
	control := store.EngineAdd{ID: "stale-control", Dir: repo, State: "idle", Host: testHost}
	if err := st.ApplyEngine(ctx, []store.EngineOp{control}, time.Unix(evidenceKillAt, 0)); err != nil {
		t.Fatal(err)
	}
	if err := st.Prune(ctx, activity); err != nil {
		t.Fatal(err)
	}
	if id, ok, err := st.CallerSession(ctx, store.EpicCaller{Session: control.ID}); err != nil || ok || id != "" {
		t.Fatalf("stale control after prune: CallerSession = %q, %t, %v", id, ok, err)
	}
	t.Log("Prune removed the stale control")
	id, ok, err := st.CallerSession(ctx, store.EpicCaller{Session: director})
	if err != nil || !ok || id != "evidence-director" {
		t.Fatalf("Director after prune: CallerSession = %q, %t, %v", id, ok, err)
	}
	t.Logf("CallerSession resolved %s after prune", id)
}

// seedAgreement writes the proposed agreement while orreryd is offline, with the live conversation as writer.
func (r *evidenceKillRig) seedAgreement(t *testing.T, director string) *v1.EpicContract {
	t.Helper()
	contract := &v1.EpicContract{
		Id:         evidenceKillAgreement,
		Repository: r.repo,
		Title:      "Evidence kill test",
		Intent:     "A SIGKILL during a judge loses nothing and runs nothing twice.",
		Care:       "severe",
		Requirements: []*v1.EpicRequirement{{
			Id:   "R1",
			Text: "The judge holds once.",
			Item: verifierTest("check-readme", evidenceKillConclusion),
		}},
		Base: r.base,
	}
	body, err := protojson.Marshal(contract)
	if err != nil {
		t.Fatalf("encode contract %s: %v", evidenceKillAgreement, err)
	}
	st, err := store.Open(t.Context(), r.f.dbPath, storetest.NoSync())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	version := store.ContractVersion{
		Repository: r.repo, Title: contract.GetTitle(), Care: contract.GetCare(), Body: string(body),
		At: evidenceKillAt, Writer: director,
	}
	defer func() {
		if err := st.Close(); err != nil {
			t.Fatalf("close store: %v", err)
		}
	}()
	if err = st.ProposeContract(t.Context(), evidenceKillAgreement, version); err != nil {
		t.Fatalf("propose contract %s: %v", evidenceKillAgreement, err)
	}
	// With offline acceptance we saw a second launch and a stopped session while both
	// original processes were still live. The acceptance leaves a caller event whose
	// delivery can race host adoption and resume the Director. Leave acceptance to
	// public Begin so there is no such event until the restarted daemon follows turn one.
	events, err := st.ContractEvents(t.Context())
	if err != nil || len(events) != 0 {
		t.Fatalf("contract events before Director readoption = %v, %v; want none", events, err)
	}
	return contract
}

// heldDirector checks the process generations recorded for this exact session, not just a PID
// from the repository (a resumed fake writes the same files and restores its reply counter).
func (r *evidenceKillRig) heldDirector(t *testing.T, id, stage string) holder.Pids {
	t.Helper()
	h := r.f.historyOf(t, id)
	pids, err := holder.ReadPids(filepath.Join(r.stateDir, "holders", id))
	if err != nil {
		t.Fatalf("%s Director %s state=%s reason=%q: %v", stage, id, h.State, h.Reason, err)
	}
	pid := fakeClaudePID(t, r.repo)
	holderLive, holderErr := holder.Running(pids.Holder, pids.HolderStart)
	childLive, childErr := holder.Running(pids.Child, pids.ChildStart)
	t.Logf("%s Director=%s state=%s reason=%q holder=%d@%s live=%t child=%d@%s live=%t fake=%d", stage, id,
		h.State, h.Reason, pids.Holder, pids.HolderStart, holderLive, pids.Child, pids.ChildStart, childLive, pid)
	if err := errors.Join(holderErr, childErr); err != nil {
		t.Fatalf("%s Director %s liveness: %v", stage, id, err)
	}
	if !holderLive || !childLive || pid != pids.Child || h.State != "working" || h.Reason != "" ||
		!hasBlock(h, "fake trickle 1.1") {
		t.Fatalf("%s Director %s lost held turn", stage, id)
	}
	return pids
}

// createEpic prepares the Change from the reviewed base through public Begin.
func (r *evidenceKillRig) createEpic(t *testing.T) *orreryProcess {
	t.Helper()
	daemon := r.f.startOrreryd(t, true, "--holder-scope", r.scope)
	// Hold turn one at a block boundary. A completed reply leaves no work holding the
	// process, and Say can race asynchronous host adoption and resume a new child.
	dirs := []string{r.repo}
	paceStreams(t, dirs, 1)
	director := r.f.start(t, r.repo, engineStreamPrompt)
	r.f.waitForBlock(t, director, "fake trickle 1.1")
	original := r.heldDirector(t, director, "before stop")
	first := daemon
	defer func() {
		if t.Failed() {
			t.Logf("Director %s initial daemon: %s\ncurrent daemon: %s",
				director, first.stderr.String(), daemon.stderr.String())
		}
	}()
	check := func(stage string) {
		t.Helper()
		if got := r.heldDirector(t, director, stage); got != original {
			t.Fatalf("%s Director %s changed generation: %+v, want %+v", stage, director, got, original)
		}
	}
	wantExit(t, daemon.stop(t), 0)
	check("after stop")
	contract := r.seedAgreement(t, director)
	daemon = r.f.startOrreryd(t, true, "--holder-scope", r.scope)
	check("restart")

	// Only the restarted daemon can record this next block from the still-open turn.
	// No session command can start a replacement while we wait for readoption.
	advance := func(stage string, block int) {
		t.Helper()
		paceStreams(t, dirs, block)
		text := fmt.Sprintf("fake trickle 1.%d", block)
		r.f.waitForHistory(t, director, func(h store.EngineHistory) bool {
			if h.State != "working" {
				check(stage)
				t.Fatalf("Director %s became %s waiting for %s", director, h.State, text)
			}
			return hasBlock(h, text)
		})
		check(stage)
	}
	advance("readopted", 2)
	t.Logf("readoption handshake: Director=%s child=%d@%s streamed 1.1 -> 1.2",
		director, original.Child, original.ChildStart)

	contract.Id = evidenceKillEpic
	spec, err := protojson.Marshal(contract)
	if err != nil {
		t.Fatal(err)
	}
	client := orreryv1connect.NewDeliveryClient(r.f.client, cli.SessionBaseURL)
	proposal := connect.NewRequest(&publicv1.DeliveryDecideRequest{
		Contract: evidenceKillAgreement, Version: 1, Action: "plan", Reason: "Use the committed README.",
		Proposed: &publicv1.DeliveryPlan{Changes: []*publicv1.DeliveryChange{{
			Id: evidenceKillEpic, Repository: r.repo, Title: contract.GetTitle(), Base: r.base, Target: "main",
			Reason: "Verify the committed README with check-readme.", Owns: []string{"R1"}, Specification: string(spec),
			Workflow: evidenceKillWorkflow,
		}}},
	})
	proposal.Header().Set(protocol.HeaderSession, director)
	plan, err := client.Decide(t.Context(), proposal)
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	decisions := plan.Msg.GetRecord().GetDecisions()
	if len(decisions) != 1 || decisions[0].GetSession() != director {
		t.Fatalf("plan decisions = %v, want Director %s", decisions, director)
	}
	proposed := decisions[0].GetSession()
	check("proposal")
	r.beginDelivery(t, client, plan.Msg.GetRecord().GetPlan().GetRevision())
	epic := r.epicRecord(t)
	if got := epic.GetWorkflow().GetName(); got != evidenceKillWorkflow {
		t.Fatalf("pinned workflow = %q, want %q", got, evidenceKillWorkflow)
	}
	prepared := epic.GetSteerer()
	if prepared != proposed {
		t.Fatalf("prepared steerer = %q, want proposing Director %q", prepared, proposed)
	}
	advance("prepared", 3)
	t.Logf("director held through preparation: proposal=%s prepared=%s", proposed, prepared)
	r.f.stopScoped(t, director, r.repo)
	return daemon
}

// The private client shares serve's uid and can copy every public header. Only the guarded public process may
// start the work. Exercise the real session socket and both built binaries before interrupting the judge.
func (r *evidenceKillRig) beginDelivery(t *testing.T, private orreryv1connect.DeliveryClient, revision int64) {
	t.Helper()
	ctx := t.Context()
	serve, base := startAPIServe(t, r.f.env, r.f.server)
	registerServeDevices(t, base, exampleLogin)
	public := orreryv1connect.NewDeliveryClient(&http.Client{}, base)
	begin := &publicv1.DeliveryDecideRequest{
		Contract: evidenceKillAgreement, Version: 1, Plan: revision,
		Action: "begin", Reason: "Use the approved fixture with discovery open.", Accepting: []string{"discovery"},
	}
	if _, err := private.Decide(ctx, connect.NewRequest(begin)); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("callerless private begin: %v", err)
	}
	forged := guardedRequest(begin)
	forged.Header().Set(protocol.HeaderOwnerLogin, exampleLogin)
	if _, err := private.Decide(ctx, forged); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("private begin with copied public identity: %v", err)
	}
	if _, err := public.Decide(ctx, connect.NewRequest(begin)); err == nil {
		t.Fatal("public begin without authentication")
	}
	reply, err := public.Decide(ctx, guardedRequest(begin))
	if err != nil {
		t.Fatalf("public begin: %v", err)
	}
	decisions := reply.Msg.GetRecord().GetDecisions()
	if len(decisions) != 2 || decisions[0].GetActor() != "director" || decisions[1].GetActor() != "owner" ||
		decisions[1].GetSession() != "" {
		t.Fatalf("decision attribution: %v", decisions)
	}
	waitUntil(t, func() bool {
		read, err := public.Get(ctx, guardedRequest(&publicv1.DeliveryGetRequest{Contract: evidenceKillAgreement}))
		if err != nil {
			t.Fatal(err)
		}
		if read.Msg.Record.State == "preparation_failed" {
			t.Fatal(read.Msg.Record.Judgment)
		}
		return read.Msg.Record.State != "preparing"
	})
	wantExit(t, serve.stop(t), 0)
}

// runEvidence starts the run of the epic's R1 at the base commit in phase green, and returns its id.
func (r *evidenceKillRig) runEvidence(t *testing.T) string {
	t.Helper()
	resp, err := r.evidence().RunEvidence(t.Context(), connect.NewRequest(&v1.RunEvidenceRequest{
		Epic:     evidenceKillEpic,
		Item:     "R1",
		Revision: r.base,
		Phase:    "green",
	}))
	if err != nil {
		t.Fatalf("run evidence: %v", err)
	}
	run := resp.Msg.GetRun()
	if run.GetSource() != "captured" || run.GetRevision() != r.base || run.GetId() == "" {
		t.Fatal(run)
	}

	// The scripted peer holds its turn on JUDGEHOLDS. Supply the gatherer's two
	// requests while that step owns the brief, so the daemon runs the real capture.
	var gatherer *v1.Step
	waitUntil(t, func() bool {
		list, err := r.steps().ListSteps(t.Context(), connect.NewRequest(&v1.ListStepsRequest{
			Epic: evidenceKillEpic, Task: "gatherer",
		}))
		if err != nil {
			t.Fatal(err)
		}
		for _, step := range list.Msg.Steps {
			if step.End != "" {
				t.Fatalf("gatherer ended before capture: %v", step)
			}
			if step.Worktree != "" && fileContains(t, filepath.Join(step.Worktree, "fakeclaude.stdin"), run.Id) {
				gatherer = step
				return true
			}
		}
		return false
	})
	briefs := []string{run.Id}
	request := connect.NewRequest(&v1.CaptureEvidenceRequest{
		Commit: r.base, Argv: r.epicRecord(t).Contract.Requirements[0].Item.Capture, Briefs: briefs,
	})
	request.Header().Set(protocol.HeaderSession, gatherer.Id)
	capture, err := r.evidence().CaptureEvidence(t.Context(), request)
	if err != nil {
		t.Fatalf("capture R1: %v", err)
	}
	attach := connect.NewRequest(&v1.AttachEvidenceRequest{Capture: capture.Msg.Capture, Briefs: briefs})
	attach.Header().Set(protocol.HeaderSession, gatherer.Id)
	if _, err = r.evidence().AttachEvidence(t.Context(), attach); err != nil {
		t.Fatalf("attach R1: %v", err)
	}
	stepReadoptTouch(t, filepath.Join(gatherer.Worktree, "fakeclaude.release"))
	return run.Id
}

// runs returns the evidence runs the epic holds, as ListEvidence reports them.
func (r *evidenceKillRig) runs(t *testing.T) []*v1.EvidenceRun {
	t.Helper()
	resp, err := r.evidence().ListEvidence(
		t.Context(), connect.NewRequest(&v1.ListEvidenceRequest{Epic: evidenceKillEpic}),
	)
	if err != nil {
		t.Fatalf("list evidence of %s: %v", evidenceKillEpic, err)
	}
	return resp.Msg.GetRuns()
}

// run returns the row of the evidence run id, failing the test when the epic does not list it.
func (r *evidenceKillRig) run(t *testing.T, id string) *v1.EvidenceRun {
	t.Helper()
	for _, run := range r.runs(t) {
		if run.GetId() == id {
			return run
		}
	}
	t.Fatalf("evidence run %s is not listed for %s", id, evidenceKillEpic)
	return nil
}

// stepRow returns the row of step id as the Steps service reports it.
func (r *evidenceKillRig) stepRow(t *testing.T, id string) *v1.Step {
	t.Helper()
	resp, err := r.steps().StepStatus(t.Context(), connect.NewRequest(&v1.StepStatusRequest{Id: id}))
	if err != nil {
		t.Fatalf("read step %s: %v", id, err)
	}
	return resp.Msg.GetStep()
}

// judgeSteps returns the labeled steps of run's evidence task, which hold the run's judge steps.
func (r *evidenceKillRig) judgeSteps(t *testing.T, run string) []*v1.Step {
	t.Helper()
	resp, err := r.steps().ListSteps(t.Context(), connect.NewRequest(&v1.ListStepsRequest{
		Epic: evidenceKillEpic,
		Task: "evidence-" + run,
	}))
	if err != nil {
		t.Fatalf("list judge steps of run %s: %v", run, err)
	}
	return resp.Msg.GetSteps()
}

// awaitJudge waits until run is judging with a judge step, and returns the step's id.
func (r *evidenceKillRig) awaitJudge(t *testing.T, run string) string {
	t.Helper()
	var judge string
	waitUntil(t, func() bool {
		stored := r.run(t, run)
		if stored.State == "ended" {
			t.Fatalf("run ended before judgment: %v", stored)
		}
		judge = stored.GetJudgeStep()
		return stored.GetState() == "judging" && judge != ""
	})

	if got, want := r.run(t, run).LogHash, fmt.Sprintf("%x", sha256.Sum256([]byte("base\n"))); got != want {
		t.Fatalf("judge received log %q, want the README check output %q", got, want)
	}
	return judge
}

// requireCaptureWorktreesEmpty fails unless no capture worktree is left under the state directory.
func (r *evidenceKillRig) requireCaptureWorktreesEmpty(t *testing.T) {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(r.stateDir, "evidence-worktrees"))
	if errors.Is(err, fs.ErrNotExist) {
		return
	}
	if err != nil {
		t.Fatalf("read capture worktrees: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("capture worktrees left under the state directory = %d, want none", len(entries))
	}
}

// TestEvidenceReadoptSigkillDuringJudge proves that orreryd killed while an evidence run's judge step runs loses nothing and
// runs nothing twice. The restarted orreryd re-adopts the judge step without starting another, and the run ends passed with
// its verdict recorded.
func TestEvidenceReadoptSigkillDuringJudge(t *testing.T) {
	t.Parallel()
	r := newEvidenceKillRig(t)
	r.f.nodeClock = newClockDriver(t)
	daemon := r.createEpic(t)
	run := r.runEvidence(t)

	judge := r.awaitJudge(t, run)
	judgeDir := r.stepRow(t, judge).GetWorktree()
	if judgeDir == "" {
		t.Fatalf("judge step %s names no worktree", judge)
	}
	waitUntil(t, func() bool {
		return fileContains(t, filepath.Join(judgeDir, "fakeclaude.stdin"), evidenceKillConclusion)
	})

	judgePID := fakeClaudePID(t, judgeDir)
	// The judge is read-only, so its worktree, and the fake's stdin log in it, is removed as soon as its end is stored.
	// A link to the log outside the worktree keeps every line the fake appends, for the count once the run has ended.
	judgeLog := filepath.Join(r.f.root, "judge")
	if err := os.Mkdir(judgeLog, 0o700); err != nil {
		t.Fatalf("make judge log directory: %v", err)
	}
	if err := os.Link(
		filepath.Join(judgeDir, "fakeclaude.stdin"), filepath.Join(judgeLog, "fakeclaude.stdin"),
	); err != nil {
		t.Fatalf("link the judge's stdin log: %v", err)
	}

	killOrreryd(t, daemon)
	daemon = r.f.startOrreryd(t, true, "--holder-scope", r.scope)
	if got := r.run(t, run).GetJudgeStep(); got != judge {
		t.Fatalf("judge step of run %s after the restart = %q, want %q", run, got, judge)
	}
	if end := r.stepRow(t, judge).GetEnd(); end != "" {
		t.Fatalf("judge step %s ended %q after the restart, want it still running", judge, end)
	}
	requireProcessRunning(t, judgePID)
	if n := len(r.judgeSteps(t, run)); n != 1 {
		t.Fatalf("judge steps of run %s after the restart = %d, want 1", run, n)
	}

	stepReadoptTouch(t, filepath.Join(judgeDir, "fakeclaude.release"))
	waitUntil(t, func() bool { return r.run(t, run).GetState() == "ended" })
	stored := r.run(t, run)
	if stored.GetVerdict() != "holds" || !stored.GetPassed() || stored.GetExit() != 0 {
		t.Fatalf("run %s verdict %q passed %t exit %d, want holds, passed, exit 0; reason %q",
			run, stored.GetVerdict(), stored.GetPassed(), stored.GetExit(), stored.GetJudgeReason())
	}
	if n := len(r.runs(t)); n != 1 {
		t.Fatalf("evidence runs of %s = %d, want 1", evidenceKillEpic, n)
	}
	judges := r.judgeSteps(t, run)
	if len(judges) != 1 || judges[0].GetId() != judge || judges[0].GetEnd() != "done" {
		t.Fatalf("judge steps of run %s = %+v, want the one step %s ended done", run, judges, judge)
	}
	if n := promptsWritten(t, judgeLog, evidenceKillConclusion); n != 1 {
		t.Fatalf("fake claude read the judge prompt %d times, want 1", n)
	}
	r.requireCaptureWorktreesEmpty(t)
	waitGone(t, judgePID)
	wantExit(t, daemon.stop(t), 0)
}

// Check that preparing the Change and judging it preserved the approved requirement and both reviewed pins.
func (r *evidenceKillRig) requireEvidenceAgreement(t *testing.T) {
	t.Helper()
	st, err := store.Open(t.Context(), r.f.dbPath, storetest.NoSync())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	record, err := st.Contract(t.Context(), evidenceKillAgreement)
	if err != nil {
		t.Fatalf("read contract %s: %v", evidenceKillAgreement, err)
	}
	row, err := st.Epic(t.Context(), evidenceKillEpic)
	if closeErr := st.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	if err != nil {
		t.Fatal(err)
	}
	if len(record.Versions) != 1 {
		t.Fatalf("versions of %s = %d, want 1", evidenceKillAgreement, len(record.Versions))
	}
	var contract v1.EpicContract
	if err := protojson.Unmarshal([]byte(record.Versions[0].Body), &contract); err != nil {
		t.Fatal(err)
	}
	if contract.Id != evidenceKillAgreement || contract.Base != r.base || len(contract.Requirements) != 1 ||
		!proto.Equal(contract.Requirements[0].Item, verifierTest("check-readme", evidenceKillConclusion)) {
		t.Fatal(&contract)
	}
	if row.ProofPin == nil || row.ProofStages == nil || row.ProofPin.Base != r.base || row.ProofStages.Base != r.base ||
		string(row.ProofPin.Original) != evidenceDeclaration || string(row.ProofStages.Original) != evidenceStages {
		t.Fatalf("wrong proof pins: %+v %+v", row.ProofPin, row.ProofStages)
	}
}

// epicRecord returns the stored epic as the Epics service reports it.
func (r *evidenceKillRig) epicRecord(t *testing.T) *v1.StoredEpic {
	t.Helper()
	resp, err := r.epics().GetEpic(t.Context(), connect.NewRequest(&v1.GetEpicRequest{Id: evidenceKillEpic}))
	if err != nil {
		t.Fatalf("get epic %s: %v", evidenceKillEpic, err)
	}
	return resp.Msg.GetEpic()
}

func TestEvidenceRunReadsApprovedVerifierTest(t *testing.T) {
	t.Parallel()
	r := newEvidenceKillRig(t)
	r.f.nodeClock = newClockDriver(t)
	daemon := r.createEpic(t)

	run := r.runEvidence(t)
	judge := r.awaitJudge(t, run)
	judgeDir := r.stepRow(t, judge).GetWorktree()
	if judgeDir == "" {
		t.Fatalf("judge step %s names no worktree", judge)
	}
	waitUntil(t, func() bool {
		return fileContains(t, filepath.Join(judgeDir, "fakeclaude.stdin"), evidenceKillConclusion)
	})
	stepReadoptTouch(t, filepath.Join(judgeDir, "fakeclaude.release"))
	waitUntil(t, func() bool { return r.run(t, run).GetState() == "ended" })
	stored := r.run(t, run)
	if stored.GetVerdict() != "holds" || !stored.GetPassed() || stored.GetExit() != 0 {
		t.Fatalf("run %s verdict %q passed %t exit %d, want holds, passed, exit 0; reason %q",
			run, stored.GetVerdict(), stored.GetPassed(), stored.GetExit(), stored.GetJudgeReason())
	}

	requirements := r.epicRecord(t).GetContract().GetRequirements()
	if len(requirements) != 1 {
		t.Fatalf("requirements of %s = %d, want 1", evidenceKillEpic, len(requirements))
	}
	want := verifierTest("check-readme", evidenceKillConclusion)
	if got := requirements[0].GetItem(); !proto.Equal(got, want) {
		t.Fatalf("item of R1 after the run = %v, want %v", got, want)
	}
	wantExit(t, daemon.stop(t), 0)
	r.requireEvidenceAgreement(t)
}
