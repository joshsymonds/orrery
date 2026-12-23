package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// The kinds of planner action. Each is carried out by the control of the same name, with the action's fields as given.
// amend_evidence is AmendEvidence by the planner, whose action stays pending until its amendment is settled. wait is
// takeWait's standing wait. hand_over is handOver's hand of the planner park its epic holds to the owner. take_main
// records a request that the epic take origin's default branch (requestMainTake), which the interpreter carries out.
const (
	ActionRetryNode      = "retry_node"
	ActionRetryEpic      = "retry_epic"
	ActionFailTask       = "fail_task"
	ActionResumeRelease  = "resume_release"
	ActionCloseEpic      = "close_epic"
	ActionAmendEvidence  = "amend_evidence"
	ActionChangeApproach = "change_approach"
	ActionSendBack       = "send_back"
	ActionRerunReview    = "rerun_review"
	ActionReopenDesign   = "reopen_design"
	ActionSplit          = "split"
	ActionWait           = "wait"
	ActionHandOver       = "hand_over"
	// ActionReviseDependencies replaces all prerequisites of an unstarted task.
	ActionReviseDependencies = "revise_dependencies"

	// ActionRetryTask names a task and releases that task's park, as retryTask does.
	ActionRetryTask  = "retry_task"
	ActionTakeMain   = "take_main"
	ActionPlanReview = "request_plan_review"
)

// The states a planner action leaves its pending state in, once: taken, or refused. The state is stored as text, so
// the write that carries an action out compares against pending in its query.
const (
	actionTaken   = "taken"
	actionRefused = "refused"
)

// errActionSettled reports that an action is no longer pending, so the write that found it so changes nothing.
var errActionSettled = errors.New("action is not pending")

// EpicActionInput is one action of a planner return: its kind, the node, task, close kind, replacing epic, Requirement,
// evidence item, deliverable and reviewer it names where its kind uses them, the descendants a split names, and the
// planner's reason.
type EpicActionInput struct {
	Kind        string
	Node        string
	Task        int64
	Close       string
	By          string
	Requirement string
	Item        evidence.Item
	Deliverable string
	Files       []string
	Remove      []string
	Reviewer    string
	Split       []SplitTask
	DependsOn   []int64
	Dependents  []SplitDependent
	Reason      string
	Wait        WaitSpec
}

// SplitTask is one task a split action gives in place of the task it splits: its title and deliverable, the files it
// touches, the test files it changes, the Requirements it claims and contributes to, its gate and its evidence item.
type SplitTask struct {
	Writer             string          `json:"writer"`
	WriterReason       string          `json:"writerReason"`
	AdditionalEvidence []evidence.Item `json:"additionalEvidence"`
	Title              string          `json:"title"`
	Deliverable        string          `json:"deliverable"`
	Files              []string        `json:"files"`
	TestChanges        []string        `json:"testChanges"`
	Claims             []string        `json:"claims"`
	Contributes        []string        `json:"contributes"`
	Gate               string          `json:"gate"`
	Evidence           evidence.Item   `json:"evidence"`
}

// PlannerAction is a stored action of a planner turn: the epic and turn that returned it, its 1-based position in the
// return, and its fields.
type PlannerAction struct {
	Epic     string
	Turn     int64
	Position int64
	before   map[int64]priorEdges
	EpicActionInput
}

// plannerActionKey identifies a planner action by its epic, turn and position.
type plannerActionKey struct {
	epic           string
	turn, position int64
}

// PendingActions returns the pending actions of every epic, ordered by epic, then turn, then position. A wait action
// carries the spec its turn stored for it.
func (s *Store) PendingActions(ctx context.Context) ([]PlannerAction, error) {
	rows, err := sqlcgen.New(s.read).ListPendingPlannerActions(ctx)
	if err != nil {
		return nil, fmt.Errorf("list pending planner actions: %w", err)
	}
	waits, err := sqlcgen.New(s.read).ListPendingPlannerActionWaits(ctx)
	if err != nil {
		return nil, fmt.Errorf("list pending planner action waits: %w", err)
	}
	specs := make(map[plannerActionKey]WaitSpec, len(waits))
	for _, wait := range waits {
		spec, specErr := plannerWaitOf(wait)
		if specErr != nil {
			return nil, specErr
		}
		specs[plannerActionKey{wait.Epic, wait.Turn, wait.Position}] = spec
	}
	return convertInOrder(rows, func(row sqlcgen.PlannerAction) (PlannerAction, error) {
		action, actionErr := plannerActionOf(row)
		if actionErr != nil {
			return PlannerAction{}, actionErr
		}
		action.Wait = specs[plannerActionKey{row.Epic, row.Turn, row.Position}]
		return action, nil
	})
}

// plannerActionOf returns the action a stored row holds.
func plannerActionOf(row sqlcgen.PlannerAction) (PlannerAction, error) {
	item, err := decodeItem(row.Item)
	if err != nil {
		return PlannerAction{}, fmt.Errorf("item of action %d of turn %d of epic %s: %w",
			row.Position, row.Turn, row.Epic, err)
	}
	files, err := decodeList[string](row.Files)
	if err != nil {
		return PlannerAction{}, fmt.Errorf("files of action %d of turn %d of epic %s: %w",
			row.Position, row.Turn, row.Epic, err)
	}
	remove, err := decodeList[string](row.RemoveFiles)
	if err != nil {
		return PlannerAction{}, fmt.Errorf("remove files of action %d of turn %d of epic %s: %w",
			row.Position, row.Turn, row.Epic, err)
	}
	edit, err := decodeTaskAction(row.SplitTasks)
	if err != nil {
		return PlannerAction{}, fmt.Errorf("split tasks of action %d of turn %d of epic %s: %w",
			row.Position, row.Turn, row.Epic, err)
	}
	return PlannerAction{
		Epic: row.Epic, Turn: row.Turn, Position: row.Position, before: edit.Before,
		EpicActionInput: EpicActionInput{
			Kind: row.Kind, Node: row.Node, Task: row.Task, Close: row.CloseKind, By: row.ByEpic,
			Requirement: row.Requirement, Item: item, Deliverable: row.Deliverable, Files: files, Remove: remove,
			Reviewer: row.Reviewer, Split: edit.Tasks, Reason: row.Reason,
			DependsOn: edit.DependsOn, Dependents: edit.Dependents,
		},
	}, nil
}

