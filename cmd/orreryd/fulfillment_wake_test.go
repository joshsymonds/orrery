package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/enginehost"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

// End reviews through the real restart publication path. Other replies
// complete synchronously and notify the same interpreter relay.
type publishingJudge struct {
	*proofStepScript
	host        *sessionHost
	st          *store.Store
	interrupted map[string]bool
}

func (j *publishingJudge) Start(ctx context.Context, step enginehost.StepStart) (string, error) {
	id, err := j.proofStepScript.Start(ctx, step)
	if err != nil {
		return "", err
	}
	if j.interrupted == nil || !strings.Contains(step.Schema, `"assertion"`) {
		j.host.stepEpicWake(step.Epic)
		return id, nil
	}
	add := store.StepAdd{
		ID:       id,
		Epic:     step.Epic,
		Agent:    step.Role,
		ReadOnly: true,
		Prompt:   step.Prompt,
		Caller:   step.Caller,
	}
	if err = j.st.ApplyEngine(ctx, []store.EngineOp{add}, routingNow()); err != nil {
		return "", fmt.Errorf("add review: %w", err)
	}
	if err = j.host.steps.Reconcile(ctx); err != nil {
		return "", fmt.Errorf("interrupt review: %w", err)
	}
	j.interrupted[id] = true
	return id, nil
}

func (j *publishingJudge) Subscribe(ctx context.Context, ids []string) (*enginehost.StepSubscription, error) {
	if len(ids) == 1 && j.interrupted[ids[0]] {
		return j.host.steps.Subscribe(ctx, ids)
	}
	return j.proofStepScript.Subscribe(ctx, ids)
}

func TestFulfillmentWake(t *testing.T) {
	for _, interrupt := range []bool{true, false} {
		t.Run(fmt.Sprintf("interrupted=%t", interrupt), func(t *testing.T) {
			ctx := t.Context()
			f := newDeliveryCase(t, false, false)
			h := f.stages.host
			f.placement.sources = f.inputs("producer")
			f.ship(f.owner.ID, 1, "consumer")
			f.ship(f.peer, 1, "producer")
			f.takeWake(t)
			h.steps = enginehost.NewSteps(
				enginehost.StepsConfig{Store: f.st, Writer: remoteGrantWriter(t, f.st), EpicWake: h.stepEpicWake},
			)
			t.Cleanup(h.steps.Close)
			h.proofRuns.WakeChecks = h.flowWake.Wake
			j := &publishingJudge{proofStepScript: &proofStepScript{results: map[string]string{}}, host: h, st: f.st}
			if interrupt {
				j.interrupted = map[string]bool{}
			}
			f.useJudges(t, j)
			err := f.collector.collect(ctx, f.peer)
			if interrupt && (!errors.Is(err, proof.ErrUnavailable) || len(j.interrupted) != 2) ||
				!interrupt && err != nil {
				t.Fatalf("interrupted %d, collection: %v", len(j.interrupted), err)
			}
			if j.starts.assessment != 2 || f.placement.launches != 2 {
				t.Fatalf("starts %+v launches %d", j.starts, f.placement.launches)
			}
			select {
			case queued := <-f.collector.wake:
				t.Fatalf("judge ends scheduled another collection for %v", queued)
			default:
			}
			if interrupt {
				j.interrupted = nil
				if err := f.collector.collect(
					ctx,
					f.peer,
				); err != nil || j.starts.assessment != 4 ||
					f.placement.launches != 2 {
					t.Fatalf("external recovery: %v, starts %+v launches %d", err, j.starts, f.placement.launches)
				}
			}
		})
	}
}

// The evidence suffix moved after the delivery read but before the first
// registration. The same released combination still needs collection.
func TestFulfillmentRegistrationWake(t *testing.T) {
	ctx := t.Context()
	f := newDeliveryCase(t, false, false)
	f.placement.sources = f.inputs("producer")
	f.ship(f.owner.ID, 1, "consumer")
	f.ship(f.peer, 1, "producer")
	f.takeWake(t)
	d, err := f.st.Delivery(ctx, &v1.DeliveryGetRequest{Change: f.peer})
	if err != nil {
		t.Fatal(err)
	}
	key, _, _ := strings.Cut(d.Snapshot, ".")
	d.Snapshot = key + "." + strings.Repeat("0", 64)
	if err = f.collector.delivery(ctx, d, true); err != nil || f.placement.launches != 0 {
		t.Fatalf("obsolete registration generated a gap or ran work: %v, %d launches", err, f.placement.launches)
	}
	select {
	case ids := <-f.collector.wake:
		if !ids[f.peer] && !ids[f.owner.ID] {
			t.Fatalf("expected targeted wake, got %v", ids)
		}
	default:
		t.Fatal("missing collection for current snapshot")
	}
	if err = f.collector.collect(ctx, f.peer); err != nil || f.placement.launches != 2 {
		t.Fatalf("fresh collection: %v, %d launches", err, f.placement.launches)
	}
}

