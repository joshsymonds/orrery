package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/build"
	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/evidence"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/waittest"
)

// Interrupt the first pass after durable judgment but before Decide can retain it.
type baselineRestart struct {
	*productionStages
	prepared          proof.StageKey
	interruptDelivery bool
	settled           chan proof.RunAuthority
}

func (r *baselineRestart) PrepareStage(
	ctx context.Context,
	auth proof.RunAuthority,
	spec proof.ActivationSpec,
	binding proof.StageBinding,
) (proof.StageKey, error) {
	key, err := r.productionStages.PrepareStage(ctx, auth, spec, binding)
	if r.interruptDelivery {
		if r.settled != nil && err == nil {
			auth.Access.Stage = key
			r.settled <- auth
		}
		// Simulate a daemon loss after filing the application, before the
		// runner receives any result from this call.
		return key, proof.ErrUnavailable
	}
	if err != nil {
		return key, fmt.Errorf("baseline: %w", err)
	}
	if spec.Requirement != "R1" || spec.TaskStage != enginehost.TaskBaseline {
		return key, proof.ErrForbidden
	}
	r.prepared = key
	return key, proof.ErrUnavailable
}

type baselineBuild struct {
	build.Steps
	build.Evidence
	st     *store.Store
	starts []string
	steps  []string
	stages enginehost.ProofStages
	gate   *enginehost.TaskProofRequest
	stale  bool
	writer store.StepRow
}

func (f *baselineBuild) Start(_ context.Context, start enginehost.StepStart) (string, error) {
	f.steps = append(f.steps, start.ID)
	f.writer = store.StepRow{ID: start.ID, Workspace: start.Workspace}
	f.gate = start.ProofGate
	f.stages = start.TaskStages
	return start.ID, nil
}

func (f *baselineBuild) Status(_ context.Context, id string) (store.StepRow, error) {
	if f.writer.ID != id {
		return store.StepRow{}, store.ErrNoStep
	}
	return f.writer, nil
}

func (f *baselineBuild) RunTask(
	ctx context.Context,
	id, change string,
	seq int64,
	revision, phase string,
	retried bool,
) (store.EvidenceRun, error) {
	row, err := f.st.Epic(ctx, change)
	if err != nil {
		return store.EvidenceRun{}, fmt.Errorf("task: %w", err)
	}
	f.starts = append(f.starts, id)
	if f.stale {
		revision = "stale"
	}
	run := store.EvidenceRun{
		ID:       id,
		Epic:     change,
		Item:     fmt.Sprintf("T%d", seq),
		Revision: revision,
		Phase:    phase,
		Spec:     row.Tasks[0].RunItem(phase),
		Source:   evidence.SourceSupplied,
		Retried:  retried,
		Created:  routingNow(),
	}
	if len(run.Spec.Capture) != 0 {
		run.Source = evidence.SourceCaptured
	}
	if err = f.st.AddEvidenceRun(ctx, run); err != nil {
		return run, fmt.Errorf("start: %w", err)
	}
	return run, nil
}

func TestProductionTaskBaseline(t *testing.T) {
	t.Parallel()
	t.Run("restart before retention and additional contribution", func(t *testing.T) {
		t.Parallel()
		productionBaseline(t, false)
	})
	t.Run("stale evidence cannot advance", func(t *testing.T) {
		t.Parallel()
		productionBaseline(t, true)
	})
}

type baselineFixture struct {
	*activationPlacement
	change string
	build  *baselineBuild
	cfg    build.Config
}

type baselineSetup struct {
	commandOnly     bool
	moveBase        bool
	additionalProof bool
	twoClaims       bool
	writerPolicy    string
}

func newBaselineFixture(t *testing.T, setup baselineSetup) *baselineFixture {
	t.Helper()
	ctx := t.Context()
	p, pin, stages, _ := productionFixtureWithPolicy(t, setup.writerPolicy)
	// Drive the isolated change exclusively through the passes below.
	p.host.stopFlow()
	<-p.host.flowDone
	writeRoutingFile(
		t,
		filepath.Join(p.getenv("XDG_CONFIG_HOME"), "orrery", "role-definitions.toml"),
		roleDefinitionsText("verifier", "warden", "planner", routingImplementer)+`writer_guide="Bounded work"`,
	)
	gate := store.EpicGate{
		Name:  "check",
		Argv:  []string{"/bin/true"},
		Limit: 60,
		Needs: []store.EpicGateNeed{{Pool: "gate", Count: 1}},
	}
	row := activationWithPeerPolicy(t, p, pin, stages, stages, []store.EpicGate{gate}, setup.twoClaims)
	if setup.moveBase {
		buildWiringGit(t, pin.Repository, "commit", "--allow-empty", "-qm", "advance main")
		head := buildWiringGit(t, pin.Repository, "rev-parse", "HEAD")
		moved, err := p.st.MoveEpicBase(ctx, row.ID, pin.Base, head, routingNow())
		if err != nil || !moved {
			t.Fatalf("move execution base: moved %v, error %v", moved, err)
		}
	}
	turn, err := p.st.ClaimTurn(ctx, row.ID, routingNow())
	if err != nil {
		t.Fatal(err)
	}
	plan := buildWiringPlan()
	task := &plan.Tasks[0]
	task.Requirements = nil
	task.Contributes = []string{"R1"}
	if setup.twoClaims {
		task.Contributes = append(task.Contributes, "R2")
	}
	// A supplied declaration needs a scoped judgment. The multi-proof case
	// measures the command first, then reviews the file at a separate slot.
	task.Evidence = evidence.Item{
		Kind: evidence.KindSupplied, Supplied: []string{proof.DeclarationPath}, Limit: 60,
		Conclusion: "The declaration covers the named test", Judge: "Read the declaration",
	}
	if setup.commandOnly {
		task.Evidence = evidence.Item{
			Kind:       evidence.KindCapture,
			Capture:    []string{"/bin/sh", "-c", "test -f wiring.go"},
			Limit:      60,
			Conclusion: "The build has wiring.go",
			Judge:      "verifier",
		}
	}
	if setup.additionalProof {
		task.AdditionalEvidence = []evidence.Item{task.Evidence}
		task.Evidence = evidence.Item{
			Kind: evidence.KindCapture, Capture: []string{"/bin/true"}, Limit: 60,
			Conclusion: "The build runs", Judge: "Read the command output",
		}
	}
	if err = p.st.CompleteTurn(ctx, row.ID, turn.Seq, plan, routingNow()); err != nil {
		t.Fatal(err)
	}
	placement := &activationPlacement{
		productionStages: p,
		finish:           true,
		sources: []*v1.ProofRecord_Input{
			{
				Name:       "source",
				Identity:   pin.Base,
				Sha256:     pin.SHA256,
				State:      v1.ProofRecord_OUTCOME_SUCCEEDED,
				Provenance: "controlled",
			},
		},
	}
	runs := enginehost.NewProofCoordinator(p.st, p.host.captures, p.check, placement, placement)
	runs.Services.Executor = placement
	p.host.proofRuns = runs
	p.driver = enginehost.ProofStageDriver{StageService: placement, Runs: runs}
	p.StageDecisions, p.StageScheduling = p.driver, p.driver
	f := &baselineBuild{st: p.st}
	cfg := build.Config{
		Store:       p.st,
		Steps:       f,
		Evidence:    f,
		ProofStages: p,
		StateDir:    t.TempDir(),
		Getenv:      p.getenv,
		Now:         routingNow,
	}
	return &baselineFixture{activationPlacement: placement, change: row.ID, build: f, cfg: cfg}
}

