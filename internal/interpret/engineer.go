package interpret

import (
	"slices"
	"strconv"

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
	if p.rows.Pending != 0 || p.rows.Actions != 0 || slices.ContainsFunc(epic.Turns, turnIsRunning) {
		return []Action{{Kind: ActRun, Path: run.Path, NodeKind: kindPlan}}
	}
	if epic.OpenQuestions != 0 || kinds.Amending(p.rows) {
		return nil
	}
	work := epic.Tasks[0]
	if len(epic.Tasks) != 1 {
		// An explicit split adds independent scheduled work. Keep driving
		// any open commission under its own identity alongside that work.
		acts := p.plan(def, run, kinds.Plan{}.Decide(kinds.Node{Def: def, Run: run}, p.rows))
		if work.Status == taskOpen && work.Generation == 0 {
			return append(acts, p.driveEngineer(run, work)...)
		}
		return acts
	}
	if work.Status == taskOpen {
		return p.driveEngineer(run, work)
	}
	checks := slices.DeleteFunc(slices.Clone(def.Body), func(n workflow.Node) bool { return n.Kind == kindBuild })
	prefix := run.Path + "/candidate/"
	if work.Generation != 0 {
		// A send_back retains the old batch and its rejected receipts.
		// Only checks belonging to the new submission can settle it.
		prefix += "g" + strconv.FormatInt(work.Generation, 10) + "/"
	}
	actions, settled := p.walk(checks, scope{prefix: prefix, round: run.Round, where: planBody})
	if !settled {
		return actions
	}
	return p.complete(def, run, kinds.Action{Kind: kinds.ActEnd, Outcome: "complete"})
}

// The commission itself owns execution. The work record supplies the
// checkpoint for retries, receipts and authorizations. There is no child
// lifecycle to create, reopen or settle.
func (p pass) driveEngineer(run store.NodeRun, work store.ChangeTask) []Action {
	if p.rows.Epic.Base == "" || kinds.Ended(p.rows.Epic.Phase) {
		return nil
	}
	return []Action{{Kind: ActRun, Path: run.Path, NodeKind: store.EngineerRun, Task: work.Seq}}
}
