package enginehost

import (
	"errors"
	"testing"

	"google.golang.org/protobuf/proto"

	ft "github.com/joshsymonds/orrery/internal/fleettransport"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
)

// sealedReturn clones a verified return and reseals it: the receipt digest and the committed result's record ID are recomputed,
// so a mutation is a self-consistent return whose identity differs, not a torn one.
func sealedReturn(
	t *testing.T,
	imported ReviewedImported,
	mutate func(*wire.Fence, *wire.Receipt, *fv.FleetResult),
) ReviewedImported {
	t.Helper()
	fence := proto.Clone(imported.Fence).(*wire.Fence)
	receipt := proto.Clone(imported.Receipt).(*wire.Receipt)
	result := proto.Clone(imported.Result.GetResult()).(*fv.FleetResult)
	mutate(fence, receipt, result)
	receipt.Result = proto.Clone(result).(*fv.FleetResult)
	digest, err := ft.ReceiptSHA256(fence, receipt)
	if err != nil {
		t.Fatal(err)
	}
	record := proto.Clone(imported.Result).(*fv.FleetRecord)
	record.RecordId = "result-" + digest
	record.RequestId = fence.RequestId
	record.Body = &fv.FleetRecord_Result{Result: result}
	return ReviewedImported{
		Digest:   digest,
		Fence:    fence,
		Receipt:  receipt,
		Result:   record,
		Readings: imported.Readings,
		Files:    imported.Files,
	}
}

// TestReviewedBindingNamesExactPlacement checks that a verified return binds to the durable placement it names, and that every
// identity the return can disagree with refuses. The positive case binds the grant, host and attempt of the committed fence.
func TestReviewedBindingNamesExactPlacement(t *testing.T) {
	x := newImportFixture(t)
	sel := x.authorized(t)
	digest, err := ft.ReceiptSHA256(x.tr.committed.Fence, x.tr.committed.Receipt)
	if err != nil {
		t.Fatal(err)
	}
	imported := ReviewedImported{
		Digest:   digest,
		Fence:    x.tr.committed.Fence,
		Receipt:  x.tr.committed.Receipt,
		Result:   x.tr.committed.Result,
		Readings: x.tr.committed.Readings,
	}
	imported = sealedReturn(t, imported, func(*wire.Fence, *wire.Receipt, *fv.FleetResult) {})

	got, err := reviewedBinding(sel, imported)
	if err != nil {
		t.Fatalf("positive return refused: %v", err)
	}
	want := ReviewedPlacement{
		Generation: sel.Identity.Generation,
		Grant:      "grant-1",
		Host:       "machine-1",
		Attempt:    "attempt-1",
	}
	if got != want {
		t.Fatalf("placement %+v, want %+v", got, want)
	}

	cases := map[string]struct {
		mutate func(*wire.Fence, *wire.Receipt, *fv.FleetResult)
		want   error
	}{
		"other-request": {func(f *wire.Fence, _ *wire.Receipt, _ *fv.FleetResult) {
			f.RequestId = "request-other"
		}, ErrReviewedSubstitution},
		"stale-attempt-in-result": {func(_ *wire.Fence, _ *wire.Receipt, r *fv.FleetResult) {
			r.AttemptId = "attempt-0"
		}, ErrReviewedSubstitution},
		"other-lease-in-result": {func(_ *wire.Fence, _ *wire.Receipt, r *fv.FleetResult) {
			r.LeaseId = "lease-2"
		}, ErrReviewedSubstitution},
		"other-machine-in-result": {func(_ *wire.Fence, _ *wire.Receipt, r *fv.FleetResult) {
			r.Machine = &fv.FleetMachine{MachineId: "machine-2", Incarnation: "incarnation-1"}
		}, ErrReviewedSubstitution},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			bad := sealedReturn(t, imported, c.mutate)
			if _, err := reviewedBinding(sel, bad); !errors.Is(err, c.want) {
				t.Fatalf("%s: %v, want %v", name, err, c.want)
			}
		})
	}

	torn := map[string]func(ReviewedImported) ReviewedImported{
		"receipt-digest-moved": func(r ReviewedImported) ReviewedImported {
			r.Digest = "digest-other"
			return r
		},
		"stale-receipt-bytes": func(r ReviewedImported) ReviewedImported {
			r.Receipt = proto.Clone(r.Receipt).(*wire.Receipt)
			r.Receipt.Stdout = returnBlob("tail-changed")
			return r
		},
		"record-not-sealed-to-digest": func(r ReviewedImported) ReviewedImported {
			r.Result = proto.Clone(r.Result).(*fv.FleetRecord)
			r.Result.RecordId = "result-other"
			return r
		},
		"empty-grant-unsealed": func(r ReviewedImported) ReviewedImported {
			r.Fence = proto.Clone(r.Fence).(*wire.Fence)
			r.Fence.GrantId = ""
			return r
		},
		"missing-fence": func(r ReviewedImported) ReviewedImported {
			r.Fence = nil
			return r
		},
		"missing-digest": func(r ReviewedImported) ReviewedImported {
			r.Digest = ""
			return r
		},
	}
	for name, mutate := range torn {
		t.Run(name, func(t *testing.T) {
			if _, err := reviewedBinding(sel, mutate(imported)); !errors.Is(err, ErrReviewedReturn) {
				t.Fatalf("%s: %v, want ErrReviewedReturn", name, err)
			}
		})
	}
}
