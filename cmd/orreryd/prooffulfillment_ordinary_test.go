package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/joshsymonds/orrery/internal/enginehost"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
)

// ordinaryJudge sends every joint fulfillment assessment to the Director through the desk. Any other judgment keeps
// the scripted verifier, so the script's counts show which judgments still start a verifier step.
type ordinaryJudge struct {
	*fixtureJudge
	desk  *fulfillmentDesk
	asked chan struct{}
}

func (o *ordinaryJudge) AssessProof(
	ctx context.Context, j proof.Judgment, expectation *proof.Record,
) (*proof.Record, *v1.ProofRecord_Verdicts, error) {
	select {
	case o.asked <- struct{}{}:
	default:
	}
	return o.desk.ask(ctx, o.judge(j), j, expectation)
}

func (f *deliveryCase) useDirector(t *testing.T, script *proofStepScript) *ordinaryJudge {
	t.Helper()
	f.useJudges(t, script)
	f.stages.assessments = newFulfillmentDesk()
	judge := &ordinaryJudge{
		fixtureJudge: &fixtureJudge{f, script},
		desk:         f.stages.assessments,
		asked:        make(chan struct{}, 1),
	}
	svc := &f.stages.host.proofRuns.Services
	app, ok := svc.Application.(enginehost.ProofApplicability)
	if !ok {
		t.Fatalf("expected production applicability, got %T", svc.Application)
	}
	app.Model = judge
	svc.Model, svc.Application = judge, app
	return judge
}

const directorJoint = `{"status":"done","reason":"read the cited run","action":"SUCCEEDED","basis":"same reviewed manifest",
	"execution":"SUCCEEDED","assertion":"SUCCEEDED","executionReason":"the recipe ran at the delivered revision",
	"assertionReason":"the member passed","reviewUncertainties":[]}`

type directorRun struct {
	answered, refused []string
	final             enginehost.AssessmentPage
	err               error
}

// direct plays the Director's one fulfillment turn once the controller first asks it something: it reads what is
// outstanding, answers each question, and reads again until collection settles. The first reply it gives is
// malformed, to show a refusal leaves the question open for a correction.
func (f *deliveryCase) direct(ctx context.Context, judge *ordinaryJudge) <-chan directorRun {
	done := make(chan directorRun, 1)
	go func() {
		var run directorRun
		defer func() { done <- run }()
		select {
		case <-ctx.Done():
			run.err = ctx.Err()
			return
		case <-judge.asked:
		}
		d, err := f.st.Delivery(ctx, &v1.DeliveryGetRequest{Change: f.peer})
		if err != nil {
			run.err = err
			return
		}
		actor, err := f.st.DesignConversation(ctx, d.Design)
		if err != nil {
			run.err = err
			return
		}
		for {
			page, err := judge.desk.Outstanding(ctx, actor, d.Contract, d.Snapshot)
			if err != nil {
				run.err = err
				return
			}
			if len(page.Assessments) == 0 {
				run.final = page
				return
			}
			for _, a := range page.Assessments {
				id := a.Request.GetId()
				if len(run.refused) == 0 {
					refusal := judge.desk.Answer(ctx, actor, d.Contract, id, json.RawMessage(`{"status":"done"}`))
					if !errors.Is(refusal, proof.ErrInvalid) {
						run.err = fmt.Errorf("malformed answer to %s: %w", id, refusal)
						return
					}
					run.refused = append(run.refused, id)
				}
				if err := judge.desk.Answer(ctx, actor, d.Contract, id, json.RawMessage(directorJoint)); err != nil {
					run.err = fmt.Errorf("answer %s: %w", id, err)
					return
				}
				run.answered = append(run.answered, id)
			}
		}
	}()
	return done
}

func (f *deliveryCase) shipBoth(t *testing.T) {
	t.Helper()
	f.placement.sources = f.inputs("producer")
	f.ship(f.owner.ID, 1, "consumer")
	f.ship(f.peer, 1, "producer")
	f.takeWake(t)
}

// collectWithoutQuestions collects and fails rather than waits if the controller asks the Director anything.
func (f *deliveryCase) collectWithoutQuestions(t *testing.T, judge *ordinaryJudge) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	collected := make(chan error, 1)
	go func() { collected <- f.collector.collect(ctx, f.peer) }()
	select {
	case <-judge.asked:
		cancel()
		t.Fatalf("settled fulfillment asked the Director again: %v", <-collected)
	case err := <-collected:
		if err != nil {
			t.Fatalf("settled collection: %v", err)
		}
	}
}

// The Director answers each fulfillment assessment in its own conversation. No verifier step judges fulfillment,
// the measurements run once, and the committed answers settle later passes without asking again.
func TestOrdinaryFulfillmentAsksTheDirector(t *testing.T) {
	t.Parallel()
	f := newDeliveryCase(t, false, false)
	f.shipBoth(t)
	script := &proofStepScript{results: map[string]string{}}
	judge := f.useDirector(t, script)
	director := f.direct(t.Context(), judge)
	if err := f.collector.collect(t.Context(), f.peer); err != nil {
		t.Fatal(err)
	}
	run := <-director
	if run.err != nil || len(run.answered) != 2 || len(run.refused) != 1 || run.final.Gap != "" {
		t.Fatalf("Director: %+v", run)
	}
	if script.starts != (proofStepCounts{selection: 2}) || f.placement.launches != 2 {
		t.Fatalf("verifier starts %+v, launches %d", script.starts, f.placement.launches)
	}
	// Both assessments post to the same one-slot channel. The Director
	// consumes the first wake and then reads every outstanding question.
	// Only a new notification during the second pass indicates a repeat.
	select {
	case <-judge.asked:
	default:
	}
	f.collectWithoutQuestions(t, judge)
	if script.starts != (proofStepCounts{selection: 2}) || f.placement.launches != 2 {
		t.Fatalf("settled pass: verifier starts %+v, launches %d", script.starts, f.placement.launches)
	}
}

// The controller stops while the Director has not answered. Nothing is credited. The next pass asks the same
// questions of the retained measurements without running them again.
func TestOrdinaryFulfillmentRecoversAnUnansweredAssessment(t *testing.T) {
	t.Parallel()
	f := newDeliveryCase(t, false, false)
	f.shipBoth(t)
	script := &proofStepScript{results: map[string]string{}}
	judge := f.useDirector(t, script)

	stopped, stop := context.WithCancel(t.Context())
	go func() {
		select {
		case <-judge.asked:
			stop()
		case <-stopped.Done():
		}
	}()
	if err := f.collector.collect(stopped, f.peer); err == nil {
		t.Fatal("an unanswered assessment completed collection")
	}
	stop()
	judge.desk.mu.Lock()
	open := len(judge.desk.open)
	judge.desk.mu.Unlock()
	if open != 0 {
		t.Fatalf("%d abandoned questions stayed outstanding", open)
	}
	select {
	case <-judge.asked:
	default:
	}

	director := f.direct(t.Context(), judge)
	if err := f.collector.collect(t.Context(), f.peer); err != nil {
		t.Fatal(err)
	}
	run := <-director
	if run.err != nil || len(run.answered) != 2 || run.final.Gap != "" {
		t.Fatalf("Director: %+v", run)
	}
	// Two measurements in total, whether or not both started before the stop.
	if script.starts.assessment != 0 || script.starts.review != 0 || script.starts.applicability != 0 ||
		f.placement.launches != 2 {
		t.Fatalf("verifier starts %+v, launches %d", script.starts, f.placement.launches)
	}
}
