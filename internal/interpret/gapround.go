package interpret

import (
	"fmt"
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

// noProgressPrefix opens the line a gap's cause carries after its first when an earlier gap round left the gap as it is
// now (stalledRounds).
const noProgressPrefix = "no progress: "

// gapRound returns the conclusion's action for act, a gap round. The round starts replanPlan's plan under the
// conclusion's path, as G<n>, where n is one more than the plan runs the conclusion started for its gap rounds before.
// The plan starts with the mark kinds.PlanMark gives, with a trigger for each live gap that carries the gap's cause,
// and each live gap is given turn n of its own, with its reason, the epic's stored base and its signature
// (kinds.GapSignature). When an earlier turn of a gap had the same stored base and the same signature, the gap is as
// it was then, and its cause says so on the line after its first, with what each such round's turns did
// (stalledRounds, stillGapLine). A workflow with no replan plan cannot plan a gap, so the conclusion ends with gaps and
// asks the owner.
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
	base := p.rows.Epic.StoredBase
	for _, gap := range act.Gaps {
		signature := kinds.GapSignature(gap.Key, p.rows)
		cause := kinds.GapCause(gap, p.rows.Review)
		if stalled := p.stalledRounds(gap.Key, base, signature); len(stalled) > 0 {
			first, rest, more := strings.Cut(cause, "\n")
			cause = first + "\n" + p.stillGapLine(plans, stalled, base, signature)
			if more {
				cause += "\n" + rest
			}
		}
		out.Triggers = append(out.Triggers, store.NodeTrigger{
			ID:    gapTriggerPrefix + store.NodeRunID(epic, path, run.Round, gap.Key),
			Cause: cause,
		})
		out.GapTurns = append(out.GapTurns, store.GapTurn{
			Gap: gap.Key, Turn: int64(round), Reason: gap.Reason, Base: base, Signature: signature,
		})
	}
	return out
}

// stalledRounds returns, in round order, the gap rounds whose turn of the gap with key had base, the stored base the
// epic holds now, and signature, the gap's signature now: each round since which nothing changed for the gap. Every
// earlier turn of the gap is compared, so a gap that cycles between signatures at one stored base is stalled too, and
// another gap's work that moved the stored base moved it for every gap. A turn with no signature, one recorded before
// turns had them, matches none.
func (p pass) stalledRounds(key, base, signature string) []int64 {
	if signature == "" {
		return nil
	}
	var rounds []int64
	for _, turn := range p.rows.GapTurns {
		if turn.Gap == key && turn.Base == base && turn.Signature == signature {
			rounds = append(rounds, turn.Turn)
		}
	}
	return rounds
}

// stillGapLine returns the line a gap's cause carries after its first when the gap rounds stalled left it as it is now,
// at stored base base with signature: `no progress: ` and the rounds, then what the planner turns of each gap round
// from the first of them to the last before this one did, its tasks, its review reruns and its evidence amendments,
// or that they did none of them (roundActs).
func (p pass) stillGapLine(plans []store.NodeRun, stalled []int64, base, signature string) string {
	names := make([]string, 0, len(stalled))
	for _, round := range stalled {
		names = append(names, fmt.Sprintf("G%d", round))
	}
	var acts []string
	for round := stalled[0]; round <= int64(len(plans)); round++ {
		acts = append(acts, fmt.Sprintf("G%d %s", round, p.roundActs(plans[round-1])))
	}
	return fmt.Sprintf(
		"%sgap round %s gave this gap a turn at this same stored base %s with this same signature (%s), so the gap "+
			"is as it was then; since then: %s. Plan the work that fixes its cause, send back, amend evidence where "+
			"the contract allows, ask a question, rerun its reviewer once its cause is fixed, or declare it in "+
			"unresolvable",
		noProgressPrefix, strings.Join(names, ", "), base, signature, strings.Join(acts, "; "))
}

// roundActs returns what the planner turns of the gap round whose plan run is plan did: the tasks its plan holds
// (kinds.PlanTask), the reviewers its turns asked to rerun and the Requirements whose evidence they amended, each turn
// above the plan's mark, or `did nothing` when they did none of them.
func (p pass) roundActs(plan store.NodeRun) string {
	var parts []string
	for _, task := range p.rows.Epic.Tasks {
		if kinds.PlanTask(task, plan, p.rows.Runs) {
			parts = append(parts, fmt.Sprintf("planned T%d", task.Seq))
		}
	}
	for _, rerun := range p.rows.Reruns {
		if rerun.Turn > plan.Mark {
			parts = append(parts, "reran "+rerun.Reviewer)
		}
	}
	for _, amendment := range p.rows.Epic.Amendments {
		if amendment.Turn > plan.Mark {
			parts = append(parts, "amended "+amendment.Requirement)
		}
	}
	if len(parts) == 0 {
		return "did nothing"
	}
	return strings.Join(parts, ", ")
}
