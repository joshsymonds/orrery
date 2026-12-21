package planner

import (
	"strings"

	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/store"
)

// checkSelection validates the selection that integration will read from the stored step.
// Only new tasks require a fresh selection. An omitted or empty string otherwise keeps the previous one.
func checkSelection(ret Return, epic store.ChangeRow) []string {
	if ret.Verification == nil || strings.TrimSpace(*ret.Verification) == "" {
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
		"The engine runs the checks. No separate model selects them and no planner turn confirms a clean integration. " +
		"When proposing tasks, include `verification`, the final selection for the integrated candidate, " +
		"a JSON object written as a string: " +
		"`{\"gates\":[{\"gate\":…,\"run\":…,\"reason\":…}],\"reproductions\":[{\"requirement\":…," +
		"\"run\":…,\"reason\":…}]}`.\n\n" +
		"- Name each Done gate once (" + named + ") with whether it runs and why. A gate declared always, or one that " +
		"does not resolve, runs whatever you choose. Skip one only when nothing it checks can have shifted.\n" +
		"- A reproduction replays the candidate's test files on the epic's base, and the independent reviewer judges " +
		"its output. Omit reproductions to run all test items. Give a reason for each explicit run or skip. " +
		"If there are tests, run at least one.\n" +
		"- For new work you choose before any diff exists. The independent reviewer sees each skip and its reason, " +
		"and checks it against the actual diff.\n" +
		"- Name no Requirement to capture: integration proves none, and the release proves each on the integrated " +
		"candidate.\n\n" +
		"When you return complete, the plan closes on the batch's receipts once its gates pass and its reproductions " +
		"complete. A failed gate, a reproduction that did not " +
		"complete, a task left out or an inapplicable selection may wake you. With no new tasks, omit verification " +
		"to keep your latest selection or supply a full replacement to revise it.\n"
}