// recordedPass includes the interpreter's end-of-drive write. A task park
// already owns its wake, including on replay after a controller restart.
func (b *baselineFixture) recordedPass(t *testing.T) store.ChangeTask {
	t.Helper()
	ctx := t.Context()
	seq, err := b.st.StartHostCall(ctx, store.HostCall{Epic: b.change, Call: "run build"}, routingNow())
	if err != nil {
		t.Fatal(err)
	}
	report := build.New(b.cfg).PassTasks(ctx, b.change, []int64{1})
	end := store.HostCallEnd{Outcome: store.HostCallDone, Build: &report, Detail: report.Detail()}
	if err = b.st.EndHostCall(ctx, b.change, seq, end, routingNow()); err != nil {
		t.Fatal(err)
	}
	return b.currentTask(t)
}

func (b *baselineFixture) pass(t *testing.T) store.ChangeTask {
	t.Helper()
	ctx := t.Context()
	build.New(b.cfg).PassTasks(ctx, b.change, []int64{1})
	return b.currentTask(t)
}

func (b *baselineFixture) currentTask(t *testing.T) store.ChangeTask {
	t.Helper()
	epic, err := b.st.Epic(t.Context(), b.change)
	if err != nil || epic.Parked != "" {
		t.Fatalf("read %v park %s", err, epic.Parked)
	}
	return epic.Tasks[0]
}

func (b *baselineFixture) finishCapture(t *testing.T, id string) {
	t.Helper()
	ctx := t.Context()
	if err := b.st.RecordEvidenceCapture(ctx, id, store.EvidenceCapture{At: routingNow()}); err != nil {
		t.Fatal(err)
	}
	if err := b.st.RecordEvidenceVerdict(
		ctx, id, store.EvidenceVerdict{Verdict: "holds", Reason: "controlled", Passed: true, At: routingNow()},
	); err != nil {
		t.Fatal(err)
	}
}

func productionBaseline(t *testing.T, stale bool) {
	t.Helper()
	b := newBaselineFixture(t, baselineSetup{additionalProof: true})
	f := b.build
	f.stale = stale
	current := b.pass(t)
	for slot := range 2 {
		id := build.RunID(b.change, current, build.StageRed, 0, 0)
		if len(f.starts) != slot+1 || f.starts[slot] != id || current.Build.Attempt != 0 ||
			current.Build.Stage != build.StageRed ||
			current.Build.ProofPos != int64(slot) ||
			current.ProofRed() != nil {
			t.Fatalf("slot %d starts %v build %+v", slot, f.starts, current.Build)
		}
		b.finishCapture(t, id)
		if slot == 0 && !stale {
			restart := &baselineRestart{productionStages: b.productionStages}
			b.cfg.ProofStages = restart
			interrupted := b.pass(t)
			if restart.prepared.Key() == "" || interrupted.Build.RedRun != "" || interrupted.Build.Attempt != 0 ||
				b.launches != 1 ||
				len(f.starts) != 1 {
				t.Fatalf("before retention: %+v", interrupted.Build)
			}
			if _, err := b.st.ClaimTurn(t.Context(), b.change, routingNow()); !errors.Is(err, store.ErrNotClaimable) {
				t.Fatalf("interrupted service should leave the baseline resumable without a planner turn: %v", err)
			}
			b.cfg.ProofStages = b.productionStages
		}
		current = b.pass(t)
		if stale {
			if current.Build.RedRun != "" || current.Build.Stage != build.StageRed || len(f.steps) != 0 ||
				len(f.starts) != 1 {
				t.Fatal(current.Build)
			}
			return
		}
		if current.Build.RedRun != f.starts[0] || b.launches != slot+1 {
			t.Fatalf("launches %d build %+v", b.launches, current.Build)
		}
	}
	current = b.pass(t)
	if current.Build.Stage != build.StageImplement || current.Build.Attempt != 1 ||
		current.Build.ProofRuns != f.starts[1] ||
		current.Build.GreenRun != "" ||
		len(f.starts) != 2 ||
		len(f.steps) != 1 ||
		current.Build.Step != f.steps[0] {
		t.Fatalf("starts %v steps %v build %+v", f.starts, f.steps, current.Build)
	}
}

