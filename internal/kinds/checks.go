package kinds

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/joshsymonds/orrery/internal/store"
)

// The parts a node run's work ids are derived from: the check of a gate or command, the step of an agent, and each
// Requirement's evidence run, which is named by the Requirement's id.
const (
	checkPart = "check"
	stepPart  = "step"
)

// Gate is the gate kind. Its run's check runs the gate, and the run ends passed when the check ran, exited 0 and did
// not time out.
type Gate struct{}

// Command is the command kind. Its run's check runs the command's argv and it decides as Gate does.
type Command struct{}

// Cost is the cost kind. Its run's check measures the epic's first Done gate at the base, and the run ends passed once
// the check has ended, whatever it exited: the cost is measured, never judged.
type Cost struct{}

// Evidence is the evidence kind. It ends passed when every Requirement that names an evidence item has an ended run
// that passed.
type Evidence struct{}

// Owned is the owned kind. It ends passed when every path its run recorded is owned by its paths.
type Owned struct{}

// Agent is the agent kind. Its run's step is a read-only agent step, and the run ends passed when the step ends done.
type Agent struct{}

// Decide decides a gate run as checkRun does, with its failed checks triaged.
func (Gate) Decide(node Node, rows Rows) Action {
	return checkRun(node, rows, true)
}

// Decide decides a command run as checkRun does, with its failed checks triaged.
func (Command) Decide(node Node, rows Rows) Action {
	return checkRun(node, rows, true)
}

// Decide decides a cost run as checkRun does, and ends it passed once its check has ended, with the same output: a
// check that exits nonzero still passes, since the cost is measured and never judged, so its checks are not triaged.
func (Cost) Decide(node Node, rows Rows) Action {
	act := checkRun(node, rows, false)
	if act.Kind == ActEnd {
		act.Outcome = outcomePassed
	}
	return act
}

// checkRun decides a gate or command run: it prepares the run's revision, starts its check, waits while the check runs,
// and starts the check's rerun when the check was lost at a restart. With triaged set, a check that ran and failed,
// whatever it exited, is triaged (triageAction), and is rerun when its triage found the failure in its environment or a
// flake. Without it, a check that exited store.EnvironmentExit is rerun unless it failed the same way as an earlier run
// of its part. Otherwise it checks the run's refs, and ends passed or failed on the check, a failure's output led by
// what its triage found and why its part was not rerun (chainNote).
func checkRun(node Node, rows Rows, triaged bool) Action {
	run := node.Run
	if run.Revision == "" {
		return prepare(rows)
	}
	check, end := checkChain(run, rows, checkPart, triaged)
	switch {
	case end.outcome == chainNone:
		return Action{Kind: ActStart, IDs: []string{end.id}}
	case end.outcome == chainRunning:
		return Action{Kind: ActNone}
	case end.outcome == chainTriage:
		return triageAction(run, rows, end, gateOf(node))
	case !run.RefsChecked:
		return Action{Kind: ActRefs}
	}
	return checkEnd(check, chainNote(rows.Triages, end))
}

// gateOf returns the name of the gate a gate node runs, and "" for a node that names none, such as a command.
func gateOf(node Node) string {
	if node.Def.Settings == nil {
		return ""
	}
	return node.Def.Settings.Gate
}

// chainOutcome is how a run of a part ended, as the walk over the reruns of the part reads it.
type chainOutcome int

const (
	// chainNone is a run that has not started.
	chainNone chainOutcome = iota
	// chainRunning is a run that has started and has not ended.
	chainRunning
	// chainLost is a run lost at a restart, which is never the change's doing, so the next run of the part follows it.
	chainLost
	// chainEnvironment is a run that no triage judges and that exited store.EnvironmentExit without timing out, failing
	// otherwise than every earlier run of the part did, so the next run of the part follows it.
	chainEnvironment
	// chainEnded is a run that ended any other way, which is decided as it always was. A run that stopped the walk for
	// no progress (chainEnd.stalled) is one too.
	chainEnded
	// chainTriage is a check that ran and failed, whose failure a triage judges and has not yet judged. Its triage
	// decides whether its part is rerun.
	chainTriage
	// chainTriagedEnvironment is a check whose triage found the failure in the environment the gate ran in, and
	// chainTriagedFlake one whose triage found that the gate failed by chance. The next run of the part follows each.
	chainTriagedEnvironment
	chainTriagedFlake
)