// CarryOutAction carries out action, a pending planner action, and returns the ids of the steps the runner must stop.
// The control of its kind runs with the action's fields as given, in one write that also marks the action taken and
// appends an epic decision naming the action and holding its reason. retry_node is RetryNode, retry_epic is RetryEpic,
// fail_task ends the open task as a gap on its current try with the reason as the cause, as failPlannedTask does,
// resume_release is the planner's resume of a stopped release, close_epic is CloseEpic by the planner, change_approach
// stores the task's change-of-approach version from the action's deliverable and evidence item and starts the task's
// next try, as changeApproach does, send_back reopens the task at implement on rung 1 with the reason as its failure,
// as sendBack does, rerun_review records a rerun of the epic's review for the action's reviewer, as rerunReview does,
// reopen_design adds the design
// task that revises the action's task, as reopenDesign does, which also replans a stopped release, split divides the
// action's task into its descendants, as splitTask does, and hand_over hands the planner park its epic holds to the
// owner, as handOver does. retry_task releases the park of the task it names, as retryTask does. wait stores the epic's
// standing wait as takeWait does. revise_dependencies and split with dependents preserve an independent wait.
// Other actions end that wait. A fail_task, send_back, change_approach or split also clears its task's park.
//
// A close returns the step of the turn it ended and each step of the epic with no end. A fail_task, a send_back, a
// change_approach and a split return the open steps of the task they move. Every other action returns none.
//
// amend_evidence is not carried out in this write. Its amendment starts checking, as AmendEvidence starts one by the
// planner, and the action stays pending until SettleAmendment takes or refuses it with its amendment; while it is pending
// with its amendment stored, carrying it out again changes nothing. A refusal of the amendment at its start is recorded
// as any refusal is.
//
// A RefusalError from the control writes nothing of the control, and an action on a closed epic is refused the same way.
// A second write then marks the action refused, appends a decision holding the refusal and the reason, and adds a pending
// trigger whose cause names the action and the refusal, so the planner takes another turn, however many of its actions
// were refused before. A refused action returns no
// steps and no error. Any other error is returned with nothing written, so the action stays pending for the next pass.
// An action that is not pending changes nothing.
func (s *Store) CarryOutAction(ctx context.Context, action PlannerAction, at time.Time) ([]string, error) {
	if action.Kind == ActionAmendEvidence {
		return nil, s.startPlannedAmendment(ctx, action, at)
	}
	var stop []string
	err := s.write(ctx, func(queries *sqlcgen.Queries) error {
		var err error
		stop, err = takeAction(ctx, queries, action, at)
		return err
	})
	var refusal RefusalError
	switch {
	case err == nil:
		return stop, nil
	case errors.Is(err, errActionSettled):
		return nil, nil
	case errors.As(err, &refusal):
		return nil, s.refuse(ctx, action, refusal, at)
	default:
		return nil, err
	}
}

// refuse records the refusal of action in one write. An action that is no longer pending is left as it is.
func (s *Store) refuse(ctx context.Context, action PlannerAction, refusal RefusalError, at time.Time) error {
	err := s.write(ctx, func(queries *sqlcgen.Queries) error {
		return refuseAction(ctx, queries, action, refusal, at)
	})
	if errors.Is(err, errActionSettled) {
		return nil
	}
	return err
}

// takeAction carries out action in the caller's write, as CarryOutAction describes, and returns the steps to stop. The
// epic head is read before the control runs, so the park the action answers is the one the epic held when it was taken.
// The action is marked taken in the same write, so an action that is not pending is errActionSettled. An action on a
// closed epic is a RefusalError. So is a retry_epic, send_back or reopen_design action on an epic whose release its owner
// stopped (refuseOwnerStop). So is a retry_node or retry_epic action on an epic whose park the owner holds: only the owner
// retries such a park, so the park, its class and its question stay as they are. A stopped release is not such a park: its
// retry_epic replans it, whatever the class of its park (retryStoppedRelease). A refusal leaves any wait standing.
// A carried-out action that answers a planner park also ends that park in the same write (endAnsweredPark).
func takeAction(ctx context.Context, queries *sqlcgen.Queries, action PlannerAction, at time.Time) ([]string, error) {
	head, err := epicHead(ctx, queries, action.Epic)
	if err != nil {
		return nil, err
	}
	park, answersTaskPark, err := answeredPark(ctx, queries, action, head)
	if err != nil {
		return nil, err
	}
	err = setActionState(ctx, queries, action, actionTaken, "", park)
	if err != nil {
		return nil, err
	}
	if IsClosedPhase(head.Phase) {
		return nil, RefusalError(fmt.Sprintf("epic %s is closed", action.Epic))
	}
	if refusal := refuseOwnerStop(ctx, queries, action, head); refusal != nil {
		return nil, refusal
	}
	retries := action.Kind == ActionRetryNode || (action.Kind == ActionRetryEpic && head.Phase != PhaseStopped)
	if retries && head.Parked != "" && ParkClass(head.ParkClass).HeldFromPlanner() {
		return nil, RefusalError(fmt.Sprintf(
			"epic %s holds a %s park, which its park question answers; the planner does not retry it: the answer "+
				"retry to that question, the steerer's or the owner's, reruns it, and an action that does not retry "+
				"the park, such as send_back, fail_task or amend_evidence, is carried out",
			action.Epic,
			head.ParkClass,
		))
	}
	stop, err := carryOutAction(ctx, queries, action, head, at)
	if err != nil {
		return nil, err
	}
	err = endAnsweredPark(ctx, queries, action, head, answersTaskPark)
	if err != nil {
		return nil, err
	}
	text := fmt.Sprintf("planner %s: %s", actionSummary(action), action.Reason)
	if _, err = appendDecision(
		ctx,
		queries,
		action.Epic,
		actionDecisionID(action),
		text,
		0,
		Maker{By: MakerOrreryd},
		"",
		at,
	); err != nil {
		return nil, err
	}
	return stop, nil
}

// answeredPark returns the park action answers (actionPark) and whether that park is the one the task action names holds
// (heldTaskPark). takeAction reads both before the control runs, since a control that moves a task on clears its park.
func answeredPark(
	ctx context.Context, queries *sqlcgen.Queries, action PlannerAction, head sqlcgen.Epic,
) (int64, bool, error) {
	park, err := actionPark(ctx, queries, action, head)
	if err != nil {
		return 0, false, err
	}
	_, answersTaskPark, err := heldTaskPark(ctx, queries, action.Epic, action.Task)
	return park, answersTaskPark, err
}

