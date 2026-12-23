package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// The kinds a try of a task can be, which its rung's row stores. RungAttempt is an implementer's try, RungOrchestrator
// the orchestrator's own writing try, and RungApproach a try the planner's change of approach started. A try's kind is
// stored, so what runs it is read from its row, never from its number. RungGap is the kind a rung ended as a gap is
// stored under by a climb an earlier release wrote.
const (
	RungAttempt      = "attempt"
	RungOrchestrator = "orchestrator"
	RungApproach     = "approach"
	RungGap          = "gap"
)

// The values of a rung's moved_by: the kind of failure that moved the task onto the rung. Rung 1 has none.
const (
	MovedByUnit         = "unit"
	MovedByFinding      = "finding"
	MovedByFailDecision = "fail_decision"
	MovedByCannotMeet   = "cannot_meet"
	MovedByFailTask     = "fail_task"
	MovedBySendBack     = "send_back"
)

// The outcomes a rung can end with. RungGapped is the outcome 'gap', the same word as the kind RungGap.
const (
	RungFailed   = "failed"
	RungAccepted = "accepted"
	RungGapped   = "gap"
)

// TaskGap is the status of a task that ended as a gap.
const TaskGap = "gap"

// heldParked is the Held of a build that parked for the planner or the owner to answer, the value build.HeldParked
// names. The store holds the value itself, since the build package imports the store.
const heldParked = "parked"

// The statuses of a task that is open, the only status a planner's fail_task acts on, and of a task that is accepted.
const (
	taskOpen = "open"
	taskDone = "done"
)

// RungMove is the failure that ends a try: MovedBy is the kind of failure, Cause its text, and Step the step it came
// from. Gate and Assertion are the review gate and the claim of the confirmed finding that ended the try, and are empty
// when no finding did. NeedsFiles are the files the failure named as needed beyond the task's owned list, which the
// task stores as its needs files. Tree and Signature are the tree the failed try ran against and the signature of its
// failure, which the try's outcome records, and are empty when the failure names none.
type RungMove struct {
	MovedBy, Cause, Gate, Assertion, Step, Tree, Signature string
	NeedsFiles                                             []string
}

// TaskRung is one rung of a task's ladder: its number, its kind, the failure that moved the task onto it, and when the
// rung was written. Outcome and Reason are the rung's outcome, and Ended when it was written. Outcome and Reason are
// empty and Ended is zero while the rung has no outcome. Tree and Signature are the tree and failure signature the
// rung's outcome records, empty while it has none. The failure fields are empty for rung 1.
type TaskRung struct {
	Rung      int64
	Kind      string
	MovedBy   string
	Cause     string
	Gate      string
	Assertion string
	Step      string
	Created   time.Time
	Outcome   string
	Reason    string
	Ended     time.Time
	Tree      string
	Signature string
}

// TryFailure is the failure that ended a try of a task, as the try's outcome stores it: MovedBy the kind of failure,
// Gate the review gate it failed at, and Step the step it came from. Each is empty when the failure names none.
type TryFailure struct {
	MovedBy, Gate, Step string
}

