package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/joshsymonds/orrery/internal/enginehost"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

// fulfillmentDesk is where a fulfillment assessment waits for the Design's working Director to answer it in its own
// conversation. The desk withdraws unanswered assessments when the pass ends. The next pass asks again about
// the retained observation without crediting the unanswered assessment.
//
// A read in progress looks again after every change, so a question posted while the Director reads needs nothing more.
// A question no read can return, because none is in progress or the one in progress leaves without it, gets a durable
// wake outside a read. A read that returns the question marks that wake finished, so a wake raised while the Director
// is in its turn, between one answer and its next read, is never sent.
//
// A waiting question checks it is still current when the delivery may have moved or its Director may have been
// replaced. One that outlived its combination or its Director is withdrawn with errAssessmentStale, and the collector
// collects the delivery again from a fresh read.
type fulfillmentDesk struct {
	mu sync.Mutex
	// changed is closed and replaced whenever a question or a collection changes.
	changed chan struct{}
	// recheck is closed and replaced whenever a waiting question should check it is still current: on Refresh, when a
	// wake finds the combination moved, and when the Design's working Director reads while questions wait on another.
	recheck chan struct{}
	open    map[uint64]*deskAssessment
	seq     uint64
	passes  map[string]*deskPass
	// present counts the reads in progress by each Director on each contract.
	present map[deskReader]int
	// booted is set once the collector's first pass has queued every delivery it found collecting. After it, a read of
	// a contract no collection has queued or recorded is told none is running.
	booted bool
	logger *slog.Logger
	notice deskNotice
	now    func() time.Time
}

var _ enginehost.DirectorAssessments = (*fulfillmentDesk)(nil)

// errAssessmentStale withdraws a question that outlived what it asked: the delivery no longer verifies the combination
// it was asked of, or its Director is no longer the Design's working conversation. The pass collects again.
var errAssessmentStale = fmt.Errorf("assessment withdrawn: %w", proof.ErrStale)

// deskNotice reaches the Director outside a read, and reads what a waiting question checks. *store.Store satisfies it.
type deskNotice interface {
	// FulfillmentAssessments raises a new durable wake for the Director of delivery and returns its event, or "" when
	// the combination has moved.
	FulfillmentAssessments(ctx context.Context, delivery *v1.DeliveryRecord, at time.Time) (string, error)
	// FulfillmentServed records which questions this Director received and finishes their wake.
	FulfillmentServed(
		ctx context.Context,
		delivery *v1.DeliveryRecord,
		director string,
		requests []string,
		at time.Time,
	) error
	CloseFulfillmentAssessment(ctx context.Context, director, request string) error
	// MarkCallerEvent records event finished for session, so it is not sent.
	MarkCallerEvent(ctx context.Context, event, session string, at time.Time) error
	// Delivery reads a delivery as it is now.
	Delivery(ctx context.Context, req *v1.DeliveryGetRequest) (*v1.DeliveryRecord, error)
	// DesignConversation returns the Design's working conversation.
	DesignConversation(ctx context.Context, design string) (string, error)
}

type deskReader struct{ director, contract string }

type deskAssessment struct {
	director, contract string
	question           enginehost.OutstandingAssessment
	answer             func(json.RawMessage) error
	// served is set once a read has returned the question.
	served bool
	// wake is the event of the durable wake raised for the question, until a read returns it.
	wake string
}

// deskPass is the collection of one contract's delivered combination. A read settles only once no pass collects or is
// queued and the last one settled the combination it asks about.
type deskPass struct {
	active   int
	queued   int
	settled  bool
	snapshot string
	gap      string
	// delivery is the combination the latest pass collects, which a wake outside a read names.
	delivery *v1.DeliveryRecord
	// waking is non-nil while the store writes a wake for this contract.
	waking chan struct{}
	// ready is the settlement event a read finishes. A new question invalidates it.
	ready string
}

// collectionOutcome is how a pass ended. The zero value is a pass that requeued itself or was interrupted, which
// settles nothing.
type collectionOutcome struct {
	settled bool
	gap     string
	event   string
}

// deskCollection is one pass's mark on the desk.
type deskCollection struct {
	desk *fulfillmentDesk
	pass *deskPass
	once sync.Once
}

func newFulfillmentDesk(notice deskNotice, now func() time.Time) *fulfillmentDesk {
	return &fulfillmentDesk{
		changed: make(chan struct{}),
		recheck: make(chan struct{}),
		open:    make(map[uint64]*deskAssessment),
		passes:  make(map[string]*deskPass),
		present: make(map[deskReader]int),
		notice:  notice,
		now:     now,
	}
}

