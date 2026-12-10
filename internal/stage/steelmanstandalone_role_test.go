package stage

import (
	"strings"
	"testing"
)

// TestSteelmanStandaloneRoleTextAllowsSiblingRead checks that the steelman role text lets a pass read a sibling whole
// with orrery contract get from its shell, asks it to read one when the contract depends on it, and keeps the verdict
// lists of the discovery and closure passes.
func TestSteelmanStandaloneRoleTextAllowsSiblingRead(t *testing.T) {
	t.Parallel()
	for _, phrase := range []string{
		"running `orrery contract get <id> --newest` from your shell, to read a sibling whole",
		"Read a sibling whole with `orrery contract get <id> --newest` when the contract depends on it: " +
			"an edge that names it, or an interface or behaviour the contract uses.",
		"- `READY`: the contract is internally coherent and implementation-ready within its stated boundary.",
		"- `REVISE`: concrete contract changes are required, but no choice from the person is needed.",
		"- `NEEDS_DECISION`: at least one named choice requires the person's decision " +
			"before the contract can be accepted.",
		"- `BLOCKED`: required contract content or evidence is unavailable.",
		"- `READY`: every adopted or open item is satisfied, and the delta introduced no material concern.",
		"- `STILL_OPEN`: one or more adopted or open items are not satisfied; name the exact contract change " +
			"or decision required in the item's note.",
		"- `CHANGE_INDUCED_CONCERN`: the delta introduced a new material inconsistency or failure mode; " +
			"name the changed element and its direct consequence in `concerns`.",
		"- `BLOCKED`: an input is missing, the contract and the ledger cannot be matched, " +
			"or the delta is too incomplete to evaluate.",
	} {
		if !strings.Contains(steelmanContract, phrase) {
			t.Errorf("the steelman role does not say %q", phrase)
		}
	}
}
