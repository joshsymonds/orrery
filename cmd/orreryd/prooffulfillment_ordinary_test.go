package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/enginehost"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/ordinary"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

// ordinaryJudge sends every joint fulfillment assessment to the Director through the desk. Any other judgment keeps
// the scripted verifier, so the script's counts show which judgments still start a verifier step.
type ordinaryJudge struct {
	*fixtureJudge
	desk  *fulfillmentDesk
	asked chan struct{}
	bell  *storeBell
}

// storeBell gives the Director its wakes through the store, and reports each wake raised outside a read.
type storeBell struct {
	*store.Store
	raised chan string
	mu     sync.Mutex
	events []string
}

func (b *storeBell) FulfillmentAssessments(ctx context.Context, d *v1.DeliveryRecord, at time.Time) (string, error) {
	event, err := b.Store.FulfillmentAssessments(ctx, d, at)
	if err == nil && event != "" {
		b.mu.Lock()
		b.events = append(b.events, event)
		b.mu.Unlock()
		select {
		case b.raised <- event:
		default:
		}
	}
	return event, err
}

// director returns the delivery's contract and its working Director.
func (f *deliveryCase) director(t *testing.T) (string, string) {
	t.Helper()
	d, err := f.st.Delivery(t.Context(), &v1.DeliveryGetRequest{Change: f.peer})
	if err != nil {
		t.Fatal(err)
	}
	actor, err := f.st.DesignConversation(t.Context(), d.Design)
	if err != nil {
		t.Fatal(err)
	}
	return d.Contract, actor
}

// requireNoWakeOwed fails when a wake raised outside a read is still unfinished for the Director: after a turn that
// read every question, such a wake would prompt the Director again once its turn ended. A read already in progress
// when the first question was posted needed no wake at all.
func (f *deliveryCase) requireNoWakeOwed(t *testing.T, judge *ordinaryJudge) {
	t.Helper()
	_, actor := f.director(t)
	for _, event := range judge.bell.raisedEvents() {
		marked, err := f.st.CallerEventMarked(t.Context(), event, actor)
		if err != nil || !marked {
			t.Fatalf("wake %s is still owed after the Director read every question: %v", event, err)
		}
	}
}

func (b *storeBell) raisedEvents() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.events)
}

