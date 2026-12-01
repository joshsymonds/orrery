package kinds

import (
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// stopOutput returns the tell the owner gets for a stop of the step with id, of part, for reason: it names the step,
// says the part tries again on the next pass, and says epic_pause stops it trying.
func stopOutput(part, id, reason string) string {
	return part + " step " + id + " stopped: " + reason +
		"; the part tries again on the next pass. To stop it trying, pause the epic with epic_pause."
}

// TestReviewStopDoesNotPauseReviewer checks that a stopped reviewer step gives ActStopTry for that step, and that its
// output is the owner's tell: the part tries again on the next pass, and epic_pause is how the owner stops it.
func TestReviewStopDoesNotPauseReviewer(t *testing.T) {
	t.Parallel()
	node := nodeWith(testRev, false)
	security := []Reviewer{{Name: "security", Verify: true}}
	id := workID("reviewer 1")
	checkDecisions(t, Review{}, []decideCase{{
		"stopped reviewer step gives a stop of its try",
		node,
		Rows{Reviewers: security, Steps: []store.StepRow{{ID: id, End: "stopped", Reason: "owner stopped it"}}},
		Action{Kind: ActStopTry, IDs: []string{id}, Output: stopOutput("reviewer 1", id, "owner stopped it")},
	}})
}

// TestReviewStopDoesNotPauseVerifier checks that a stopped verifier step gives ActStopTry for that step, with the part
// of the verifier as its tell names it.
func TestReviewStopDoesNotPauseVerifier(t *testing.T) {
	t.Parallel()
	node := nodeWith(testRev, false)
	security := []Reviewer{{Name: "security", Verify: true}}
	id := workID("verify 1 1")
	checkDecisions(t, Review{}, []decideCase{{
		"stopped verifier step gives a stop of its try",
		node,
		Rows{Reviewers: security, Steps: []store.StepRow{
			{ID: workID("reviewer 1"), End: "gate_failed", Result: reviewOneFindingReturn},
			{ID: id, End: "stopped", Reason: "owner stopped it"},
		}},
		Action{Kind: ActStopTry, IDs: []string{id}, Output: stopOutput("verify 1 1", id, "owner stopped it")},
	}})
}

// TestReviewStopDoesNotPauseClosure checks that a stopped closure step gives ActStopTry for that step, with the part of
// its finding as its tell names it.
func TestReviewStopDoesNotPauseClosure(t *testing.T) {
	t.Parallel()
	id := workID("close security-1")
	checkDecisions(t, Closure{}, []decideCase{{
		"stopped close step gives a stop of its try",
		closureNode(testRev),
		closureRows(
			store.Review{Ledger: []store.LedgerFinding{closureFinding(1, "confirmed")}},
			store.StepRow{ID: id, End: "stopped", Reason: "owner stopped it"},
		),
		Action{Kind: ActStopTry, IDs: []string{id}, Output: stopOutput("close security-1", id, "owner stopped it")},
	}})
}

// TestReviewStopDoesNotPauseNextTry checks that a stop, once held, starts the part's next try on the next pass, and
// costs nothing: the next try's stop is held the same way, and the pass after it starts a third try with no gap, though
// both stops end alike.
func TestReviewStopDoesNotPauseNextTry(t *testing.T) {
	t.Parallel()
	node := nodeWith(testRev, false)
	security := []Reviewer{{Name: "security", Verify: true}}
	first := store.StepRow{ID: workID("reviewer 1"), End: "stopped", Reason: "owner stopped it"}
	second := store.StepRow{ID: workID("reviewer 1 try 2"), End: "stopped", Reason: "owner stopped it"}
	retryAt := func(try string) Action {
		id := workID("reviewer 1 try " + try)
		return Action{
			Kind:  ActStart,
			IDs:   []string{id},
			Units: []Unit{{ID: id, Part: "reviewer 1", Reviewer: "security"}},
		}
	}
	checkDecisions(t, Review{}, []decideCase{
		{
			"first pass stops the first try",
			node,
			Rows{Reviewers: security, Steps: []store.StepRow{first}},
			Action{
				Kind: ActStopTry, IDs: []string{first.ID},
				Output: stopOutput("reviewer 1", first.ID, "owner stopped it"),
			},
		},
		{
			"the next pass starts try 2",
			node,
			Rows{Reviewers: security, Steps: []store.StepRow{first}, Review: store.Review{
				Holds: []string{first.ID},
			}},
			retryAt("2"),
		},
		{
			"try 2's stop is held the same way",
			node,
			Rows{Reviewers: security, Steps: []store.StepRow{first, second}, Review: store.Review{
				Holds: []string{first.ID},
			}},
			Action{
				Kind: ActStopTry, IDs: []string{second.ID},
				Output: stopOutput("reviewer 1", second.ID, "owner stopped it"),
			},
		},
		{
			"the pass after that starts try 3, with no gap",
			node,
			Rows{Reviewers: security, Steps: []store.StepRow{first, second}, Review: store.Review{
				Holds: []string{first.ID, second.ID},
			}},
			retryAt("3"),
		},
	})
}
