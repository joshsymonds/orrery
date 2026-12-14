package interpret

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/joshsymonds/orrery/internal/build"
	"github.com/joshsymonds/orrery/internal/compose"
	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/store"
)

// passAmendments carries on each open evidence amendment of the epics a pass read, before their flows are decided (see
// passAmendment). An amendment's host work runs off the pass, as its epic's one host drive (startAmendment), and only
// while that work is not stored: an amendment whose work is all stored is settled on the pass by the store. Both are
// repeatable, so a restart that finds an amendment checking or capturing starts nothing twice: a run or check stored
// under its id is that work, and a settle whose work has not ended writes nothing. An amendment of an epic the pass did
// not read waits for a later pass. An amendment whose host work is not stored starts no drive while its epic has one
// under way (driveHost), so it waits for a later pass too. A failure is logged, and a later pass carries the amendment
// on again.
func (r *Runner) passAmendments(ctx context.Context, epics []store.ChangeRow) {
	amendments, err := r.store.OpenAmendments(ctx)
	if err != nil {
		r.logger.ErrorContext(ctx, "list open evidence amendments", "err", err)
		return
	}
	read := make(map[string]store.ChangeRow, len(epics))
	for _, epic := range epics {
		read[epic.ID] = epic
	}
	for _, amended := range amendments {
		if ctx.Err() != nil {
			return
		}
		epic, ok := read[amended.Epic]
		if !ok {
			continue
		}
		if err = r.passAmendment(ctx, epic, amended); err != nil {
			r.logger.ErrorContext(ctx, "drive evidence amendment", "epic", amended.Epic, "amendment", amended.Seq,
				"err", err)
		}
	}
}

// passAmendment carries on amended, an open amendment of epic, on the pass. While its host work is not stored (its run,
// its reproduction check, see amendmentWorkStored), it starts the drive of that work (startAmendment), since starting it
// is host work. Once that work is stored, the pass settles the amendment by the store (settleOnPass), and starts the drive
// only when the judge of its reproduction has to start, which is host work too. So an amendment that would only settle
// starts no drive, and an epic whose amendment is deferred is not left with a drive under way that decides nothing.
func (r *Runner) passAmendment(ctx context.Context, epic store.ChangeRow, amended store.EvidenceAmendment) error {
	stored, err := r.amendmentWorkStored(ctx, amended)
	if err != nil {
		return err
	}
	if !stored {
		return r.startAmendment(ctx, epic, amended)
	}
	judgeToStart, err := r.settleOnPass(ctx, epic, amended)
	if err != nil || !judgeToStart {
		return err
	}
	return r.startAmendment(ctx, epic, amended)
}

// amendmentWorkStored reports whether the host work of amended that its state waits on is stored: its red run while it
// is checking, and its green run and, for a test item, its reproduction check while it is capturing. A run or check
// stored under its id is returned as it is, with no host call (see Evidence.RunAmendment and amendmentRepro), so a drive
// that starts it would only settle the amendment. A run is read whether or not it has ended: an amendment's run is for
// its new item, which the epic's current runs (EpicFlow) leave out until the item is applied.
func (r *Runner) amendmentWorkStored(ctx context.Context, amended store.EvidenceAmendment) (bool, error) {
	run := amended.RedRun
	if amended.State == store.AmendmentCapturing {
		run = amended.GreenRun
	}
	_, err := r.store.EvidenceRun(ctx, run)
	if errors.Is(err, store.ErrNoEvidenceRun) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read evidence run %s: %w", run, err)
	}
	if amended.State != store.AmendmentCapturing || amended.ReproCheck == "" {
		return true, nil
	}
	_, err = r.store.NodeCheck(ctx, amended.ReproCheck)
	if errors.Is(err, store.ErrNoNodeCheck) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read reproduction of amendment %d: %w", amended.Seq, err)
	}
	return true, nil
}

// settleOnPass settles amended on the pass by its stored work, as settleAmendment does in a drive, except that it starts
// no judge: starting one is host work, so it is left to a drive. It reports true when the judge of the amendment's
// reproduction has to start. Otherwise it records the ruling of each judge whose step has ended, and settles the
// amendment again whenever a ruling is recorded.
func (r *Runner) settleOnPass(
	ctx context.Context,
	epic store.ChangeRow,
	amended store.EvidenceAmendment,
) (bool, error) {
	for {
		err := r.settleProvedAmendment(ctx, epic, amended)
		switch {
		case err == nil, errors.Is(err, store.ErrAmendmentDeferred):
			return false, nil
		case !errors.Is(err, store.ErrAmendmentJudging):
			return false, fmt.Errorf("settle amendment %d: %w", amended.Seq, err)
		}
		ruling, step, err := r.amendmentJudgeStep(ctx, epic, amended)
		if err != nil {
			return false, err
		}
		if step == nil {
			return true, nil
		}
		if step.End == "" {
			return false, nil
		}
		if recordErr := r.recordJudgeRuling(ctx, epic, ruling, *step, r.now()); recordErr != nil {
			return false, recordErr
		}
	}
}

