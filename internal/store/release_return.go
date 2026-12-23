package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// ReturnCandidate gives a directly assigned Change back to its Engineer, in one write, after reviewer refused the
// integrated candidate for reason before anything was published. The Change moves from releasing to correcting, a replan
// release run cites the refusal, engineer starts, and the assignment reopens as the same work record: ClimbedBuild on
// its next try, with a rung that names the reviewer. Its original base, red receipts, generation, writer, scope and
// reviews are kept. No planner trigger, turn or tell is added. The release node run keeps its attempt until
// ResumeReplannedRelease moves it on.
//
// It returns false, and writes nothing, unless this is a refusal of a candidate that is still current
// and nothing else has a claim on what happens next (returnState.stands, returnContested). A repeat is therefore false.
// The caller vouches for the verdict itself, which can come from the release proof and so have no release run here.
func (s *Store) ReturnCandidate(
	ctx context.Context, epic string, release, engineer NodeRun, candidate, reviewer, reason string, at time.Time,
) (bool, error) {
	switch {
	case candidate == "" || strings.TrimSpace(reviewer) == "" || strings.TrimSpace(reason) == "":
		return false, fmt.Errorf("return candidate of change %s: name the candidate, its reviewer and the reason", epic)
	case engineer.Kind != EngineerRun || engineer.Task != 0 || engineer.Path == "" || engineer.ID == "":
		return false, fmt.Errorf("return candidate of change %s: node run %q does not own the assignment",
			epic, engineer.Path)
	}
	returned := false
	err := s.writeDB(ctx, func(db sqlcgen.DBTX) error {
		queries := sqlcgen.New(db)
		now, err := readReturn(ctx, queries, epic)
		if err != nil {
			return err
		}
		if ok, standsErr := now.stands(ctx, queries, release, engineer, candidate, reviewer); standsErr != nil || !ok {
			return standsErr
		}
		contested, err := returnContested(ctx, db, epic)
		if err != nil || contested {
			return err
		}
		returned = true
		return storeReturn(ctx, queries, now.tasks[0], engineer, ReleaseRun{
			Part: ReleasePartReplan, Attempt: release.Attempt, Step: replanStepName, Head: candidate,
			Evidence: reviewer, Reason: reason, At: at,
		})
	})
	if err != nil {
		return false, err
	}
	return returned, nil
}

// storeReturn writes the correction of task that replan cites, built by engineer, in the caller's write.
func storeReturn(
	ctx context.Context, queries *sqlcgen.Queries, task sqlcgen.EpicTask, engineer NodeRun, replan ReleaseRun,
) error {
	if _, err := queries.ReplanEpicRelease(ctx, sqlcgen.ReplanEpicReleaseParams{
		PhaseAt: replan.At.Unix(), ID: task.Epic,
	}); err != nil {
		return fmt.Errorf("move change %s to correcting: %w", task.Epic, err)
	}
	if err := recordRelease(ctx, queries, task.Epic, replan); err != nil {
		return err
	}
	if err := correctTask(ctx, queries, task, replan.Evidence, replan.Reason, replan.At); err != nil {
		return err
	}
	return insertNodeRuns(ctx, queries, task.Epic, []NodeRun{engineer}, replan.At)
}

// returnState is what a return is decided from, read under the writer.
type returnState struct {
	head    sqlcgen.Epic
	nodes   []NodeRun
	history []ReleaseRun
	tasks   []sqlcgen.EpicTask
}

func readReturn(ctx context.Context, queries *sqlcgen.Queries, epic string) (returnState, error) {
	var now returnState
	var err error
	if now.head, err = epicHead(ctx, queries, epic); err != nil {
		return now, err
	}
	if now.nodes, err = readNodeRuns(ctx, queries, epic); err != nil {
		return now, err
	}
	if now.history, err = readReleaseRuns(ctx, queries, epic); err != nil {
		return now, err
	}
	if now.tasks, err = queries.ListEpicTasks(ctx, epic); err != nil {
		return now, fmt.Errorf("list tasks of change %s: %w", epic, err)
	}
	return now, nil
}

