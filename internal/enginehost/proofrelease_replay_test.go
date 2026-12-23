package enginehost

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

// returnedSteps stores each review it starts as finished, as the engine does before any caller reads the answer. Its
// frame is what the host adds to a prompt as a step starts.
type returnedSteps struct {
	stageProbe
	rows          map[string]store.StepRow
	started       []string
	answer        string
	before, after string
	frameErr      error
	race          bool
}

func (s *returnedSteps) PromptFrame(context.Context, StepStart) (string, string, error) {
	return s.before, s.after, s.frameErr
}

func (s *returnedSteps) Start(_ context.Context, start StepStart) (string, error) {
	if _, ok := s.rows[start.ID]; ok || s.race {
		s.race = false
		return "", ErrStepExists
	}
	s.started = append(s.started, start.ID)
	s.rows[start.ID] = store.StepRow{
		ID: start.ID, ReadOnly: start.ReadOnly, Unjudged: start.Unjudged, Role: start.Role, Agent: start.Agent,
		Agents: start.Agents, Epic: start.Epic, Task: start.Task, Workspace: start.Workspace, Revision: start.Revision,
		Schema: start.Schema, Prompt: s.before + start.Prompt + s.after, End: stepLoopEndDone, Result: s.answer,
	}
	return start.ID, nil
}

func (s *returnedSteps) Step(_ context.Context, id string) (store.StepRow, error) {
	row, ok := s.rows[id]
	if !ok {
		return row, store.ErrNoStep
	}
	return row, nil
}

func (s *returnedSteps) Subscribe(ctx context.Context, ids []string) (*StepSubscription, error) {
	row, err := s.Step(ctx, ids[0])
	if err != nil {
		return nil, err
	}
	sub := NewStepSubscription(ids)
	sub.Offer(row)
	return sub, nil
}

func engineerHandoff(t *testing.T) string {
	t.Helper()
	return editRelease(t, func(a map[string]any) {
		a["returnToEngineer"] = true
		ch := challengeAnswer(a, 2)
		ch["blocking"], ch["claims"], ch["finding"] = true, []int{2}, "Wrong greeting."
		claimAnswer(a, 1)["reviewUncertainties"] = []string{"Wrong greeting."}
	})
}

// returnedFixture is a commissioned release review whose steps outlive the controller that asked for them.
type returnedFixture struct {
	*releaseFixture
	steps *returnedSteps
}

func newReturnedFixture(t *testing.T) *returnedFixture {
	t.Helper()
	f := &returnedFixture{
		releaseFixture: newReleaseFixture(""),
		steps:          &returnedSteps{rows: map[string]store.StepRow{}, answer: engineerHandoff(t)},
	}
	f.model.Steps, f.model.Reader = f.steps, f.steps
	f.model.Reviewer = "verifier-definition"
	f.model.Start.Agent, f.model.Start.Role = "verifier", "release-reviewer"
	f.model.Start.Workspace, f.model.Start.Revision, f.model.Start.Task = "repo", "tip", "release"
	f.brief.Commissioned = true
	f.stage(t, proof.ActivationSpec{Change: "yes", Candidate: "tip", Attempt: 1, InputDigest: "selection"})
	return f
}

func (f *returnedFixture) stage(t *testing.T, spec proof.ActivationSpec) {
	t.Helper()
	spec.Actor, spec.Authority, spec.Node = "session", "pin", "release"
	activation, err := proof.FreezeActivation(spec)
	if err != nil {
		t.Fatal(err)
	}
	for i := range f.claims {
		f.claims[i].Judgment.Stage = proof.StageKey{Activation: activation, Stage: releaseStage}
	}
}

// restart gives the next review what a new controller reads from the store: every finished review with its findings.
func (f *returnedFixture) restart(t *testing.T) {
	t.Helper()
	f.brief.PriorReviews = nil
	for i, id := range f.steps.started {
		prior, open := PriorReleaseReview(f.steps.rows[id])
		if !open {
			continue
		}
		prior.Pending = i == len(f.steps.started)-1
		f.brief.PriorReviews = append(f.brief.PriorReviews, prior)
	}
}

func (f *returnedFixture) correction(t *testing.T) *CandidateCorrectionError {
	t.Helper()
	verdicts, err := f.review(t)
	if err != nil {
		t.Fatal(err)
	}
	if len(verdicts) != 2 || verdicts[0].Correction != nil || verdicts[1].Correction == nil {
		t.Fatalf("want a correction on claim 2 alone: %+v", verdicts)
	}
	return verdicts[1].Correction
}

