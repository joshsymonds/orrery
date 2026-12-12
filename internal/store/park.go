package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// ParkClass is the class of an epic's park, which says who answers it first. A question class opens the epic's park
// question and adds its tell: the epic's steerer is told of the question and answers it, and the owner is asked only
// once the steerer escalates it, or when no steering session hears the epic (see SteererHolds). A planner class is
// answered by the planner: the park opens no question, adds no tell, and adds a pending trigger that wakes the planner
// with the park reason as its cause. release_owner_stop and orchestrator are held without a question: they wake no
// planner turn, and each adds its reason as a tell for whoever holds it (see their comments).
type ParkClass string

// The classes the planner does not answer. handed_over is the one that opens a park question: the planner handed it to
// the owner. release_owner_stop and orchestrator open none: each adds its reason as a tell, and a retry of the epic
// ends the park.
const (
	// ParkClassReleaseOwnerStop is a release the owner stopped: the stop is recorded at the attempt it stopped at. Its park
	// opens no park question and adds no trigger: its reason is added as a tell, so the owner sees the stop it made, and the
	// owner resumes the release with change_release or replans it with change_retry.
	ParkClassReleaseOwnerStop ParkClass = "release_owner_stop"
	// ParkClassOrchestrator is an orchestrator unable to run: its role or agent does not resolve, or its pinned workflow
	// does not load, or its planner turn cannot start or fails again as the turns before it did. Its park opens no
	// question and adds no trigger, so no planner turn is woken: its reason is a tell for the steerer (TellSteerer),
	// which says a retry of the epic ends the park, and the owner hears it only when no steering session hears the
	// epic.
	ParkClassOrchestrator ParkClass = "orchestrator"
	// ParkClassHandedOver is a planner park the planner handed to the owner with hand_over. The planner is not woken again
	// for it: the owner answers it.
	ParkClassHandedOver ParkClass = "handed_over"
)

// The planner classes. Each is answered by the planner's next turn: the planner reads what the park names and answers
// it with retry_epic, retry_node for a node run, wait or hand_over, as it answers any planner park.
const (
	// ParkClassNode is a node run that failed.
	ParkClassNode ParkClass = "node"
	// ParkClassTask is a task whose build parks.
	ParkClassTask ParkClass = "task"
	// ParkClassLoop is a loop that ran out of rounds.
	ParkClassLoop ParkClass = "loop"
	// ParkClassNotBuilt is a plan run that ended with Requirements unbuilt.
	ParkClassNotBuilt ParkClass = "not_built"
	// ParkClassStall is an epic the stall check found idle with no plan run to wake, or idle again with nothing changed
	// since its last stall. Its reason says what each idle task waits on (interpret.stallCause), so the planner settles
	// the stall; a stall with nothing changed since the last one says so in its reason.
	ParkClassStall ParkClass = "stall"
	// ParkClassReleaseStep is a release stop the owner did not make: at its candidate, a refused review of it included, at
	// a release step, or at its judge. The planner may resume it, except one its judge stopped with a verdict (judgeVerdictAt),
	// which the planner asks the steerer about.
	ParkClassReleaseStep ParkClass = "release_step"
	// ParkClassBranch is an epic branch that exists, is gone, has moved or is checked out elsewhere. The planner reads the
	// repository to see whether the cause is gone: it answers retry_epic, or retry_node for a node's park, once it is; a
	// wait while the cause clears by itself, such as a worktree still in use; and hand_over when the choice is the
	// owner's.
	ParkClassBranch ParkClass = "branch"
	// ParkClassRefMove is a ref move the ref guard parks as unexplained, parked on the epic's slot by its task's build.
	// The planner answers it as it answers a ParkClassBranch park: once the move is explained or gone, retry_epic or
	// retry_node; a wait while it clears by itself; or hand_over when the choice is the owner's.
	ParkClassRefMove ParkClass = "ref_move"
)