// stands reports whether the Change, its release and its assignment are still as the refusal of candidate found them.
func (now *returnState) stands(
	ctx context.Context,
	q *sqlcgen.Queries,
	release, engineer NodeRun,
	candidate, reviewer string,
) (bool, error) {
	if !now.unheld() || now.head.Candidate != "" || !now.assigned() ||
		!releaseStands(now.nodes, release, engineer, candidate) {
		return false, nil
	}
	selection, err := now.currentSelection(release, candidate, reviewer)
	if err != nil || selection.Candidate == "" {
		return false, err
	}
	err = (shipmentReturn{}).unpublished(ctx, q, release, now.history, selection.CandidateAttempt, 1)
	if errors.Is(err, proof.ErrCheckRunning) {
		return false, nil
	}
	return err == nil, err
}

func (now *returnState) currentSelection(release NodeRun, candidate, reviewer string) (ReleaseSelection, error) {
	selection, err := ReleaseProofSelection(now.history, release.Attempt, release.Revision)
	if errors.Is(err, proof.ErrStale) {
		return ReleaseSelection{}, nil
	}
	if err != nil {
		return ReleaseSelection{}, err
	}
	// The adapter verified the integrator's exact prepare, round, parents,
	// gates and review. Never absorb upstream files into this Change's scope.
	if selection.Next != 1 || selection.Candidate != candidate || selection.Tip != now.head.StoredBase ||
		candidate != selection.Tip && !selection.IntegratorCommit {
		return ReleaseSelection{}, nil
	}
	if ok, soloErr := CanReturnSubmission(now.head.ID, now.history); soloErr != nil || !ok {
		return ReleaseSelection{}, soloErr
	}
	if approvedSince(now.history, release.Attempt, candidate, reviewer) {
		return ReleaseSelection{}, nil
	}
	return selection, nil
}

func approvedSince(history []ReleaseRun, attempt int64, candidate, reviewer string) bool {
	for _, run := range history {
		if run.Part == ReleasePartReview && run.Attempt == attempt && run.Step == reviewer &&
			run.Head == candidate && run.Passed {
			return true
		}
	}
	return false
}

// unheld reports whether the Change is releasing with no pause or park, and has neither landed nor been tagged.
func (now *returnState) unheld() bool {
	return now.head.Phase == PhaseReleasing && now.head.Paused == 0 && now.head.Parked == "" &&
		now.head.Landing == 0 && now.head.ReleaseTag == ""
}

// assigned reports whether the Change's one task is its direct assignment, done on the Change's original base and
// integrated by a batch that passed.
func (now *returnState) assigned() bool {
	if len(now.tasks) != 1 {
		return false
	}
	task := now.tasks[0]
	return task.Seq == 1 && task.Turn == 0 && task.Status == taskDone && task.Base != "" &&
		task.Base == now.head.Base && claimedPassed(now.nodes, task)
}

// releaseStands reports whether release is still the running release node run, nothing else of the Change runs or is
// parked, and engineer's path is unused. insertNodeRuns would leave a used path as it is and start no Engineer.
func releaseStands(nodes []NodeRun, release, engineer NodeRun, candidate string) bool {
	found := false
	for _, run := range nodes {
		if run.Path == engineer.Path {
			return false
		}
		if run.Path != release.Path {
			if run.State != NodeEnded {
				return false
			}
			continue
		}
		found = run.Kind == releaseKind && run.State == NodeRunning && run.ID == release.ID &&
			run.Attempt == release.Attempt && run.Round == release.Round && run.Mark == release.Mark &&
			run.Revision == release.Revision && (run.Revision == "" || run.Revision == candidate)
	}
	return found
}

// returnContested checks for outstanding decisions or work under the same write.
func returnContested(ctx context.Context, db sqlcgen.DBTX, epic string) (bool, error) {
	var contested bool
	err := db.QueryRowContext(ctx, `SELECT
    EXISTS (SELECT FROM epic_triggers WHERE epic=$1 AND state='pending')
 OR EXISTS (SELECT FROM epic_turns WHERE epic=$1 AND state='running')
 OR EXISTS (SELECT FROM planner_actions WHERE epic=$1 AND state='pending')
 OR EXISTS (SELECT FROM epic_questions WHERE epic=$1 AND state='open')
 OR EXISTS (SELECT FROM epic_waits WHERE epic=$1 AND state='standing')
 OR EXISTS (SELECT FROM epic_amendments WHERE epic=$1 AND state IN ('checking','capturing'))
 OR EXISTS (SELECT FROM epic_main_takes t LEFT JOIN epic_node_runs n ON n.epic=t.epic AND n.path=t.path
     WHERE t.epic=$1 AND (n.state IS NULL OR n.state<>'ended'))
 OR EXISTS (SELECT FROM steps WHERE epic=$1 AND end_value='')
 OR EXISTS (SELECT FROM epic_node_checks WHERE epic=$1 AND state='running')
 OR EXISTS (SELECT FROM evidence_runs WHERE epic=$1 AND state<>'ended')`, epic).Scan(&contested)
	if err != nil {
		return false, fmt.Errorf("read what competes with a correction of change %s: %w", epic, err)
	}
	return contested, nil
}

