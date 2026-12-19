package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/joshsymonds/orrery/internal/enginehost"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
)

// fulfillmentDesk is where a fulfillment assessment waits for the Design's working Director to answer it in its own
// conversation, instead of starting a verifier step. Only the private ordinary controller makes one. It holds nothing
// durable: an assessment left unanswered when its pass ends is withdrawn, nothing is credited, and the next pass asks
// again of the retained observation.
type fulfillmentDesk struct {
	mu sync.Mutex
	// changed is closed and replaced whenever a question or a collection changes.
	changed chan struct{}
	open    map[uint64]*deskAssessment
	seq     uint64
	passes  map[string]*deskPass
}

var _ enginehost.DirectorAssessments = (*fulfillmentDesk)(nil)

type deskAssessment struct {
	director, contract string
	question           enginehost.OutstandingAssessment
	answer             func(json.RawMessage) error
}

// deskPass is the collection of one contract's delivered combination. A read settles only once no pass collects and
// the last one settled the combination it asks about.
type deskPass struct {
	active   int
	settled  bool
	snapshot string
	gap      string
}

// collectionOutcome is how a pass ended. The zero value is a pass that requeued itself or was interrupted, which
// settles nothing.
type collectionOutcome struct {
	settled bool
	gap     string
}

func newFulfillmentDesk() *fulfillmentDesk {
	return &fulfillmentDesk{
		changed: make(chan struct{}),
		open:    make(map[uint64]*deskAssessment),
		passes:  make(map[string]*deskPass),
	}
}

// notify wakes every waiting reader. Callers hold mu.
func (d *fulfillmentDesk) notify() {
	close(d.changed)
	d.changed = make(chan struct{})
}

// combination is the delivered combination a snapshot names. Evidence committed during collection advances the
// suffix of a pinned snapshot, never its key.
func combination(snapshot string) string {
	key, _, _ := strings.Cut(snapshot, ".")
	return key
}

// look returns what is outstanding for director on contract, and whether the read can return now. A read returns once
// a question is addressed to it or collection of the snapshot's combination has settled. Otherwise wake closes at the
// next change.
func (d *fulfillmentDesk) look(director, contract, snapshot string) (enginehost.AssessmentPage, bool, <-chan struct{}) {
	d.mu.Lock()
	defer d.mu.Unlock()
	var page enginehost.AssessmentPage
	keys := make([]uint64, 0, len(d.open))
	for key, a := range d.open {
		if a.director == director && a.contract == contract {
			keys = append(keys, key)
		}
	}
	slices.Sort(keys)
	for _, key := range keys {
		page.Assessments = append(page.Assessments, d.open[key].question)
	}
	if len(page.Assessments) > 0 {
		return page, true, d.changed
	}
	pass := d.passes[contract]
	if pass == nil || pass.active > 0 || !pass.settled || combination(pass.snapshot) != combination(snapshot) {
		return page, false, d.changed
	}
	page.Gap = pass.gap
	return page, true, d.changed
}

// collecting marks one pass over contract. The returned function ends it with the snapshot it collected and how it
// ended. A nil desk marks nothing.
func (d *fulfillmentDesk) collecting(contract string) func(string, collectionOutcome) {
	if d == nil {
		return func(string, collectionOutcome) {}
	}
	d.mu.Lock()
	pass := d.passes[contract]
	if pass == nil {
		pass = new(deskPass)
		d.passes[contract] = pass
	}
	pass.active++
	pass.settled = false
	d.mu.Unlock()
	var once sync.Once
	return func(snapshot string, outcome collectionOutcome) {
		once.Do(func() {
			d.mu.Lock()
			defer d.mu.Unlock()
			pass.active--
			pass.settled, pass.snapshot, pass.gap = outcome.settled, snapshot, outcome.gap
			d.notify()
		})
	}
}

// post addresses one question to director. answer files a reply and refuses a malformed one. withdraw removes the
// question if it is still open.
func (d *fulfillmentDesk) post(
	director, contract string,
	question enginehost.OutstandingAssessment,
	answer func(json.RawMessage) error,
) (withdraw func()) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.seq++
	key := d.seq
	d.open[key] = &deskAssessment{director: director, contract: contract, question: question, answer: answer}
	d.notify()
	return func() {
		d.mu.Lock()
		defer d.mu.Unlock()
		if _, ok := d.open[key]; ok {
			delete(d.open, key)
			d.notify()
		}
	}
}

// Outstanding waits until a question is addressed to director or collection of snapshot's combination settles.
func (d *fulfillmentDesk) Outstanding(
	ctx context.Context, director, contract, snapshot string,
) (enginehost.AssessmentPage, error) {
	for {
		page, ready, wake := d.look(director, contract, snapshot)
		if ready {
			return page, nil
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
func (d *fulfillmentDesk) Answer(_ context.Context, director, contract, request string, raw json.RawMessage) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	for key, a := range d.open {
		if a.director != director || a.contract != contract || a.question.Request.GetId() != request {
			continue
		}
		if err := a.answer(raw); err != nil {
			return err
		}
		delete(d.open, key)
		d.notify()
		return nil
	}
	return fmt.Errorf("%w: no assessment %s is addressed to you on %s", proof.ErrNotFound, request, contract)
}

// ask poses one joint fulfillment assessment to the Design's working Director and waits for the answer it accepts.
// The model binds every identity, and checks the answer exactly as it checks a verifier's. Nothing is recorded here:
// the caller commits the decision and verdicts with the rest of the joint write, as it does a verifier's.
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
	withdraw := d.post(j.Request.GetActor(), contract, question, func(raw json.RawMessage) error {
		decision, verdicts, answerErr := m.AnswerAssessment(j, expectation, raw)
		if answerErr != nil {
			return answerErr
		}
		answered <- assessed{decision, verdicts}
		return nil
	})
	defer withdraw()
	select {
	case <-ctx.Done():
		return nil, nil, errors.Join(errors.New("the Director has not answered the fulfillment assessment"), ctx.Err())
	case a := <-answered:
		return a.decision, a.verdicts, nil
	}
}
