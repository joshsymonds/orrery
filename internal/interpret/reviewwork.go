package interpret

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/roles"
	"github.com/joshsymonds/orrery/internal/runcost"
	"github.com/joshsymonds/orrery/internal/store"
)

// reviewVerifierRole is the role the verifier and closure verifier steps run under, and the parts of the units a review
// or closure run starts, as the kinds name them: "reviewer <n>" for a reviewer's step, "verify <n> <k>" for a verifier's
// and "close <id>" for a closure verifier's.
const (
	reviewVerifierRole = "verifier"
	reviewerPart       = "reviewer "
	verifyPart         = "verify "
	closePart          = "close "
)

// Only a successful read can establish that a required input is missing.
var errMissingReviewInput = errors.New("missing review input")

// A full review needs the deciding checks before it can freeze, including when a gap
// round supplies the first integration. Ending without a freeze leaves the whole
// review due. The planner must see why it could not run alongside any task gaps.
func (r *Runner) prepareReview(ctx context.Context, epic store.ChangeRow, act Action, at time.Time) error {
	revisionOf := reviewRevisionOf
	freeze, end := r.store.FreezeReview, r.store.EndReview
	if act.NodeKind == gapReviewNodeKind {
		revisionOf = storedBaseOf
		freeze, end = r.store.FreezeGapReview, r.store.EndGapReview
	}
	revision, err := revisionOf(epic)
	if err != nil {
		return r.parkReview(ctx, epic.ID, act, "prepare", err)
	}
	if err = r.recordSlowdowns(ctx, epic, revision); err != nil {
		if canceled := ctx.Err(); canceled != nil {
			return fmt.Errorf("prepare review %s: %w", act.Path, canceled)
		}
		if !errors.Is(err, errMissingReviewInput) {
			return r.parkReview(ctx, epic.ID, act, "prepare at "+revision, err)
		}
		reason := fmt.Sprintf("review could not start at %s: %v", revision, err)
		if err = end(ctx, epic.ID, act.Path, act.Run.Attempt, reason, nil, nil, at); err != nil {
			return fmt.Errorf("record %s: %w", reason, err)
		}
		return nil
	}
	if err = freeze(ctx, epic.ID, act.Path, act.Run.Attempt, revision, at); err != nil {
		return r.parkReview(ctx, epic.ID, act, "freeze at "+revision, err)
	}
	return nil
}

// gapReviewWork carries out the work of a gap round's review run at act's path: its prepare freezes the review at the
// stored base (prepareReview), and its start starts the units its review asks for, as a review run's start does.
func (r *Runner) gapReviewWork(ctx context.Context, epic store.ChangeRow, act Action, at time.Time) error {
	switch act.Work {
	case kinds.ActPrepare:
		return r.prepareReview(ctx, epic, act, at)
	case kinds.ActStart:
		act.NodeKind = reviewNodeKind
		return r.start(ctx, epic, act)
	default:
		return fmt.Errorf("work %s is not one a gap round's review carries out", act.Work)
	}
}

// prepareClosure records the stored base of epic as the revision of the closure run, or of the rerun run, at act's path.
// Neither takes refs, so none are recorded. A rerun run's revision is the stored base too, as a closure's is, and a
// rerun is not frozen, so it does not freeze the review.
func (r *Runner) prepareClosure(ctx context.Context, epic store.ChangeRow, act Action) error {
	base, err := storedBaseOf(epic)
	if err != nil {
		return r.parkReview(ctx, epic.ID, act, "prepare", err)
	}
	if err = r.store.PrepareNode(ctx, epic.ID, act.Path, act.Run.Attempt, base, ""); err != nil {
		return r.parkReview(ctx, epic.ID, act, "prepare at "+base, err)
	}
	return nil
}

// reviewRevisionOf returns the revision the review of epic freezes at: its candidate when it has one, since the candidate
// holds the epic's composed work over its stored base, and otherwise its stored base (storedBaseOf).
func reviewRevisionOf(epic store.ChangeRow) (string, error) {
	if epic.Candidate != "" {
		return epic.Candidate, nil
	}
	return storedBaseOf(epic)
}

// storedBaseOf returns the stored base of epic, the revision its closure runs at and the one its review freezes at when it
// has no candidate. An epic with no stored base has no revision to run at, so it is an error.
func storedBaseOf(epic store.ChangeRow) (string, error) {
	if epic.StoredBase == "" {
		return "", fmt.Errorf("epic %s has no stored base to run at", epic.ID)
	}
	return epic.StoredBase, nil
}

