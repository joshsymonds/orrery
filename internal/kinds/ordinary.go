package kinds

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/store"
)

// DeferredToRelease is the stage a planned verification leaves Requirement proof to.
const DeferredToRelease = "release"

// noCapture is why a planned selection chooses no Requirement capture.
const noCapture = "integration captures no Requirement, and the release proves each on the integrated candidate"

// SettlePlannedVerification returns the verification of a candidate settled from selection, the verification planner
// turn returned. Gate floors apply to its gates (SettleGates). A gate declared
// always runs, an unresolved gate runs and fails, and a Done gate the selection does not name runs. Its reproductions
// are settled against the batch's test items; a task integrator round reproduces nothing (VerifyScope.Round), so a
// round records none and ignores none. Integration captures no Requirement (DeferredToRelease), so each Requirement the
// selection names is ignored with why, and the planner is woken (ClosesPlan). The verification records turn's seq
// (Verification.Turn), so the run's later records read the same turn (PlannedTurn). A selection that is blank or does
// not decode makes the verification Unplanned and fails the run so the planner can choose again.
func SettlePlannedVerification(
	turn store.EpicTurn,
	selection string,
	gates []DoneGate,
	scope VerifyScope,
) Verification {
	source := PlannedSource(turn)
	if strings.TrimSpace(selection) == "" {
		return Verification{Step: source, Turn: turn.Seq, Unplanned: source + " returned no verification selection"}
	}
	chosen, why := decodeVerifyReturn(selection)
	if why != "" {
		return Verification{Step: source, Turn: turn.Seq, Unplanned: why}
	}
	settledGates, ignoredGates := SettleGates(gates, chosen.Gates)
	// The planner selected against the Change's tasks. Incoming work can
	// affect any gate, so record the override along with the original reason.
	if scope.TakeMain {
		for i := range settledGates {
			if !settledGates[i].Run {
				settledGates[i].Run, settledGates[i].Floor = true, FloorTakeMain
			}
		}
	}
	var (
		reproductions        []ReproductionChoice
		ignoredReproductions []string
	)
	if !scope.Round {
		reproductions, ignoredReproductions = settleReproductions(scope.Tests, chosen.Reproductions)
	}
	ignoredRequirements := make([]string, 0, len(chosen.Requirements))
	for _, id := range chosen.Requirements {
		ignoredRequirements = append(ignoredRequirements, "Requirement "+id+": "+noCapture)
	}
	return Verification{
		Step: source, Turn: turn.Seq, Deferred: DeferredToRelease, Gates: settledGates, Reproductions: reproductions,
		Ignored:         slices.Concat(ignoredGates, ignoredRequirements, ignoredReproductions),
		CompositionBase: scope.CompositionBase,
	}
}

// assignmentSource names a direct assignment as the source of a verification.
const assignmentSource = "Director assignment"

// FullSelection names no gate and no reproduction, so settlement runs every one.
const FullSelection = `{"gates":[]}`

// SettleAssignment returns the full verification of a direct assignment. It names the assignment and no planner turn.
func SettleAssignment(gates []DoneGate, scope VerifyScope) Verification {
	verified := SettlePlannedVerification(store.EpicTurn{}, FullSelection, gates, scope)
	verified.Step, verified.Assignment = assignmentSource, true
	return verified
}

// PlannedSource names planner turn as the source of a planned verification: `planner turn <seq> (step <id>)`.
func PlannedSource(turn store.EpicTurn) string {
	if turn.Assigned() {
		return assignmentSource
	}
	return fmt.Sprintf("planner turn %d (step %s)", turn.Seq, turn.Step)
}

// PlannedTurn returns the planner turn whose selection the first planned verification recorded on result, an integrate
// run's result, was read from, and 0 when none is recorded. A run's task integrator rounds record before its batch, so
// the first round's record is the first. Every later record of the run's attempt reads that turn, so a planner turn
// that lands between two records does not change what verifies the run.
func PlannedTurn(result string) int64 {
	return governing(result).Turn
}

