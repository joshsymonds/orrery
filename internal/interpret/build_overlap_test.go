package interpret

import (
	"context"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/joshsymonds/orrery/internal/build"
	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleetctl"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/waittest"
)

// A synchronous assessment stays under its original host call until shutdown.
type heldAssessment struct {
	proof.UnavailableStages
	entered chan fleetctl.Owner
	calls   atomic.Int32
}

func (h *heldAssessment) ResolveTaskProof(
	ctx context.Context, req enginehost.TaskProofRequest,
) (*enginehost.TaskProofPlan, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return &enginehost.TaskProofPlan{Spec: proof.ActivationSpec{Actor: "driver", Authority: "pin"},
		Binding: proof.StageBinding{Stage: req.Stage}, Obligations: []string{"claim"}}, nil
}

func (h *heldAssessment) PrepareStage(
	ctx context.Context, _ proof.RunAuthority, _ proof.ActivationSpec, _ proof.StageBinding,
) (proof.StageKey, error) {
	if h.calls.Add(1) == 1 {
		owner, _ := fleetctl.OwnerOf(ctx)
		h.entered <- owner
	}
	<-ctx.Done()
	return proof.StageKey{}, ctx.Err()
}

type captureNotice struct {
	*driveChecks
	started chan store.NodeCheck
}

func (c captureNotice) Run(ctx context.Context, check store.NodeCheck) (store.NodeCheck, error) {
	row, err := c.driveChecks.Run(ctx, check)
	select {
	case c.started <- row:
	case <-ctx.Done():
	}
	return row, err
}

func TestPlannerDuringBuildAssessment(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	repo, base := nodeRepo(t)
	s, _ := openNodeStore(t)
	createBuildEpic(t, s, runEpic, "", repo, base)
	rig := newDriveRig(t, s, nil, nil)
	r := rig.runner
	defer r.stopDrives()
	held := &heldAssessment{entered: make(chan fleetctl.Owner, 1)}
	captures := captureNotice{rig.checks, make(chan store.NodeCheck, 3)}
	r.builder = build.New(build.Config{Store: s, Checks: captures, Now: runClock, ProofStages: held})
	rig.pass(ctx, runEpic)
	checks := rig.checks.checksOf(runEpic)
	if len(checks) != 2 {
		t.Fatalf("want one capture per task, got %+v", checks)
	}
	<-captures.started
	<-captures.started
	if err := s.EndNodeCheck(ctx, checks[0].ID, store.NodeCheckEnd{Exit: 1}, runClock()); err != nil {
		t.Fatal(err)
	}
	r.takeWoken()
	defer s.ListenEpicsChanged(r.Wake)()
	r.Pass(ctx)
	owner := <-held.entered
	call, open, err := s.OpenHostCall(ctx, runEpic)
	if err != nil || !open || owner.Epic != runEpic || owner.Seq != call.Seq || call.Call != "run build" {
		t.Fatalf("assessment owner %+v, call %+v, open %v, err %v", owner, call, open, err)
	}
	// T2's park is committed after the drive's starting pass has ended.
	parkTaskOf(t, s, 2, "inspect the receipt")
	woken := r.takeWoken()
	if !slices.Contains(woken, runEpic) {
		t.Fatal("park wake held behind T1 assessment")
	}
	r.planner = &claimingPlanner{fakePlanner: &fakePlanner{}, t: t, store: s, claims: true}
	r.passEpics(ctx, r.openWoken(ctx, woken))
	turns, err := s.RunningTurns(ctx)
	if err != nil || len(turns) != 1 || turns[0].Epic != runEpic {
		t.Fatalf("planner did not claim T2 while T1 was blocked: %+v %v", turns, err)
	}
	if err := s.CompleteTurn(ctx, runEpic, turns[0].Seq,
		store.PlannerTurnResult{Outcome: "work", Outline: "Independent work",
			Tasks: []store.EpicTaskInput{runTask("third", "third.go")}}, runClock()); err != nil {
		t.Fatal(err)
	}
	r.Pass(ctx)
	guard, stop := waittest.Guard(t)
	defer stop()
	select {
	case task := <-captures.started:
		if task.Path != store.OrdinaryReceiptPath(3, 0, build.StageRed, 0) {
			t.Fatalf("expected only the new task, got %+v", task)
		}
	case <-guard:
		t.Fatal("newly planned T3 did not start while T1 was in flight")
	}
	r.Pass(ctx)
	calls, err := s.OpenHostCalls(ctx)
	if err != nil || len(calls) != 1 || calls[0].Seq != owner.Seq || held.calls.Load() != 1 ||
		len(rig.checks.checksOf(runEpic)) != 3 {
		t.Fatalf("duplicate work: %+v %v, assessment calls %d", calls, err, held.calls.Load())
	}
	r.stopDrives()
	r.WaitDrives()
	call, found, err := s.HostCall(ctx, runEpic, owner.Seq)
	if err != nil || !found || call.Outcome != store.HostCallFailed || call.Detail != orphanedCallDetail {
		t.Fatalf("stopped call %+v %v", call, err)
	}
}
