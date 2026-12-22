package suite

import (
	"encoding/json"
	"slices"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/director"
	"github.com/joshsymonds/orrery/internal/journeys/released"
)

// jointChecks judges the joint events among a delivery's events. Each check is reported once:
//
//   - proposal: exactly one owner proposal of the agreement at version 1, not yet accepted, whose Plan revision 1
//     holds each joint Change exactly once and nothing else.
//   - publication: the observer reports one publication at each Change's distinct released revision,
//     with the exact expected proof and gate counts for each.
//   - partial-refused: exactly one Director partial judgment, refused, after the first joint release notice and
//     before the other.
//   - stale-refused and earlier-obligation: exactly one Director judgment of each, refused, after both release
//     notices and before the combined judgment.
//   - combined: one release notice per joint Change; exactly one Director combined judgment, recorded after both;
//     exactly one fulfilled notice after it; and the observer's one delivery record credits both releases
//     (jointFulfilled).
func jointChecks(events []journeys.Event) []journeys.Check {
	record := jointDelivered(events)
	first, notices := jointNotices(events)
	// Both notices are needed to place any judgment. lo and hi are the first notice of each Change, in order.
	lo, hi := -1, -1
	if len(first) == len(jointChanges()) {
		a, b := first[jointChanges()[0]], first[jointChanges()[1]]
		if a < b {
			lo, hi = a, b
		}
	}
	combined := slices.IndexFunc(events, jointJudged(jointCombined))
	between := func(which string, after, before int) bool {
		i := jointOne(events, jointJudged(which))
		return i >= 0 && after >= 0 && after < i && i < before && jointRefused(events[i])
	}
	return []journeys.Check{
		{Name: jointProposalCheck, Pass: jointOffered(events)},
		{Name: jointPublicationCheck, Pass: jointPublicationsHold(events, record)},
		{Name: jointPartialCheck, Pass: between(jointPartial, lo, hi)},
		{Name: jointStaleCheck, Pass: combined >= 0 && between(jointStale, hi, combined)},
		{Name: jointEarlierCheck, Pass: combined >= 0 && between(jointEarlier, hi, combined)},
		{Name: jointCombinedCheck, Pass: jointRecorded(events, hi, notices) && jointFulfilled(record) != nil},
	}
}

// jointOne returns the index of the one event that matches, or -1 when none or several do.
func jointOne(events []journeys.Event, match func(journeys.Event) bool) int {
	found := -1
	for i, e := range events {
		if !match(e) {
			continue
		}
		if found >= 0 {
			return -1
		}
		found = i
	}
	return found
}

func jointNamed(name string) func(journeys.Event) bool {
	return func(e journeys.Event) bool { return e.Name == name }
}

// jointJudged matches every report of the judgment which, whoever made it.
func jointJudged(which string) func(journeys.Event) bool {
	return func(e journeys.Event) bool { return e.Name == jointJudgment && string(e.Data) == which }
}

func jointRefused(e journeys.Event) bool { return e.Source == "director" && e.Outcome == "refused" }

// jointNotices returns, for each joint Change the observer confirmed, the index of its first release notice and how
// many notices name it.
func jointNotices(events []journeys.Event) (first, count map[string]int) {
	first, count = map[string]int{}, map[string]int{}
	for i, e := range events {
		change := string(e.Data)
		if e.Name != jointReleased || e.Source != "observer" || !slices.Contains(jointChanges(), change) {
			continue
		}
		if count[change] == 0 {
			first[change] = i
		}
		count[change]++
	}
	return first, count
}

// jointRecorded holds when each joint Change was observed once, the one combined judgment was recorded after the
// later announcement, and the one fulfilled notice follows it.
func jointRecorded(events []journeys.Event, hi int, notices map[string]int) bool {
	for _, id := range jointChanges() {
		if notices[id] != 1 {
			return false
		}
	}
	c := jointOne(events, jointJudged(jointCombined))
	if c < 0 || events[c].Source != "director" || events[c].Outcome != "ok" || c < hi {
		return false
	}
	f := jointOne(events, jointNamed(jointFulfilledNotice))
	return hi >= 0 && f > c && events[f].Source == "owner"
}

// jointOffered holds for exactly one owner read of the unaccepted agreement whose first Plan holds each joint Change
// once and nothing else.
func jointOffered(events []journeys.Event) bool {
	i := jointOne(events, jointNamed(jointProposalCheck))
	var r v1.DeliveryRecord
	if i < 0 || events[i].Source != "owner" || proto.Unmarshal(events[i].Data, &r) != nil {
		return false
	}
	ids := make([]string, 0, len(r.GetPlan().GetChanges()))
	for _, c := range r.GetPlan().GetChanges() {
		ids = append(ids, c.GetId())
	}
	slices.Sort(ids)
	return r.GetContract() == director.ContractID && r.GetVersion() == 1 && r.GetAcceptedPlan() == 0 &&
		r.GetPlan().GetRevision() == 1 && slices.Equal(ids, slices.Sorted(slices.Values(jointChanges())))
}

// jointDelivered is the observer's one read of the delivery, or nil.
func jointDelivered(events []journeys.Event) *v1.DeliveryRecord {
	i := jointOne(events, jointNamed(jointDelivery))
	r := new(v1.DeliveryRecord)
	if i < 0 || events[i].Source != "observer" || proto.Unmarshal(events[i].Data, r) != nil {
		return nil
	}
	return r
}