// TryFailureOf returns the failure that ended try rung of task seq of epic in its current generation, as EndTry stored it
// on the try's outcome. A try with no outcome, which has ended no failure, is the zero TryFailure with no error.
func (s *Store) TryFailureOf(ctx context.Context, epic string, seq, rung int64) (TryFailure, error) {
	row, err := sqlcgen.New(s.read).GetEpicTaskRungOutcome(ctx, sqlcgen.GetEpicTaskRungOutcomeParams{
		Epic: epic, Task: seq, Rung: rung,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return TryFailure{}, nil
	}
	if err != nil {
		return TryFailure{}, fmt.Errorf("read try %d of task %d of epic %s: %w", rung, seq, epic, err)
	}
	return TryFailure{MovedBy: row.MovedBy, Gate: row.Gate, Step: row.Step}, nil
}

// taskRungsOf returns the rungs each task holds, keyed by task, each task's in the rung order of rows. A task with no
// rung has no entry.
func taskRungsOf(rows []sqlcgen.ListEpicTaskRungsRow) map[int64][]TaskRung {
	out := map[int64][]TaskRung{}
	for _, row := range rows {
		out[row.Task] = append(out[row.Task], taskRungOf(row))
	}
	return out
}

// taskRungOf returns the rung a stored row holds, with its outcome when it has one.
func taskRungOf(row sqlcgen.ListEpicTaskRungsRow) TaskRung {
	rung := TaskRung{
		Rung: row.Rung, Kind: row.Kind, MovedBy: row.MovedBy, Cause: row.Cause, Gate: row.Gate,
		Assertion: row.Assertion, Step: row.Step, Created: time.Unix(row.Created, 0),
		Outcome: row.Outcome.String, Reason: row.Reason.String, Tree: row.Tree.String, Signature: row.Signature.String,
	}
	if row.Ended.Valid {
		rung.Ended = time.Unix(row.Ended.Int64, 0)
	}
	return rung
}

// RungOf returns the try a build is on: its Attempt, or 1 when Attempt is 0, since a build in red before its first
// attempt is on the first try.
func RungOf(build TaskBuild) int64 {
	if build.Attempt == 0 {
		return 1
	}
	return build.Attempt
}

// ClimbCause returns the cause a failure records: cause cut to TaskDecisionMax bytes when decided is true, as an
// orchestrator's decision that failed the task keeps it, and to TurnReasonMax bytes otherwise, as a failure of a unit
// keeps it. A longer cause keeps its head, the lines before the stream it quotes, and its end around a line that counts
// the bytes cut (cutKeepingEnd), so a gate's failure keeps the end of its output, where the failing lines are. The try the
// failure ends names the step the failure came from, whose checks keep the whole output.
func ClimbCause(cause string, decided bool) string {
	if decided {
		return cutKeepingEnd(cause, TaskDecisionMax)
	}
	return CapTurnText(cause)
}

// ClimbedBuild returns the build a task holds on rung after it climbs there from from, failed by failure. The build is
// on rung, in stage red when from was in red, with no stage when from had none, as a task that never started has, so it
// starts at red on a base of its own as a fresh task does, and in implement otherwise, and its failure is failure. Its
// rerun, no verdicts, held, step, revision, refs, green run and review are cleared, as are its gate and finding
// positions, its question and the orchestrator decisions carried out since it last parked or asked. Base, RedRun,
// Decisions, After and Guard are kept.
func ClimbedBuild(from TaskBuild, rung int64, failure string) TaskBuild {
	to := from
	to.Attempt = rung
	to.ClearGreenProofs()
	switch from.Stage {
	case "red", "":
		to.Stage = from.Stage
	default:
		to.Stage = "implement"
	}
	to.Rerun, to.NoVerdicts, to.Decided = 0, "", ""
	to.Held, to.Step, to.Revision, to.Refs, to.GreenRun, to.Review = "", "", "", "", "", ""
	to.GatePos, to.FindingPos, to.Question = 0, 0, 0
	to.Failure = failure
	return to
}

// CorrectTry records the failed observation and hands the retained workspace
// back to the same Engineer atomically. A restart sees either the original
// observation or the fresh attempt. No intervening decision owns this work.
func (s *Store) CorrectTry(ctx context.Context, epic string, seq int64, from, to TaskBuild,
	move RungMove, version *TaskVersionInput, at time.Time,
) error {
	if !knownMovedBy(move.MovedBy) || to.Attempt != RungOf(from)+1 {
		return fmt.Errorf("invalid correction of task %d of change %s", seq, epic)
	}
	return s.write(ctx, func(q *sqlcgen.Queries) error {
		if err := endTry(ctx, q, epic, seq, from, from, move, "", nil, at); err != nil {
			return err
		}
		return startTry(ctx, q, epic, seq, from, to, RungAttempt, version, nil, at)
	})
}

// EndTry ends the try of task seq of epic, RungOf(from), as failed, and stores to as the task's build, in one write, when
// the stored build is from. The failed try records move's Cause, Gate, Assertion, Step, Tree, Signature and MovedBy, the
// failure the next try starts from (StartTry). Its rung's row is written when none is, and an outcome already stored for
// the rung is left alone, so an orchestrator's decision on a try that already ended ends nothing more. move's NeedsFiles
// are stored as the task's needs files, so an end with none stores none. decision, when not nil, is appended to the
// epic's decisions, with its refused files stored by its id. When park is not empty, to is stored held parked, and the
// task parks for the planner as ParkClassTask, with park as its reason, kept on the task and not in the epic's park
// slot, in the same write. A move whose MovedBy is not a MovedBy value is an error that writes nothing. A task that is
// not open, or whose stored build is not from, is ErrTaskMoved and writes nothing.
func (s *Store) EndTry(
	ctx context.Context,
	epic string,
	seq int64,
	from, to TaskBuild,
	move RungMove,
	park string,
	decision *TaskDecision,
	at time.Time,
) error {
	if !knownMovedBy(move.MovedBy) {
		return fmt.Errorf("end try of task %d of epic %s: unknown moved_by %q", seq, epic, move.MovedBy)
	}
	if park != "" {
		to.Held = heldParked
	}
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		return endTry(ctx, queries, epic, seq, from, to, move, park, decision, at)
	})
}

