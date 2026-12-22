package enginehost

import (
	"context"
	"errors"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

// durableSteps keeps the step rows a restarted controller would still read.
type durableSteps struct {
	witnessSteps
	answer        string
	history       string
	indexes       int
	changeHistory bool
	focusKeys     bool
	lastPrompt    string
	indexErr      error
}

func (d *durableSteps) Start(ctx context.Context, start StepStart) (string, error) {
	d.lastPrompt = start.Prompt
	id, err := d.witnessSteps.Start(ctx, start)
	if row, ok := d.rows[start.ID]; ok {
		row.Result = d.answer
		d.rows[start.ID] = row
	}
	return id, err
}

func (d *durableSteps) Subscribe(ctx context.Context, ids []string) (*StepSubscription, error) {
	if row, ok := d.rows[ids[0]]; ok && row.End == "" {
		row.End, row.Result = stepLoopEndDone, d.answer
		d.rows[ids[0]] = row
	}
	return d.witnessSteps.Subscribe(ctx, ids)
}

func (d *durableSteps) ReadProofs(
	ctx context.Context, a proof.Access, q *v1.ProofsGetRequest,
) (*v1.ProofsGetResponse, error) {
	switch q.GetContext().GetSection() {
	case "index":
		d.indexes++
		if d.focusKeys && d.indexes > 2 {
			return nil, errors.New("repeated index lookup without new facts")
		}
		if d.indexErr != nil {
			return nil, d.indexErr
		}
	case "history":
		if q.Snapshot == "" {
			// The fake returns history only when its fixture snapshot is selected.
			q = proto.CloneOf(q)
			q.Snapshot = "snap"
		}
	}
	page, err := d.witnessSteps.ReadProofs(ctx, a, q)
	if entries := page.GetContext().GetEntries(); d.history != "" && len(entries) > 0 {
		if d.focusKeys {
			entries[0].Key = "focus-for-" + a.PromptSession
		}
		entries[0].GetHistory().Failure = d.history
		if d.changeHistory {
			d.history = "another failed command"
		}
	}
	return page, err
}

func (d *durableSteps) edit(change func(*store.StepRow)) {
	for id, row := range d.rows {
		change(&row)
		d.rows[id] = row
	}
}

type adoptFixture struct {
	*assessFixture
	steps  *durableSteps
	issue  *TaskAssessmentError
	answer func(context.Context) (proto.Message, error)
}

func (f *adoptFixture) ask(t *testing.T) (proto.Message, error) {
	t.Helper()
	ctx := t.Context()
	if f.issue != nil {
		ctx = WithTaskAssessment(ctx, f.issue)
	}
	return f.answer(ctx)
}

const (
	adoptReview = `{"status":"done","reason":"member observed","execution":"SUCCEEDED","assertion":"FAILED",` +
		`"executionReason":"exit 0","assertionReason":"printed goodbye","uncertainties":[]}`
	adoptCommand = `{"status":"done","execution":"FAILED","assertion":"SUCCEEDED",` +
		`"executionReason":"exit 1","assertionReason":"TestGreeting failed","uncertainties":[],` +
		`"relevant":true,"unweakened":true,"observed":"--- FAIL: TestGreeting"}`
	adoptCoverage  = `{"status":"done","reason":"same inputs","action":"SUCCEEDED","basis":"manifest"}`
	adoptRecovery  = `{"status":"done","reason":"observe it again","action":"resume","uncertainties":[]}`
	adoptSelection = `{"status":"done","reason":"nothing measured yet","action":"run","basis":"",` +
		`"separateSample":false,"uncertainties":[]}`
	adoptExclusion = `{"status":"done","reason":"manifest excludes it","action":"inapplicable","basis":"manifest",` +
		`"separateSample":false,"uncertainties":[]}`
	adoptChoices = `{"status":"done","choices":[` +
		`{"index":1,"action":"run","reason":"unmeasured","separateSample":false,"basis":"","uncertainties":[]},` +
		`{"index":2,"action":"run","reason":"unmeasured","separateSample":false,"basis":"","uncertainties":[]}]}`
)

func newAdoptFixture(op string) *adoptFixture {
	f := &adoptFixture{
		assessFixture: newAssessFixture(""),
		steps:         &durableSteps{witnessSteps: witnessSteps{rows: map[string]store.StepRow{}, doubts: "[]"}},
	}
	f.answer = func(ctx context.Context) (proto.Message, error) { return f.model.Decide(ctx, f.judgment) }
	f.model.Steps, f.model.Reader = f.steps, f.steps
	f.model.Start.Agent, f.model.Start.Role = "verifier", "evidence-judge"
	f.model.Start.Workspace, f.model.Start.Revision = "repo", "tip"
	req := f.judgment.Request.GetRequest()
	review := &v1.ProofRecord_Request_Review{Review: &v1.ProofRecord_Review{
		ObservationIds: []string{"obs"}, ExpectationIds: []string{f.expectation.Id}, Assertion: "prints hello",
	}}
	selection := &v1.ProofRecord_Request_Selection{Selection: &v1.ProofRecord_Selection{
		ObligationIds: []string{"ob"}, ManifestIds: []string{"green-manifest"},
	}}
	pair := []*proof.Record{
		{Id: "ob", Scope: f.judgment.Request.Scope, Payload: &v1.ProofRecord_Obligation_{
			Obligation: &v1.ProofRecord_Obligation{Consumer: req.Receiver, Claim: "greets"},
		}},
		f.expectation,
	}
	switch op {
	case "assess":
		f.steps.answer = assessApplies
		f.answer = func(ctx context.Context) (proto.Message, error) {
			_, verdicts, err := f.model.AssessProof(ctx, f.judgment, f.expectation)
			return verdicts, err
		}
	case "applicability":
		f.steps.answer = adoptCoverage
	case "review":
		f.steps.answer, req.Operation, f.judgment.Citations = adoptReview, review, pair
	case "command":
		f.steps.answer, req.Operation = adoptCommand, review
		f.answer = f.commandReview
	case "recovery":
		f.steps.answer = adoptRecovery
		req.Operation = &v1.ProofRecord_Request_Recovery{Recovery: &v1.ProofRecord_Recovery{
			AttemptId: "attempt", Generation: 1, Interruption: "host lost",
		}}
	case "selection":
		f.steps.answer, req.Operation, f.judgment.Citations = adoptSelection, selection, pair
	case "exclusion":
		f.steps.answer, req.Operation, f.judgment.Citations = adoptExclusion, selection, pair
		f.judgment.Exclusion = "measured exclusion"
	case "batch":
		f.steps.answer, req.Operation, f.judgment.Citations = adoptChoices, selection, pair
		f.answer = f.batch
	}
	return f
}

func (f *adoptFixture) commandReview(ctx context.Context) (proto.Message, error) {
	exit := int32(1)
	reply, err := (CommandReviewer{ProofModel: f.model}).Review(ctx, proof.ReviewInput{
		Request: f.judgment.Request, CommandExit: &exit,
		Witness: &proof.WitnessContext{Path: TaskWitness, Basis: proof.Defect},
		Assertions: []proof.Assertion{{
			Receiver: f.judgment.Request.GetRequest().Receiver, Expectation: f.expectation.GetExpectation(),
		}},
	})
	if err != nil {
		return nil, err
	}
	return reply.Verdicts[0], nil
}

func (f *adoptFixture) batch(ctx context.Context) (proto.Message, error) {
	second := f.judgment
	second.Request = proto.CloneOf(second.Request)
	second.Request.Id, second.Request.RequestId = "second", "second"
	out, err := f.model.DecideSelections(ctx, []proof.Judgment{f.judgment, second})
	if err != nil {
		return nil, err
	}
	return out[0], nil
}

// A verifier that finished before its decision was appended answers the same question after a restart.
func TestProofAnswerSurvivesRestart(t *testing.T) {
	t.Parallel()
	for _, op := range []string{
		"assess", "applicability", "review", "command", "recovery", "selection", "exclusion", "batch",
	} {
		for _, state := range []string{"finished", "running"} {
			t.Run(op+"/"+state, func(t *testing.T) {
				t.Parallel()
				f := newAdoptFixture(op)
				first, err := f.ask(t)
				if err != nil {
					t.Fatal(err)
				}
				if state == "running" {
					f.steps.edit(func(row *store.StepRow) { row.End, row.Result = "", "" })
				}
				again, err := f.ask(t)
				if err != nil || !proto.Equal(first, again) {
					t.Fatalf("replayed answer %v, want %v: %v", again, first, err)
				}
				if f.steps.starts != 1 {
					t.Fatalf("identical question started %d verifiers", f.steps.starts)
				}
			})
		}
	}
}

// A shared assessment replays for the same receivers only, and only when every receiver could record its answer.
func TestProofAnswerBatchReplay(t *testing.T) {
	t.Parallel()
	activation, err := proof.FreezeActivation(
		proof.ActivationSpec{Actor: "session", Authority: "pin", Change: "yes", Node: "sync", Candidate: "tip"},
	)
	if err != nil {
		t.Fatal(err)
	}
	const row = `"reason":"same manifest","action":"SUCCEEDED","basis":"manifest","execution":"SUCCEEDED",` +
		`"assertion":"FAILED","executionReason":"exit 1","assertionReason":"printed goodbye","reviewUncertainties":[]}`
	const answer = `{"status":"done","claims":[{"index":1,` + row + `,{"index":2,` + row + `]}`
	f := newAdoptFixture("assess")
	f.steps.answer = answer
	claims := make([]ReleaseClaim, 2)
	for i, name := range []string{"first", "second"} {
		one := newAssessFixture("")
		one.judgment.Request.GetRequest().Receiver.Obligation = name
		one.judgment.Stage = proof.StageKey{Activation: activation, Stage: "sync"}
		claims[i] = ReleaseClaim{Judgment: one.judgment, Expectation: one.expectation}
	}
	ask := func(starts int) {
		t.Helper()
		out, askErr := f.model.AssessProofs(t.Context(), claims)
		if askErr != nil || len(out) != 2 || out[0].Err != nil || out[1].Err != nil {
			t.Fatalf("assessments %+v: %v", out, askErr)
		}
		if f.steps.starts != starts {
			t.Fatalf("starts=%d, want %d", f.steps.starts, starts)
		}
	}
	ask(1)
	ask(1)
	f.steps.edit(func(r *store.StepRow) { r.Result = strings.Replace(answer, "exit 1", " ", 1) })
	ask(2)
	// The prompt shows this receiver only by its id, so the exact request has to distinguish it.
	claims[1].Judgment.Request.GetRequest().Receiver.Obligation = "third"
	ask(3)
}

// Every difference in the question or the verifier needs its own answer.
func TestProofAnswerNeedsSameQuestion(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(*adoptFixture){
		"request":   func(f *adoptFixture) { f.judgment.Request.Id = "apply-other" },
		"reason":    func(f *adoptFixture) { f.judgment.Request.Reason += " Reassess the earlier refusal." },
		"citation":  func(f *adoptFixture) { f.judgment.Citations[0].Reason = "edited" },
		"stage":     func(f *adoptFixture) { f.judgment.Stage = proof.StageKey{Stage: "sync"} },
		"revision":  func(f *adoptFixture) { f.model.Start.Revision = "other" },
		"agent":     func(f *adoptFixture) { f.model.Start.Agent = "recovery" },
		"workspace": func(f *adoptFixture) { f.model.Start.Workspace = "elsewhere" },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newAdoptFixture("applicability")
			if _, err := f.ask(t); err != nil {
				t.Fatal(err)
			}
			change(f)
			if _, err := f.ask(t); err != nil || f.steps.starts != 2 {
				t.Fatalf("starts=%d err=%v", f.steps.starts, err)
			}
		})
	}
	t.Run("selection history", func(t *testing.T) {
		t.Parallel()
		f := newAdoptFixture("selection")
		for i, history := range []string{"partial run", "partial run", "newer failure"} {
			f.steps.history = history
			if _, err := f.ask(t); err != nil {
				t.Fatal(err)
			}
			if want := 1 + i/2; f.steps.starts != want {
				t.Fatalf("history %q: %d starts, want %d", history, f.steps.starts, want)
			}
		}
	})
	t.Run("another principal", func(t *testing.T) {
		t.Parallel()
		f := newAdoptFixture("applicability")
		if _, err := f.ask(t); err != nil {
			t.Fatal(err)
		}
		f.model.Access.Principal.ID = "other"
		if got, err := f.ask(t); !errors.Is(err, proof.ErrForbidden) {
			t.Fatalf("answer %v crossed principals: %v", got, err)
		}
	})
}

