package interpret

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/build"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

// release carries out one work action of a release run: the prepare of its candidate, the begin of the release of a
// clean epic, a stop, the epic's ending, the start of the release integrator's round, of a release step, of a release
// reviewer or of the judge, the record of a candidate, of the release integrator's round, of a release step, of a
// release reviewer or of the judge, or the replan that sends the release back to planning and the resume once that
// plan has ended, the start of an after-release check (startAfterRelease), and the move of the epic to verifying for an
// after-release check its judge ruled cannot be told yet (verifyRelease).
func (r *Runner) release(ctx context.Context, epic store.ChangeRow, act Action, at time.Time) error {
	switch act.Work {
	case kinds.ActPrepare:
		if ready, err := r.selectShipment(ctx, epic, act, at); err != nil || !ready {
			return err
		}
		return r.prepareRelease(ctx, epic, act)
	case kinds.ActBegin:
		return r.beginRelease(ctx, epic, at)
	case kinds.ActStop:
		return r.stopRelease(ctx, epic, act, at)
	case kinds.ActEnding:
		return r.endEpic(ctx, epic, act, at)
	case kinds.ActIntegrator:
		return r.startIntegrator(ctx, epic, act, at)
	case kinds.ActStep:
		return r.startReleaseWork(ctx, epic, act, at)
	case kinds.ActJudge:
		return r.startJudge(ctx, epic, act, at)
	case kinds.ActRecord:
		return r.recordRelease(ctx, epic, act, at)
	case kinds.ActReplan:
		return r.replanRelease(ctx, epic, act, at)
	case kinds.ActResume:
		return r.resumeReplanned(ctx, epic, act, at)
	case kinds.ActAfterRelease:
		return r.startAfterRelease(ctx, epic, act, at)
	case kinds.ActVerifying:
		return r.verifyRelease(ctx, epic, act, at)
	default:
		return releaseRefused(act)
	}
}

// recordRelease records the run act names: the candidate, the judge, the release integrator's round, a release
// reviewer's review, an after-release check (recordAfterRelease), or else a release step, which its label names.
func (r *Runner) recordRelease(ctx context.Context, epic store.ChangeRow, act Action, at time.Time) error {
	if len(act.Items) == 0 {
		return releaseRefused(act)
	}
	switch act.Items[0] {
	case store.ReleasePartCandidate:
		return r.recordCandidate(ctx, epic, act, at)
	case store.ReleasePartJudge:
		return r.recordJudge(ctx, epic, act, at)
	case store.ReleasePartIntegrator:
		err := r.recordIntegrator(ctx, epic, act, at)
		if errors.Is(err, errMergeChecking) {
			return nil
		}
		return err
	case store.ReleasePartReview:
		return r.recordReleaseReview(ctx, epic, act, at)
	case store.ReleasePartAfterRelease:
		return r.recordAfterRelease(ctx, epic, act, at)
	default:
		return r.recordReleaseStep(ctx, epic, act, at)
	}
}

// releaseReviewItems is the number of items a start or record of a release review carries: its part, its candidate, its
// reviewer and its position.
const releaseReviewItems = 4

// startReleaseWork starts the work act names as a release step: a release reviewer's review when act's first item names
// one, and the release step otherwise.
func (r *Runner) startReleaseWork(ctx context.Context, epic store.ChangeRow, act Action, at time.Time) error {
	if len(act.Items) > 0 && act.Items[0] == store.ReleasePartReview {
		return r.startReleaseReview(ctx, epic, act, at)
	}
	if ready, err := r.selectShipment(ctx, epic, act, at); err != nil || !ready {
		return err
	}
	return r.startReleaseStep(ctx, epic, act, at)
}

