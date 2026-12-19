package suite

import (
	"encoding/json"
	"slices"
	"testing"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/director"
)

const (
	wakeCandidate = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	wakeMerge     = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	wakeNeighbor  = "cccccccccccccccccccccccccccccccccccccccc"
	wakeHandoff   = `<orrery-event kind="tell" id="epic:` + director.ChangeID +
		`:tell:3">Epic stopped: TestNeighbor failed on the merged tree.</orrery-event>`
)

func wakeReview(attempt, commit, observation string) journeys.Event {
	raw, _ := json.Marshal(ordinaryReviewed{
		Candidate:    commit,
		Claims:       ordinaryObligations(),
		Observations: []string{observation + "1", observation + "2"},
	})
	return journeys.Event{
		Source: "reviewer", Kind: journeys.Proof, Role: "verifier", Attempt: attempt,
		Name: ordinaryReviewEvent, Outcome: ordinaryApproved, Data: raw,
	}
}

func wakeFact(name, commit string) journeys.Event {
	return journeys.Event{Source: "observer", Kind: journeys.Proof, Name: name, Outcome: "ok", Data: []byte(commit)}
}

// wakeTurn is one Director prompt as the instrumented peer records it, with
// the given events emitted during the turn.
func wakeTurn(during ...journeys.Event) []journeys.Event {
	start := journeys.Event{
		Source: "peer", Kind: journeys.Prompt, Name: "turn", Phase: "start", Role: "director", Attempt: "director",
	}
	end := start
	end.Phase, end.Outcome = "end", "ok"
	return slices.Concat([]journeys.Event{start}, during, []journeys.Event{end})
}

func wakeConversation(t *testing.T, kindText ...string) []journeys.Event {
	t.Helper()
	var events []journeys.Event
	for i := 0; i+1 < len(kindText); i += 2 {
		raw, err := proto.Marshal(&v1.ConversationItem{Kind: kindText[i], Text: kindText[i+1]})
		if err != nil {
			t.Fatal(err)
		}
		events = append(
			events,
			journeys.Event{Source: "owner", Kind: journeys.Protocol, Name: "conversation-item", Data: raw},
		)
	}
	return events
}

// The failed merge stops at the Director's one detailed handoff. A wake
// before the push is the proposal and does not count.
func failedWakeTrace(t *testing.T, extraWake, extraNotice bool) []journeys.Event {
	t.Helper()
	events := slices.Concat(
		wakeTurn(),
		[]journeys.Event{
			wakeReview("first", wakeCandidate, "old"),
			wakeFact("target-advanced", wakeNeighbor),
			wakeFact("merge-commit", wakeMerge),
		},
		wakeTurn(wakeFact("merge-failed", wakeMerge)),
	)
	if extraWake {
		events = append(events, wakeTurn()...)
	}
	conversation := []string{
		"prompt", director.Prompt,
		"reply", "Review the proposed agreement and plan.",
		"prompt", wakeHandoff,
		"reply", "The merged behavior violates TestNeighbor. Resolve the conflict before publication.",
	}
	if extraNotice {
		conversation = append(conversation, "prompt", wakeHandoff)
	}
	events = append(events, wakeConversation(t, conversation...)...)
	return append(
		events,
		journeys.Event{Source: "observer", Kind: journeys.Proof, Name: "merge-blocked", Outcome: "ok"},
	)
}

// The clean merge wakes the Director once after the push, to judge the
// combined result over the fresh review.
func cleanWakeTrace(t *testing.T, extraWake bool) []journeys.Event {
	t.Helper()
	events := slices.Concat(
		wakeTurn(),
		[]journeys.Event{
			wakeReview("first", wakeCandidate, "old"),
			wakeFact("target-advanced", wakeNeighbor),
			wakeFact("merge-commit", wakeMerge),
			wakeFact("merge-checked", wakeMerge),
			wakeReview("second", wakeMerge, "new"),
		},
		wakeTurn(journeys.Event{Source: "director", Kind: journeys.Protocol, Name: "combined"}),
	)
	if extraWake {
		events = append(events, wakeTurn()...)
	}
	for _, outcome := range []string{"question", "question", "settled"} {
		events = append(events, journeys.Event{
			Source: "observer", Role: "director", Kind: journeys.Protocol, Name: "assessment-page",
			Outcome: outcome, Bytes: 10,
		})
	}
	events = append(events, wakeConversation(
		t,
		"prompt",
		director.Prompt,
		"reply",
		"Review the proposed agreement and plan.",
		"prompt",
		`<orrery-event kind="design" id="test">Contract `+director.ContractID+" v1, Plan 1: verify the combined delivered result.</orrery-event>",
		"reply",
		"The released greeting is verified.",
	)...)
	return append(events, journeys.Event{Source: "observer", Kind: journeys.Proof, Name: "publication", Outcome: "ok"})
}

func TestMovementWakesTheDirectorOnce(t *testing.T) {
	t.Parallel()
	if !movementOutcome(failedWakeTrace(t, false, false), true) {
		t.Fatal("rejected the single failure handoff")
	}
	if !movementOutcome(cleanWakeTrace(t, false), false) {
		t.Fatal("rejected the single combined judgment")
	}
	if movementOutcome(failedWakeTrace(t, true, false), true) {
		t.Error("accepted a repeated Director wake after the failure handoff")
	}
	if movementOutcome(failedWakeTrace(t, false, true), true) {
		t.Error("accepted a repeated failure notice in the Director's conversation")
	}
	if movementOutcome(cleanWakeTrace(t, true), false) {
		t.Error("accepted a repeated Director wake after the combined judgment")
	}
}