// notify wakes every waiting reader. Callers hold mu.
func (d *fulfillmentDesk) notify() {
	close(d.changed)
	d.changed = make(chan struct{})
}

// stir tells every waiting question to check it is still current. Callers hold mu.
func (d *fulfillmentDesk) stir() {
	close(d.recheck)
	d.recheck = make(chan struct{})
}

// stirred returns the channel the next stir closes.
func (d *fulfillmentDesk) stirred() <-chan struct{} {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.recheck
}

// Refresh wakes every waiting reader to read its delivered combination again, and every waiting question to check it
// is still current.
func (d *fulfillmentDesk) Refresh() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.notify()
	d.stir()
}

// boot records that the collector's first pass has queued every delivery it found collecting.
func (d *fulfillmentDesk) boot() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.booted = true
	d.notify()
}

// passOf returns the record of contract's collection, making it. Callers hold mu.
func (d *fulfillmentDesk) passOf(contract string) *deskPass {
	pass := d.passes[contract]
	if pass == nil {
		pass = new(deskPass)
		d.passes[contract] = pass
	}
	return pass
}

// combination is the delivered combination a snapshot names. Evidence committed during collection advances the
// suffix of a pinned snapshot, never its key.
func combination(snapshot string) string {
	key, _, _ := strings.Cut(snapshot, ".")
	return key
}

// Capture the event with its page so a later collection cannot be marked by an earlier read.
type deskPage struct {
	enginehost.AssessmentPage
	event string
}

// look returns what is outstanding for director on contract, and whether the read can return now. A read returns once
// a question is addressed to it, once collection of the snapshot's combination has settled, or once the boot pass has
// passed with no collection of contract queued or recorded. Otherwise wake closes at the next change.
func (d *fulfillmentDesk) look(director, contract, snapshot string) (deskPage, bool, <-chan struct{}) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.waitsOnAnother(director, contract) {
		d.stir()
	}
	var page deskPage
	for _, key := range d.addressed(director, contract) {
		page.Assessments = append(page.Assessments, d.open[key].question)
	}
	if len(page.Assessments) > 0 {
		return page, true, d.changed
	}
	pass := d.passes[contract]
	if pass == nil {
		page.Idle = d.booted
		return page, d.booted, d.changed
	}
	if pass.active > 0 || pass.queued > 0 || !pass.settled || combination(pass.snapshot) != combination(snapshot) {
		return page, false, d.changed
	}
	page.Gap = pass.gap
	page.event = pass.ready
	return page, true, d.changed
}

// addressed returns the keys of the open questions to director on contract, in the order they were posted. Callers
// hold mu.
func (d *fulfillmentDesk) addressed(director, contract string) []uint64 {
	keys := make([]uint64, 0, len(d.open))
	for key, a := range d.open {
		if a.director == director && a.contract == contract {
			keys = append(keys, key)
		}
	}
	slices.Sort(keys)
	return keys
}

// waitsOnAnother reports whether a question on contract is addressed to a Director other than director. Only the
// Design's working Director reads, so such a question may wait on a replaced conversation and should check. Callers
// hold mu.
func (d *fulfillmentDesk) waitsOnAnother(director, contract string) bool {
	for _, a := range d.open {
		if a.contract == contract && a.director != director {
			return true
		}
	}
	return false
}

// expect queues a collection of contract that has not begun, so a read waits for it rather than hearing none is
// running. The returned function ends the expectation.
func (d *fulfillmentDesk) expect(contract string) func() {
	d.mu.Lock()
	pass := d.passOf(contract)
	pass.queued++
	d.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			d.mu.Lock()
			defer d.mu.Unlock()
			pass.queued--
			d.notify()
		})
	}
}

// collecting marks one pass over delivery's combination.
func (d *fulfillmentDesk) collecting(delivery *v1.DeliveryRecord) *deskCollection {
	d.mu.Lock()
	defer d.mu.Unlock()
	pass := d.passOf(delivery.GetContract())
	pass.active++
	pass.settled = false
	if combination(pass.snapshot) != combination(delivery.GetSnapshot()) {
		pass.ready = ""
	}
	pass.delivery = delivery
	return &deskCollection{desk: d, pass: pass}
}

