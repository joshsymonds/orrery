package store

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// phaseEndedWithGaps is the phase an epic ends in when its review leaves a gap, and releaseEndedWithGapsID is the id of
// the owner decision that releases such an epic.
const (
	phaseEndedWithGaps     = "ended_with_gaps"
	releaseEndedWithGapsID = "release-ended-with-gaps"
)

// ReleaseEpic releases epic in one write, and returns an error matching ErrNoEpic for an id no epic has. When epic
// ended with gaps it records the owner decision that releases it, answers its open gaps question with release, and
// moves it to clean, so its release run starts and no tell is added. Otherwise it resumes the stopped release of epic
// at its first unfinished release step, whatever that step's undo says.
// That is a RefusalError when epic is not stopped and when epic has no parked release node run. Otherwise it moves the
// release node run to its next attempt and unparks epic as RetryNode does, moves epic from stopped to releasing, and
// adds one tell that says where the release resumed. The write appends one release action made by maker at at.
func (s *Store) ReleaseEpic(ctx context.Context, epic string, maker Maker, at time.Time) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		return releaseIn(ctx, queries, epic, maker, at)
	})
}

// releaseIn releases epic in the caller's write, as ReleaseEpic does: the release resumes (resumeRelease), and one release
// action made by maker is appended. An answer that declares a release carries it out the same way (answerReleases).
func releaseIn(ctx context.Context, queries *sqlcgen.Queries, epic string, maker Maker, at time.Time) error {
	if err := resumeRelease(ctx, queries, epic, maker, at); err != nil {
		return err
	}
	_, err := appendEpicAction(ctx, queries, epic, ActionRelease, maker, "", "", at)
	return err
}

// releaseResume is the state a stopped release resumes from: its parked release node run, its release steps, and its
// first unfinished step, or 0 when every step has passed.
type releaseResume struct {
	parked     NodeRun
	steps      []EpicReleaseStep
	unfinished int64
}

// resumeRelease releases epic in the caller's write, as ReleaseEpic does, for maker. A verifying epic reads its checks
// again (resumeVerifying).
func resumeRelease(
	ctx context.Context, queries *sqlcgen.Queries, epic string, maker Maker, at time.Time,
) error {
	head, err := epicHead(ctx, queries, epic)
	if err != nil {
		return err
	}
	if head.Phase == phaseEndedWithGaps {
		return releaseEndedWithGaps(ctx, queries, head.ID, maker, at)
	}
	if head.Phase == PhaseVerifying {
		return resumeVerifying(ctx, queries, head, at)
	}
	return resumeStoppedRelease(ctx, queries, head, at)
}

// resumeReleaseByPlanner resumes the stopped release of epic for a planner's resume_release action, in the caller's
// write. A verifying epic reads its checks again (resumeVerifying). It runs only for an epic in phase stopped whose owner
// did not stop the release at the attempt of its parked release node run: a release the owner stopped stays with the
// owner, and is refused. It refuses a release whose judge stopped it with a verdict at that attempt (judgeVerdictAt): the
// planner grades its own epic, so it does not overrule its judge, and the refusal sends it to ask the steerer, who resumes
// the release through ReleaseEpic. Otherwise it resumes the release as ReleaseEpic does.
func resumeReleaseByPlanner(ctx context.Context, queries *sqlcgen.Queries, epic string, at time.Time) error {
	head, err := epicHead(ctx, queries, epic)
	if err != nil {
		return err
	}
	if head.Phase == PhaseVerifying {
		return resumeVerifying(ctx, queries, head, at)
	}
	if head.Phase != PhaseStopped {
		return RefusalError(fmt.Sprintf("epic %s is not stopped", epic))
	}
	parked, err := parkedReleaseRun(ctx, queries, epic)
	if err != nil {
		return err
	}
	runs, err := readReleaseRuns(ctx, queries, epic)
	if err != nil {
		return err
	}
	if ownerStoppedAt(runs, parked.Attempt) {
		return RefusalError(fmt.Sprintf("epic %s: its owner stopped the release; only the owner resumes it", epic))
	}
	if judgeVerdictAt(runs, parked.Attempt) {
		return RefusalError(fmt.Sprintf(judgeVerdictRefusal, epic))
	}
	return resumeStoppedRelease(ctx, queries, head, at)
}

