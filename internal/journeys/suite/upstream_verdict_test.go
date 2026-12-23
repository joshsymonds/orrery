package suite

import (
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/director"
	"github.com/joshsymonds/orrery/internal/journeys/released"
)

const (
	upstreamBranchLog    = "branch-history"
	upstreamMainLog      = "main-history"
	upstreamPublishedLog = "published-history"
)

func checkUpstream(sc journeys.Scenario, conflict bool) journeys.Scenario {
	sc.Required = append(
		slices.Concat(sc.Required, gateRequired(), policyRequired()),
		"upstream-move", "upstream-history", "assessment-reads", "delivery-work", "verification-work",
		"owner-conversation",
	)
	counts := upstreamCounts()
	counts.Gates = upstreamGates(conflict)
	if conflict {
		sc.Required = append(sc.Required, "upstream-resolution")
	}
	check := sc.Verdict
	sc.Verdict = func(events []journeys.Event) []journeys.Check {
		checks := slices.Concat(
			check(events), gateChecksFor(events, counts.Gates), upstreamPolicy(events, conflict),
		)
		for i := range checks {
			if checks[i].Name == gateAdmissionCheck {
				checks[i].Pass = upstreamAdmission(events)
			}
		}
		budget := upstreamCommands(events)
		if conflict {
			budget["start/integrator"], budget["prompt/integrator"] = 1, 1
			budget["integrator/git"], budget["integrator/tee"] = 7, 1
			checks = append(checks, journeys.Check{Name: "upstream-resolution", Pass: upstreamResolved(events)})
		}
		return append(checks,
			journeys.Check{Name: "upstream-move", Pass: upstreamMoved(events)},
			journeys.Check{Name: "upstream-history", Pass: upstreamHistoryHolds(events)},
			journeys.Check{Name: "assessment-reads", Pass: ordinaryAssessmentWork(events)},
			journeys.Check{Name: "delivery-work", Pass: withinDeliveryBudget(events, budget)},
			journeys.Check{Name: "verification-work", Pass: publicationWork(events, counts)},
			journeys.Check{Name: "owner-conversation", Pass: upstreamConversation(events)},
		)
	}
	requireWardenWork(&sc)
	// The take reproduces the agreement's test on the incoming base and runs
	// its own gate. The integration repeats both on the combined tree.
	return countGoWork(sc, map[string]int{
		"greeting-capture": 2, "direct": 2, "recipe": 4, "gate": counts.Gates, "checkout": 1,
	})
}

func upstreamCounts() released.Counts {
	return released.Counts{Published: 1, Checked: 2, Discover: 12, Run: 4, Gates: upstreamGates(false)}
}

// The take gates main and the integration gates the combined tree. On a
// conflict kinds.Integrate also gates the resolver's merge before composing it
// (roundChecks). That merge then becomes the batch's revision unchanged, and
// verifyCandidate gates it again. roundRun gives the first gate the round's own
// run id, so the engine holds two checks for one commit and reuses neither.
func upstreamGates(conflict bool) int {
	if conflict {
		return 3
	}
	return 2
}

// One writer, one Planner and one reviewer, as in an ordinary delivery. The
// Director also takes the owner's request and the notice of how it ended.
func upstreamCommands(events []journeys.Event) map[string]int {
	b := ordinaryCommands(events)
	b["prompt/director"] += 2
	b["director/orrery"] += 3 // The take, the stored base and the second capture command.
	b["implementer/git"] = 9
	b["verifier/git"] = 5
	return b
}

// Both witnesses and both reproductions run under ordinary grants.
func upstreamAdmission(events []journeys.Event) bool {
	var launches []gateLaunch
	var captures []gateSize
	if !gateRead(events, gateFactsEvent, &launches) || !gateRead(events, captureGrantsEvent, &captures) {
		return false
	}
	return len(captures) == 4 &&
		!slices.ContainsFunc(captures, gateSize.unadmitted) &&
		!slices.ContainsFunc(launches, func(l gateLaunch) bool {
			executed := l.Script == gateCheckScript || l.Action == gateRun
			return executed && (!l.Holder || !l.Granted || l.Reserved)
		})
}

