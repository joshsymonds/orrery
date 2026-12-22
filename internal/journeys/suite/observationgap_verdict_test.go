package suite

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/director"
	"github.com/joshsymonds/orrery/internal/journeys/released"
)

func observationgapRequired() []string {
	return []string{
		"unobserved-refused", "uncited-refused", "observation-recovered", "evidence-kept", "origin-preserved",
		jointCombinedCheck,
	}
}

// observationgapChecks judges the outage and its recovery:
//
//   - unobserved-refused: one judgment refused between the node's exit and its next start.
//   - uncited-refused: one judgment refused after the last assessment and before the recorded one.
//   - observation-recovered: one replacement ruling after that start, on the delivered commit, then a farewell
//     claim credited to a run neither release review had seen.
//   - evidence-kept: each obligation of each Change is assessed once. The greeting's runs, assessed before the
//     outage, are the ones held during it, after it and in the final citations.
//   - origin-preserved: the origin's refs, publications, checks and gates are the same before and after recovery.
//   - combined: one recorded judgment fulfills both Changes at the shared commit on the complete evidence.
func observationgapChecks(events []journeys.Event) []journeys.Check {
	down, up := observationgapOutage(events)
	offline := jointOne(events, jointNamed(observationgapOffline))
	unobserved := jointOne(events, jointJudged(observationgapUnobserved))
	uncited := jointOne(events, jointJudged(observationgapUncited))
	recorded := jointOne(events, jointJudged(jointCombined))
	ruling := jointOne(events, func(e journeys.Event) bool { return e.Source == blockedSource })
	head := movedHead(events, observationgapOffline)

	greeting, farewell, last := observationgapAnswers(events, down, up, ruling)
	before, beforeOK := observationgapRead[director.Citations](events, "held-offline")
	complete, completeOK := observationgapRead[director.Citations](events, "held-complete")
	r := jointDelivered(events)
	_, notices := jointNotices(events)

	return []journeys.Check{
		{Name: "unobserved-refused", Pass: down >= 0 && down < offline && offline < unobserved && unobserved < up &&
			jointRefused(events[unobserved]) && beforeOK && len(before.Farewell) == 0},
		{Name: "uncited-refused", Pass: last >= 0 && last < uncited && uncited < recorded &&
			jointRefused(events[uncited])},
		{Name: "observation-recovered", Pass: up >= 0 && up < ruling && observationgapReplaced(events[ruling], head) &&
			observationgapNew(events, farewell[observationgapClaim])},
		{
			Name: "evidence-kept",
			Pass: last >= 0 && beforeOK && completeOK && observationgapSame(before.Greeting, greeting) &&
				observationgapSame(complete.Greeting, greeting) && observationgapSame(complete.Farewell, farewell) &&
				observationgapSame(observationgapCited(r, "R1"), greeting) &&
				observationgapSame(observationgapCited(r, "R2"), farewell),
		},
		{Name: "origin-preserved", Pass: observationgapPreserved(events)},
		{Name: jointCombinedCheck, Pass: head != "" && uncited >= 0 && jointRecorded(events, uncited, notices) &&
			combinedReady(r) && pairFulfilled(r, true)[director.JointChangeID] == head},
	}
}

// observationgapOutage finds the node's exit and the start that followed it.
func observationgapOutage(events []journeys.Event) (down, up int) {
	down, up = -1, -1
	for i, e := range events {
		if e.Source != "fixture" || e.Kind != journeys.Process || e.Name != blockedNodeName {
			continue
		}
		if e.Phase == "exit" && down < 0 {
			down = i
		} else if e.Phase == "start" && down >= 0 && up < 0 {
			up = i
		}
	}
	return down, up
}

// observationgapAnswers returns the run assessed for each obligation: the
// greeting's before the node went down, the farewell's after it came back and
// its lost claim only after the ruling. last is the final answer, or -1 when
// any is missing, repeated or out of place.
func observationgapAnswers(
	events []journeys.Event, down, up, ruling int,
) (greeting, farewell map[string]string, last int) {
	greeting, farewell, last = map[string]string{}, map[string]string{}, -1
	for i, e := range events {
		if e.Name != "assessed" {
			continue
		}
		var a observationgapAssessed
		if e.Source != "observer" || json.Unmarshal(e.Data, &a) != nil || a.Observation == "" ||
			!slices.Contains(ordinaryObligations(), a.Obligation) {
			return greeting, farewell, -1
		}
		runs, placed := farewell, a.Change == director.JointChangeID && up >= 0 && i > up
		if a.Change == director.ChangeID {
			runs, placed = greeting, i < down
		} else if a.Obligation == observationgapClaim {
			placed = placed && ruling >= 0 && i > ruling
		}
		if !placed || runs[a.Obligation] != "" {
			return greeting, farewell, -1
		}
		runs[a.Obligation], last = a.Observation, i
	}
	if len(greeting) != len(ordinaryObligations()) || len(farewell) != len(ordinaryObligations()) {
		last = -1
	}
	return greeting, farewell, last
}

