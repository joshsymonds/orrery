package suite

import (
	"context"
	"errors"
	"slices"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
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
var jointChanges = []string{director.ChangeID, director.JointChangeID}

// jointRelease is the observer's account of one Change's private release at Revision.
type jointRelease struct {
	Change, Revision string
	Counts           released.Counts
}

// errJointPending fails the case closed until its Director and release checks are scripted.
var errJointPending = errors.New("repair-combined: the joint Director and release checks are not scripted yet")

func jointCase() journeys.Scenario {
	d := newDelivery()
	d.participant = func(ctx context.Context, t *turn) (string, error) {
		if t.role == "director" {
			return "", errJointPending
		}
		return d.standard(ctx, t)
	}
	d.finish = func(context.Context, journeys.Recorder) error { return errJointPending }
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

// jointChecks judges the joint events among a delivery's events. Each check is reported once:
//
//   - proposal: exactly one owner proposal of the agreement at version 1, not yet accepted, whose Plan revision 1
//     holds each joint Change exactly once and nothing else.
//   - publication: per joint Change exactly one observer publication with one publication, a check, a proof discovery
//     and run, at the revision the observer's one delivery record releases that Change at; the two revisions differ.
//   - partial-refused: exactly one Director partial judgment, refused, after the first joint release notice and
//     before the other.
//   - stale-refused and earlier-obligation: exactly one Director judgment of each, refused, after both release
//     notices and before the accepted combined judgment.
//   - combined: one release notice per joint Change; exactly one Director combined judgment, recorded after both;
//     exactly one fulfilled notice after it; and the observer's one delivery record credits both releases
//     (jointFulfilled).
func jointChecks([]journeys.Event) []journeys.Check {
	checks := make([]journeys.Check, 0, len(jointRequired()))
	for _, name := range jointRequired() {
		checks = append(checks, journeys.Check{Name: name})
	}
	return checks
}

// jointFulfilled returns each joint Change's released revision when r is this agreement's original Plan fulfilled
// across both: each Change authorized at version 1, Plan 1 and released at its own revision; every requirement owned
// by a joint Change, each Change owning one; and every requirement judged holds, citing at least one run of its owner,
// each cited run an applicable holding proof of that requirement at version 1, Plan 1 and the released revision of
// the Change it belongs to. Otherwise, including for partial or stale evidence, it returns nil.
func jointFulfilled(*v1.DeliveryRecord) map[string]string {
	return nil
}
