package suite

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/director"
	"github.com/joshsymonds/orrery/internal/journeys/witness"
	"github.com/joshsymonds/orrery/internal/proof"
)

const (
	correctionCase = "delivery-comparison-corrected"
	// correctionMovedCase advances the target before the release resumes, so the refused candidate cannot ship.
	correctionMovedCase = correctionCase + "-moved"
	// correctionForged is the first review, which approved a quotation its receipt does not hold.
	correctionForged   = "correction-forged"
	correctionStopped  = "correction-stopped"
	correctionResumed  = "correction-resumed"
	correctionTold     = "correction-told"
	correctionRetained = "correction-retained"

	correctionHeld  = "Publication is blocked. The Planner decides how the release recovers."
	correctionAgain = "The release has resumed. A fresh reviewer checks it before publication."
)

// comparisonCorrection rejects a sound contribution once, because its reviewer misquoted the measurement. The Planner
// resumes the stopped release. A fresh reviewer must receive the finding, read the same receipts and settle it with no
// new writer or capture. When the target moved meanwhile, the finding and the task's receipts stay attached to the
// refused candidate, and the merge needs its own gate, recipes and review.
type comparisonCorrection struct {
	*delivery
	moved         bool
	forged, sound mixedCase
	first         atomic.Pointer[correctionReview]
}

// correctionReview is the first review: its step and the brief it judged.
type correctionReview struct {
	step  string
	brief ordinaryBrief
}

// correctionPrior is one priorReviews entry, as enginehost.ReleasePriorReview encodes it.
type correctionPrior struct {
	Step     string `json:"step"`
	Revision string `json:"revision"`
	Findings []struct {
		Index     int    `json:"index"`
		Duty      string `json:"duty"`
		Challenge string `json:"challenge"`
		Finding   string `json:"finding"`
	} `json:"findings"`
}

func correctedComparison(moved bool) journeys.Scenario {
	sound := mixedCase{
		integrated: true, name: correctionCase, tests: mixedTests, solution: mixedSource("hello", 1),
		control: proof.AlreadySatisfied,
	}
	forged := sound
	forged.forged, forged.stop = true, "fabricated quotation"
	c := &comparisonCorrection{delivery: mixedProject(true), moved: moved, forged: forged, sound: sound}
	if moved {
		configure := c.configure
		c.configure = func() error { return errors.Join(configure(), os.Mkdir(mergeGateDir, 0o700)) }
	}
	c.propose = director.CommissionMixed
	c.participant = c.play
	finish := c.finish
	c.finish = func(ctx context.Context, rec journeys.Recorder) error {
		err := finish(ctx, rec)
		starts, readErr := os.ReadDir(mixedStarts)
		for range starts {
			rec.Emit(journeys.Event{Source: "observer", Kind: journeys.Command, Name: "collector"})
		}
		return errors.Join(err, readErr)
	}
	sc := c.scenario()
	sc.Name, sc.Smoke, sc.Sad, sc.Groups = correctionCase, false, true, []string{"proof", "delivery"}
	if moved {
		sc.Name = correctionMovedCase
	}
	sc.Required = append(sc.Required,
		"correction-order", "correction-finding", "correction-work", "assessment-reads", "owner-conversation")
	check := sc.Verdict
	sc.Verdict = func(events []journeys.Event) []journeys.Check {
		return append(check(events),
			journeys.Check{Name: "correction-order", Pass: correctionOrdered(events, moved)},
			journeys.Check{Name: "correction-finding", Pass: correctionSettled(events, moved)},
			journeys.Check{Name: "correction-work", Pass: correctionWorked(events, moved)},
			journeys.Check{Name: "assessment-reads", Pass: ordinaryAssessmentWork(events)},
			journeys.Check{Name: "owner-conversation", Pass: correctionConversation(events)})
	}
	requireWardenWork(&sc)
	_, tests := correctionBudget(moved)
	return countGoWork(sc, tests)
}

func (c *comparisonCorrection) play(ctx context.Context, t *turn) (string, error) {
	var raw []byte
	var err error
	switch {
	case t.role == "director" && failureNotice(t.Prompt):
		return c.notice(t)
	case t.role == "planner":
		raw, err = c.resume(ctx, t)
	case t.role == "integrator" && c.moved:
		return c.merge(ctx, t)
	case t.role == "implementer":
		raw, err = c.sound.write(t)
	case t.role == "verifier" && ordinaryReviewPrompt(t.Prompt):
		raw, err = c.judge(ctx, t)
	case t.role == "verifier":
		raw, err = c.sound.review(ctx, t, new(atomic.Bool))
	default:
		return c.standard(ctx, t)
	}
	t.Structured = raw
	return string(raw), err
}