// RunsAssignment reports whether that first record is a direct assignment's, which every later record then keeps.
func RunsAssignment(result string) bool {
	return governing(result).Assignment
}

// governing returns the first verification result records that names its authority, and otherwise the batch's.
func governing(result string) Verification {
	batch, rounds := recordedVerifications(result)
	for _, round := range rounds {
		if round.Turn != 0 || round.Assignment {
			return round.Verification
		}
	}
	if batch != nil {
		return *batch
	}
	return Verification{}
}

// PlannedSelectionRefusals returns why selection, the verification a planner return selects, is not one an
// integrate run settles as chosen (SettlePlannedVerification): it does not read as a planned selection does; a gate it
// names is not one of gates, the epic's Done gates, or is named twice; a Done gate is not named; it names a Requirement
// to capture, which integration never does; a reproduction names a Requirement with no test item, or one named twice;
// or it skips the reproduction of every test item the epic has, so the independent reviewer would have no output to
// judge (OrdinaryWitness) and the release could never be reviewed. No refusal is a selection the run records as the
// planner wrote it.
func PlannedSelectionRefusals(selection string, gates []string, requirements []store.ChangeRequirement) []string {
	chosen, why := decodeVerifyReturn(selection)
	if why != "" {
		return []string{why}
	}
	named := make([]string, 0, len(chosen.Gates))
	for _, choice := range chosen.Gates {
		named = append(named, choice.Gate)
	}
	refusals := namedOnce("gate", named, gates, "a Done gate of the epic")
	for _, gate := range gates {
		if !slices.Contains(named, gate) {
			refusals = append(refusals, "Done gate "+gate+" is not named: say whether it runs and why")
		}
	}
	for _, id := range chosen.Requirements {
		refusals = append(refusals, "requirement "+id+" cannot be chosen: "+noCapture+
			"; leave requirements out")
	}
	reproduced := make([]string, 0, len(chosen.Reproductions))
	for _, choice := range chosen.Reproductions {
		reproduced = append(reproduced, choice.Requirement)
	}
	tests := requirementIDs(testRequirements(requirements))
	refusals = append(refusals, namedOnce("reproduction", reproduced, tests,
		"a Requirement of the epic that names a test item")...)
	runs := func(id string) bool { return reproduces(chosen.Reproductions, id) }
	if len(tests) > 0 && !slices.ContainsFunc(tests, runs) {
		refusals = append(refusals, "every test item's reproduction is skipped ("+strings.Join(tests, ", ")+
			"), and the independent reviewer judges a reproduction's output, so the release could never be reviewed: "+
			"run at least one of them")
	}
	return refusals
}

// reproduces reports whether choices leave the test item id to run: no entry names it, or one runs it, since a run
// wins over a conflicting skip (settleReproductions).
func reproduces(choices []ReproductionChoice, id string) bool {
	named := false
	for _, choice := range choices {
		if choice.Requirement == id {
			if choice.Run {
				return true
			}
			named = true
		}
	}
	return !named
}

// namedOnce returns, in order, a line for each entry of names that is not in allowed, saying it is not what, and for
// each allowed name given again, saying it is named twice. entry is the kind of entry each line starts with.
func namedOnce(entry string, names, allowed []string, what string) []string {
	var lines []string
	for i, name := range names {
		switch {
		case !slices.Contains(allowed, name):
			lines = append(lines, entry+" "+name+" is not "+what)
		case slices.Contains(names[:i], name):
			lines = append(lines, entry+" "+name+" is named twice")
		}
	}
	return lines
}

// UnplannedVerification returns the verification of a candidate for which no planner turn returned a selection, why.
func UnplannedVerification(source, why string) Verification {
	return Verification{Step: source, Unplanned: why}
}

// unplannedCause is the cause an integrate run fails with when its verification has no planner selection.
func unplannedCause(verified Verification) string {
	return "the planner chose no verification for the candidate: " + verified.Unplanned
}