// A failed host drive has no retry wake. Park just the running attempt and wake
// the planner in the same write. A late failure cannot park a later attempt.
func (r *Runner) parkReview(ctx context.Context, epic string, act Action, work string, cause error) error {
	if canceled := ctx.Err(); canceled != nil {
		return fmt.Errorf("review node %s: %w", act.Path, canceled)
	}
	reason := fmt.Sprintf("review node %s attempt %d could not %s: %v", act.Path, act.Run.Attempt, work, cause)
	if err := r.store.ParkNode(ctx, epic, act.Path, act.Run.Attempt, outcomeFailed, reason,
		store.ParkClassNode, reason, r.now()); err != nil {
		return fmt.Errorf("park %s: %w", reason, err)
	}
	return nil
}

// Missing inputs and permanent refusals settle only the affected unit. An
// operational failure leaves the verdict undecided for planner recovery.
func (r *Runner) startReviewUnits(ctx context.Context, epic store.ChangeRow, act Action) error {
	for _, unit := range act.Units {
		if canceled := ctx.Err(); canceled != nil {
			return fmt.Errorf("start unit %s: %w", unit.ID, canceled)
		}
		start, err := r.reviewUnitStart(ctx, epic, act, unit)
		if err == nil && ctx.Err() == nil {
			start.ID, start.Epic, start.Task = unit.ID, epic.ID, act.Path
			_, err = r.steps.Start(ctx, start)
		}
		if canceled := ctx.Err(); canceled != nil {
			return fmt.Errorf("start unit %s: %w", unit.ID, canceled)
		}
		if err == nil {
			continue
		}
		if errors.Is(err, store.ErrChangePaused) {
			// Resume wakes this same attempt with the remaining units.
			return fmt.Errorf("start unit %s: %w", unit.ID, err)
		}
		if refusedForGood(err) || errors.Is(err, errMissingReviewInput) {
			return r.failReviewUnit(ctx, epic.ID, act, unit, err)
		}
		work := fmt.Sprintf("start %s (%s) at %s", unit.Part, unit.ID, act.Run.Revision)
		return r.parkReview(ctx, epic.ID, act, work, err)
	}
	return nil
}

// Persist the failure against the exact attempt the drive read. A successful
// write wakes the walk, which starts any remaining units and reports the gaps
// through the usual review ledger. No step ran for this try.
func (r *Runner) failReviewUnit(ctx context.Context, epic string, act Action, unit kinds.Unit, cause error) error {
	run := act.Run
	failures, err := kinds.ReviewStartFailures(run.Result)
	if err != nil {
		return fmt.Errorf("record refusal of %s: %w", unit.ID, err)
	}
	failures[unit.ID] = fmt.Sprintf("%s did not start at %s: %v", unit.Part, run.Revision, cause)
	result, err := json.Marshal(failures)
	if err != nil {
		return fmt.Errorf("encode review failures: %w", err)
	}
	_, err = r.store.SwapIntegrateRunResult(ctx, epic, act.Path, run.Attempt, run.Result, string(result), r.now())
	if err != nil {
		return fmt.Errorf("record refusal of %s: %w", unit.ID, err)
	}
	return nil
}

// reviewUnitStart returns the step of unit, a unit of the review or closure run act is, before its id and labels are set. A
// reviewer's step is the reviewers' step at the frozen revision, which is act's run revision, over the change from the
// epic's base, and the cost reviewer's is its own (costReviewerStart). A verifier's step runs over the base to that revision.
// A closure verifier's step runs over the frozen revision to the closure run's revision.
func (r *Runner) reviewUnitStart(
	ctx context.Context, epic store.ChangeRow, act Action, unit kinds.Unit,
) (enginehost.StepStart, error) {
	switch {
	case strings.HasPrefix(unit.Part, reviewerPart):
		if unit.Reviewer == runcost.ReviewerName {
			return r.costReviewerStart(ctx, epic, act.Run.Revision)
		}
		var doneGates, baseRun []store.NodeCheck
		if setsGateOutput(epic, unit.Reviewer) {
			var err error
			if doneGates, baseRun, err = r.doneGateChecks(ctx, epic.ID, act.Run.Revision); err != nil {
				return enginehost.StepStart{}, err
			}
		}
		start, err := r.reviewers.Start(
			ctx, epic, unit.Reviewer, epic.Base, act.Run.Revision, doneGates, baseRun)
		if err != nil {
			return enginehost.StepStart{}, fmt.Errorf("reviewer %s: %w", unit.Reviewer, err)
		}
		return start, nil
	case strings.HasPrefix(unit.Part, verifyPart):
		role, err := r.verifierRole()
		if err != nil {
			return enginehost.StepStart{}, err
		}
		runs, err := r.store.StepNodeChecks(ctx, unit.RaisedBy)
		if err != nil {
			return enginehost.StepStart{}, fmt.Errorf("test runs of reviewer step %s: %w", unit.RaisedBy, err)
		}
		return epicVerifierStart(epic, epic.Base, act.Run.Revision, unit.Finding, runs, unit.ID, role.Name), nil
	case strings.HasPrefix(unit.Part, closePart):
		return r.closureUnitStart(ctx, epic, act, unit)
	default:
		return enginehost.StepStart{}, fmt.Errorf("unit %q has no step to start", unit.Part)
	}
}

