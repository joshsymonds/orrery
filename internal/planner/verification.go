package planner

import (
	"strings"

	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/store"
)

// checkSelection validates the selection that integration will read from the stored step.
// A turn without new tasks can leave the required string empty to retain the previous selection.
func checkSelection(ret Return, epic store.ChangeRow) []string {
	if ret.Verification == nil {
		return []string{"verification: return a string, empty only when proposing no tasks"}
	}
	if strings.TrimSpace(*ret.Verification) == "" {
		if len(ret.Tasks) == 0 {
			return nil
		}
		return []string{
			"verification: the return proposes tasks and selects no verification; return a JSON object written as a " +
				"string with the Done gates to run and the reproductions to run or skip",
		}
	}
	refusals := kinds.PlannedSelectionRefusals(*ret.Verification, epic.DoneGates, epic.Requirements)
	for i, refusal := range refusals {
		refusals[i] = "verification: " + refusal
	}
	return refusals
}

// selectionSection asks for the final verification selection and lists the Change's Done gates.
func selectionSection(epic store.ChangeRow) string {
	gates := make([]string, 0, len(epic.DoneGates))
	for _, gate := range epic.DoneGates {
		gates = append(gates, "`"+gate+"`")
	}
	named := "none"
	if len(gates) > 0 {
		named = strings.Join(gates, ", ")
	}
	return "\n\n## Verification\n\n" +
		"The owner wants \"Intelligence over deterministic decision making, with my priorities explicitly " +
		"provided\" (11 December 2026), and of verification: \"We should only test deltas that we believe might " +
		"have shifted\" (17 December 2026). He agreed on 18 December 2026 to keep independent review of the " +
		"integrated candidate even for an excellent writer.\n\n" +
		"No verification step runs for this epic, and no planner turn confirms a clean integration. When your return " +
		"proposes tasks, `verification` is the final selection for the candidate that integrates them, a JSON object " +
		"written as a string: `{\"gates\":[{\"gate\":…,\"run\":…,\"reason\":…}],\"reproductions\":[{\"requirement\":…," +
		"\"run\":…,\"reason\":…}]}`.\n\n" +
		"- Name each Done gate once (" + named + ") with whether it runs and why. A gate declared always, or one that " +
		"does not resolve, runs whatever you choose. Skip one only when nothing it checks can have shifted.\n" +
		"- A reproduction replays the candidate's test files on the epic's base, and the independent reviewer judges " +
		"its output. Every test item is reproduced unless you skip it with a reason; run at least one.\n" +
		"- You choose before any diff exists. The independent reviewer sees each skip and its reason, and checks it " +
		"against the actual diff.\n" +
		"- Name no Requirement to capture: integration proves none, and the release proves each on the integrated " +
		"candidate.\n\n" +
		"When you return complete, the plan closes on the batch's receipts once its gates pass and its reproductions " +
		"complete. You are woken again only for what you did not foresee: a failed gate, a reproduction that did not " +
		"complete, a task left out, or a selection entry that could not apply. Return `\"\"` when the return proposes " +
		"no task; your latest selection stands.\n"
}