// endAnsweredPark ends, in the caller's write, the planner park that head held when action was taken, once the action is
// carried out: the action answers that park (actionPark), so a change_approach, split, fail_task, send_back or any other
// action the planner returns for it settles it, as retry_epic does, and the epic's work runs again. A wait keeps the park
// standing and a hand_over has handed it to the owner, so neither ends it. A park the owner holds (a question class) is
// left with its question, and an epic that held no park is left as it is. An action that names a parked task answers that
// task's park, not the epic's (actionPark), and its control clears the task's park, so answersTaskPark leaves the epic's
// park slot as it is.
func endAnsweredPark(
	ctx context.Context, queries *sqlcgen.Queries, action PlannerAction, head sqlcgen.Epic, answersTaskPark bool,
) error {
	if answersTaskPark || head.Parked == "" || ParkClass(head.ParkClass).HeldFromPlanner() {
		return nil
	}
	if action.Kind == ActionWait || action.Kind == ActionHandOver || PreservesPark(action.Kind) {
		return nil
	}
	return endPark(ctx, queries, action.Epic)
}

// refuseOwnerStop returns the RefusalError of a retry_epic, send_back or reopen_design action on an epic whose release its
// owner stopped (ownerStoppedRelease): only the owner retries such a release, so the planner's action is refused and names
// the owner. It returns nil for any other action, and for an epic whose release the owner did not stop.
func refuseOwnerStop(ctx context.Context, queries *sqlcgen.Queries, action PlannerAction, head sqlcgen.Epic) error {
	if !slices.Contains([]string{ActionRetryEpic, ActionSendBack, ActionReopenDesign}, action.Kind) {
		return nil
	}
	owned, err := ownerStoppedRelease(ctx, queries, head)
	if err != nil || !owned {
		return err
	}
	return RefusalError(fmt.Sprintf("epic %s: its owner stopped the release; only the owner retries it", action.Epic))
}

// sendBack sends the task action names back to implement in the caller's write, as CarryOutAction describes. The task may
// be open, done or ended as a gap, from any rung. A split task is a RefusalError. It is refused while an integrate run
// that claims it or composes it has
// not ended, running or parked, and on an epic in an ended phase other than stopped with a parked release run, and writes
// nothing then. An epic in phase stopped with a parked release run is not refused as ended: its release is replanned in the
// same write, as retryStoppedRelease does (replanStoppedRelease). Otherwise the task is reopened: its status is open
// and its build is a fresh build on implement at attempt 1, built on the stored base, with the action's reason as its
// failure (sentBackBuild). Its batch claim is cleared, so the next batch claims it once it is done again. The epic's
// candidate is cleared too, unless the task's claiming batch passed with the task in it: then the stored base holds the
// task's commit, and the candidate holds no commit of the task that the base lacks. Otherwise the candidate may hold the
// task's commit, and a batch composes the work that remains from the stored base. The task moves to its next reopen
// generation and its ladder restarts at that generation's rung 1, moved by send_back (restartLadder), and a version of
// source send_back records the reopen (insertSendBackVersion). Nothing of the task's history is deleted: its earlier
// reviews, findings, rungs and rung outcomes stay stored under their generation. It returns the ids of the task's steps with no end, as failPlannedTask does, so the runner
// stops a unit still running on the task.
func sendBack(ctx context.Context, queries *sqlcgen.Queries, action PlannerAction, at time.Time) ([]string, error) {
	task, err := queries.GetEpicTask(ctx, sqlcgen.GetEpicTaskParams{Epic: action.Epic, Seq: action.Task})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, RefusalError(fmt.Sprintf("task %d of epic %s does not exist", action.Task, action.Epic))
	}
	if err != nil {
		return nil, fmt.Errorf("read task %d of epic %s: %w", action.Task, action.Epic, err)
	}
	if task.Status == TaskSplit {
		return nil, RefusalError(fmt.Sprintf(
			"task %d of epic %s was split into its descendants", action.Task, action.Epic))
	}
	head, err := epicHead(ctx, queries, action.Epic)
	if err != nil {
		return nil, err
	}
	release, stopped, err := sendBackRelease(ctx, queries, action, head)
	if err != nil {
		return nil, err
	}
	runs, err := readNodeRuns(ctx, queries, action.Epic)
	if err != nil {
		return nil, err
	}
	if path := runningBatchOf(runs, task); path != "" {
		return nil, RefusalError(fmt.Sprintf(
			"task %d of epic %s is in integrate run %s, which has not ended", action.Task, action.Epic, path))
	}
	inBase := claimedPassed(runs, task)
	err = reopenTask(ctx, queries, action.Epic, task, head.StoredBase, action.Reason, actionDecisionID(action), at)
	if err != nil {
		return nil, err
	}
	if !inBase && head.Candidate != "" {
		err = queries.SetEpicCandidate(ctx, sqlcgen.SetEpicCandidateParams{Candidate: "", ID: action.Epic})
		if err != nil {
			return nil, fmt.Errorf("clear candidate of epic %s: %w", action.Epic, err)
		}
	}
	if stopped {
		if replanErr := replanStoppedRelease(ctx, queries, action.Epic, release, at); replanErr != nil {
			return nil, replanErr
		}
	}
	return openTaskSteps(ctx, queries, action.Epic, action.Task)
}

// sendBackRelease returns the parked release run of head that a send_back of action replans, and true when head is in
// phase stopped and holds one. An epic in an ended phase other than that stop is a RefusalError, and nothing is read or
// written for it.
func sendBackRelease(
	ctx context.Context, queries *sqlcgen.Queries, action PlannerAction, head sqlcgen.Epic,
) (NodeRun, bool, error) {
	release, stopped, err := parkedStoppedRelease(ctx, queries, head)
	if err != nil {
		return NodeRun{}, false, err
	}
	if EndedPhase(head.Phase) && !stopped {
		return NodeRun{}, false, RefusalError(fmt.Sprintf("epic %s is %s, an ended phase", action.Epic, head.Phase))
	}
	return release, stopped, nil
}

// reopenedHow says how a reopen moved its task on, for the question it overtakes (overtakeAsk).
const reopenedHow = "it was reopened at implement on rung 1"

