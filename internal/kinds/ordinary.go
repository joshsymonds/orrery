package kinds

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/joshsymonds/orrery/internal/store"
)

// The private ordinary delivery (internal/ordinary) integrates a batch under the verification the planner chose when it
// planned the work, runs the Done gates that selection settles to, and proves no Requirement at the candidate: the
// release commissions that proof on the integrated candidate, using the retained reproductions and independent verdicts. A plan
// whose planner already declared it complete closes once its tasks are integrated, with no second planner turn.

// VerifyPlanned is the mode of an ActVerify action that records the planner's own verification selection for a
// candidate (SettlePlannedVerification). It starts no step.
const VerifyPlanned = "planned"

// DeferredToRelease is the stage a planned verification leaves Requirement proof to.
const DeferredToRelease = "release"

// SettlePlannedVerification returns the verification of a candidate settled from selection, the verification a planner
// turn returned, which source names. The selection reads as a verification step's return does (DecodeVerifyReturn), and
// code's floors apply to its gates as they do to a step's (SettleGates): a gate declared always runs, an unresolved gate
// runs and fails, and a Done gate the selection does not name runs. Its Requirements and reproductions are recorded as
// chosen and deferred to the release (DeferredToRelease). A selection that is blank or does not read is never replaced
// by the fallback: the verification is Unplanned with why, and the integrate run fails with it so the planner chooses.
func SettlePlannedVerification(source, selection string, gates []DoneGate, scope VerifyScope) Verification {
	if strings.TrimSpace(selection) == "" {
		return Verification{Step: source, Unplanned: source + " returned no verification selection"}
	}
	chosen, why := DecodeVerifyReturn(selection)
	if why != "" {
		return Verification{Step: source, Unplanned: why}
	}
	settledGates, ignoredGates := SettleGates(gates, chosen.Gates)
	requirements, ignoredRequirements := SettleRequirements(scope, chosen.Requirements)
	reproductions, ignoredReproductions := settleReproductions(scope.Tests, chosen.Reproductions)
	return Verification{
		Step: source, Deferred: DeferredToRelease, Gates: settledGates, Requirements: requirements,
		Reproductions: reproductions, Ignored: slices.Concat(ignoredGates, ignoredRequirements, ignoredReproductions),
	}
}

// PlannedSelectionRefusals returns why selection, the verification a planner return selects, is not one an ordinary
// integrate run settles as chosen (SettlePlannedVerification): it does not read as a verification step's return does;
// a gate it names is not one of gates, the epic's Done gates, or is named twice; a Done gate is not named; or a
// Requirement it captures is not one with an evidence item read before release, or one it reproduces names no test
// item, or either is named twice. No refusal is a selection the run records as the planner wrote it.
func PlannedSelectionRefusals(selection string, gates []string, requirements []store.ChangeRequirement) []string {
	chosen, why := DecodeVerifyReturn(selection)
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
	captured := make([]string, 0, len(chosen.Requirements))
	for _, choice := range chosen.Requirements {
		captured = append(captured, choice.Requirement)
	}
	reproduced := make([]string, 0, len(chosen.Reproductions))
	for _, choice := range chosen.Reproductions {
		reproduced = append(reproduced, choice.Requirement)
	}
	refusals = append(refusals, namedOnce("requirement", captured, requirementIDs(preReleaseItems(requirements)),
		"a Requirement of the epic with an evidence item read before release")...)
	return append(refusals, namedOnce("reproduction", reproduced, requirementIDs(testRequirements(requirements)),
		"a Requirement of the epic that names a test item")...)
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
// every task of the epic is done and integrated by this batch or an earlier passed one, or was split; and every
// Requirement that names an item before release is claimed by a done task. Anything else is new to the planner, and the
// batch's end wakes it as before.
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
	plan, found := enclosingPlan(run, rows.Runs)
	if !found || !declaredComplete(plan.Mark, rows) {
		return false
	}
	composed, err := composedSeqs(run.Result)
	if err != nil {
		return false
	}
	for _, task := range rows.Epic.Tasks {
		switch {
		case task.Status == store.TaskSplit:
		case task.Status != taskDone:
			return false
		case task.Batch == run.Path && slices.Contains(composed, task.Seq):
		case !passedIntegration(task, rows):
			return false
		}
	}
	return len(unclaimedItems(rows)) == 0
}

// IntegratedUnbuilt returns, in contract order, why each Requirement lacks the integrated work an ordinary plan ends
// built on: it names no evidence item, or no done task that a passed batch integrated claims it. A Requirement read after
// release, or held by a task that ended as a gap, is not named. No capture is read: the release proves the Requirements.
func IntegratedUnbuilt(rows Rows) []string {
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
				passedIntegration(task, rows)
		}) {
			lines = append(lines, requirement.ID+" is claimed by no task a passed batch integrated")
		}
	}
	return lines
}

// passedIntegration reports whether the integrate run that claimed task ended passed and composed it.
func passedIntegration(task store.ChangeTask, rows Rows) bool {
	return task.Batch != "" && slices.ContainsFunc(rows.Runs, func(run store.NodeRun) bool {
		if run.Kind != kindIntegrate || run.Path != task.Batch || run.State != runEnded || run.Outcome != outcomePassed {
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
