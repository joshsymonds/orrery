// Package kinds holds the workflow node kinds the interpreter runs. A kind decides, from its node run and the rows of
// the epic the run is on, whether the run goes on, ends, or waits. Each Decide reads its inputs only, so the same inputs
// give the same action.
package kinds

import (
	"encoding/json"
	"fmt"
	"slices"

	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/workflow"
)

// Node is a workflow node on an epic: its definition and the run the interpreter started for it.
type Node struct {
	Def workflow.Node
	Run store.NodeRun
}

// Rows is what a kind reads of an epic: the epic with its turns, tasks and Requirements, its node runs, its node
// checks, its evidence runs and its agent steps, how many of its triggers and amend_evidence actions are pending, how
// many of the actions its planner returned are pending, its end-of-epic review, the epic-stage reviewers enabled for it
// in merged order, its release runs, its integrate rounds, the rounds of each conflicting task's integrator, and its
// rulings, the rulings of the judges of its reproductions that ran and exited 0 without timing out, and its gate
// triages, the verdict a triage step gave on each gate check that ran and failed.
type Rows struct {
	Epic     store.ChangeRow
	Runs     []store.NodeRun
	Checks   []store.NodeCheck
	Evidence []store.EvidenceRun
	Steps    []store.StepRow
	Rounds   []store.IntegrateRound
	Rulings  []store.ReproRuling
	Triages  []store.GateTriage
	Pending  int
	// AmendActions counts the epic's amend_evidence actions that are still pending, and Actions every planner action
	// of the epic that is still pending, those among it.
	AmendActions int
	Actions      int
	// GapTurns holds the planner turns each gap was given, and Unresolvable the gaps the latest succeeded turn declared
	// it cannot resolve without the owner, as store.EpicFlow reads them. Reruns holds the reruns rerun_review actions
	// asked for, in turn then position order, as store.EpicFlow reads them. Mark is the epic's StallMark as the store
	// reads it now, which conclude compares with the mark each gap was given at.
	GapTurns     []store.GapTurn
	Unresolvable []store.GapDeclaration
	Reruns       []store.ReviewRerun
	Mark         store.StallMark
	Review       store.Review
	Reviewers    []Reviewer
	Releases     []store.ReleaseRun
	// Stranded holds, in seq order, the done tasks whose work a failed batch composed and the base a fresh task starts
	// on does not hold, as interpret reads them. nil reads as none.
	Stranded []int64
	// Woken holds the ids of the epic's lost-dependency triggers, those that start LostTriggerPrefix, in any state, as
	// interpret reads them while a build waits on its dependencies. nil reads as none.
	Woken []string
	// Takes holds the epic's requests to take origin's default branch, in seq order, as store.EpicFlow reads them.
	Takes []store.MainTake
}

// Reviewer is an enabled epic-stage reviewer: its name and whether its findings are verified.
type Reviewer struct {
	Name   string
	Verify bool
}

// Unit is one step a review or closure run starts: its work id, its part, and the reviewer or finding it is for. A
// verifier's unit also names RaisedBy, the step of the reviewer that raised its finding, whose test runs the verifier
// reads.
type Unit struct {
	ID, Part, Reviewer, RaisedBy string
	Finding                      store.LedgerFinding
}

// ActionKind names what a kind does with its node run.
type ActionKind string