// releaseReviewOf returns the review run act names: its part, position, attempt, candidate and reviewer, and the time at
// which it is recorded. Its outcome is left to the caller.
func releaseReviewOf(act Action, at time.Time) (store.ReleaseRun, error) {
	if len(act.Items) != releaseReviewItems {
		return store.ReleaseRun{}, releaseRefused(act)
	}
	position, err := strconv.ParseInt(act.Items[3], 10, 64)
	if err != nil {
		return store.ReleaseRun{}, fmt.Errorf("read the position of release review %s: %w", act.Items[2], err)
	}
	return store.ReleaseRun{
		Part: store.ReleasePartReview, Position: position, Attempt: act.Run.Attempt, Head: act.Items[1],
		Step: act.Items[2], At: at,
	}, nil
}

// startReleaseReview starts the release reviewer act names, read-only at the candidate act names, over the epic's own
// change: from where the candidate meets origin's main (releaseReviewBase) to the candidate. A reviewer whose earlier
// verdict the release integrator's round of a candidate prepared again did not carry, as a rereview release run at its
// attempt and position records (rereviewOf), reads after that prompt its earlier verdict, why it was not carried and
// the change from the candidate it last read to this one (rereviewText). Any other reviewer reads the plain prompt. A
// reviewer or start refused for good records the review failed at once, and the release stops at it on its next
// decision.
func (r *Runner) startReleaseReview(ctx context.Context, epic store.ChangeRow, act Action, at time.Time) error {
	run, err := releaseReviewOf(act, at)
	if err != nil {
		return err
	}
	id := act.IDs[0]
	host, err := r.hostOf(epic)
	if err != nil {
		return err
	}
	flow, err := r.store.EpicFlow(ctx, epic.ID)
	if err != nil {
		return fmt.Errorf("read epic %s: %w", epic.ID, err)
	}
	base, err := releaseReviewBase(ctx, host, epic, run.Head)
	if err != nil {
		return fmt.Errorf("start release reviewer %s of epic %s: %w", run.Step, epic.ID, err)
	}
	var checks, baseline []store.NodeCheck
	if setsGateOutput(epic, run.Step) {
		checks, err = r.releaseReviewChecks(ctx, flow, act.Run, run.Head)
		if err != nil {
			return r.failReleaseReview(ctx, epic, run, err)
		}
		baseline = ReviewBaseChecks(flow)
	}
	start, err := r.reviewers.Start(ctx, epic, run.Step, base, run.Head, checks, baseline)
	if err != nil {
		if !refusedForGood(err) {
			return fmt.Errorf("start release reviewer %s of epic %s: %w", run.Step, epic.ID, err)
		}
		return r.failReleaseReview(ctx, epic, run, err)
	}
	if rereview, again := rereviewOf(flow.Releases, run); again {
		start.Prompt += "\n\n" + rereviewText(rereview)
	}
	// The step's task is the release run's path. The rows of a release read a step under that path, which is how they
	// read a review's steps, since the review's label is none the release reads by name.
	start.ID, start.Epic, start.Task = id, epic.ID, act.Path
	start.Purpose = fmt.Sprintf("Review %s's release candidate.", build.Slug(epic.ID))
	if _, err = r.steps.Start(ctx, start); err != nil {
		if !refusedForGood(err) {
			return fmt.Errorf("start step %s: %w", id, err)
		}
		return r.failReleaseReview(ctx, epic, run, err)
	}
	return nil
}

// A release specialist sees the same measurements as the integrated judge.
// A merge has its own gate receipts even when its tip was already reviewed.
func (r *Runner) releaseReviewChecks(
	ctx context.Context, flow store.EpicFlow, run store.NodeRun, head string,
) ([]store.NodeCheck, error) {
	if head == flow.Epic.StoredBase {
		checks, err := kinds.OrdinaryGateChecks(flow)
		if err != nil {
			return nil, fmt.Errorf("release integration: %w", err)
		}
		return checks, nil
	}
	selection, err := flow.ReleaseSelection(run.Path, run.Attempt, run.Round, run.Mark)
	if err != nil || selection.Head != head {
		return nil, proof.ErrStale
	}
	spec, err := r.mergeAgreement(ctx, flow.Epic)
	if err != nil {
		return nil, err
	}
	spec.Node, spec.Attempt, spec.Round, spec.Generation = run.Path, run.Attempt, run.Round, run.Mark
	spec.Candidate, spec.InputDigest = head, selection.Digest
	return MergeGateEvidence(ctx, r.hosts, flow, run, spec)
}

