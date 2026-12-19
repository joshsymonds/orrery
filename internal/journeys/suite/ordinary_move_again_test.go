package suite

import (
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/journeys"
)

func TestSecondPushDuringMergeReview(t *testing.T) {
	t.Parallel()
	const attempt = "second"
	start := journeys.Event{Source: "peer", Kind: journeys.Prompt, Name: "turn", Role: "verifier", Attempt: attempt,
		ID: "review", Phase: "start"}
	end := start
	end.ID, end.Cause, end.Phase, end.Outcome = "reply", start.ID, "end", "ok"
	push := wakeFact("target-advanced-again", strings.Repeat("d", 40))
	push.Role, push.Attempt = start.Role, attempt
	trace := []journeys.Event{
		wakeReview("first", wakeCandidate, "old"),
		wakeFact("target-advanced", wakeNeighbor),
		wakeFact("merge-commit", wakeMerge),
		start,
		wakeFact("merge-checked", wakeMerge),
		wakeReview(attempt, wakeMerge, "new"),
		push, end,
	}
	if !secondPushDuringReview(trace) {
		t.Fatal("rejected the second push before the merge review returned")
	}
	for name, edit := range map[string]func([]journeys.Event){
		"same target":                 func(e []journeys.Event) { e[6].Data = []byte(wakeNeighbor) },
		"merge instead of competitor": func(e []journeys.Event) { e[6].Data = []byte(wakeMerge) },
		"wrong gate":                  func(e []journeys.Event) { e[4].Data = []byte(wakeCandidate) },
		"stale observations":          func(e []journeys.Event) { e[5] = wakeReview(attempt, wakeMerge, "old") },
		"wrong reviewer":              func(e []journeys.Event) { e[6].Attempt = "first" },
		"before judgment":             func(e []journeys.Event) { e[5], e[6] = e[6], e[5] },
		"after answer":                func(e []journeys.Event) { e[6], e[7] = e[7], e[6] },
		"lost answer":                 func(e []journeys.Event) { e[7].Outcome = "failed" },
	} {
		events := slices.Clone(trace)
		edit(events)
		if secondPushDuringReview(events) {
			t.Errorf("accepted %s", name)
		}
	}
}

// The second push must land after the fresh reviewer has judged the checked
// merge but before that same turn returns its approval to the controller.
func secondPushDuringReview(events []journeys.Event) bool {
	first := movedHead(events, "target-advanced")
	second := movedHead(events, "target-advanced-again")
	merge := movedHead(events, "merge-commit")
	if first == "" || second == "" || second == first || second == merge || merge == "" ||
		merge != movedHead(events, "merge-checked") {
		return false
	}
	var order []string
	var start, attempt string
	for i, e := range events {
		if e.Source == "peer" && e.Kind == journeys.Prompt && e.Name == "turn" && e.Role == "verifier" {
			if e.Phase == "start" {
				start, attempt = e.ID, e.Attempt
			} else if e.Phase == "end" && len(order) == 6 {
				return start != "" && e.Cause == start && e.Attempt == attempt && e.Outcome == "ok" &&
					independentMerge(events[:i]) && slices.Equal(order, []string{
					ordinaryReviewEvent, "target-advanced", "merge-commit", "merge-checked",
					ordinaryReviewEvent, "target-advanced-again",
				})
			}
		}
		switch e.Name {
		case ordinaryReviewEvent, "target-advanced", "merge-commit", "merge-checked", "target-advanced-again":
			if (e.Name == "target-advanced-again" || e.Name == ordinaryReviewEvent && len(order) > 0) &&
				(e.Attempt != attempt || e.Role != "verifier") {
				return false
			}
			order = append(order, e.Name)
		}
	}
	return false
}