// reopenTask reopens the done task a send_back or a batch that left it out names, in the caller's write. Its status is
// open and its build is a fresh build on implement at attempt 1, built on base, with reason as its failure
// (sentBackBuild). A commission instead recaptures its original comparison before implementation.
// Its batch claim is cleared, its ladder restarts at rung 1 moved by send_back (restartLadder), and a
// version of source send_back records the reopen as decision and reason (insertSendBackVersion). An orchestrator's
// question the old build held, still open, is overtaken as `T<seq> moved on without its answer: it was reopened at
// implement on rung 1`, since the fresh build waits on no answer (overtakeAsk). The epic's candidate is left to the
// caller.
func reopenTask(
	ctx context.Context,
	queries *sqlcgen.Queries,
	epic string,
	task sqlcgen.EpicTask,
	base, reason, decision string,
	at time.Time,
) error {
	from := buildOf(task)
	cause := CapTurnText(reason)
	if err := setTaskStatus(ctx, queries, epic, task.Seq, taskOpen); err != nil {
		return err
	}
	next := sentBackBuild(from, base, cause)
	opening := RungMove{MovedBy: MovedBySendBack, Cause: cause}
	how := reopenedHow
	work := ChangeTask{Seq: task.Seq, Turn: task.Turn}
	if work.DirectAssignment() {
		rows, readErr := queries.ListEpicTaskRungs(ctx, epic)
		if readErr != nil {
			return fmt.Errorf("read submission of %s: %w", epic, readErr)
		}
		work.Rungs = taskRungsOf(rows)[task.Seq]
		opening.Step, opening.Assertion = work.submissionReview()
		if from.Base != "" {
			// A fresh generation must earn its own receipts, still against
			// the original agreement. The checkout retains the submission.
			next.Base, next.Stage = from.Base, evidence.PhaseRed
			how = "it was reopened for baseline capture on rung 1"
		}
	}
	if err := moveTask(ctx, queries, epic, task.Seq, from, next); err != nil {
		return err
	}
	if err := overtakeAsk(ctx, queries, epic, task.Seq, from, how, at); err != nil {
		return err
	}
	if err := queries.ClearEpicTaskBatch(ctx, sqlcgen.ClearEpicTaskBatchParams{Epic: epic, Seq: task.Seq}); err != nil {
		return fmt.Errorf("clear batch of task %d of epic %s: %w", task.Seq, epic, err)
	}
	if err := restartLadder(ctx, queries, epic, task.Seq, opening, at); err != nil {
		return err
	}
	return insertSendBackVersion(ctx, queries, epic, task.Seq, decision, reason, at)
}

// movesTaskOn reports whether an action of kind moves the task it names on, so that its control clears the task's park in
// the same write. A fail_task, send_back, change_approach or split answers a parked task's park by moving the task on,
// and a task that is moved on holds no park.
func movesTaskOn(kind string) bool {
	return slices.Contains([]string{ActionFailTask, ActionSendBack, ActionChangeApproach, ActionSplit}, kind)
}

// clearMovedTaskPark clears the park of the task action names when action moves that task on (movesTaskOn), in the
// caller's write.
func clearMovedTaskPark(ctx context.Context, queries *sqlcgen.Queries, action PlannerAction) error {
	if !movesTaskOn(action.Kind) {
		return nil
	}
	return clearTaskPark(ctx, queries, action.Epic, action.Task)
}

// carryOutAction runs the control of action's kind in the caller's write, with the action's fields as given, and returns
// the steps the runner must stop. The park of the task action names is cleared first for an action that moves the task on
// (clearMovedTaskPark), in the same write as its control, so a refused control rolls the clear back with it.
func carryOutAction(
	ctx context.Context, queries *sqlcgen.Queries, action PlannerAction, head sqlcgen.Epic, at time.Time,
) ([]string, error) {
	if err := recheckDependencyEdit(ctx, queries, head, action); err != nil {
		return nil, err
	}
	if err := endWaitOfAction(ctx, queries, action, at); err != nil {
		return nil, err
	}
	if err := clearMovedTaskPark(ctx, queries, action); err != nil {
		return nil, err
	}
	return runControl(ctx, queries, action, at)
}

// runControl runs the control of action's kind in the caller's write, as carryOutAction describes, and returns the steps
// the runner must stop.
func runControl(
	ctx context.Context, queries *sqlcgen.Queries, action PlannerAction, at time.Time,
) ([]string, error) {
	switch action.Kind {
	case ActionRetryNode:
		retry := retryOf{by: "the planner's retry_node", at: at}
		return nil, rerunNodeIn(ctx, queries, action.Epic, action.Node, retry)
	case ActionRetryEpic:
		return nil, retryEpicIn(ctx, queries, action.Epic, at)
	case ActionRetryTask:
		return nil, retryTask(ctx, queries, action)
	case ActionFailTask:
		return failPlannedTask(ctx, queries, action, at)
	case ActionResumeRelease:
		return nil, resumeReleaseByPlanner(ctx, queries, action.Epic, at)
	case ActionCloseEpic:
		return closePlannedEpic(ctx, queries, action, at)
	case ActionChangeApproach:
		return changeApproach(ctx, queries, action, at)
	case ActionSendBack:
		return sendBack(ctx, queries, action, at)
	case ActionRerunReview:
		return nil, rerunReview(ctx, queries, action, at)
	case ActionReopenDesign:
		return nil, reopenDesign(ctx, queries, action, at)
	}
	return runPlanningControl(ctx, queries, action, at)
}

func runPlanningControl(
	ctx context.Context,
	queries *sqlcgen.Queries,
	action PlannerAction,
	at time.Time,
) ([]string, error) {
	switch action.Kind {
	case ActionReviseDependencies:
		group := action.before[action.Task].IntegrationGroup
		return nil, writeDependencies(ctx, queries, action.Epic, action.Task, group, action.DependsOn)
	case ActionSplit:
		return splitTask(ctx, queries, action, at)
	case ActionHandOver:
		return nil, handOver(ctx, queries, action, at)
	case ActionWait:
		return nil, takeWait(ctx, queries, action, at)
	case ActionPlanReview:
		return nil, requestPlanReview(ctx, queries, action, at)
	case ActionTakeMain:
		_, err := requestMainTake(ctx, queries, action.Epic, at)
		return nil, err
	}
	return nil, RefusalError(fmt.Sprintf("%q is not a planner action", action.Kind))
}

