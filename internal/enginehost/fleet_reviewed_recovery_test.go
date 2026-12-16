package enginehost

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/fleet"
	ft "github.com/joshsymonds/orrery/internal/fleettransport"
	"github.com/joshsymonds/orrery/internal/grants"
)

var (
	errCrashBeforeStart = errors.New("process ended before the grant was consumed")
	errWrongIdentity    = errors.New("durable identity differs from the selector")
)

// absentTransport has no attempt for the grant: the checkpoint is all that survived the restart.
type absentTransport struct{ FleetTransport }

func (absentTransport) Current(context.Context, string) (fleet.RunningAttempt, error) {
	return fleet.RunningAttempt{}, grants.ErrNoGrant
}

// activeTransport reports the attempt the broker ruled as live, so recovery reattaches it.
type activeTransport struct {
	FleetTransport
	use fleet.Use
}

func (a activeTransport) Current(context.Context, string) (fleet.RunningAttempt, error) {
	return fleet.RunningAttempt{Use: a.use}, nil
}

// ReplayResult forwards the sealed replay the import reads when the live observation is incomplete.
func (a activeTransport) ReplayResult(ctx context.Context, key ft.Key, out ft.Observer) error {
	replay, ok := a.FleetTransport.(resultReplay)
	if !ok {
		return fleet.ErrRulingsUnavailable
	}
	return replay.ReplayResult(ctx, key, out)
}

// bindReviewed forwards the verified return's binding to the real executor, which holds the reviewed ports.
func (a activeTransport) bindReviewed(ctx context.Context, sel ReviewedSelector, imported ReviewedImported) error {
	binder, ok := a.FleetTransport.(reviewedBinder)
	if !ok {
		return ErrReviewedAuthority
	}
	return binder.bindReviewed(ctx, sel, imported)
}

// resumeReviewed forwards the reviewed comparison to the real executor, which holds the reviewed ports.
func (a activeTransport) resumeReviewed(
	ctx context.Context, sel ReviewedSelector, use fleet.Use, argv []string,
) error {
	resumer, ok := a.FleetTransport.(reviewedResumer)
	if !ok {
		return ErrReviewedAuthority
	}
	return resumer.resumeReviewed(ctx, sel, use, argv)
}

// receiptRecovery answers the receipt with a committed result, so recovery reads it and starts nothing.
type receiptRecovery struct{ *dispatchFixture }

func (r receiptRecovery) ReadReceipt(context.Context, ft.Key) (ft.Report, error) {
	return ft.Report{Fence: r.committed.Fence, Residue: true, ResultID: "committed"}, nil
}

// uncertainRecovery reports an effect whose result cannot be read, which recovery must not replay.
type uncertainRecovery struct{ *dispatchFixture }

func (u uncertainRecovery) Reconcile(context.Context, ft.Key, ft.Observer) (ft.Report, error) {
	u.reconnects++
	return ft.Report{Fence: u.committed.Fence, Residue: true, EffectUncertain: true}, nil
}

func (u uncertainRecovery) ReadResult(context.Context, ft.Key) (ft.Committed, error) {
	return ft.Committed{}, fleet.ErrStaleRuling
}

