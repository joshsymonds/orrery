package kinds

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/joshsymonds/orrery/internal/reviewers"
	"github.com/joshsymonds/orrery/internal/store"
)

// Release is the release kind. Its run begins the release of a clean epic at once, prepares the release candidate, has
// the release integrator merge origin's commit into a tip that lacks it and verify the merged tree, sends the release
// back to planning when the integrator stopped on a change to the candidate or a release reviewer refused it, starts the
// plan that replans it for an owner's correction and resumes it once that plan has ended, has its release reviewers hold
// the candidate before the first release step, starts each release step in order, stores each end first, stops on any
// failure, judges the postconditions, and ends the epic released, or done when it has no release steps. Before it ends
// either way, it runs the after-release check of each Requirement marked after_release that does not hold yet, and
// stops on one that fails (releaseEnding).
type Release struct{}

// The actions a release run takes beyond the ones every kind shares.
const (
	ActBegin      ActionKind = "begin"
	ActIntegrator ActionKind = "integrator"
	ActStep       ActionKind = "step"
	ActJudge      ActionKind = "judge"
	ActRecord     ActionKind = "record"
	ActStop       ActionKind = "stop"
	ActEnding     ActionKind = "ending"
	ActReplan     ActionKind = "replan"
	ActResume     ActionKind = "resume"
	// ActAfterRelease starts the after-release check of one Requirement marked after_release: its evidence run under IDs[0],
	// with Items naming the part, the Requirement, the revision it is checked at and its position among the epic's
	// Requirements, as the record of the check names them.
	ActAfterRelease ActionKind = "after_release"
	// ActVerifying moves the epic from releasing to verifying, with Output as the judge's reason, when an after-release check
	// of the run was recorded undetermined: the check is not failed, so the release does not stop (afterReleaseCheck).
	ActVerifying ActionKind = "verifying"
)

// AfterReleaseItems is the number of items an after-release check's start or record carries: its part, its Requirement,
// the revision it checks and its position.
const AfterReleaseItems = 4

// phaseCorrecting is the phase an epic is in while its review's ledger is corrected, and while its release is planned
// again for a change to its candidate.
const phaseCorrecting = "correcting"

// ReplanPrefix returns the prefix of the plan run that plans the change to the candidate a replan of the release run at
// path, at attempt, asks for: <path>/A<attempt>/. The plan run's path is the prefix and the id of the plan node it runs.
func ReplanPrefix(path string, attempt int64) string {
	return fmt.Sprintf("%s/A%d/", path, attempt)
}

// The outcomes a release run writes beyond those the other kinds name.
const (
	outcomeDone     = "done"
	outcomeReleased = "released"
)

// ReleaseResult is the result a release prepare writes to its run: the error that stopped it, whether the tip is behind
// the target, the candidate it records and the tip the candidate was made from. A tip that holds origin's commit is the
// candidate. A tip that lacks it records no candidate: it records origin's commit as Origin, the branch of origin it was
// fetched from and the paths git's merge of the two conflicts in, none for a merge that is clean, and the release
// integrator makes the candidate. Migrations is the directory of goose migrations origin's project file declares, ""
// when it declares none, and Collisions the lines that name each new migration of the tip whose version origin's main
// uses for another file and the numbers the tip's new migrations are renumbered to, none when no version collides. A
// tip that holds origin's commit and has a collision records no candidate either: it records origin's commit and its
// branch with the tip not behind, and the release integrator makes the renumber as the candidate, since a candidate
// with a collision cannot ship. The release kind reads it and the executor writes and reads it, so it is defined
// once, here.
type ReleaseResult struct {
	// Combined is a clean Git merge prepared for a recorded group. Each
	// receiver checks this same head against its own pinned policy.
	Shipment   string   `json:"shipment,omitempty"`
	Combined   string   `json:"combined,omitempty"`
	Error      string   `json:"error"`
	Behind     bool     `json:"behind"`
	Candidate  string   `json:"candidate"`
	Tip        string   `json:"tip"`
	Origin     string   `json:"origin,omitempty"`
	Target     string   `json:"target,omitempty"`
	Branch     string   `json:"branch,omitempty"`
	Conflicts  []string `json:"conflicts,omitempty"`
	Migrations string   `json:"migrations,omitempty"`
	Collisions []string `json:"collisions,omitempty"`
}