// chainEnd is where a walk over the runs of a part stopped: the work id and the work of the run that decides the part,
// how that run ended, the work ids of the runs of the part before it in order, and stalled, why the walk did not rerun
// a run whose kind of failure reruns, when it repeated an earlier run of the part with nothing changed. A stalled run
// decides its part as chainEnded, and its reason is part of the failure the planner reads.
type chainEnd struct {
	id, work string
	outcome  chainOutcome
	before   []string
	stalled  string
}

// chainWalk walks the runs of part at run's attempt, the first run and then each rerun of it in turn, and returns where
// it stopped: the run that decides part, with how that run ended. outcome gives how the run with a work id ended, given
// before, the work ids of every run of the part before it in order (none for the first run), and why it stalled when it
// repeated one of them with nothing changed. Every earlier run is given, not only the one just before it, so a failure
// that comes back after another one is caught too. A run that ends where rerunsAfter says the next run of the part
// follows is passed over, so the walk stops at the first run that decides. No count stops it: only a run that decides,
// or one that repeats an earlier run. A run lost at a restart just after the run before it was lost too repeats it: a
// loss is never the change's doing, but a check that takes orreryd down with it would loop through restarts, so the
// second loss in a row at the same commit, with no run between them that got further, decides the part as chainEnded
// with the reason lostStall gives, for the planner.
func chainWalk(
	run store.NodeRun, part string, outcome func(id string, before []string) (chainOutcome, string),
) chainEnd {
	var end chainEnd
	previous := chainNone
	for k := 0; ; k++ {
		end.work = runWork(part, k)
		end.id = store.NodeWorkID(run.ID, run.Attempt, end.work)
		end.outcome, end.stalled = outcome(end.id, end.before)
		if end.outcome == chainLost && previous == chainLost {
			end.outcome, end.stalled = chainEnded, lostStall(end.before[len(end.before)-1])
		}
		if !rerunsAfter(end.outcome) {
			return end
		}
		end.before = append(end.before, end.id)
		previous = end.outcome
	}
}

// lostStall returns why a run lost at a restart was not run again: earlier, the run of its part just before it, was
// lost at a restart too, at the same commit, so it may be what takes orreryd down.
func lostStall(earlier string) string {
	return fmt.Sprintf(
		"it was lost at a restart as the run %s before it was, at the same commit with no run between them getting "+
			"further, so it may be what takes orreryd down and it was not run again", earlier,
	)
}

// rerunsAfter reports whether a run that ended with outcome is followed by a rerun of its part: one lost at a restart,
// one no triage judges that exited store.EnvironmentExit, and a triaged check whose triage found its environment or a
// flake. A run that repeated an earlier run reads chainEnded, so it is followed by none.
func rerunsAfter(outcome chainOutcome) bool {
	switch outcome {
	case chainLost, chainEnvironment, chainTriagedEnvironment, chainTriagedFlake:
		return true
	case chainNone, chainRunning, chainEnded, chainTriage:
		return false
	}
	return false
}

// checkOutcome returns how the check with id ended, as a walk over the reruns of a part that no triage judges reads it,
// given before, the ids of the checks of the part before it. A check that exited store.EnvironmentExit without timing
// out is chainEnvironment, unless it failed the same way as one of them (store.EnvironmentRepeated): then it is
// chainEnded, with the reason environmentStall gives.
func checkOutcome(checks []store.NodeCheck, id string, before []string) (chainOutcome, string) {
	check, ok := checkByID(checks, id)
	switch {
	case !ok:
		return chainNone, ""
	case check.State == store.NodeRunning:
		return chainRunning, ""
	case check.NotRun == store.BaselineScopeChanged:
		// The receiver still needs a measurement. Let its own interpreter
		// respect holds and resolve placement again under a new work ID.
		return chainEnvironment, ""
	case check.NotRun == store.LostAtRestart:
		return chainLost, ""
	case check.NotRun == "" && store.EnvironmentExited(check.Exit, check.TimedOut):
		for _, earlier := range before {
			if prior, found := checkByID(checks, earlier); found && store.EnvironmentRepeated(check, prior) {
				return chainEnded, environmentStall(earlier)
			}
		}
		return chainEnvironment, ""
	}
	return chainEnded, ""
}

