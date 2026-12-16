package fleetagent

import (
	"context"
	"errors"
	"log/slog"
	"strconv"
	"testing"

	"connectrpc.com/connect"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1/fleetv1connect"
)

// TestAckedIDsScaleWithOneBitPerID checks that the acknowledged ids take one bit each: no payload, record or Result is kept
// per item. Acknowledging 65536 sequential host-work ids must hold one 64-bit word per 64 consecutive ids, and nothing else.
func TestAckedIDsScaleWithOneBitPerID(t *testing.T) {
	t.Parallel()
	const n = 1 << 16
	acks := newAckedIDs()
	for i := range uint64(n) {
		acks.add("h" + strconv.FormatUint(i, 10))
	}
	if got, want := len(acks.hosted), n/64; got != want {
		t.Errorf("%d words hold %d sequential ids, want %d", got, n, want)
	}
	if len(acks.plain) != 0 || len(acks.other) != 0 {
		t.Errorf("sequential host ids kept %d plain words and %d other ids, want none",
			len(acks.plain), len(acks.other))
	}
	for i := range uint64(n) {
		if id := "h" + strconv.FormatUint(i, 10); !acks.has(id) {
			t.Fatalf("has(%s) = false after it was added", id)
		}
	}
}

// TestAckedIDsAreExact checks that the acknowledged ids are exactly the ids added. A spelling that is not canonical, such as
// h01, is another id from h1, and so is a plain number with the same digits. An id that is not a number is kept as its exact
// text, so no two ids share a bit.
func TestAckedIDsAreExact(t *testing.T) {
	t.Parallel()
	acks := newAckedIDs()
	acks.add("h1")
	for _, id := range []string{"1", "h01", "h", "", "h2", "h+1", "h18446744073709551616", "h1 "} {
		if acks.has(id) {
			t.Errorf("has(%q) = true with only h1 added, want false", id)
		}
	}
	acks.add("h01")
	if !acks.has("h01") || !acks.has("h1") || acks.has("1") {
		t.Errorf("after adding h01: has(h01)=%v has(h1)=%v has(1)=%v, want true, true, false",
			acks.has("h01"), acks.has("h1"), acks.has("1"))
	}
	acks.add("h18446744073709551616")
	if !acks.has("h18446744073709551616") || acks.has("h18446744073709551615") {
		t.Errorf("an id past uint64 must be kept exactly, and not as its nearest number")
	}
	acks.add("h18446744073709551615")
	if !acks.has("h18446744073709551615") || acks.has("h18446744073709551614") {
		t.Errorf("the largest uint64 id must be kept by its own bit")
	}
}

// refusingFleet is a controller client whose Report is refused, so a Result is never stored by it.
type refusingFleet struct {
	fleetv1connect.FleetClient
}

// Report refuses the report.
func (refusingFleet) Report(context.Context, *connect.Request[fleetv1.ReportRequest]) (
	*connect.Response[fleetv1.ReportResponse], error,
) {
	return nil, errors.New("fleetagent test: the controller refuses the report")
}

// TestUnsentResultIsNotAcked checks that an item is acknowledged only when the controller has stored its Result. A Result
// whose Report fails leaves the item unacknowledged, so a copy of it is replayed or carried out, and never suppressed.
func TestUnsentResultIsNotAcked(t *testing.T) {
	t.Parallel()
	runs := newHostRuns()
	cfg := Config{
		Fleet:    refusingFleet{},
		Logger:   slog.New(slog.DiscardHandler),
		StateDir: t.TempDir(),
		Build:    "build-1",
	}
	result := &fleetv1.Result{Id: "h1", Ok: true, Build: "build-1"}
	if err := sendRecorded(t.Context(), cfg, runs, "h1", result); err == nil {
		t.Fatal("sendRecorded with a refused report returned nil")
	}
	if runs.isAcked("h1") {
		t.Error("h1 is acknowledged after its Result was refused, want it unacknowledged")
	}
}