func TestFleetR9_ReviewedRecovery(t *testing.T) {
	t.Run("checkpoint-only-restart-returns-to-judgment", func(t *testing.T) {
		x := newDispatchFixture(t)
		l := newReviewedLedger()
		sel := authorize(t, x, l, reviewedSelectorFor(x))
		l.instrument(x)
		x.work.Invocation.reviewed = sel
		// The process ends after the checkpoint and before the grant is consumed.
		x.work.Reservation.Check = func(context.Context, fleet.Use) error {
			l.note("crash")
			return errCrashBeforeStart
		}
		if _, err := x.dispatch.Run(t.Context(), x.work); !errors.Is(err, errCrashBeforeStart) {
			t.Fatalf("crash run: %v", err)
		}
		// Restart finds the checkpoint and no attempt. Recovery refuses to start or replay it.
		probe := newGateProbe(t, x, absentTransport{FleetTransport: x.dispatch}, sel)
		_, err := readoptGrantedGate(
			t.Context(),
			probe.ingress,
			probe.req,
			probe.run,
			x.work.Reservation.Use.Attempt.GrantID,
		)
		t.Logf(
			"restart: order=%v checkpoints=%d launches=%d err=%v",
			l.order(),
			l.checkpoints,
			probe.host.calls.Load(),
			err,
		)
		if !errors.Is(err, ErrReviewedAuthority) || l.checkpoints != 1 || x.starts != 0 ||
			probe.host.calls.Load() != 0 {
			t.Fatalf("checkpoint-only restart: err=%v checkpoints=%d starts=%d", err, l.checkpoints, x.starts)
		}
	})

	t.Run("non-managed-reattach-refused-without-launch", func(t *testing.T) {
		x := newDispatchFixture(t)
		l := newReviewedLedger()
		sel := authorize(t, x, l, reviewedSelectorFor(x))
		l.instrument(x)
		probe := newGateProbe(t, x, nil, sel)
		_, err := readoptGrantedGate(
			t.Context(),
			probe.ingress,
			probe.req,
			probe.run,
			x.work.Reservation.Use.Attempt.GrantID,
		)
		if !errors.Is(err, ErrReviewedAuthority) || probe.host.calls.Load() != 0 || x.starts != 0 ||
			x.reconnects != 0 ||
			len(l.order()) != 0 {
			t.Fatalf(
				"non-managed reattach: err=%v launches=%d reconnects=%d order=%v",
				err,
				probe.host.calls.Load(),
				x.reconnects,
				l.order(),
			)
		}
	})

	t.Run("active-reattachment-compares-without-checkpoint", func(t *testing.T) {
		x := newDispatchFixture(t)
		l := newReviewedLedger()
		sel := authorize(t, x, l, reviewedSelectorFor(x))
		l.instrument(x)
		probe := newGateProbe(t, x, activeTransport{FleetTransport: x.dispatch, use: x.work.Reservation.Use}, sel)
		_, err := readoptGrantedGate(
			t.Context(),
			probe.ingress,
			probe.req,
			probe.run,
			x.work.Reservation.Use.Attempt.GrantID,
		)
		t.Logf(
			"reattach: order=%v reconnects=%d checkpoints=%d starts=%d",
			l.order(),
			x.reconnects,
			l.checkpoints,
			x.starts,
		)
		if err != nil || !slices.Equal(l.order(), []string{"compare"}) || x.reconnects != 1 || l.checkpoints != 0 ||
			x.starts != 0 || x.checks != 0 {
			t.Fatalf("reattach: err=%v order=%v reconnects=%d checks=%d", err, l.order(), x.reconnects, x.checks)
		}
	})

	t.Run("committed-result-recovery", func(t *testing.T) {
		x := newDispatchFixture(t)
		l := newReviewedLedger()
		sel := authorize(t, x, l, reviewedSelectorFor(x))
		l.instrument(x)
		x.dispatch.RecoverableController = receiptRecovery{x}
		probe := newGateProbe(t, x, activeTransport{FleetTransport: x.dispatch, use: x.work.Reservation.Use}, sel)
		_, err := readoptGrantedGate(
			t.Context(),
			probe.ingress,
			probe.req,
			probe.run,
			x.work.Reservation.Use.Attempt.GrantID,
		)
		t.Logf("committed: order=%v reconnects=%d starts=%d", l.order(), x.reconnects, x.starts)
		if err != nil || !slices.Equal(l.order(), []string{"compare"}) || x.reconnects != 0 || x.starts != 0 {
			t.Fatalf(
				"committed recovery: err=%v order=%v reconnects=%d starts=%d",
				err,
				l.order(),
				x.reconnects,
				x.starts,
			)
		}
	})

	t.Run("wrong-identity-refused", func(t *testing.T) {
		x := newDispatchFixture(t)
		l := newReviewedLedger()
		sel := authorize(t, x, l, reviewedSelectorFor(x))
		l.instrument(x)
		l.compareErr = errWrongIdentity
		transport := &countingTransport{
			FleetTransport: activeTransport{FleetTransport: x.dispatch, use: x.work.Reservation.Use},
		}
		probe := newGateProbe(t, x, transport, sel)
		_, err := readoptGrantedGate(
			t.Context(),
			probe.ingress,
			probe.req,
			probe.run,
			x.work.Reservation.Use.Attempt.GrantID,
		)
		if !errors.Is(err, errWrongIdentity) || transport.reads != 0 || x.reconnects != 0 || x.starts != 0 {
			t.Fatalf(
				"wrong identity: err=%v reads=%d reconnects=%d starts=%d",
				err,
				transport.reads,
				x.reconnects,
				x.starts,
			)
		}
	})

	t.Run("uncertain-effect-not-replayed", func(t *testing.T) {
		x := newDispatchFixture(t)
		l := newReviewedLedger()
		sel := authorize(t, x, l, reviewedSelectorFor(x))
		l.instrument(x)
		x.dispatch.RecoverableController = uncertainRecovery{x}
		probe := newGateProbe(t, x, activeTransport{FleetTransport: x.dispatch, use: x.work.Reservation.Use}, sel)
		_, err := readoptGrantedGate(
			t.Context(),
			probe.ingress,
			probe.req,
			probe.run,
			x.work.Reservation.Use.Attempt.GrantID,
		)
		t.Logf("uncertain: order=%v err=%v starts=%d", l.order(), err, x.starts)
		if !errors.Is(err, errGateDetach) || x.starts != 0 || x.checks != 0 || l.checkpoints != 0 {
			t.Fatalf("uncertain effect: err=%v starts=%d checks=%d", err, x.starts, x.checks)
		}
	})

	t.Run("explicit-reoffer-only", func(t *testing.T) {
		x := newDispatchFixture(t)
		l := newReviewedLedger()
		sel := authorize(t, x, l, reviewedSelectorFor(x))
		l.instrument(x)
		x.work.Invocation.reviewed = sel
		x.work.Reservation.Check = func(context.Context, fleet.Use) error { return errCrashBeforeStart }
		if _, err := x.dispatch.Run(t.Context(), x.work); !errors.Is(err, errCrashBeforeStart) {
			t.Fatalf("first attempt: %v", err)
		}
		probe := newGateProbe(t, x, x.dispatch, sel)
		reoffers := 0
		use := x.work.Reservation.Use
		probe.ingress.Reoffer = func(_ context.Context, _ FleetRetry) (fleet.AttemptFence, error) {
			reoffers++
			return use.Attempt, nil
		}
		course := newGateCourse(t.Context(), probe.ingress, probe.req, probe.run, use.Attempt.GrantID)
		if err := course.reoffer(
			t.Context(),
			use.Attempt.GrantID,
			"reviewed checkpoint without a start",
			"",
		); err != nil {
			t.Fatalf("explicit reoffer: %v", err)
		}
		t.Logf("reoffer: reoffers=%d checkpoints=%d starts=%d previous=%v", reoffers, l.checkpoints, x.starts,
			course.req.Fleet.Previous != nil)
		if reoffers != 1 || l.checkpoints != 1 || x.starts != 0 || course.req.Fleet.Previous == nil ||
			course.reservation != nil {
			t.Fatalf("reoffer: reoffers=%d checkpoints=%d starts=%d", reoffers, l.checkpoints, x.starts)
		}
	})
}