// evidenceOutcome returns how the evidence run with id ended, as a walk over the reruns of a part reads it, given
// before, the ids of the runs of the part before it. A run that exited store.EnvironmentExit without timing out is
// chainEnvironment, unless it failed the same way as one of them (store.EnvironmentRepeatedRun): then it is chainEnded,
// with the reason environmentStall gives.
func evidenceOutcome(runs []store.EvidenceRun, id string, before []string) (chainOutcome, string) {
	run, ok := evidenceByID(runs, id)
	switch {
	case !ok:
		return chainNone, ""
	case run.State != runEnded:
		return chainRunning, ""
	case run.NotCaptured == store.LostAtRestart:
		return chainLost, ""
	case store.EnvironmentExited(run.Exit, run.TimedOut):
		for _, earlier := range before {
			if prior, found := evidenceByID(runs, earlier); found && store.EnvironmentRepeatedRun(run, prior) {
				return chainEnded, environmentStall(earlier)
			}
		}
		return chainEnvironment, ""
	}
	return chainEnded, ""
}

// environmentStall returns why a run that exited store.EnvironmentExit was not run again: it failed the same way as
// the earlier run of its part with the id earlier, at the same commit with the same stderr once normalized, so nothing
// changed between the two runs. The failure the planner reads quotes that stderr: a check's output holds it, and an
// evidence run's reason holds its newest lines (store.EnvironmentNotCaptured).
func environmentStall(earlier string) string {
	return fmt.Sprintf(
		"it exited %d, its gate's word that its environment failed it, as the earlier run %s did at the same commit "+
			"with the same stderr, so nothing changed between the runs and it was not run again",
		store.EnvironmentExit, earlier,
	)
}

// checkChain returns the check among rows.Checks that decides part of run, with where the walk over its reruns stopped.
// With triaged set, a check that ran and failed is read with its triage (triagedOutcome), and without it as
// checkOutcome reads it. See chainWalk.
func checkChain(run store.NodeRun, rows Rows, part string, triaged bool) (store.NodeCheck, chainEnd) {
	end := chainWalk(run, part, func(id string, before []string) (chainOutcome, string) {
		if triaged {
			return triagedOutcome(rows, id, before)
		}
		return checkOutcome(rows.Checks, id, before)
	})
	check, _ := checkByID(rows.Checks, end.id)
	return check, end
}

// evidenceChain returns the evidence run that decides part of run, with where the walk over its reruns stopped. See
// chainWalk.
func evidenceChain(run store.NodeRun, runs []store.EvidenceRun, part string) (store.EvidenceRun, chainEnd) {
	end := chainWalk(run, part, func(id string, before []string) (chainOutcome, string) {
		return evidenceOutcome(runs, id, before)
	})
	evidence, _ := evidenceByID(runs, end.id)
	return evidence, end
}

// EvidenceRunID returns the work id of the evidence run that decides part of run, as Evidence.Decide reads it: the
// first run, or the rerun that a loss at a restart or a store.EnvironmentExit started. It is the first run's id when no
// run of part is stored.
func EvidenceRunID(run store.NodeRun, runs []store.EvidenceRun, part string) string {
	_, end := evidenceChain(run, runs, part)
	return end.id
}

// chainNote returns the line a failure's text carries for the part end names: what its triage found (triageNote), then
// why its last run was not rerun when it repeated an earlier run (chainEnd.stalled), joined by "; ". It returns "" when
// neither is so.
func chainNote(triages []store.GateTriage, end chainEnd) string {
	var parts []string
	if note := triageNote(triages, end); note != "" {
		parts = append(parts, note)
	}
	if end.stalled != "" {
		parts = append(parts, end.stalled)
	}
	return strings.Join(parts, "; ")
}