// The actions a kind returns for its node run. ActNone leaves the run running. ActPrepare records the revision the
// run's work runs at, ActStart starts work and ActRefs checks the refs the run was prepared with. ActCapture starts
// Requirement captures, and ActRepro starts the reproductions of Requirements, with IDs and Items as for ActCapture.
// ActAdvance moves the epic's branch to the run's candidate. ActStopTry holds a review, verify or closure step its
// owner stopped, so its part tries again on the next pass, and tells the owner, without pausing the epic: Output is the
// tell, and IDs[0] the stopped step (reviewPass.pending). ActWake wakes the planner for a build that waits on a lost
// dependency, with the trigger whose id is IDs[0] and whose cause is Reason (awaitDependencies).
// ActTaskIntegrator carries out one step of a conflicting task's integrator round of an integrate run, as the first of
// its Items says: TaskStart, TaskRecord, TaskCompose or TaskFail. ActReproJudge carries out one step of the judge of an
// integrate run's reproduction, as the first of its Items says: ReproJudgeStart or ReproJudgeRecord. ActTriage carries
// out one step of the triage of a gate check that ran and failed, as the first of its Items says: TriageStart or
// TriageRecord (see triageAction). ActVerify carries out one step of the verification choice of an integrate run's
// candidate or of a task integrator round's merged commit, as the first of its Items says: VerifyStart or VerifyRecord.
// ActResolve carries out one step of the resolver of a take main run whose merge conflicts, as the first of its Items
// says: ResolveStart or ResolveRecord.
const (
	ActNone           ActionKind = "none"
	ActRun            ActionKind = "run"
	ActEnd            ActionKind = "end"
	ActPrepare        ActionKind = "prepare"
	ActStart          ActionKind = "start"
	ActRefs           ActionKind = "refs"
	ActCapture        ActionKind = "capture"
	ActRepro          ActionKind = "repro"
	ActAdvance        ActionKind = "advance"
	ActStopTry        ActionKind = "stop_try"
	ActWake           ActionKind = "wake"
	ActTaskIntegrator ActionKind = "task_integrator"
	ActReproJudge     ActionKind = "repro_judge"
	ActTriage         ActionKind = "triage"
	ActVerify         ActionKind = "verify"
	ActResolve        ActionKind = "resolve"
)

// Action is a kind's decision for its node run. Outcome is the outcome an end reports and empty when it reports none,
// and Output the output an end reports. IDs are the ids of the work a start starts and Items the Requirement each of
// them is for, in the same order. Tasks are the seqs of the tasks a prepare claims for its batch, in seq order. Units
// are the steps a start of a review or closure run starts, in the order of IDs. Verdicts, Ledger, Round, Closures and
// Phase are what a review, closure or conclusion ends with. Gaps are the due gaps a conclusion's gap round gives each a
// planner turn, and Question is the gaps question an ending with gaps opens. Revision, when set, is the revision
// the work runs at in place of the run's own: an integrate run walks the verification choice, the Done gates and the
// captures of a merge its task integrator committed at that commit, and a release run records the merge its release
// integrator committed as the candidate there.
type Action struct {
	Kind     ActionKind
	Outcome  string
	Output   string
	IDs      []string
	Items    []string
	Tasks    []int64
	Units    []Unit
	Verdicts []store.ReviewVerdict
	Ledger   []store.LedgerFinding
	Round    store.ReviewRound
	Closures []store.Closure
	Phase    string
	Revision string
	Reason   string
	Gaps     []Gap
	Question store.GapsQuestion
}

// Kind decides what happens next to a node run.
type Kind interface {
	Decide(node Node, rows Rows) Action
}

// Idler is a Kind whose running node runs wait in some phases of their epic: Idle reports whether Decide gives a run
// of an epic in phase no action, whatever the epic's other rows hold. The interpreter does not read such an epic's rows
// while its phase stays one its waiting run is idle in.
type Idler interface {
	Kind
	Idle(phase string) bool
}

// Release waits in the phases it gives no action in.
var _ Idler = Release{}

// Plan is the plan kind. Its run ends complete once the epic's last turn, above the turn the run started after, has
// succeeded with outcome complete, and no turn runs, no task is open, no trigger is pending and no planner action is
// pending.
//
// Ordinary is the private ordinary delivery's plan (ordinary.go). It decides as any plan does. The interpreter reads it
// to close the plan on the planner's complete turn once the batch that integrates its work passes (ClosesPlan), with no
// planner turn to confirm it, and to end it built on integrated work (IntegratedUnbuilt) that the release then proves.
type Plan struct {
	Ordinary bool
}

