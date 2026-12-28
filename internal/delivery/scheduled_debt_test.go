package delivery

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/delivery/scheduling/fleet"
	"github.com/joshsymonds/orrery/internal/delivery/scheduling/transport"
)

func TestScheduledDebtLiteralRoot(t *testing.T) {
	t.Parallel()
	c := &Controller{
		root:    filepath.Join(t.TempDir(), "[worker"),
		now:     time.Now,
		placing: placer{debts: make(map[string]*debt)},
	}
	dir := c.flightDir("lost")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	f := &flight{
		Reservation: fleet.Reservation{Request: fleet.Request{ID: "lost"}},
		Target:      transport.Target{Host: "host"},
		Closed:      true,
	}
	if err := persist(filepath.Join(dir, flightFile), f); err != nil {
		t.Fatal(err)
	}
	if err := mark(dir, owedFile); err != nil {
		t.Fatal(err)
	}
	if err := c.loadDebts(); err != nil || c.placing.debts["lost"] == nil {
		t.Fatal(c.placing.debts, err)
	}
}

func interruptedDebt(t *testing.T, c *Controller, id string) fleet.Reservation {
	t.Helper()
	ctx := t.Context()
	h := fleet.Host{
		ID:            id,
		Platform:      "test",
		Capacity:      resources(2, 1024, 1024, nil),
		Projects:      []string{"example"},
		MicrosPerHour: 3600,
	}
	q := fleet.Request{
		ID:       id,
		Project:  "example",
		Platform: h.Platform,
		Need:     h.Capacity,
		Limit:    time.Minute,
		Budget:   "test",
		Hosts:    []string{id},
	}
	if err := c.ledger.SetBudget(ctx, q.Budget, 100000); err != nil {
		t.Fatal(err)
	}
	if err := c.ledger.SetHost(ctx, h); err != nil {
		t.Fatal(err)
	}
	obs := fleet.Observation{Host: id, Boot: "boot", At: c.now()}
	if _, err := c.ledger.Observe(ctx, obs); err != nil {
		t.Fatal(err)
	}
	if err := c.ledger.Enqueue(ctx, q); err != nil {
		t.Fatal(err)
	}
	round, err := c.ledger.Schedule(ctx)
	if offer := round.Offer; err == nil && offer != nil {
		for _, opt := range offer.Options {
			if len(opt.Start) > 0 {
				round.Admitted, err = c.ledger.Choose(
					ctx,
					fleet.Choice{Offer: offer.ID, Option: opt.ID, Reason: "simulated dispatch"},
				)
				break
			}
		}
	}
	if err != nil || len(round.Admitted) != 1 {
		t.Fatal(round, err)
	}
	r := round.Admitted[0]
	if _, err = c.ledger.Launch(ctx, r.Ticket, r.Boot); err != nil {
		t.Fatal(err)
	}
	obs.At = c.now()
	if _, err = c.ledger.Observe(ctx, obs); err != nil {
		t.Fatal(err)
	}
	lost, err := c.ledger.Interrupt(ctx, id, r.Boot)
	if err != nil || len(lost) != 1 {
		t.Fatal(lost, err)
	}
	dir := c.flightDir(id)
	if err = os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	o := &order{Request: r.Request, Design: "example", Attempt: "attempt"}
	if err = persist(filepath.Join(dir, orderFile), o); err != nil {
		t.Fatal(err)
	}
	if err = mark(dir, receiptFile); err != nil {
		t.Fatal(err)
	}
	f := &flight{Reservation: lost[0], Bearer: o.consumer(), Target: transport.Target{Host: id, Boot: r.Boot}}
	if err = c.closeFlight(dir, o, f, lost[0]); err != nil {
		t.Fatal(err)
	}
	return lost[0]
}

func TestScheduledAccountClosedRecovery(t *testing.T) {
	c := newCaptureFixture(t)
	ctx := t.Context()
	r := interruptedDebt(t, c.Controller, "lost")
	got, err := c.ledger.Acknowledge(ctx, r.Ticket, r.LaunchedAt)
	if err != nil || got.CostMicros == 0 {
		t.Fatal(got, err)
	}
	for range 2 {
		next := c.restarted()
		if err = next.loadDebts(); err != nil {
			t.Fatal(err)
		}
		if _, err = next.placeRound(ctx); err != nil {
			t.Fatal(err)
		}
		f, readErr := readRecord[flight](next.flightDir("lost"), flightFile)
		if readErr != nil || f.Launch == "" || f.Reservation.CostMicros != got.CostMicros ||
			!f.Reservation.StartedAt.Equal(got.StartedAt) ||
			f.Cleaned ||
			!f.Closed {
			t.Fatal(f, readErr)
		}
		snap, snapErr := next.ledger.Snapshot(ctx)
		if snapErr != nil || snap.Totals.Launches != 1 || snap.Totals.CostMicros != got.CostMicros ||
			snap.Budgets[0].SpentMicros != got.CostMicros {
			t.Fatal(snap, snapErr)
		}
	}
}

