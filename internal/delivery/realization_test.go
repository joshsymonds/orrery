package delivery

import (
	"errors"
	"github.com/joshsymonds/orrery/internal/delivery/capture"
	"github.com/joshsymonds/orrery/internal/delivery/scheduling/fleet"
	"path/filepath"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/delivery/scheduling/reuse"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

func physicalResult(t *testing.T, f *captureFixture, a *v1.CommandAttempt) (*order, *flight, *receipt) {
	t.Helper()
	dir := f.spool(a)
	o, err := readRecord[order](dir, orderFile)
	if err != nil {
		t.Fatal(err)
	}
	fl := &flight{}
	fl.Target.Host = "local"
	fl.Reservation.Request = o.Request
	if err = persist(filepath.Join(dir, flightFile), fl); err != nil {
		t.Fatal(err)
	}
	now := f.now().UnixMilli()
	return o, fl, &receipt{
		Execution:    a.Execution,
		Closure:      o.Closure,
		Acknowledged: now,
		Ended:        now,
		Manifest: &v1.InputManifest{
			Argv:           displayArgs(o.Argv),
			Environment:    o.Environment,
			Directory:      ".",
			Revision:       o.Source.Revision,
			Tree:           o.Source.Tree,
			Platform:       o.Request.Platform,
			TimeoutSeconds: int64(o.Request.Limit / time.Second),
			Inputs:         map[string]string{"closure": o.Closure},
		},
	}
}

func TestScheduledRealization(t *testing.T) {
	f := claimedPair(t)
	f.recoverClaims(t)
	s := f.state(t)
	a, b := s.attempt("first"), s.attempt("second")
	dir, ctx := f.spool(a), t.Context()
	// Reuse one live claim to vary each input independently. Commit the
	// contradictory command through the real completion path last.
	for name, change := range map[string]func(*order, *receipt){
		"binding":      func(_ *order, r *receipt) { r.Manifest.Environment = "different" },
		"directory":    func(_ *order, r *receipt) { r.Manifest.Directory = "other" },
		"timeout":      func(_ *order, r *receipt) { r.Manifest.TimeoutSeconds++ },
		"order memory": func(o *order, _ *receipt) { o.Request.Need.Memory++ },
		"closure":      func(_ *order, r *receipt) { r.Manifest.Inputs["closure"] = "different" },
	} {
		o, fl, r := physicalResult(t, f, a)
		change(o, r)
		if f.shared.Matches(a.Execution, realizedInputs(o, fl, r)) {
			t.Errorf("accepted inconsistent %s", name)
		}
	}
	o, fl, r := physicalResult(t, f, a)
	if !f.shared.Matches(a.Execution, realizedInputs(o, fl, r)) {
		t.Fatal("valid realization refused")
	}
	mismatched := *fl
	mismatched.Reservation.Request.Need.Memory++
	if f.shared.Matches(a.Execution, realizedInputs(o, &mismatched, r)) {
		t.Error("accepted inconsistent reservation memory")
	}
	r.Manifest.Argv = []string{"false"}
	if err := f.shareResult(ctx, dir, o, fl, r); err != nil {
		t.Fatal(err)
	}
	got, err := f.shared.Receipt(
		ctx,
		reuse.Reader{Consumer: consumerOf(s.id, b), Principal: principalOf(o.Request.Project, s.id)},
	)
	if err != nil || got.Outcome != reuse.Uncertain {
		t.Fatal("conflicting worker command", got, err)
	}
}

func TestScheduledRealizationAtDelivery(t *testing.T) {
	f := claimedPair(t)
	f.recoverClaims(t)
	s := f.state(t)
	a, b := s.attempt("first"), s.attempt("second")
	producer, fl, r := physicalResult(t, f, a)
	if err := f.shareResult(t.Context(), f.spool(a), producer, fl, r); err != nil {
		t.Fatal(err)
	}
	o, err := readRecord[order](f.spool(b), orderFile)
	if err != nil {
		t.Fatal(err)
	}
	if err = f.writeReceipt(f.spool(a), r); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	if _, err = f.resultFor(ctx, s, b, o); err != nil {
		t.Fatal(err)
	}
	o.Request.Need.MilliCPU++
	if _, err = f.resultFor(ctx, s, b, o); !errors.Is(err, reuse.ErrDamaged) {
		t.Errorf("consumer with changed CPU limit got %v", err)
	}
	o.Request.Need.MilliCPU--
	r.Manifest.Argv = []string{"different"}
	if err = persist(filepath.Join(f.spool(a), receiptFile), r); err != nil {
		t.Fatal(err)
	}
	if _, err = f.resultFor(ctx, s, b, o); !errors.Is(err, reuse.ErrDamaged) {
		t.Errorf("conflicting physical receipt got %v", err)
	}
}

func TestInterruptedQuietJoin(t *testing.T) {
	f := claimedPair(t)
	f.recoverClaims(t)
	s := f.state(t)
	a, b := s.attempt("first"), s.attempt("second")
	producer, fl, r := physicalResult(t, f, a)
	fl.Reservation.Interference = &fleet.Interference{}
	ctx := t.Context()
	if err := f.shareResult(ctx, f.spool(a), producer, fl, r); err != nil {
		t.Fatal(err)
	}
	// The recovered physical collection could not supply a declared output.
	r.Result.ExitCode = capture.NoExit
	if err := f.writeReceipt(f.spool(a), r); err != nil {
		t.Fatal(err)
	}
	o, err := readRecord[order](f.spool(b), orderFile)
	if err != nil {
		t.Fatal(err)
	}
	if got, failure := f.resultFor(ctx, s, b, o); !errors.Is(failure, reuse.ErrDamaged) {
		t.Fatal("joined receipt did not honor rejected collection", got, failure)
	}
}