// retryTask releases the park of the task action names, in the caller's write. The task's build stays held parked, so its
// own Decide releases the hold on its next pass, and nothing else of the epic or of its other tasks changes. A task that
// does not exist, or holds no park, is refused by retryTaskRefusal, and writes nothing.
func retryTask(ctx context.Context, queries *sqlcgen.Queries, action PlannerAction) error {
	task, err := queries.GetEpicTask(ctx, sqlcgen.GetEpicTaskParams{Epic: action.Epic, Seq: action.Task})
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return retryTaskRefusal(ctx, queries, action, "does not exist")
	case err != nil:
		return fmt.Errorf("read task %d of epic %s: %w", action.Task, action.Epic, err)
	case task.ParkClass != "":
		return clearTaskPark(ctx, queries, action.Epic, action.Task)
	}
	return retryTaskRefusal(ctx, queries, action, "is not parked")
}

// retryTaskRefusal returns the RefusalError of a retry_task that names a task which state says does not exist or is not
// parked. The refusal names the epic's parked tasks, or says none is parked.
func retryTaskRefusal(ctx context.Context, queries *sqlcgen.Queries, action PlannerAction, state string) error {
	parked, err := parkedTasksOf(ctx, queries, action.Epic)
	if err != nil {
		return err
	}
	return RefusalError(fmt.Sprintf("task %d of epic %s %s; %s", action.Task, action.Epic, state, parkedClause(parked)))
}

// taskFailed is the status of a task whose build failed. A reopen refuses a failed task, as it refuses a gap.
const taskFailed = "failed"

// reopenDesign adds the design task that revises the design task action names, in the caller's write, as CarryOutAction
// describes. The new task is open with the next seq, of kind design, revising the reopened task, and planned on the
// action's turn. Its title is Revise T<n>: and the reopened task's title, its deliverable is the action's, and it copies
// the files, gate, test changes and evidence item of the reopened task's current version. It has no depends_on. The
// reopened task is not written, so it keeps its status and history. A task that does not exist, a task that is not a
// design task, and a task that has failed, ended as a gap or been split are RefusalErrors, and write nothing. On an epic in
// phase stopped that holds a parked release run, the release is replanned in the same write, as retryStoppedRelease does
// (replanStoppedRelease).
func reopenDesign(ctx context.Context, queries *sqlcgen.Queries, action PlannerAction, at time.Time) error {
	stored, err := queries.GetEpicTask(ctx, sqlcgen.GetEpicTaskParams{Epic: action.Epic, Seq: action.Task})
	if errors.Is(err, sql.ErrNoRows) {
		return RefusalError(fmt.Sprintf("task %d of epic %s does not exist", action.Task, action.Epic))
	}
	if err != nil {
		return fmt.Errorf("read task %d of epic %s: %w", action.Task, action.Epic, err)
	}
	if stored.Kind != TaskKindDesign {
		return RefusalError(fmt.Sprintf("task %d of epic %s is not a design task", action.Task, action.Epic))
	}
	switch stored.Status {
	case taskFailed:
		return RefusalError(fmt.Sprintf("task %d of epic %s has failed", action.Task, action.Epic))
	case TaskGap:
		return RefusalError(fmt.Sprintf("task %d of epic %s ended as a gap", action.Task, action.Epic))
	case TaskSplit:
		return RefusalError(fmt.Sprintf("task %d of epic %s was split into its descendants", action.Task, action.Epic))
	}
	spec, err := currentSpecOf(ctx, queries, action.Epic, stored)
	if err != nil {
		return err
	}
	highest, err := queries.MaxEpicTaskSeq(ctx, action.Epic)
	if err != nil {
		return fmt.Errorf("read task count of epic %s: %w", action.Epic, err)
	}
	seq := highest + 1
	item, err := encodeItem(spec.Evidence)
	if err != nil {
		return fmt.Errorf("evidence of task %d of epic %s: %w", seq, action.Epic, err)
	}
	if err = queries.InsertEpicTask(ctx, sqlcgen.InsertEpicTaskParams{
		Epic: action.Epic, Seq: seq, Turn: action.Turn, Title: fmt.Sprintf("Revise T%d: %s", action.Task, stored.Title),
		Writer: spec.Writer, WriterReason: spec.WriterReason, AdditionalEvidence: stored.AdditionalEvidence,
		Deliverable: action.Deliverable, Gate: spec.Gate, Evidence: item, Kind: TaskKindDesign, Revises: action.Task,
	}); err != nil {
		return fmt.Errorf("insert task %d of epic %s: %w", seq, action.Epic, err)
	}
	err = appendTaskFiles(ctx, queries, action.Epic, seq, spec.Files)
	if err != nil {
		return fmt.Errorf("files of task %d of epic %s: %w", seq, action.Epic, err)
	}
	err = insertInOrder(spec.TestChanges, func(position int64, path string) error {
		return queries.InsertEpicTaskTestChange(ctx, sqlcgen.InsertEpicTaskTestChangeParams{
			Epic: action.Epic, Task: seq, Position: position, Path: path,
		})
	})
	if err != nil {
		return fmt.Errorf("test changes of task %d of epic %s: %w", seq, action.Epic, err)
	}
	return replanStoppedEpic(ctx, queries, action.Epic, at)
}