func TestProofSelectionFocus(t *testing.T) {
	t.Parallel()
	f := newAdoptFixture("selection")
	f.steps.focusKeys, f.steps.history = true, "control"
	for range 2 {
		if _, err := f.ask(t); err != nil {
			t.Fatal(err)
		}
	}
	if f.steps.starts != 1 || f.steps.indexes != 1 || !strings.Contains(f.steps.lastPrompt, "focus-for-") {
		t.Fatalf("starts %d indexes %d prompt %s", f.steps.starts, f.steps.indexes, f.steps.lastPrompt)
	}
}

func TestProofSelectionSnapshot(t *testing.T) {
	t.Parallel()
	f := newAdoptFixture("selection")
	f.steps.history, f.steps.changeHistory = "initial cost", true
	// A sibling finishes between the lookup and the pinned read. Only the
	// current question may start a verifier, and a repeat must adopt it.
	for range 2 {
		if _, err := f.ask(t); err != nil {
			t.Fatal(err)
		}
	}
	if f.steps.starts != 1 || f.steps.indexes != 2 || !strings.Contains(f.steps.lastPrompt, "another failed command") ||
		strings.Contains(f.steps.lastPrompt, "initial cost") {
		t.Fatalf(
			"selection and replay started %d verifiers and pinned %d indexes: %s",
			f.steps.starts,
			f.steps.indexes,
			f.steps.lastPrompt,
		)
	}
}