func (f *deliveryCase) takeWake(t *testing.T) map[string]bool {
	t.Helper()
	select {
	case wake := <-f.collector.wake:
		return wake
	default:
		t.Fatal("missing fulfillment wake")
		return nil
	}
}

func TestFulfillmentReplacementWake(t *testing.T) {
	f := newDeliveryCase(t, false, true)
	ctx := t.Context()
	m := f.placement
	m.sources = f.inputs("producer")
	f.ship(f.owner.ID, 1, "consumer")
	f.ship(f.peer, 1, "producer")
	drive := func(want int) {
		t.Helper()
		wake := f.takeWake(t)
		if err := f.collector.pass(ctx, wake); err != nil || m.launches != want {
			t.Fatalf("wake %v: %v, launches %d want %d", wake, err, m.launches, want)
		}
	}
	drive(4)
	// A replacement must not start another revalidation of siblings.
	// Otherwise a moving input on alternating claims can sustain a loop.
	m.changedChange, m.changedRequirement = f.peer, "R2"
	f.stages.host.fulfillmentWake.Wake([]string{f.peer})
	drive(4)
	m.changedRequirement = "R1"
	drive(5)
	select {
	case queued := <-f.collector.wake:
		t.Fatalf("replacement scheduled another pass: %v", queued)
	default:
	}
	// An independent signal still detects the second change.
	f.stages.host.fulfillmentWake.Wake([]string{f.peer})
	drive(5)
	drive(6)
}

// collect simulates a fresh signal, including a boot pass with no named Changes.
func (c *fulfillmentCollector) collect(ctx context.Context, changes ...string) error {
	wake := make(map[string]bool)
	for _, change := range changes {
		wake[change] = true
	}
	return c.pass(ctx, wake)
}

// Complete R2 first, so the regular R1,R2 sweep checks the borrower before
// it learns the producer needs replacement.
func TestFulfillmentBorrowerFirst(t *testing.T) {
	ctx := t.Context()
	f := newDeliveryCase(t, false, true)
	m := f.placement
	m.failAssertion = false
	m.sources = f.inputs("producer")
	f.reuseChecks()
	f.ship(f.owner.ID, 1, "consumer")
	f.ship(f.peer, 1, "producer")
	f.takeWake(t)
	d, err := f.st.Delivery(ctx, &v1.DeliveryGetRequest{Change: f.peer})
	if err != nil {
		t.Fatal(err)
	}
	actor, err := f.st.DesignConversation(ctx, d.Design)
	if err != nil {
		t.Fatal(err)
	}
	inputs, err := f.st.FulfillmentInputs(ctx, d, actor)
	if err != nil {
		t.Fatal(err)
	}
	var receivers []*fulfillmentReceiver
	for _, change := range d.Plan.Changes {
		group, err := f.collector.member(ctx, d, change.Id, actor, inputs)
		if err != nil {
			t.Fatal(err)
		}
		slices.Reverse(group)
		receivers = append(receivers, group...)
	}
	if err := f.collector.checkClaims(ctx, receivers, inputs, true); err != nil || m.launches != 2 {
		t.Fatalf("initial shared launches=%d: %v", m.launches, err)
	}
	before := f.interactionRuns(t, f.peer)
	if len(before) != 2 || before[0] != before[1] {
		t.Fatalf("expected one shared measurement: %v", before)
	}
	m.changedChange, m.changedRequirement = f.peer, "R2"
	f.stages.host.fulfillmentWake.Wake([]string{f.peer})
	for i, want := range []int{2, 3, 4} {
		wake := f.takeWake(t)
		if err := f.collector.pass(ctx, wake); err != nil || m.launches != want {
			t.Fatalf("pass %d, wake %v: %v, launches %d want %d", i, wake, err, m.launches, want)
		}
	}
	if ids := f.interactionRuns(t, f.peer); len(ids) != 2 || ids[0] == ids[1] || slices.Contains(ids, before[0]) {
		t.Fatalf("want both receivers replaced: %v", ids)
	}
	select {
	case queued := <-f.collector.wake:
		t.Fatalf("replacement scheduled another pass: %v", queued)
	default:
	}
}