// The controller stops after the reviewer returned the candidate and before the Engineer's work was recorded. The next
// controller asks the same question and acts on that decision, still attributed to the reviewer who made it.
func TestReleaseReturnSurvivesARestart(t *testing.T) {
	t.Parallel()
	f := newReturnedFixture(t)
	first := f.correction(t)
	for range 2 {
		f.restart(t)
		if again := f.correction(t); !reflect.DeepEqual(again, first) {
			t.Fatalf("restart changed the decision: %+v, want %+v", again, first)
		}
	}
	if len(f.steps.started) != 1 {
		t.Fatalf("the same question started %d reviews", len(f.steps.started))
	}
}

// A review that itself weighed findings from an earlier candidate is found by the findings it was given. A review that
// weighed others answers another question.
func TestReleaseReturnKeepsEarlierFindings(t *testing.T) {
	t.Parallel()
	f := newReturnedFixture(t)
	var answer map[string]any
	if err := json.Unmarshal([]byte(f.steps.answer), &answer); err != nil {
		t.Fatal(err)
	}
	answer["priorFindings"] = []any{map[string]any{
		"index": 1, "reason": "greeting.go now returns hello", "uncertainties": []string{}, "resolved": true,
	}}
	data, err := json.Marshal(answer)
	if err != nil {
		t.Fatal(err)
	}
	f.steps.answer = string(data)
	older := ReleasePriorReview{
		Step: "older-step", Revision: "older", Findings: []ReleaseFinding{{Finding: "No greeting."}},
	}
	f.brief.PriorReviews = []ReleasePriorReview{older}
	first := f.correction(t)
	f.restart(t)
	own := f.brief.PriorReviews[0]
	f.brief.PriorReviews = []ReleasePriorReview{older, own}
	if again := f.correction(t); !reflect.DeepEqual(again, first) || len(f.steps.started) != 1 {
		t.Fatalf("%d reviews, decision %+v, want %+v", len(f.steps.started), again, first)
	}
	altered := older
	altered.Findings = []ReleaseFinding{{Finding: "Another finding."}}
	f.brief.PriorReviews = []ReleasePriorReview{altered, own}
	if _, err = f.review(t); err == nil || len(f.steps.started) != 2 {
		t.Fatalf("reused a review that weighed other findings: %d reviews, %v", len(f.steps.started), err)
	}
	prompt := f.steps.rows[f.steps.started[1]].Prompt
	for _, finding := range []string{"Another finding.", "Wrong greeting."} {
		if !strings.Contains(prompt, finding) {
			t.Errorf("the fresh reviewer lost finding %q", finding)
		}
	}
}

// editStored changes the row the finished review left.
func (f *returnedFixture) editStored(edit func(*store.StepRow)) {
	row := f.steps.rows[f.steps.started[0]]
	edit(&row)
	f.steps.rows[f.steps.started[0]] = row
}

// asksAfresh checks that change, made between the review and the restart, starts a new independent review that is given
// the earlier findings.
func asksAfresh(t *testing.T, change func(*testing.T, *returnedFixture)) {
	t.Helper()
	f := newReturnedFixture(t)
	f.correction(t)
	f.restart(t)
	change(t, f)
	// The stored answer omits the disposition a second reviewer owes, so only the start matters here.
	_, err := f.review(t)
	if len(f.steps.started) != 2 {
		t.Fatalf("%d reviews, want a fresh one: %v", len(f.steps.started), err)
	}
	if !strings.Contains(f.steps.rows[f.steps.started[1]].Prompt, "Wrong greeting.") {
		t.Fatal("the fresh reviewer lost the earlier review's findings")
	}
}