// judgeVerdictRefusal is the format of the refusal of a planner's resume_release of a release whose judge stopped it
// with a verdict, and its one verb takes the epic's id. It names the planner's way on: a cannot-proceed question to the
// steerer, whose resume is the steerer's own change_release.
const judgeVerdictRefusal = "epic %s: its release judge found the release short of its postconditions, and the " +
	"planner does not overrule the judge of its own epic; ask the steerer a cannot-proceed question that names each " +
	"gap the judge listed with your reading of it, and whose choice to resume says the steerer resumes the release " +
	"with change_release"

// The ends of a release judge's step that carry its verdict on the release: done, whose return says whether the
// release met its postconditions, and goal_unmet, a return that the step's own judge found short of its task twice and
// kept. A judge whose step ended any other way, or that did not start, gave no verdict.
const (
	judgeEndDone      = "done"
	judgeEndGoalUnmet = "goal_unmet"
)

// judgeVerdictAt reports whether runs hold a verdict of the release judge at attempt that did not release the epic: a
// judge release run of that attempt that did not pass and whose step ended done or goal_unmet. A judge that did not
// start, whose run records no end, and one whose step failed, stopped or failed its checks hold no verdict, so a further
// run of the judge is no overrule of it.
func judgeVerdictAt(runs []ReleaseRun, attempt int64) bool {
	return slices.ContainsFunc(runs, func(run ReleaseRun) bool {
		return run.Part == ReleasePartJudge && run.Attempt == attempt && !run.Passed &&
			(run.End == judgeEndDone || run.End == judgeEndGoalUnmet)
	})
}

// resumeStoppedRelease resumes the stopped release of head in the caller's write, as ReleaseEpic does for an epic that is
// not ended with gaps: it moves the release node run to its next attempt and unparks epic, and moves epic to releasing
// with the tell that says where it resumed.
func resumeStoppedRelease(ctx context.Context, queries *sqlcgen.Queries, head sqlcgen.Epic, at time.Time) error {
	epic := head.ID
	resume, err := checkReleaseResume(ctx, queries, head)
	if err != nil {
		return err
	}
	err = retryNode(ctx, queries, epic, resume.parked.Node)
	if err != nil {
		return err
	}
	err = queries.ResumeEpicRelease(ctx, sqlcgen.ResumeEpicReleaseParams{PhaseAt: at.Unix(), ID: epic})
	if err != nil {
		return fmt.Errorf("move epic %s to releasing: %w", epic, err)
	}
	return insertTell(ctx, queries, epic, resumedReleaseText(resume.steps, resume.unfinished), at)
}

// resumeVerifying reads the checks of the verifying release of head again, in the caller's write. Its running release node
// run moves to its next attempt, which reads every after-release check afresh, since a check is keyed by its attempt
// (afterReleaseCheck), and epic moves back to releasing. As a new attempt does, the release keeps its candidate and the
// steps it passed, and its judge runs again. No tell is added: the planner or the owner asked for the read, and the
// release's next decision says what it found.
func resumeVerifying(ctx context.Context, queries *sqlcgen.Queries, head sqlcgen.Epic, at time.Time) error {
	run, err := runningReleaseRun(ctx, queries, head.ID)
	if err != nil {
		return err
	}
	if _, err = queries.NextEpicNodeRunAttempt(ctx, sqlcgen.NextEpicNodeRunAttemptParams{
		Epic: head.ID, Path: run.Path, Attempt: run.Attempt,
	}); err != nil {
		return fmt.Errorf("move node run %s of epic %s to its next attempt: %w", run.Path, head.ID, err)
	}
	return setEpicPhase(ctx, queries, head.ID, PhaseReleasing, at)
}

// runningReleaseRun returns the running release node run of epic, or a RefusalError when it has none.
func runningReleaseRun(ctx context.Context, queries *sqlcgen.Queries, epic string) (NodeRun, error) {
	runs, err := readNodeRuns(ctx, queries, epic)
	if err != nil {
		return NodeRun{}, err
	}
	for _, run := range runs {
		if run.Kind == releaseKind && run.State == NodeRunning {
			return run, nil
		}
	}
	return NodeRun{}, RefusalError(fmt.Sprintf("epic %s has no running release run", epic))
}