// Decide decides a release run from its epic and the epic's release runs. A released or done epic ends passed, a clean
// epic ends done or begins its release, a releasing epic goes on with its candidate, its release steps and its judge, a
// stopped epic whose run a retry turned running is sent back to planning (replanAction), a correcting epic starts its
// release's replan plan when none has started and resumes the release once that plan has ended (resumeAction), and any
// other phase gives none (Idle).
func (Release) Decide(node Node, rows Rows) Action {
	decide, ok := releaseDecision(rows.Epic.Phase)
	if !ok {
		return Action{Kind: ActNone}
	}
	return decide(node.Run, rows)
}

// Idle reports whether a release run of an epic in phase waits for the phase to move on: Decide gives it no action,
// whatever the epic's other rows hold. An ended_with_gaps epic's release run waits so, until the owner's release moves
// the epic to clean, and a verifying epic's waits until a resume reads its checks again.
func (Release) Idle(phase string) bool {
	_, ok := releaseDecision(phase)
	return !ok
}

// releaseDecision returns how a release run of an epic in phase is decided, and false for a phase that gives it none.
func releaseDecision(phase string) (func(store.NodeRun, Rows) Action, bool) {
	switch phase {
	case phaseReleased, phaseDone:
		return releaseEnded, true
	case store.PhaseClean:
		return releaseClean, true
	case store.PhaseReleasing:
		return releaseRun, true
	case store.PhaseStopped:
		return replanAction, true
	case phaseCorrecting:
		return resumeAction, true
	default:
		return nil, false
	}
}

// replanAction sends the release of run back to planning when a replan release run of its attempt is stored, with that
// run's reason: the report of the round of the release integrator that asked for it, or of the release review that
// refused the candidate when a retry replans that refusal. Otherwise it gives none.
func replanAction(run store.NodeRun, rows Rows) Action {
	replan, ok := firstMatch(rows.Releases, func(r store.ReleaseRun) bool {
		return r.Part == store.ReleasePartReplan && r.Attempt == run.Attempt
	})
	if !ok {
		return Action{Kind: ActNone}
	}
	return Action{Kind: ActReplan, Output: replan.Reason}
}

// resumeAction decides the release of run while its epic is correcting. When no plan run is stored under run's replan
// prefix at its attempt, it replans: the plan that carries the owner's correction to the candidate starts there. While
// that plan runs or is parked it gives none, and once it has ended it resumes the release.
func resumeAction(run store.NodeRun, rows Rows) Action {
	prefix := ReplanPrefix(run.Path, run.Attempt)
	plan, ok := firstMatch(rows.Runs, func(r store.NodeRun) bool {
		return (r.Kind == kindPlan || r.Kind == store.EngineerRun) && strings.HasPrefix(r.Path, prefix)
	})
	switch {
	case !ok:
		return Action{Kind: ActReplan}
	case plan.State == store.NodeEnded:
		return Action{Kind: ActResume}
	default:
		return Action{Kind: ActNone}
	}
}

// releaseEnded ends a released or done epic's release passed.
func releaseEnded(store.NodeRun, Rows) Action {
	return Action{Kind: ActEnd, Outcome: outcomePassed}
}

// endingAction ends the epic in the phase outcome names, with the body that names the gaps its review holds and the
// findings an owner's answer closed.
func endingAction(outcome string, rows Rows) Action {
	return Action{
		Kind: ActEnding, Outcome: outcome, Output: EndingBody(outcome, Gaps(rows.Review), Decided(rows.Review)),
	}
}