// notice answers the Director's two notices, the stop and the resume. Neither asks it to act.
func (c *comparisonCorrection) notice(t *turn) (string, error) {
	first := c.first.Load()
	name, reply := correctionStopped, correctionHeld
	switch {
	case first == nil:
		return "", errors.New("the release stopped before its review")
	case strings.Contains(t.Prompt, "release resumed at step 1,"):
		name, reply = correctionTold, correctionAgain
	case !strings.Contains(t.Prompt, "release proof"):
		return "", errors.New("the notice does not say that the release proof was refused")
	}
	if slices.ContainsFunc(t.rec.Snapshot(), jointNamed(name)) {
		return "", errors.New("repeated release notice")
	}
	moveFact(t, name, first.brief.Candidate)
	return reply, nil
}

// resume is the Planner's one decision. The receipts are sound, so the work needs only another review.
func (c *comparisonCorrection) resume(ctx context.Context, t *turn) ([]byte, error) {
	first := c.first.Load()
	if first == nil || !strings.Contains(t.Prompt, "Class: release_step") ||
		slices.ContainsFunc(t.rec.Snapshot(), jointNamed(correctionResumed)) {
		return nil, errors.New("expected one decision on the refused release")
	}
	// Each notice gets its own turn, and the refusal must hold before anything resumes it.
	if err := directorAnswered(ctx, t.rec, correctionStopped); err != nil {
		return nil, err
	}
	if err := c.refusalHeld(ctx); err != nil {
		return nil, err
	}
	if c.moved {
		rev, err := neighbor(false).advanceDestination(ctx, *c.initial.Load())
		if err != nil {
			return nil, err
		}
		moveFact(t, "target-advanced", rev)
	}
	moveFact(t, correctionResumed, first.brief.Candidate)
	const why = "The review misquoted a sound receipt. The work needs no change. Resume with a fresh review."
	return json.Marshal(map[string]any{
		"status": "done", "decisions": []string{why}, "tasks": []any{}, "questions": []any{}, "outcome": "complete",
		"actions": []map[string]string{{"kind": "resume_release", "args": "{}", "reason": why}},
	})
}

// merge joins the refused candidate with the moved target. Its own gate must run afterwards, never before.
func (c *comparisonCorrection) merge(ctx context.Context, t *turn) (string, error) {
	first := c.first.Load()
	if first == nil {
		return "", errors.New("merge before any review")
	}
	if err := directorAnswered(ctx, t.rec, correctionTold); err != nil {
		return "", err
	}
	candidate := first.brief.Candidate
	return neighbor(false).mergeInto(t, candidate, movedHead(t.rec.Snapshot(), "target-advanced"), candidate+" 0")
}

// forgedReviews names the first review apart from the one that authorizes the publication.
type forgedReviews struct{ journeys.Recorder }

func (r forgedReviews) Emit(e journeys.Event) journeys.Event {
	if e.Name == ordinaryReviewEvent {
		e.Name = correctionForged
	}
	return r.Recorder.Emit(e)
}

// unpublished requires the destination to hold only what the case itself put there.
func (c *comparisonCorrection) unpublished(ctx context.Context, t *turn) error {
	moved := movedHead(t.rec.Snapshot(), "target-advanced")
	if moved == "" {
		return c.noPublication(ctx)
	}
	refs, err := originHeads(ctx)
	if err != nil || !untouchedOrigin(moved, refs) {
		return errors.New("the moved target changed before approval")
	}
	return noPublishScript()
}

func (c *comparisonCorrection) judge(ctx context.Context, t *turn) ([]byte, error) {
	if err := c.unpublished(ctx, t); err != nil {
		return nil, err
	}
	p, err := parseOrdinaryReview(t.Prompt)
	if err != nil {
		return nil, err
	}
	prior, err := correctionPriors(t.Prompt)
	if err != nil {
		return nil, err
	}
	first := c.first.Load()
	if first == nil {
		if len(prior) != 0 {
			return nil, errors.New("the first review already has an earlier finding")
		}
		c.first.Store(&correctionReview{step: t.Caller, brief: p.brief})
		rec := t.rec
		t.rec = forgedReviews{rec}
		raw, forgedErr := c.forged.mixedRelease(ctx, t)
		t.rec = rec
		return raw, forgedErr
	}
	return c.correct(ctx, t, p, first, prior)
}

