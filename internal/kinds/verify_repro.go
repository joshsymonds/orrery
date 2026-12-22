package kinds

import (
	"slices"

	"github.com/joshsymonds/orrery/internal/store"
)

// Settle explicit decisions only. An unmentioned test runs.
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
func (v Verification) reproductionTests(requirements []store.ChangeRequirement) []reproduction {
	var tests []reproduction
	for _, test := range testRequirements(requirements) {
		if !slices.ContainsFunc(v.Reproductions, func(choice ReproductionChoice) bool {
			return choice.Requirement == test.ID && !choice.Run && choice.Reason != ""
		}) {
			tests = append(tests, reproduction{ref: test.ID, item: test.Item})
		}
	}
	return tests
}