// Build is the build kind. Its run is one planned task: it runs while the task is open on an epic with a base whose phase
// is not ended, and ends once the task is no longer open. A task that has not started, one whose build has no stage yet,
// waits for the tasks its depends_on names, design tasks among them, and for no other: it gives none while one is
// pending, and gives a gap naming the first lost one, so it runs only once each of them has been integrated into a
// batch.
type Build struct{}

// The states, statuses, outcomes and phases a kind reads, as the store and the epic write them.
const (
	turnRunning        = "running"
	turnSucceeded      = "succeeded"
	taskOpen           = "open"
	taskDone           = "done"
	outcomeComplete    = "complete"
	outcomePassed      = "passed"
	outcomeFailed      = "failed"
	runEnded           = "ended"
	stepDone           = "done"
	phaseClean         = "clean"
	phaseEndedWithGaps = "ended_with_gaps"
	phaseReleased      = "released"
	phaseDone          = "done"
	phaseStopped       = "stopped"
	phaseVerifying     = "verifying"
	// taskFailed is the status of a task that failed, which a build waiting on it reads as lost.
	taskFailed = "failed"
	// taskGap is the status of a task that ended its ladder as a gap and still holds the Requirements it claims.
	taskGap = "gap"
)

// Decide returns end complete when planComplete holds, and run otherwise.
func (Plan) Decide(node Node, rows Rows) Action {
	if planComplete(node.Run.Mark, rows) {
		return Action{Kind: ActEnd, Outcome: outcomeComplete}
	}
	return Action{Kind: ActRun}
}

// planComplete reports whether a plan run started after turn mark may end complete. The epic's highest-seq turn must be
// above mark, succeeded and complete. No turn may be running, no task open, no trigger pending and no planner action
// pending: a turn may return complete beside an action, such as a retry_node that reruns the plan's failed batch, and
// the plan must not end before that action is carried out, or the run it reruns would run under an ended plan. No
// evidence amendment may be under way either, neither an amend_evidence action still pending nor an amendment checking
// or capturing, since its end decides what the plan has built and wakes the planner.
func planComplete(mark int64, rows Rows) bool {
	if rows.Pending != 0 || rows.Actions != 0 || anyTaskOpen(rows.Epic.Tasks) || amending(rows) {
		return false
	}
	return declaredComplete(mark, rows)
}

// declaredComplete reports whether the planner declared the plan of a run started after turn mark complete: no turn
// runs, and the epic's highest-seq turn is above mark, succeeded and complete.
func declaredComplete(mark int64, rows Rows) bool {
	var last store.EpicTurn
	found := false
	for i := range rows.Epic.Turns {
		turn := &rows.Epic.Turns[i]
		if turn.State == turnRunning {
			return false
		}
		if !found || turn.Seq > last.Seq {
			last, found = *turn, true
		}
	}
	return found && last.Seq > mark && last.State == turnSucceeded && last.Outcome == outcomeComplete
}

// amending reports whether an evidence amendment of the epic is under way: an amend_evidence action still pending, or an
// amendment checking or capturing.
func amending(rows Rows) bool {
	if rows.AmendActions > 0 {
		return true
	}
	return slices.ContainsFunc(rows.Epic.Amendments, amendmentUnderWay)
}

// amendmentUnderWay reports whether amended is under way: checking its red, or capturing its green.
func amendmentUnderWay(amended store.EvidenceAmendment) bool {
	return amended.State == store.AmendmentChecking || amended.State == store.AmendmentCapturing
}

// anyTaskOpen reports whether any of tasks is open.
func anyTaskOpen(tasks []store.ChangeTask) bool {
	for i := range tasks {
		if tasks[i].Status == taskOpen {
			return true
		}
	}
	return false
}

