package kinds

import (
	"fmt"
	"slices"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/store"
)

// Disagreement reports a current amendment's ruling against red. Integration
// supplies the reproduction output to review and has no judge of its own.
func Disagreement(rows Rows, id string) string {
	if !slices.ContainsFunc(rows.Epic.Requirements, func(requirement store.ChangeRequirement) bool {
		return requirement.ID == id && isTestItem(requirement)
	}) {
		return ""
	}
	amended, ok := amendment(rows, id)
	if !ok || amended.ReproCheck == "" || amended.StoredBase != rows.Epic.StoredBase {
		return ""
	}
	check, found := checkByID(rows.Checks, amended.ReproCheck)
	if !found || check.State != store.NodeEnded {
		return ""
	}
	ruling, settled := store.SettledRuling(store.CheckRulings(rows.Rulings, check.ID))
	if !settled || ruling.Verdict != evidence.VerdictFails {
		return ""
	}
	line := fmt.Sprintf("%s: the judge ruled that its reproduction at the epic's base %s contradicts red",
		id, rows.Epic.Base)
	if ruling.Reason != "" {
		line += ": " + ruling.Reason
	}
	return line
}
