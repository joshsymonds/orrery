package suite

import (
	"encoding/json"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/director"
	"github.com/joshsymonds/orrery/internal/journeys/released"
	"github.com/joshsymonds/orrery/internal/journeys/workflow"
)

// correctedCase ships the grouped pair with a defect no agreed test, gate or review catches. The Director finds it in
// the published program, rejects the pair, moves the requirement to a corrective Change under the same agreement and
// judges the new combination on new proof alone.
func correctedCase() journeys.Scenario {
	d := overlapDelivery()
	d.farewell = workflow.FarewellRemembered
	c := &correctedPlay{d: d}
	d.participant = c.turn
	d.finish = c.observe
	sc := d.scenario()
	sc.Name, sc.Smoke, sc.Sad, sc.Groups = correctedName, false, true, []string{"delivery-fulfillment"}
	correctedSetup(&sc)
	sc.Required = append(sc.Required, "concurrent-writers", "independent-reviews", "rejected", "old-proof-refused",
		"combined", "corrected-behavior", "history", "delivery-work", "verification-work")
	verdict := sc.Verdict
	sc.Verdict = func(events []journeys.Event) []journeys.Check {
		checks := slices.DeleteFunc(verdict(events), func(c journeys.Check) bool {
			return c.Name == jointProposalCheck || c.Name == jointPublicationCheck
		})
		return append(checks, correctedChecks(events)...)
	}
	return countGoWork(sc, correctedGoWork())
}

// The grouped pair's own go tests, then the correction: a baseline, a candidate and a reproduction of TestFarewell,
// its gate, and two recipes in its review. The new combination measures the greeting, the released farewell and the
// correction, each at its own release and each with both recipes.
func correctedGoWork() map[string]int {
	return map[string]int{
		"direct": 1, "greeting-capture": 2, "farewell-capture": 2, "farewell-reproduction": 1 + 3,
		"gate": 4 + 1, "recipe": 6 + 1 + 4, "farewell-recipe": 2 + 1 + 2, "checkout": 1,
	}
}

// The rejected release is counted after its four fulfillment measurements. The rest belongs to the correction and the
// new combination.
func correctedCounts() (rejected, corrected released.Counts) {
	return released.Counts{Published: 1, Checked: 2, Discover: 44, Run: 8, Gates: 4},
		released.Counts{Published: 1, Checked: 2, Discover: 42, Run: 2 + 6, Gates: 1}
}

// The correction takes one more solo delivery and two more Director turns. Its writer and reviewer each make five Git
// calls. The Director reads the failure and plans (4), answers six more obligations across seven pages (3*17 + 7),
// attempts four judgments on old proof (3 + 9) and makes one on new proof (4). R2 now carries two Changes' evidence,
// so each of the two reads of it under the second Plan continues once.
func correctedBudget() map[string]int {
	b := groupedBudget()
	b["prompt/director"] += 2
	b["event/director/judgment"] += 3
	b["director/orrery"] += 4 + 3*17 + 7 + 3 + 9 + 4 + 2
	b["implementer/git"] += 5
	b["implementer/tee"] += 2
	b["verifier/git"] += 5
	b["verifier/orrery"] += 17
	for _, role := range []string{"planner", "implementer", "verifier"} {
		b["start/"+role]++
		b["prompt/"+role]++
	}
	return b
}

func correctedChecks(events []journeys.Event) []journeys.Check {
	first, second := movedHead(events, "receipts-checked"), movedHead(events, "correction-reviewed")
	rejected := correctedRead(events, correctedFirstRead)
	final := correctedRead(events, jointDelivery)
	return []journeys.Check{
		{Name: jointProposalCheck, Pass: jointOffered(events)},
		{Name: "concurrent-writers", Pass: overlappingWriters(events)},
		{Name: "independent-reviews", Pass: correctedReviews(events, first, second)},
		{Name: jointPublicationCheck, Pass: correctedPublications(events, first, second)},
		{Name: "rejected", Pass: rejectedPair(rejected, first)},
		{Name: "old-proof-refused", Pass: correctedOrder(events)},
		{Name: "combined", Pass: correctedOrder(events) && correctedDelivery(final, first, second)},
		{Name: "corrected-behavior", Pass: second != "" && movedHead(events, "corrected-behavior") == second},
		{Name: "history", Pass: correctedHistory(rejected, correctedRead(events, correctedHistoryRead), final)},
		{Name: "delivery-work", Pass: correctedWork(events)},
		{Name: "verification-work", Pass: correctedProof(events)},
	}
}