func upstreamOrder() []string {
	return []string{
		upstreamHeld, upstreamPushed, upstreamStored, upstreamTaken, upstreamKept, upstreamWritten,
		upstreamCandidate, upstreamParents, ordinaryReviewEvent, upstreamPublished, "combined", "publication",
	}
}

// upstreamMoved holds when one writer kept its original checkout across the
// take, and the integration it handed to joins its commit to the moved base.
func upstreamMoved(events []journeys.Event) bool {
	want := upstreamOrder()
	order := make([]string, 0, len(want))
	var parents string
	writer := map[string]bool{}
	for _, e := range events {
		if !slices.Contains(want, e.Name) {
			continue
		}
		order = append(order, e.Name)
		switch e.Name {
		case upstreamHeld, upstreamKept, upstreamWritten:
			if e.Role != "implementer" || e.Attempt == "" {
				return false
			}
			writer[e.Attempt] = true
		case upstreamParents:
			parents = string(e.Data)
		}
	}
	at := func(name string) string { return movedHead(events, name) }
	base, pushed, taken, written := at(upstreamHeld), at(upstreamPushed), at(upstreamTaken), at(upstreamWritten)
	candidate, err := approvedCandidate(events)
	distinct := map[string]bool{base: true, pushed: true, written: true, candidate: true}
	return err == nil && slices.Equal(order, want) && len(writer) == 1 && !distinct[""] && len(distinct) == 4 &&
		at(upstreamKept) == base && taken == pushed && at(upstreamStored) == taken &&
		at(upstreamCandidate) == candidate && at(upstreamPublished) == candidate && parents == taken+" "+written
}

// The Change branch advanced once for the take and once for the integration.
// Origin held only the neighbor's commit and then the reviewed candidate.
func upstreamHistoryHolds(events []journeys.Event) bool {
	base, pushed := movedHead(events, upstreamHeld), movedHead(events, upstreamPushed)
	candidate := movedHead(events, upstreamCandidate)
	if base == "" || pushed == "" || candidate == "" {
		return false
	}
	for name, want := range map[string][]string{
		upstreamBranchLog:    {candidate, pushed, base},
		upstreamMainLog:      {candidate, pushed},
		upstreamPublishedLog: {candidate},
	} {
		i := jointOne(events, jointNamed(name))
		if i < 0 || events[i].Source != "observer" || !slices.Equal(strings.Fields(string(events[i].Data)), want) {
			return false
		}
	}
	return true
}

func upstreamConversation(events []journeys.Event) bool {
	prompts, replies, ok := conversationTexts(events)
	return ok && len(prompts) == 4 && prompts[0] == director.Prompt && prompts[1] == upstreamRequest &&
		strings.Contains(prompts[2], upstreamTell) && strings.Contains(prompts[3], combinedPrompt) &&
		slices.Equal(replies, []string{proposalReply, upstreamAsked, upstreamSettled, upstreamDone})
}

// upstreamTrace is a correct move: the writer's base, the neighbor's push,
// the retained commit and their integration.
func upstreamTrace() []journeys.Event {
	base, written := strings.Repeat("d", 40), strings.Repeat("e", 40)
	byWriter := func(name, commit string) journeys.Event {
		e := wakeFact(name, commit)
		e.Role, e.Attempt = "implementer", "writer"
		return e
	}
	return []journeys.Event{
		byWriter(upstreamHeld, base),
		wakeFact(upstreamPushed, wakeNeighbor),
		wakeFact(upstreamStored, wakeNeighbor),
		wakeFact(upstreamTaken, wakeNeighbor),
		byWriter(upstreamKept, base),
		byWriter(upstreamWritten, written),
		wakeFact(upstreamCandidate, wakeCandidate),
		wakeFact(upstreamParents, wakeNeighbor+" "+written),
		wakeReview("reviewer", wakeCandidate, "fresh"),
		wakeFact(upstreamPublished, wakeCandidate),
		{Source: "director", Kind: journeys.Protocol, Name: "combined"},
		{Source: "observer", Kind: journeys.Proof, Name: "publication"},
		wakeFact(upstreamBranchLog, wakeCandidate+"\n"+wakeNeighbor+"\n"+base),
		wakeFact(upstreamMainLog, wakeCandidate+"\n"+wakeNeighbor+"\n"),
		wakeFact(upstreamPublishedLog, wakeCandidate+"\n"),
	}
}