// combination reads the delivery of contract as the Director's read does.
func (f *deliveryCase) combination(contract string) enginehost.Combination {
	return func(ctx context.Context) (string, bool, error) {
		d, err := f.st.Delivery(ctx, &v1.DeliveryGetRequest{Contract: contract})
		if err != nil {
			return "", false, err
		}
		return d.GetSnapshot(), d.GetState() == store.PhaseVerifying, nil
	}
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
	bell := &storeBell{Store: f.st, raised: make(chan string, 16)}
	f.stages.assessments = newFulfillmentDesk(bell, f.stages.host.fleetNow)
	judge := &ordinaryJudge{
		fixtureJudge: &fixtureJudge{f, script},
		desk:         f.stages.assessments,
		asked:        make(chan struct{}, 1),
		bell:         bell,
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
			page, err := judge.desk.Outstanding(ctx, actor, d.Contract, f.combination(d.Contract))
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
	if script.starts != expectedFulfillmentStarts() || f.placement.launches != 2 {
		t.Fatalf("verifier starts %+v, launches %d", script.starts, f.placement.launches)
	}
	f.requireNoWakeOwed(t, judge)
	// Both assessments post to the same one-slot channel. The Director
	// consumes the first wake and then reads every outstanding question.
	// Only a new notification during the second pass indicates a repeat.
	select {
	case <-judge.asked:
	default:
	}
	f.collectWithoutQuestions(t, judge)
	if script.starts != expectedFulfillmentStarts() || f.placement.launches != 2 {
		t.Fatalf("settled pass: verifier starts %+v, launches %d", script.starts, f.placement.launches)
	}
}

// The Director answers the first assessment and ends its turn without reading again. The next question finds no read,
// so the Director is woken for it outside a read; its next turn reads and answers it, and collection completes.
func TestOrdinaryFulfillmentWakesADirectorThatStoppedReading(t *testing.T) {
	t.Parallel()
	f := newDeliveryCase(t, false, false)
	f.shipBoth(t)
	script := &proofStepScript{results: map[string]string{}}
	judge := f.useDirector(t, script)
	ctx := t.Context()
	contract, actor := f.director(t)
	answer := func() (int, error) {
		page, err := judge.desk.Outstanding(ctx, actor, contract, f.combination(contract))
		if err != nil {
			return 0, err
		}
		for _, a := range page.Assessments {
			if answerErr := judge.desk.Answer(
				ctx,
				actor,
				contract,
				a.Request.GetId(),
				json.RawMessage(directorJoint),
			); answerErr != nil {
				return 0, answerErr
			}
		}
		return len(page.Assessments), nil
	}
	turns := make(chan error, 1)
	go func() {
		turns <- func() error {
			for turn := 1; turn <= 2; turn++ {
				select {
				case <-ctx.Done():
					return fmt.Errorf("turn %d was never woken: %w", turn, ctx.Err())
				case <-judge.bell.raised:
				}
				if n, err := answer(); err != nil || n != 1 {
					return fmt.Errorf("turn %d answered %d: %w", turn, n, err)
				}
			}
			// The second turn reads on until collection settles.
			n, err := answer()
			if err == nil && n != 0 {
				err = fmt.Errorf("a third question after both claims were assessed (%d)", n)
			}
			return err
		}()
	}()
	if err := f.collector.collect(ctx, f.peer); err != nil {
		t.Fatal(err)
	}
	if err := <-turns; err != nil {
		t.Fatal(err)
	}
	if script.starts != expectedFulfillmentStarts() || f.placement.launches != 2 {
		t.Fatalf("verifier starts %+v, launches %d", script.starts, f.placement.launches)
	}
	if raised := judge.bell.raisedEvents(); len(raised) != 2 {
		t.Fatalf("want one wake per turn, got %v", raised)
	}
	f.requireNoWakeOwed(t, judge)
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

// The Design's working conversation is replaced while a question waits on the Director it was addressed to, which can
// no longer answer. The successor's read tells the question to check: it is withdrawn, nothing is credited, and the pass
// requeues instead of parking the contract's lane. The next pass asks the successor, who answers, and collection settles.
func TestOrdinaryFulfillmentReaddressesAReplacedDirector(t *testing.T) {
	t.Parallel()
	f := newDeliveryCase(t, false, false)
	f.shipBoth(t)
	script := &proofStepScript{results: map[string]string{}}
	judge := f.useDirector(t, script)
	ctx := t.Context()
	contract, previous := f.director(t)
	d, err := f.st.Delivery(ctx, &v1.DeliveryGetRequest{Contract: contract})
	if err != nil {
		t.Fatal(err)
	}
	collected := make(chan error, 1)
	go func() { collected <- f.collector.collect(ctx, f.peer) }()
	<-judge.bell.raised

	const successor = "proof-successor"
	if err = f.st.ApplyEngine(
		ctx,
		[]store.EngineOp{store.EngineAdd{ID: successor, Dir: f.owner.Repository, State: "idle"}},
		routingNow(),
	); err != nil {
		t.Fatal(err)
	}
	if err = f.st.ContinueDesign(ctx, d.Design, successor, routingNow()); err != nil {
		t.Fatal(err)
	}
	director := f.direct(ctx, judge)
	if err = <-collected; err != nil {
		t.Fatalf("a pass whose Director was replaced: %v", err)
	}
	judge.desk.mu.Lock()
	var stranded []string
	for _, a := range judge.desk.open {
		if a.director == previous {
			stranded = append(stranded, a.question.Request.GetId())
		}
	}
	judge.desk.mu.Unlock()
	if len(stranded) != 0 {
		t.Fatalf("questions still wait on the replaced Director %s: %v", previous, stranded)
	}

	if err = f.collector.pass(ctx, f.takeWake(t)); err != nil {
		t.Fatalf("the pass after the replacement: %v", err)
	}
	run := <-director
	if run.err != nil || len(run.answered) != 2 || run.final.Gap != "" {
		t.Fatalf("successor: %+v", run)
	}
}

// The private policy selects each fresh mandatory measurement directly.
// The control still commissions both selection decisions.
func expectedFulfillmentStarts() proofStepCounts {
	if ordinary.Enabled() {
		return proofStepCounts{}
	}
	return proofStepCounts{selection: 2}
}