// correctTask reopens task, whose integrated work was refused, on its next try. Its batch claim is cleared so the next
// batch takes the corrected commit. A try that already ended accepted keeps that outcome, and the next rung still says
// why the work moved on.
func correctTask(
	ctx context.Context, queries *sqlcgen.Queries, task sqlcgen.EpicTask, reviewer, reason string, at time.Time,
) error {
	from, cause := buildOf(task), CapTurnText(reason)
	rung := RungOf(from)
	to := ClimbedBuild(from, rung+1, cause)
	to.Stage = stageImplement
	if err := setTaskStatus(ctx, queries, task.Epic, task.Seq, taskOpen); err != nil {
		return err
	}
	if err := moveTask(ctx, queries, task.Epic, task.Seq, from, to); err != nil {
		return err
	}
	if err := queries.ClearEpicTaskBatch(ctx, sqlcgen.ClearEpicTaskBatchParams{
		Epic: task.Epic, Seq: task.Seq,
	}); err != nil {
		return fmt.Errorf("clear batch of task %d of change %s: %w", task.Seq, task.Epic, err)
	}
	if err := insertTryRung(ctx, queries, task.Epic, task.Seq, rung, at); err != nil {
		return err
	}
	if _, err := queries.InsertEpicTaskRungOutcome(ctx, sqlcgen.InsertEpicTaskRungOutcomeParams{
		Epic: task.Epic, Task: task.Seq, Rung: rung, Outcome: RungFailed, Reason: cause, Ended: at.Unix(),
		MovedBy: MovedByFinding, Step: reviewer,
	}); err != nil {
		return fmt.Errorf("insert outcome of rung %d of task %d of change %s: %w", rung, task.Seq, task.Epic, err)
	}
	inserted, err := queries.InsertEpicTaskRung(ctx, sqlcgen.InsertEpicTaskRungParams{
		Epic: task.Epic, Task: task.Seq, Rung: to.Attempt, Kind: RungAttempt, MovedBy: MovedByFinding, Cause: cause,
		Step: reviewer, Created: at.Unix(),
	})
	if err == nil && inserted == 0 {
		err = errors.New("the rung is already stored")
	}
	if err != nil {
		return fmt.Errorf("insert rung %d of task %d of change %s: %w", to.Attempt, task.Seq, task.Epic, err)
	}
	return nil
}

// CanReturnSubmission restricts the review choice to an unpublished solo
// submission. A replan retires a solo selection. Only the Shipper may
// withdraw a group on behalf of the other Changes.
func CanReturnSubmission(change string, runs []ReleaseRun) (bool, error) {
	for _, run := range runs {
		switch run.Part {
		case ReleasePartStep, ReleasePartJudge, ReleasePartAfterRelease:
			return false, nil
		}
	}
	shipping, err := LastShipping(runs)
	if err != nil {
		return false, err
	}
	return shipping.State != ShippingSelected || len(shipping.Members) == 1 && shipping.Members[0] == change, nil
}

// SubmissionFinding is the outstanding release review, distinct from any
// task gate or subsequent failure. A send_back carries it into the next
// generation alongside the planner's own cause.
func (task ChangeTask) SubmissionFinding() string {
	_, finding := task.submissionReview()
	return finding
}

func (task ChangeTask) submissionReview() (step, finding string) {
	if !task.DirectAssignment() {
		return "", ""
	}
	for i := len(task.Rungs) - 1; i >= 0; i-- {
		rung := task.Rungs[i]
		if rung.Step == "" || rung.Gate != "" {
			continue
		}
		switch rung.MovedBy {
		case MovedByFinding:
			return rung.Step, rung.Cause
		case MovedBySendBack:
			return rung.Step, rung.Assertion
		}
	}
	return "", ""
}