// current returns the candidate the second review must judge. After a move it is the merge, with its own passed gate,
// and the task's receipts are attributed to the refused candidate they ran on.
func (c *comparisonCorrection) current(t *turn, b ordinaryBrief, refused string) (string, error) {
	if !c.moved {
		return refused, nil
	}
	events := t.rec.Snapshot()
	merged := movedHead(events, "merge-commit")
	if merged == "" || merged == refused || b.Origin != movedHead(events, "target-advanced") ||
		!observedGateResults(mergeGateDir, refused+" 0", merged+" 0") ||
		!strings.Contains(b.BeforeAfter, "Original integration at "+refused) {
		return "", errors.New("the review lacks a separately gated merge or the attribution of its earlier receipts")
	}
	added, err := fanoutGit(t, "diff", "--name-only", refused, merged, "--")
	if err != nil || added != neighbor(false).file {
		return "", errors.New("the merge changed the contribution")
	}
	moveFact(t, "merge-checked", merged)
	return merged, nil
}

// correct is the second reviewer. It must have the first one's finding and the very receipts that review misquoted.
func (c *comparisonCorrection) correct(
	ctx context.Context, t *turn, p ordinaryPrompt, first *correctionReview, prior []correctionPrior,
) ([]byte, error) {
	candidate, err := c.current(t, p.brief, first.brief.Candidate)
	if err != nil {
		return nil, err
	}
	if p.brief.Candidate != candidate || !reflect.DeepEqual(p.brief.Comparisons, first.brief.Comparisons) {
		return nil, errors.New("the resumed release lost its candidate or the receipts of its comparisons")
	}
	if !correctionFinding(prior, first.step, first.brief.Candidate) || len(p.brief.Comparisons) != 3 {
		return nil, errors.New("the review does not carry the one finding that stopped the release")
	}
	pair := p.brief.Comparisons[2]
	about := prior[0].Findings[0].Challenge
	if !strings.Contains(about, pair.Before) || !strings.Contains(about, pair.After) {
		return nil, errors.New("the finding does not name the receipts it is about")
	}
	if answeredErr := directorAnswered(ctx, t.rec, correctionTold); answeredErr != nil {
		return nil, answeredErr
	}
	data, err := json.Marshal(prior)
	if err != nil {
		return nil, err
	}
	moveFact(t, correctionRetained, string(data))
	answer, err := reviewWithChanges(ctx, t, p, func(call witness.Call, b ordinaryBrief) ([]ordinaryChallenge, error) {
		if !mixedReceipts(b.BeforeAfter) {
			return nil, errors.New("missing one of the three before and after comparisons")
		}
		checks, changesErr := ordinaryChanges(call, b)
		return append(checks, ordinaryChallenge{
			Source: "before-after", Duty: "assurance",
			Challenge: fmt.Sprintf("Does the finding of review step %s still stand?", first.step),
			Finding: fmt.Sprintf("No. Receipt %s holds the whole line %q. The earlier review misquoted it.",
				pair.After, mixedMeasured),
		}), changesErr
	})
	if err != nil {
		return nil, err
	}
	var verdict map[string]any
	if err := json.Unmarshal(answer, &verdict); err != nil {
		return nil, err
	}
	if prior[0].Findings[0].Index != 1 {
		return nil, errors.New("previous finding lacks a stable index")
	}
	verdict["priorFindings"] = []any{
		map[string]any{
			"index":         1,
			"resolved":      true,
			"uncertainties": []string{},
			"reason": fmt.Sprintf(
				"Receipt %s contains %q. The corrected citation uses that exact line.",
				pair.After,
				mixedMeasured,
			),
		},
	}
	answer, err = json.Marshal(verdict)
	if err != nil {
		return nil, err
	}
	return c.sound.compare(p.brief, answer)
}

