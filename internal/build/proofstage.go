package build

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/gates"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

func taskReceiver(change string, task store.ChangeTask) enginehost.TaskProofRequest {
	build := task.Build
	if build.ProofPos < 0 || build.ProofPos > math.MaxUint32 {
		return enginehost.TaskProofRequest{}
	}
	slot := uint32(build.ProofPos)
	return enginehost.TaskProofRequest{Change: change, Task: taskLabel(task.Seq), Version: task.Version,
		Try: max(1, build.Attempt), Slot: &slot, Generation: task.Generation, Rerun: build.Rerun, Base: build.Base}
}

func (r *Runner) bindTaskGate(
	ctx context.Context,
	start *enginehost.StepStart,
	task store.ChangeTask,
	gate gates.Gate,
) error {
	req := taskReceiver(start.Epic, task)
	req.Stage, req.Gate, req.Step = enginehost.TaskGate, gate.Name, start.ID
	req.GateDigest = keyOf(gate)
	plan, err := r.proofStages.TaskPlan(ctx, req)
	if err != nil {
		return fmt.Errorf("bind gate %s: %w", gate.Name, err)
	}
	if plan.Unbound {
		start.CommandGate = &gate
		return nil
	}
	start.ProofGate = &req
	start.TaskStages = r.proofStages
	return nil
}

func evidenceReceiver(change string, task store.ChangeTask, id string) enginehost.TaskProofRequest {
	req := taskReceiver(change, task)
	req.Run = id
	req.Item = task.RunItem(task.Build.Stage)
	if task.Build.Stage == StageRed {
		req.Stage, req.Candidate = enginehost.TaskBaseline, req.Base
		if checking, ok := task.Checking(); ok {
			req.Version = checking.Version
		}
	} else {
		req.Stage, req.Candidate = enginehost.TaskCandidate, task.Build.Revision
		if red := task.ProofRed(); red != nil {
			req.Baseline = red.ID
		}
	}
	return req
}

// readTaskProof binds either an engine capture or a collected evidence run to
// the exact task slot. The stage driver owns the isolated pre-fix witness.
func (r *Runner) readTaskProof(ctx context.Context, view *View, id string) error {
	req := evidenceReceiver(view.Epic, view.Task, id)
	plan, err := r.proofStages.TaskPlan(ctx, req)
	if err != nil {
		return fmt.Errorf("resolve task evidence %s: %w", id, err)
	}
	if plan.Unbound {
		return nil
	}
	view.staged = true
	if req.Item.AfterRelease || unitStopped(*view) || view.Task.Build.Held != "" {
		return nil
	}
	ready, err := r.taskProofReady(ctx, view, &req)
	if err != nil || !ready {
		return err
	}
	err = r.assessTaskProof(ctx, view, req, plan)
	if errors.Is(err, proof.ErrOutstanding) && ctx.Err() == nil {
		// The receiver transaction has already handed the gap to its planner.
		view.proofWaiting = true
		return nil
	}
	return err
}

// taskProofReady checks that the active slot has an assessable receipt and
// attaches the matching baseline before asking for candidate assessment.
func (r *Runner) taskProofReady(ctx context.Context, view *View, req *enginehost.TaskProofRequest) (bool, error) {
	if view.ordinaryCheck == nil {
		run := view.Run
		if run == nil || run.Ended.IsZero() {
			return false, nil
		}
		if !currentProofRun(run, *req, view.Task.Build.Stage) {
			return false, fmt.Errorf("task proof run %s: %w", req.Run, proof.ErrStale)
		}
		if store.EnvironmentExited(run.Exit, run.TimedOut) {
			return false, nil
		}
		return req.Stage != enginehost.TaskCandidate ||
			(run.NotCaptured == "" && (run.Verdict == "" || run.Passed)), nil
	}
	if req.Stage != enginehost.TaskCandidate {
		return true, nil
	}
	reds, err := r.ordinaryBaseline(ctx, req.Change, view.Task)
	if err != nil {
		return false, err
	}
	pos := view.Task.Build.ProofPos
	if pos < 0 || pos >= int64(len(reds)) || reds[pos].ID == "" || reds[pos].TimedOut {
		return false, fmt.Errorf("candidate %s missing baseline: %w", req.Run, proof.ErrMissingProgress)
	}
	req.Baseline = reds[pos].ID
	return true, nil
}