// A dependency hold waits for a predecessor before starting a Change.
// A verifying delivery already has a shipped revision for every member.
func TestFulfillmentDependencyHold(t *testing.T) {
	ctx := t.Context()
	f := newDeliveryCase(t, false, false)
	f.placement.sources = f.inputs("producer")
	f.ship(f.owner.ID, 1, "consumer")
	f.ship(f.peer, 1, "producer")
	wake := f.takeWake(t)
	d, err := f.st.Delivery(ctx, &v1.DeliveryGetRequest{Change: f.peer})
	if err != nil || d.GetState() != store.PhaseVerifying {
		t.Fatalf("state %q: %v", d.GetState(), err)
	}
	for _, member := range d.Plan.Changes {
		err := f.st.StartHeldEpic(ctx, store.HeldEpic{ID: member.Id}, "base", "lift hold", routingNow())
		if !errors.Is(err, store.ErrNotHeld) {
			t.Fatalf("lift dependency hold on %s: %v", member.Id, err)
		}
	}
	if err := f.collector.pass(ctx, wake); err != nil || f.placement.launches != 2 {
		t.Fatalf("shipment wake: %v, launches %d", err, f.placement.launches)
	}
	select {
	case extra := <-f.collector.wake:
		t.Fatalf("unexpected wake %v", extra)
	default:
	}
}

// Reproduce the historical split write at the store boundary. A controller
// upgraded after the first append must resume just the missing verdict.
type unavailableVerdicts struct{ *store.Store }

func (l unavailableVerdicts) AppendAuthorizedProofs(
	ctx context.Context, access proof.Access, in proof.Append,
) (proof.Receipt, error) {
	for i, rec := range in.Records {
		if rec.GetRequest().GetReview() != nil {
			if i == 0 || in.Records[0].GetRequest().GetApplicability() == nil {
				return proof.Receipt{}, errors.New("expected the complete joint assessment")
			}
			in.Records = in.Records[:i]
			if _, err := l.Store.AppendAuthorizedProofs(ctx, access, in); err != nil {
				return proof.Receipt{}, fmt.Errorf("commit legacy application: %w", err)
			}
			return proof.Receipt{}, proof.ErrUnavailable
		}
	}
	return l.Store.AppendAuthorizedProofs(ctx, access, in)
}

func TestFulfillmentResumeMissingVerdicts(t *testing.T) {
	t.Parallel()
	f := newDeliveryCase(t, false, false)
	f.placement.sources = f.inputs("producer")
	f.ship(f.owner.ID, 1, "consumer")
	f.ship(f.peer, 1, "producer")
	f.takeWake(t)
	runs := f.stages.host.proofRuns
	runs.Ledger = unavailableVerdicts{f.st}
	first := &proofStepScript{results: map[string]string{}}
	f.useJudges(t, first)
	if err := f.collector.collect(t.Context(), f.peer); !errors.Is(err, proof.ErrUnavailable) ||
		first.starts != (proofStepCounts{selection: 2, assessment: 2}) || f.placement.launches != 2 {
		t.Fatalf("interrupted: %v, starts %+v launches %d", err, first.starts, f.placement.launches)
	}
	runs.Ledger = f.st
	next := &proofStepScript{results: map[string]string{}}
	f.useJudges(t, next)
	if err := f.collector.collect(t.Context(), f.peer); err != nil ||
		next.starts != (proofStepCounts{review: 2}) || f.placement.launches != 2 {
		t.Fatalf("recovered: %v, starts %+v launches %d", err, next.starts, f.placement.launches)
	}
}

// Fail immediately before storage or after PostgreSQL has committed but
// before the controller can record progress. Both answers must be visible
// together and remain independently addressable on retry.
type interruptAssessment struct {
	*store.Store
	after  bool
	writes atomic.Int32
}

func (l *interruptAssessment) AppendAuthorizedProofs(
	ctx context.Context, access proof.Access, in proof.Append,
) (proof.Receipt, error) {
	var applied, reviewed *proof.Record
	for _, rec := range in.Records {
		switch {
		case rec.GetResult().GetApplicability() != nil:
			applied = rec
		case rec.GetResult().GetReview() != nil:
			reviewed = rec
		}
	}
	if reviewed == nil {
		return l.Store.AppendAuthorizedProofs(ctx, access, in)
	}
	if applied == nil || applied.Id+"/review" != reviewed.RequestId {
		return proof.Receipt{}, errors.New("review filed without its application")
	}
	l.writes.Add(1)
	if l.after {
		if _, err := l.Store.AppendAuthorizedProofs(ctx, access, in); err != nil {
			return proof.Receipt{}, err
		}
	}
	for _, want := range []*proof.Record{applied, reviewed} {
		got, err := l.Store.ProofDelivery(ctx, proof.RunAuthority{Access: access}, in.Scope.Change, want.RequestId)
		if l.after && (err != nil || !proto.Equal(got, want)) || !l.after && !errors.Is(err, sql.ErrNoRows) {
			return proof.Receipt{}, fmt.Errorf(
				"wrong receipt for %s after commit %t: got %s, error %w",
				want.RequestId,
				l.after,
				got.GetId(),
				err,
			)
		}
	}
	return proof.Receipt{}, proof.ErrUnavailable
}