// Script only the verifier's applicability answer. The real coordinator must
// file it and the build must distinguish a refusal from a pending verifier.
type baselineRefusal struct {
	*activationPlacement
	auth    proof.RunAuthority
	request string
}

const baselineGap = "named test absent from the observed baseline"

func (r *baselineRefusal) Decide(ctx context.Context, j proof.Judgment) (*proof.Record, error) {
	if j.Request.GetRequest().GetApplicability() == nil {
		return r.activationPlacement.Decide(ctx, j)
	}
	r.request = j.Request.Id
	answer := activationJudgment(j.Request)
	answer.State = v1.ProofRecord_OUTCOME_MISSING
	answer.Reason = baselineGap
	app := answer.GetDecision().GetApplicability()
	app.Applicable = answer.State
	app.Coverage.Gaps = []string{baselineGap}
	return answer, nil
}

func (r *baselineRefusal) Launch(
	ctx context.Context, auth proof.RunAuthority, work proof.RunWork,
) (*v1.ProofRecord_Attempt, error) {
	r.auth = auth
	return r.activationPlacement.Launch(ctx, auth, work)
}

func TestProductionTaskBaselineMissingApplicabilityWakesPlanner(t *testing.T) {
	t.Parallel()
	t.Run("same base", func(t *testing.T) {
		t.Parallel()
		missingBaseline(t, baselineSetup{})
	})
	t.Run("moved base", func(t *testing.T) {
		t.Parallel()
		missingBaseline(t, baselineSetup{moveBase: true})
	})
}

func missingBaseline(t *testing.T, setup baselineSetup) *baselineFixture {
	t.Helper()
	ctx := t.Context()
	moved := setup.moveBase
	b := newBaselineFixture(t, setup)
	refusal := &baselineRefusal{activationPlacement: b.activationPlacement}
	services := &b.driver.Runs.Services
	// Override only the baseline answer. Rebuilding ProofApplicability loses
	// the coordinator that refreshes the predecessor for concurrent siblings.
	executor, application := services.Executor, services.Application
	scripted, ok := application.(enginehost.ProofApplicability)
	if !ok {
		t.Fatalf("expected production applicability, got %T", application)
	}
	scripted.Model = refusal
	services.Executor, services.Application = refusal, scripted

	task := b.pass(t)
	id := build.RunID(b.change, task, build.StageRed, 0, 0)
	b.finishCapture(t, id)
	if moved {
		b.cfg.ProofStages = &baselineRestart{productionStages: b.productionStages, interruptDelivery: true}
		b.pass(t)
		b.cfg.ProofStages = b.productionStages
		if _, err := b.st.ClaimTurn(ctx, b.change, routingNow()); !errors.Is(err, store.ErrNotClaimable) {
			t.Fatalf("unexpected planner turn before replay: %v", err)
		}
	}
	b.recordedPass(t)
	result, err := b.st.ProofDelivery(ctx, refusal.auth, b.change, refusal.request)
	if err != nil || result.GetState() != v1.ProofRecord_OUTCOME_MISSING || result.GetReason() != baselineGap {
		t.Fatalf("expected persisted verifier refusal, got %v, error %v", result, err)
	}
	rows, inspectErr := b.st.InspectDelivery(ctx, refusal.auth, refusal.auth.Access.Stage.Activation)
	if inspectErr != nil || len(rows) != 1 || rows[0].Disposition != proof.Outstanding ||
		rows[0].ApplicationID != result.Id ||
		rows[0].Revision != 1 {
		t.Fatalf("expected one durable outstanding application, got %v, error %v", rows, inspectErr)
	}
	receiver := result.GetResult().GetApplicability().GetReceiver()
	scope := receiver.GetScope()
	if scope.GetCandidate() != task.Build.Base || scope.GetBase() == "" ||
		(scope.GetBase() != task.Build.Base) != moved {
		t.Fatalf("wrong baseline identity for moved=%v: %v", moved, receiver)
	}

	// Re-enter from the store with a fresh runner. No kick or clock advance.
	replayed := b.recordedPass(t)
	if replayed.Build.Held != build.HeldParked || replayed.Park.Class != store.ParkClassTask {
		t.Fatalf("expected a task-local planner park on replay, got %+v", replayed.Build)
	}
	if b.launches != 1 || len(b.build.starts) != 1 || len(b.build.steps) != 0 || replayed.ProofRed() != nil {
		t.Fatalf("refusal replay launched work or credited proof: launches %d, starts %v, steps %v, build %+v",
			b.launches, b.build.starts, b.build.steps, replayed.Build)
	}
	turn, err := b.st.ClaimTurn(ctx, b.change, routingNow())
	if err != nil {
		t.Fatalf("completed baseline refusal left T1 in %s without planner recovery: %v", replayed.Build.Stage, err)
	}
	triggers, err := b.st.TurnTriggers(ctx, b.change, turn.Seq)
	if err != nil || len(triggers) != 1 || !strings.Contains(triggers[0].Cause, "T1") ||
		!strings.Contains(triggers[0].Cause, baselineGap) || !strings.Contains(triggers[0].Cause, result.Id) {
		t.Fatalf("want one actionable planner handoff, got %+v, error %v", triggers, err)
	}
	services.Executor, services.Application = executor, application
	if moved {
		b.resumeWriter(t, turn.Seq, task)
		return b
	}
	b.takeAction(t, turn.Seq, store.EpicActionInput{
		Kind: store.ActionRetryTask, Task: task.Seq, Reason: "Collect a fresh report after restoring the input",
	})
	b.pass(t)
	if len(b.build.starts) != 2 || b.build.starts[1] == id || len(b.build.steps) != 0 {
		t.Fatalf("retry did not start a fresh red: %+v", b.build.starts)
	}
	b.finishCapture(t, b.build.starts[1])
	retried := b.pass(t)
	if b.launches != 2 || retried.Build.RedRun != b.build.starts[1] || len(b.build.steps) != 1 {
		t.Fatalf("retry did not remeasure and start a writer: %+v", retried.Build)
	}
	return b
}

