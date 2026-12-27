package rollout_test

import (
	"context"
	"errors"
	"testing"

	"github.com/joshsymonds/orrery/internal/delivery/rollout"
)

// Interrupt one side of the two durable writes. Losing the reply to Free
// leaves the next controller with only the saved ledger and actual claims.
type interruptedClaims struct {
	*world
	at string
}

func (w *interruptedClaims) SaveLedger(ctx context.Context, l rollout.Ledger) error {
	p := &l.Transitions[0]
	if w.at == "before result" &&
		(p.Confirmed() || p.Stop != nil || len(p.Attempts) > 0 && p.Attempts[0].Outcome == rollout.NotApplied) {
		return errCrashed
	}
	if w.at == "before acknowledgement" && w.ledger().Transitions[0].Releasing && !p.Releasing {
		return errCrashed
	}
	return w.world.SaveLedger(ctx, l)
}

func (w *interruptedClaims) Free(ctx context.Context, owner string) error {
	if w.at == "before free" {
		return errCrashed
	}
	if err := w.world.Free(ctx, owner); err != nil {
		return err
	}
	if w.at == "after free" {
		return errCrashed
	}
	return nil
}

func TestLedgerClaimRecovery(t *testing.T) {
	for _, result := range []string{"lost reply", "retry", "stop"} {
		for _, at := range []string{"before result", "before free", "after free", "before acknowledgement"} {
			for _, resume := range []string{"advance", "read back"} {
				t.Run(result+"/"+at+"/"+resume, func(t *testing.T) {
					checkClaimRecovery(t, result, at, resume)
				})
			}
		}
	}
}

func checkClaimRecovery(t *testing.T, result, at, resume string) {
	t.Helper()
	const key = "service:api"
	w := newWorld(t)
	one := w.transition("A", service("api"))
	one.Apply.Binding.Repeatable = true
	w.apply["A"] = func() int32 { return 3 }
	if result == "lost reply" {
		w.apply["A"] = func() int32 { return -1 }
	}
	w.propose(one)
	if result != "stop" {
		w.advance()
		if result == "lost reply" {
			w.mustDecide("A", rollout.Decision{ID: "look"})
			w.advance()
			w.stopped("A", rollout.Unknown, "reply was lost")
			w.held[key] = "v2"
		} else {
			w.stopped("A", rollout.Failed, "exited with 3")
		}
		w.mustDecide("A", rollout.Decision{ID: "look-again"})
	}
	d := w.dispatcher()
	d.Commands = &interruptedClaims{w, at}
	if _, err := d.Advance(t.Context(), w.ledger()); !errors.Is(err, errCrashed) {
		t.Fatalf("interruption missed: %v", err)
	}
	l := w.ledger()
	if (w.claims[key] == "") != (at == "after free" || at == "before acknowledgement") {
		t.Errorf("wrong owner at interruption: %v", w.claims)
	}
	if at != "before result" && result == "lost reply" && !l.Find("A").Done() {
		t.Error("claim released before receipt was durable")
	}
	w.permit = func(rollout.Authority) (rollout.Permit, error) {
		return rollout.Permit{}, &rollout.RefusalError{Reason: "grant expired"}
	}
	run := w.dispatcher().Advance
	if resume == "read back" {
		run = w.dispatcher().ReadBack
	}
	if _, err := run(t.Context(), l); err != nil {
		t.Fatal(err)
	}
	w.wrote("A")
	if len(w.claims) != 0 {
		t.Fatalf("orphaned claim %v", w.claims)
	}
	switch result {
	case "lost reply":
		p := w.done("A")
		if len(p.Receipts) != 1 || !p.Receipts[0].Changed || !p.Receipts[0].Reconciled {
			t.Fatalf("receipts after recovery: %+v", p.Receipts)
		}
	case "retry":
		if w.ledger().Transitions[0].Attempts[0].Outcome != rollout.NotApplied {
			t.Fatal("lost the negative read")
		}
		b := newWorld(t)
		b.held, b.claims = w.held, w.claims
		b.record = []byte(`{"release":"second"}`)
		b.propose(b.transition("B", service("api")))
		b.advance()
		b.done("B")
		b.wrote("B")
	case "stop":
		w.stopped("A", rollout.Failed, "exited with 3")
	}
}

// Even a controller replaying a stale ledger after losing the Free reply
// cannot retire the next claim for the same operation.
func TestLedgerStaleCleanup(t *testing.T) {
	const key = "service:api"
	w := newWorld(t)
	one := w.transition("A", service("api"))
	one.Apply.Binding.Repeatable = true
	w.apply["A"] = func() int32 { return 3 }
	w.propose(one)
	w.advance()
	w.mustDecide("A", rollout.Decision{ID: "retry"})
	d := w.dispatcher()
	d.Commands = &interruptedClaims{w, "after free"}
	if _, err := d.Advance(t.Context(), w.ledger()); !errors.Is(err, errCrashed) {
		t.Fatal(err)
	}
	stale := w.ledger()
	w.apply["A"] = func() int32 { return rollout.Unsettled }
	w.advance()
	w.stopped("A", rollout.Unknown, "supervisor")
	owner := w.claims[key]
	if owner == "" {
		t.Fatal("unsettled retry lost its claim")
	}
	if _, err := w.dispatcher().ReadBack(t.Context(), stale); !errors.Is(err, errStale) {
		t.Fatalf("stale cleanup: %v", err)
	}
	if w.claims[key] != owner {
		t.Fatal("stale cleanup freed the retry")
	}
	w.wrote("A", "A")
}