// checkEnd ends a check's run failed when the check did not run, with why, then note after "; " when note is set.
// Otherwise it ends passed when the check
// exited 0 without timing out, and failed when not, and its output is its stdout and stderr. A failure's output starts
// with note, on a line of its own, when note is set.
func checkEnd(check store.NodeCheck, note string) Action {
	if check.NotRun != "" {
		output := check.NotRun
		if note != "" {
			output += "; " + note
		}
		return Action{Kind: ActEnd, Outcome: outcomeFailed, Output: output}
	}
	output := streams(check.Stdout, check.Stderr)
	if checkPassed(check) {
		return Action{Kind: ActEnd, Outcome: outcomePassed, Output: output}
	}
	if note != "" {
		output = streams(note, output)
	}
	return Action{Kind: ActEnd, Outcome: outcomeFailed, Output: output}
}

// streams returns stdout and stderr as one output: stdout, then stderr after a newline when both are set.
func streams(stdout, stderr string) string {
	if stdout == "" || stderr == "" {
		return stdout + stderr
	}
	return stdout + "\n" + stderr
}

// prepare returns none while the epic is paused or parked, and prepare otherwise: a paused or parked epic starts no
// work, so its runs record no revision.
func prepare(rows Rows) Action {
	if rows.Epic.Paused || rows.Epic.Parked != "" {
		return Action{Kind: ActNone}
	}
	return Action{Kind: ActPrepare}
}

// atBase is the at setting of a node that runs at the epic's base, as the built-in epic's red node does.
const atBase = "base"

// Decide decides an evidence run. It ends passed with a note when no Requirement names an evidence item. Otherwise it
// runs the items of the Requirements not marked read after release (preReleaseItems), and ends passed with a note when
// every item is marked: a node at base says so as it did before, and any other node says none runs before release.
// Otherwise it prepares the run's revision, starts a run for each Requirement that has none, and starts the rerun of a
// capture lost at a restart or that exited store.EnvironmentExit, unless it repeated an earlier run of its Requirement
// (evidenceOutcome). Otherwise it waits until every run has ended, checks the run's refs, and ends passed when every
// run passed.
func (Evidence) Decide(node Node, rows Rows) Action {
	if len(itemRequirements(rows.Epic.Requirements)) == 0 {
		return Action{Kind: ActEnd, Outcome: outcomePassed, Output: "no Requirement names an evidence item"}
	}
	items := preReleaseItems(rows.Epic.Requirements)
	if len(items) == 0 {
		note := "every Requirement's evidence item is read after release, so none runs before release"
		if runsAtBase(node) {
			note = "every Requirement's evidence item is read after release, so none runs at base"
		}
		return Action{Kind: ActEnd, Outcome: outcomePassed, Output: note}
	}
	if node.Run.Revision == "" {
		return prepare(rows)
	}
	var ids, missing []string
	runs := make([]store.EvidenceRun, 0, len(items))
	stalled := make([]string, 0, len(items))
	for _, item := range items {
		run, end := evidenceChain(node.Run, rows.Evidence, item.ID)
		switch end.outcome {
		case chainNone:
			ids = append(ids, end.id)
			missing = append(missing, item.ID)
		case chainRunning, chainLost, chainEnvironment, chainEnded, chainTriage, chainTriagedEnvironment,
			chainTriagedFlake:
			runs = append(runs, run)
			stalled = append(stalled, end.stalled)
		}
	}
	if len(ids) > 0 {
		return Action{Kind: ActStart, IDs: ids, Items: missing}
	}
	for _, run := range runs {
		if run.State != runEnded {
			return Action{Kind: ActNone}
		}
	}
	if !node.Run.RefsChecked {
		return Action{Kind: ActRefs}
	}
	return evidenceEnd(items, runs, stalled)
}

// itemRequirements returns the Requirements that name an evidence item, in contract order.
func itemRequirements(requirements []store.ChangeRequirement) []store.ChangeRequirement {
	var items []store.ChangeRequirement
	for _, requirement := range requirements {
		if !reflect.ValueOf(requirement.Item).IsZero() {
			items = append(items, requirement)
		}
	}
	return items
}

// runsAtBase reports whether node is a node whose at setting is base. A node with no settings is not.
func runsAtBase(node Node) bool {
	return node.Def.Settings != nil && node.Def.Settings.At == atBase
}

