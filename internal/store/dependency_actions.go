package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// SplitDependent selects replacements for one existing edge. Children are
// one-based positions in the proposal, never predicted task numbers.
type SplitDependent struct {
	Task     int64   `json:"task"`
	Children []int64 `json:"children"`
}

func (a EpicActionInput) editsDependencies() bool {
	return a.Kind == ActionReviseDependencies || a.Kind == ActionSplit && a.Dependents != nil
}

func (a EpicActionInput) hasDependencyFields() bool {
	return a.Kind == ActionReviseDependencies || a.DependsOn != nil || a.Dependents != nil
}

func (a EpicActionInput) mixedDependencyFields() bool {
	return a.Dependents != nil && a.Kind != ActionSplit ||
		a.DependsOn != nil && a.Kind != ActionReviseDependencies ||
		a.Kind == ActionReviseDependencies && a.Split != nil
}

// Keep the original arrays for ordinary splits. The object form of split_tasks
// records the new graph inputs and exactly which edges the planner replaced.
// A missing dependsOn must stay distinct from a deliberate empty replacement.
type dependencyEdit struct {
	Tasks      []SplitTask          `json:"tasks,omitempty"`
	DependsOn  []int64              `json:"dependsOn"`
	Dependents []SplitDependent     `json:"dependents"`
	Before     map[int64]priorEdges `json:"before"`
}

type priorEdges struct {
	IntegrationGroup int64  `json:"integrationGroup,omitempty"`
	Generation       int64  `json:"generation"`
	Attempt          int64  `json:"attempt,omitempty"`
	Step             string `json:"step,omitempty"`
	Stage            string `json:"stage,omitempty"`
	Dependencies     string `json:"dependencies"`
	Started          bool   `json:"started,omitempty"`
}

func encodeTaskAction(action EpicActionInput, before map[int64]priorEdges) (string, error) {
	if !action.editsDependencies() {
		return encodeList(action.Split)
	}
	data, err := json.Marshal(dependencyEdit{
		Tasks: action.Split, DependsOn: action.DependsOn, Dependents: action.Dependents, Before: before,
	})
	if err != nil {
		return "", fmt.Errorf("encode dependency edit: %w", err)
	}
	return string(data), nil
}

func decodeTaskAction(raw string) (dependencyEdit, error) {
	if !strings.HasPrefix(strings.TrimSpace(raw), "{") {
		tasks, err := decodeList[SplitTask](raw)
		return dependencyEdit{Tasks: tasks}, err
	}
	var edit dependencyEdit
	if err := json.Unmarshal([]byte(raw), &edit); err != nil {
		return dependencyEdit{}, fmt.Errorf("decode dependency edit: %w", err)
	}
	return edit, nil
}

// CheckDependencyActions validates the whole proposal against the planner's
// view. The same check runs on stored rows at settlement and again on use.
func CheckDependencyActions(tasks []ChangeTask, actions []EpicActionInput) error {
	if !slices.ContainsFunc(actions, EpicActionInput.hasDependencyFields) {
		return nil
	}
	graph := make(dependencyGraph, len(tasks))
	for i := range tasks {
		graph[tasks[i].Seq] = &tasks[i]
	}
	if err := graph.check(actions); err != nil {
		return err
	}
	return graph.checkConsumers(actions)
}

type dependencyGraph map[int64]*ChangeTask

// No graph edit may refer to a task which this return retires, or replace
// the same list twice. Check each intermediate graph in execution order.
func (g dependencyGraph) check(actions []EpicActionInput) error {
	retired := map[int64]bool{}
	revised := map[int64]bool{}
	for i, a := range actions {
		if a.mixedDependencyFields() {
			return fmt.Errorf("actions[%d] %s: omit unrelated graph fields", i, a.Kind)
		}
		switch a.Kind {
		case ActionSplit, ActionFailTask:
			if retired[a.Task] {
				return fmt.Errorf("actions[%d] retires T%d twice", i, a.Task)
			}
			retired[a.Task] = true
		case ActionSendBack:
			revised[a.Task] = true
		}
	}
	return g.checkOrder(actions, retired, revised)
}

func (g dependencyGraph) checkOrder(actions []EpicActionInput, retired, revised map[int64]bool) error {
	splits := map[int64]bool{}
	for i, a := range actions {
		if a.Kind == ActionSplit {
			splits[a.Task] = true
		}
		if a.Kind == ActionReviseDependencies && g[a.Task] != nil {
			for _, dep := range g[a.Task].DependsOn {
				if splits[dep] {
					return fmt.Errorf("revise T%d before splitting T%d, or select children in dependents", a.Task, dep)
				}
			}
		}
		if !a.editsDependencies() {
			continue
		}
		var err error
		if a.Kind == ActionSplit {
			err = g.checkSelections(a, retired, revised)
		} else {
			err = g.revise(a, retired, revised)
		}
		if err != nil {
			return fmt.Errorf("actions[%d] %s: %w", i, a.Kind, err)
		}
	}
	return nil
}