func TestFulfillmentAssessmentCommit(t *testing.T) {
	t.Parallel()
	for _, after := range []bool{false, true} {
		t.Run(fmt.Sprintf("after=%t", after), func(t *testing.T) {
			t.Parallel()
			f := newDeliveryCase(t, false, false)
			f.placement.sources = f.inputs("producer")
			f.ship(f.owner.ID, 1, "consumer")
			f.ship(f.peer, 1, "producer")
			f.takeWake(t)
			runs := f.stages.host.proofRuns
			probe := &interruptAssessment{Store: f.st, after: after}
			runs.Ledger = probe
			first := &proofStepScript{results: map[string]string{}}
			f.useJudges(t, first)
			if err := f.collector.collect(
				t.Context(),
				f.peer,
			); !errors.Is(err, proof.ErrUnavailable) || probe.writes.Load() != 2 ||
				first.starts != (proofStepCounts{selection: 2, assessment: 2}) ||
				f.placement.launches != 2 {
				t.Fatalf(
					"interrupted: %v, writes %d starts %+v launches %d",
					err,
					probe.writes.Load(),
					first.starts,
					f.placement.launches,
				)
			}
			runs.Ledger = f.st
			next := &proofStepScript{results: map[string]string{}}
			f.useJudges(t, next)
			var want proofStepCounts
			if !after {
				want.assessment = 2
			}
			if err := f.collector.collect(
				t.Context(),
				f.peer,
			); err != nil || next.starts != want ||
				f.placement.launches != 2 {
				t.Fatalf(
					"recovered: %v, starts %+v, want %+v, launches %d",
					err,
					next.starts,
					want,
					f.placement.launches,
				)
			}
		})
	}
}

// Simulate the ownership store reporting a detach while the verifier is
// answering. The real proof ledger would still accept the stale answer,
// so the test can observe a missed ownership refresh directly.
type detachedRefusal struct {
	proof.OwnershipStore
	*fixtureJudge
	request atomic.Pointer[proof.Record]
	auth    atomic.Pointer[proof.RunAuthority]
}

func (d *detachedRefusal) AssessProof(
	ctx context.Context,
	j proof.Judgment,
	exp *proof.Record,
) (*proof.Record, *v1.ProofRecord_Verdicts, error) {
	answer, pair, err := d.fixtureJudge.AssessProof(ctx, j, exp)
	if err == nil && d.request.CompareAndSwap(nil, j.Request) {
		missing := v1.ProofRecord_OUTCOME_MISSING
		answer.State = missing
		answer.GetDecision().GetApplicability().Applicable = missing
		answer.Uncertainties = []string{"coverage unknown"}
		return answer, nil, nil
	}
	return answer, pair, err
}

func (d *detachedRefusal) RecoverableRun(
	ctx context.Context,
	a proof.RunAuthority,
	f proof.Fence,
) (proof.RunWork, error) {
	w, err := d.OwnershipStore.RecoverableRun(ctx, a, f)
	if req := d.request.Load(); req != nil && err == nil {
		w.Owners = slices.DeleteFunc(w.Owners, func(o proof.Ownership) bool {
			if proto.Equal(o.Receiver, req.GetRequest().Receiver) {
				d.auth.Store(&a)
				return true
			}
			return false
		})
	}
	return w, err
}

func TestFulfillmentDropsDetachedRefusal(t *testing.T) {
	t.Parallel()
	f := newDeliveryCase(t, false, false)
	f.placement.sources = f.inputs("producer")
	f.ship(f.owner.ID, 1, "consumer")
	f.ship(f.peer, 1, "producer")
	f.takeWake(t)
	svc := &f.stages.host.proofRuns.Services
	script := &proofStepScript{results: map[string]string{}}
	d := &detachedRefusal{OwnershipStore: svc.Ownership, fixtureJudge: &fixtureJudge{f, script}}
	app, ok := svc.Application.(enginehost.ProofApplicability)
	if !ok {
		t.Fatalf("expected production applicability, got %T", svc.Application)
	}
	app.Model = d
	svc.Ownership, svc.Model, svc.Application = d, d, app
	err := f.collector.collect(t.Context(), f.peer)
	req, auth := d.request.Load(), d.auth.Load()
	if req == nil || auth == nil || script.starts.assessment != 2 {
		t.Fatalf("detached %t, starts %+v, collect %v", auth != nil, script.starts, err)
	}
	got, readErr := f.st.ProofDelivery(t.Context(), *auth, req.Scope.Change, req.Id)
	if !errors.Is(readErr, sql.ErrNoRows) {
		t.Fatalf("detached refusal filed as %q: %v (collect %v)", got.GetId(), readErr, err)
	}
}