// The planner decides how to recover. Script the supported send_back action
// and check the new generation still binds the reviewed writer gate.
func (b *baselineFixture) resumeWriter(t *testing.T, turn int64, before store.ChangeTask) {
	t.Helper()
	b.takeAction(t, turn, store.EpicActionInput{Kind: store.ActionSendBack, Task: before.Seq, Reason: baselineGap})
	after := b.pass(t)
	gate := b.build.gate
	if after.Build.Stage != build.StageImplement || after.Generation <= before.Generation ||
		len(b.build.steps) != 1 || gate == nil || gate.Gate != before.Gate || gate.Generation != after.Generation ||
		!evidence.Current(before.Evidence, after.Evidence) || after.ProofRed() != nil {
		t.Fatalf("expected one writer with unchanged evidence and a fresh gate, got %+v, gate %+v", after.Build, gate)
	}
}

func (b *baselineFixture) takeAction(t *testing.T, turn int64, action store.EpicActionInput) {
	t.Helper()
	ctx := t.Context()
	plan := store.PlannerTurnResult{Outcome: action.Reason, Actions: []store.EpicActionInput{action}}
	if err := b.st.CompleteTurn(ctx, b.change, turn, plan, routingNow()); err != nil {
		t.Fatal(err)
	}
	actions, err := b.st.PendingActions(ctx)
	if err != nil || len(actions) != 1 {
		t.Fatalf("pending recovery actions %v, error %v", actions, err)
	}
	if _, err = b.st.CarryOutAction(ctx, actions[0], routingNow()); err != nil {
		t.Fatal(err)
	}
}

// A planner can also revise the supplied proof. Only the proposed item may run red
// while the previously applied version still governs the task.
func TestProductionTaskBaselineCheckingVersion(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	b := newBaselineFixture(t, baselineSetup{moveBase: true})
	before := b.pass(t)
	b.finishCapture(t, b.build.starts[0])
	if err := b.st.KickEpic(
		ctx,
		b.change,
		"revise the proof",
		store.Maker{By: store.MakerOwner},
		routingNow(),
	); err != nil {
		t.Fatal(err)
	}
	turn, err := b.st.ClaimTurn(ctx, b.change, routingNow())
	if err != nil {
		t.Fatal(err)
	}
	item := before.Evidence
	item.Conclusion = "The named test runs and confirms the new behavior"
	b.takeAction(t, turn.Seq, store.EpicActionInput{
		Kind: store.ActionChangeApproach, Task: before.Seq, Reason: baselineGap,
		Deliverable: before.Deliverable, Item: item,
	})
	checking := b.pass(t)
	version, ok := checking.Checking()
	if !ok || checking.Build.Stage != build.StageRed || checking.Version != before.Version || len(b.build.steps) != 0 {
		t.Fatalf("expected pending red before writer: %+v", checking.Build)
	}
	checkBaselineAuthority(t, b, checking, version.Version, item)
	if len(b.build.starts) != 2 {
		t.Fatalf("checking version %d never started its baseline, starts %v", version.Version, b.build.starts)
	}
	id := b.build.starts[1]
	b.finishCapture(t, id)
	after := b.pass(t)
	if after.Version != version.Version || after.Build.RedRun != id || after.Build.Stage != build.StageImplement ||
		!evidence.Current(after.Evidence, item) || len(b.build.steps) != 1 || b.build.gate == nil ||
		b.build.gate.Version != version.Version {
		t.Fatalf("expected revised proof and writer, got version %d build %+v", after.Version, after.Build)
	}
}

func checkBaselineAuthority(
	t *testing.T,
	b *baselineFixture,
	task store.ChangeTask,
	version int64,
	item evidence.Item,
) {
	t.Helper()
	row, err := b.st.Epic(t.Context(), b.change)
	if err != nil {
		t.Fatal(err)
	}
	req := enginehost.TaskProofRequest{
		Task: "T1", Version: version, Item: item, Stage: enginehost.TaskBaseline, Slot: new(uint32),
		Generation: task.Generation, Base: task.Build.Base, Candidate: task.Build.Base,
	}
	if _, _, err = taskLinks(row, req); err != nil {
		t.Fatalf("exact checking version refused: %v", err)
	}
	for _, mutate := range []func(*enginehost.TaskProofRequest){
		func(r *enginehost.TaskProofRequest) { r.Version = task.Version },
		func(r *enginehost.TaskProofRequest) { r.Item = task.Evidence },
		func(r *enginehost.TaskProofRequest) { r.Generation++ },
		func(r *enginehost.TaskProofRequest) { r.Stage = enginehost.TaskCandidate },
		func(r *enginehost.TaskProofRequest) { r.Stage = enginehost.TaskGate },
		func(r *enginehost.TaskProofRequest) { r.Stage = enginehost.TaskWitness },
	} {
		stale := req
		mutate(&stale)
		if _, _, err = taskLinks(row, stale); !errors.Is(err, proof.ErrStale) {
			t.Fatalf("accepted stale or wrong-stage request %+v: %v", stale, err)
		}
	}
}