// Only standalone work with no proof declaration or publication can end here.
// A delivery needs a selected candidate even when it has no effects to run.
func releaseClean(run store.NodeRun, rows Rows) Action {
	if len(rows.Epic.ReleaseSteps) == 0 && rows.Epic.ProofPin == nil && rows.Epic.ProofStages == nil {
		return releaseEnding(run, rows, rows.Epic.StoredBase, outcomeDone)
	}
	return Action{Kind: ActBegin}
}

// releaseEnding returns the ending that ends a release of run's epic with outcome, once its steps have ended at
// revision: the ending itself when every Requirement marked after_release holds, and otherwise the next after-release
// check (afterReleaseCheck). A check whose judge ruled it cannot be told yet verifies the epic instead of ending it.
func releaseEnding(run store.NodeRun, rows Rows, revision, outcome string) Action {
	for i, requirement := range rows.Epic.Requirements {
		if !requirement.Item.AfterRelease {
			continue
		}
		if act, deciding := afterReleaseCheck(run, rows, requirement, int64(i+1), revision); deciding {
			return act
		}
	}
	return endingAction(outcome, rows)
}

// afterReleaseCheck decides the after-release check of requirement, the position-th of the epic's Requirements, at
// revision, for the release run at its attempt. It reports deciding false when the Requirement holds at this attempt, and
// otherwise the action that moves its check on:
//   - a record of the check that did not pass and was recorded undetermined verifies the epic (ActVerifying), with the
//     record's reason, since the running system may yet do what the check reads;
//   - a record of the check that did not pass stops the release with that record's reason, so the judge's findings reach
//     the planner;
//   - a check with no evidence run starts its run (ActAfterRelease), as the run's id names it;
//   - a run still gathering, capturing or judging waits (ActNone);
//   - a run that has ended is recorded (ActRecord), and a record that passed lets the release move on to the next.
//
// Each check is keyed by its attempt and Requirement, so a release that runs again after a fix is checked afresh.
func afterReleaseCheck(
	run store.NodeRun, rows Rows, requirement store.ChangeRequirement, position int64, revision string,
) (Action, bool) {
	recorded, found := firstMatch(rows.Releases, func(r store.ReleaseRun) bool {
		return r.Part == store.ReleasePartAfterRelease && r.Attempt == run.Attempt && r.Step == requirement.ID
	})
	if found {
		switch {
		case recorded.Passed:
			return Action{}, false
		case recorded.End == store.ReleaseEndUndetermined:
			return Action{Kind: ActVerifying, Output: recorded.Reason}, true
		}
		return Action{Kind: ActStop, Output: recorded.Reason}, true
	}
	id := afterReleaseWorkID(run, requirement.ID)
	items := []string{
		store.ReleasePartAfterRelease, requirement.ID, revision, strconv.FormatInt(position, 10),
	}
	ran, found := firstMatch(rows.Evidence, func(e store.EvidenceRun) bool { return e.ID == id })
	switch {
	case !found:
		return Action{Kind: ActAfterRelease, IDs: []string{id}, Items: items}, true
	case ran.State != runEnded:
		return Action{Kind: ActNone}, true
	}
	return Action{Kind: ActRecord, IDs: []string{id}, Items: items}, true
}

// afterReleaseWorkID returns the id of the evidence run that checks the Requirement requirementID after the release run
// run, at its attempt.
func afterReleaseWorkID(run store.NodeRun, requirementID string) string {
	return store.NodeWorkID(run.ID, run.Attempt, "after release "+requirementID)
}

// ownerStopped reports whether the owner stopped the release at attempt: a stop release run of that attempt is stored.
func ownerStopped(rows Rows, attempt int64) bool {
	_, ok := firstMatch(rows.Releases, func(r store.ReleaseRun) bool {
		return r.Part == store.ReleasePartStop && r.Attempt == attempt
	})
	return ok
}