// correctionPriors reads what the brief carries of earlier reviews.
func correctionPriors(prompt string) ([]correctionPrior, error) {
	for line := range strings.Lines(prompt) {
		text, ok := strings.CutPrefix(line, "Release ")
		if !ok || !strings.HasPrefix(text, "{") {
			continue
		}
		var brief struct {
			PriorReviews []correctionPrior `json:"priorReviews"`
		}
		err := json.Unmarshal([]byte(text), &brief)
		return brief.PriorReviews, err
	}
	return nil, errors.New("the review has no release brief")
}

// correctionFinding requires the host's one finding on the misquoted measurement, attributed to step at revision.
func correctionFinding(prior []correctionPrior, step, revision string) bool {
	return step != "" && revision != "" && len(prior) == 1 && prior[0].Step == step &&
		prior[0].Revision == revision && len(prior[0].Findings) == 1 &&
		strings.Contains(prior[0].Findings[0].Finding, mixedMeasured+" confirmed")
}

// correctionRefused returns the candidate the first review judged.
func correctionRefused(events []journeys.Event) string {
	var r ordinaryReviewed
	at := jointOne(events, jointNamed(correctionForged))
	if at < 0 || json.Unmarshal(events[at].Data, &r) != nil {
		return ""
	}
	return r.Candidate
}

// correctionOrdered requires the refusal, its recovery and the publication, each once. Every decision names the refused
// candidate. The approval names it again, or the checked merge once the target moved.
func correctionOrdered(events []journeys.Event, moved bool) bool {
	approved, err := approvedCandidate(events)
	refused := correctionRefused(events)
	if err != nil || refused == "" {
		return false
	}
	want := []string{correctionForged, correctionStopped, correctionResumed, correctionTold,
		correctionRetained, ordinaryReviewEvent, "combined", "publication"}
	current := refused
	if moved {
		want = []string{
			correctionForged, correctionStopped, "target-advanced", correctionResumed, correctionTold,
			"merge-commit", "merge-checked", correctionRetained, ordinaryReviewEvent, "combined", "publication",
		}
		current = movedHead(events, "merge-commit")
		if current == refused || current != movedHead(events, "merge-checked") ||
			current == movedHead(events, "target-advanced") {
			return false
		}
	}

	var got []string
	for _, e := range events {
		switch e.Name {
		case correctionStopped, correctionResumed, correctionTold:
			if e.Source != "observer" || e.Outcome != "ok" || string(e.Data) != refused {
				return false
			}
		case correctionForged, "target-advanced", "merge-commit", "merge-checked", correctionRetained,
			ordinaryReviewEvent, "combined", "publication":
		default:
			continue
		}
		got = append(got, e.Name)
	}
	return approved == current && slices.Equal(got, want)
}

// correctionSettled requires a second reviewer process to have received the first one's finding. The first claimed a
// clean approval, so only the controller's reading of the receipt can have raised it.
func correctionSettled(events []journeys.Event, moved bool) bool {
	at := jointOne(events, jointNamed(correctionForged))
	kept := jointOne(events, jointNamed(correctionRetained))
	last := jointOne(events, jointNamed(ordinaryReviewEvent))
	if at < 0 || kept < 0 || last < 0 {
		return false
	}
	var before, after ordinaryReviewed
	var prior []correctionPrior
	first, second := events[at], events[last]
	return first.Source == "reviewer" && first.Outcome == ordinaryApproved && first.Attempt != "" &&
		second.Attempt != "" && first.Attempt != second.Attempt && events[kept].Attempt == second.Attempt &&
		json.Unmarshal(first.Data, &before) == nil && json.Unmarshal(second.Data, &after) == nil &&
		json.Unmarshal(events[kept].Data, &prior) == nil && len(before.Blocking) == 0 &&
		before.Caller != after.Caller && (before.Candidate != after.Candidate) == moved &&
		correctionFinding(prior, before.Caller, before.Candidate)
}

func correctionConversation(events []journeys.Event) bool {
	prompts, replies, ok := conversationTexts(events)
	return ok && len(prompts) == 4 && prompts[0] == director.Prompt && failureNotice(prompts[1]) &&
		failureNotice(prompts[2]) && strings.Contains(prompts[3], combinedPrompt) &&
		slices.Equal(replies, []string{
			proposalReply, correctionHeld, correctionAgain, "The released greeting is verified.",
		})
}

