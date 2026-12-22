package planner

import (
	"strings"
	"testing"
)

// ladderRoleOldFailTaskSentence is the fail_task sentence role.md gave before a failing task climbed a ladder. The role
// text no longer says it.
const ladderRoleOldFailTaskSentence = "fails it, so a new turn replaces it"

// ladderRoleFailTaskSentence is the sentence role.md gives the planner about fail_task, which ends the task it names as a
// gap and ends its current try with the reason as the cause.
const ladderRoleFailTaskSentence = "fail_task names an open task by its number and ends it as a gap: its current try " +
	"ends, with the reason as its cause."

// ladderRoleArgsSentence is the change_approach form role.md gives in the list of action args after amend_evidence's.
const ladderRoleArgsSentence = `change_approach {"task": <number>, "deliverable": "<the whole new deliverable>"}, ` +
	`with "item": {<the whole evidence item>} added when the approach changes the evidence, and with "files": ` +
	`[<the repository-relative paths the approach adds>] and "remove": [<the paths of the task's own files it drops>] ` +
	`when it changes the files.`

// ladderRoleChangeApproachSentence is the sentence role.md gives the planner about the change_approach action: it takes an
// open task on whatever try the task is on, and the unit running on the task stops.
const ladderRoleChangeApproachSentence = "change_approach writes the one change of approach of an open task, on whatever " +
	"try the task is on, its recarve: a version with source approach, which every agent on the task reads, holding " +
	"deliverable, the whole new deliverable, and item, when given, the whole new evidence item, which red judges at the " +
	"task's base; and files and remove, the files the version adds to the task and drops from it. Its reason states what " +
	"changes and why, and the unit running on the task stops."

// ladderRoleNeverReplacedSentence is the first sentence of the paragraph on failing tasks: a failing task is never
// replaced.
const ladderRoleNeverReplacedSentence = "Recover an open failing task in place unless you split it. " +
	"Until then it keeps its worktree and its work, and its tries are the record of its failures."

// ladderRoleTriesSentence is what each failure records, and which failures go straight back to the writer and which give
// the orchestrator a turn.
const ladderRoleTriesSentence = "Every failure the work causes records a try, with its cause, its gate, its step and its " +
	"tree. A confirmed finding or a failed ordinary capture that no earlier try of the task ended on goes straight back " +
	"to the same writer, with the failure in its brief and the spec unchanged. Any other failure, or the same one again, " +
	"gives the orchestrator a turn, which reads every try of the task in order."

// ladderRoleApproachTriggerSentence is the sentence on the task a park hands the planner for a change of approach, and on
// when it returns split in place of change_approach.
const ladderRoleApproachTriggerSentence = "A task that the orchestrator or a repeat hands you is judged from its tries, " +
	"its versions and its failure: return split when independently verifiable outcomes would resolve the failure, " +
	"or change_approach to revise the work in place; plan no replacement task."

// ladderRoleSplitArgsSentence is the sentence role.md gives the planner about the split action's args and descendants: it
// splits an open task on whatever try it is on.
const ladderRoleSplitArgsSentence = `split {"task": <number>, "tasks": [<descendants>]} splits an open task, on whatever ` +
	`try the task is on, into descendants in place of a change of approach, where each descendant is an object with ` +
	`title, deliverable, files, test_changes, claims, contributes, gate, writer, writer_reason, evidence and optional ` +
	`additional_evidence.`

// ladderRoleSplitEndsSentence is the sentence role.md gives the planner about what a split leaves of its task.
const ladderRoleSplitEndsSentence = "Between them the descendants take each of the task's claims once, each keeps the " +
	"task's depends_on, and they may name files the task did not own; the task ends split and never runs again."

// ladderRoleDescendantSentence gives descendants the same recovery choices as other open tasks.
const ladderRoleDescendantSentence = "An open descendant can itself be split when its work warrants it."

// ladderRoleGapTriggerSentence is the sentence on the trigger a task ended as a gap wakes the planner with, and on what
// a gap is.
const ladderRoleGapTriggerSentence = "A task that ends as a gap wakes you with the trigger T<n>-gap. " +
	"Do not plan a replacement for a gap. Until send_back reopens it, it keeps the Requirements it claims. " +
	"A plan whose only unbuilt Requirements are held by gaps ends " +
	"without parking, and the Change ends ended_with_gaps, naming each gap."

// ladderRoleClaimsSentence is the sentence on how a task that is open or ended as a gap holds its claims.
const ladderRoleClaimsSentence = "A task that is open or ended as a gap holds its claims."

// TestTaskLadderPlannerRoleDescribesLadder asserts that the role text describes the tries the build runs: the fail_task
// gap, change_approach, the failure that records each try and the orchestrator's turn on it, the task a park hands the
// planner, and the gap trigger.
func TestTaskLadderPlannerRoleDescribesLadder(t *testing.T) {
	t.Parallel()
	role := fullPlannerRole()
	if strings.Contains(role, ladderRoleOldFailTaskSentence) {
		t.Errorf("role text still says %q", ladderRoleOldFailTaskSentence)
	}
	for _, sentence := range []string{
		ladderRoleFailTaskSentence,
		ladderRoleArgsSentence,
		ladderRoleChangeApproachSentence,
		ladderRoleNeverReplacedSentence,
		ladderRoleTriesSentence,
		"the task parks and wakes you with the failure, so retry_task once its cause is gone",
		ladderRoleApproachTriggerSentence,
		ladderRoleGapTriggerSentence,
		ladderRoleClaimsSentence,
	} {
		assertRoleHasSentence(t, sentence)
	}
}

// TestTaskLadderPlannerRoleDescribesSplit asserts that the role text tells the planner the split action's args and
// descendants, what a split leaves of its task, and how to recover an open descendant.
func TestTaskLadderPlannerRoleDescribesSplit(t *testing.T) {
	t.Parallel()
	role := fullPlannerRole()
	for _, sentence := range []string{
		ladderRoleSplitArgsSentence,
		"Give at least two descendants with distinct titles and disjoint file lists.",
		ladderRoleSplitEndsSentence,
		ladderRoleDescendantSentence,
	} {
		assertRoleHasSentence(t, sentence)
	}
	if strings.Contains(role, "A descendant cannot be split again.") {
		t.Error("role text forbids splitting an open descendant")
	}
}
