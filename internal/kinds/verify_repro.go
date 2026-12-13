package kinds

import (
	"fmt"
	"slices"

	"github.com/joshsymonds/orrery/internal/store"
)

// Settle explicit decisions only. Old and omitted choices retain the original run behavior.
// A request to run wins over a conflicting skip, as it does for Done gates.
func settleReproductions(tests []string, choices []ReproductionChoice) ([]ReproductionChoice, []string) {
	var ignored []string
	picked := make(map[string]ReproductionChoice)
	for _, choice := range choices {
		id := choice.Requirement
		if !slices.Contains(tests, id) {
			ignored = append(ignored, "reproduction outside the batch test items: "+id)
			continue
		}
		if prior, ok := picked[id]; ok {
			ignored = append(ignored, "a second entry for reproduction "+id)
			if prior.Run || !choice.Run {
				continue
			}
		}
		picked[id] = choice
	}
	var settled []ReproductionChoice
	for _, id := range tests {
		if choice, named := picked[id]; named {
			settled = append(settled, choice)
		}
	}
	return settled, ignored
}

// Both scheduling and judging use the recorded batch selection. A skip creates no check or verdict.
func (v Verification) reproductionTests(requirements []store.ChangeRequirement) []store.ChangeRequirement {
	return slices.DeleteFunc(testRequirements(requirements), func(test store.ChangeRequirement) bool {
		return slices.ContainsFunc(v.Reproductions, func(choice ReproductionChoice) bool {
			return choice.Requirement == test.ID && !choice.Run && choice.Reason != ""
		})
	})
}

// ReproductionFacts gives the verifier compact evidence at the stored base. A successful process
// exit and a judge's verdict are separate facts. A missing run is never evidence of a pass.
func ReproductionFacts(rows Rows) []string {
	tests := testRequirements(rows.Epic.Requirements)
	if len(tests) == 0 {
		return nil
	}
	green := GreenAt(rows, rows.Epic.StoredBase)
	lines := []string{"Original base: " + rows.Epic.Base, "Stored base: " + rows.Epic.StoredBase}
	for _, test := range tests {
		prior := "none at stored base"
		if checks := baseReproductions(rows, test.ID); len(checks) > 0 {
			check := checks[len(checks)-1]
			prior = reproductionSummary(rows, check)
		}
		lines = append(lines, fmt.Sprintf("%s: green at stored base=%t, previous reproduction: %s",
			test.ID, green[test.ID], prior))
	}
	return lines
}

func reproductionSummary(rows Rows, check store.NodeCheck) string {
	switch {
	case check.NotRun != "":
		return "did not run: " + clip(check.NotRun)
	case check.TimedOut:
		return "timed out"
	}
	out := fmt.Sprintf("%s exit %d", check.Revision, check.Exit)
	if ruling, ok := store.SettledRuling(store.CheckRulings(rows.Rulings, check.ID)); ok {
		out += ", judge " + ruling.Verdict + ": " + clip(ruling.Reason)
	}
	return out
}