func observationgapReplaced(e journeys.Event, head string) bool {
	var r blockedRuling
	return e.Kind == journeys.Ruling && e.Role == "verifier" && e.Outcome == observationgapReplace &&
		json.Unmarshal(e.Data, &r) == nil && r.Candidate == head && r.Attempt != "" && r.Request != ""
}

// observationgapNew holds when neither release review had already seen the recovered run.
func observationgapNew(events []journeys.Event, recovered string) bool {
	reviews := 0
	for _, e := range events {
		if e.Name != ordinaryReviewEvent {
			continue
		}
		var review ordinaryReviewed
		if json.Unmarshal(e.Data, &review) != nil || slices.Contains(review.Observations, recovered) {
			return false
		}
		reviews++
	}
	return recovered != "" && reviews == len(jointChanges())
}

// observationgapPreserved allows only the expected proof exchanges between the two looks at the destination.
func observationgapPreserved(events []journeys.Event) bool {
	before, ok := observationgapRead[observationgapDestination](events, "destination-before")
	after, seen := observationgapRead[observationgapDestination](events, "destination-after")
	want := before.Counts
	want.Discover += observationgapRecovery().Discover
	want.Run += observationgapRecovery().Run
	return ok && seen && before.Refs != "" && before.Refs == after.Refs && after.Counts == want &&
		after.Counts.Published == 1
}

func observationgapRead[T any](events []journeys.Event, name string) (T, bool) {
	var v T
	i := jointOne(events, jointNamed(name))
	ok := i >= 0 && events[i].Source == "observer" && events[i].Outcome == "ok" &&
		json.Unmarshal(events[i].Data, &v) == nil
	return v, ok
}

func observationgapCited(r *v1.DeliveryRecord, id string) []string {
	for _, req := range r.GetRequirements() {
		if req.GetId() == id {
			return req.GetVerdict().GetRuns()
		}
	}
	return nil
}

// observationgapSame holds when runs are exactly the assessed ones, each once.
func observationgapSame(runs []string, assessed map[string]string) bool {
	want := make([]string, 0, len(assessed))
	for _, id := range assessed {
		want = append(want, id)
	}
	slices.Sort(want)
	return len(want) > 0 && len(slices.Compact(slices.Clone(want))) == len(want) &&
		slices.Equal(slices.Sorted(slices.Values(runs)), want)
}

// The grouped delivery's work and one recovery ruling. Each refused judgment
// reads the summary, both claims and the unchanged summary around its attempt.
func observationgapBudget() map[string]int {
	b := groupedBudget()
	b["start/verifier"]++
	b["prompt/recovery"] = 1
	b["ruling/recovery/"+observationgapReplace] = 1
	b["event/director/judgment"] = 3
	b["director/orrery"] += 2 * 5
	return b
}

// The grouped delivery runs 44 discoveries and eight recipes. The lost claim
// runs once more, after one rediscovery of its inputs. The returning node also
// makes collection recheck both recipes of both Changes, without running them.
func observationgapCounts() released.Counts {
	return released.Counts{Published: 1, Checked: 2, Discover: 44 + 1 + 4, Run: 8 + 1, Gates: 4}
}

// observationgapRecovery is the proof work after the outage. Only the lost
// claim runs again. The named test that finished meanwhile is kept. Four of the
// grouped delivery's discoveries always follow the farewell's measurements.
func observationgapRecovery() released.Counts {
	return released.Counts{Discover: 4 + 1 + 4, Run: 1}
}

// The lost measurement never reached go test, so its replacement restores the
// grouped total. The observer exercises the destination once more.
func observationgapGoWork() map[string]int {
	return map[string]int{
		"direct": 1, "greeting-capture": 2, "recipe": 6, "gate": 4, "checkout": 2,
		"farewell-capture": 2, "farewell-reproduction": 1, "farewell-recipe": 2,
	}
}

