package proof

import (
	"errors"
	"strings"
	"testing"
)

const (
	comparePass  = "--- PASS: TestCount (0.00s)\n"
	compareFail  = "--- FAIL: TestCount (0.00s)\n"
	compareOne   = "count=1"
	compareTwo   = "count=2"
	compareQuote = "want 2"
)

type comparison struct {
	claim         *ClaimExpectation
	basis         Basis
	before, after string
	exits         [2]int
	quotes        [2]string
}

func (c comparison) check() error {
	return c.claim.CheckComparison(c.basis, c.before, c.after, c.exits[0], c.exits[1], c.quotes[0], c.quotes[1])
}

// These receipts have no task consumer or item digest to bind.
func measuredComparison(basis Basis) comparison {
	c := comparison{
		claim: &ClaimExpectation{
			Conclusion: "reports count=2", Assertion: "the counter advances",
			Tests: []string{"TestCount"}, Literal: compareTwo,
		},
		basis: basis, before: comparePass + compareTwo, after: comparePass + compareTwo,
		quotes: [2]string{compareTwo, compareTwo},
	}
	switch basis {
	case AlreadySatisfied, Preservation:
		// Both captures already show the required result.
	case Defect:
		c.before, c.exits[0], c.quotes[0] = compareFail+compareOne, 1, compareOne
	case Direct:
		c.claim.Tests = nil
		c.before, c.after, c.quotes[0] = compareOne, compareTwo, compareOne
	case Absence:
		c.claim.Tests = nil
		c.before, c.after = compareTwo, compareTwo
	}
	return c
}

func TestCheckComparisonAcceptsEachBasis(t *testing.T) {
	t.Parallel()
	for _, basis := range []Basis{Defect, Preservation, AlreadySatisfied, Direct, Absence} {
		if err := measuredComparison(basis).check(); err != nil {
			t.Errorf("%s: %v", basis, err)
		}
	}
	unmeasured := measuredComparison(Defect)
	unmeasured.claim.Conclusion, unmeasured.claim.Literal = "increments", ""
	unmeasured.before, unmeasured.quotes[0] = compareFail+compareQuote, compareQuote
	unmeasured.quotes[1] = strings.TrimSpace(comparePass)
	if err := unmeasured.check(); err != nil {
		t.Errorf("without a literal: %v", err)
	}
}

func TestCheckComparisonRefusesGaps(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		basis Basis
		want  string
		edit  func(*comparison)
	}{
		{"missing claim", Defect, "", func(c *comparison) { c.claim = nil }},
		{"unknown basis", "guess", "", func(*comparison) {}},
		{"missing conclusion", Defect, "", func(c *comparison) { c.claim.Conclusion = " " }},
		{"missing assertion", Defect, "", func(c *comparison) { c.claim.Assertion = "" }},
		{"missing tests", Preservation, "", func(c *comparison) { c.claim.Tests = nil }},
		{"repeated test", Defect, "", func(c *comparison) { c.claim.Tests = []string{"TestCount", "TestCount"} }},
		{"undeclared literal", Defect, "literal", func(c *comparison) { c.claim.Literal = "count=3" }},
		{"defect passes before", Defect, "before: exit 0", func(c *comparison) { c.exits[0] = 0 }},
		{"defect fails after", Defect, "after: exit 1", func(c *comparison) { c.exits[1] = 1 }},
		{"wide exit", Preservation, "before: exit", func(c *comparison) { c.exits[0] = 1 << 32 }},
		{"control fails before", Preservation, "before: exit 1", func(c *comparison) { c.exits[0] = 1 }},
		{"satisfied fails before", AlreadySatisfied, "TestCount failed", func(c *comparison) {
			c.before = compareFail + compareTwo
		}},
		{"direct fails before", Direct, "before: exit 1", func(c *comparison) { c.exits[0] = 1 }},
		{"passing test under a failed command", Defect, "TestCount passed", func(c *comparison) {
			c.before = comparePass + compareOne
		}},
		{"no result", Defect, "no result for TestCount", func(c *comparison) { c.before = "build failed\n" + compareOne }},
		{"other test", Defect, "no result for TestCount", func(c *comparison) {
			c.after = "--- PASS: TestCount/once\n" + compareTwo
		}},
		{"skipped", Defect, "skipped", func(c *comparison) { c.after = "--- SKIP: TestCount\n" + compareTwo }},
		{"repeated result", Defect, "multiple results", func(c *comparison) { c.after = comparePass + c.after }},
		{"same defect measurement", Defect, "measurement disagrees", func(c *comparison) {
			c.before, c.quotes[0] = compareFail+compareTwo, compareTwo
		}},
		{"same direct measurement", Direct, "measurement disagrees", func(c *comparison) {
			c.before, c.quotes[0] = compareTwo, compareTwo
		}},
		{"changed control measurement", Preservation, "measurement disagrees", func(c *comparison) {
			c.before, c.quotes[0] = comparePass+compareOne, compareOne
		}},
		{"ambiguous measurement", Defect, "no unique measurement", func(c *comparison) { c.after += "\n" + compareOne }},
		{"blank quote", Defect, "before: missing", func(c *comparison) { c.quotes[0] = " \n" }},
		{
			"forged quote", Defect,
			"after: expected count=2, observed count=2 at report byte 28, expected one contiguous quote",
			func(c *comparison) { c.quotes[1] = "invented " + compareTwo },
		},
		{"swapped quotes", Defect, "contiguous quote", func(c *comparison) {
			c.quotes[0], c.quotes[1] = c.quotes[1], c.quotes[0]
		}},
		{"forged quote without a literal", Defect, "after: missing attributable", func(c *comparison) {
			c.claim.Conclusion, c.claim.Literal = "increments", ""
			c.quotes[1] = "invented"
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c := measuredComparison(tc.basis)
			tc.edit(&c)
			if err := c.check(); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("want a gap naming %q, got %v", tc.want, err)
			}
		})
	}
}
