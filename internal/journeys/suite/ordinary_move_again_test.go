package suite

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/released"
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
	before, _ := splitPush(events, "target-advanced-again")
	merge := movedHead(before, "merge-commit")
	if first == "" || second == "" || second == first || second == merge || merge == "" ||
		merge != movedHead(before, "merge-checked") {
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

const moveAgainCase = "ordinary-move-again"

func ordinaryMoveAgain() journeys.Scenario {
	d := ordinaryFlow()
	d.configure = func() error { return os.Mkdir(mergeGateDir, 0700) }
	next := neighbor(false)
	next.content += "another independent contribution\n"
	move := d.movingParticipant(neighbor(false), false)
	d.participant = func(ctx context.Context, t *turn) (string, error) {
		events := t.rec.Snapshot()
		if movedHead(events, "target-advanced-again") != "" {
			return d.recoverSecondPush(ctx, t, events, next)
		}
		answer, err := move(ctx, t)
		first := movedHead(events, "target-advanced")
		if err != nil || t.role != "verifier" || first == "" {
			return answer, err
		}
		if !independentMerge(t.rec.Snapshot()) {
			return "", errors.New("expected fresh approval of the checked merge")
		}
		head, err := next.pushFrom(ctx, first, filepath.Join(findingHome, "second"))
		if err != nil {
			return "", err
		}
		moveFact(t, "target-advanced-again", head)
		return answer, nil
	}
	sc := d.scenario()
	sc.Name, sc.Sad, sc.Smoke = moveAgainCase, true, false
	sc.Required = append(slices.Concat(sc.Required, gateRequired(), policyRequired()), "second-push", "fresh-release")
	check := sc.Verdict
	sc.Verdict = func(events []journeys.Event) []journeys.Check {
		roles := append(moveParticipants(false), moveIntegrator, "verifier")
		return append(
			slices.Concat(check(events), gateChecksFor(events, string(grants.KindNodeCheck), gateNodeMemory, 3),
				movePolicyFor(events, roles)),
			journeys.Check{Name: "second-push", Pass: secondPushDuringReview(events)},
			journeys.Check{Name: "fresh-release", Pass: recoveredSecondPush(events)},
		)
	}
	return countGoWork(sc, map[string]int{"direct": 3, "recipe": 8, "gate": 3, "checkout": 1})
}

func splitPush(events []journeys.Event, name string) (before, after []journeys.Event) {
	for i, e := range events {
		if e.Source == "observer" && e.Name == name {
			return events[:i], events[i+1:]
		}
	}
	return nil, nil
}

func (d *delivery) recoverSecondPush(
	ctx context.Context,
	t *turn,
	events []journeys.Event,
	next neighborChange,
) (string, error) {
	original, _ := splitPush(events, "target-advanced")
	base, err := approvedCandidate(original)
	if err != nil {
		return "", err
	}
	first, recovery := splitPush(events, "target-advanced-again")
	stale := movedHead(first, "merge-checked")
	latest := movedHead(events, "target-advanced-again")
	switch t.role {
	case "integrator":
		refs, err := originHeads(ctx)
		if err != nil || !untouchedOrigin(latest, refs) || noPublishScript() != nil {
			return "", errors.New("stale publication after second push")
		}
		moveFact(t, "stale-merge-unpublished", latest)
		return next.mergeInto(t, base, latest, base+" 0", stale+" 0")
	case "verifier":
		head := movedHead(recovery, "merge-commit")
		if head == "" || head == stale || !observedGateResults(mergeGateDir, base+" 0", stale+" 0", head+" 0") {
			return "", errors.New("missing gate on the replacement merge")
		}
		moveFact(t, "merge-checked", head)
		return d.reviewNeighbor(ctx, t, base, latest, head, next)
	case "director":
		head := movedHead(recovery, "merge-checked")
		if !strings.Contains(t.Prompt, combinedPrompt) || !freshApproval(events, recovery, head) {
			return "", errors.New("missing fresh approval after second push")
		}
		if err := d.checkMetrics(t); err != nil {
			return "", err
		}
		if err := released.Published(ctx, findingHome, head); err != nil {
			return "", err
		}
		moveFact(t, "replacement-published", head)
		return d.ordinaryFulfill(ctx, t)
	}
	return "", errors.New("unexpected participant after second push")
}

func freshApproval(events, recovery []journeys.Event, head string) bool {
	approved, err := approvedCandidate(recovery)
	if err != nil || approved != head {
		return false
	}
	observed := map[string]bool{}
	attempts := map[string]bool{}
	for _, e := range events {
		if e.Name != ordinaryReviewEvent {
			continue
		}
		var review ordinaryReviewed
		if attempts[e.Attempt] || e.Attempt == "" || json.Unmarshal(e.Data, &review) != nil ||
			len(review.Observations) != 2 {
			return false
		}
		attempts[e.Attempt] = true
		for _, id := range review.Observations {
			if id == "" || observed[id] {
				return false
			}
			observed[id] = true
		}
	}
	return len(attempts) == 3
}

func recoveredSecondPush(events []journeys.Event) bool {
	first, recovery := splitPush(events, "target-advanced-again")
	head := movedHead(recovery, "merge-commit")
	if head == "" || head == movedHead(first, "merge-commit") || head != movedHead(recovery, "merge-checked") ||
		head != movedHead(events, "replacement-published") || !freshApproval(events, recovery, head) ||
		movedHead(events, "stale-merge-unpublished") != movedHead(events, "target-advanced-again") {
		return false
	}
	var order []string
	for _, e := range recovery {
		switch e.Name {
		case "stale-merge-unpublished",
			"merge-commit",
			"merge-checked",
			ordinaryReviewEvent,
			"replacement-published",
			"combined",
			"publication":
			order = append(order, e.Name)
		}
	}
	return slices.Equal(order, []string{
		"stale-merge-unpublished",
		"merge-commit",
		"merge-checked",
		ordinaryReviewEvent,
		"replacement-published",
		"combined",
		"publication",
	}) && ordinaryAssessmentWork(events) && ordinaryConversation(events)
}