func (r *Runner) assessTaskProof(
	ctx context.Context,
	view *View,
	req enginehost.TaskProofRequest,
	plan *enginehost.TaskProofPlan,
) error {
	id := req.Run
	if req.Stage == enginehost.TaskBaseline {
		if _, err := r.proofStages.RequireTaskProof(ctx, req, plan); err != nil {
			if errors.Is(err, enginehost.ErrBaselineRefused) && ctx.Err() == nil {
				view.proofPark = fmt.Sprintf("%s red run %s at %s: %v. "+
					"retry_task takes a fresh measurement. change_approach can revise the proof. "+
					"send_back reopens implementation and retains the earlier observations.", proofLabel(view.Task), id, req.Base, err)
				return nil
			}
			return fmt.Errorf("baseline %s: %w", id, err)
		}
		return nil
	}
	if previous := pendingAssessment(*view); previous != nil {
		ctx = enginehost.WithTaskAssessment(ctx, previous)
	}
	req.IdentifyAfter = pendingIdentification(*view)
	err := r.proofStages.RequireSolution(ctx, req, plan)
	if err == nil {
		return nil
	}
	return solutionError(ctx, view, req, err)
}

func solutionError(ctx context.Context, view *View, req enginehost.TaskProofRequest, err error) error {
	id := req.Run
	if issue, ok := errors.AsType[*enginehost.TaskAssessmentError](err); ok {
		if ctx.Err() != nil || !onlyAssessmentErrors(err) {
			return fmt.Errorf("solution %s: %w", id, err)
		}
		view.assessment = issue
		return nil
	}
	// Identification happens before the witness stage is frozen. A concrete
	// question belongs to the planner. An unavailable service has no answer.
	if step, ok := identificationStep(err); ok && ctx.Err() == nil {
		if identificationReceipt(*view) {
			view.identifyAfter = step
		}
		if view.identifyAfter != "" {
			view.proofPark = fmt.Sprintf("%s at %s: %v. change_approach can clarify the witness. "+
				"retry_task asks for a fresh identification on check %s without another capture or writer.",
				req.Task, req.Candidate, err, req.Run)
			return nil
		}
		view.proofPark = fmt.Sprintf("%s at %s: %v. change_approach can clarify the witness. "+
			"retry_task repeats this capture and asks for a fresh identification. The writer gate is retained.",
			req.Task, req.Candidate, err)
		return nil
	}
	if solutionPending(ctx, err) {
		return fmt.Errorf("solution %s: %w", id, err)
	}
	if errors.Is(err, enginehost.ErrMissingDelta) {
		view.proofPark = fmt.Sprintf("%s at %s: %v. Use change_approach to supply a regression or direct "+
			"measurement. Repeating a preservation control cannot establish the change.", proofLabel(view.Task), req.Candidate, err)
		return nil
	}
	if errors.Is(err, enginehost.ErrTaskEvidenceGap) {
		view.proofPark = fmt.Sprintf("%s run %s at %s: %v. Review the recorded verdict with proof_get. "+
			"retry_task takes a fresh measurement if needed. change_approach can revise the proof.",
			proofLabel(view.Task), id, req.Candidate, err)
		return nil
	}
	view.proofFailure = err.Error()
	return nil
}

func solutionPending(ctx context.Context, err error) bool {
	_, preparing := errors.AsType[*enginehost.WitnessPreparationError](err)
	return preparing || errors.Is(err, proof.ErrOutstanding) || errors.Is(err, proof.ErrMissingProgress) ||
		errors.Is(err, proof.ErrStale) ||
		errors.Is(err, proof.ErrUnavailable) ||
		ctx.Err() != nil
}