func TestDeliveryUpstreamMove(t *testing.T) {
	t.Parallel()
	good := upstreamTrace()
	if !upstreamMoved(good) || !upstreamHistoryHolds(good) {
		t.Fatal("rejected a correct move")
	}
	base, written := string(good[0].Data), string(good[5].Data)
	for _, bad := range []struct{ name, event, data string }{
		{"checkout moved under the writer", upstreamKept, wakeNeighbor},
		{"stored base left behind", upstreamStored, base},
		{"branch left behind", upstreamTaken, base},
		{"stale base integrated", upstreamParents, base + " " + written},
		{"retained edit lost", upstreamParents, wakeNeighbor},
		{"obsolete integration", upstreamCandidate, written},
		{"obsolete publication", upstreamPublished, written},
	} {
		events := slices.Clone(good)
		events[jointOne(events, jointNamed(bad.event))].Data = []byte(bad.data)
		if upstreamMoved(events) {
			t.Errorf("accepted %s", bad.name)
		}
	}
	second := slices.Clone(good)
	second[5].Attempt = "second"
	early := slices.Clone(good)
	early[3], early[4] = early[4], early[3]
	stale := slices.Clone(good)
	stale[8] = wakeReview("reviewer", written, "old")
	if upstreamMoved(second) || upstreamMoved(early) || upstreamMoved(stale) || upstreamMoved(good[1:]) {
		t.Error("accepted another writer, an early release, an obsolete review or a missing hold")
	}
	for name, history := range map[string]string{
		upstreamBranchLog:    wakeCandidate + "\n" + wakeNeighbor + "\n" + wakeNeighbor + "\n" + base,
		upstreamMainLog:      wakeCandidate + "\n" + written + "\n" + wakeNeighbor,
		upstreamPublishedLog: wakeCandidate + "\n" + written,
	} {
		events := slices.Clone(good)
		events[jointOne(events, jointNamed(name))].Data = []byte(history)
		if upstreamHistoryHolds(events) {
			t.Errorf("accepted an extra move in %s", name)
		}
	}
}

func TestDeliveryUpstreamConversation(t *testing.T) {
	t.Parallel()
	tell := "<orrery-event " + upstreamTell + `1">The take ended.</orrery-event>`
	good := wakeConversation(t, "prompt", director.Prompt, "reply", proposalReply,
		"prompt", upstreamRequest, "reply", upstreamAsked, "prompt", tell, "reply", upstreamSettled,
		"prompt", combinedPrompt, "reply", upstreamDone)
	if !upstreamConversation(good) {
		t.Fatal("rejected the owner's conversation")
	}
	extra := wakeConversation(t, "prompt", tell, "reply", upstreamSettled)
	if upstreamConversation(slices.Concat(good, extra)) || upstreamConversation(good[:6]) {
		t.Error("accepted a repeated notice or a missing answer")
	}
}

func TestDeliveryUpstreamSelection(t *testing.T) {
	t.Parallel()
	cases, err := selectCases("case-"+upstreamCase, true)
	if err != nil || len(cases) != 1 || cases[0].Smoke {
		t.Fatalf("select %s: %v", upstreamCase, err)
	}
	for _, name := range []string{
		"upstream-move", "upstream-history", "warden-work", "go-test-invocations", "delivery-work",
		"verification-work", gateLimitCheck, gateAdmissionCheck, "participant-tools", "owner-conversation",
	} {
		if !slices.Contains(cases[0].Required, name) {
			t.Errorf("missing %s", name)
		}
	}
}