// observationgapTrace is the outage as the product should handle it.
func observationgapTrace(t *testing.T, r *v1.DeliveryRecord) []journeys.Event {
	t.Helper()
	encode := func(v any) []byte {
		data, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	fact := func(name string, v any) journeys.Event {
		return journeys.Event{
			Source: "observer", Kind: journeys.Proof, Name: name, Role: "director", Outcome: "ok", Data: encode(v),
		}
	}
	node := func(phase string) journeys.Event {
		return journeys.Event{Source: "fixture", Kind: journeys.Process, Name: blockedNodeName, Phase: phase}
	}
	judged := func(which, outcome string) journeys.Event {
		return journeys.Event{Source: "director", Kind: journeys.Protocol, Name: jointJudgment, Outcome: outcome,
			Data: []byte(which)}
	}
	assessed := func(change, obligation, run string) journeys.Event {
		return fact("assessed", observationgapAssessed{change, obligation, run})
	}
	review := func(change string, runs ...string) journeys.Event {
		return journeys.Event{Source: "reviewer", Kind: journeys.Proof, Name: ordinaryReviewEvent,
			Data: encode(ordinaryReviewed{Change: change, Candidate: jointSecondRevision, Observations: runs})}
	}
	shipped := func(change string) journeys.Event {
		return journeys.Event{Source: "observer", Name: jointReleased, Data: []byte(change)}
	}
	destination := observationgapDestination{Refs: "refs/heads/main " + jointSecondRevision}
	destination.Counts = observationgapCounts()
	destination.Counts.Discover -= observationgapRecovery().Discover
	destination.Counts.Run -= observationgapRecovery().Run
	after := destination
	after.Counts = observationgapCounts()
	greeting := []string{"g-claim", "g-test"}
	return []journeys.Event{
		node("start"),
		review(director.ChangeID, "rg-claim", "rg-test"),
		review(director.JointChangeID, "rf-claim", "rf-test"),
		shipped(director.ChangeID),
		shipped(director.JointChangeID),
		assessed(
			director.ChangeID,
			observationgapClaim,
			"g-claim",
		),
		assessed(director.ChangeID, "greeting-test", "g-test"),
		node("exit"),
		fact("destination-before", destination),
		wakeFact(observationgapOffline, jointSecondRevision),
		fact("held-offline", director.Citations{Greeting: greeting}),
		judged(observationgapUnobserved, "refused"),
		node("start"),
		{Source: blockedSource, Kind: journeys.Ruling, Name: blockedJudgment, Role: "verifier",
			Outcome: observationgapReplace,
			Data:    encode(blockedRuling{Candidate: jointSecondRevision, Request: "request", Attempt: "attempt"})},
		assessed(director.JointChangeID, observationgapClaim, "f-claim"),
		assessed(director.JointChangeID, "greeting-test", "f-test"),
		fact("held-complete", director.Citations{Greeting: greeting, Farewell: []string{"f-claim", "f-test"}}),
		judged(observationgapUncited, "refused"),
		judged(jointCombined, "ok"),
		{Source: "owner", Kind: journeys.Protocol, Name: jointFulfilledNotice},
		fact("destination-after", after),
		{Source: "observer", Kind: journeys.Proof, Name: jointDelivery, Outcome: "ok", Data: jointMarshal(t, r)},
	}
}

func observationgapRecord() *v1.DeliveryRecord {
	r := jointRecord()
	r.Plan.Changes[0].ReleasedRevision = jointSecondRevision
	for i, runs := range [][]string{{"g-claim", "g-test"}, {"f-claim", "f-test"}} {
		req := r.Requirements[i]
		req.Evidence, req.Verdict.Runs = nil, runs
		for _, id := range runs {
			p := jointProof(id, req.Owner, req.Id, jointSecondRevision)
			p.Phase = "interaction"
			req.Evidence = append(req.Evidence, p)
		}
	}
	return r
}

func observationgapFailed(events []journeys.Event) []string {
	var failed []string
	for _, c := range observationgapChecks(events) {
		if !c.Pass {
			failed = append(failed, c.Name)
		}
	}
	return failed
}

func TestObservationGapEvidence(t *testing.T) {
	t.Parallel()
	good := observationgapTrace(t, observationgapRecord())
	if failed := observationgapFailed(good); len(failed) != 0 {
		t.Fatalf("rejected a recovered delivery: %v", failed)
	}
	at := func(match func(journeys.Event) bool) int {
		i := jointOne(good, match)
		if i < 0 {
			t.Fatal("ambiguous event")
		}
		return i
	}
	swap := func(from, to string) func(*journeys.Event) {
		return func(e *journeys.Event) {
			if !strings.Contains(string(e.Data), from) {
				t.Errorf("%s does not hold %s", e.Name, from)
			}
			e.Data = []byte(strings.Replace(string(e.Data), from, to, 1))
		}
	}
	ruling := func(e journeys.Event) bool { return e.Source == blockedSource }
	for _, c := range []struct {
		name, fails string
		match       func(journeys.Event) bool
		change      func(*journeys.Event)
	}{
		{"premature fulfillment", "unobserved-refused", jointJudged(observationgapUnobserved),
			func(e *journeys.Event) { e.Outcome = "ok" }},
		{"farewell already observed", "unobserved-refused", jointNamed("held-offline"),
			swap(`"Farewell":null`, `"Farewell":["f-claim"]`)},
		{"omission accepted", "uncited-refused", jointJudged(observationgapUncited),
			func(e *journeys.Event) { e.Outcome = "ok" }},
		{"cancelled measurement", "observation-recovered", ruling,
			func(e *journeys.Event) { e.Outcome = blockedCancel }},
		{"other commit", "observation-recovered", ruling, swap(jointSecondRevision, jointFirstRevision)},
		{"greeting measured again", "evidence-kept", jointNamed("held-complete"), swap("g-test", "g-again")},
		{"moved ref", "origin-preserved", jointNamed("destination-after"), swap(jointSecondRevision, jointFirstRevision)},
		{"second publication", "origin-preserved", jointNamed("destination-after"),
			swap(`"Published":1`, `"Published":2`)},
		{"rebuilt", "origin-preserved", jointNamed("destination-after"), swap(`"Gates":4`, `"Gates":5`)},
		{"unrecorded judgment", jointCombinedCheck, jointJudged(jointCombined),
			func(e *journeys.Event) { e.Outcome = "refused" }},
	} {
		events := slices.Clone(good)
		c.change(&events[at(c.match)])
		if !slices.Contains(observationgapFailed(events), c.fails) {
			t.Errorf("%s: %s accepted it", c.name, c.fails)
		}
	}
	for _, name := range []string{
		"destination-before", "destination-after", "held-offline", "held-complete", jointDelivery,
	} {
		i := at(jointNamed(name))
		if len(observationgapFailed(slices.Delete(slices.Clone(good), i, i+1))) == 0 ||
			len(observationgapFailed(append(slices.Clone(good), good[i]))) == 0 {
			t.Errorf("accepted a missing or repeated %s", name)
		}
	}
}

// The recovered run must be new, current and cited. A review of the candidate cannot stand in for it.
func TestObservationGapCredit(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(*v1.DeliveryRecord){
		"reviewed run":     func(r *v1.DeliveryRecord) { r.Requirements[1].Verdict.Runs[0] = "rf-claim" },
		"omitted citation": func(r *v1.DeliveryRecord) { r.Requirements[1].Verdict.Runs = []string{"f-test"} },
		"borrowed run":     func(r *v1.DeliveryRecord) { r.Requirements[1].Verdict.Runs[0] = "g-claim" },
		"stale run":        func(r *v1.DeliveryRecord) { r.Requirements[1].Evidence[0].Applicable = false },
		"unfulfilled":      func(r *v1.DeliveryRecord) { r.State = "verifying" },
	} {
		r := proto.CloneOf(observationgapRecord())
		change(r)
		if len(observationgapFailed(observationgapTrace(t, r))) == 0 {
			t.Errorf("credited %s", name)
		}
	}
}

func TestObservationGapSelection(t *testing.T) {
	t.Parallel()
	cases, err := selectCases("delivery-fulfillment", true)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(cases, func(sc journeys.Scenario) bool { return sc.Name == observationgapCase })
	if i < 0 || cases[i].Smoke || !cases[i].Sad {
		t.Fatal("the missing observation is not an explicit fulfillment case")
	}
	for _, name := range append(
		observationgapRequired(), "publication", "delivery-work", "verification-work", "go-test-invocations",
	) {
		if !slices.Contains(cases[i].Required, name) {
			t.Errorf("missing %s", name)
		}
	}
}