// preReleaseItems returns the Requirements that name an evidence item, in contract order, except those whose item is
// marked read after release: the epic reads those only once it is released (afterReleaseCheck). It returns a new slice.
func preReleaseItems(requirements []store.ChangeRequirement) []store.ChangeRequirement {
	return slices.DeleteFunc(itemRequirements(requirements), func(requirement store.ChangeRequirement) bool {
		return requirement.Item.AfterRelease
	})
}

// evidenceEnd ends passed when every run passed, failed otherwise. Its output has one line per Requirement in items
// order, naming the run's phase and whether it passed, then for a run that did not pass why (captureWhy): the
// reason it captured nothing, which for a brief its gatherer left is the gatherer's note, or its verdict and its
// judge's reason, so the planner reads it. Then, for a run that was not rerun because it repeated an earlier run, why:
// stalled holds that reason for each run, "" for one that did not stall.
func evidenceEnd(items []store.ChangeRequirement, runs []store.EvidenceRun, stalled []string) Action {
	outcome := outcomePassed
	lines := make([]string, 0, len(runs))
	for i, run := range runs {
		verdict := outcomePassed
		if !run.Passed {
			verdict, outcome = outcomeFailed+": "+captureWhy(run), outcomeFailed
		}
		line := fmt.Sprintf("%s %s: %s", items[i].ID, run.Phase, verdict)
		if stalled[i] != "" {
			line += "; " + stalled[i]
		}
		lines = append(lines, line)
	}
	return Action{Kind: ActEnd, Outcome: outcome, Output: strings.Join(lines, "\n")}
}

// Decide decides an owned run. It starts while the run has no result. It ends passed when every changed path its
// result lists is owned, and failed, listing the paths that are not, when one is not. A result that is not a JSON list
// of paths ends failed.
func (Owned) Decide(node Node, _ Rows) Action {
	if node.Run.Result == "" {
		return Action{Kind: ActStart}
	}
	var changed []string
	if err := json.Unmarshal([]byte(node.Run.Result), &changed); err != nil {
		return Action{
			Kind: ActEnd, Outcome: outcomeFailed, Output: "owned result is not a JSON list of paths: " + err.Error(),
		}
	}
	var outside []string
	for _, path := range changed {
		if !owns(node.Def.Settings.Paths, path) {
			outside = append(outside, path)
		}
	}
	if len(outside) > 0 {
		return Action{Kind: ActEnd, Outcome: outcomeFailed, Output: strings.Join(outside, "\n")}
	}
	return Action{Kind: ActEnd, Outcome: outcomePassed}
}

// owns reports whether path is one of paths, or lies under a path that ends in a slash.
func owns(paths []string, path string) bool {
	return slices.ContainsFunc(paths, func(owned string) bool {
		return path == owned || (strings.HasSuffix(owned, "/") && strings.HasPrefix(path, owned))
	})
}

// Decide decides an agent run. It prepares the run's revision, starts its step, waits while the step runs, and ends
// passed when the step ends done. Its output is the step's end, with its result when it is done and its reason when it
// is not. A run whose start was refused for good has no step and has its refusal as its result, so it ends failed with
// that result.
func (Agent) Decide(node Node, rows Rows) Action {
	if node.Run.Revision == "" {
		return prepare(rows)
	}
	id := store.NodeWorkID(node.Run.ID, node.Run.Attempt, stepPart)
	i := slices.IndexFunc(rows.Steps, func(step store.StepRow) bool { return step.ID == id })
	if i < 0 {
		if node.Run.Result != "" {
			return Action{Kind: ActEnd, Outcome: outcomeFailed, Output: node.Run.Result}
		}
		return Action{Kind: ActStart}
	}
	step := rows.Steps[i]
	switch step.End {
	case "":
		return Action{Kind: ActNone}
	case stepDone:
		return Action{Kind: ActEnd, Outcome: outcomePassed, Output: step.End + ": " + step.Result}
	default:
		return Action{Kind: ActEnd, Outcome: outcomeFailed, Output: step.End + ": " + step.Reason}
	}
}