// releaseRun decides a releasing epic's run. Its candidate comes first, then its release steps in order, the first of
// them gated by its release reviewers, then its judge.
func releaseRun(run store.NodeRun, rows Rows) Action {
	candidate, ok := currentCandidate(run, rows)
	if len(rows.Epic.ReleaseSteps) == 0 && (rows.Epic.ProofPin != nil || rows.Epic.ProofStages != nil) {
		return reviewUnpublished(run, rows, candidate, ok)
	}
	if !ok {
		return candidateAction(run, rows)
	}
	return walkSteps(run, rows, candidate)
}

// Delivery records the integrated revision for a done Change. Select and
// review that exact revision, without preparing a merge for publication.
func reviewUnpublished(run store.NodeRun, rows Rows, candidate string, selected bool) Action {
	epic := rows.Epic
	switch {
	case epic.ProofPin == nil || epic.ProofStages == nil:
		return Action{Kind: ActStop, Output: "release proof: no pinned proof policy"}
	case ownerStopped(rows, run.Attempt):
		return Action{Kind: ActStop, Output: "the owner stopped the release"}
	case epic.Paused || epic.Parked != "":
		return Action{Kind: ActNone}
	case epic.StoredBase == "" || selected && candidate != epic.StoredBase:
		return Action{Kind: ActStop, Output: "release candidate does not match the integrated revision"}
	case !selected:
		return Action{
			Kind:     ActRecord,
			Revision: epic.StoredBase,
			Items:    []string{store.ReleasePartCandidate, epic.StoredBase},
		}
	}
	if act, held := releaseReviewGate(run, rows, candidate); !held {
		return act
	}
	return releaseEnding(run, rows, candidate, outcomeDone)
}

// currentCandidate returns the head of the candidate the run reuses, and whether it reuses one. That is the latest
// candidate that passed, at any attempt after the last replan, unless a verify run of this attempt found origin's main not
// in it. A replan changes the epic's branch, so no candidate from its attempt or before is reused. Before the release's
// first step starts from a candidate passed at an earlier attempt, the interpreter checks that origin's main is in it, and
// a candidate that is not is not reused: it is prepared again at this attempt.
func currentCandidate(run store.NodeRun, rows Rows) (string, bool) {
	replanned := store.LastReplan(rows.Releases)
	for _, candidate := range slices.Backward(rows.Releases) {
		if candidate.Part != store.ReleasePartCandidate || !candidate.Passed || candidate.Attempt <= replanned {
			continue
		}
		if CandidateStale(run.Attempt, candidate, rows.Releases) {
			return "", false
		}
		return candidate.Head, true
	}
	return "", false
}

// CandidateStale distinguishes a new selection of the same head after its
// target moved. Historical candidates have no selection generation.
func CandidateStale(attempt int64, candidate store.ReleaseRun, runs []store.ReleaseRun) bool {
	// A resume clears the node, but cannot restore a withdrawn selection.
	// Compare its generation at preparation, just as ReleaseProofSelection does.
	if candidate.Evidence != "" {
		generation, _, _ := strings.Cut(candidate.Evidence, " ")
		if generation != strconv.FormatInt(store.ReleaseGeneration(runs, candidate.Attempt), 10) {
			return true
		}
		if candidate.Attempt == attempt {
			return false
		}
	}
	head := candidate.Head
	_, stale := firstMatch(runs, func(r store.ReleaseRun) bool {
		return r.Part == store.ReleasePartVerify && !r.Passed && r.Attempt == attempt && r.Head == head
	})
	return stale
}

