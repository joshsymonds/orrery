package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// minSplitDescendants is the fewest descendants a split may give a task.
const minSplitDescendants = 2

// splitTask splits the task action names into the descendants action holds, in the caller's write, as CarryOutAction
// describes. The task must be open, on whatever try it is on, and a descendant of a split may split as any task may. The
// split has at least two descendants, each with files, and no file in two descendants or twice in one. The descendants'
// files need not be the task's files: a descendant may name a file the task did not own, and the task's files need not
// all be taken. Each Requirement the task claims is claimed by exactly one descendant, and no descendant claims a
// Requirement the task does not. Any other split is a RefusalError and writes nothing.
//
// The write sets the task's status to TaskSplit and removes its claim rows, so its claims move to its descendants. It
// inserts each descendant as an open ordinary task with the next seqs, planned on the action's turn, with its title,
// deliverable, gate, evidence item, files, test changes, claims and contributions as given, with the task's depends_on,
// and with the task as its SplitFrom. A descendant has no build, and no build child run, as the task reopenDesign
// inserts has none; it starts on rung 1 like any fresh task, and starting it is not done here. Each depends_on edge
// takes its selected children or all descendants by default. Active after_tasks always take all descendants. An
// orchestrator's question the task's build holds, still open, is overtaken as `T<seq> moved on without its answer: it
// was split into T<a>, T<b>`, since a split task never runs again (overtakeAsk). It returns the ids of the task's steps
// with no end, for the runner to stop.
func splitTask(
	ctx context.Context, queries *sqlcgen.Queries, action PlannerAction, at time.Time,
) ([]string, error) {
	if err := checkSplit(ctx, queries, action); err != nil {
		return nil, err
	}
	if err := writeSplit(ctx, queries, action, at); err != nil {
		return nil, err
	}
	return openTaskSteps(ctx, queries, action.Epic, action.Task)
}

// writeSplit writes the split of action in the caller's write, once checkSplit allows it: the task is ended as split, its
// claim rows are removed, its descendants are inserted, the tasks that depend on it are rewired to them, and the open
// question its build holds is overtaken at at.
func writeSplit(ctx context.Context, queries *sqlcgen.Queries, action PlannerAction, at time.Time) error {
	task, readErr := queries.GetEpicTask(ctx, sqlcgen.GetEpicTaskParams{Epic: action.Epic, Seq: action.Task})
	if readErr != nil {
		return fmt.Errorf("read task %d of epic %s: %w", action.Task, action.Epic, readErr)
	}
	if err := setTaskStatus(ctx, queries, action.Epic, action.Task, TaskSplit); err != nil {
		return err
	}
	if err := queries.DeleteEpicTaskRequirements(ctx, sqlcgen.DeleteEpicTaskRequirementsParams{
		Epic: action.Epic, Task: action.Task,
	}); err != nil {
		return fmt.Errorf("remove claims of task %d of epic %s: %w", action.Task, action.Epic, err)
	}
	seqs, err := insertDescendants(ctx, queries, action, task.DependsOn)
	if err != nil {
		return err
	}
	if rewireErr := rewireDependents(ctx, queries, action, seqs); rewireErr != nil {
		return rewireErr
	}
	return overtakeAsk(ctx, queries, action.Epic, action.Task, buildOf(task), splitHow(seqs), at)
}

// splitHow says how a split into the descendants seqs moved its task on, for the question it overtakes:
// `it was split into T<a>, T<b>`, the descendants in seq order.
func splitHow(seqs []int64) string {
	names := make([]string, len(seqs))
	for i, seq := range seqs {
		names[i] = fmt.Sprintf("T%d", seq)
	}
	return "it was split into " + strings.Join(names, ", ")
}

// insertDescendants inserts each descendant of action as the next task seqs of its epic, in order, in the caller's
// write, each with the depends_on of the split task, dependsOn, and returns those seqs.
func insertDescendants(
	ctx context.Context, queries *sqlcgen.Queries, action PlannerAction, dependsOn string,
) ([]int64, error) {
	highest, err := queries.MaxEpicTaskSeq(ctx, action.Epic)
	if err != nil {
		return nil, fmt.Errorf("read task count of epic %s: %w", action.Epic, err)
	}
	seqs := make([]int64, len(action.Split))
	err = insertInOrder(action.Split, func(position int64, descendant SplitTask) error {
		seqs[position-1] = highest + position
		return insertDescendant(ctx, queries, action, seqs[position-1], descendant, dependsOn)
	})
	return seqs, err
}

