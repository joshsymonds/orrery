package suite

import (
	"context"
	"slices"

	"github.com/joshsymonds/orrery/internal/journeys"
)

// findingName is the case that freezes a review finding and its correction on the real delivery path.
const findingName = "repair-review"

// The checks the finding verdict adds to the delivery's, in findingRequired's order.
const (
	findingSeededCheck    = "seeded-defect"
	findingReviewCheck    = "review-finding"
	findingHandedCheck    = "handed-back"
	findingCorrectedCheck = "corrected"
	findingReReviewCheck  = "re-review"
	findingReplacedCheck  = "replaced"
)

// The events the case adds to the delivery's. The observer builds and runs each writer commit afresh, outside every
// participant; a reviewer reports each task-stage review it returned; the writer reports the try the engine handed back
// with the finding id its prompt cites; and after publication the observer reads the fulfilled record.
const (
	findingSeeded    = "finding-seeded"
	findingReview    = "finding-review"
	findingRetry     = "finding-retry"
	findingCorrected = "finding-corrected"
	findingReplaced  = "finding-replaced"
)

// findingRun is what the observer saw at one writer commit: whether TestGreeting passed in a fresh checkout of Commit,
// and what the program built there printed on stdout. Base is the task base the commit was written on.
type findingRun struct {
	Base   string `json:"base"`
	Commit string `json:"commit"`
	Test   bool   `json:"test"`
	Output string `json:"output"`
}

// findingVerdict is one review as its reviewer returned it: the range it read and the finding it raised, "" when every
// assertion held. The event's Outcome is fails or holds.
type findingVerdict struct {
	Base    string `json:"base"`
	Commit  string `json:"commit"`
	Finding string `json:"finding"`
}

// findingReplacement is the fulfilled delivery as the observer read it after publication: the seeded and correcting
// commits the writer made, the released revision, the revisions of the proof runs the fulfillment cites, and whether
// the released revision contains the correction.
type findingReplacement struct {
	Seeded    string   `json:"seeded"`
	Corrected string   `json:"corrected"`
	Released  string   `json:"released"`
	Cited     []string `json:"cited"`
	Descends  bool     `json:"descends"`
}

// findingCase runs the successful delivery's entry, owner acceptance, proof and publication with a writer whose first
// try passes the ordinary TestGreeting but still prints before. A task-stage reviewer reads the actual diff and returns
// the finding, the engine hands it back, the writer corrects it, and the corrected revision is released and proved
// afresh. The delivery's own checks stay required.
func findingCase() journeys.Scenario {
	d := newDelivery()
	d.participant = func(ctx context.Context, t *turn) (string, error) { return d.standard(ctx, t) }
	sc := d.scenario()
	delivered := sc.Verdict
	sc.Name = findingName
	sc.Smoke = false
	sc.Sad = true
	sc.Groups = []string{"repair"}
	sc.Required = slices.Concat(sc.Required, findingRequired())
	sc.Verdict = func(events []journeys.Event) []journeys.Check {
		return append(delivered(events), findingChecks(events)...)
	}
	return sc
}

func findingRequired() []string {
	return []string{
		findingSeededCheck,
		findingReviewCheck,
		findingHandedCheck,
		findingCorrectedCheck,
		findingReReviewCheck,
		findingReplacedCheck,
	}
}

// findingChecks judges the case's own events. The verdict is not written yet, so every check fails.
func findingChecks(_ []journeys.Event) []journeys.Check {
	required := findingRequired()
	checks := make([]journeys.Check, 0, len(required))
	for _, name := range required {
		checks = append(checks, journeys.Check{Name: name})
	}
	return checks
}