// Check live state in the brief and again when each action is taken.
// A writer may have started during the turn. Inserting a well-formed
// request still preserves independent tasks and decisions in that turn.
func (g dependencyGraph) checkConsumers(actions []EpicActionInput) error {
	for i, a := range actions {
		if err := g.checkCurrent(a); err != nil {
			return fmt.Errorf("actions[%d] %s: %w", i, a.Kind, err)
		}
	}
	return nil
}

func (g dependencyGraph) checkCurrent(a EpicActionInput) error {
	if a.Kind == ActionSplit && a.editsDependencies() {
		parent := g[a.Task]
		if parent.Status != taskOpen {
			return fmt.Errorf("split needs an open task")
		}
		if err := checkSplitClaims(PlannerAction{EpicActionInput: a}, parent.Requirements); err != nil {
			return err
		}
	}
	for _, seq := range a.DependsOn {
		if status := g[seq].Status; status != taskOpen && status != taskDone {
			return fmt.Errorf("depends_on names unavailable T%d; use an open or done task", seq)
		}
	}
	for _, seq := range a.consumers() {
		task := g[seq]
		if task == nil || task.Status != taskOpen || !AwaitsPrerequisites(*task) || task.Batch != "" {
			return fmt.Errorf("task T%d needs an open, unstarted try", seq)
		}
	}
	return nil
}

func (a EpicActionInput) consumers() []int64 {
	if a.Kind == ActionReviseDependencies {
		return []int64{a.Task}
	}
	targets := make([]int64, 0, len(a.Dependents))
	for _, dep := range a.Dependents {
		targets = append(targets, dep.Task)
	}
	return targets
}

func (g dependencyGraph) editable(seq int64, retired, revised map[int64]bool) error {
	task := g[seq]
	switch {
	case seq <= 0 || task == nil || retired[seq]:
		return fmt.Errorf("task T%d must be an existing open task that stays open", seq)
	case revised[seq]:
		return fmt.Errorf("task T%d already has a dependency edit or send_back in this turn", seq)
	}
	revised[seq] = true
	return nil
}

func (g dependencyGraph) revise(a EpicActionInput, retired, revised map[int64]bool) error {
	if err := g.editable(a.Task, retired, revised); err != nil {
		return err
	}
	if a.DependsOn == nil {
		return fmt.Errorf("give depends_on, including [] to remove all prerequisites")
	}
	seen := map[int64]bool{}
	for _, seq := range a.DependsOn {
		task := g[seq]
		switch {
		case seq <= 0 || task == nil || retired[seq]:
			return fmt.Errorf("depends_on names unavailable T%d; use an open or done task", seq)
		case seen[seq]:
			return fmt.Errorf("depends_on repeats T%d", seq)
		}
		seen[seq] = true
	}
	// Never modify the prompt snapshot or the rows another action will compare.
	target := *g[a.Task]
	target.DependsOn = a.DependsOn
	g[a.Task] = &target
	return g.checkCycle(a.Task)
}

// A cycle introduced by a list replacement passes through its target.
// Include live orchestrator waits. Completed waits are history.
func (g dependencyGraph) checkCycle(target int64) error {
	seen := map[int64]bool{}
	// Entering any member waits for every live peer. Only an actual
	// prerequisite or hold can close a cycle, never membership alone.
	members := make(map[int64][]int64)
	for _, t := range g {
		if t.IntegrationGroup != 0 && t.Status != TaskSplit {
			members[t.IntegrationGroup] = append(members[t.IntegrationGroup], t.Seq)
		}
	}
	queue := []int64{target}
	for len(queue) > 0 {
		seq := queue[0]
		queue = queue[1:]
		task := g[seq]
		if task == nil || seen[seq] {
			continue
		}
		seen[seq] = true
		if peers := members[task.IntegrationGroup]; len(peers) > 0 {
			queue = append(queue, peers...)
			delete(members, task.IntegrationGroup)
		}
		next := task.DependsOn
		if task.Status == taskOpen && task.Build.Held == dependencyWait {
			after, err := decodeSeqs(task.Build.After)
			if err != nil {
				return fmt.Errorf("task T%d after_tasks: %w", seq, err)
			}
			next = slices.Concat(next, after)
		}
		if slices.ContainsFunc(next, func(dep int64) bool {
			key := g[target].IntegrationGroup
			return dep == target || (g[dep] != nil && key != 0 && g[dep].IntegrationGroup == key)
		}) {
			return fmt.Errorf("dependency cycle through T%d and T%d", target, seq)
		}
		queue = append(queue, next...)
	}
	return nil
}

