package interpret

import (
	"slices"

	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/workflow"
)

// engineer drives a commission at the workflow's work boundary. The Engineer
// discovers and assembles contributions inside one workspace. The controller
// records that submission, then applies the pinned checks to it, in order.
// A request for a decision can still wake planning. Only an actual revision
// that creates other work needs the plan's scheduling and settlement.
func (p pass) engineer(def workflow.Node, run store.NodeRun) []Action {
	epic := p.rows.Epic
	if !epic.DirectAssignment() {
		return nil
	}
	if len(epic.Tasks) != 1 {
		return p.plan(def, run, kinds.Plan{}.Decide(kinds.Node{Def: def, Run: run}, p.rows))
	}
	if p.rows.Pending != 0 || p.rows.Actions != 0 || slices.ContainsFunc(epic.Turns, turnIsRunning) {
		return []Action{{Kind: ActRun, Path: run.Path, NodeKind: kindPlan}}
	}
	if epic.OpenQuestions != 0 {
		return nil
	}
	work := epic.Tasks[0]
	path := run.Path + "/work"
	child, exists := p.byPath[path]
	if work.Status == taskOpen {
		if !exists {
			build, ok := firstBuild(def.Body)
			if !ok {
				return nil
			}
			return []Action{{Kind: ActStart, Runs: []store.NodeRun{{
				ID: store.NodeRunID(epic.ID, path, run.Round, "assignment"), Path: path, Node: build.ID,
				Kind: kindBuild, Task: work.Seq, Round: run.Round,
			}}}}
		}
		if child.State == store.NodeEnded {
			return []Action{{Kind: ActRebuild, Path: path, Task: work.Seq, Attempt: child.Attempt}}
		}
		return p.decideChildren(workflow.Node{ID: child.Node, Kind: kindBuild}, path)
	}
	if exists && child.State == store.NodeRunning {
		return []Action{{Kind: ActEnd, Ends: []store.NodeEnd{{Path: path}}}}
	}
	checks := slices.DeleteFunc(slices.Clone(def.Body), func(n workflow.Node) bool { return n.Kind == kindBuild })
	actions, settled := p.walk(checks, scope{prefix: run.Path + "/candidate/", round: run.Round, where: planBody})
	if !settled {
		return actions
	}
	return p.complete(def, run, kinds.Action{Kind: kinds.ActEnd, Outcome: "complete"})
}