// A fresh settlement needs a wake if no read can carry it, including the first pass after restart.
// Repeating a settled pass with no new questions keeps its existing event.
func (c *deskCollection) unreadBy(director string) string {
	c.desk.mu.Lock()
	defer c.desk.mu.Unlock()
	if c.pass.ready != "" || c.desk.present[deskReader{director, c.pass.delivery.GetContract()}] > 0 {
		return ""
	}
	return director
}

// end ends the pass with the snapshot it collected and how it ended. Only the first call counts.
func (c *deskCollection) end(snapshot string, outcome collectionOutcome) {
	c.once.Do(func() {
		c.desk.mu.Lock()
		defer c.desk.mu.Unlock()
		c.pass.active--
		c.pass.ready = outcome.event
		c.pass.settled, c.pass.snapshot, c.pass.gap = outcome.settled, snapshot, outcome.gap
		c.desk.notify()
	})
}

// post addresses one question to director. answer files a reply and refuses a malformed one. withdraw removes the
// question if it is still open.
func (d *fulfillmentDesk) post(
	ctx context.Context,
	director, contract string,
	question enginehost.OutstandingAssessment,
	answer func(json.RawMessage) error,
) (withdraw func()) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.seq++
	key := d.seq
	d.open[key] = &deskAssessment{director: director, contract: contract, question: question, answer: answer}
	d.passOf(contract).ready = ""
	d.notify()
	return func() {
		d.lockAfterWake(contract)
		defer d.mu.Unlock()
		if _, ok := d.open[key]; ok {
			d.remove(ctx, key)
		}
	}
}

// remove closes a question on answer or withdrawal. Clear its pending work before returning
// to the Director, without holding up readers of unrelated contracts. Callers hold mu.
func (d *fulfillmentDesk) remove(ctx context.Context, key uint64) {
	a := d.open[key]
	delete(d.open, key)
	d.notify()
	if !a.served {
		return
	}
	pass := d.passes[a.contract]
	request := a.question.Request.GetId()
	err := d.writeAttention(pass, func() error {
		return d.notice.CloseFulfillmentAssessment(context.WithoutCancel(ctx), a.director, request)
	})
	if err != nil && d.logger != nil {
		d.logger.ErrorContext(ctx, "close fulfillment assessment", "request", request, "error", err)
	}
}

// lockAfterWake takes mu once any wake for contract has finished. Until the event is known, no read
// can return its questions, no answer or withdrawal can remove them, and no second summon can cover them.
func (d *fulfillmentDesk) lockAfterWake(contract string) {
	d.mu.Lock()
	pass := d.passes[contract]
	for pass != nil && pass.waking != nil {
		done := pass.waking
		d.mu.Unlock()
		<-done
		d.mu.Lock()
	}
}

// writeAttention releases mu during a store write. Other contracts can proceed, while this
// contract's reads, answers and withdrawals wait until the caller publishes the result under mu.
func (d *fulfillmentDesk) writeAttention(pass *deskPass, write func() error) error {
	pass.waking = make(chan struct{})
	d.mu.Unlock()
	defer func() {
		d.mu.Lock()
		close(pass.waking)
		pass.waking = nil
	}()
	return write()
}

