package fleetctl_test

import (
	"context"
	"testing"

	"github.com/joshsymonds/orrery/internal/fleetctl"
)

// TestFleetOwnerRoundTrip shows that an Owner set by WithOwner is read back by OwnerOf, and that a context without one
// reports none.
func TestFleetOwnerRoundTrip(t *testing.T) {
	want := fleetctl.Owner{Epic: "orrery-0668c87/fleet-durable-messages", Seq: 7}
	ctx := fleetctl.WithOwner(context.Background(), want)

	got, ok := fleetctl.OwnerOf(ctx)
	if !ok {
		t.Fatal("OwnerOf reports no owner for a context WithOwner set one on")
	}
	if got != want {
		t.Fatalf("OwnerOf = %+v, want %+v", got, want)
	}

	if owner, ok := fleetctl.OwnerOf(context.Background()); ok {
		t.Fatalf("OwnerOf reports owner %+v for a context with none", owner)
	}
}