// Decide returns end with no outcome when the run's task is not open on the epic. An open task that has not started,
// and that no fail_task climbed before it started, waits for the tasks it depends on, and only those: a design task
// holds a task only when the task names it in depends_on. A lost one wakes the planner once, and the build waits on
// (awaitDependencies). A dependency that its batch composed is lost too when Rows.Stranded holds it: a failed batch
// composed it, and the base a fresh task starts on does not hold its work. Any try that has not started its first unit
// waits the same way (tryAwaitsStart), except one a fail_task climbed. Otherwise it returns run when the epic has a base
// and its phase is not ended, and none when it does not.
func (Build) Decide(node Node, rows Rows) Action {
	task, open := openTask(rows.Epic.Tasks, node.Run.Task)
	if !open {
		return Action{Kind: ActEnd}
	}
	if (task.Build.Stage == "" && task.Build.Attempt == 0) || tryAwaitsStart(task) {
		if action, waiting := awaitDependencies(task, rows); waiting {
			return action
		}
	}
	if rows.Epic.Base != "" && !Ended(rows.Epic.Phase) {
		return Action{Kind: ActRun}
	}
	return Action{Kind: ActNone}
}

// openTask returns the task with seq among tasks, and whether it is open.
func openTask(tasks []store.ChangeTask, seq int64) (store.ChangeTask, bool) {
	for i := range tasks {
		if tasks[i].Seq == seq && tasks[i].Status == taskOpen {
			return tasks[i], true
		}
	}
	return store.ChangeTask{}, false
}

// tryAwaitsStart reports whether the try task's build is on waits for its depends_on before its first unit starts. A
// try has started its first unit once its build has a Step, Refs or Revision, or a Rerun: a request rerun inside a try
// sets Rerun and clears Step, and a started try is never held back. An unstarted try waits, whatever started it, except
// a try a fail_task climbed before it started, which runs as it did. The try's row shows how it started (store.TaskRung):
// a change of approach stores its try as kind approach, and a try whose row is moved by fail_task is the climb. A try
// with no row runs as it did. Every other try, including one a send_back, a retry_task or a unit or a finding started,
// waits, so no list of causes is kept here.
func tryAwaitsStart(task store.ChangeTask) bool {
	build := task.Build
	if build.Step != "" || build.Refs != "" || build.Revision != "" || build.Rerun > 0 {
		return false
	}
	rung := store.RungOf(build)
	i := slices.IndexFunc(task.Rungs, func(row store.TaskRung) bool { return row.Rung == rung })
	if i < 0 {
		return false
	}
	row := task.Rungs[i]
	return row.Kind == store.RungApproach || row.MovedBy != store.MovedByFailTask
}

// LostTriggerPrefix is the prefix of the id of the trigger that wakes the planner for a task that waits on a lost
// dependency (awaitDependencies).
const LostTriggerPrefix = "lost:"

// awaitDependencies decides a build of task, which has not started, while it waits on the tasks its DependsOn names, and
// reports waiting true. A lost dependency (dependencyState) does not end the task: the build waits, and the planner is
// woken to rewire, reopen or fail it. For the first lost dependency in DependsOn order whose trigger the epic does not
// hold yet (Rows.Woken), it returns the wake of the trigger LostTrigger gives, and none once each lost dependency's
// trigger is held, or on an epic in an ended phase, which takes no trigger. It returns none with waiting true while a
// dependency is pending, and waiting false when every dependency is integrated.
func awaitDependencies(task store.ChangeTask, rows Rows) (Action, bool) {
	pending := false
	for _, seq := range task.DependsOn {
		lost, integrated := dependencyState(seq, rows)
		if lost != "" {
			id, cause := LostTrigger(rows.Epic.ID, task, dependencyOf(seq, rows), lost)
			if !slices.Contains(rows.Woken, id) && !Ended(rows.Epic.Phase) {
				return Action{Kind: ActWake, IDs: []string{id}, Reason: cause}, true
			}
		}
		pending = pending || !integrated
	}
	if pending {
		return Action{Kind: ActNone}, true
	}
	return Action{}, false
}