// changeApproach stores the change-of-approach version of the task action names in the caller's write, and returns the
// steps of the task the runner must stop. Its deliverable is the action's, its evidence item is the action's when the item
// sets any field, which makes the version checking, and its files are the action's Files added and Remove removed. A task
// that does not exist, a task that is not open (notOpenRefusal), and a file the version refuses (refuseApproachFiles) are
// each a RefusalError, and writes nothing.
//
// The version is the newest one in force, whatever the task's try and earlier versions. A task that has not started
// (notStarted) gets its version only, of source planner: its build, rungs and asks stay as they are, and it starts no
// try. Otherwise, unless the task is awaiting its change of approach on the approach rung's own try
// (awaitsApproachTry), the change ends the task's try and starts the next, as startApproachTry does. The version is the
// try's own then, and the build keeps it as it is. A unit running on the task is stopped, since the returned steps are
// its open ones.
func changeApproach(
	ctx context.Context, queries *sqlcgen.Queries, action PlannerAction, at time.Time,
) ([]string, error) {
	task, err := queries.GetEpicTask(ctx, sqlcgen.GetEpicTaskParams{Epic: action.Epic, Seq: action.Task})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, RefusalError(fmt.Sprintf("task %d of epic %s does not exist", action.Task, action.Epic))
	}
	if err != nil {
		return nil, fmt.Errorf("read task %d of epic %s: %w", action.Task, action.Epic, err)
	}
	if task.Status != taskOpen {
		return nil, notOpenRefusal(action.Epic, action.Task, task.Status)
	}
	rows, err := queries.ListEpicTaskVersions(ctx, action.Epic)
	if err != nil {
		return nil, fmt.Errorf("list versions of epic %s: %w", action.Epic, err)
	}
	versions, err := taskVersionsOf(rows)
	if err != nil {
		return nil, fmt.Errorf("list versions of epic %s: %w", action.Epic, err)
	}
	err = refuseApproachFiles(ctx, queries, action)
	if err != nil {
		return nil, err
	}
	from := buildOf(task)
	source := SourcePlanner
	if !notStarted(from) {
		source = SourceApproach
		rungRows, rungErr := queries.ListEpicTaskRungs(ctx, action.Epic)
		if rungErr != nil {
			return nil, fmt.Errorf("read rungs of epic %s: %w", action.Epic, rungErr)
		}
		if !awaitsApproachTry(from, taskRungsOf(rungRows)[action.Task], versions[action.Task]) {
			err = startApproachTry(ctx, queries, action, from, at)
			if err != nil {
				return nil, err
			}
		}
	}
	in := TaskVersionInput{
		Source: source, Reason: action.Reason, Deliverable: &action.Deliverable,
		Files: action.Files, Remove: action.Remove,
	}
	if !reflect.ValueOf(action.Item).IsZero() {
		in.Evidence = &action.Item
	}
	err = appendTaskVersion(ctx, queries, action.Epic, action.Task, actionDecisionID(action), in, at)
	if err != nil {
		return nil, err
	}
	return openTaskSteps(ctx, queries, action.Epic, action.Task)
}

// awaitsApproachTry reports whether the try of a task built as from, with ladder rungs and versions, is the approach rung's
// own try awaiting its change of approach: its rungs show a climb onto the approach rung (AwaitsApproach), no change of
// approach stands, and no unit of the try has started, its build in implement with no step and no refs snapshot. A change
// of approach to such a try is that try's version, and ends nothing.
func awaitsApproachTry(from TaskBuild, rungs []TaskRung, versions []TaskVersion) bool {
	return AwaitsApproach(rungs) && !ApproachStands(versions) &&
		from.Stage == stageImplement && from.Step == "" && from.Refs == ""
}

// notStarted reports whether a build has not started, the stored build of a task that has no build yet: no stage and no
// attempt, the state interpret.awaitsDependencies reads as waiting on the task's dependencies. A change of approach to
// such a task writes its version only, since it has no try to end or start.
func notStarted(build TaskBuild) bool {
	return build.Stage == "" && build.Attempt == 0
}

// stageImplement is the stage of a build that runs its implementer, the stage a change of approach starts its try on.
const stageImplement = "implement"

// AwaitsApproach reports whether the ladder rungs of a task, in rung order, show that it climbed onto the approach rung and
// waits for its change of approach: its last rung is of kind RungApproach, and the rung before it is not. A climb onto a
// later approach rung from an approach rung waits for nothing, and so does a try a change of approach started, which
// stores its version in the same write.
func AwaitsApproach(rungs []TaskRung) bool {
	n := len(rungs)
	if n == 0 || rungs[n-1].Kind != RungApproach {
		return false
	}
	return n == 1 || rungs[n-2].Kind != RungApproach
}

// startApproachTry ends the try of the task action names, built as from, as failed for the planner's change of approach, and
// starts the next try, the rung after it, of kind RungApproach, on implement, with no moved_by, which the rung table
// allows no value for a change of approach: its cause is the change. The build is ClimbedBuild's, which clears its
// step, refs, rerun, no verdicts, gate and finding positions and its hold for the planner, and keeps its base, red run,
// decisions and guard. The build moves from from in this write, and an orchestrator's question from holds is overtaken as
// the task moved on without it.
func startApproachTry(
	ctx context.Context, queries *sqlcgen.Queries, action PlannerAction, from TaskBuild, at time.Time,
) error {
	seq := action.Task
	cause := CapTurnText("the planner's change of approach: " + action.Reason)
	rung := RungOf(from)
	to := ClimbedBuild(from, rung+1, cause)
	to.Stage = stageImplement
	if _, err := queries.InsertEpicTaskRung(ctx, sqlcgen.InsertEpicTaskRungParams{
		Epic: action.Epic, Task: seq, Rung: rung, Kind: RungAttempt, Created: at.Unix(),
	}); err != nil {
		return fmt.Errorf("insert rung %d of task %d of epic %s: %w", rung, seq, action.Epic, err)
	}
	if _, err := queries.InsertEpicTaskRungOutcome(ctx, sqlcgen.InsertEpicTaskRungOutcomeParams{
		Epic: action.Epic, Task: seq, Rung: rung, Outcome: RungFailed, Reason: cause, Ended: at.Unix(),
	}); err != nil {
		return fmt.Errorf("insert outcome of rung %d of task %d of epic %s: %w", rung, seq, action.Epic, err)
	}
	if err := moveTask(ctx, queries, action.Epic, seq, from, to); err != nil {
		return err
	}
	if err := overtakeAsk(ctx, queries, action.Epic, seq, from, "it changed its approach", at); err != nil {
		return err
	}
	if _, err := queries.InsertEpicTaskRung(ctx, sqlcgen.InsertEpicTaskRungParams{
		Epic: action.Epic, Task: seq, Rung: to.Attempt, Kind: RungApproach, Cause: cause, Created: at.Unix(),
	}); err != nil {
		return fmt.Errorf("insert rung %d of task %d of epic %s: %w", to.Attempt, seq, action.Epic, err)
	}
	return nil
}

// notOpenRefusal returns the RefusalError of a planner action that acts only on an open task, when task seq of epic has
// status and is not open. It names what is possible instead: send_back reopens a done, gap or failed task, and a split
// task is acted on through its descendants.
func notOpenRefusal(epic string, seq int64, status string) RefusalError {
	const reopen = "send_back reopens it at implement with your reason as its failure"
	switch status {
	case taskDone:
		return RefusalError(fmt.Sprintf("task %d of epic %s is done; %s", seq, epic, reopen))
	case TaskGap:
		return RefusalError(fmt.Sprintf("task %d of epic %s ended as a gap; %s", seq, epic, reopen))
	case taskFailed:
		return RefusalError(fmt.Sprintf("task %d of epic %s has failed; %s", seq, epic, reopen))
	case TaskSplit:
		return RefusalError(fmt.Sprintf(
			"task %d of epic %s was split into its descendants; act on those instead", seq, epic))
	}
	return RefusalError(fmt.Sprintf("task %d of epic %s is not open", seq, epic))
}