func TestProofSelectionStaleIndex(t *testing.T) {
	t.Parallel()
	f := newAdoptFixture("selection")
	f.steps.indexErr = proof.ErrStale
	if _, err := f.ask(t); !errors.Is(err, proof.ErrStale) || f.steps.starts != 0 || f.steps.indexes != 1 {
		t.Fatalf("lost authority: %d starts, %d reads, err=%v", f.steps.starts, f.steps.indexes, err)
	}
}

// An answer that could not be recorded, or a row this request did not authorize, is left behind.
func TestProofAnswerUnusable(t *testing.T) {
	t.Parallel()
	result := func(text, from, to string) func(*store.StepRow) {
		return func(r *store.StepRow) { r.Result = strings.Replace(text, from, to, 1) }
	}
	end := func(end string) func(*store.StepRow) { return func(r *store.StepRow) { r.End = end } }
	for _, tc := range []struct {
		name, op string
		change   func(*store.StepRow)
	}{
		{"malformed", "review", result(adoptReview, "}", "")},
		{"outside schema", "review", result(adoptReview, `"FAILED"`, `"PASSED"`)},
		{"blank reason", "review", result(adoptReview, "exit 0", " ")},
		{"blank command reason", "command", result(adoptCommand, "exit 1", " ")},
		{"blank basis", "applicability", result(adoptCoverage, "manifest", " ")},
		{"contradictory coverage", "assess", result(assessApplies, `"action":"SUCCEEDED"`, `"action":"MISSING"`)},
		{"unsettled exclusion", "exclusion", result(adoptExclusion, `[]`, `["selector unread"]`)},
		{"missing row", "batch", result(adoptChoices, `"index":2`, `"index":1`)},
		{"stopped", "review", end(stepStoppedEnd)},
		{"restarted", "review", end(stepRestartedEnd)},
		{"failed", "review", end("failed")},
		{"rejected return", "review", end(stepLoopEndChecksFailed)},
		{"writer", "review", func(r *store.StepRow) { r.ReadOnly = false }},
		{"judged", "review", func(r *store.StepRow) { r.Unjudged = false }},
		{"change", "review", func(r *store.StepRow) { r.Epic = "another" }},
		{"role", "review", func(r *store.StepRow) { r.Role = "planner" }},
		{"checkout", "review", func(r *store.StepRow) { r.Revision = "another" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newAdoptFixture(tc.op)
			if _, err := f.ask(t); err != nil {
				t.Fatal(err)
			}
			f.steps.edit(tc.change)
			// The replacement is itself durable, so a third request starts nothing.
			for range 2 {
				if _, err := f.ask(t); err != nil {
					t.Fatal(err)
				}
			}
			if f.steps.starts != 2 {
				t.Fatalf("%d verifiers started, want the original and one replacement", f.steps.starts)
			}
		})
	}
}

// The engine asks again because it rejected the stored proposal, so no stored proposal can answer.
func TestProofAnswerForcedReassessment(t *testing.T) {
	t.Parallel()
	f := newAdoptFixture("command")
	if _, err := f.ask(t); err != nil {
		t.Fatal(err)
	}
	f.issue = &TaskAssessmentError{
		Stage: TaskWitness, Request: f.judgment.Request.Id, Observations: []string{"obs"}, Issue: "quote absent",
	}
	for range 2 {
		if _, err := f.ask(t); err != nil {
			t.Fatal(err)
		}
	}
	if f.steps.starts != 3 {
		t.Fatalf("forced reassessment reused an answer: %d starts", f.steps.starts)
	}
}

// A start that another request won is observed under the same identity.
func TestProofAnswerJoinsConcurrentStart(t *testing.T) {
	t.Parallel()
	f := newAdoptFixture("assess")
	f.steps.race = true
	if _, err := f.ask(t); err != nil || f.steps.starts != 1 {
		t.Fatalf("starts=%d err=%v", f.steps.starts, err)
	}
}