// checkSplit returns a RefusalError when the split of action may not be carried out, and reads the task and its claims
// and files to decide it. It writes nothing.
func checkSplit(ctx context.Context, queries *sqlcgen.Queries, action PlannerAction) error {
	task, err := queries.GetEpicTask(ctx, sqlcgen.GetEpicTaskParams{Epic: action.Epic, Seq: action.Task})
	if errors.Is(err, sql.ErrNoRows) {
		return RefusalError(fmt.Sprintf("task %d of epic %s does not exist", action.Task, action.Epic))
	}
	if err != nil {
		return fmt.Errorf("read task %d of epic %s: %w", action.Task, action.Epic, err)
	}
	if task.Status != taskOpen {
		return notOpenRefusal(action.Epic, action.Task, task.Status)
	}
	if len(action.Split) < minSplitDescendants {
		return RefusalError(fmt.Sprintf("the split of task %d of epic %s has fewer than two descendants",
			action.Task, action.Epic))
	}
	if refusal := checkSplitFiles(action); refusal != nil {
		return refusal
	}
	claims, err := claimsOf(ctx, queries, action.Epic, action.Task)
	if err != nil {
		return err
	}
	return checkSplitClaims(action, claims)
}

// checkSplitFiles returns a RefusalError unless each descendant of action has files, and no file is named twice, either
// within one descendant or by two of them. The descendants' files need not be the files the task holds.
func checkSplitFiles(action PlannerAction) error {
	owner := map[string]int{}
	for i, descendant := range action.Split {
		if len(descendant.Files) == 0 {
			return RefusalError(fmt.Sprintf("descendant %d of the split of task %d has no files", i+1, action.Task))
		}
		for _, file := range descendant.Files {
			j, taken := owner[file]
			switch {
			case taken && j == i:
				return RefusalError(fmt.Sprintf("descendant %d of the split of task %d names %s twice",
					i+1, action.Task, file))
			case taken:
				return RefusalError(fmt.Sprintf("file %s is in descendants %d and %d of the split of task %d",
					file, j+1, i+1, action.Task))
			}
			owner[file] = i
		}
	}
	return nil
}

// checkSplitClaims returns a RefusalError unless each Requirement a descendant of action claims is one of claims, the
// Requirements the task claims, and each of claims is claimed by exactly one descendant entry.
func checkSplitClaims(action PlannerAction, claims []string) error {
	counts := map[string]int{}
	for i, descendant := range action.Split {
		for _, requirement := range descendant.Claims {
			if !slices.Contains(claims, requirement) {
				return RefusalError(fmt.Sprintf(
					"descendant %d of the split of task %d claims %s, which the task does not",
					i+1, action.Task, requirement))
			}
			counts[requirement]++
		}
	}
	for _, requirement := range claims {
		if counts[requirement] != 1 {
			return RefusalError(fmt.Sprintf(
				"requirement %s of task %d is claimed %d times by the split, not exactly once",
				requirement, action.Task, counts[requirement]))
		}
	}
	return nil
}

// claimsOf returns the Requirements task seq of epic claims, in position order.
func claimsOf(ctx context.Context, queries *sqlcgen.Queries, epic string, seq int64) ([]string, error) {
	rows, err := queries.ListEpicTaskRequirements(ctx, epic)
	if err != nil {
		return nil, fmt.Errorf("read task requirements of epic %s: %w", epic, err)
	}
	var claims []string
	for _, row := range rows {
		if row.Task == seq {
			claims = append(claims, row.Requirement)
		}
	}
	return claims, nil
}

// insertDescendant stores descendant as the open task seq of the epic of action, planned on action's turn and split
// from action's task, with its files, claims, contributions and test changes, and with the depends_on of the split
// task, dependsOn, in the caller's write.
func insertDescendant(
	ctx context.Context, queries *sqlcgen.Queries, action PlannerAction, seq int64, descendant SplitTask,
	dependsOn string,
) error {
	epic := action.Epic
	item, err := encodeItem(descendant.Evidence)
	if err != nil {
		return fmt.Errorf("evidence of task %d of epic %s: %w", seq, epic, err)
	}
	proofs, proofErr := encodeList(descendant.AdditionalEvidence)
	if proofErr != nil {
		return fmt.Errorf("additional evidence of split: %w", proofErr)
	}
	if err = queries.InsertEpicTask(ctx, sqlcgen.InsertEpicTaskParams{
		Writer: descendant.Writer, WriterReason: descendant.WriterReason, AdditionalEvidence: proofs,
		Epic: epic, Seq: seq, Turn: action.Turn, Title: descendant.Title, Deliverable: descendant.Deliverable,
		Gate: descendant.Gate, Evidence: item, DependsOn: dependsOn,
	}); err != nil {
		return fmt.Errorf("insert task %d of epic %s: %w", seq, epic, err)
	}
	if err = queries.SetEpicTaskSplitFrom(ctx, sqlcgen.SetEpicTaskSplitFromParams{
		SplitFrom: action.Task, Epic: epic, Seq: seq,
	}); err != nil {
		return fmt.Errorf("split from of task %d of epic %s: %w", seq, epic, err)
	}
	if err = appendTaskFiles(ctx, queries, epic, seq, descendant.Files); err != nil {
		return fmt.Errorf("files of task %d of epic %s: %w", seq, epic, err)
	}
	if err = insertInOrder(descendant.Claims, func(position int64, requirement string) error {
		return queries.InsertEpicTaskRequirement(ctx, sqlcgen.InsertEpicTaskRequirementParams{
			Epic: epic, Task: seq, Position: position, Requirement: requirement,
		})
	}); err != nil {
		return fmt.Errorf("requirements of task %d of epic %s: %w", seq, epic, err)
	}
	if err = insertInOrder(descendant.Contributes, func(position int64, requirement string) error {
		return queries.InsertEpicTaskContribute(ctx, sqlcgen.InsertEpicTaskContributeParams{
			Epic: epic, Task: seq, Position: position, Requirement: requirement,
		})
	}); err != nil {
		return fmt.Errorf("contributes of task %d of epic %s: %w", seq, epic, err)
	}
	if err = insertInOrder(descendant.TestChanges, func(position int64, path string) error {
		return queries.InsertEpicTaskTestChange(ctx, sqlcgen.InsertEpicTaskTestChangeParams{
			Epic: epic, Task: seq, Position: position, Path: path,
		})
	}); err != nil {
		return fmt.Errorf("test changes of task %d of epic %s: %w", seq, epic, err)
	}
	return nil
}