// releaseEndedWithGaps releases epic, which ended with gaps, in the caller's write: it records maker's decision,
// answers each open gaps question of epic with release, and moves epic to clean, so its release run starts.
func releaseEndedWithGaps(ctx context.Context, queries *sqlcgen.Queries, epic string, maker Maker, at time.Time) error {
	text := fmt.Sprintf("owner released epic %s, which ended with gaps", epic)
	if maker.By != MakerOwner {
		text = fmt.Sprintf("%s released epic %s, which ended with gaps", maker.Phrase(), epic)
	}
	if _, err := appendDecision(ctx, queries, epic, releaseEndedWithGapsID, text, 0, maker, "", at); err != nil {
		return err
	}
	if err := answerOpenGapsQuestions(ctx, queries, epic, ChoiceRelease); err != nil {
		return err
	}
	return setEpicPhase(ctx, queries, epic, PhaseClean, at)
}

// checkReleaseResume returns the state the stopped release of head resumes from. It is a RefusalError when head is not
// stopped, and when it has no parked release node run.
func checkReleaseResume(ctx context.Context, queries *sqlcgen.Queries, head sqlcgen.Epic) (releaseResume, error) {
	epic := head.ID
	if head.Phase != PhaseStopped {
		return releaseResume{}, RefusalError(fmt.Sprintf("epic %s is not stopped", epic))
	}
	parked, err := parkedReleaseRun(ctx, queries, epic)
	if err != nil {
		return releaseResume{}, err
	}
	steps, err := releaseStepsOf(ctx, queries, epic)
	if err != nil {
		return releaseResume{}, err
	}
	runs, err := readReleaseRuns(ctx, queries, epic)
	if err != nil {
		return releaseResume{}, err
	}
	return releaseResume{parked: parked, steps: steps, unfinished: unfinishedReleaseStep(runs, len(steps))}, nil
}

// parkedReleaseRun returns the parked release node run of epic, or a RefusalError when it has none.
func parkedReleaseRun(ctx context.Context, queries *sqlcgen.Queries, epic string) (NodeRun, error) {
	runs, err := readNodeRuns(ctx, queries, epic)
	if err != nil {
		return NodeRun{}, err
	}
	for _, run := range runs {
		if run.Kind == releaseKind && run.State == NodeParked {
			return run, nil
		}
	}
	return NodeRun{}, RefusalError(fmt.Sprintf("epic %s has no parked release run", epic))
}

// releaseStepsOf returns the release steps of epic in position order, numbered from 1 by position, each with its kind
// and the parameters its JSON params hold.
func releaseStepsOf(ctx context.Context, queries *sqlcgen.Queries, epic string) ([]EpicReleaseStep, error) {
	stored, err := queries.ListEpicReleaseSteps(ctx, epic)
	if err != nil {
		return nil, fmt.Errorf("list release steps of epic %s: %w", epic, err)
	}
	return convertInOrder(stored, func(r sqlcgen.EpicReleaseStep) (EpicReleaseStep, error) {
		step := EpicReleaseStep{Step: r.Step, Target: r.Target, Undo: r.Undo, Kind: r.Kind, Source: r.Source}
		if decodeErr := json.Unmarshal([]byte(r.Params), &step.Params); decodeErr != nil {
			return EpicReleaseStep{}, fmt.Errorf(
				"decode params of release step %d of epic %s: %w", r.Position, epic, decodeErr,
			)
		}
		return step, nil
	})
}

// unfinishedReleaseStep returns the lowest position among the n release steps that has no passed release run at an
// attempt after the last replan in runs, or 0 when every step has passed.
func unfinishedReleaseStep(runs []ReleaseRun, n int) int64 {
	since := LastReplan(runs)
	for position := int64(1); position <= int64(n); position++ {
		if !releaseStepRun(runs, position, true, since) {
			return position
		}
	}
	return 0
}