// File the exact pre-context identity, then interrupt delivery before progress.
// On restart the new request must link to the original receipt in the real store.
type interruptedReceipt struct {
	proof.ApplicationService
	first   proof.ApplicationService
	receipt *proof.Record
	auth    proof.RunAuthority
	linked  string
}

func (r *interruptedReceipt) Apply(
	ctx context.Context,
	auth proof.RunAuthority,
	app proof.Application,
) (*proof.Record, proof.Receipt, error) {
	if r.receipt != nil {
		if app.Reassesses != "" {
			r.linked = app.Reassesses
		}
		return r.ApplicationService.Apply(ctx, auth, app)
	}
	req := proto.CloneOf(app.Request)
	receiver := req.GetRequest().Receiver
	key, err := proof.RunConsumerKey(receiver)
	if err != nil {
		return nil, proof.Receipt{}, err
	}
	ids := []string{
		key,
		req.GetRequest().GetApplicability().ObservationId,
		receiver.ConsumerId + "/expectation",
		receiver.ConsumerId + "/execute",
	}
	req.Id = fmt.Sprintf("apply-%x", sha256.Sum256(fmt.Appendf(nil, "%q", ids)))
	req.Reason = "Judge this member independently for the receiving obligation."
	req.RequestId = req.Id
	app.Request = req
	app.Write.Records = []*proof.Record{req}
	app.Write.WriteID = req.Id
	r.auth = auth
	r.receipt, _, err = r.first.Apply(ctx, auth, app)
	if err != nil {
		return nil, proof.Receipt{}, err
	}
	return nil, proof.Receipt{}, context.Canceled
}

// Replay a previously handed-back receipt. The corrected question must
// advance the same receiver without rewriting its first disposition.
func (r *interruptedReceipt) checkAdvance(
	t *testing.T,
	p *productionStages,
	pass func() store.ChangeTask,
	cfg *build.Config,
) {
	t.Helper()
	ctx := t.Context()
	key := r.auth.Access.Stage
	result := r.receipt.GetResult()
	outstanding := proof.StageProgress{Key: key, Obligation: result.GetApplicability().Receiver.Obligation,
		Disposition: proof.Outstanding, RequestID: r.receipt.RequestId, DecisionID: result.DecisionId,
		ApplicationID: r.receipt.Id, Explanation: r.receipt.Reason}
	var wakes []string
	stop := p.st.ListenEpicsChanged(func(ids []string) { wakes = append(wakes, ids...) })
	for range 2 {
		if err := p.st.RecordProofReceiver(ctx, r.auth, outstanding); err != nil {
			t.Fatal(err)
		}
	}
	stop()
	if len(wakes) != 1 || wakes[0] != result.GetApplicability().GetReceiver().GetScope().GetChange() {
		t.Fatalf("a late baseline receipt and its replay should wake the owning build once, got %v", wakes)
	}
	cfg.ProofStages = &baselineRestart{productionStages: p}
	pass()
	cfg.ProofStages = p
	rows, err := p.st.InspectDelivery(ctx, r.auth, key.Activation)
	if err != nil || len(rows) != 1 || !rows[0].Resolved() || rows[0].Revision != 2 ||
		rows[0].ApplicationID == r.receipt.Id {
		t.Fatalf("recovered revision %v, err %v", rows, err)
	}
}

func TestProofReceiverRestartAfterReceipt(t *testing.T) {
	t.Parallel()
	b := newBaselineFixture(t, baselineSetup{moveBase: true})
	services := &b.driver.Runs.Services
	r := &interruptedReceipt{
		ApplicationService: services.Application,
		first: enginehost.ProofApplicability{
			Store:    b.st,
			Resolver: b.activationPlacement,
			Model:    &baselineRefusal{activationPlacement: b.activationPlacement},
		},
	}
	services.Application = r
	task := b.pass(t)
	id := build.RunID(b.change, task, build.StageRed, 0, 0)
	b.finishCapture(t, id)
	current := b.pass(t)
	if r.receipt == nil || current.Build.RedRun != "" || b.launches != 1 || len(b.build.steps) != 0 {
		t.Fatalf("interrupted %v build %+v", r.receipt, current.Build)
	}
	pass := func() store.ChangeTask { return b.pass(t) }
	r.checkAdvance(t, b.productionStages, pass, &b.cfg)
	current = pass()
	if len(b.build.steps) == 0 {
		current = pass()
	}
	if r.linked != r.receipt.Id || current.Build.RedRun != id || b.launches != 1 || len(b.build.steps) != 1 {
		t.Fatalf("receipt %v link %s launches %d build %+v", r.receipt, r.linked, b.launches, current.Build)
	}
}

// Run the planned command in the daemon's checkout at each revision.
func (b *baselineFixture) commandReceipt(t *testing.T, phase string, exit int) store.NodeCheck {
	t.Helper()
	ctx := t.Context()
	report := build.New(b.cfg).PassTasks(ctx, b.change, []int64{1})
	checks, err := b.st.NodeChecks(ctx, b.change)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range checks {
		if c.Path != store.OrdinaryReceiptPath(1, 0, phase, 0) {
			continue
		}
		nodeChecks, ok := b.cfg.Checks.(*enginehost.NodeChecks)
		if !ok {
			t.Fatalf("expected real node checks, got %T", b.cfg.Checks)
		}
		check, err := nodeChecks.Await(ctx, c.ID)
		if err != nil || check.State != store.NodeEnded || check.Exit != exit || check.NotRun != "" || check.TimedOut ||
			check.Stopped != "" ||
			check.Grant == "" ||
			check.Holder == "" {
			t.Fatalf("%s: %+v, error %v", phase, check, err)
		}
		return check
	}
	t.Fatalf("missing %s capture: %+v checks %+v", phase, report, checks)
	return store.NodeCheck{}
}