// TaskSplits maps retired tasks to their direct replacements in sequence order.
type TaskSplits map[int64][]int64

// Resolve replaces each chosen task in place, including through later splits.
// Keep an incomplete split visible to the caller as an unresolved prerequisite.
// A split can only create higher sequence numbers, so it cannot lead back to an ancestor.
func (splits TaskSplits) Resolve(chosen []int64) []int64 {
	return splits.resolve(chosen, minSplitDescendants)
}

// A validated edge selection may name just one child of a complete split.
func (splits TaskSplits) resolve(chosen []int64, minimum int) []int64 {
	var resolved []int64
	seen := make(map[int64]bool)
	var visit func(int64)
	visit = func(seq int64) {
		if seen[seq] {
			return
		}
		seen[seq] = true
		children := splits[seq]
		if len(children) < minimum || slices.Min(children) <= seq {
			resolved = append(resolved, seq)
			return
		}
		for _, child := range children {
			visit(child)
		}
	}
	for _, seq := range chosen {
		visit(seq)
	}
	return resolved
}

// rewireDependents updates plan edges and current waits independently, in the split transaction.
// After a wait ends, after_tasks records history and must stay as it was.
func rewireDependents(ctx context.Context, queries *sqlcgen.Queries, action PlannerAction, seqs []int64) error {
	epic, task := action.Epic, action.Task
	selected := selectedChildren(action.Dependents, seqs)
	tasks, err := queries.ListEpicTasks(ctx, epic)
	if err != nil {
		return fmt.Errorf("read tasks of epic %s: %w", epic, err)
	}
	splits := TaskSplits{task: seqs}
	for _, row := range tasks {
		dependsOn, group, decodeErr := decodeTaskLinks(row.DependsOn)
		if decodeErr != nil {
			return fmt.Errorf("depends on of task %d of epic %s: %w", row.Seq, epic, decodeErr)
		}
		if slices.Contains(dependsOn, task) {
			children := selected[row.Seq]
			if len(children) == 0 {
				children = seqs
			}
			next := TaskSplits{task: children}.resolve(dependsOn, 1)
			if opErr := writeDependencies(ctx, queries, epic, row.Seq, group, next); opErr != nil {
				return opErr
			}
		}
		if moveErr := rewireTaskWait(ctx, queries, row, task, splits); moveErr != nil {
			return moveErr
		}
	}
	return nil
}

// Positions have already been checked against this proposal. Resolve
// them only after the transaction has assigned the actual task numbers.
func selectedChildren(dependents []SplitDependent, seqs []int64) map[int64][]int64 {
	selected := make(map[int64][]int64)
	for _, dep := range dependents {
		for _, pos := range dep.Children {
			selected[dep.Task] = append(selected[dep.Task], seqs[pos-1])
		}
	}
	return selected
}

func rewireTaskWait(
	ctx context.Context,
	queries *sqlcgen.Queries,
	row sqlcgen.EpicTask,
	task int64,
	splits TaskSplits,
) error {
	epic := row.Epic
	if row.Status != taskOpen || row.Held != dependencyWait {
		return nil
	}
	after, decodeErr := decodeSeqs(row.AfterTasks)
	if decodeErr != nil {
		return fmt.Errorf("after tasks of task %d of epic %s: %w", row.Seq, epic, decodeErr)
	}
	if slices.Contains(after, task) {
		from := buildOf(row)
		to := from
		to.After = encodeSeqs(splits.Resolve(after))
		if moveErr := moveTask(ctx, queries, epic, row.Seq, from, to); moveErr != nil {
			return moveErr
		}
	}
	return nil
}