func currentProofRun(run *store.EvidenceRun, req enginehost.TaskProofRequest, phase string) bool {
	return run.Epic == req.Change && run.Item == req.Task && run.Revision == req.Candidate &&
		run.Phase == phase && run.ID == req.Run && evidence.Current(run.Spec, req.Item)
}

// Stage delivery can join independent failures. A rejection must never
// turn a concurrent authority, transport or storage failure into a decision.
func onlyAssessmentErrors(err error) bool {
	var joined interface{ Unwrap() []error }
	if errors.As(err, &joined) {
		for _, cause := range joined.Unwrap() {
			if !onlyAssessmentErrors(cause) {
				return false
			}
		}
		return true
	}
	_, ok := errors.AsType[*enginehost.TaskAssessmentError](err)
	return ok
}

func identificationStep(err error) (string, bool) {
	if question, ok := errors.AsType[*enginehost.ClaimIdentificationError](err); ok {
		return question.Step, true
	}
	if failed, ok := errors.AsType[*enginehost.WitnessStepError](err); ok {
		return failed.Step, true
	}
	return "", false
}

func identificationReceipt(view View) bool {
	return view.Task.Build.Stage == StageGreen && view.ordinaryCheck != nil &&
		view.Task.MatchesCapture(view.Epic, *view.ordinaryCheck)
}

func identificationKey(view View) string {
	return noVerdictKey(view, "witness identification", view.ordinaryCheck.ID, view.Task.Build.Base)
}

// A parked identification made no assertion about the candidate. Retain the
// receipt, but let a planner retry ask again after the exact unanswered step.
func pendingIdentification(view View) string {
	if !identificationReceipt(view) || view.Task.Build.NoVerdicts == "" {
		return ""
	}
	step, _ := repeatOf(view.Task.Build.NoVerdicts, identificationKey(view))
	return step
}

func assessmentRun(view View) string {
	if view.ordinaryCheck != nil {
		return view.ordinaryCheck.ID
	}
	if view.Run != nil {
		return view.Run.ID
	}
	return ""
}

// The planner releases this exact review through retry_task. The existing
// no-verdict set survives restart without changing the unit or its run ID.
func pendingAssessment(view View) *enginehost.TaskAssessmentError {
	if view.Task.Build.Stage != StageGreen || view.Task.Build.NoVerdicts == "" {
		return nil
	}
	key := noVerdictKey(view, "task assessment", assessmentRun(view), "rejected")
	for _, entry := range seenOf(view.Task.Build.NoVerdicts) {
		if entry.Key == key {
			return entry.Assessment
		}
	}
	return nil
}

func parkAssessment(view View) Action {
	next := view.Task.Build
	next.Held = HeldParked
	issue := view.assessment
	id := assessmentRun(view)
	next.NoVerdicts = remember(
		next.NoVerdicts,
		seen{Name: issue.Request, Key: noVerdictKey(view, "task assessment", id, "rejected"), Assessment: issue},
	)
	advice := "Inspect the issue and prior attempts before deciding what would change."
	previous := pendingAssessment(view)
	if previous != nil && previous.Request == issue.Request && previous.Stage == issue.Stage {
		advice = fmt.Sprintf(
			"The verifier already received %q for this observation. Identify what would change before asking again.",
			previous.Issue,
		)
	}
	// The planner keeps the head and tail of a long park. Keep the
	// action and observation first, and the current diagnostic last.
	reason := fmt.Sprintf("%s run %s at %s has no credit. retry_task asks the verifier to reassess the same evidence "+
		"without another capture or writer. %s observation %s, review %s. %s The latest review reported %s",
		proofLabel(view.Task), id, next.Revision, issue.Stage, strings.Join(issue.Observations, ", "),
		issue.Request, advice, issue.Issue)
	return Action{Kind: ActPark, Next: next, Reason: reason}
}