func correctedRead(events []journeys.Event, name string) *v1.DeliveryRecord {
	i := jointOne(events, jointNamed(name))
	r := new(v1.DeliveryRecord)
	if i < 0 || events[i].Source != "observer" || proto.Unmarshal(events[i].Data, r) != nil {
		return nil
	}
	return r
}

// correctedReviews holds when both members approved the pair and a third reviewer, on observations of its own,
// approved the correction afterwards.
func correctedReviews(events []journeys.Event, first, second string) bool {
	i := slices.IndexFunc(events, jointNamed("receipts-checked"))
	if i < 0 || !groupReviews(events[:i], first) {
		return false
	}
	j := jointOne(events[i:], jointNamed(ordinaryReviewEvent))
	if j < 0 || second == "" || second == first {
		return false
	}
	last := events[i+j]
	head, err := approvedCandidate([]journeys.Event{last})
	var review ordinaryReviewed
	if err != nil || head != second || json.Unmarshal(last.Data, &review) != nil ||
		review.Change != director.CorrectiveChangeID || len(review.Observations) != 2 {
		return false
	}
	for _, e := range events[:i] {
		var earlier ordinaryReviewed
		if e.Name == ordinaryReviewEvent && (json.Unmarshal(e.Data, &earlier) != nil || e.Attempt == last.Attempt ||
			earlier.Caller == review.Caller || slices.ContainsFunc(earlier.Observations, func(id string) bool {
			return slices.Contains(review.Observations, id)
		})) {
			return false
		}
	}
	return true
}

func correctedPublications(events []journeys.Event, first, second string) bool {
	var seen []jointRelease
	for _, e := range events {
		if e.Name != jointPublication {
			continue
		}
		var r jointRelease
		if e.Source != "observer" || e.Kind != journeys.Proof || e.Outcome != "ok" || json.Unmarshal(e.Data, &r) != nil {
			return false
		}
		seen = append(seen, r)
	}
	rejected, corrected := correctedCounts()
	return first != "" && second != "" && first != second && slices.Equal(seen, []jointRelease{
		{director.ChangeID, first, rejected}, {director.CorrectiveChangeID, second, corrected},
	})
}

// correctedOrder holds when the rejection, both refusals of the old proof and the one accepted judgment came in turn.
func correctedOrder(events []journeys.Event) bool {
	last := -1
	for _, step := range []struct {
		match   func(journeys.Event) bool
		source  string
		outcome string
	}{
		{jointNamed("receipts-checked"), "observer", "ok"},
		{jointJudged(correctedRejected), "director", "ok"},
		{jointNamed("correction-planned"), "observer", "ok"},
		{jointJudged(correctedUnshipped), "director", "refused"},
		{jointNamed("correction-reviewed"), "observer", "ok"},
		{jointJudged(correctedSuperseded), "director", "refused"},
		{jointJudged(jointCombined), "director", "ok"},
		{jointNamed("corrected-behavior"), "observer", "ok"},
	} {
		i := jointOne(events, step.match)
		if i <= last || events[i].Source != step.source || events[i].Outcome != step.outcome {
			return false
		}
		last = i
	}
	return true
}

func correctedVerdicts(r *v1.DeliveryRecord) string {
	parts := make([]string, 0, len(r.GetRequirements()))
	for _, req := range r.GetRequirements() {
		parts = append(parts, req.GetId()+" "+req.GetOwner()+" "+req.GetVerdict().GetVerdict())
	}
	return strings.Join(parts, "\n")
}

// rejectedPair holds when the owner can read that the pair shipped at first and does not fulfill the agreement.
func rejectedPair(r *v1.DeliveryRecord, first string) bool {
	return first != "" && r.GetState() == "needs_work" && r.GetSnapshot() != "" && r.GetPlan().GetRevision() == 1 &&
		jointReleasedAt(r, director.ChangeID) == first && jointReleasedAt(r, director.JointChangeID) == first &&
		correctedVerdicts(r) == "R1 "+director.ChangeID+" holds\nR2 "+director.JointChangeID+" fails"
}

