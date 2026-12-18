package suite

import (
	"context"
	"slices"

	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/director"
	"github.com/joshsymonds/orrery/internal/journeys/released"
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
	// jointReleased is the Director's release notice; Data names the Change it announces.
	jointReleased = "released"
	// jointJudgment is one judgment the Director attempted through plan_decide; Data names which (jointPartial and
	// the rest) and Outcome is "ok" when the engine recorded it or "refused" when it refused it.
	jointJudgment = "judgment"
	// jointFulfilledNotice is the Director's fulfilled notice.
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
	j := &jointPlay{d: d, announced: map[string]bool{}}
	d.participant = func(ctx context.Context, t *turn) (string, error) {
		switch t.role {
		case "director":
			return j.direct(ctx, t)
		case "implementer":
			if err := j.holdLaterWriter(ctx, t.rec); err != nil {
				return "", err
			}
		}
		return d.standard(ctx, t)
	}
	d.finish = j.observe
	sc := d.scenario()
	delivered := sc.Verdict
	sc.Name, sc.Smoke, sc.Sad, sc.Groups = jointName, false, true, []string{"repair"}
	sc.Required = append(slices.Clone(sc.Required), jointPartialCheck, jointStaleCheck, jointEarlierCheck,
		jointCombinedCheck)
	// The delivery judges its proposal and publication for one Change. This case judges both for two.
	sc.Verdict = func(events []journeys.Event) []journeys.Check {
		checks := slices.DeleteFunc(delivered(events), func(c journeys.Check) bool {
			return c.Name == jointProposalCheck || c.Name == jointPublicationCheck
		})
		return append(checks, jointChecks(events)...)
	}
	return sc
}

// jointRequired names the checks jointChecks reports.
func jointRequired() []string {
	return []string{
		jointProposalCheck, jointPublicationCheck, jointPartialCheck, jointStaleCheck, jointEarlierCheck,
		jointCombinedCheck,
	}
}