// refuseApproachFiles returns a RefusalError for the files of a change of approach that the task of action cannot have:
// a file it adds that it already owns; a file it removes that it does not own; a file both added and removed, or named
// twice; and a change that would leave the task no files. A file another task of the epic owns is not refused, since
// tasks may share a file.
func refuseApproachFiles(ctx context.Context, queries *sqlcgen.Queries, action PlannerAction) error {
	owned, err := ownedFiles(ctx, queries, action.Epic, action.Task)
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, file := range slices.Concat(action.Files, action.Remove) {
		if seen[file] {
			return RefusalError(fmt.Sprintf("file %s is named twice", file))
		}
		seen[file] = true
	}
	for _, file := range action.Remove {
		if !slices.Contains(owned, file) {
			return RefusalError(fmt.Sprintf("%s is not one of task %d's files", file, action.Task))
		}
	}
	for _, file := range action.Files {
		if slices.Contains(owned, file) {
			return RefusalError(fmt.Sprintf("%s is already one of task %d's files", file, action.Task))
		}
	}
	if len(action.Files)+len(action.Remove) > 0 && len(withoutPaths(owned, action.Remove))+len(action.Files) == 0 {
		return RefusalError(fmt.Sprintf("task %d of epic %s would be left no files", action.Task, action.Epic))
	}
	return nil
}

// failPlannedTask ends the open task action names as a gap on the try it is on, with the planner's reason as the cause,
// in the caller's write. There is no climb: the task keeps its rung, and its build is cleared as a climb clears one
// (ClimbedBuild). The try's row is written when none is, its outcome is gap, its status is TaskGap, and the trigger
// `T<seq>-gap` (or the next free id) wakes the planner with `task T<seq> ended as a gap: <cause>` (endTaskAsGap). It
// returns the ids of the task's steps with no end. A task that does not exist is a RefusalError. So is a task that is
// not open, which send_back reopens when it is done or a gap, and so is a stored build that moved under the write.
func failPlannedTask(
	ctx context.Context, queries *sqlcgen.Queries, action PlannerAction, at time.Time,
) ([]string, error) {
	task, err := queries.GetEpicTask(ctx, sqlcgen.GetEpicTaskParams{Epic: action.Epic, Seq: action.Task})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, RefusalError(fmt.Sprintf("task %d of epic %s does not exist", action.Task, action.Epic))
	}
	if err != nil {
		return nil, fmt.Errorf("read task %d of epic %s: %w", action.Task, action.Epic, err)
	}
	notOpen := RefusalError(fmt.Sprintf(
		"task %d of epic %s is not open; send_back reopens a done or gap task", action.Task, action.Epic))
	if task.Status != taskOpen {
		return nil, notOpen
	}
	from := buildOf(task)
	cause := CapTurnText(action.Reason)
	to := ClimbedBuild(from, RungOf(from), cause)
	err = moveTask(ctx, queries, action.Epic, action.Task, from, to)
	if errors.Is(err, ErrTaskMoved) {
		return nil, notOpen
	}
	if err != nil {
		return nil, err
	}
	if to.Question != from.Question {
		err = overtakeAsk(ctx, queries, action.Epic, action.Task, from, "it ended as a gap", at)
		if err != nil {
			return nil, err
		}
	}
	rung := RungOf(from)
	err = insertTryRung(ctx, queries, action.Epic, action.Task, rung, at)
	if err != nil {
		return nil, err
	}
	err = endTaskAsGap(ctx, queries, action.Epic, action.Task, rung, cause, at)
	if err != nil {
		return nil, err
	}
	return openTaskSteps(ctx, queries, action.Epic, action.Task)
}

// closePlannedEpic closes the epic of action as CloseEpic closes it for the planner. It returns the step of the turn the
// close ended, then each other step of the epic with no end.
func closePlannedEpic(
	ctx context.Context, queries *sqlcgen.Queries, action PlannerAction, at time.Time,
) ([]string, error) {
	turnStep, err := closeEpicIn(ctx, queries, action.Epic, action.Close, action.By, CloserPlanner, at)
	if err != nil {
		return nil, err
	}
	open, err := openEpicSteps(ctx, queries, action.Epic)
	if err != nil {
		return nil, err
	}
	var stop []string
	if turnStep != "" {
		stop = append(stop, turnStep)
	}
	for _, id := range open {
		if id != turnStep {
			stop = append(stop, id)
		}
	}
	return stop, nil
}

// openEpicSteps returns the ids of the steps labeled with epic that have no end, in start order.
func openEpicSteps(ctx context.Context, queries *sqlcgen.Queries, epic string) ([]string, error) {
	ids, err := queries.ListOpenEpicSteps(ctx, epic)
	if err != nil {
		return nil, fmt.Errorf("list open steps of epic %s: %w", epic, err)
	}
	return ids, nil
}

// openTaskSteps returns the ids of the steps of task seq of epic that have no end, in start order. A step carries its
// task's label as its task, the label the build gives each step it starts for the task.
func openTaskSteps(ctx context.Context, queries *sqlcgen.Queries, epic string, seq int64) ([]string, error) {
	ids, err := queries.ListOpenEpicTaskSteps(ctx, sqlcgen.ListOpenEpicTaskStepsParams{
		Epic: epic, Task: "T" + strconv.FormatInt(seq, 10),
	})
	if err != nil {
		return nil, fmt.Errorf("list open steps of task %d of epic %s: %w", seq, epic, err)
	}
	return ids, nil
}

// refuseAction records the refusal of action in the caller's write: the action is marked refused with the refusal and the
// park it answers, a decision holds the refusal and the planner's reason, and for amend_evidence the Requirement's item
// and the item the action asked for, and a pending trigger whose cause names the action and the refusal wakes the
// planner. A refusal counts toward nothing: the park's history lists it with the chain's other actions (ParkHistory).
// An epic in a final phase gets no trigger, as no epic there does (insertTrigger): an action a planner close left
// behind it is refused with its decision and wakes no one.
func refuseAction(
	ctx context.Context, queries *sqlcgen.Queries, action PlannerAction, refusal RefusalError, at time.Time,
) error {
	head, err := epicHead(ctx, queries, action.Epic)
	if err != nil {
		return err
	}
	park, err := actionPark(ctx, queries, action, head)
	if err != nil {
		return err
	}
	return refuseLinkedAction(ctx, queries, action, refusal, park, at)
}