// correctedDelivery holds when the owner's original acceptance is fulfilled by the second Plan, each Change keeps the
// authority it was started under, and every cited run measured the new combination at its Change's own release.
func correctedDelivery(r *v1.DeliveryRecord, first, second string) bool {
	if first == "" || second == "" || r.GetContract() != director.ContractID || r.GetState() != "fulfilled" ||
		r.GetSnapshot() == "" || r.GetVersion() != 1 || r.GetOwnerVersion() != 1 || r.GetAcceptedPlan() != 1 ||
		r.GetPlan().GetRevision() != 2 || r.GetPendingSeq() != 0 ||
		correctedVerdicts(r) != "R1 "+director.ChangeID+" holds\nR2 "+director.CorrectiveChangeID+" holds" {
		return false
	}
	type member struct {
		id, released string
		plan         int64
	}
	members := make([]member, 0, len(r.GetPlan().GetChanges()))
	for _, c := range r.GetPlan().GetChanges() {
		if c.GetAuthorizedVersion() != 1 {
			return false
		}
		members = append(members, member{c.GetId(), c.GetReleasedRevision(), c.GetAuthorizedPlan()})
	}
	if !slices.Equal(members, []member{
		{director.ChangeID, first, 1}, {director.JointChangeID, first, 1}, {director.CorrectiveChangeID, second, 2},
	}) {
		return false
	}
	return slices.Equal(correctedCited(r, "R1"), []string{director.ChangeID + " observation"}) &&
		slices.Equal(correctedCited(r, "R2"), []string{
			director.JointChangeID + " observation", director.CorrectiveChangeID + " interaction",
		})
}

// correctedCited lists, once each, the Change and phase of every run cited for requirement id. It is nil when any
// cited run is not applicable, passing proof under the second Plan at its own Change's release.
func correctedCited(r *v1.DeliveryRecord, id string) []string {
	var cited []string
	for _, req := range r.GetRequirements() {
		if req.GetId() != id {
			continue
		}
		for _, run := range req.GetVerdict().GetRuns() {
			i := slices.IndexFunc(req.GetEvidence(), func(p *v1.DeliveryProof) bool { return p.GetRun() == run })
			if i < 0 {
				return nil
			}
			p := req.GetEvidence()[i]
			if !p.GetApplicable() || p.GetVerdict() != "holds" || p.GetPlan() != 2 || p.GetRevision() == "" ||
				p.GetRevision() != jointReleasedAt(r, p.GetChange()) {
				return nil
			}
			cited = append(cited, p.GetChange()+" "+p.GetPhase())
		}
	}
	slices.Sort(cited)
	return slices.Compact(cited)
}

// correctedHistory holds when the rejection still reads as it was filed and every decision remains in order.
func correctedHistory(rejected, filed, final *v1.DeliveryRecord) bool {
	if rejected == nil || filed == nil || final == nil || filed.GetSnapshot() != rejected.GetSnapshot() ||
		filed.GetState() != rejected.GetState() || filed.GetJudgment() != rejected.GetJudgment() ||
		!proto.Equal(filed.GetPlan(), rejected.GetPlan()) || len(filed.GetRequirements()) != len(rejected.GetRequirements()) {
		return false
	}
	for i, req := range filed.GetRequirements() {
		if !proto.Equal(req, rejected.GetRequirements()[i]) {
			return false
		}
	}
	made := make([]string, 0, len(final.GetDecisions()))
	for _, d := range final.GetDecisions() {
		made = append(made, d.GetActor()+" "+d.GetAction())
	}
	return slices.Equal(made, []string{"director plan", "owner begin", "judge judge", "director plan", "judge judge"})
}

func correctedWork(events []journeys.Event) bool {
	budget := correctedBudget()
	assessed, settled := 0, 0
	for _, e := range events {
		if e.Name != "assessment-page" {
			continue
		}
		if e.Source != "observer" || e.Role != "director" || e.Kind != journeys.Protocol || e.Bytes <= 0 {
			return false
		}
		switch e.Outcome {
		case "question":
			assessed++
		case "pair":
			assessed += 2
			budget["director/orrery"]--
		case "settled":
			settled++
		default:
			return false
		}
	}
	return settled == 2 && assessed == 4+6 && repairWork(events, budget)
}

func correctedProof(events []journeys.Event) bool {
	var launches []gateLaunch
	if !gateRead(events, gateFactsEvent, &launches) {
		return false
	}
	a, b := correctedCounts()
	return len(gateEvery(launches, gateCheckScript, "")) == a.Gates+b.Gates &&
		len(gateEvery(launches, gateProofScript, gateRun)) == a.Run+b.Run &&
		len(gateEvery(launches, gateProofScript, gateDiscover)) == a.Discover+b.Discover &&
		len(launches) == a.Gates+a.Run+a.Discover+b.Gates+b.Run+b.Discover
}