func (g dependencyGraph) checkSelections(a EpicActionInput, retired, revised map[int64]bool) error {
	parent := g[a.Task]
	if parent == nil || len(a.Split) < minSplitDescendants {
		return fmt.Errorf("split needs an open task and at least two children")
	}
	action := PlannerAction{EpicActionInput: a}
	if err := checkSplitFiles(action); err != nil {
		return err
	}
	for _, dep := range a.Dependents {
		if err := g.editable(dep.Task, retired, revised); err != nil {
			return err
		}
		if !slices.Contains(g[dep.Task].DependsOn, a.Task) {
			return fmt.Errorf("task T%d does not depend on T%d", dep.Task, a.Task)
		}
		if err := dep.checkPositions(len(a.Split)); err != nil {
			return err
		}
	}
	// Each child inherits the parent's prerequisites. Selecting a nonempty
	// subset preserves reachability through the parent.
	return g.checkCycle(a.Task)
}

func (dep SplitDependent) checkPositions(count int) error {
	if len(dep.Children) == 0 {
		return fmt.Errorf("give children for T%d", dep.Task)
	}
	seen := map[int64]bool{}
	for _, child := range dep.Children {
		if child < 1 || child > int64(count) || seen[child] {
			return fmt.Errorf("task T%d children must be distinct positions from 1 to %d", dep.Task, count)
		}
		seen[child] = true
	}
	return nil
}

func (g dependencyGraph) before(a EpicActionInput) map[int64]priorEdges {
	prior := make(map[int64]priorEdges)
	add := func(seq int64) {
		task := g[seq]
		prior[seq] = priorEdges{
			IntegrationGroup: task.IntegrationGroup,
			Generation:       task.Generation,
			Dependencies:     encodeSeqs(task.DependsOn),
			Attempt:          task.Build.Attempt,
			Step:             task.Build.Step,
			Stage:            task.Build.Stage,
			Started:          task.Status != taskOpen || !AwaitsPrerequisites(*task) || task.Batch != "",
		}
	}
	add(a.Task)
	for _, dep := range a.Dependents {
		add(dep.Task)
	}
	return prior
}

func storedDependencyGraph(
	ctx context.Context, q *sqlcgen.Queries, epic string, actions []EpicActionInput,
) (dependencyGraph, error) {
	if !slices.ContainsFunc(actions, EpicActionInput.hasDependencyFields) {
		return dependencyGraph{}, nil
	}
	rows, err := q.ListEpicTasks(ctx, epic)
	if err != nil {
		return nil, fmt.Errorf("read task graph of %s: %w", epic, err)
	}
	rungs, err := q.ListEpicTaskRungs(ctx, epic)
	if err != nil {
		return nil, fmt.Errorf("read current task attempts: %w", err)
	}
	byTask := taskRungsOf(rungs)
	graph := make(dependencyGraph, len(rows))
	for _, row := range rows {
		deps, group, readErr := decodeTaskLinks(row.DependsOn)
		if readErr != nil {
			return nil, fmt.Errorf("task T%d dependencies: %w", row.Seq, readErr)
		}
		graph[row.Seq] = &ChangeTask{Seq: row.Seq, Status: row.Status, Generation: row.Generation, DependsOn: deps,
			IntegrationGroup: group, Build: buildOf(row), Batch: row.Batch, Rungs: byTask[row.Seq]}
	}
	for _, a := range actions {
		if a.Kind == ActionSplit && a.Dependents != nil && graph[a.Task] != nil {
			claims, readErr := claimsOf(ctx, q, epic, a.Task)
			if readErr != nil {
				return nil, readErr
			}
			graph[a.Task].Requirements = claims
		}
	}
	if err = maps.Clone(graph).check(actions); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrBadDependency, err)
	}
	return graph, nil
}

func checkDependencySteps(ctx context.Context, q *sqlcgen.Queries, epic string, targets []int64) error {
	for _, seq := range targets {
		steps, err := openTaskSteps(ctx, q, epic, seq)
		if err != nil {
			return err
		}
		if len(steps) > 0 {
			return RefusalError(fmt.Sprintf("task T%d has a running step", seq))
		}
	}
	return nil
}

