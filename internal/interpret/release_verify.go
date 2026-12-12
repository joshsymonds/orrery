package interpret

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/store"
)

// startAfterRelease starts the after-release check act names: the evidence run of the Requirement act's items name, under
// act's id, which captures the Requirement at the released commit act names, in phase green, as a Requirement's capture
// is run (Evidence.RunItem). The run is judged afresh, since a check that runs after a fix must not take an earlier
// run's verdict. The epic's landing is written first, at the time the release's steps ended, as the landing of a release
// is (endEpic), so the landing does not wait on the checks. A run the evidence service refuses for good is recorded as a
// failed check, with the refusal as its reason, so the release stops on it; any other error is returned, and the start is
// tried again on the next pass.
func (r *Runner) startAfterRelease(ctx context.Context, epic store.ChangeRow, act Action, at time.Time) error {
	if r.evidence == nil {
		return missingService("evidence")
	}
	if err := r.store.SetEpicLanding(ctx, epic.ID, at); err != nil && !errors.Is(err, store.ErrLandingSet) {
		return fmt.Errorf("set landing of epic %s: %w", epic.ID, err)
	}
	requirement, revision := act.Items[1], act.Items[2]
	_, err := r.evidence.RunItem(ctx, act.IDs[0], epic.ID, requirement, revision, evidence.PhaseGreen, true)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, enginehost.ErrEvidenceRefused):
		return r.failAfterRelease(ctx, epic, act, at, err)
	}
	return fmt.Errorf("run after-release check of %s for epic %s: %w", requirement, epic.ID, err)
}

// failAfterRelease records the after-release check act names as failed at its attempt, with the reason its evidence run was
// refused. The release stops on it at its next decision, as a check whose run did not hold does.
func (r *Runner) failAfterRelease(
	ctx context.Context,
	epic store.ChangeRow,
	act Action,
	at time.Time,
	cause error,
) error {
	run, err := afterReleaseRun(act, at)
	if err != nil {
		return err
	}
	run.Reason = fmt.Sprintf("the after-release check of %s did not start: %v", run.Step, cause)
	if err = r.store.RecordRelease(ctx, epic.ID, run); err != nil {
		return fmt.Errorf("record after-release check %s of epic %s: %w", run.Step, epic.ID, err)
	}
	return nil
}

// recordAfterRelease records the after-release check act names once its evidence run has ended: the run's verdict is the
// check's, and the record keeps the run's id as the evidence it ran. A run that did not pass is recorded failed with the
// reason afterReleaseReason gives. One whose judge ruled it cannot be told yet keeps that verdict as its end
// (store.ReleaseEndUndetermined), so the release verifies at its next decision rather than stops (verifyRelease).
func (r *Runner) recordAfterRelease(ctx context.Context, epic store.ChangeRow, act Action, at time.Time) error {
	run, err := afterReleaseRun(act, at)
	if err != nil {
		return err
	}
	ran, err := r.store.EvidenceRun(ctx, act.IDs[0])
	if err != nil {
		return fmt.Errorf("read after-release check %s of epic %s: %w", run.Step, epic.ID, err)
	}
	run.Evidence, run.Passed, run.Reason = ran.ID, ran.Passed, afterReleaseReason(ran)
	if undeterminedCheck(ran) {
		run.End = store.ReleaseEndUndetermined
	}
	if err = r.store.RecordRelease(ctx, epic.ID, run); err != nil {
		return fmt.Errorf("record after-release check %s of epic %s: %w", run.Step, epic.ID, err)
	}
	return nil
}

// verifyRelease moves epic to verifying for the after-release check act's run recorded undetermined, with act's output as
// the judge's reason (store.VerifyRelease). A repeat changes nothing, since the epic is then verifying already.
func (r *Runner) verifyRelease(ctx context.Context, epic store.ChangeRow, act Action, at time.Time) error {
	if err := r.store.VerifyRelease(ctx, epic.ID, act.Run.Attempt, act.Output, at); err != nil {
		return fmt.Errorf("verify release of epic %s: %w", epic.ID, err)
	}
	return nil
}

// undeterminedCheck reports whether the after-release check whose evidence run is ran was ruled by its judge as one that
// cannot be told yet: its capture ran, it did not pass, and its verdict is undetermined. It is the case afterReleaseReason
// names as undetermined.
func undeterminedCheck(ran store.EvidenceRun) bool {
	return !ran.Passed && ran.NotCaptured == "" && ran.Verdict == evidence.VerdictUndetermined
}

// afterReleaseRun returns the after-release record act's items name, at act's attempt and at the time at, with its
// verdict left to the caller. The items are the part, the Requirement, the revision it is checked at and its position.
func afterReleaseRun(act Action, at time.Time) (store.ReleaseRun, error) {
	if len(act.Items) != kinds.AfterReleaseItems {
		return store.ReleaseRun{}, releaseRefused(act)
	}
	position, err := strconv.ParseInt(act.Items[3], 10, 64)
	if err != nil {
		return store.ReleaseRun{}, fmt.Errorf("read the position of after-release check %s: %w", act.Items[1], err)
	}
	return store.ReleaseRun{
		Part: store.ReleasePartAfterRelease, Position: position, Attempt: act.Run.Attempt, Step: act.Items[1],
		Head: act.Items[2], At: at,
	}, nil
}

// afterReleaseReason returns why the after-release check whose evidence run is ran did not pass, or "" when it passed.
// A run that was not captured names why its capture did not run. A run whose judge could not tell names that, with the
// judge's reason, so the next decision can change it. Any other run names the judge's findings that the Requirement does
// not hold at the released commit.
func afterReleaseReason(ran store.EvidenceRun) string {
	switch {
	case ran.Passed:
		return ""
	case ran.NotCaptured != "":
		return fmt.Sprintf("the after-release check of %s did not capture its evidence: %s", ran.Item, ran.NotCaptured)
	case ran.Verdict == evidence.VerdictUndetermined:
		return fmt.Sprintf("the after-release check of %s is undetermined: %s", ran.Item, ran.JudgeReason)
	}
	return fmt.Sprintf("the after-release check of %s found it does not hold at %s: %s",
		ran.Item, ran.Revision, ran.JudgeReason)
}