func TestScheduledRetentionIsolatesIncomplete(t *testing.T) {
	c := newCaptureFixture(t)
	ctx := t.Context()
	for _, id := range []string{"bad", "paid", "owed"} {
		r := interruptedDebt(t, c.Controller, id)
		if _, err := c.ledger.Acknowledge(ctx, r.Ticket, r.LaunchedAt); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(c.flightDir("bad"), flightFile), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := drop(c.flightDir("paid"), owedFile); err != nil {
		t.Fatal(err)
	}
	next := c.restarted()
	if err := next.loadDebts(); err == nil {
		t.Fatal("bad flight went unnoticed")
	}
	if _, err := next.placeRound(ctx); err != nil {
		t.Fatal(err)
	}
	at := c.now().Add(ledgerHistory + time.Hour)
	next.now = func() time.Time { return at }
	next.tidy(ctx)
	for _, id := range []string{"bad", "paid", "owed"} {
		if _, ok, err := next.ledger.Lookup(ctx, id); err != nil || ok != (id != "paid") {
			t.Errorf("%s retained %v: %v", id, ok, err)
		}
	}
}

func TestScheduledRetentionBeforeReplay(t *testing.T) {
	c := newCaptureFixture(t)
	ctx := t.Context()
	r := interruptedDebt(t, c.Controller, "late")
	if _, err := c.placeRound(ctx); err != nil {
		t.Fatal(err)
	}
	// Stop answered, but the controller lost the flight write. Its closed cache
	// still describes the original interruption when retention becomes due.
	charged, err := c.ledger.Acknowledge(ctx, r.Ticket, r.LaunchedAt)
	if err != nil {
		t.Fatal(err)
	}
	at := c.now().Add(ledgerHistory + time.Hour)
	c.now = func() time.Time { return at }
	c.tidy(ctx)
	next := c.restarted()
	if err = next.loadDebts(); err != nil {
		t.Fatal(err)
	}
	if _, err = next.placeRound(ctx); err != nil {
		t.Fatal(err)
	}
	dir := next.flightDir("late")
	f, err := readRecord[flight](dir, flightFile)
	if err != nil || f.Launch == "" || f.Reservation.CostMicros != charged.CostMicros || !exists(dir, owedFile) {
		t.Fatal(f, err)
	}
	// Once cleanup is durable, the next sweep may forget the receipt but
	// the ledger must still count the physical start exactly once.
	f.Cleaned = true
	if err = persist(filepath.Join(dir, flightFile), f); err != nil {
		t.Fatal(err)
	}
	if err = drop(dir, owedFile); err != nil {
		t.Fatal(err)
	}
	next = c.restarted()
	if err = next.loadDebts(); err != nil {
		t.Fatal(err)
	}
	if _, err = next.placeRound(ctx); err != nil {
		t.Fatal(err)
	}
	next.now = c.now
	next.tidy(ctx)
	snap, err := next.ledger.Snapshot(ctx)
	if err != nil || len(snap.Settled) != 0 || snap.Totals.Launches != 1 ||
		snap.Totals.CostMicros != charged.CostMicros ||
		snap.Budgets[0].SpentMicros != charged.CostMicros {
		t.Fatal(snap, err)
	}
}

func TestScheduledDebtRetryAfterAcknowledgment(t *testing.T) {
	c := newCaptureFixture(t)
	ctx := t.Context()
	r := interruptedDebt(t, c.Controller, "retired")
	if _, err := c.placeRound(ctx); err != nil {
		t.Fatal(err)
	}
	charged, err := c.ledger.Acknowledge(ctx, r.Ticket, r.LaunchedAt)
	if err != nil {
		t.Fatal(err)
	}
	// No member was enrolled. Recover the charge even if contact is impossible.
	if gone, failure := c.collectDebt(ctx, "retired"); !gone || !errors.Is(failure, fleet.ErrUnknown) {
		t.Fatal(gone, failure)
	}
	f, err := readRecord[flight](c.flightDir("retired"), flightFile)
	if err != nil || f.Launch == "" || f.Cleaned || f.Reservation.CostMicros != charged.CostMicros {
		t.Fatal(f, err)
	}
}