// OpensQuestion reports whether a park of class c opens a park question. Only handed_over does, and the empty class:
// the empty class is the class of a park stored before 00050_park_class.sql, which its question answered.
func (c ParkClass) OpensQuestion() bool {
	switch c {
	case "", ParkClassHandedOver:
		return true
	case ParkClassReleaseOwnerStop, ParkClassOrchestrator, ParkClassNode, ParkClassTask, ParkClassLoop,
		ParkClassNotBuilt, ParkClassStall, ParkClassReleaseStep, ParkClassBranch, ParkClassRefMove:
		return false
	}
	return false
}

// HeldFromPlanner reports whether a park of class c is held away from the planner, so no planner turn is woken for it
// and the planner does not answer it.
func (c ParkClass) HeldFromPlanner() bool {
	switch c {
	case "", ParkClassReleaseOwnerStop, ParkClassOrchestrator, ParkClassHandedOver:
		return true
	case ParkClassNode, ParkClassTask, ParkClassLoop, ParkClassNotBuilt, ParkClassStall, ParkClassReleaseStep,
		ParkClassBranch, ParkClassRefMove:
		return false
	}
	return false
}

// HoldsTask reports whether a park of class c holds only its task: a park of the task class is kept on its task and
// holds only that task, while every other class is epic-level, is kept in the epic's park slot and stops every task.
func (c ParkClass) HoldsTask() bool {
	return c == ParkClassTask
}

// TaskPark is a task's park: its class, its reason, and the id of the trigger that woke the planner for it, as the task
// keeps them. The zero TaskPark is a task that is not parked.
type TaskPark struct {
	Class  ParkClass
	Reason string
	Wake   string
}

// Parked reports whether the task holds a park: its reason is not empty.
func (p TaskPark) Parked() bool {
	return p.Reason != ""
}

// SteererHolds reports whether an open question, escalated when escalated is set, of an epic a steering session hears
// when heard is set, is its steerer's to answer rather than the owner's: a steering session hears the epic and the
// question is not escalated. The owner is asked an escalated question, and every open question of an epic no steering
// session hears, since no steerer is there to answer it or escalate it.
func SteererHolds(heard, escalated bool) bool {
	return heard && !escalated
}

// questionPark returns reason when a park of class is held away from the planner, and "" otherwise: the park
// plannerPark leaves out.
func questionPark(reason, class string) string {
	if !ParkClass(class).HeldFromPlanner() {
		return ""
	}
	return reason
}

// plannerPark returns reason when the planner answers a park of class, and "" otherwise: the park questionPark leaves
// out.
func plannerPark(reason, class string) string {
	if ParkClass(class).HeldFromPlanner() {
		return ""
	}
	return reason
}

// ownerPark returns reason when a park of class is held for the owner, and "" otherwise. A park the owner holds is one
// that opens a park question, or the owner's own release stop, which opens none but keeps its attention.
func ownerPark(reason, class string) string {
	if c := ParkClass(class); !c.OpensQuestion() && c != ParkClassReleaseOwnerStop {
		return ""
	}
	return reason
}

// The states of a planner park row: a park the planner answers, and a park the planner handed to the owner with hand_over.
const (
	parkStatePlanner = "planner"
	parkStateOwner   = "owner"
)

// handOver carries out a hand_over action in the caller's write: the planner hands the planner park its epic holds to the
// owner. The park's row is stored owner, and epic is parked as handed_over with a park question whose text handOverText
// gives, so the owner answers it and no planner turn is woken. The question names the run of a node park, such as a
// branch park of a node run, so its retry reruns that run as a question park of a run does (linkParkRun). An epic that
// holds no planner park is a RefusalError, and writes nothing: its refusal names the epic's parked tasks when any is
// parked (noPlannerParkRefusal).
func handOver(ctx context.Context, queries *sqlcgen.Queries, action PlannerAction, at time.Time) error {
	head, err := epicHead(ctx, queries, action.Epic)
	if err != nil {
		return err
	}
	held, found, err := heldPlannerPark(ctx, queries, action.Epic, head)
	if err != nil {
		return err
	}
	if !found {
		return noPlannerParkRefusal(ctx, queries, action.Epic)
	}
	if err = queries.SetEpicParkState(ctx, sqlcgen.SetEpicParkStateParams{
		State: parkStateOwner, Epic: action.Epic, Seq: held.Seq,
	}); err != nil {
		return fmt.Errorf("hand park %d of epic %s to the owner: %w", held.Seq, action.Epic, err)
	}
	chain, err := readParkHistory(ctx, queries, action.Epic, head, held)
	if err != nil {
		return err
	}
	text := handOverText(held.Reason, chain)
	question, err := openPark(ctx, queries, action.Epic, held.Reason, ParkClassHandedOver, parkQuestion(text))
	if err != nil {
		return err
	}
	if linkErr := linkParkRun(ctx, queries, action.Epic, question, held.Subject); linkErr != nil {
		return linkErr
	}
	return insertQuestionTell(ctx, queries, action.Epic, text, question, at)
}