// releaseStepRun reports whether runs has a release run of the step at position whose Passed is passed and whose
// attempt is above since.
func releaseStepRun(runs []ReleaseRun, position int64, passed bool, since int64) bool {
	for _, run := range runs {
		if run.Part == ReleasePartStep && run.Position == position && run.Passed == passed && run.Attempt > since {
			return true
		}
	}
	return false
}

// resumedReleaseText says where a resumed release picks up: at its unfinished step, or at the judge when every step
// has passed.
func resumedReleaseText(steps []EpicReleaseStep, unfinished int64) string {
	if unfinished == 0 {
		return "release resumed at the judge"
	}
	return fmt.Sprintf("release resumed at step %d, %s", unfinished, steps[unfinished-1].Step)
}

// releaseOwnerStopReason is the reason of the release run an owner's stop of a release records.
const releaseOwnerStopReason = "owner stopped the release"

// stopRelease is StopEpic's case for an epic with no running turn, in the caller's write. It records the owner's stop
// of the release as a release run of part stop at the attempt of the epic's release node run, which must be running in
// phase releasing or parked in phase stopped, and returns the id of the first release step of its release node runs
// that has no end, or "" when none does. Only the steps of each run's current attempt are read. An epic in phase
// stopped also takes the park class release_owner_stop, with its park reason as a tell, unless it holds that class
// already. Any other epic is a RefusalError.
func stopRelease(ctx context.Context, queries *sqlcgen.Queries, head sqlcgen.Epic, at time.Time) (string, error) {
	run, err := stoppableReleaseRun(ctx, queries, head)
	if err != nil {
		return "", err
	}
	open, err := openReleaseStep(ctx, queries, head.ID)
	if err != nil {
		return "", err
	}
	err = recordRelease(ctx, queries, head.ID, ReleaseRun{
		Part: ReleasePartStop, Attempt: run.Attempt, Reason: releaseOwnerStopReason, At: at,
	})
	if err != nil {
		return "", err
	}
	if head.Phase == PhaseStopped && head.ParkClass != string(ParkClassReleaseOwnerStop) {
		err = parkEpicAs(ctx, queries, head.ID, ParkClassReleaseOwnerStop, releaseParkSubject, head.Parked, at)
		if err != nil {
			return "", err
		}
	}
	return open, nil
}

// stoppableReleaseRun returns the release node run the owner's stop of head applies to: the running one of an epic in
// phase releasing, or the parked one of an epic in phase stopped. Any other epic has none, and is a RefusalError.
func stoppableReleaseRun(ctx context.Context, queries *sqlcgen.Queries, head sqlcgen.Epic) (NodeRun, error) {
	var state string
	switch head.Phase {
	case PhaseReleasing:
		state = NodeRunning
	case PhaseStopped:
		state = NodeParked
	default:
		return NodeRun{}, RefusalError(fmt.Sprintf("epic %s has no running turn", head.ID))
	}
	runs, err := readNodeRuns(ctx, queries, head.ID)
	if err != nil {
		return NodeRun{}, err
	}
	for _, run := range runs {
		if run.Kind == releaseKind && run.State == state {
			return run, nil
		}
	}
	return NodeRun{}, RefusalError(fmt.Sprintf("epic %s has no running turn", head.ID))
}

// openReleaseStep returns the id of the first step, in the order EpicFlow reads them, of epic's release node runs that has
// no end, or "" when none does: a release step or the judge at the run's current attempt, or a round of the release
// integrator, which the step carries the run's path as its label for.
func openReleaseStep(ctx context.Context, queries *sqlcgen.Queries, epic string) (string, error) {
	runs, err := readNodeRuns(ctx, queries, epic)
	if err != nil {
		return "", err
	}
	var releases []NodeRun
	for _, run := range runs {
		if run.Kind == releaseKind {
			releases = append(releases, run)
		}
	}
	steps, err := releaseStepsOf(ctx, queries, epic)
	if err != nil {
		return "", err
	}
	rows, err := readRunSteps(ctx, queries, releases, len(steps))
	if err != nil {
		return "", err
	}
	integrators, err := readLabeledSteps(ctx, queries, epic, releases)
	if err != nil {
		return "", err
	}
	rows = append(rows, integrators...)
	for _, row := range rows {
		if row.End == "" {
			return row.ID, nil
		}
	}
	return "", nil
}