// releaseReviewBase returns the commit the release reviewers' change starts from: the merge base of candidate and the
// commit of origin's main the release last fetched into its origin ref. Once the release integrator has merged origin's
// main into the epic's branch, that is origin's commit the merge took in, so the change from it to the candidate is the
// epic's own delta as it lands on main, without the changes origin's main made since the epic's base. A candidate that is
// the epic's branch tip, which already held origin's main, starts from that commit of origin's the same way.
func releaseReviewBase(
	ctx context.Context,
	host hostexec.Host,
	epic store.ChangeRow,
	candidate string,
) (string, error) {
	out, err := gitOutput(ctx, host, epic.Repository, "merge-base", candidate, releaseRef(epic, "origin"))
	if err != nil {
		return "", fmt.Errorf("merge base of candidate %s and origin's main: %w", candidate, err)
	}
	return strings.TrimSpace(out), nil
}

// failReleaseReview records run, a release review that never started, as failed with the reason it did not start.
func (r *Runner) failReleaseReview(ctx context.Context, epic store.ChangeRow, run store.ReleaseRun, cause error) error {
	run.Reason = "the reviewer did not start: " + cause.Error()
	if err := r.store.RecordRelease(ctx, epic.ID, run); err != nil {
		return fmt.Errorf("record release reviewer %s of epic %s: %w", run.Step, epic.ID, err)
	}
	return nil
}

// recordReleaseReview keeps the actual step end so recovery can distinguish a refusal from an interruption.
func (r *Runner) recordReleaseReview(ctx context.Context, epic store.ChangeRow, act Action, at time.Time) error {
	run, err := releaseReviewOf(act, at)
	if err != nil {
		return err
	}
	row, err := r.storedStep(ctx, epic.ID, act.IDs[0])
	if err != nil {
		return err
	}
	run.End = row.End
	run.Passed, run.Reason = releaseReviewVerdict(row)
	if err = r.store.RecordRelease(ctx, epic.ID, run); err != nil {
		return fmt.Errorf("record release reviewer %s of epic %s: %w", run.Step, epic.ID, err)
	}
	return nil
}

// Only a completed gate approves publication. Findings can trigger replanning.
// Other ends leave the review unresolved and give the planner the original reason.
func releaseReviewVerdict(row store.StepRow) (bool, string) {
	if row.End == releaseDone {
		return true, ""
	}
	if claims := kinds.ReleaseRefusalClaims(row); len(claims) > 0 {
		return false, "the release reviewer refused the candidate: " + strings.Join(claims, "; ")
	}
	return false, releaseEndReason("review", row)
}

// beginRelease moves the clean epic to releasing, so its release runs at once.
func (r *Runner) beginRelease(ctx context.Context, epic store.ChangeRow, at time.Time) error {
	if err := r.store.StartRelease(ctx, epic.ID, at); err != nil {
		return fmt.Errorf("begin release of epic %s: %w", epic.ID, err)
	}
	return nil
}

// stopRelease stops the release at the run of act, with the action's output as its reason. The run's release
// integrator worktree, when it has one, is removed first, so a stop never leaves it behind.
func (r *Runner) stopRelease(ctx context.Context, epic store.ChangeRow, act Action, at time.Time) error {
	if err := r.removeIntegrator(ctx, epic, act.Run); err != nil {
		return err
	}
	if err := r.store.StopRelease(ctx, epic.ID, act.Path, act.Run.Attempt, act.Output, at); err != nil {
		return fmt.Errorf("stop release of epic %s: %w", epic.ID, err)
	}
	return nil
}