// summon raises one durable wake for director's questions on contract that no read has returned and no wake covers,
// unless a read by director is in progress to return them. When the combination has moved it raises nothing, tells every
// waiting question to check, and returns errAssessmentStale.
func (d *fulfillmentDesk) summon(ctx context.Context, director, contract string) error {
	d.lockAfterWake(contract)
	defer d.mu.Unlock()
	if d.present[deskReader{director, contract}] > 0 {
		return nil
	}
	var owed []*deskAssessment
	for _, key := range d.addressed(director, contract) {
		if a := d.open[key]; !a.served && a.wake == "" {
			owed = append(owed, a)
		}
	}
	if len(owed) == 0 {
		return nil
	}
	pass := d.passes[contract]
	if pass == nil || pass.delivery == nil || d.notice == nil {
		return fmt.Errorf(
			"%w: no delivered combination of %s to wake the Director about",
			proof.ErrUnavailable,
			contract,
		)
	}
	delivery := pass.delivery
	var event string
	err := d.writeAttention(pass, func() error {
		var writeErr error
		event, writeErr = d.notice.FulfillmentAssessments(ctx, delivery, d.now())
		if writeErr != nil {
			return fmt.Errorf("write assessment notice: %w", writeErr)
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("wake the Director for its assessments: %w", err)
	}
	if event == "" {
		d.stir()
		return fmt.Errorf("delivery %s moved before its Director was woken: %w", contract, errAssessmentStale)
	}
	for _, a := range owed {
		a.wake = event
	}
	return nil
}

// enter counts a read by director on contract in progress.
func (d *fulfillmentDesk) enter(reader deskReader) {
	d.lockAfterWake(reader.contract)
	defer d.mu.Unlock()
	d.present[reader]++
}

// leave ends a read in progress. When it was the last by its Director on the contract, any question it did not return
// is summoned outside a read. A question whose combination moved is withdrawn by its own check, not by the read, which
// returned what it found.
func (d *fulfillmentDesk) leave(ctx context.Context, reader deskReader) error {
	d.mu.Lock()
	d.present[reader]--
	last := d.present[reader] == 0
	if last {
		delete(d.present, reader)
	}
	d.mu.Unlock()
	if !last {
		return nil
	}
	err := d.summon(context.WithoutCancel(ctx), reader.director, reader.contract)
	if errors.Is(err, errAssessmentStale) {
		return nil
	}
	return err
}

// serve records exactly the page read. An answer or withdrawal on this contract waits until
// the served requests are recorded. Other contracts can still read and answer during the write.
func (d *fulfillmentDesk) serve(ctx context.Context, reader deskReader, page deskPage) error {
	if page.event != "" {
		if err := d.notice.MarkCallerEvent(ctx, page.event, reader.director, d.now()); err != nil {
			return fmt.Errorf("finish settlement wake %s: %w", page.event, err)
		}
	}
	if len(page.Assessments) == 0 {
		return nil
	}
	d.lockAfterWake(reader.contract)
	defer d.mu.Unlock()
	var served []*deskAssessment
	var requests []string
	for _, key := range d.addressed(reader.director, reader.contract) {
		a := d.open[key]
		for _, item := range page.Assessments {
			if item.Request == a.question.Request {
				served = append(served, a)
				requests = append(requests, item.Request.GetId())
			}
		}
	}
	if len(requests) == 0 {
		return nil
	}
	pass := d.passes[reader.contract]
	delivery := pass.delivery
	err := d.writeAttention(pass, func() error {
		return d.notice.FulfillmentServed(ctx, delivery, reader.director, requests, d.now())
	})
	if err != nil {
		return fmt.Errorf("serve assessments on %s: %w", reader.contract, err)
	}
	for _, a := range served {
		a.served, a.wake = true, ""
	}
	return nil
}

// Outstanding waits until a question is addressed to director on contract, until collection of the combination current
// names settles, until no collection is running, or until current reports the delivery no longer verifies. It reads
// current again at each change it waits through.
func (d *fulfillmentDesk) Outstanding(
	ctx context.Context, director, contract string, current enginehost.Combination,
) (page enginehost.AssessmentPage, err error) {
	reader := deskReader{director, contract}
	d.enter(reader)
	defer func() {
		if leaveErr := d.leave(ctx, reader); leaveErr != nil {
			err = errors.Join(err, leaveErr)
		}
	}()
	for {
		snapshot, verifying, readErr := current(ctx)
		if readErr != nil {
			return enginehost.AssessmentPage{}, fmt.Errorf("read the delivered combination: %w", readErr)
		}
		if !verifying {
			return enginehost.AssessmentPage{Closed: true}, nil
		}
		found, ready, wake := d.look(director, contract, snapshot)
		if ready {
			if serveErr := d.serve(ctx, reader, found); serveErr != nil {
				return enginehost.AssessmentPage{}, serveErr
			}
			return found.AssessmentPage, nil
		}
		select {
		case <-ctx.Done():
			return enginehost.AssessmentPage{}, fmt.Errorf("wait for assessments: %w", ctx.Err())
		case <-wake:
		}
	}
}

// Answer files director's reply to request. The question closes only when its assessment accepts the reply. The
// filing runs under the desk's lock, so a second reply to the same question waits and then finds it closed.
func (d *fulfillmentDesk) Answer(ctx context.Context, director, contract, request string, raw json.RawMessage) error {
	d.lockAfterWake(contract)
	defer d.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("answer canceled: %w", err)
	}
	for key, a := range d.open {
		if a.director != director || a.contract != contract || a.question.Request.GetId() != request {
			continue
		}
		if err := a.answer(raw); err != nil {
			return err
		}
		d.remove(ctx, key)
		return nil
	}
	return fmt.Errorf("%w: no assessment %s is addressed to you on %s", proof.ErrNotFound, request, contract)
}

// ask poses one joint fulfillment assessment to the Design's working Director and waits for the answer it accepts.
// When no read of the Director's is in progress to return the question, the Director is woken for it. The model binds
// every identity, and checks the answer exactly as it checks a verifier's. Nothing is recorded here: the caller commits
// the decision and verdicts with the rest of the joint write, as it does a verifier's. Each time the desk is stirred the
// question checks it is still current, and a stale one is withdrawn with errAssessmentStale.
func (d *fulfillmentDesk) ask(
	ctx context.Context,
	m enginehost.ProofModel,
	j proof.Judgment,
	expectation *proof.Record,
) (*proof.Record, *v1.ProofRecord_Verdicts, error) {
	contract := j.Request.GetScope().GetEffective().GetContract()
	if contract == "" {
		return nil, nil, fmt.Errorf("%w: a fulfillment assessment names no contract", proof.ErrInvalid)
	}
	question, err := m.PrepareAssessment(ctx, j, expectation)
	if err != nil {
		return nil, nil, fmt.Errorf("prepare the Director's assessment: %w", err)
	}
	type assessed struct {
		decision *proof.Record
		verdicts *v1.ProofRecord_Verdicts
	}
	answered := make(chan assessed, 1)
	director := j.Request.GetActor()
	stirred := d.stirred()
	withdraw := d.post(ctx, director, contract, question, func(raw json.RawMessage) error {
		if closed := ctx.Err(); closed != nil {
			return fmt.Errorf("assessment withdrawn: %w", closed)
		}
		decision, verdicts, answerErr := m.AnswerAssessment(j, expectation, raw)
		if answerErr != nil {
			return fmt.Errorf("answer assessment: %w", answerErr)
		}
		answered <- assessed{decision, verdicts}
		return nil
	})
	waitErr := d.summon(ctx, director, contract)
	for waitErr == nil {
		select {
		case a := <-answered:
			return a.decision, a.verdicts, nil
		case <-ctx.Done():
			waitErr = fmt.Errorf("wait for the Director's assessment: %w", ctx.Err())
		case <-stirred:
			stirred = d.stirred()
			waitErr = d.withdrawal(ctx, director, j.Request)
		}
	}
	// Withdraw under the same lock as Answer. An accepted reply survives shutdown, but a
	// check that found the Director or combination stale also invalidates a reply filed during it.
	withdraw()
	if errors.Is(waitErr, errAssessmentStale) {
		return nil, nil, waitErr
	}
	select {
	case a := <-answered:
		return a.decision, a.verdicts, nil
	default:
		return nil, nil, waitErr
	}
}

// A failed read is no evidence of a changed delivery. Leave the question
// open until a later refresh, a live authorized answer or cancellation.
func (d *fulfillmentDesk) withdrawal(ctx context.Context, director string, request *proof.Record) error {
	err := d.current(ctx, director, request)
	if err == nil || errors.Is(err, errAssessmentStale) || ctx.Err() != nil {
		return err
	}
	if d.logger != nil {
		d.logger.WarnContext(ctx, "recheck fulfillment assessment", "request", request.GetId(), "error", err)
	}
	return nil
}

// current checks a waiting question against the delivery and Design as they are now. It returns errAssessmentStale
// when the delivery no longer verifies the combination request was asked of, or director is no longer the Design's
// working conversation, the only one that may answer.
func (d *fulfillmentDesk) current(ctx context.Context, director string, request *proof.Record) error {
	if d.notice == nil {
		return fmt.Errorf("%w: no store to check the Director's assessment against", proof.ErrUnavailable)
	}
	scope := request.GetScope()
	asked := scope.GetEffective()
	delivery, err := d.notice.Delivery(ctx, &v1.DeliveryGetRequest{Contract: asked.GetContract()})
	if err != nil {
		return fmt.Errorf("read the delivery the Director's assessment asks of: %w", err)
	}
	if delivery.GetState() != store.PhaseVerifying || delivery.GetVersion() != asked.GetVersion() ||
		delivery.GetPlan().GetRevision() != asked.GetPlan() ||
		combination(delivery.GetSnapshot()) != combination(scope.GetDeliverySnapshot()) {
		return fmt.Errorf("delivery %s no longer verifies the combination asked of: %w", asked.GetContract(),
			errAssessmentStale)
	}
	working, err := d.notice.DesignConversation(ctx, delivery.GetDesign())
	if err != nil {
		return fmt.Errorf("read the working Director of %s: %w", asked.GetContract(), err)
	}
	if working != director {
		return fmt.Errorf("%s no longer works the Design of %s: %w", director, asked.GetContract(),
			errAssessmentStale)
	}
	return nil
}