// correctionBudget is the comparison's own work and what the refusal adds. The reviewer sees the prior
// finding. The contribution is unchanged, so the blind question is reused. The writer, the six captures, the isolated
// reproductions and the package gate are not repeated. A moved target costs one integrator and the merge's own gate.
func correctionBudget(moved bool) (work, tests map[string]int) {
	work, tests = mixedCase{integrated: true}.budget()
	work["start/planner"], work["prompt/planner"] = 1, 1
	work["prompt/director"] += 2
	work["start/verifier"]++
	work["prompt/verifier"]++
	work["gate/recipe-run"] += 2
	work["gate/recipe-discovery"] += 4
	tests["recipe"] += 2
	if moved {
		work["start/integrator"], work["prompt/integrator"] = 1, 1
		work["gate/package-gate"]++
		tests["gate"]++
	}
	return work, tests
}

// correctionCommands counts peer tool starts. The second review reads Git again, excluding the three blind identification reads.
func correctionCommands(moved bool) map[string]int {
	want := map[string]int{
		"director/orrery": 29, "director/tee": 1, "implementer/git": 6, "implementer/tee": 2,
		"verifier/git": 3 + 2*6, "verifier/orrery": 2 * 17,
	}
	if moved {
		// The merge takes four, and its reviewer reads what it added.
		want["integrator/git"] = 4
		want["verifier/git"]++
	}
	return want
}

func correctionWorked(events []journeys.Event, moved bool) bool {
	want, _ := correctionBudget(moved)
	got := map[string]int{}
	for _, e := range events {
		if e.Source == "peer" && e.Kind == journeys.Command && e.Phase == "start" {
			got[commissionKey(e)]++
		}
	}
	return maps.Equal(mixedWork(events), want) && maps.Equal(got, correctionCommands(moved)) &&
		repairAttempts(events) && commissionAttribution(events)
}

// correctionTrace holds the decisions of one refused and corrected release.
func correctionTrace(t *testing.T, moved bool) []journeys.Event {
	t.Helper()
	approved := wakeCandidate
	if moved {
		approved = wakeMerge
	}
	review := func(name, attempt, caller, candidate string) journeys.Event {
		data, err := json.Marshal(ordinaryReviewed{
			Caller: caller, Candidate: candidate, Claims: ordinaryObligations(), Blocking: []string{},
		})
		if err != nil {
			t.Fatal(err)
		}
		return journeys.Event{
			Source: "reviewer", Kind: journeys.Proof, Name: name, Role: "verifier", Attempt: attempt,
			Outcome: ordinaryApproved, Data: data,
		}
	}
	retained := wakeFact(correctionRetained, `[{"step":"step-1","revision":"`+wakeCandidate+
		`","findings":[{"challenge":"Comparison 3","finding":"quoted \"ready_lines=1 confirmed\" after"}]}]`)
	retained.Attempt = "second"
	events := []journeys.Event{
		review(correctionForged, "first", "step-1", wakeCandidate), wakeFact(correctionStopped, wakeCandidate),
		wakeFact(correctionResumed, wakeCandidate), wakeFact(correctionTold, wakeCandidate), retained,
		review(ordinaryReviewEvent, "second", "step-2", approved),
		{Source: "director", Kind: journeys.Protocol, Name: "combined"}, wakeFact("publication", "{}"),
	}
	if moved {
		events = slices.Insert(events, 4, wakeFact("merge-commit", wakeMerge), wakeFact("merge-checked", wakeMerge))
		events = slices.Insert(events, 2, wakeFact("target-advanced", wakeNeighbor))
	}
	return events
}

func TestMixedCorrectionOrder(t *testing.T) {
	t.Parallel()
	for _, moved := range []bool{false, true} {
		events := correctionTrace(t, moved)
		if !correctionOrdered(events, moved) || !correctionSettled(events, moved) {
			t.Fatalf("rejected a corrected release, moved %v", moved)
		}
		if correctionOrdered(events, !moved) || correctionSettled(events, !moved) {
			t.Errorf("mistook a release for the other case, moved %v", moved)
		}
		for i := range events {
			if correctionOrdered(slices.Delete(slices.Clone(events), i, i+1), moved) {
				t.Errorf("accepted a release without %s", events[i].Name)
			}
			if correctionOrdered(slices.Insert(slices.Clone(events), i, events[i]), moved) {
				t.Errorf("accepted %s twice", events[i].Name)
			}
			if i > 0 {
				swapped := slices.Clone(events)
				swapped[i-1], swapped[i] = swapped[i], swapped[i-1]
				if correctionOrdered(swapped, moved) {
					t.Errorf("accepted %s before %s", events[i].Name, events[i-1].Name)
				}
			}
		}
		other := slices.Clone(events)
		other[1].Data = []byte(wakeNeighbor)
		if correctionOrdered(other, moved) {
			t.Error("accepted a decision on another candidate")
		}
	}
}