// plannedOutcome settles a planned batch whose Done gates passed and whose reproductions of tests have ended. A
// reproduction the independent reviewer cannot judge (reproductionShortfall) fails the batch with its name and
// why, so the planner chooses the recovery. Otherwise the batch advances with a line for each reproduction, what ran
// where and how it exited, and then the line that no Requirement is proven at integration (deferredProof). No
// reproduction's exit is a cause: whether the test caught the defect is the reviewer's judgment.
func plannedOutcome(run store.NodeRun, rows Rows, tests []reproduction, lines, leftOut []string) Action {
	var causes []string
	for _, test := range tests {
		check, _, _ := reproCheck(rows.Checks, run, test.ref)
		if why := reproductionShortfall(check, test.item); why != "" {
			causes = append(causes, "the reproduction of "+test.ref+
				" did not complete, so the independent reviewer has no output of it to judge: "+why)
			continue
		}
		lines = append(lines, fmt.Sprintf(
			"reproduction %s ran %s's test files on the epic's base %s (overlay %s) and exited %d; "+
				"the independent reviewer judges what it shows",
			test.ref, run.Revision, rows.Epic.Base, check.Revision, check.Exit))
	}
	return settle(run, causes, append(lines, deferredProof(rows)...), leftOut)
}

// reproductionShortfall returns why check, the reproduction of item the integrate run decides on (reproCheck), gives the
// independent reviewer nothing to judge, and "" when it does: it ended, ran, was not stopped by a ruling, did not time
// out, did not exit store.EnvironmentExit, names the overlay revision it ran at, and ran the argv and limit item
// names. The reviewer uses this same check.
func reproductionShortfall(check store.NodeCheck, item evidence.Item) string {
	switch {
	case check.State != store.NodeEnded:
		return "it has not ended"
	case check.NotRun == store.LostAtRestart:
		return "it was lost at a restart right after the run before it was, so it was not run again"
	case check.NotRun != "":
		return "it did not run: " + clip(check.NotRun)
	case check.Stopped != "":
		return "a ruling stopped it: " + clip(check.Stopped)
	case check.TimedOut:
		return "it ran past its limit and was killed"
	case check.Exit == store.EnvironmentExit:
		return fmt.Sprintf("it exited %d, which reports a failure of its environment, not of the test",
			store.EnvironmentExit)
	case check.Revision == "":
		return "it names no overlay revision it ran at"
	case !slices.Equal(check.Argv, item.Capture):
		return fmt.Sprintf("it ran %q, and the item captures %q", check.Argv, item.Capture)
	case check.Limit != item.Limit:
		return fmt.Sprintf("it ran with limit %d, and the item's limit is %d", check.Limit, item.Limit)
	}
	return ""
}

// deferredProof returns the line a planned batch that passed its gates ends with: no Requirement is proven at the
// candidate, and the Requirements the release proves there. A contract with no such Requirement gives none.
func deferredProof(rows Rows) []string {
	ids := requirementIDs(preReleaseItems(rows.Epic.Requirements))
	if len(ids) == 0 {
		return nil
	}
	return []string{
		"no Requirement is proven at integration; the release proves " + strings.Join(ids, ", ") +
			" on the integrated candidate",
	}
}

// ClosesPlan reports whether the passed batch of run, an integrate run about to advance, completes the plan that holds
// it on the planner's own declaration, so its end wakes no planner turn. The plan's latest turn, above the plan's mark,
// succeeded with outcome complete and none runs; no trigger, planner action or amendment is pending; the batch composed
// what it claimed and left nothing out under a verification the planner selected, which named nothing the epic lacks;
// every task of the epic is done and its work lands with this batch or an earlier passed one (landedRuns), or was split;
// and every Requirement that names an item before release is claimed by a done task. This batch lands the tasks it
// composed and those of the failed batches below it (failedChain), which a fix-forward composes on. Anything else is new
// to the planner, and the batch's end wakes it as before.
func ClosesPlan(run store.NodeRun, rows Rows) bool {
	if run.Kind != kindIntegrate || run.Revision == "" || rows.Pending != 0 || rows.Actions != 0 || amending(rows) {
		return false
	}
	var result integrateResult
	if json.Unmarshal([]byte(run.Result), &result) != nil || len(result.LeftOut) > 0 || len(result.Composed) == 0 {
		return false
	}
	verified, _ := recordedVerifications(run.Result)
	if verified == nil || verified.Unplanned != "" || verified.Deferred == "" || len(verified.Ignored) > 0 {
		return false
	}
	return authorizedCompletion(run, rows)
}

