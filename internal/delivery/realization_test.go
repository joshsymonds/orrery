package delivery

import (
	"errors"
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
	for _, tc := range []struct {
		name   string
		change func(*order, *receipt)
	}{
		{"valid", nil},
		{"command", func(_ *order, r *receipt) { r.Manifest.Argv = []string{"false"} }},
		{"binding", func(_ *order, r *receipt) { r.Manifest.Environment = "different" }},
		{"directory", func(_ *order, r *receipt) { r.Manifest.Directory = "other" }},
		{"timeout", func(_ *order, r *receipt) { r.Manifest.TimeoutSeconds++ }},
		{"memory", func(o *order, _ *receipt) { o.Request.Need.Memory++ }},
		{"closure", func(_ *order, r *receipt) { r.Manifest.Inputs["closure"] = "different" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := claimedPair(t)
			f.recoverClaims(t)
			s := f.state(t)
			a, b := s.attempt("first"), s.attempt("second")
			dir, ctx := f.spool(a), t.Context()
			o, fl, r := physicalResult(t, f, a)
			if tc.change != nil {
				tc.change(o, r)
			}
			if err := persist(filepath.Join(dir, orderFile), o); err != nil {
				t.Fatal(err)
			}
			if err := f.shareResult(ctx, dir, o, fl, r); err != nil {
				t.Fatal(err)
			}
			got, err := f.shared.Receipt(
				ctx,
				reuse.Reader{Consumer: consumerOf(s.id, b), Principal: principalOf(o.Request.Project, s.id)},
			)
			if err != nil {
				t.Fatal(err)
			}
			if err = f.writeReceipt(dir, r); err != nil {
				t.Fatal(err)
			}
			if tc.change == nil {
				if got.Outcome != reuse.Passed || f.confirmSuccess(got) != nil {
					t.Fatal("valid result refused", got)
				}
				return
			}
			if got.Outcome != reuse.Uncertain {
				t.Errorf("completion reported %s", got.Outcome)
			}
			if err = f.confirmSuccess(got); !errors.Is(err, reuse.ErrDamaged) {
				t.Errorf("delivery accepted conflict: %v", err)
			}
		})
	}
}

func TestScheduledRealizationAtDelivery(t *testing.T) {
	f := claimedPair(t)
	f.recoverClaims(t)
	s := f.state(t)
	a, b := s.attempt("first"), s.attempt("second")
	_, _, r := physicalResult(t, f, a)
	publishPassed(t, f, a)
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