// candidateAction decides a releasing epic whose candidate has not passed. It stops on a candidate that failed at this
// attempt. A prepare that recorded origin's commit hands the candidate to the release integrator (integratorAction):
// the merge of a commit not in the tip, whether that merge conflicts or not, or the renumber of a tip that holds it and
// has a migration collision. Otherwise it prepares the candidate, stops on the error the prepare recorded, and records
// the candidate it prepared, at any generation.
func candidateAction(run store.NodeRun, rows Rows) Action {
	failed, ok := firstMatch(rows.Releases, func(r store.ReleaseRun) bool {
		return r.Part == store.ReleasePartCandidate && !r.Passed && r.Attempt == run.Attempt
	})
	if ok {
		return Action{Kind: ActStop, Output: failed.Reason}
	}
	result, err := ParseReleaseResult(run.Result)
	if err != nil {
		return Action{Kind: ActStop, Output: err.Error()}
	}
	if result.Origin != "" {
		return integratorAction(run, rows)
	}
	if run.Revision == "" {
		return prepareRelease(result, rows)
	}
	return Action{Kind: ActRecord, Items: []string{store.ReleasePartCandidate, run.Revision}}
}

// gatedRun returns run as the work of its candidate at generation runs under: its release integrator, its release
// reviewers and its first release step. The first candidate of an attempt runs under the run's own id. A candidate
// prepared again runs under an id that carries its generation, so the work the attempt ran for the candidate it replaces
// cannot decide its own.
func gatedRun(run store.NodeRun, generation int64) store.NodeRun {
	run.ID = store.ReleaseGatedID(run.ID, generation)
	return run
}

// ParseReleaseResult decodes the result of a release run, which is empty until its prepare writes one. A result that is
// not a JSON object is an error.
func ParseReleaseResult(result string) (ReleaseResult, error) {
	var parsed ReleaseResult
	if result == "" {
		return parsed, nil
	}
	if err := json.Unmarshal([]byte(result), &parsed); err != nil {
		return ReleaseResult{}, fmt.Errorf("release result is not a JSON object: %w", err)
	}
	return parsed, nil
}

// prepareRelease decides a candidate with no revision. It waits while the epic is paused or parked, as prepare does,
// stops on the error the prepare recorded, and prepares otherwise.
func prepareRelease(result ReleaseResult, rows Rows) Action {
	action := prepare(rows)
	if action.Kind == ActNone || result.Error == "" {
		return action
	}
	return Action{Kind: ActStop, Output: result.Error}
}

// walkSteps decides a releasing epic whose candidate passed at candidate. Each release step in order passes at an
// attempt after the last replan or is decided by stepAction from the head of the last step before it, and the judge
// follows the last step. A step passed before the last replan runs again, since the replan starts the steps over.
func walkSteps(run store.NodeRun, rows Rows, candidate string) Action {
	start := candidate
	since := store.LastReplan(rows.Releases)
	for i, step := range rows.Epic.ReleaseSteps {
		position := int64(i + 1)
		passed, ok := stepPassed(rows.Releases, position, since)
		if !ok {
			return stepAction(run, rows, position, step, start)
		}
		start = passed.Head
	}
	return judgeAction(run, rows, candidate)
}

// stepPassed returns the run that passed release step position at an attempt above since, the last replan, and false
// when the step has none: a step passed at or before a replan runs again.
func stepPassed(runs []store.ReleaseRun, position, since int64) (store.ReleaseRun, bool) {
	return firstMatch(runs, func(r store.ReleaseRun) bool {
		return r.Part == store.ReleasePartStep && r.Position == position && r.Passed && r.Attempt > since
	})
}

// stepAction decides release step position, which has not passed, from start. It stops on a step that failed at this
// attempt, and records a step whose work has ended (releaseWork). Otherwise it waits while that work runs, or starts it
// when it has none, unless the owner stopped the release at this attempt, is paused, or the first step's candidate is
// not yet held by the release reviewers (releaseReviewGate). A step that names a kind starts the first run of its check
// that is not stored, which is a rerun when an earlier run was lost at a restart.
func stepAction(run store.NodeRun, rows Rows, position int64, step store.EpicReleaseStep, start string) Action {
	failed, ok := firstMatch(rows.Releases, func(r store.ReleaseRun) bool {
		return r.Part == store.ReleasePartStep && r.Position == position && !r.Passed && r.Attempt == run.Attempt
	})
	if ok {
		return Action{Kind: ActStop, Output: stepStopOutput(rows, position, step, failed)}
	}
	items := []string{fmt.Sprintf("release %d", position), start}
	id, work, found := releaseWork(rows, run, position, step, items)
	if found {
		return work
	}
	if ownerStopped(rows, run.Attempt) {
		return Action{
			Kind: ActStop,
			Output: fmt.Sprintf(
				"release step %d (%s) did not start: the owner stopped the release",
				position, step.Step,
			),
		}
	}
	if rows.Epic.Paused {
		return Action{Kind: ActNone}
	}
	if position == 1 {
		if act, held := releaseReviewGate(run, rows, start); !held {
			return act
		}
	}
	return Action{Kind: ActStep, IDs: []string{id}, Items: items}
}

