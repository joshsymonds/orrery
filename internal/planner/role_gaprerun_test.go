package planner

import (
	"strings"
	"testing"
)

// gapRoleParagraph returns the paragraph of role.md that gives the planner the gap triggers, the line that opens with
// "A gap trigger is one whose id starts". It fails the test when role.md has no such line.
func gapRoleParagraph(t *testing.T) string {
	t.Helper()
	for _, line := range strings.Split(role, "\n") {
		if strings.HasPrefix(line, "A gap trigger is one whose id starts") {
			return line
		}
	}
	t.Fatalf("role text has no gap paragraph opening %q", "A gap trigger is one whose id starts")
	return ""
}

// TestGapRoundRerunsReviewRoleText asserts that the gap paragraph says a correction task clears the reviewer:, verify:,
// closure: and open: gaps and the review gap through the gap round's rerun at the new stored base, that a round which
// planned no task reruns nothing, and that rerun_review stays for a cause fixed some other way. It also asserts that
// the old sentences, which said a gap round reruns neither the review nor its closure and that no action clears the
// review gap, are gone.
func TestGapRoundRerunsReviewRoleText(t *testing.T) {
	t.Parallel()
	paragraph := gapRoleParagraph(t)
	for _, want := range []string{
		"The reviewer:, verify:, closure: and open: gaps are the end-of-epic review's.",
		"Once a gap round's plan integrates a correction task and moves the epic's stored base, " +
			"the round reruns, at that new stored base,",
		"each reviewer, verifier and closure part that holds one of its reviewer:, verify:, closure: or open: gaps, " +
			"and the review part for the review gap.",
		"So a correction task that fixes such a gap's cause clears it through that rerun:",
		"a reviewer:, verify:, closure: or open: gap clears when its part's rerun no longer gives it,",
		"the review gap, which means no review ran, clears when the review runs again at the new stored base.",
		"A round that planned no task reruns nothing",
		"rerun_review stays available for a reviewer whose cause was fixed some other way",
	} {
		if !strings.Contains(paragraph, want) {
			t.Errorf("gap paragraph lacks %q", want)
		}
	}
	for _, old := range []string{"reruns neither", "no action clears it"} {
		if strings.Contains(paragraph, old) {
			t.Errorf("gap paragraph still says %q", old)
		}
	}
}
