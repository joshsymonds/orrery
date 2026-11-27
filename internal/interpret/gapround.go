package interpret

import (
	"fmt"
	"slices"
	"strings"

	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/workflow"
)

// phaseEndedWithGaps is the phase an epic ends in with a gap left, which a conclusion's ending carries with its
// question.
const phaseEndedWithGaps = "ended_with_gaps"

// gapTriggerPrefix is the prefix of the trigger a gap round writes for each live gap, which wakes the planner with the
// gap's cause.
const gapTriggerPrefix = "gap:"

// gapPlanRuns returns the plan runs the conclusion run started for its gap rounds, one for each round, in store order.
func (p pass) gapPlanRuns(run store.NodeRun) []store.NodeRun {
	var plans []store.NodeRun
	prefix := run.Path + "/G"
	for _, plan := range p.rows.Runs {
		if plan.Kind == kindPlan && strings.HasPrefix(plan.Path, prefix) {
			plans = append(plans, plan)
		}
	}
	return plans
}

// gapPlan returns the gap round's plan run of the conclusion run that has not ended, with replanPlan's node, and
// whether there is one. A workflow with no replan plan has none, since no gap round starts one.
func (p pass) gapPlan(run store.NodeRun) (workflow.Node, store.NodeRun, bool) {
	def, ok := replanPlan(p.flow.Nodes)
	if !ok {
		return workflow.Node{}, store.NodeRun{}, false
	}
	for _, plan := range p.gapPlanRuns(run) {
		if plan.State != store.NodeEnded {
			return def, plan, true
		}
	}
	return workflow.Node{}, store.NodeRun{}, false
}

// gapRounding decides a conclusion run whose gap round's plan has not ended: a running plan as replanning decides a
// release's plan, and a parked one gives no action. It reports false when the conclusion has no such plan, and its
// kind decides it.
func (p pass) gapRounding(run store.NodeRun) ([]Action, bool) {
	planDef, plan, open := p.gapPlan(run)
	if !open {
		return nil, false
	}
	if plan.State == store.NodeParked {
		return nil, true
	}
	return p.running(planDef, plan, scope{where: topLevel}), true
}

// gapRound returns the conclusion's action for act, a gap round. The round starts replanPlan's plan under the
// conclusion's path, as G<n>, where n is one more than the plan runs the conclusion started for its gap rounds before.
// The plan starts with the mark kinds.PlanMark gives, with a trigger for each live gap that carries the gap's cause,
// and each live gap is given a turn of its own. When the previous gap round changed nothing (stillGapRound), the
// cause of each live gap that round gave a turn also says so, after its first line. A workflow with no replan plan
// cannot plan a gap, so the conclusion ends with gaps and asks the owner.
func (p pass) gapRound(run store.NodeRun, act kinds.Action) Action {
	def, ok := replanPlan(p.flow.Nodes)
	if !ok {
		body, question := kinds.GapEnding(p.rows)
		return Action{
			Kind: ActConclude, Path: run.Path, Attempt: run.Attempt, Phase: phaseEndedWithGaps, Output: body,
			Question: question,
		}
	}
	plans := p.gapPlanRuns(run)
	path := fmt.Sprintf("%s/G%d/%s", run.Path, len(plans)+1, def.ID)
	epic := p.rows.Epic.ID
	out := Action{Kind: ActGapRound, Runs: []store.NodeRun{{
		Path: path, ID: store.NodeRunID(epic, path, run.Round, "start"), Node: def.ID, Kind: kindPlan,
		Round: run.Round, Mark: kinds.PlanMark(p.rows),
	}}}
	still := len(plans) > 0 && p.stillGapRound(plans[len(plans)-1])
	for _, gap := range act.Gaps {
		cause := kinds.GapCause(gap, p.rows.Review)
		if still && p.gapGivenBy(gap.Key, plans[len(plans)-1]) {
			first, rest, _ := strings.Cut(cause, "\n")
			cause = first + "\n" + stillGapLine(len(plans)) + "\n" + rest
		}
		out.Triggers = append(out.Triggers, store.NodeTrigger{
			ID:    gapTriggerPrefix + store.NodeRunID(epic, path, run.Round, gap.Key),
			Cause: cause,
		})
		out.GapTurns = append(out.GapTurns, store.GapTurn{
			Gap: gap.Key, Turn: int64(kinds.GapTurnCount(gap.Key, p.rows.GapTurns)) + 1, Reason: gap.Reason,
		})
	}
	return out
}

// stillGapRound reports whether the gap round whose plan run is plan changed nothing a gap is read from: no task is the
// plan's (kinds.PlanTask), and no review rerun and no evidence amendment is of a planner turn above the plan's mark. A
// gap that such a round gave a turn, and that is live again, is as it was before the round.
func (p pass) stillGapRound(plan store.NodeRun) bool {
	if slices.ContainsFunc(p.rows.Epic.Tasks, func(task store.EpicTask) bool {
		return kinds.PlanTask(task, plan, p.rows.Runs)
	}) {
		return false
	}
	if slices.ContainsFunc(p.rows.Reruns, func(rerun store.ReviewRerun) bool { return rerun.Turn > plan.Mark }) {
		return false
	}
	return !slices.ContainsFunc(p.rows.Epic.Amendments, func(amendment store.EvidenceAmendment) bool {
		return amendment.Turn > plan.Mark
	})
}

// gapGivenBy reports whether the gap round whose plan run is plan gave the gap with key a turn: a gap turn of key
// recorded when that round started, in the write that started the plan, or later.
func (p pass) gapGivenBy(key string, plan store.NodeRun) bool {
	return slices.ContainsFunc(p.rows.GapTurns, func(turn store.GapTurn) bool {
		return turn.Gap == key && !turn.Created.Before(plan.Started)
	})
}

// stillGapLine returns the line a gap's cause carries after its first when gap round G<round> gave the gap a turn and
// changed nothing (stillGapRound).
func stillGapLine(round int) string {
	return fmt.Sprintf(
		"no progress: gap round G%d gave this gap a turn, and its turns planned no task, reran no reviewer and "+
			"amended no evidence, so the gap is as it was; plan the work that clears it, return rerun_review for a "+
			"reviewer whose cause is fixed, amend evidence where the contract allows, or declare it in unresolvable",
		round)
}