// stepStopOutput is the stop of release step position, whose step is step and whose failed run ended it. Its first line
// names the step by number and target, not by its text. Then come the steps whose passed run counts at this attempt, one
// line each with its number, target and undo, or `landed: none`. Then comes the failed run's reason. A cut from the end
// loses only the reason's output lines.
func stepStopOutput(rows Rows, position int64, step store.EpicReleaseStep, failed store.ReleaseRun) string {
	lines := []string{fmt.Sprintf("release step %d (target %s) failed:", position, step.Target)}
	since := store.LastReplan(rows.Releases)
	var landed []string
	for i, landedStep := range rows.Epic.ReleaseSteps {
		number := int64(i + 1)
		if _, ok := stepPassed(rows.Releases, number, since); ok {
			landed = append(
				landed,
				fmt.Sprintf("- step %d (target %s), undo: %s", number, landedStep.Target, landedStep.Undo),
			)
		}
	}
	if len(landed) == 0 {
		lines = append(lines, "landed: none")
	} else {
		lines = append(lines, "landed:")
		lines = append(lines, landed...)
	}
	if failed.Reason != "" {
		lines = append(lines, failed.Reason)
	}
	return strings.Join(lines, "\n")
}

// releaseWork decides the work of release step position, which names step, for the release run run. It returns the id
// the step's work starts under when none is stored, and whether any work is stored. A step that names a kind is decided
// by kindWork. Any other step runs as an agent step under its one id, which recordAction decides once it has ended.
func releaseWork(
	rows Rows, run store.NodeRun, position int64, step store.EpicReleaseStep, items []string,
) (string, Action, bool) {
	if step.Kind != "" {
		return kindWork(rows, run, position, step, items)
	}
	id := store.ReleaseStepWorkID(run, rows.Releases, position)
	row, found := firstMatch(rows.Steps, func(s store.StepRow) bool { return s.ID == id })
	if !found {
		return id, Action{}, false
	}
	return id, recordAction(row, items), true
}

// kindWork decides the work of release step position, which names a kind, as a walk over the runs of its check: the
// first run, then each rerun the run before it asks for. It returns the id of the first run that is not stored, with
// false, and otherwise the action of the run that decides the step, with true: none while that run is running, a record
// of it with items once it ended in any way but being lost at a restart. A run lost at a restart is never recorded as
// failed, so the walk goes on to the next run. A run lost just after a run that was lost too is compared by build: when
// both were lost while orreryd ran the same build, rerunning changes nothing, and the step stops instead. Nothing counts
// the reruns, and a run that ended any other way ends the walk.
func kindWork(
	rows Rows, run store.NodeRun, position int64, step store.EpicReleaseStep, items []string,
) (string, Action, bool) {
	var earlier store.NodeCheck
	for k := 0; ; k++ {
		id := store.ReleaseStepRunID(run, rows.Releases, position, k)
		check, found := checkByID(rows.Checks, id)
		switch {
		case !found:
			return id, Action{}, false
		case check.State == store.NodeRunning:
			return id, Action{Kind: ActNone}, true
		case check.NotRun != store.LostAtRestart:
			return id, Action{Kind: ActRecord, IDs: []string{id}, Items: items}, true
		case k > 0 && check.Build == earlier.Build:
			return id, kindLostStop(rows, position, step, earlier, check), true
		}
		earlier = check
	}
}