func TestReleaseReturnReusesOnlyTheExactQuestion(t *testing.T) {
	t.Parallel()
	brief := func(edit func(*ReleaseBrief)) func(*testing.T, *returnedFixture) {
		return func(_ *testing.T, f *returnedFixture) { edit(&f.brief) }
	}
	stage := func(edit func(*proof.ActivationSpec)) func(*testing.T, *returnedFixture) {
		spec := proof.ActivationSpec{Change: "yes", Candidate: "tip", Attempt: 1, InputDigest: "selection"}
		edit(&spec)
		return func(t *testing.T, f *returnedFixture) {
			t.Helper()
			f.stage(t, spec)
		}
	}
	for name, change := range map[string]func(*testing.T, *returnedFixture){
		"agreement":    brief(func(b *ReleaseBrief) { b.Effective = "C1 v2 plan 1" }),
		"requirement":  brief(func(b *ReleaseBrief) { b.Requirements[0].Claim = "It prints goodbye." }),
		"authority":    brief(func(b *ReleaseBrief) { b.Authority = "another pin" }),
		"origin":       brief(func(b *ReleaseBrief) { b.Origin = "moved" }),
		"release step": brief(func(b *ReleaseBrief) { b.Steps[0].Target = "elsewhere" }),
		"duty":         brief(func(b *ReleaseBrief) { b.Duties[0].Prompt = "Look twice." }),
		"evidence":     brief(func(b *ReleaseBrief) { b.BeforeAfter += " again" }),
		"gate output":  brief(func(b *ReleaseBrief) { b.GateOutput = "gate ran" }),
		"specialist": brief(func(b *ReleaseBrief) {
			b.EpicReviews = []ReleaseEpicReview{{Name: "budget", Step: "s", Revision: "tip", Verdict: "holds"}}
		}),
		"release attempt":   stage(func(s *proof.ActivationSpec) { s.Attempt = 2 }),
		"release selection": stage(func(s *proof.ActivationSpec) { s.InputDigest = "moved" }),
		"policy":            stage(func(s *proof.ActivationSpec) { s.PolicyDigest = "stricter" }),
		"no stage": func(_ *testing.T, f *returnedFixture) {
			for i := range f.claims {
				f.claims[i].Judgment.Stage = proof.StageKey{}
			}
		},
		"receiver": func(_ *testing.T, f *returnedFixture) {
			f.claims[1] = releaseClaimFor("another-test", "another-test")
			f.claims[1].Judgment.Stage = f.claims[0].Judgment.Stage
		},
		"citation": func(_ *testing.T, f *returnedFixture) {
			j := &f.claims[0].Judgment
			j.Citations = append(j.Citations, &proof.Record{Id: "newer"})
		},
		"request": func(_ *testing.T, f *returnedFixture) {
			f.claims[0].Judgment.Request.Reason = "Ask differently."
		},
		"reviewer":           func(_ *testing.T, f *returnedFixture) { f.model.Reviewer = "another-definition" },
		"unknown reviewer":   func(_ *testing.T, f *returnedFixture) { f.model.Reviewer = "" },
		"agent":              func(_ *testing.T, f *returnedFixture) { f.model.Start.Agent = "another" },
		"blueprints":         func(_ *testing.T, f *returnedFixture) { f.steps.before = "card@5\n\n" },
		"owner guidance":     func(_ *testing.T, f *returnedFixture) { f.steps.after = "\n\nPrefer brevity." },
		"unreadable context": func(_ *testing.T, f *returnedFixture) { f.steps.frameErr = errors.New("host away") },
		"no longer newest":   brief(func(b *ReleaseBrief) { b.PriorReviews[0].Pending = false }),
		"other candidate":    brief(func(b *ReleaseBrief) { b.PriorReviews[0].Revision = "older" }),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			asksAfresh(t, change)
		})
	}
}

// A row that is not that reviewer's finished request for the Engineer is no decision to act on.
func TestReleaseReturnChecksTheStoredReview(t *testing.T) {
	t.Parallel()
	replace := func(old, changed string) func(*store.StepRow) {
		return func(r *store.StepRow) { r.Result = strings.Replace(r.Result, old, changed, 1) }
	}
	for name, edit := range map[string]func(*store.StepRow){
		"interrupted":    func(r *store.StepRow) { r.End = stepRestartedEnd },
		"running":        func(r *store.StepRow) { r.End = "" },
		"other checkout": func(r *store.StepRow) { r.Revision = "tipped" },
		"other role":     func(r *store.StepRow) { r.Role = "release-judge" },
		"writable":       func(r *store.StepRow) { r.ReadOnly = false },
		"other schema":   func(r *store.StepRow) { r.Schema = `{"type":"object"}` },
		// Guidance that moved between naming the question and starting its step shows only in the stored prompt.
		"unseen guidance":   func(r *store.StepRow) { r.Prompt += "\n\nPrefer brevity." },
		"no return":         replace(`"returnToEngineer":true`, `"returnToEngineer":false`),
		"incomplete":        replace(`"source":"destination"`, `"source":"risk"`),
		"unreadable result": func(r *store.StepRow) { r.Result = "{" },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			asksAfresh(t, func(_ *testing.T, f *returnedFixture) { f.editStored(edit) })
		})
	}
}

type unreadableReturns struct{ *returnedSteps }

func (unreadableReturns) Step(context.Context, string) (store.StepRow, error) {
	return store.StepRow{}, errors.New("database unavailable")
}

