package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/enginehost"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/planner"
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
	verifier := stageVerifier{o.fixture.stages}
	return verifier.AssessProof(ctx, j, expectation)
}

func (f *deliveryCase) useDirector(t *testing.T, script *proofStepScript) *ordinaryJudge {
	t.Helper()
	// Exercise the production stage dispatch and its principal-bound model.
	// Only separate decisions, such as choosing reuse, use scripted steps.
	h := f.stages.host
	if h.steps == nil {
		writeRoutingFile(t, filepath.Join(f.stages.getenv("XDG_CONFIG_HOME"), "orrery", "role-definitions.toml"),
			roleDefinitionsText("verifier"))
		h.steps = enginehost.NewSteps(enginehost.StepsConfig{Store: f.st, Writer: remoteGrantWriter(t, f.st)})
		t.Cleanup(h.steps.Close)
	}
	bell := &storeBell{Store: f.st, raised: make(chan string, 16)}
	f.stages.assessments.notice = bell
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

// collectAnswers counts Director assessments separately from verifier step starts.
// A failed write can leave a gap even when both replies reached the collector.
func (f *deliveryCase) collectAnswers(t *testing.T, judge *ordinaryJudge, want int, changes ...string) error {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	director := f.direct(ctx, judge)
	err := f.collector.collect(ctx, changes...)
	run := <-director
	if run.err != nil || len(run.answered) != want || err == nil && run.final.Gap != "" {
		t.Fatalf("Director answered %d, want %d: %+v, collection %v", len(run.answered), want, run, err)
	}
	return err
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
	// Both assessments post to the same one-slot channel. The Director
	// consumes the first wake and then reads every outstanding question.
	// Only a new notification during the second pass indicates a repeat.
	select {
	case <-judge.asked:
	default:
	}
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
	if script.starts != (proofStepCounts{}) || f.placement.launches != 2 {
		t.Fatalf("verifier starts %+v, launches %d", script.starts, f.placement.launches)
	}
	f.requireNoWakeOwed(t, judge)
	f.collectWithoutQuestions(t, judge)
	if script.starts != (proofStepCounts{}) || f.placement.launches != 2 {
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
	if script.starts != (proofStepCounts{}) || f.placement.launches != 2 {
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

// A committed judgment moves the combination while collection waits for an answer.
// No further observation of the abandoned combination is warranted.
func TestOrdinaryFulfillmentWithdrawsAfterJudgment(t *testing.T) {
	t.Parallel()
	f := newDeliveryCase(t, false, false)
	f.shipBoth(t)
	judge := f.useDirector(t, &proofStepScript{results: map[string]string{}})
	ctx := t.Context()
	collected := make(chan error, 1)
	go func() { collected <- f.collector.collect(ctx, f.peer) }()
	<-judge.bell.raised
	judgeInteraction(t, f.st, f.peer, nil, "undetermined", "needs_work")
	judge.desk.Refresh()
	if err := <-collected; err != nil {
		t.Fatal(err)
	}
	if err := f.collector.pass(ctx, f.takeWake(t)); err != nil {
		t.Fatal(err)
	}
	judge.desk.mu.Lock()
	defer judge.desk.mu.Unlock()
	if len(judge.desk.open) != 0 || f.placement.launches != 1 {
		t.Fatalf("after judgment: %d open questions and %d launches", len(judge.desk.open), f.placement.launches)
	}
}

type interruptedDeskRead struct {
	deskNotice
	read chan struct{}
}

func (n *interruptedDeskRead) Delivery(ctx context.Context, req *v1.DeliveryGetRequest) (*v1.DeliveryRecord, error) {
	select {
	case <-n.read:
		return n.deskNotice.Delivery(ctx, req)
	default:
		close(n.read)
		return nil, errors.New("delivery temporarily unavailable")
	}
}

// A failed freshness read establishes nothing about whether an open question moved.
// A later authorized answer must still reach the same collector.
func TestOrdinaryFulfillmentKeepsTheQuestionOnReadFailure(t *testing.T) {
	t.Parallel()
	f := newDeliveryCase(t, false, false)
	f.shipBoth(t)
	judge := f.useDirector(t, &proofStepScript{results: map[string]string{}})
	notice := &interruptedDeskRead{judge.bell, make(chan struct{})}
	judge.desk.notice = notice
	ctx := t.Context()
	collected := make(chan error, 1)
	go func() { collected <- f.collector.collect(ctx, f.peer) }()
	<-judge.bell.raised
	judge.desk.Refresh()
	<-notice.read
	director := f.direct(ctx, judge)
	if err := <-collected; err != nil {
		t.Fatalf("valid assessment withdrawn on read failure: %v", err)
	}
	if run := <-director; run.err != nil || len(run.answered) != 2 || run.final.Gap != "" || f.placement.launches != 2 {
		t.Fatalf("Director: %+v, launches %d", run, f.placement.launches)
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
	first := f.withdrawnDirector(t, judge, previous)
	if err = f.collector.pass(ctx, f.takeWake(t)); err != nil {
		t.Fatalf("the pass after the replacement: %v", err)
	}
	run := <-director
	if run.err != nil || len(run.answered) != 2 || run.final.Gap != "" {
		t.Fatalf("successor: %+v", run)
	}
	// The activation includes the principal. The successor cannot spend the old
	// reservation. Both checks run under its authority. Another pass must neither
	// resume the abandoned question nor redo the successor's work.
	f.collectWithoutQuestions(t, judge)
	held, err := f.st.StageRunAuthorities(ctx)
	if err != nil {
		t.Fatal(err)
	}
	previousHeld := reservationsHeldBy(first, held)
	if len(previousHeld) != 1 || len(held) != 3 || f.placement.launches != 3 {
		t.Fatalf("old reservations %d, total %d, launches %d", len(previousHeld), len(held), f.placement.launches)
	}
}

func (f *deliveryCase) withdrawnDirector(t *testing.T, judge *ordinaryJudge, previous string) proof.RunAuthority {
	t.Helper()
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

	before, err := f.st.StageRunAuthorities(t.Context())
	if err != nil || len(before) != 1 || before[0].Access.Principal.ID != previous || f.placement.launches != 1 {
		t.Fatalf("withdrawal: %d reservations and %d launches: %v", len(before), f.placement.launches, err)
	}
	return before[0]
}

// A question that arrived while the Director was working must reach it
// after the turn, even when no unrelated event comes along to wake dispatch.
func TestOrdinaryFulfillmentDispatchesUnreadQuestionAfterTurn(t *testing.T) {
	t.Parallel()
	f := newDeliveryCase(t, false, false)
	f.shipBoth(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	contract, actor := f.director(t)
	d, err := f.st.Delivery(ctx, &v1.DeliveryGetRequest{Contract: contract})
	if err != nil {
		t.Fatal(err)
	}
	working, done := "working", "done"
	if err = f.st.ApplyEngine(
		ctx,
		[]store.EngineOp{store.EngineSet{ID: actor, Changes: store.EngineChanges{State: &working}}},
		time.Now(),
	); err != nil {
		t.Fatal(err)
	}
	event, err := f.st.FulfillmentAssessments(ctx, d, time.Now())
	if err != nil || event == "" {
		t.Fatalf("missing question %q: %v", event, err)
	}

	var sent []enginehost.DeliverRequest
	sender := enginehost.NewCallerSender(enginehost.CallerSenderConfig{
		Store: f.st, SessionHost: f.st.SessionHost, Now: time.Now,
		Deliver: func(_ context.Context, req enginehost.DeliverRequest) error {
			sent = append(sent, req)
			return nil
		},
	})
	passed := make(chan []enginehost.DeliverRequest, 2)
	pass := passedPass{
		pass: planner.NewEpicCallerEvents(planner.EpicCallerEventsConfig{Store: f.st, Sender: sender}),
		passed: func() {
			select {
			case passed <- slices.Clone(sent):
			case <-ctx.Done():
			}
		},
	}
	h := &sessionHost{
		callerEvents: enginehost.NewCallerEvents(enginehost.CallerEventsConfig{Passes: []enginehost.CallerPass{pass}}),
	}
	f.st.OnTurnEnded(h.startFulfillmentRearm(ctx, f.st, slog.Default()))
	stopped := make(chan struct{})
	go func() { defer close(stopped); h.callerEvents.Run(ctx) }()
	defer func() { cancel(); <-stopped; <-h.rearmDone }()
	if got := <-passed; len(got) != 0 {
		t.Fatalf("prompt queued while working: %+v", got)
	}
	if err = f.st.ApplyEngine(ctx, []store.EngineOp{
		store.EngineTurnEnded{ID: actor, Subtype: "success"},
		store.EngineSet{ID: actor, Changes: store.EngineChanges{State: &done}},
	}, time.Now()); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-passed:
		if len(got) != 1 || got[0].ID != actor || got[0].PromptID != event {
			t.Fatalf("want one delivery of %s to %s, got %+v", event, actor, got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("unread assessment did not dispatch after turn end")
	}
}

// The Director answers its last question before the evidence finishes. A consumed
// re-arm cannot carry the later settlement. Reading it must finish the new event.
func TestFulfillmentSettlesAfterDirectorLeft(t *testing.T) {
	t.Parallel()
	f := newDeliveryCase(t, false, false)
	f.shipBoth(t)
	ctx := t.Context()
	contract, actor := f.director(t)
	d, err := f.st.Delivery(ctx, &v1.DeliveryGetRequest{Contract: contract})
	if err != nil {
		t.Fatal(err)
	}
	desk := f.stages.assessments
	pass := desk.collecting(d)
	defer desk.post(ctx, actor, contract, deskQuestion("last"), acceptAnswer)()
	if err = desk.summon(ctx, actor, contract); err != nil {
		t.Fatal(err)
	}
	if page, readErr := desk.Outstanding(ctx, actor, contract, f.combination(contract)); readErr != nil ||
		len(page.Assessments) != 1 {
		t.Fatalf("assessment page: %+v, %v", page, readErr)
	}
	if err = desk.Answer(ctx, actor, contract, "last", nil); err != nil {
		t.Fatal(err)
	}
	f.endDirectorTurn(t, actor)
	rearmed := f.assessmentEvent(t, contract, actor)
	if err = f.st.MarkCallerEvent(ctx, rearmed, actor, routingNow()); err != nil {
		t.Fatal(err)
	}
	f.endDirectorTurn(t, actor)
	outcome := collectionOutcome{settled: true}
	if err = f.collector.ready(ctx, d, actor, pass, &outcome); err != nil {
		t.Fatal(err)
	}
	pass.end(d.Snapshot, outcome)
	event := f.assessmentEvent(t, contract, actor)
	if event == rearmed {
		t.Fatalf("reused consumed event %s", event)
	}
	page, err := desk.Outstanding(ctx, actor, contract, f.combination(contract))
	if err != nil || len(page.Assessments) != 0 || page.Gap != "" || page.Idle || page.Closed {
		t.Fatalf("settled page: %+v, %v", page, err)
	}
	if marked, markErr := f.st.CallerEventMarked(ctx, event, actor); markErr != nil || !marked {
		t.Fatalf("settled page left %s owed: %v", event, markErr)
	}
}

func (f *deliveryCase) endDirectorTurn(t *testing.T, actor string) {
	t.Helper()
	if err := f.st.FulfillmentTurnEnded(t.Context(), actor, routingNow()); err != nil {
		t.Fatal(err)
	}
}

func (f *deliveryCase) assessmentEvent(t *testing.T, contract, actor string) string {
	t.Helper()
	events, err := f.st.DesignEvents(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range events {
		if e.Recipient.ID == actor && slices.Contains(e.Line.IDs, contract) &&
			strings.Contains(e.Line.Words, "context=assessment") {
			return e.ID
		}
	}
	t.Fatalf("missing assessment for %s on %s: %+v", actor, contract, events)
	return ""
}

// A read already in progress can carry the settlement. A consumed assessment
// needs no new generation, and an earlier collection gap must be replaced.
func TestFulfillmentSettlesDuringDirectorRead(t *testing.T) {
	t.Parallel()
	f := newDeliveryCase(t, false, false)
	f.shipBoth(t)
	ctx := t.Context()
	contract, actor := f.director(t)
	d, err := f.st.Delivery(ctx, &v1.DeliveryGetRequest{Contract: contract})
	if err != nil {
		t.Fatal(err)
	}
	desk := f.stages.assessments
	pass := desk.collecting(d)
	defer desk.post(ctx, actor, contract, deskQuestion("last"), acceptAnswer)()
	if err = desk.summon(ctx, actor, contract); err != nil {
		t.Fatal(err)
	}
	first := f.assessmentEvent(t, contract, actor)
	if _, err = desk.Outstanding(ctx, actor, contract, f.combination(contract)); err != nil {
		t.Fatal(err)
	}
	if err = desk.Answer(ctx, actor, contract, "last", nil); err != nil {
		t.Fatal(err)
	}
	reader := deskReader{actor, contract}
	desk.enter(reader)
	defer func() {
		if leaveErr := desk.leave(ctx, reader); leaveErr != nil {
			t.Error(leaveErr)
		}
	}()
	outcome := collectionOutcome{settled: true}
	if err = f.collector.ready(ctx, d, actor, pass, &outcome); err != nil {
		t.Fatal(err)
	}
	pass.end(d.Snapshot, outcome)
	if events, listErr := f.st.DesignEvents(ctx); listErr != nil || len(events) != 0 || outcome.event != first {
		t.Fatalf("duplicated %s with a read present: %+v, %v", first, events, listErr)
	}
	if err = f.st.FulfillmentGap(ctx, d, "offline", routingNow()); err != nil {
		t.Fatal(err)
	}
	pass = desk.collecting(d)
	defer desk.post(ctx, actor, contract, deskQuestion("recovered"), acceptAnswer)()
	if err = desk.summon(ctx, actor, contract); err != nil {
		t.Fatal(err)
	}
	if _, err = desk.Outstanding(ctx, actor, contract, f.combination(contract)); err != nil {
		t.Fatal(err)
	}
	if err = desk.Answer(ctx, actor, contract, "recovered", nil); err != nil {
		t.Fatal(err)
	}
	if err = f.collector.ready(ctx, d, actor, pass, &outcome); err != nil {
		t.Fatal(err)
	}
	pass.end(d.Snapshot, outcome)
	event := outcome.event
	if event == "" || event == first {
		t.Fatalf("missing replacement for the collection gap: event %q after %q", event, first)
	}
	if _, err = desk.Outstanding(ctx, actor, contract, f.combination(contract)); err != nil {
		t.Fatal(err)
	}
	if marked, markErr := f.st.CallerEventMarked(ctx, event, actor); markErr != nil || !marked {
		t.Fatalf("settled read left the replacement for the gap owed: %s, %v", event, markErr)
	}
	if events, listErr := f.st.DesignEvents(ctx); listErr != nil || len(events) != 0 {
		t.Fatalf("settled read left stale attention: %+v, %v", events, listErr)
	}
}

// After restart a pass can settle entirely from retained answers. The last
// assessment event may have been consumed before the controller went away.
func TestFulfillmentRecoveryPublishesUnobservedSettlement(t *testing.T) {
	t.Parallel()
	f := newDeliveryCase(t, false, false)
	f.shipBoth(t)
	ctx := t.Context()
	contract, actor := f.director(t)
	d, err := f.st.Delivery(ctx, &v1.DeliveryGetRequest{Contract: contract})
	if err != nil {
		t.Fatal(err)
	}
	event, err := f.st.FulfillmentAssessments(ctx, d, routingNow())
	if err != nil {
		t.Fatal(err)
	}
	if err = f.st.MarkCallerEvent(ctx, event, actor, routingNow()); err != nil {
		t.Fatal(err)
	}
	if err = f.collector.collect(ctx); err != nil {
		t.Fatal(err)
	}
	ready := f.assessmentEvent(t, contract, actor)
	if err = f.st.MarkCallerEvent(ctx, ready, actor, routingNow()); err != nil {
		t.Fatal(err)
	}
	if err = f.collector.collect(ctx); err != nil {
		t.Fatal(err)
	}
	if events, listErr := f.st.DesignEvents(ctx); listErr != nil || len(events) != 0 {
		t.Fatalf("an unchanged pass woke the Director again: %+v, %v", events, listErr)
	}
}