// kindLostStop is the stop of release step position, which names step, when its check was lost at a restart and so was
// its rerun, earlier and check, while orreryd ran the same build. Its output is stepStopOutput's, with a reason that names
// both checks and that build, and says rerunning changed nothing, so the planner decides what comes next.
func kindLostStop(rows Rows, position int64, step store.EpicReleaseStep, earlier, check store.NodeCheck) Action {
	reason := fmt.Sprintf(
		"check %s was lost at a restart while orreryd ran build %s, and its rerun, check %s, was lost at a restart while "+
			"orreryd ran the same build %s: rerunning changed nothing, so the release stops for the planner",
		earlier.ID,
		check.Build,
		check.ID,
		check.Build,
	)
	return Action{Kind: ActStop, Output: stepStopOutput(rows, position, step, store.ReleaseRun{Reason: reason})}
}

// ReleaseReviewsHeld rechecks a queued first step against the same approvals as
// the decision that queued it. No step details are needed to test approval.
func ReleaseReviewsHeld(run store.NodeRun, epic store.ChangeRow, releases []store.ReleaseRun, candidate string) bool {
	_, held := releaseReviewGate(run, Rows{Epic: epic, Releases: releases}, candidate)
	return held
}

// releaseReviewGate decides whether the release reviewers have held candidate, the candidate the first release step
// starts from. Each enabled reviewer of the release stage, in merged order, reviews candidate once at this attempt, as its
// step is started and recorded: a review that failed is decided by reviewRefused, and the next reviewer waits for the one
// before it. A reviewer with no review starts (ActStep), waits while its step runs, or is recorded once its step has
// ended. A review the release integrator's round carried to candidate, a passed review with the end
// store.ReleaseCarriedEnd, holds as any passed review does, so that reviewer starts no step. It holds when no release
// reviewer is enabled.
func releaseReviewGate(run store.NodeRun, rows Rows, candidate string) (Action, bool) {
	generation := store.ReleaseGeneration(rows.Releases, run.Attempt)
	enabled := reviewers.ForStage(rows.Epic.Reviewers, reviewers.StageRelease)
	for i, reviewer := range enabled {
		position := store.ReleaseReviewPosition(generation, int64(len(enabled)), int64(i+1))
		id := store.ReleaseReviewWorkID(run.ID, run.Attempt, generation, reviewer.Name)
		row, found := firstMatch(rows.Steps, func(s store.StepRow) bool { return s.ID == id })
		review, ok := firstMatch(rows.Releases, func(r store.ReleaseRun) bool {
			return r.Part == store.ReleasePartReview && r.Attempt == run.Attempt && r.Position == position
		})
		if ok {
			if !review.Approves(reviewer.Name, candidate) {
				if review.Step != reviewer.Name || review.Head != candidate {
					why := "release review does not match the reviewer and candidate"
					return Action{Kind: ActStop, Output: why}, false
				}
				return reviewRefused(rows, row, review, candidate), false
			}
			continue
		}
		items := []string{
			store.ReleasePartReview, candidate, reviewer.Name, strconv.FormatInt(position, 10),
		}
		if found {
			return recordAction(row, items), false
		}
		return Action{Kind: ActStep, IDs: []string{id}, Items: items}, false
	}
	return Action{}, true
}

// reviewRefused decides the release whose reviewer, whose step is row, recorded review failed for candidate. A reviewer
// that refused the candidate with findings (ReleaseRefusalClaims) sends the release back to planning as ActReplan: its
// output and reason are the review's reason, and its items name the epic's branch tip the candidate was made from as the
// replan's head. Every such refusal replans, even one of a candidate made from a tip an earlier replan already recorded:
// no rule stops a repeat, and the planner judges what the change is. Any other failed review stops it with its reason.
func reviewRefused(rows Rows, row store.StepRow, review store.ReleaseRun, candidate string) Action {
	tip, ok := CandidateTip(rows.Releases, candidate)
	if !ok || len(ReleaseRefusalClaims(row)) == 0 {
		return Action{Kind: ActStop, Output: review.Reason}
	}
	return Action{
		Kind: ActReplan, Output: review.Reason, Reason: review.Reason,
		Items: []string{store.ReleasePartReplan, tip},
	}
}