func (b *baselineFixture) commandChecks(t *testing.T, admit <-chan struct{}) *enginehost.NodeChecks {
	t.Helper()
	writeRoutingFile(t, filepath.Join(b.getenv("XDG_CONFIG_HOME"), "orrery", "pools.toml"), fmt.Sprintf(`[pools.gate]
host = %q
cap = 1
members = ["fixture"]
wake = ["/bin/true"]
wake_limit = 60
status = ["/bin/true"]
status_limit = 60
admit = ["/bin/true"]
admit_limit = 60
`, noticesWiringHost))

	checks := enginehost.NewNodeChecks(enginehost.NodeChecksConfig{
		Store:        b.st,
		Pools:        receiptPool{admit: admit},
		StateDir:     b.cfg.StateDir,
		GateStateDir: b.getenv("XDG_STATE_HOME"),
		Environ:      []string{"PATH=" + os.Getenv("PATH"), "XDG_CONFIG_HOME=" + b.getenv("XDG_CONFIG_HOME")},
	})
	t.Cleanup(checks.Close)
	b.cfg.Checks = checks
	return checks
}

func TestProductionTaskCommandReceipts(t *testing.T) {
	t.Parallel()
	b := newBaselineFixture(t, baselineSetup{commandOnly: true})
	b.commandChecks(t, nil)
	stages := &commandStages{activationPlacement: b.activationPlacement}
	b.cfg.ProofStages = stages
	b.driver.Runs.Services.Model = stages
	red := b.commandReceipt(t, build.StageRed, 1)
	report := build.New(b.cfg).PassTasks(t.Context(), b.change, []int64{1})
	if b.launches != 1 || len(b.build.steps) != 1 || b.build.gate == nil || b.build.gate.Gate != "check" ||
		b.build.gate.Base != red.Revision {
		t.Fatalf(
			"bound baseline %s did not admit the writer with its proof gate: %+v, task %+v",
			red.ID,
			report,
			b.currentTask(t).Build,
		)
	}
	writer := &b.build.writer
	writeRoutingFile(t, filepath.Join(writer.Workspace, "wiring.go"), "package wiring\n")
	buildWiringGit(t, writer.Workspace, "add", "wiring.go")
	buildWiringGit(t, writer.Workspace, "commit", "-qm", "wire the build")
	head := buildWiringGit(t, writer.Workspace, "rev-parse", "HEAD")
	writer.End = "done"
	writer.Result = fmt.Sprintf(`{"summary":"wired","commit":%q}`, head)
	green := b.commandReceipt(t, build.StageGreen, 0)
	report = build.New(b.cfg).PassTasks(t.Context(), b.change, []int64{1})
	task := b.currentTask(t)
	if task.Status != "done" || len(b.build.starts) != 0 || len(b.build.steps) != 1 || green.Revision != head ||
		b.launches != 3 {
		t.Fatalf("bound candidate %s: %+v task %+v launches %d", green.ID, report, task.Build, b.launches)
	}
	if len(stages.specs) != 3 ||
		stages.specs[0].TaskStage != enginehost.TaskBaseline ||
		stages.specs[0].EvidenceRun != red.ID ||
		stages.specs[1].TaskStage != enginehost.TaskWitness ||
		stages.specs[1].EvidenceRun != green.ID ||
		stages.specs[1].Solution != head ||
		stages.specs[2].TaskStage != enginehost.TaskCandidate ||
		stages.specs[2].EvidenceRun != green.ID ||
		stages.specs[2].Witness == "" ||
		stages.baseline != red.ID {
		t.Fatalf("incorrect capture bindings: %+v", stages.specs)
	}
	claims, err := b.st.SolutionClaims(t.Context(), b.change, task, 0)
	if err != nil || len(claims) != 1 || claims[0].Run != green.ID || claims[0].Requirement != "R1" ||
		claims[0].Structured == nil {
		t.Fatalf("composed claims: %+v err %v", claims, err)
	}
}

// Admit local fixture commands without a fleet or a Warden session.
type receiptPool struct {
	enginehost.PoolCommands
	admit <-chan struct{}
}

