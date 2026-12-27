package delivery

import (
	"testing"
	"time"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

func TestInterruptedCollection(t *testing.T) {
	f := claimedPair(t)
	f.recoverClaims(t)
	ctx := t.Context()
	s := f.state(t)
	a := s.attempt("first")
	if _, err := f.capture(
		ctx,
		f.Controller,
		engineer,
		"third",
		&v1.Capture{Argv: []string{"true"}, Schedule: a.Schedule},
	); err != nil {
		t.Fatal(err)
	}
	s = f.state(t)
	a, b, h := s.attempt("first"), s.attempt("second"), s.attempt("third")
	_, _, r := physicalResult(t, f, a)
	publishPassed(t, f, a)
	if err := f.writeReceipt(f.spool(a), r); err != nil {
		t.Fatal(err)
	}
	dir := f.spool(h)
	o, err := readRecord[order](dir, orderFile)
	if err != nil {
		t.Fatal(err)
	}
	if err = f.prepareOrder(ctx, dir, o); err != nil {
		t.Fatal(err)
	}
	if err = f.chooseService(ctx, s, h, o); err != nil || h.Placement.Outcome != reusedRun {
		t.Fatal(h.Placement, err)
	}
	// Stop after the Design save for each kind of consumer, before acknowledgment.
	restart := func() {
		f.closeSharing(ctx)
		f.Controller = f.restarted()
		later := time.Now().Add(keepResults + time.Hour)
		f.now = func() time.Time { return later }
		f.openSharing(ctx)
	}
	for _, attempt := range []*v1.CommandAttempt{a, h, b} {
		orderForAttempt, failure := readRecord[order](f.spool(attempt), orderFile)
		if failure != nil {
			t.Fatal(failure)
		}
		result, failure := f.resultFor(ctx, s, attempt, orderForAttempt)
		if failure != nil {
			t.Fatal(failure)
		}
		if err = f.record(ctx, s, attempt, result); err != nil {
			t.Fatal(err)
		}
		restart()
		if !exists(f.spool(attempt), collectedMark) {
			t.Errorf("%s remained uncollected", attempt.Id)
		}
		if attempt != b && exists(f.spool(b), collectedMark) {
			t.Fatal("released undelivered join")
		}
	}
	swept, err := f.shared.Sweep(ctx)
	if err != nil || swept.Next.IsZero() {
		t.Fatal("retention still blocked", swept, err)
	}
}