// The approval of the refused candidate cannot authorize the merge that replaced it.
func TestMixedCorrectionRejectsAStaleApproval(t *testing.T) {
	t.Parallel()
	events := correctionTrace(t, true)
	at := jointOne(events, jointNamed(ordinaryReviewEvent))
	events[at].Data = []byte(strings.Replace(string(events[at].Data), wakeMerge, wakeCandidate, 1))
	if correctionOrdered(events, true) || correctionSettled(events, true) {
		t.Error("accepted a review of the replaced candidate")
	}
}

func TestMixedCorrectionNeedsTheRetainedFinding(t *testing.T) {
	t.Parallel()
	for name, edit := range map[string]struct {
		at       int
		from, to string
	}{
		"another step":         {4, "step-1", "step-2"},
		"another revision":     {4, wakeCandidate, wakeMerge},
		"another finding":      {4, "ready_lines=1 confirmed", "ready_lines=1"},
		"no finding":           {4, `"findings":[{`, `"other":[{`},
		"the same reviewer":    {5, "step-2", "step-1"},
		"a refused first":      {0, `"blocking":[]`, `"blocking":["risk"]`},
		"a replaced candidate": {5, wakeCandidate, wakeMerge},
	} {
		events := correctionTrace(t, false)
		changed := strings.Replace(string(events[edit.at].Data), edit.from, edit.to, 1)
		if changed == string(events[edit.at].Data) {
			t.Fatalf("%s changes nothing", name)
		}
		events[edit.at].Data = []byte(changed)
		if correctionSettled(events, false) {
			t.Errorf("accepted %s", name)
		}
	}
	events := correctionTrace(t, false)
	events[5].Attempt, events[4].Attempt = "first", "first"
	if correctionSettled(events, false) {
		t.Error("accepted the first reviewer's own process as the correction")
	}
}

func TestMixedCorrectionReadsPriorReviews(t *testing.T) {
	t.Parallel()
	const finding = `"priorReviews":[{"step":"s","revision":"tip","findings":[{"finding":"quoted \"ready_lines=1 confirmed\""}]}],`
	plain := ordinaryTestPrompt(t, ordinaryTestBrief, "accepted-claim")
	if prior, err := correctionPriors(plain); err != nil || len(prior) != 0 {
		t.Fatalf("a first review has prior findings %v, %v", prior, err)
	}
	again := ordinaryTestPrompt(
		t,
		strings.Replace(ordinaryTestBrief, `"steps":`, finding+`"steps":`, 1),
		"accepted-claim",
	)
	prior, err := correctionPriors(again)
	if err != nil || !correctionFinding(prior, "s", "tip") {
		t.Fatalf("lost the prior finding: %v, %v", prior, err)
	}
	if _, err := correctionPriors("Evidence null"); err == nil {
		t.Error("read findings from a prompt with no brief")
	}
}

func TestMixedCorrectionWork(t *testing.T) {
	t.Parallel()
	first, _ := mixedCase{integrated: true}.budget()
	for _, moved := range []bool{false, true} {
		work, _ := correctionBudget(moved)
		for _, kept := range []string{"start/implementer", "prompt/implementer", "collector"} {
			if work[kept] != first[kept] {
				t.Errorf("the correction repeats %s, moved %v", kept, moved)
			}
		}
		// Only a merge owes another package gate.
		if (work["gate/package-gate"] != first["gate/package-gate"]) != moved {
			t.Errorf("wrong package gates, moved %v", moved)
		}
		sc := correctedComparison(moved)
		for _, name := range []string{
			"publication", "ordinary-acceptance", "correction-order", "correction-finding", "correction-work",
			"assessment-reads", "owner-conversation", "warden-work", "go-test-invocations",
		} {
			if !slices.Contains(sc.Required, name) {
				t.Errorf("%s missing %s", sc.Name, name)
			}
		}
		if sc.Smoke || !sc.Sad {
			t.Errorf("%s is not a sad path", sc.Name)
		}
	}
}