// linkParkRun stores that the park question with seq question of epic names the node run at subject, when subject is
// the path of a node run epic holds. A planner park's subject is the path of the run a node park parked, or the task a
// task park names, which holds no run: such a subject links nothing, in the caller's write.
func linkParkRun(ctx context.Context, queries *sqlcgen.Queries, epic string, question int64, subject string) error {
	if subject == "" {
		return nil
	}
	_, err := queries.GetEpicNodeRun(ctx, sqlcgen.GetEpicNodeRunParams{Epic: epic, Path: subject})
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read run %s of epic %s: %w", subject, epic, err)
	}
	return insertParkQuestionRun(ctx, queries, epic, question, subject)
}

// parkedTasksOf returns the parked tasks of epic as a refusal names them: each as T<seq> with its park class, in task
// order and joined with commas, or "" when no task of epic is parked. A task is parked when it holds a park class.
func parkedTasksOf(ctx context.Context, queries *sqlcgen.Queries, epic string) (string, error) {
	tasks, err := queries.ListEpicTasks(ctx, epic)
	if err != nil {
		return "", fmt.Errorf("list tasks of epic %s: %w", epic, err)
	}
	var parked []string
	for _, task := range tasks {
		if task.ParkClass != "" {
			parked = append(parked, fmt.Sprintf("%s (%s)", taskSubject(task.Seq), task.ParkClass))
		}
	}
	return strings.Join(parked, ", "), nil
}

// parkedClause returns the clause that ends a refusal of a task's action: the parked tasks parkedTasksOf names, or that
// none is parked when parked is "".
func parkedClause(parked string) string {
	if parked == "" {
		return "none is parked"
	}
	return "its parked tasks are " + parked
}

// noPlannerParkRefusal returns the RefusalError of a hand_over on epic, which holds no planner park. When tasks of epic
// are parked, it names them, and says retry_task or fail_task settles each one.
func noPlannerParkRefusal(ctx context.Context, queries *sqlcgen.Queries, epic string) error {
	text := fmt.Sprintf("epic %s holds no planner park to hand over", epic)
	parked, err := parkedTasksOf(ctx, queries, epic)
	if err != nil {
		return err
	}
	if parked != "" {
		const settle = "; its parked tasks are %s, and retry_task or fail_task settles each one, and a catastrophe " +
			"question whose choices the planner carries out brings in the owner"
		text += fmt.Sprintf(settle, parked)
	}
	return RefusalError(text)
}

// handOverText returns the text of the question a hand_over sends to the owner: park, then each earlier park of the chain
// as its reason, then each action on the chain with its outcome, which holds the planner's reason, then what changed since
// the chain's previous park. Each list is written under its label only when it has items.
func handOverText(park string, chain ParkHistory) string {
	var text strings.Builder
	text.WriteString(park)
	writeListLines(&text, "Earlier parks on this chain:", chain.Earlier)
	writeListLines(&text, "Planner actions on this chain:", chain.Actions)
	writeListLines(&text, "Changed since the chain's previous park:", chain.Changes)
	return text.String()
}

// writeListLines writes label, then each of items as a `- item` line, to text, when items is not empty.
func writeListLines(text *strings.Builder, label string, items []string) {
	if len(items) == 0 {
		return
	}
	text.WriteString("\n" + label)
	for _, item := range items {
		text.WriteString("\n- " + item)
	}
}