// closureUnitStart returns the step of a closure verifier unit of act, a closure run at its revision, over the change from
// the frozen revision. A cost ruling's closure is given the slowdowns epic lists at that revision (slowdownsAt), the
// durations its verifier reads.
func (r *Runner) closureUnitStart(
	ctx context.Context, epic store.ChangeRow, act Action, unit kinds.Unit,
) (enginehost.StepStart, error) {
	frozen, err := r.frozenRevision(ctx, epic.ID)
	if err != nil {
		return enginehost.StepStart{}, err
	}
	role, err := r.verifierRole()
	if err != nil {
		return enginehost.StepStart{}, err
	}
	var slowdowns []runcost.Slowdown
	if unit.Finding.Reviewer == runcost.ReviewerName {
		if slowdowns, err = r.slowdownsAt(ctx, epic, act.Run.Revision); err != nil {
			return enginehost.StepStart{}, fmt.Errorf("slowdowns of epic %s at %s: %w", epic.ID, act.Run.Revision, err)
		}
	}
	return closureStart(epic, frozen, act.Run.Revision, unit.Finding, unit.ID, role.Name, slowdowns...), nil
}

// setsGateOutput reports whether the reviewer named name among epic's reviewers sets gate_output. A name epic does not
// have sets nothing, so a unit of it reads no checks; Start refuses such a reviewer.
func setsGateOutput(epic store.ChangeRow, name string) bool {
	rev, ok := namedReviewer(epic.Reviewers, name)
	return ok && rev.GateOutput
}

// ReviewBaseChecks keeps the cost samples for the Change's own baseline.
// A nonzero exit at the base can be the failure the Change fixes.
func ReviewBaseChecks(flow store.EpicFlow) []store.NodeCheck {
	return slices.DeleteFunc(store.CostChecks(flow.Checks), func(check store.NodeCheck) bool {
		return check.Revision != flow.Epic.Base || check.Epic != flow.Epic.ID || check.Stopped != "" || check.TimedOut
	})
}

// A specialist reviews only the deciding checks of the passed integration
// at its frozen revision. Read the baseline from the same snapshot.
func (r *Runner) doneGateChecks(
	ctx context.Context, epic, revision string,
) ([]store.NodeCheck, []store.NodeCheck, error) {
	read, err := r.store.EpicFlow(ctx, epic)
	if err != nil {
		return nil, nil, fmt.Errorf("read epic %s: %w", epic, err)
	}
	if revision != read.Epic.StoredBase {
		return nil, nil, fmt.Errorf(
			"%w: revision %s is no longer current for %s",
			errMissingReviewInput,
			revision,
			epic,
		)
	}
	checks, err := kinds.OrdinaryGateChecks(read)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: review integration of %s: %w", errMissingReviewInput, epic, err)
	}
	return checks, ReviewBaseChecks(read), nil
}

// verifierRole returns the verifier role, from the machine's role file, whose name is the agent its steps start under.
func (r *Runner) verifierRole() (roles.Role, error) {
	role, err := roles.Get(r.getenv, reviewVerifierRole)
	if err != nil {
		return roles.Role{}, fmt.Errorf("verifier role: %w", err)
	}
	return role, nil
}

// frozenRevision returns the revision the review of epic froze at. A closure verifier checks the change from that
// revision, so an epic whose review has not frozen is an error.
func (r *Runner) frozenRevision(ctx context.Context, epic string) (string, error) {
	read, err := r.store.EpicFlow(ctx, epic)
	if err != nil {
		return "", fmt.Errorf("read epic %s: %w", epic, err)
	}
	if read.Review.Frozen == "" {
		return "", fmt.Errorf("%w: epic %s has no frozen review", errMissingReviewInput, epic)
	}
	return read.Review.Frozen, nil
}