// startAmendment starts the drive of amended, which is the epic's one host drive (driveHost) and runs driveAmendment off
// the pass. The drive starts on the epic's flow as the store holds it now, so its end wakes the epic when its work moved
// the epic's revision. An epic with a drive under way starts nothing (see driveHost).
func (r *Runner) startAmendment(ctx context.Context, epic store.ChangeRow, amended store.EvidenceAmendment) error {
	flow, err := r.store.EpicFlow(ctx, epic.ID)
	if err != nil {
		return fmt.Errorf("read epic %s: %w", epic.ID, err)
	}
	_, err = r.driveHost(ctx, flow, amendmentCallName(amended), func(ctx context.Context) error {
		return r.driveAmendment(ctx, epic, amended)
	})
	return err
}

// amendmentCallName names the host call an amendment's drive is, as its epic_host_calls row names it: the state the
// amendment is in, checking for its red run and capturing for its green run and reproduction.
func amendmentCallName(amended store.EvidenceAmendment) string {
	return "amendment " + amended.State
}

// driveAmendment starts the work of amended and settles it. A checking amendment runs the red run of its new item at
// the epic's base. A capturing one runs the green run of its new item at the stored base it names, and for a test item
// its reproduction (see amendmentRepro). Work the evidence runner refuses for good stops the amendment with the refusal
// (see store.Store.StopAmendment). Otherwise the store settles the amendment by its work (settleAmendment), and an
// amendment the store defers while an evidence, integrate or sync run of its epic is under way is settled again on a
// later pass.
func (r *Runner) driveAmendment(ctx context.Context, epic store.ChangeRow, amended store.EvidenceAmendment) error {
	if r.evidence == nil {
		return missingService("evidence")
	}
	id, revision, phase := amended.RedRun, amended.Base, evidence.PhaseRed
	if amended.State == store.AmendmentCapturing {
		id, revision, phase = amended.GreenRun, amended.StoredBase, evidence.PhaseGreen
	}
	_, err := r.evidence.RunAmendment(ctx, id, epic.ID, amended.Requirement, amended.Item, revision, phase)
	if errors.Is(err, enginehost.ErrEvidenceRefused) {
		if stopErr := r.store.StopAmendment(ctx, epic.ID, amended.Seq, err.Error(), r.now()); stopErr != nil {
			return fmt.Errorf("stop amendment %d: %w", amended.Seq, stopErr)
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("run %s of amendment %d: %w", phase, amended.Seq, err)
	}
	if amended.State == store.AmendmentCapturing && amended.ReproCheck != "" {
		if reproErr := r.amendmentRepro(ctx, epic, amended); reproErr != nil {
			return reproErr
		}
	}
	return r.settleAmendment(ctx, epic, amended)
}

// settleAmendment settles amended by its work (store.Store.SettleAmendment). While the store waits for the ruling of
// the judges of its reproduction (store.ErrAmendmentJudging), the judge is carried on (amendmentJudge), and the
// amendment is settled again whenever a ruling is recorded, so a ruling that settles the reproduction applies the
// amendment in the same pass. Each ruling recorded is one of a judge whose step had ended, and the loop ends once a
// judge is started or still runs, so a pass records each ended judge once. A settle the store defers waits for a later
// pass.
func (r *Runner) settleAmendment(ctx context.Context, epic store.ChangeRow, amended store.EvidenceAmendment) error {
	for {
		err := r.settleProvedAmendment(ctx, epic, amended)
		switch {
		case err == nil, errors.Is(err, store.ErrAmendmentDeferred):
			return nil
		case !errors.Is(err, store.ErrAmendmentJudging):
			return fmt.Errorf("settle amendment %d: %w", amended.Seq, err)
		}
		ruled, err := r.amendmentJudge(ctx, epic, amended)
		if err != nil || !ruled {
			return err
		}
	}
}

// amendmentJudge carries on the judge of the reproduction of amended, a capturing amendment whose reproduction ran and
// exited 0 without timing out and whose rulings do not settle it yet. The judge numbered by how many rulings the
// reproduction has decides (amendmentJudgeStep): one with no step starts (judgeReproduction), one whose step runs waits,
// and one whose step has ended has its ruling recorded (recordJudgeRuling). It reports whether it recorded a ruling.
func (r *Runner) amendmentJudge(
	ctx context.Context,
	epic store.ChangeRow,
	amended store.EvidenceAmendment,
) (bool, error) {
	ruling, step, err := r.amendmentJudgeStep(ctx, epic, amended)
	if err != nil {
		return false, err
	}
	if step != nil {
		if step.End == "" {
			return false, nil
		}
		return true, r.recordJudgeRuling(ctx, epic, ruling, *step, r.now())
	}
	judged, err := r.amendmentJudgment(ctx, epic, amended)
	if err != nil {
		return false, err
	}
	return r.judgeReproduction(ctx, epic, judged, ruling, store.AmendmentJudgeID(amended, ruling.Judge), r.now())
}

// amendmentJudgeStep returns the ruling that the judge of amended's reproduction is for, numbered by how many rulings the
// reproduction has, and the step of that judge as the store holds it, labeled with the amendment (amendmentLabel) and
// under its derived id (store.AmendmentJudgeID). The step is nil when the judge has not started.
func (r *Runner) amendmentJudgeStep(
	ctx context.Context, epic store.ChangeRow, amended store.EvidenceAmendment,
) (store.ReproRuling, *store.StepRow, error) {
	rulings, err := r.store.ReproRulings(ctx, epic.ID)
	if err != nil {
		return store.ReproRuling{}, nil, fmt.Errorf("read the rulings of amendment %d: %w", amended.Seq, err)
	}
	ruling := store.ReproRuling{
		Check: amended.ReproCheck, Judge: int64(len(store.CheckRulings(rulings, amended.ReproCheck))),
	}
	id := store.AmendmentJudgeID(amended, ruling.Judge)
	labeled, err := r.store.LabelledSteps(ctx, epic.ID, amendmentLabel(amended))
	if err != nil {
		return store.ReproRuling{}, nil, fmt.Errorf("read the judge steps of amendment %d: %w", amended.Seq, err)
	}
	if i := slices.IndexFunc(labeled, func(row store.StepRow) bool { return row.ID == id }); i >= 0 {
		return ruling, &labeled[i], nil
	}
	return ruling, nil, nil
}

// amendmentJudgment returns what the judge of amended's reproduction rules on: the reproduction the amendment ran at the
// epic's base with the test files of the stored base it names, for the item it asks for; the epic's tasks that claim or
// contribute to its Requirement and that an integrate run that ended passed composed, since the stored base holds
// their change; and the Requirement's red at the epic's base. Its step is labeled with the amendment. A reproduction
// that is not stored is an error.
func (r *Runner) amendmentJudgment(
	ctx context.Context, epic store.ChangeRow, amended store.EvidenceAmendment,
) (reproJudgment, error) {
	flow, err := r.store.EpicFlow(ctx, epic.ID)
	if err != nil {
		return reproJudgment{}, fmt.Errorf("read epic %s: %w", epic.ID, err)
	}
	i := slices.IndexFunc(flow.Checks, func(check store.NodeCheck) bool { return check.ID == amended.ReproCheck })
	if i < 0 {
		return reproJudgment{}, fmt.Errorf("reproduction %s of amendment %d is not stored", amended.ReproCheck,
			amended.Seq)
	}
	tasks := claimingTasks(flow.Epic.Tasks, amended.Requirement, func(task store.ChangeTask) bool {
		return slices.ContainsFunc(flow.Runs, func(run store.NodeRun) bool {
			return run.Kind == kindIntegrate && run.Path == task.Batch && run.Outcome == outcomePassed &&
				composedBy(run, task.Seq)
		})
	})
	return reproJudgment{
		requirement: store.ChangeRequirement{ID: amended.Requirement, Item: amended.Item}, tasks: tasks,
		red: baseRed(flow.Evidence, amended.Requirement, amended.Base), repro: flow.Checks[i], base: amended.Base,
		commit: amended.StoredBase, label: amendmentLabel(amended),
	}, nil
}

// amendmentRepro starts the reproduction of a capturing amendment's test item, once: the epic's base with the item's test
// files taken from the stored base the amendment names, pinned under the repro ref of its check, where the item's capture
// runs as a check under the check id the amendment names, as an integrate run reproduces a test item at its candidate (see
// Runner.repro). A check stored under that id already is that reproduction, so nothing more starts.
func (r *Runner) amendmentRepro(ctx context.Context, epic store.ChangeRow, amended store.EvidenceAmendment) error {
	if r.checks == nil {
		return missingService("checks")
	}
	_, err := r.store.NodeCheck(ctx, amended.ReproCheck)
	if err == nil {
		return nil
	}
	if !errors.Is(err, store.ErrNoNodeCheck) {
		return fmt.Errorf("read reproduction of amendment %d: %w", amended.Seq, err)
	}
	ref := fmt.Sprintf("refs/orrery/%s/repro/%s", build.Slug(epic.ID), amended.ReproCheck)
	host, err := r.hostOf(epic)
	if err != nil {
		return fmt.Errorf("make reproduction of amendment %d: %w", amended.Seq, err)
	}
	overlay, err := compose.Overlay(
		ctx, host, epic.Repository, amended.Base, amended.StoredBase, amended.Item.Tests, ref,
	)
	if err != nil {
		return fmt.Errorf("make reproduction of amendment %d: %w", amended.Seq, err)
	}
	check := store.NodeCheck{
		ID: amended.ReproCheck, Epic: epic.ID, Path: amendmentLabel(amended), Revision: overlay,
		Argv: amended.Item.Capture, Limit: amended.Item.Limit,
	}
	if _, err = r.checks.Run(ctx, check); err != nil {
		return fmt.Errorf("run reproduction of amendment %d: %w", amended.Seq, err)
	}
	return nil
}

// settleProvedAmendment keeps the store's existing amendment authorization
// and transitions. Only the already authorized amendment row supplies an item.
func (r *Runner) settleProvedAmendment(
	ctx context.Context,
	epic store.ChangeRow,
	amended store.EvidenceAmendment,
) error {
	req := enginehost.TaskProofRequest{
		Change:      epic.ID,
		Requirement: amended.Requirement,
		Amendment:   amended.Seq,
		Amender:     amended.Amender,
		Base:        amended.Base,
		Candidate:   amended.Base,
		Stage:       enginehost.TaskBaseline,
		Run:         amended.RedRun,
		Item:        amended.Item,
		Rerun:       amended.RedAttempt,
	}
	phase := evidence.PhaseRed
	if amended.State == store.AmendmentCapturing {
		req.Stage, req.Candidate, req.Run, req.Baseline, req.Rerun = enginehost.TaskCandidate, amended.StoredBase, amended.GreenRun, amended.RedRun, amended.GreenAttempt
		phase = evidence.PhaseGreen
	}
	plan, err := r.proofStages.TaskPlan(ctx, req)
	if err != nil {
		return fmt.Errorf("resolve amendment A%d: %w", amended.Seq, err)
	}
	if !plan.Unbound {
		if proofErr := r.checkAmendmentProof(ctx, req, plan, phase); proofErr != nil {
			return proofErr
		}
	}
	if settleErr := r.store.SettleAmendment(ctx, epic.ID, amended.Seq, r.now()); settleErr != nil {
		return fmt.Errorf("settle amendment: %w", settleErr)
	}
	return nil
}

func (r *Runner) checkAmendmentProof(
	ctx context.Context,
	req enginehost.TaskProofRequest,
	plan *enginehost.TaskProofPlan,
	phase string,
) error {
	var err error

	if req.Amender == store.AmenderPlanner && plan.Spec.Authorized.Plan != 0 {
		return fmt.Errorf("amendment A%d needs an authorized Plan revision", req.Amendment)
	}
	run, readErr := r.store.EvidenceRun(ctx, req.Run)
	if readErr != nil {
		return fmt.Errorf("read amendment A%d: %w", req.Amendment, readErr)
	}
	if run.Ended.IsZero() {
		return store.ErrAmendmentDeferred
	}
	if run.Epic != req.Change || run.Item != req.Requirement || run.Revision != req.Candidate || run.Phase != phase ||
		!evidence.Current(run.Spec, req.Item) {
		return fmt.Errorf("stale amendment A%d run %s", req.Amendment, req.Run)
	}
	if phase == evidence.PhaseRed {
		_, err = r.proofStages.RequireTaskProof(ctx, req, plan)
	} else {
		err = r.proofStages.RequireSolution(ctx, req, plan)
	}
	if err != nil {
		return fmt.Errorf("amendment A%d: %w", req.Amendment, err)
	}
	return nil
}
