package enginehost

import (
	"context"
	"errors"
	"slices"
	"testing"

	ft "github.com/joshsymonds/orrery/internal/fleettransport"
)

// handoffTransport records each run the managed transport receives, then forwards it to the real executor.
type handoffTransport struct {
	FleetTransport
	runs []FleetRun
}

// bindReviewed forwards the verified return's binding to the real executor, which holds the reviewed ports.
func (h *handoffTransport) bindReviewed(ctx context.Context, sel ReviewedSelector, imported ReviewedImported) error {
	binder, ok := h.FleetTransport.(reviewedBinder)
	if !ok {
		return ErrReviewedAuthority
	}
	return binder.bindReviewed(ctx, sel, imported)
}

func (h *handoffTransport) Run(ctx context.Context, run FleetRun) (ft.Committed, error) {
	h.runs = append(h.runs, run)
	return h.FleetTransport.Run(ctx, run)
}

// handoffSelector is the selector of a managed physical proof: its generation is the proof's generation.
func handoffSelector(x *dispatchFixture) ReviewedSelector {
	sel := reviewedSelectorFor(x)
	sel.Identity.Generation = checkpointGeneration
	return sel
}

// handoffRun is one managed physical proof run through a real gate course.
type handoffRun struct {
	g         *physFenceGate
	durable   *checkpointStore
	check     *physicalCheck
	transport *handoffTransport
	err       error
}

// reviewedProofRun runs a managed physical proof whose gate is given claim. Resolve hands the course resolved as the source
// of the occurrence, as the production workAuthority does once it has reopened the selector. A nil resolved selector is an
// occurrence with no reviewed authority. A nil claim is a gate with no selector at all.
func reviewedProofRun(
	t *testing.T, x *dispatchFixture, l *reviewedLedger, resolved, claim *ReviewedSelector,
) handoffRun {
	t.Helper()
	x.dispatch.ports.Reviewed = l.ports()
	castTo[*dispatchWork](t, x.dispatch.ports.Work).source.reviewed = resolved
	// The attempt's committed result is replayed to the observer, as the managed control does, so a run that finishes is judged.
	use := x.work.Reservation.Use
	x.observe = func(ctx context.Context, o ft.Observer) error {
		if err := x.ReplayResult(ctx, transportKey(use.Attempt), o); err != nil {
			return err
		}
		return o.Pulse(ctx, x.committed.Fence, x.committed.Receipt.Readings)
	}
	l.instrument(x)
	durable := &checkpointStore{x: x}
	check := checkpointCheck(durable)
	check.spec.exchange = &projectExchange{}
	g := newPhysFenceGate(t, x, check)
	durable.g = g
	g.run.reviewed = claim
	transport := &handoffTransport{FleetTransport: x.dispatch}
	ingress, _ := physFenceIngress(x, transport)
	l.reset()
	_, err := runGrantedGate(t.Context(), ingress, g.req, g.run)
	return handoffRun{g: g, durable: durable, check: check, transport: transport, err: err}
}

// TestReviewedHandoff carries the selector Resolve reopened to the checkpoint, the invocation the transport runs and the
// physical check's managed return. Anything else the gate was given is refused before the placement is bound or anything starts.
func TestReviewedHandoff(t *testing.T) {
	t.Run("reopened-selector-carried-to-checkpoint-and-dispatch", func(t *testing.T) {
		x := newDispatchFixture(t)
		l := newReviewedLedger()
		resolved := authorize(t, x, l, handoffSelector(x))
		claim := handoffSelector(x)
		r := reviewedProofRun(t, x, l, resolved, &claim)
		use := x.work.Reservation.Use
		if r.err != nil || len(r.durable.bound) != 1 || !sameFence(r.durable.bound[0].Fence, use.Attempt) ||
			r.durable.startsAtBind[0] != 0 || r.durable.startedAtBind[0] != 0 || x.starts != 1 || r.g.started != 1 ||
			!slices.Equal(l.order(), []string{"checkpoint", "start", "execute"}) || len(r.transport.runs) != 1 {
			t.Fatalf("handoff: err=%v bound=%d starts=%d started=%d order=%v runs=%d",
				r.err, len(r.durable.bound), x.starts, r.g.started, l.order(), len(r.transport.runs))
		}
		if got := r.transport.runs[0].Invocation.reviewed; got == nil || !got.authorized() ||
			got.Identity != resolved.Identity {
			t.Fatalf("transport invocation carries %+v, want the reopened selector", got)
		}
		if got := r.check.spec.reviewed; got == nil || !got.authorized() || got.Identity != resolved.Identity {
			t.Fatalf("physical check carries %+v, want the reopened selector", got)
		}
	})

	negatives := []struct {
		name     string
		want     error
		resolved func(x *dispatchFixture, sel ReviewedSelector) *ReviewedSelector
		claim    func(x *dispatchFixture) *ReviewedSelector
	}{
		{
			name:     "absent-resolved-selector-refused",
			want:     ErrReviewedAuthority,
			resolved: func(*dispatchFixture, ReviewedSelector) *ReviewedSelector { return nil },
			claim:    func(x *dispatchFixture) *ReviewedSelector { sel := handoffSelector(x); return &sel },
		},
		{
			name: "unapproved-resolved-selector-refused",
			want: ErrReviewedAuthority,
			resolved: func(_ *dispatchFixture, sel ReviewedSelector) *ReviewedSelector {
				// The same identity with no reopened reservation: a selector Open never authorized.
				sel.reservation = nil
				return &sel
			},
			claim: func(x *dispatchFixture) *ReviewedSelector { sel := handoffSelector(x); return &sel },
		},
		{
			name: "substituted-argv-refused-before-bind",
			want: ErrReviewedSubstitution,
			resolved: func(_ *dispatchFixture, sel ReviewedSelector) *ReviewedSelector {
				sel.Launch.Argv = []string{"other"}
				return &sel
			},
			claim: func(x *dispatchFixture) *ReviewedSelector { sel := handoffSelector(x); return &sel },
		},
		{
			name: "substituted-request-refused-before-bind",
			want: ErrReviewedSubstitution,
			resolved: func(_ *dispatchFixture, sel ReviewedSelector) *ReviewedSelector {
				sel.Identity.Request = "other-request"
				return &sel
			},
			claim: func(x *dispatchFixture) *ReviewedSelector { sel := handoffSelector(x); return &sel },
		},
		{
			name:     "no-selector-on-exchange-refused",
			want:     ErrReviewedAuthority,
			resolved: func(*dispatchFixture, ReviewedSelector) *ReviewedSelector { return nil },
			claim:    func(*dispatchFixture) *ReviewedSelector { return nil },
		},
	}
	for _, tc := range negatives {
		t.Run(tc.name, func(t *testing.T) {
			x := newDispatchFixture(t)
			l := newReviewedLedger()
			// The reopened selector is authorized, so a substitution is the only difference a case makes to it.
			authorized := authorize(t, x, l, handoffSelector(x))
			resolved := tc.resolved(x, *authorized)
			r := reviewedProofRun(t, x, l, resolved, tc.claim(x))
			if !errors.Is(r.err, tc.want) || len(r.durable.bound) != 0 || r.g.started != 0 || x.starts != 0 ||
				x.checks != 0 || len(r.transport.runs) != 0 || len(l.order()) != 0 {
				t.Fatalf(
					"refusal: err=%v want=%v bound=%d started=%d starts=%d checks=%d runs=%d order=%v",
					r.err,
					tc.want,
					len(r.durable.bound),
					r.g.started,
					x.starts,
					x.checks,
					len(r.transport.runs),
					l.order(),
				)
			}
		})
	}
}