// With no publication the release proof is due before the first landing.
func (r *Runner) approveDone(ctx context.Context, epic store.ChangeRow, act Action, at time.Time) (bool, error) {
	if epic.ProofPin == nil && epic.ProofStages == nil {
		err := r.checkUnpinnedWork(ctx, epic)
		return err == nil, err
	}
	return r.releaseBarrier(ctx, epic, act, 0, "", authorizeShipment, at)
}

// endEpic ends epic through the Ending, to the phase act names, with the body act's output gives as its tell. An epic
// with no Ending configured is an error. An ending to released or done first lands the epic at at. The landing is
// stored once, so an earlier release's landing stays. It is written before the phase, so when a pass stops between the
// two writes, the next pass decides the same ending again and lands the epic then.
func (r *Runner) endEpic(ctx context.Context, epic store.ChangeRow, act Action, at time.Time) error {
	if r.ending == nil {
		return errors.New("no Ending configured")
	}
	if act.Outcome == phaseDone {
		if ok, err := r.approveDone(ctx, epic, act, at); err != nil || !ok {
			return err
		}
	}
	if act.Outcome == phaseReleased || act.Outcome == phaseDone {
		if err := r.store.SetEpicLanding(ctx, epic.ID, at); err != nil && !errors.Is(err, store.ErrLandingSet) {
			return fmt.Errorf("set landing of epic %s: %w", epic.ID, err)
		}
	}
	if act.Outcome == phaseReleased {
		if ok, err := r.releaseBarrier(ctx, epic, act, 0, "", authorizeShipment, at); err != nil || !ok {
			return err
		}
	}
	if err := r.ending.EndEpic(ctx, epic.ID, act.Outcome, act.Output, nil, at); err != nil {
		return fmt.Errorf("end epic %s: %w", epic.ID, err)
	}
	return nil
}

// recordCandidate stores the candidate of the run's attempt as passed, after the one it replaces when it was prepared
// again. Its Start is the tip the candidate was made from and its Head the candidate, which is the merge the release
// integrator committed when the action names that revision. Its Commits name the candidate when the prepare recorded
// origin's commit, since then the candidate is the commit the release integrator made: the merge of a tip behind the
// target, or the renumber of a tip with a migration collision. The run's release integrator worktree,
// when it has one, is removed first: the merge it holds is pinned. An epic that takes the project file's steps reads
// them at the candidate first, so the release runs the steps its candidate holds (takeProjectSteps). A candidate whose
// file refuses is not recorded, and stops the release.
func (r *Runner) recordCandidate(ctx context.Context, epic store.ChangeRow, act Action, at time.Time) error {
	if len(epic.ReleaseSteps) == 0 {
		return r.recordIntegratedCandidate(ctx, epic, act, at)
	}
	result, err := kinds.ParseReleaseResult(act.Run.Result)
	if err != nil {
		return fmt.Errorf("read result of node %s: %w", act.Path, err)
	}
	if removeErr := r.removeIntegrator(ctx, epic, act.Run); removeErr != nil {
		return removeErr
	}
	epic, current, err := r.takeProjectSteps(ctx, epic, act, act.Run.Revision, at, false)
	if err != nil || !current {
		return err
	}
	run := store.ReleaseRun{
		Part: store.ReleasePartCandidate, Attempt: act.Run.Attempt, Start: result.Tip, Head: act.Run.Revision,
		Passed: true, At: at,
	}
	if result.Origin != "" {
		run.Commits = []string{act.Run.Revision}
	}
	policy, err := r.store.ReleasePolicy(ctx, epic.ID)
	if err != nil {
		return fmt.Errorf("candidate policy: %w", err)
	}
	if policy != nil {
		target := result.Target
		if target == "" {
			target = result.Origin
			// The integrator action overlays its commit on the in-memory run.
			// Persist it before recording the selection so recovery and queued
			// launches see the same node revision as the proof receiver.
			if err = r.store.PrepareNode(ctx, epic.ID, act.Path, run.Attempt, run.Head, act.Run.Refs); err != nil {
				return fmt.Errorf("prepare release integration: %w", err)
			}
		}
		run.Evidence = target + " " + result.Branch
	}
	if err = r.store.RecordCandidate(ctx, epic.ID, run); err != nil {
		return fmt.Errorf("record candidate of epic %s: %w", epic.ID, err)
	}
	return nil
}

