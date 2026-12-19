package suite

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hostexec"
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
		"review before its turn":      func(e []journeys.Event) { e[3], e[4], e[5] = e[4], e[5], e[3] },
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
	before, after := splitPush(events, "target-advanced-again")
	merge := movedHead(before, "merge-commit")
	if first == "" || second == "" || second == first || second == merge || merge == "" ||
		merge != movedHead(before, "merge-checked") {
		return false
	}
	want := []string{ordinaryReviewEvent, "target-advanced", "merge-commit", "merge-checked", ordinaryReviewEvent}
	var order []string
	var turn journeys.Event
	var reviewer string
	for _, e := range before {
		if e.Source == "peer" && e.Kind == journeys.Prompt && e.Name == "turn" && e.Role == "verifier" {
			turn = e
			reviewer = ""
		}
		if e.Name == ordinaryReviewEvent {
			reviewer = e.Attempt
		}
		if slices.Contains(want, e.Name) {
			order = append(order, e.Name)
		}
	}
	push := events[len(before)]
	if !slices.Equal(order, want) || !independentMerge(before) || turn.ID == "" || turn.Phase != "start" ||
		push.Kind != journeys.Proof || push.Role != "verifier" || push.Attempt != reviewer || turn.Attempt != reviewer {
		return false
	}
	for _, e := range after {
		if e.Source == "peer" && e.Kind == journeys.Prompt && e.Name == "turn" {
			return e.Role == "verifier" && e.Attempt == turn.Attempt && e.Phase == "end" && e.Cause == turn.ID &&
				e.Outcome == "ok"
		}
	}
	return false
}

const moveAgainCase = "ordinary-move-again"

// The second push extends the first neighbor's file. The published merge
// must keep the original greeting and both lines of neighboring work.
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
	// Watch both private refs from before the first review. A final read
	// alone could miss an intervening stale update.
	setup := sc.Setup
	sc.Setup = func(ctx context.Context, rec journeys.Recorder) error {
		if err := setup(ctx, rec); err != nil {
			return err
		}
		_, err := originGit(ctx, "config", "core.logAllRefUpdates", "true")
		return err
	}
	actor := sc.Actor
	sc.Actor = func(ctx context.Context, rec journeys.Recorder) error {
		if err := actor(ctx, rec); err != nil {
			return err
		}
		for _, branch := range []string{"main", "published"} {
			log, err := originGit(ctx, "reflog", "show", "--format=%H", "refs/heads/"+branch)
			if err != nil {
				return err
			}
			rec.Emit(
				journeys.Event{
					Source:  "observer",
					Kind:    journeys.Proof,
					Name:    branch + "-history",
					Outcome: "ok",
					Data:    log,
				},
			)
		}
		return nil
	}
	sc.Name, sc.Sad, sc.Smoke = moveAgainCase, true, false
	sc.Required = append(
		slices.Concat(sc.Required, gateRequired(), policyRequired()),
		"second-push",
		"fresh-release",
		"move-work",
		"move-proof",
	)
	check := sc.Verdict
	sc.Verdict = func(events []journeys.Event) []journeys.Check {
		roles := append(moveParticipants(false), moveIntegrator, "verifier")
		return append(
			slices.Concat(check(events), gateChecksFor(events, string(grants.KindNodeCheck), gateNodeMemory, 3),
				movePolicyFor(events, roles)),
			journeys.Check{Name: "second-push", Pass: secondPushDuringReview(events)},
			journeys.Check{Name: "move-work", Pass: withinDeliveryBudget(events, moveCommands(events, false, 2))},
			journeys.Check{Name: "move-proof", Pass: movementProof(events, false, 2)},
			journeys.Check{Name: "fresh-release", Pass: recoveredSecondPush(events)},
		)
	}
	// The three candidates each get a gate and two release measurements.
	// The test-first captures survive both pushes. Fulfillment adds one
	// more pair of measurements, and the observer tests the fresh checkout.
	return countGoWork(sc, map[string]int{"direct": 3, "recipe": 8, "gate": 3, "checkout": 1})
}