// A stored decision that cannot be read is not evidence that none was made.
func TestReleaseReturnDoesNotAskPastAnUnreadableStep(t *testing.T) {
	t.Parallel()
	f := newReturnedFixture(t)
	f.correction(t)
	f.restart(t)
	f.model.Reader = unreadableReturns{f.steps}
	if _, err := f.review(t); err == nil || !strings.Contains(err.Error(), "database unavailable") ||
		len(f.steps.started) != 1 {
		t.Fatalf("%d reviews: %v", len(f.steps.started), err)
	}
}

// An interrupted review holds no decision. The one that then finishes is still found by its question.
func TestReleaseReturnFollowsAnInterruptedReview(t *testing.T) {
	t.Parallel()
	f := newReturnedFixture(t)
	f.correction(t)
	f.editStored(func(r *store.StepRow) { r.End, r.Result = stepRestartedEnd, "" })
	f.steps.started = nil
	first := f.correction(t)
	f.restart(t)
	if again := f.correction(t); !reflect.DeepEqual(again, first) || len(f.steps.started) != 1 {
		t.Fatalf("%d reviews, decision %+v, want %+v", len(f.steps.started), again, first)
	}
}

// A review whose name another start holds runs under the next name.
func TestReleaseReviewStartsPastAHeldName(t *testing.T) {
	t.Parallel()
	f := newReturnedFixture(t)
	f.steps.race = true
	if got := f.correction(t); got.Step != f.steps.started[0] {
		t.Fatalf("decision attributed to %s, want %s", got.Step, f.steps.started[0])
	}
}

// Only a request for the Engineer is reused. An approval that was never recorded is asked again, as before.
func TestReleaseApprovalIsNeverReused(t *testing.T) {
	t.Parallel()
	f := newReturnedFixture(t)
	f.steps.answer = releaseClean
	for range 2 {
		if _, err := f.review(t); err != nil {
			t.Fatal(err)
		}
		f.restart(t)
	}
	if len(f.steps.started) != 2 || f.steps.started[0] == f.steps.started[1] {
		t.Fatalf("approval reviews %v, want two", f.steps.started)
	}
}

// What names a review includes exactly what the host adds to its prompt.
func TestPromptFrameMatchesTheStartedStep(t *testing.T) {
	t.Parallel()
	f := newStepStartFixture(t)
	f.steps.store = &blueprintStepStore{Store: f.store, context: changeDrawings()}
	repo := guidanceRepo(t, map[string]string{guidancePath: "Prefer brevity.\n"}, true)
	start := guidanceStart(repo, "HEAD", "release-reviewer")
	start.Epic = "yes"
	before, after, err := f.steps.PromptFrame(t.Context(), start)
	if err != nil || !strings.Contains(before, "card@4") || !strings.Contains(after, "Prefer brevity.") {
		t.Fatalf("frame %q %q: %v", before, after, err)
	}
	id, err := f.steps.Start(t.Context(), start)
	if err != nil {
		t.Fatal(err)
	}
	row, err := f.store.Step(t.Context(), id)
	if err != nil || row.Prompt != before+start.Prompt+after {
		t.Fatalf("stored prompt %q does not match its frame: %v", row.Prompt, err)
	}
	guidanceMove(t, repo, guidanceSymlinkCommit(t, repo))
	if _, _, err = f.steps.PromptFrame(t.Context(), start); err == nil {
		t.Fatal("unreadable guidance was reported as none")
	}
}

// Returning a still-open finding adds no duplicate challenge. Keep the
// reviewer step available to recover that decision after a restart.
func TestReleaseReturnOnPriorAloneSurvivesRestart(t *testing.T) {
	t.Parallel()
	f := newReturnedFixture(t)
	f.steps.answer = priorAnswer(t, func(a map[string]any, rows []map[string]any) {
		a["returnToEngineer"] = true
		rows[0]["resolved"], rows[0]["reason"] = false, "still prints goodbye"
	})
	older := priorFixture("").brief.PriorReviews
	f.brief.PriorReviews = older
	verdicts, err := f.review(t)
	if err != nil || len(verdicts) != 2 || verdicts[0].Correction == nil {
		t.Fatalf("missing initial correction: %v, %v", verdicts, err)
	}
	f.restart(t)
	f.brief.PriorReviews = append(slices.Clone(older), f.brief.PriorReviews...)
	again, err := f.review(t)
	if err != nil || len(again) != 2 || !reflect.DeepEqual(again[0].Correction, verdicts[0].Correction) ||
		len(f.steps.started) != 1 {
		t.Fatalf("%d starts, lost the stored correction: %v", len(f.steps.started), err)
	}
}