func recheckDependencyEdit(ctx context.Context, q *sqlcgen.Queries, head sqlcgen.Epic, action PlannerAction) error {
	if !action.editsDependencies() {
		return nil
	}
	if head.Paused != 0 || !LivePhase(head.Phase) || head.Parked != "" && ParkClass(head.ParkClass).HeldFromPlanner() {
		return RefusalError("cannot edit dependencies while the Change is paused, held or no longer live")
	}
	latest, err := q.MaxEpicTurnSeq(ctx, action.Epic)
	if err != nil {
		return fmt.Errorf("read latest turn of %s: %w", action.Epic, err)
	}
	if latest > action.Turn {
		return RefusalError("a newer planner turn has started; read the current tasks")
	}
	graph, err := storedDependencyGraph(ctx, q, action.Epic, []EpicActionInput{action.EpicActionInput})
	if errors.Is(err, ErrBadDependency) {
		return RefusalError(err.Error())
	}
	if err != nil {
		return err
	}
	if checkErr := graph.checkCurrent(action.EpicActionInput); checkErr != nil {
		return RefusalError(checkErr.Error())
	}
	if stepErr := checkDependencySteps(ctx, q, action.Epic, action.consumers()); stepErr != nil {
		return stepErr
	}
	if !maps.Equal(action.before, graph.before(action.EpicActionInput)) {
		return RefusalError("task work or dependencies changed; read the current tasks before revising them")
	}
	return graph.checkAdmission(ctx, q, action)
}

// The interpreter may already have handed unblocked tasks to a build
// drive before it drains actions. A drive has no per-task receipt until
// the build starts. Never add a prerequisite under an admitted writer.
func (g dependencyGraph) checkAdmission(ctx context.Context, q *sqlcgen.Queries, action PlannerAction) error {
	if action.Kind != ActionReviseDependencies {
		return nil
	}
	previous := g[action.Task].DependsOn
	if !slices.ContainsFunc(action.DependsOn, func(seq int64) bool { return !slices.Contains(previous, seq) }) {
		return nil
	}
	call, err := q.GetOpenHostCall(ctx, action.Epic)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read current build drive: %w", err)
	}
	if call.Call != "run build" {
		return nil
	}
	for _, seq := range previous {
		blocked, readErr := stillBlocked(ctx, q, action.Epic, g[seq])
		if readErr != nil {
			return readErr
		}
		if blocked {
			return nil
		}
	}
	return RefusalError(
		fmt.Sprintf("T%d may already be admitted to the running build; check its state", action.Task))
}

// A prior, unfinished integration keeps the consumer out of the drive.
// An ended failed batch can still be reachable. Without a reachability
// observation do not assume that the writer was blocked.
func stillBlocked(ctx context.Context, q *sqlcgen.Queries, epic string, task *ChangeTask) (bool, error) {
	if task == nil {
		return false, nil
	}
	if task.Status == taskOpen || task.Batch == "" {
		return true, nil
	}
	run, err := q.GetEpicNodeRun(ctx, sqlcgen.GetEpicNodeRunParams{Epic: epic, Path: task.Batch})
	if errors.Is(err, sql.ErrNoRows) {
		return true, nil
	}
	if err != nil {
		return false, fmt.Errorf("read prerequisite batch: %w", err)
	}
	return run.State != NodeEnded || composition(NodeRun{Kind: run.Kind, Result: run.Result}, task.Seq) == nil, nil
}

func writeDependencies(ctx context.Context, q *sqlcgen.Queries, epic string, seq, group int64, deps []int64) error {
	links, linkErr := encodeTaskLinks(deps, group)
	if linkErr != nil {
		return linkErr
	}
	if err := q.SetEpicTaskDependsOn(ctx, sqlcgen.SetEpicTaskDependsOnParams{
		DependsOn: links, Epic: epic, Seq: seq,
	}); err != nil {
		return fmt.Errorf("set dependencies of T%d of %s: %w", seq, epic, err)
	}
	return nil
}

func splitDependencySummary(action PlannerAction) string {
	parts := make([]string, 1, 1+len(action.Dependents))
	parts[0] = fmt.Sprintf("split T%d", action.Task)
	for _, dep := range action.Dependents {
		parts = append(parts, fmt.Sprintf("T%d needs children %v", dep.Task, dep.Children))
	}
	return strings.Join(parts, ", ")
}

const dependencyWait = "waiting"

// AwaitsPrerequisites reports whether the current try still waits for its prerequisites.
// An already running try is not held retroactively when a predecessor reopens.
func AwaitsPrerequisites(task ChangeTask) bool {
	b := task.Build
	if b.Step != "" || b.Refs != "" || b.Revision != "" || b.Rerun > 0 {
		return false
	}
	if notStarted(b) {
		return true
	}
	for _, rung := range task.Rungs {
		if rung.Rung == RungOf(b) {
			return rung.Kind == RungApproach || rung.MovedBy != MovedByFailTask
		}
	}
	return false
}