func originGit(ctx context.Context, args ...string) ([]byte, error) {
	return findingGitHost().Git(ctx, hostexec.GitCall{Dir: filepath.Join(findingHome, "origin.git"), Args: args})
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
		if !strings.Contains(t.Prompt, combinedPrompt) || !independentApprovals(events, stale, head) {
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

func recoveredSecondPush(events []journeys.Event) bool {
	first, recovery := splitPush(events, "target-advanced-again")
	head := movedHead(recovery, "merge-commit")
	latest := movedHead(events, "target-advanced-again")
	if latest == "" || movedHead(events, "stale-merge-unpublished") != latest {
		return false
	}
	stale := movedHead(first, "merge-checked")
	if head == "" || head == stale || head == latest || head != movedHead(recovery, "merge-checked") ||
		head != movedHead(events, "replacement-published") || !independentApprovals(events, stale, head) {
		return false
	}
	want := []string{
		"stale-merge-unpublished", "merge-commit", "merge-checked", ordinaryReviewEvent, "replacement-published",
		"combined", "publication", "main-history", "published-history",
	}
	var order []string
	for _, e := range recovery {
		if slices.Contains(want, e.Name) {
			order = append(order, e.Name)
		}
		switch e.Name {
		case "main-history", "published-history":
			revs := []string{head}
			if e.Name == "main-history" {
				revs = append(revs, latest, movedHead(first, "target-advanced"))
			}
			if e.Source != "observer" || e.Kind != journeys.Proof || e.Outcome != "ok" ||
				!slices.Equal(strings.Fields(string(e.Data)), revs) {
				return false
			}
		}
	}
	return slices.Equal(order, want) && ordinaryAssessmentWork(events) && ordinaryConversation(events)
}

func TestSecondPushRejectsStaleRelease(t *testing.T) {
	t.Parallel()
	latest, head := strings.Repeat("d", 40), strings.Repeat("e", 40)
	events := cleanWakeTrace(t, false)
	combined := slices.IndexFunc(events, func(e journeys.Event) bool { return e.Name == "combined" })
	before, finish := events[:combined], events[combined:]
	// Reflogs are newest first. The first push, second push and reviewed
	// replacement are the only new values main should have seen.
	main := head + "\n" + latest + "\n" + wakeNeighbor + "\n"
	recovery := []journeys.Event{
		wakeFact("target-advanced-again", latest),
		wakeFact("stale-merge-unpublished", latest),
		wakeFact("merge-commit", head),
		wakeFact("merge-checked", head),
		wakeReview("third", head, "replacement"),
		wakeFact("replacement-published", head),
		wakeFact("main-history", main),
		wakeFact("published-history", head+"\n"),
	}
	trace := func(r []journeys.Event) []journeys.Event {
		return slices.Concat(before, r[:6], finish, r[6:])
	}
	if !recoveredSecondPush(trace(recovery)) {
		t.Fatal("rejected the fresh merge")
	}
	for name, edit := range map[string]func([]journeys.Event){
		"lost second push":        func(e []journeys.Event) { e[1].Data = []byte(wakeNeighbor) },
		"old gate":                func(e []journeys.Event) { e[3].Data = []byte(wakeMerge) },
		"old reviewer":            func(e []journeys.Event) { e[4].Attempt = "second" },
		"old observations":        func(e []journeys.Event) { e[4] = wakeReview("third", head, "old") },
		"old judgment":            func(e []journeys.Event) { e[4] = wakeReview("third", wakeMerge, "replacement") },
		"old publication":         func(e []journeys.Event) { e[5].Data = []byte(wakeMerge) },
		"published before review": func(e []journeys.Event) { e[4], e[5] = e[5], e[4] },
		"temporary stale main": func(e []journeys.Event) {
			e[6].Data = []byte(head + "\n" + wakeMerge + "\n" + latest + "\n" + wakeNeighbor + "\n")
		},
		"temporary stale published": func(e []journeys.Event) { e[7].Data = []byte(head + "\n" + wakeMerge + "\n") },
	} {
		changed := slices.Clone(recovery)
		edit(changed)
		if recoveredSecondPush(trace(changed)) {
			t.Errorf("accepted %s", name)
		}
	}
}
