package interpret

import (
	"fmt"
	"regexp"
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
// and each live gap is given turn n of its own, with its reason. When the previous gap round gave a gap a turn and
// made no progress on it (stalledGap), the gap's cause also says so, on the line after its first. A workflow with no
// replan plan cannot plan a gap, so the conclusion ends with gaps and asks the owner.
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
	round := len(plans) + 1
	path := fmt.Sprintf("%s/G%d/%s", run.Path, round, def.ID)
	epic := p.rows.Epic.ID
	out := Action{Kind: ActGapRound, Runs: []store.NodeRun{{
		Path: path, ID: store.NodeRunID(epic, path, run.Round, "start"), Node: def.ID, Kind: kindPlan,
		Round: run.Round, Mark: kinds.PlanMark(p.rows),
	}}}
	for _, gap := range act.Gaps {
		cause := kinds.GapCause(gap, p.rows.Review)
		if len(plans) > 0 && p.stalledGap(gap, plans[len(plans)-1], int64(len(plans))) {
			first, rest, more := strings.Cut(cause, "\n")
			cause = first + "\n" + stillGapLine(len(plans))
			if more {
				cause += "\n" + rest
			}
		}
		out.Triggers = append(out.Triggers, store.NodeTrigger{
			ID:    gapTriggerPrefix + store.NodeRunID(epic, path, run.Round, gap.Key),
			Cause: cause,
		})
		out.GapTurns = append(out.GapTurns, store.GapTurn{Gap: gap.Key, Turn: int64(round), Reason: gap.Reason})
	}
	return out
}

// stalledGap reports whether the gap round whose plan run is plan, round previous of the conclusion, gave gap a turn,
// turn previous of the gap, and made no progress on it. A round makes progress on a gap when one of its planner turns
// acted (actedIn) and the acting showed: the stored base moved, as a passed batch under the plan moves it
// (baseMovedIn), or the gap's reason changed from the one the round gave it, read with its step ids left out
// (sameReason). A rerun that gives the same gap at the same stored base, and a task that ends as a gap again with the
// same failure, are no progress.
func (p pass) stalledGap(gap kinds.Gap, plan store.NodeRun, previous int64) bool {
	i := slices.IndexFunc(p.rows.GapTurns, func(turn store.GapTurn) bool {
		return turn.Gap == gap.Key && turn.Turn == previous
	})
	if i < 0 {
		return false
	}
	if !p.actedIn(plan) {
		return true
	}
	return !p.baseMovedIn(plan) && sameReason(p.rows.GapTurns[i].Reason, gap.Reason)
}

// actedIn reports whether a planner turn of the gap round whose plan run is plan acted on the epic's work: a task is the
// plan's (kinds.PlanTask), or a review rerun or an evidence amendment is of a planner turn above the plan's mark.
func (p pass) actedIn(plan store.NodeRun) bool {
	if slices.ContainsFunc(p.rows.Epic.Tasks, func(task store.EpicTask) bool {
		return kinds.PlanTask(task, plan, p.rows.Runs)
	}) {
		return true
	}
	if slices.ContainsFunc(p.rows.Reruns, func(rerun store.ReviewRerun) bool { return rerun.Turn > plan.Mark }) {
		return true
	}
	return slices.ContainsFunc(p.rows.Epic.Amendments, func(amendment store.EvidenceAmendment) bool {
		return amendment.Turn > plan.Mark
	})
}

// baseMovedIn reports whether the gap round whose plan run is plan moved the epic's stored base: an integrate run under
// the plan ended passed with a revision, which a passed batch advances the branch to.
func (p pass) baseMovedIn(plan store.NodeRun) bool {
	return slices.ContainsFunc(p.rows.Runs, func(run store.NodeRun) bool {
		return run.Kind == kindIntegrate && strings.HasPrefix(run.Path, plan.Path+"/") &&
			run.State == store.NodeEnded && run.Outcome == outcomePassed && run.Revision != ""
	})
}

// stepIDs matches a step or work id in a gap's reason: 32 lowercase hex digits, as store.NodeWorkID gives them.
var stepIDs = regexp.MustCompile(`\b[0-9a-f]{32}\b`)

// sameReason reports whether two reasons of a gap are the same once each step id in them is read as the same, since a
// rerun's steps have ids of their own (kinds.walkTries names them).
func sameReason(a, b string) bool {
	return stepIDs.ReplaceAllString(a, "<step>") == stepIDs.ReplaceAllString(b, "<step>")
}

// stillGapLine returns the line a gap's cause carries after its first when gap round G<round> gave the gap a turn and
// made no progress on it (stalledGap).
func stillGapLine(round int) string {
	return fmt.Sprintf(
		kinds.NoProgressPrefix+"gap round G%d gave this gap a turn, and neither moved the stored base nor changed the gap, so "+
			"the gap is as it was; a rerun_review alone gives it again, so plan the work that clears it, send back or "+
			"amend evidence where the contract allows, or declare it in unresolvable",
		round,
	)
}