// endTry writes what EndTry describes in the caller's write: the stored build moves from from to to, the try of
// RungOf(from) ends as failed, the needs files and the decision are stored, the open question from holds is overtaken
// when to does not hold it, and the task parks for the planner when park is not empty, kept on the task (parkTaskAs).
func endTry(
	ctx context.Context,
	queries *sqlcgen.Queries,
	epic string,
	seq int64,
	from, to TaskBuild,
	move RungMove,
	park string,
	decision *TaskDecision,
	at time.Time,
) error {
	if err := moveTask(ctx, queries, epic, seq, from, to); err != nil {
		return err
	}
	rung := RungOf(from)
	if err := insertTryRung(ctx, queries, epic, seq, rung, at); err != nil {
		return err
	}
	if _, err := queries.InsertEpicTaskRungOutcome(ctx, sqlcgen.InsertEpicTaskRungOutcomeParams{
		Epic: epic, Task: seq, Rung: rung, Outcome: RungFailed, Reason: move.Cause, Ended: at.Unix(),
		Tree: move.Tree, Signature: move.Signature, MovedBy: move.MovedBy, Gate: move.Gate,
		Assertion: move.Assertion, Step: move.Step,
	}); err != nil {
		return fmt.Errorf("insert outcome of rung %d of task %d of epic %s: %w", rung, seq, epic, err)
	}
	if err := setTaskNeedsFiles(ctx, queries, epic, seq, move.NeedsFiles); err != nil {
		return err
	}
	if to.Question != from.Question {
		if err := overtakeAsk(ctx, queries, epic, seq, from, fmt.Sprintf("it ended its try %d", rung), at); err != nil {
			return err
		}
	}
	if err := storeVersionAndDecision(ctx, queries, epic, seq, nil, decision, at); err != nil {
		return err
	}
	if park == "" {
		return nil
	}
	return parkTaskAs(ctx, queries, epic, seq, ParkClassTask, park, at)
}

// StartTry starts the next try of task seq of epic in one write, when the stored build is from. The try is the row of
// rung to.Attempt, which must be RungOf(from)+1, and it is written with kind as its kind, one of RungAttempt,
// RungOrchestrator and RungApproach, and with the moved_by, cause, gate and step that the try RungOf(from) ended with,
// as EndTry recorded them. to is stored as the task's build, and version and decision, when not nil, are stored as a
// try's start stores them: version as the task's next version, and decision appended to the epic's decisions with its
// refused files. A to.Attempt that is not RungOf(from)+1, a kind that is not one of those three, and a try that has not
// ended are errors that write nothing. A task that is not open, or whose stored build is not from, is ErrTaskMoved and
// writes nothing.
func (s *Store) StartTry(
	ctx context.Context,
	epic string,
	seq int64,
	from, to TaskBuild,
	kind string,
	version *TaskVersionInput,
	decision *TaskDecision,
	at time.Time,
) error {
	if !startableKind(kind) {
		return fmt.Errorf("start try of task %d of epic %s: kind %q is not attempt, orchestrator or approach",
			seq, epic, kind)
	}
	if want := RungOf(from) + 1; to.Attempt != want {
		return fmt.Errorf("start try of task %d of epic %s: build on try %d, want try %d", seq, epic, to.Attempt, want)
	}
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		return startTry(ctx, queries, epic, seq, from, to, kind, version, decision, at)
	})
}