// LostTrigger returns the id and the cause of the trigger that wakes the planner because task waits on dep, which is
// lost for why. The cause is `T<n> lost dependency T<m>: <why>`. The id is LostTriggerPrefix and a hash of the epic, the
// task and its generation, the cause and dep's generation, so the same loss wakes the planner once, and a loss after
// either task was reopened, or for another reason, wakes it again.
func LostTrigger(epic string, task, dep store.ChangeTask, why string) (string, string) {
	cause := fmt.Sprintf("T%d lost dependency T%d: %s", task.Seq, dep.Seq, why)
	id := store.NodeRunID(
		epic,
		fmt.Sprintf("T%d", task.Seq),
		task.Generation,
		fmt.Sprintf("%d %s", dep.Generation, cause),
	)
	return LostTriggerPrefix + id, cause
}

// dependencyOf returns the task with seq among the epic's tasks, and a task of that seq alone when there is none.
func dependencyOf(seq int64, rows Rows) store.ChangeTask {
	i := slices.IndexFunc(rows.Epic.Tasks, func(task store.ChangeTask) bool { return task.Seq == seq })
	if i < 0 {
		return store.ChangeTask{Seq: seq}
	}
	return rows.Epic.Tasks[i]
}

// dependencyState reports how the task with seq stands for a build that waits on it. lost is the reason it is lost, and
// empty when it is not: it failed, it ended as a gap, its batch's ended integrate run's result does not decode, or a
// failed batch composed it and the base a fresh task starts on does not hold its work, as Rows.Stranded records.
// integrated reports whether an ended integrate run composed it and no failed batch left it stranded. Neither means it
// is pending, as a task its batch left out is: the batch's end sends it back, and it builds again.
func dependencyState(seq int64, rows Rows) (lost string, integrated bool) {
	i := slices.IndexFunc(rows.Epic.Tasks, func(task store.ChangeTask) bool { return task.Seq == seq })
	if i < 0 {
		return "", false
	}
	dep := rows.Epic.Tasks[i]
	switch dep.Status {
	case taskFailed:
		return "it failed", false
	case taskGap:
		return "it ended as a gap", false
	}
	j := slices.IndexFunc(rows.Runs, func(run store.NodeRun) bool {
		return run.Kind == kindIntegrate && run.Path == dep.Batch
	})
	if dep.Batch == "" || j < 0 || rows.Runs[j].State != runEnded {
		return "", false
	}
	composed, err := composedSeqs(rows.Runs[j].Result)
	switch {
	case err != nil:
		return fmt.Sprintf("its batch %s has a result that does not decode", dep.Batch), false
	case !slices.Contains(composed, seq):
		return "", false
	case slices.Contains(rows.Stranded, seq):
		return "a failed batch composed it, and the base a fresh task starts on does not hold its work", false
	}
	return "", true
}

// composedSeqs returns the seqs of the tasks an integrate run's result composed, in the order it composed them. It
// returns an error when the result, or one of its composed entries, does not decode.
func composedSeqs(result string) ([]int64, error) {
	var decoded integrateResult
	if err := json.Unmarshal([]byte(result), &decoded); err != nil {
		return nil, fmt.Errorf("integrate result does not decode: %w", err)
	}
	seqs := make([]int64, 0, len(decoded.Composed))
	for _, entry := range decoded.Composed {
		var composed struct {
			Task int64 `json:"task"`
		}
		if err := json.Unmarshal(entry, &composed); err != nil {
			return nil, fmt.Errorf("composed entry does not decode: %w", err)
		}
		seqs = append(seqs, composed.Task)
	}
	return seqs, nil
}

// Ended reports whether phase is a phase an epic ends in: the ended phases, verifying, a landed release that is read again
// rather than worked on, and the closed phases a close ends an epic in. Every other phase, the empty one included, is not
// ended.
func Ended(phase string) bool {
	switch phase {
	case phaseClean, phaseEndedWithGaps, phaseReleased, phaseDone, phaseStopped, phaseVerifying:
		return true
	}
	return store.IsClosedPhase(phase)
}