func checkReleaseTip(ctx context.Context, host hostexec.Host, epic store.ChangeRow, expected string) error {
	tip, found, err := build.BranchTip(ctx, host, epic.Repository, epic.ID)
	if err != nil {
		return fmt.Errorf("release tip: %w", err)
	}
	if !found || tip != expected {
		return fmt.Errorf("release branch tip %q does not match %s: %w", tip, expected, proof.ErrStale)
	}
	return nil
}

// There is no publication merge. Bind the integrated head to the observed
// target so the reviewer and the final ownership check use the same inputs.
func (r *Runner) recordIntegratedCandidate(ctx context.Context, epic store.ChangeRow, act Action, at time.Time) error {
	host, err := r.hostOf(epic)
	if err != nil {
		return err
	}
	if err = checkReleaseTip(ctx, host, epic, epic.StoredBase); err != nil {
		act.Output = err.Error()
		return r.stopRelease(ctx, epic, act, at)
	}
	branch, origin, err := r.fetchOrigin(ctx, host, epic, releaseRef(epic, "origin"))
	if err != nil {
		act.Output = "read release target: " + err.Error()
		return r.stopRelease(ctx, epic, act, at)
	}
	if err = r.store.PrepareNode(ctx, epic.ID, act.Path, act.Run.Attempt, epic.StoredBase, ""); err != nil {
		return fmt.Errorf("prepare integrated candidate: %w", err)
	}
	run := store.ReleaseRun{
		Attempt: act.Run.Attempt, Start: epic.StoredBase, Head: epic.StoredBase,
		Part: store.ReleasePartCandidate, Evidence: origin + " " + branch, Passed: true, At: at,
	}
	if err = r.store.RecordCandidate(ctx, epic.ID, run); err != nil {
		return fmt.Errorf("record integrated candidate: %w", err)
	}
	return nil
}

// verifyCandidate checks that origin's current main is in candidate head, the candidate that the release run act names
// reuses from an earlier attempt, before the run's first step starts from it. It returns true when origin's main is in
// it. When it is not, the candidate is marked stale at act's attempt, so the run prepares a new candidate, and it returns
// false. A check that cannot be made, once a transient transport failure of git has been retried (remoteOutput), stops
// the release with its error, and returns false.
func (r *Runner) verifyCandidate(
	ctx context.Context, epic store.ChangeRow, act Action, head string, at time.Time,
) (bool, error) {
	host, err := r.hostOf(epic)
	if err != nil {
		return false, fmt.Errorf("check candidate %s of epic %s: %w", head, epic.ID, err)
	}
	contained, err := r.candidateContainsOrigin(ctx, host, epic, head)
	if err != nil {
		reason := fmt.Sprintf("candidate %s could not be checked against origin's main: %v", head, err)
		if stopErr := r.store.StopRelease(ctx, epic.ID, act.Path, act.Run.Attempt, reason, at); stopErr != nil {
			return false, fmt.Errorf("stop release of epic %s: %w", epic.ID, stopErr)
		}
		return false, nil
	}
	if contained {
		return true, nil
	}
	reason := fmt.Sprintf("origin's main is not in candidate %s, so the candidate is prepared again", head)
	if err = r.staleShipment(ctx, epic, act, head, reason, at); err != nil {
		return false, fmt.Errorf("mark candidate %s of epic %s stale: %w", head, epic.ID, err)
	}
	return false, nil
}

// releaseRefused is the error of release work the executor does not carry out.
func releaseRefused(act Action) error {
	return fmt.Errorf("release work %s is not one the executor carries out", act.Work)
}