// refuseLinkedAction records the refusal of action as refuseAction does, with park as the park the action answers.
func refuseLinkedAction(
	ctx context.Context, queries *sqlcgen.Queries, action PlannerAction, refusal RefusalError, park int64,
	at time.Time,
) error {
	err := setActionState(ctx, queries, action, actionRefused, string(refusal), park)
	if err != nil {
		return err
	}
	summary := actionSummary(action)
	id := actionDecisionID(action) + "-refused"
	text := fmt.Sprintf("planner %s refused: %s. Its reason: %s", summary, refusal, action.Reason)
	if action.Kind == ActionAmendEvidence {
		old, readErr := amendedItem(ctx, queries, action)
		if readErr != nil {
			return readErr
		}
		text += "." + itemsText(old, action.Item)
	}
	if _, err = appendDecision(ctx, queries, action.Epic, id, text, 0, Maker{By: MakerOrreryd}, "", at); err != nil {
		return err
	}
	return insertTrigger(ctx, queries, action.Epic, id, fmt.Sprintf("planner %s refused: %s", summary, refusal), at)
}

// setActionState stores state, refusal and park on action in the caller's write, when the action is still pending. An
// action that is not pending is errActionSettled.
func setActionState(
	ctx context.Context, queries *sqlcgen.Queries, action PlannerAction, state, refusal string, park int64,
) error {
	rows, err := queries.SetPlannerActionState(ctx, sqlcgen.SetPlannerActionStateParams{
		State: state, Refusal: refusal, Park: park, Epic: action.Epic, Turn: action.Turn, Position: action.Position,
	})
	if err != nil {
		return fmt.Errorf("set state of action %d of turn %d of epic %s: %w",
			action.Position, action.Turn, action.Epic, err)
	}
	if rows == 0 {
		return errActionSettled
	}
	return nil
}

// actionDecisionID is the client id of the decision that records action being taken.
func actionDecisionID(action PlannerAction) string {
	return fmt.Sprintf("action-%d-%d", action.Turn, action.Position)
}

// actionSummary names action for a decision or a trigger by its kind and the node, task, close or Requirement it names.
func actionSummary(action PlannerAction) string {
	switch action.Kind {
	case ActionReviseDependencies:
		return fmt.Sprintf("revise dependencies of T%d from [%s] to %v", action.Task,
			strings.ReplaceAll(action.before[action.Task].Dependencies, ",", " "), action.DependsOn)
	case ActionSplit:
		if action.Dependents != nil {
			return splitDependencySummary(action)
		}
	case ActionRetryNode:
		return "retry node " + action.Node
	case ActionFailTask:
		return fmt.Sprintf("fail task %d", action.Task)
	case ActionCloseEpic:
		if action.By == "" {
			return "close epic as " + action.Close
		}
		return fmt.Sprintf("close epic as %s by %s", action.Close, action.By)
	case ActionAmendEvidence:
		return "amend evidence of " + action.Requirement
	case ActionChangeApproach:
		return fmt.Sprintf("change approach of task %d", action.Task)
	case ActionSendBack:
		return fmt.Sprintf("send back task %d", action.Task)
	case ActionReopenDesign:
		return fmt.Sprintf("reopen design of task %d", action.Task)
	case ActionRetryTask:
		return fmt.Sprintf("retry task %d", action.Task)
	}
	return strings.ReplaceAll(action.Kind, "_", " ")
}

// insertActions stores actions as the pending actions of turn of epic, each at its 1-based position in the return, in the
// caller's write.
func insertActions(
	ctx context.Context, queries *sqlcgen.Queries, epic string, turn int64, actions []EpicActionInput,
) error {
	graph, graphErr := storedDependencyGraph(ctx, queries, epic, actions)
	if graphErr != nil {
		return graphErr
	}
	return insertInOrder(actions, func(position int64, action EpicActionInput) error {
		item, err := encodeItem(action.Item)
		if err != nil {
			return fmt.Errorf("item of action %d of turn %d of epic %s: %w", position, turn, epic, err)
		}
		files, err := encodeList(action.Files)
		if err != nil {
			return fmt.Errorf("files of action %d of turn %d of epic %s: %w", position, turn, epic, err)
		}
		remove, err := encodeList(action.Remove)
		if err != nil {
			return fmt.Errorf("remove files of action %d of turn %d of epic %s: %w", position, turn, epic, err)
		}
		var before map[int64]priorEdges
		if action.editsDependencies() {
			before = graph.before(action)
		}
		split, err := encodeTaskAction(action, before)
		if err != nil {
			return fmt.Errorf("split tasks of action %d of turn %d of epic %s: %w", position, turn, epic, err)
		}
		err = queries.InsertPlannerAction(ctx, sqlcgen.InsertPlannerActionParams{
			Epic: epic, Turn: turn, Position: position, Kind: action.Kind, Node: action.Node, Task: action.Task,
			CloseKind: action.Close, ByEpic: action.By, Reason: action.Reason,
			Requirement: action.Requirement, Item: item, Deliverable: action.Deliverable, Files: files,
			RemoveFiles: remove, Reviewer: action.Reviewer, SplitTasks: split,
		})
		if err != nil {
			return fmt.Errorf("insert action %d of turn %d of epic %s: %w", position, turn, epic, err)
		}
		if action.Kind != ActionWait {
			return nil
		}
		return insertPlannerWait(ctx, queries, epic, turn, position, action.Wait)
	})
}

// amendedItem returns the item the Requirement an amend_evidence action names holds, as queries read it, or the zero item
// when the epic holds no such Requirement.
func amendedItem(ctx context.Context, queries *sqlcgen.Queries, action PlannerAction) (evidence.Item, error) {
	item, err := epicRequirement(ctx, queries, action.Epic, action.Requirement)
	var refusal RefusalError
	if errors.As(err, &refusal) {
		return evidence.Item{}, nil
	}
	if err != nil {
		return evidence.Item{}, err
	}
	return item.Item, nil
}