func (p receiptPool) Acquire(ctx context.Context, req grants.Request, send func(grants.Event) error) error {
	if p.admit != nil {
		select {
		case <-p.admit:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	grant := grants.Grant{ID: req.Ref, Members: []grants.Member{{Pool: "gate", Name: "fixture"}}}
	if err := send(grants.Event{Grant: &grant}); err != nil {
		return err
	}
	<-ctx.Done()
	return ctx.Err()
}

// Substitute the verifier's assertion identification and command verdict only.
// Resolve the production binding and links, then drive the real stage and ledger.
type commandStages struct {
	*activationPlacement
	specs    []proof.ActivationSpec
	baseline string
}

func (s *commandStages) ResolveTaskProof(
	ctx context.Context,
	req enginehost.TaskProofRequest,
) (*enginehost.TaskProofPlan, error) {
	if req.Stage != enginehost.TaskWitness {
		return s.productionStages.ResolveTaskProof(ctx, req)
	}
	s.baseline = req.Baseline
	link := req.Requirement
	req.Requirement = ""
	plan, err := s.productionStages.ResolveTaskProof(ctx, req)
	if err != nil {
		return nil, err
	}
	if len(plan.Links) != 1 || plan.Links[0] != link || len(plan.Obligations) != 1 {
		return nil, proof.ErrForbidden
	}
	data, err := json.Marshal(req.Item)
	if err != nil {
		return nil, err
	}
	plan.Spec.ClaimBasis = proof.Direct
	plan.Spec.Claim = &proof.ClaimExpectation{
		Receiver: &v1.ProofRecord_Consumer{
			Scope:       &v1.ProofRecord_Scope{Change: req.Change, Candidate: req.Base},
			Task:        req.Task,
			TaskVersion: req.Version,
			TaskTry:     req.Try,
			Slot:        req.Slot,
			Requirement: link,
			Phase:       evidence.PhaseRed,
			Obligation:  plan.Obligations[0],
			Expectation: plan.Obligations[0],
		},
		ItemDigest: fmt.Sprintf(
			"%x",
			sha256.Sum256(data),
		),
		Conclusion: req.Item.Conclusion,
		Assertion:  "wiring.go exists",
	}
	return plan, nil
}

func (s *commandStages) PrepareStage(
	ctx context.Context,
	auth proof.RunAuthority,
	spec proof.ActivationSpec,
	binding proof.StageBinding,
) (proof.StageKey, error) {
	s.specs = append(s.specs, spec)
	return s.productionStages.PrepareStage(ctx, auth, spec, binding)
}

func (s *commandStages) ReviewTaskCommand(
	_ context.Context,
	_ proof.RunAuthority,
	req *proof.Record,
) (*v1.ProofRecord_Verdicts, error) {
	review := activationJudgment(req).GetDecision().GetReview()
	if review == nil {
		return nil, proof.ErrInvalid
	}
	return review, nil
}

// Both independent verifiers must reach judgment before either answer is
// released. Interrupt after settlement to exercise re-entry from the ledger.
func TestProductionParallelBaselines(t *testing.T) {
	t.Parallel()
	checkBaselineReplay(t, 2, false)
}

func TestProductionBaselinePause(t *testing.T) {
	t.Parallel()
	t.Run("parallel", func(t *testing.T) {
		t.Parallel()
		checkBaselineReplay(t, 2, true)
	})
	t.Run("serial", func(t *testing.T) {
		t.Parallel()
		checkBaselineReplay(t, 1, true)
	})
}

func checkBaselineReplay(t *testing.T, count int, pause bool) {
	t.Helper()
	b := newBaselineFixture(t, baselineSetup{commandOnly: true, additionalProof: count > 1})
	admit := make(chan struct{})
	checks := b.commandChecks(t, admit)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	epic, err := b.st.Epic(ctx, b.change)
	if err != nil {
		t.Fatal(err)
	}
	// The first attempt needs a revised primary claim. The sibling stays
	// unchanged, but requires its own receipt and judgment on try two.
	first := store.TaskBuild{Stage: build.StageImplement, Base: epic.StoredBase, Attempt: 1}
	if err = b.st.SetTaskBuild(ctx, b.change, 1, epic.Tasks[0].Build, first); err != nil {
		t.Fatal(err)
	}
	if err = b.st.KickEpic(
		ctx,
		b.change,
		"revise the proof",
		store.Maker{By: store.MakerOwner},
		routingNow(),
	); err != nil {
		t.Fatal(err)
	}
	turn, err := b.st.ClaimTurn(ctx, b.change, routingNow())
	if err != nil {
		t.Fatal(err)
	}
	item := epic.Tasks[0].Evidence
	item.Capture = []string{"/bin/sh", "-c", "test -f example.go"}
	item.Conclusion = "The build has example.go"
	b.takeAction(t, turn.Seq, store.EpicActionInput{
		Kind: store.ActionChangeApproach, Task: 1, Reason: baselineGap,
		Deliverable: epic.Tasks[0].Deliverable, Item: item,
	})
	arrived := make(chan uint32, count)
	release := make(chan struct{})
	b.driver.Runs.Services.Model = proof.RespondFunc(
		func(ctx context.Context, j proof.Judgment) (*proof.Record, error) {
			if j.Request.GetRequest().GetReview() != nil {
				receiver := j.Request.GetRequest().Receiver
				if receiver.TaskTry != 2 || receiver.TaskVersion != 2 || receiver.Slot == nil {
					return nil, proof.ErrStale
				}
				select {
				case arrived <- *receiver.Slot:
				case <-ctx.Done():
					return nil, ctx.Err()
				}
				select {
				case <-release:
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			}
			return b.activationPlacement.Decide(ctx, j)
		},
	)
	task := b.pass(t)
	red, err := b.st.NodeChecks(ctx, b.change)
	if err != nil || len(red) != count {
		t.Fatalf("expected %d captures before either ended, got %d: %v", count, len(red), err)
	}
	close(admit)
	checkBaselineAuthority(t, b, task, 2, item)
	primaryID := task.CaptureCheckID(b.change, 0)
	for slot := range count {
		task.Build.ProofPos = int64(slot)
		id := task.CaptureCheckID(b.change, 0)
		check, checkErr := checks.Await(ctx, id)
		if checkErr != nil || !task.MatchesCapture(b.change, check) || check.Exit != 1 || check.Grant == "" {
			t.Fatalf("slot %d receipt %+v, err %v", slot, check, checkErr)
		}
	}
	settled := make(chan proof.RunAuthority, count)
	if !pause {
		b.cfg.ProofStages = &baselineRestart{
			productionStages:  b.productionStages,
			interruptDelivery: true,
			settled:           settled,
		}
	}
	done := make(chan store.BuildPass, 1)
	go func() { done <- build.New(b.cfg).PassTasks(ctx, b.change, []int64{1}) }()
	guard, stop := waittest.Guard(t)
	defer stop()
	seen := map[uint32]bool{}
	for range count {
		select {
		case slot := <-arrived:
			seen[slot] = true
		case report := <-done:
			t.Fatalf("returned before both judgments: %+v, slots %v", report, seen)
		case <-guard:
			t.Fatalf("judgments did not overlap, slots %v", seen)
		}
	}
	maker := store.Maker{By: store.MakerOwner}
	if pause {
		if err = b.st.PauseEpic(ctx, b.change, maker, routingNow()); err != nil {
			t.Fatal(err)
		}
	}
	close(release)
	var report store.BuildPass
	select {
	case report = <-done:
	case <-guard:
		t.Fatal("pass did not return after releasing baseline judgments")
	}
	for slot := range uint32(count) {
		if !seen[slot] {
			t.Fatalf("missing judgment for slot %d: %v", slot, seen)
		}
	}
	held := b.currentTask(t)
	if len(b.build.steps) != 0 || held.Build.Stage != build.StageRed || held.Version != 1 ||
		b.launches != count || (!pause && len(settled) != count) {
		t.Fatalf(
			"interrupted with slots %v, steps %v, launches %d, report %+v",
			seen,
			b.build.steps,
			b.launches,
			report,
		)
	}
	if pause {
		if report.Moved || report.Problem != "" || len(report.Tasks) != 1 || report.Tasks[0].Problem != "" ||
			report.Tasks[0].Waiting != "pause or park release" {
			t.Errorf("paused judgment should wait for resume: %+v", report)
		}
		if err = b.st.ResumeEpic(ctx, b.change, maker, routingNow()); err != nil {
			t.Fatal(err)
		}
	}
	close(settled)
	for auth := range settled {
		checkParallelAuthority(t, b, auth, task)
	}
	b.cfg.ProofStages = b.productionStages
	resumed := b.pass(t)
	receipts, err := b.st.NodeChecks(ctx, b.change)
	if err != nil || len(receipts) != count || b.launches != count || len(arrived) != 0 ||
		resumed.Build.Stage != build.StageImplement || len(b.build.steps) != 1 ||
		resumed.Version != 2 || resumed.Build.Attempt != 2 || resumed.Versions[0].RedRun != primaryID ||
		b.build.gate == nil || b.build.gate.Version != 2 || !evidence.Current(resumed.Evidence, item) {
		t.Fatalf("replay: checks %d (%v), launches %d, new judgments %d, steps %v, build %+v",
			len(receipts), err, b.launches, len(arrived), b.build.steps, resumed.Build)
	}
}

// Inspect each real settlement before replay, while the cursor still names
// slot zero. A receipt from another position cannot activate this receiver.
func checkParallelAuthority(t *testing.T, b *baselineFixture, auth proof.RunAuthority, task store.ChangeTask) {
	t.Helper()
	ctx := t.Context()
	key := auth.Access.Stage
	var spec proof.ActivationSpec
	if err := json.Unmarshal([]byte(key.Activation.Identity()), &spec); err != nil || spec.Slot == nil {
		t.Fatalf("activation: %+v, %v", spec, err)
	}
	task.Build.ProofPos = int64(*spec.Slot)
	rows, err := b.st.InspectDelivery(ctx, auth, key.Activation)
	if err != nil || len(rows) != 1 || !rows[0].Resolved() || spec.EvidenceRun != task.CaptureCheckID(b.change, 0) ||
		rows[0].Verdicts.GetReceiver().GetSlot() != *spec.Slot {
		t.Fatalf("slot %d: spec %+v, rows %+v, error %v", *spec.Slot, spec, rows, err)
	}
	if *spec.Slot == 0 {
		return
	}
	req := enginehost.TaskProofRequest{
		Change: b.change, Task: "T1", Stage: enginehost.TaskBaseline, Requirement: "R1",
		Base: task.Build.Base, Candidate: task.Build.Base, Version: spec.TaskVersion, Try: spec.Try,
		Generation: task.Generation, Slot: spec.Slot, Item: task.RunItem(build.StageRed),
	}
	plan, err := b.ResolveTaskProof(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	task.Build.ProofPos = 0
	wrong := spec
	wrong.EvidenceRun = task.CaptureCheckID(b.change, 0)
	if _, err = b.st.PrepareStage(ctx, plan.Authority, wrong, plan.Binding); !errors.Is(err, proof.ErrStale) {
		t.Fatalf("accepted primary receipt for sibling: %v", err)
	}
	maker := store.Maker{By: store.MakerOwner}
	if err = b.st.PauseEpic(ctx, b.change, maker, routingNow()); err != nil {
		t.Fatal(err)
	}
	if _, err = b.st.PrepareStage(ctx, plan.Authority, spec, plan.Binding); !errors.Is(err, proof.ErrStale) {
		t.Fatalf("paused change admitted a new drive of the registered sibling: %v", err)
	}
	if _, err = b.st.InspectDelivery(ctx, auth, key.Activation); !errors.Is(err, proof.ErrStale) {
		t.Fatalf("paused change retained live sibling authority: %v", err)
	}
	if err = b.st.ResumeEpic(ctx, b.change, maker, routingNow()); err != nil {
		t.Fatal(err)
	}
	if got, prepErr := b.st.PrepareStage(ctx, plan.Authority, spec, plan.Binding); prepErr != nil || got != key {
		t.Fatalf("resume did not restore the same sibling: %+v, %v", got, prepErr)
	}
}