// jointPublicationsHold checks the work on each revision separately so
// extra work on one Change cannot compensate for a missing check on the other.
func jointPublicationsHold(events []journeys.Event, record *v1.DeliveryRecord) bool {
	// The first observation includes both greeting reviews. The second
	// counts only the additional work for the farewell and the four
	// fulfillment assessments across both Changes.
	want := map[string]released.Counts{
		director.ChangeID:      {Published: 1, Checked: 2, Discover: 20, Run: 4, Gates: 2},
		director.JointChangeID: {Published: 1, Checked: 2, Discover: 32, Run: 6, Gates: 1},
	}
	return pairPublicationsHold(events, record, want)
}

func pairPublicationsHold(events []journeys.Event, record *v1.DeliveryRecord, want map[string]released.Counts) bool {
	if record == nil {
		return false
	}
	revisions := map[string]string{}
	for _, c := range record.GetPlan().GetChanges() {
		if _, seen := revisions[c.GetId()]; !seen {
			revisions[c.GetId()] = c.GetReleasedRevision()
		}
	}
	published := map[string]int{}
	for _, e := range events {
		if e.Name != jointPublication {
			continue
		}
		var r jointRelease
		if e.Source != "observer" || e.Kind != journeys.Proof || e.Outcome != "ok" ||
			json.Unmarshal(e.Data, &r) != nil ||
			!slices.Contains(jointChanges(), r.Change) {
			return false
		}
		if r.Revision == "" || r.Revision != revisions[r.Change] || r.Counts != want[r.Change] {
			return false
		}
		published[r.Change]++
	}
	first, second := jointChanges()[0], jointChanges()[1]
	return published[first] == 1 && published[second] == 1 && revisions[first] != revisions[second]
}

// jointFulfilled returns each joint Change's released revision when r is this agreement's original Plan fulfilled
// across both: each Change authorized at version 1, Plan 1 and released at its own revision; every requirement owned
// by a joint Change, each Change owning one; and every requirement judged holds, citing at least one run of its owner,
// each cited run an applicable holding proof of that requirement at version 1, Plan 1 and the released revision of
// the Change it belongs to. Otherwise, including for partial or stale evidence, it returns nil.
func jointFulfilled(r *v1.DeliveryRecord) map[string]string {
	return pairFulfilled(r, false)
}

func pairFulfilled(r *v1.DeliveryRecord, grouped bool) map[string]string {
	if r.GetDesign() != director.DesignID || r.GetContract() != director.ContractID || r.GetOwnerVersion() != 1 ||
		r.GetVersion() != 1 || r.GetAcceptedPlan() != 1 || r.GetPlan().GetRevision() != 1 ||
		r.GetState() != "fulfilled" || r.GetSnapshot() == "" || len(r.GetPlan().GetChanges()) != len(jointChanges()) {
		return nil
	}
	released := map[string]string{}
	for _, c := range r.GetPlan().GetChanges() {
		if !slices.Contains(jointChanges(), c.GetId()) || released[c.GetId()] != "" || c.GetAuthorizedPlan() != 1 ||
			c.GetAuthorizedVersion() != 1 || c.GetReleasedRevision() == "" {
			return nil
		}
		released[c.GetId()] = c.GetReleasedRevision()
	}
	if (released[director.ChangeID] == released[director.JointChangeID]) != grouped {
		return nil
	}
	owned := map[string]int{}
	for _, req := range r.GetRequirements() {
		owned[req.GetOwner()]++
		if !jointCredited(req, released, grouped) {
			return nil
		}
	}
	if len(owned) != len(jointChanges()) {
		return nil
	}
	for _, id := range jointChanges() {
		if owned[id] != 1 {
			return nil
		}
	}
	return released
}

// jointCredited holds when req is judged holds on runs that are each an applicable holding proof of req by its owner
// or a contributor at its released revision. The earlier checkout can only
// show its own result. Each owner shipping the combination must cite a
// measurement of both.
func jointCredited(req *v1.DeliveryRequirement, released map[string]string, grouped bool) bool {
	v := req.GetVerdict()
	if v.GetRequirement() != req.GetId() || v.GetVerdict() != "holds" || len(v.GetRuns()) == 0 {
		return false
	}
	if req.GetOwner() == director.ChangeID && req.GetId() != "R1" ||
		req.GetOwner() == director.JointChangeID && req.GetId() != "R2" {
		return false
	}
	want := "observation"
	if grouped || req.GetOwner() == director.JointChangeID {
		want = "interaction"
	}
	owner := false
	seen := make(map[string]bool)
	for _, run := range v.GetRuns() {
		if seen[run] {
			return false
		}
		seen[run] = true
		p := creditedRun(req, run, released, 1)
		if p == nil || (!grouped && p.GetChange() == director.ChangeID && p.GetPhase() == "interaction") {
			return false
		}
		owner = owner || (p.GetChange() == req.GetOwner() && p.GetPhase() == want)
	}
	return owner
}

// Several witnesses may share a run only if that run identifies one measurement.
func creditedRun(req *v1.DeliveryRequirement, run string, released map[string]string, plan int64) *v1.DeliveryProof {
	var match *v1.DeliveryProof
	for _, p := range req.GetEvidence() {
		if !p.GetApplicable() || p.GetRun() != run {
			continue
		}
		if run == "" || p.GetRequirement() != req.GetId() || p.GetVerdict() != "holds" ||
			p.GetVersion() != 1 || p.GetPlan() != plan || p.GetRevision() == "" || p.GetRevision() != released[p.GetChange()] ||
			(p.GetChange() != req.GetOwner() && !slices.Contains(req.GetContributors(), p.GetChange())) {
			return nil
		}
		if match != nil && (match.GetChange() != p.GetChange() || match.GetPhase() != p.GetPhase() ||
			match.GetSpecification() != p.GetSpecification()) {
			return nil
		}
		match = p
	}
	return match
}
