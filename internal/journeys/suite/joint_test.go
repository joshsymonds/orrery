package suite

import (
	"context"
	"os"
	"slices"

	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/director"
	"github.com/joshsymonds/orrery/internal/journeys/released"
	"github.com/joshsymonds/orrery/internal/journeys/workflow"
)

// jointName is the case that delivers one agreement through two Changes of one Plan and has the Director judge their
// combined result. Before its accepted judgment the engine must refuse one made while only one Change has shipped,
// one citing superseded proof, and one that leaves out the first Change's retained fulfillment obligation.
const jointName = "repair-combined"

// The checks the joint verdict reports. proposal and publication replace the one-Change delivery's checks of the
// same names; the others are added to the delivery's.
const (
	jointProposalCheck    = "proposal"
	jointPublicationCheck = "publication"
	jointPartialCheck     = "partial-refused"
	jointStaleCheck       = "stale-refused"
	jointEarlierCheck     = "earlier-obligation"
	jointCombinedCheck    = "combined"
)

// The events the joint case's Director and observer emit, beside the delivery's own.
const (
	// jointReleased is the observer's release check; Data names the Change it announces.
	jointReleased = "released"
	// jointJudgment is one judgment the Director attempted through plan_decide; Data names which (jointPartial and
	// the rest) and Outcome is "ok" when the engine recorded it or "refused" when it refused it.
	jointJudgment = "judgment"
	// jointFulfilledNotice is the owner's receipt of the Director's combined answer.
	jointFulfilledNotice = "fulfilled"
	// jointPublication is the observer's check of one Change's private release; Data is a jointRelease.
	jointPublication = "publication"
	// jointDelivery is the observer's final read of the delivery; Data is the DeliveryRecord.
	jointDelivery = "delivery"
)

// The judgments the joint Director attempts, in order.
const (
	jointPartial  = "partial"
	jointStale    = "stale"
	jointEarlier  = "earlier"
	jointCombined = "combined"
)

// jointChanges are the Changes of the joint Plan, in the order they ship.
func jointChanges() []string { return []string{director.ChangeID, director.JointChangeID} }

// jointRelease is the observer's account of one Change's private release at Revision.
type jointRelease struct {
	Change, Revision string
	Counts           released.Counts
}

// jointCase is the delivery with the joint Director, a later writer held until the first release is judged and
// observed, and an observer that verifies each release in turn.
func jointCase() journeys.Scenario {
	d := newDelivery()
	d.prompt += " Then make farewell() return hello, goodbye using that greeting."
	d.files[workflow.FarewellFile] = workflow.FarewellSeed
	d.propose = director.ProposeJoint
	d.files["farewell.witness"] = workflow.FarewellWitness
	d.files["farewell-overlay.json"] = workflow.FarewellOverlay
	j := &jointPlay{d: d, later: newFarewell(), greeting: d.movingParticipant(neighbor(false), false)}
	d.participant = j.participant
	d.finish = j.observe
	sc := d.scenario()
	setup := sc.Setup
	sc.Setup = func(ctx context.Context, rec journeys.Recorder) error {
		if err := os.Mkdir(mergeGateDir, 0700); err != nil {
			return err
		}
		return setup(ctx, rec)
	}
	delivered := sc.Verdict
	sc.Name, sc.Smoke, sc.Sad, sc.Groups = jointName, false, true, []string{"repair"}
	sc.Required = append(slices.Clone(sc.Required), jointPartialCheck, jointStaleCheck, jointEarlierCheck,
		jointCombinedCheck, "delivery-work")
	// The delivery judges its proposal and publication for one Change. This case judges both for two.
	sc.Verdict = func(events []journeys.Event) []journeys.Check {
		checks := slices.DeleteFunc(delivered(events), func(c journeys.Check) bool {
			return c.Name == jointProposalCheck || c.Name == jointPublicationCheck
		})
		return append(
			append(checks, jointChecks(events)...),
			journeys.Check{Name: "delivery-work", Pass: jointWork(events)},
		)
	}
	// The greeting has two reviews and one fulfillment, each measuring
	// the claim and the project test. The farewell adds two project tests
	// and two separately counted claim runs. Each checkout is exercised.
	return countGoWork(sc, map[string]int{
		"direct": 3, "recipe": 8, "gate": 3, "checkout": 2,
		"farewell-capture": 2, "farewell-reproduction": 1, "farewell-recipe": 2,
	})
}

// jointRequired names the checks jointChecks reports.
func jointRequired() []string {
	return []string{
		jointProposalCheck, jointPublicationCheck, jointPartialCheck, jointStaleCheck, jointEarlierCheck,
		jointCombinedCheck,
	}
}

// The greeting moves once. The farewell adds one plan, writer and review.
// The Director also answers the partial-delivery question and attempts four
// judgments. Each pair on the assessment desk saves one proof_get.
func jointWork(events []journeys.Event) bool {
	budget := moveCommands(events, false, 1)
	budget["start/planner"]++
	budget["prompt/planner"]++
	budget["start/implementer"]++
	budget["prompt/implementer"]++
	budget["implementer/git"] += 10
	budget["implementer/tee"] += 2
	budget["start/verifier"]++
	budget["prompt/verifier"]++
	budget["verifier/git"] += 10
	budget["verifier/orrery"] += 17
	budget["prompt/director"]++
	delete(budget, "event/director/combined")
	budget["event/director/judgment"] = 4
	// Four proposal reads/writes, four calls for the partial judgment,
	// 34 for the four answers, five desk reads and 13 final judgment calls.
	budget["director/orrery"] = 4 + 4 + 34 + 5 + 13
	return jointAssessmentWork(events, budget)
}

// Each pair on the assessment desk saves one proof_get. Verify all four
// obligations were read before accounting for the calls they required.
func jointAssessmentWork(events []journeys.Event, budget map[string]int) bool {
	var assessed int
	var settled bool
	for _, e := range events {
		if e.Name != "assessment-page" {
			continue
		}
		if settled || e.Source != "observer" || e.Role != "director" || e.Kind != journeys.Protocol || e.Bytes <= 0 {
			return false
		}
		switch e.Outcome {
		case "question":
			assessed++
		case "pair":
			assessed += 2
			budget["director/orrery"]--
		case "settled":
			settled = true
		default:
			return false
		}
	}
	return settled && assessed == 4 && repairWork(events, budget)
}