// CandidateTip returns the epic's branch tip that the latest passed candidate run whose head is candidate was made
// from, and false when no such run records one.
func CandidateTip(runs []store.ReleaseRun, candidate string) (string, bool) {
	for _, run := range slices.Backward(runs) {
		if run.Part == store.ReleasePartCandidate && run.Passed && run.Head == candidate {
			return run.Start, run.Start != ""
		}
	}
	return "", false
}

// ReleaseRefusalClaims returns the claim of each finding that the release reviewer whose step is row refused its
// candidate with, or nil when its step did not refuse it. A step refuses by ending gate_failed with findings.
func ReleaseRefusalClaims(row store.StepRow) []string {
	if row.End != reviewEndGateFailed {
		return nil
	}
	findings, ok := reviewFailedFindings(row.Result)
	if !ok {
		return nil
	}
	claims := make([]string, 0, len(findings))
	for _, finding := range findings {
		claims = append(claims, finding["claim"])
	}
	return claims
}

// judgeAction decides the judge after the last release step, from the candidate. A release whose every step names a kind
// has no judge: each step's postcondition was checked in code before its run passed, so it ends released at once.
// Otherwise it ends released when the judge of this attempt passed (releaseEnding), stops on one that failed, and
// otherwise starts the judge, waits while it runs, or records it. It stops without starting the judge when the owner
// stopped the release at this attempt.
func judgeAction(run store.NodeRun, rows Rows, candidate string) Action {
	steps := rows.Epic.ReleaseSteps
	if len(steps) > 0 && !slices.ContainsFunc(steps, func(step store.EpicReleaseStep) bool { return step.Kind == "" }) {
		// A shared receipt can arrive while this Change is held. Keep the
		// result without starting postconditions or landing through the hold.
		if ownerStopped(rows, run.Attempt) {
			return Action{Kind: ActStop, Output: "the owner stopped the release"}
		}
		if rows.Epic.Paused {
			return Action{Kind: ActNone}
		}
		return releaseEnding(run, rows, candidate, outcomeReleased)
	}
	judged, ok := firstMatch(rows.Releases, func(r store.ReleaseRun) bool {
		return r.Part == store.ReleasePartJudge && r.Attempt == run.Attempt
	})
	if ok {
		if judged.Passed {
			return releaseEnding(run, rows, candidate, outcomeReleased)
		}
		return Action{Kind: ActStop, Output: judged.Reason}
	}
	id := store.NodeWorkID(run.ID, run.Attempt, store.ReleasePartJudge)
	items := []string{store.ReleasePartJudge, candidate}
	if row, found := firstMatch(rows.Steps, func(s store.StepRow) bool { return s.ID == id }); found {
		return recordAction(row, items)
	}
	if ownerStopped(rows, run.Attempt) {
		return Action{Kind: ActStop, Output: "the judge did not start: the owner stopped the release"}
	}
	if rows.Epic.Paused {
		return Action{Kind: ActNone}
	}
	return Action{Kind: ActJudge, IDs: []string{id}, Items: items}
}

// recordAction returns none while the work of row runs, and records it with items once it has ended.
func recordAction(row store.StepRow, items []string) Action {
	if row.End == "" {
		return Action{Kind: ActNone}
	}
	return Action{Kind: ActRecord, IDs: []string{row.ID}, Items: items}
}

// firstMatch returns the first of items that matches, and whether one does.
func firstMatch[T any](items []T, match func(T) bool) (T, bool) {
	i := slices.IndexFunc(items, match)
	if i < 0 {
		var zero T
		return zero, false
	}
	return items[i], true
}