func authorizedCompletion(run store.NodeRun, rows Rows) bool {
	plan, found := enclosingPlan(run, rows.Runs)
	if !found || !declaredComplete(plan.Mark, rows) {
		return false
	}
	if _, err := composedSeqs(run.Result); err != nil {
		return false
	}
	below := failedChain(run, rows)
	landed := slices.Concat(landedRuns(rows), []store.NodeRun{run}, below)
	for _, task := range rows.Epic.Tasks {
		switch {
		case task.Status == store.TaskSplit:
		case task.Status != taskDone || !landedTask(task, landed):
			return false
		}
	}
	return len(unclaimedItems(rows)) == 0
}

// IntegratedUnbuilt returns, in contract order, why each Requirement lacks the integrated work a plan ends
// built on: it names no evidence item, or no done task whose work landed (landedRuns) claims it. A Requirement read
// after release, or held by a task that ended as a gap, is not named. No capture is read: the release proves the
// Requirements.
func IntegratedUnbuilt(rows Rows) []string {
	landed := landedRuns(rows)
	var lines []string
	for _, requirement := range rows.Epic.Requirements {
		if requirement.Item.AfterRelease || gapHeld(rows.Epic.Tasks, requirement.ID) {
			continue
		}
		if !hasItem(requirement) {
			lines = append(lines, requirement.ID+" names no evidence item")
			continue
		}
		if !slices.ContainsFunc(rows.Epic.Tasks, func(task store.ChangeTask) bool {
			return task.Status == taskDone && slices.Contains(task.Requirements, requirement.ID) &&
				landedTask(task, landed)
		}) {
			lines = append(lines, requirement.ID+" is claimed by no task a passed batch integrated")
		}
	}
	return lines
}

// landedRuns returns the integrate runs whose composed work reached a candidate a passed batch advanced to: each that
// ended passed, and each failed run below one (failedChain). A batch that fails keeps the tasks it composed, and the
// next batch composes on its candidate, so a passed fix-forward lands them with no batch of their own.
func landedRuns(rows Rows) []store.NodeRun {
	var landed []store.NodeRun
	for _, run := range rows.Runs {
		if run.Kind != kindIntegrate || run.State != runEnded || run.Outcome != outcomePassed {
			continue
		}
		below := failedChain(run, rows)
		landed = append(append(landed, run), below...)
	}
	return landed
}

// landedTask reports whether one of landed is the integrate run that claimed task (task.Batch) and composed it.
func landedTask(task store.ChangeTask, landed []store.NodeRun) bool {
	return task.Batch != "" && slices.ContainsFunc(landed, func(run store.NodeRun) bool {
		if run.Kind != kindIntegrate || run.Path != task.Batch {
			return false
		}
		composed, err := composedSeqs(run.Result)
		return err == nil && slices.Contains(composed, task.Seq)
	})
}

// unclaimedItems returns the Requirements that name an item before release that no done task claims.
func unclaimedItems(rows Rows) []string {
	var ids []string
	for _, requirement := range preReleaseItems(rows.Epic.Requirements) {
		if !slices.ContainsFunc(rows.Epic.Tasks, func(task store.ChangeTask) bool {
			return task.Status == taskDone && slices.Contains(task.Requirements, requirement.ID)
		}) {
			ids = append(ids, requirement.ID)
		}
	}
	return ids
}

// enclosingPlan returns the running plan run whose body holds run, and whether there is one.
func enclosingPlan(run store.NodeRun, runs []store.NodeRun) (store.NodeRun, bool) {
	return firstMatch(runs, func(plan store.NodeRun) bool {
		return plan.Kind == kindPlan && plan.State == store.NodeRunning && strings.HasPrefix(run.Path, plan.Path+"/")
	})
}