// startTry writes what StartTry describes in the caller's write: the stored build moves from from to to, the row of
// to.Attempt is written from the failure the try of RungOf(from) ended with, the open question from holds is overtaken
// when to does not hold it, and version and decision are stored.
func startTry(
	ctx context.Context,
	queries *sqlcgen.Queries,
	epic string,
	seq int64,
	from, to TaskBuild,
	kind string,
	version *TaskVersionInput,
	decision *TaskDecision,
	at time.Time,
) error {
	if err := moveTask(ctx, queries, epic, seq, from, to); err != nil {
		return err
	}
	ended := RungOf(from)
	failure, err := queries.GetEpicTaskRungOutcome(ctx, sqlcgen.GetEpicTaskRungOutcomeParams{
		Epic: epic, Task: seq, Rung: ended,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("start try %d of task %d of epic %s: try %d has not ended", to.Attempt, seq, epic, ended)
	}
	if err != nil {
		return fmt.Errorf("read try %d of task %d of epic %s: %w", ended, seq, epic, err)
	}
	if _, err = queries.InsertEpicTaskRung(ctx, sqlcgen.InsertEpicTaskRungParams{
		Epic: epic, Task: seq, Rung: to.Attempt, Kind: kind, MovedBy: failure.MovedBy, Cause: failure.Reason,
		Gate: failure.Gate, Step: failure.Step, Created: at.Unix(),
	}); err != nil {
		return fmt.Errorf("insert rung %d of task %d of epic %s: %w", to.Attempt, seq, epic, err)
	}
	if to.Question != from.Question {
		how := fmt.Sprintf("it started its try %d", to.Attempt)
		err = overtakeAsk(ctx, queries, epic, seq, from, how, at)
		if err != nil {
			return err
		}
	}
	return storeVersionAndDecision(ctx, queries, epic, seq, version, decision, at)
}

// storeVersionAndDecision stores version, when not nil, as the task's next version, applied by decision's id, and
// decision, when not nil, as an epic decision with its refused files stored by its id, in the caller's write. It is the
// tail a try ends with (endTry) and a try starts with (startTry).
func storeVersionAndDecision(
	ctx context.Context,
	queries *sqlcgen.Queries,
	epic string,
	seq int64,
	version *TaskVersionInput,
	decision *TaskDecision,
	at time.Time,
) error {
	decisionID := ""
	if decision != nil {
		decisionID = decision.ID
	}
	var granted []string
	if version != nil {
		if err := appendTaskVersion(ctx, queries, epic, seq, decisionID, *version, at); err != nil {
			return err
		}
		granted = version.Files
	}
	var refusals TaskDecision
	if decision != nil {
		refusals = *decision
	}
	if err := storeRefusals(ctx, queries, epic, seq, refusals, granted, at); err != nil {
		return err
	}
	if decision == nil {
		return nil
	}
	_, err := appendDecision(ctx, queries, epic, decision.ID, decision.Text, 0, Maker{By: MakerOrreryd}, "", at)
	return err
}

// startableKind reports whether kind is a kind a try starts with: RungAttempt, RungOrchestrator or RungApproach. A try
// never starts as a gap: a task ends as one by fail_task.
func startableKind(kind string) bool {
	switch kind {
	case RungAttempt, RungOrchestrator, RungApproach:
		return true
	}
	return false
}

// insertTryRung writes, in the caller's write, the row of try rung of task seq as an attempt, when none is stored, with
// no failure that moved the task onto it. A task's first try has no row of its own, so the try it ends gets one here.
func insertTryRung(
	ctx context.Context, queries *sqlcgen.Queries, epic string, seq, rung int64, at time.Time,
) error {
	if _, err := queries.InsertEpicTaskRung(ctx, sqlcgen.InsertEpicTaskRungParams{
		Epic: epic, Task: seq, Rung: rung, Kind: RungAttempt, Created: at.Unix(),
	}); err != nil {
		return fmt.Errorf("insert rung %d of task %d of epic %s: %w", rung, seq, epic, err)
	}
	return nil
}

// knownMovedBy reports whether movedBy is one of the MovedBy values a try's failure records. A send_back is not a failure,
// so it is not among them: sentBackBuild and restartLadder move a task onto rung 1 without one.
func knownMovedBy(movedBy string) bool {
	switch movedBy {
	case MovedByUnit, MovedByFinding, MovedByFailDecision, MovedByCannotMeet, MovedByFailTask:
		return true
	default:
		return false
	}
}

// sentBackBuild returns the build a send_back of a task built from from stores: a fresh build on implement at attempt 1,
// built on base, with cause as its failure, so the next implementer's brief carries it. The orchestrator decisions the
// task's build carried stay counted, so a send_back does not reset the bound on them.
func sentBackBuild(from TaskBuild, base, cause string) TaskBuild {
	return TaskBuild{Stage: "implement", Base: base, Attempt: 1, Failure: cause, Decisions: from.Decisions}
}

// restartLadder moves task seq of epic to its next reopen generation and writes that generation's rung 1, moved by
// send_back for cause, in the caller's write. Nothing is deleted: the task's earlier rungs and their outcomes, with its
// earlier reviews and findings, stay stored under the generation they were written in, and every read and write of
// the build reads the task's current generation, so a later try writes the new ladder from rung 1 and the reopened
// build's reviews store at attempt 1 again. The decisions and versions that recorded the earlier tries are kept.
func restartLadder(
	ctx context.Context,
	queries *sqlcgen.Queries,
	epic string,
	seq int64,
	opening RungMove,
	at time.Time,
) error {
	err := queries.NextEpicTaskGeneration(ctx, sqlcgen.NextEpicTaskGenerationParams{Epic: epic, Seq: seq})
	if err != nil {
		return fmt.Errorf("move task %d of epic %s to its next generation: %w", seq, epic, err)
	}
	if _, err = queries.InsertEpicTaskRung(ctx, sqlcgen.InsertEpicTaskRungParams{
		Epic: epic, Task: seq, Rung: 1, Kind: RungAttempt, MovedBy: opening.MovedBy, Cause: opening.Cause,
		Step: opening.Step, Assertion: opening.Assertion, Created: at.Unix(),
	}); err != nil {
		return fmt.Errorf("insert rung 1 of task %d of epic %s: %w", seq, epic, err)
	}
	return nil
}

// endTaskAsGap ends task seq of epic as a gap on rung, the try it is on, in the caller's write: the rung's outcome is
// gap for cause, replacing a failed outcome the try already holds, the task's status is TaskGap, and the trigger
// `T<seq>-gap` (or the next free id) wakes the planner with `task T<seq> ended as a gap: <cause>`. The rung's row must be
// stored already.
func endTaskAsGap(
	ctx context.Context, queries *sqlcgen.Queries, epic string, seq, rung int64, cause string, at time.Time,
) error {
	if _, err := queries.SetEpicTaskRungGap(ctx, sqlcgen.SetEpicTaskRungGapParams{
		Epic: epic, Task: seq, Rung: rung, Reason: cause, Ended: at.Unix(),
	}); err != nil {
		return fmt.Errorf("insert outcome of rung %d of task %d of epic %s: %w", rung, seq, epic, err)
	}
	if err := setTaskStatus(ctx, queries, epic, seq, TaskGap); err != nil {
		return err
	}
	return insertClimbTrigger(ctx, queries, epic, fmt.Sprintf("T%d-gap", seq),
		fmt.Sprintf("task T%d ended as a gap: %s", seq, cause), at)
}

// insertClimbTrigger adds a pending trigger with cause to epic, in the caller's write, under id, or under the first of
// id-2, id-3 and so on that no trigger holds. A task a send_back reopened can end as a gap again, or lose the same
// dependency again, and its trigger under id is stored already, so the planner is woken under the next free id.
func insertClimbTrigger(
	ctx context.Context,
	queries *sqlcgen.Queries,
	epic, id, cause string,
	at time.Time,
) error {
	free, err := freeTriggerID(ctx, queries, epic, id)
	if err != nil {
		return err
	}
	return insertTrigger(ctx, queries, epic, free, cause, at)
}

// freeTriggerID returns id when epic holds no trigger under it in any state, and otherwise the first of id-2, id-3 and so
// on that it holds none under.
func freeTriggerID(ctx context.Context, queries *sqlcgen.Queries, epic, id string) (string, error) {
	free := id
	for n := 2; ; n++ {
		stored, err := queries.CountEpicTrigger(ctx, sqlcgen.CountEpicTriggerParams{Epic: epic, ID: free})
		if err != nil {
			return "", fmt.Errorf("read trigger %s of epic %s: %w", free, epic, err)
		}
		if stored == 0 {
			return free, nil
		}
		free = fmt.Sprintf("%s-%d", id, n)
	}
}

// acceptRung ends rung of task seq of epic as accepted, in the caller's write, when the task has a row for that rung.
// The outcome's ended time is the row's own created time. A task with no row for the rung writes nothing.
func acceptRung(ctx context.Context, queries *sqlcgen.Queries, epic string, seq, rung int64) error {
	rows, err := queries.ListEpicTaskRungs(ctx, epic)
	if err != nil {
		return fmt.Errorf("read rungs of epic %s: %w", epic, err)
	}
	for _, row := range rows {
		if row.Task != seq || row.Rung != rung {
			continue
		}
		if _, err = queries.InsertEpicTaskRungOutcome(ctx, sqlcgen.InsertEpicTaskRungOutcomeParams{
			Epic: epic, Task: seq, Rung: rung, Outcome: RungAccepted, Ended: row.Created,
		}); err != nil {
			return fmt.Errorf("insert accepted outcome of rung %d of task %d of epic %s: %w", rung, seq, epic, err)
		}
	}
	return nil
}
