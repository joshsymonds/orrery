package store

import "testing"

func TestShippingInputScope(t *testing.T) {
	t.Parallel()
	ready := ShippingEntry{
		ID:    "reviewed",
		Phase: PhaseReleasing,
		Path:  "release",
		Tip:   "approved",
		Last:  Shipping{Destination: "origin"},
	}
	approaching := ShippingEntry{ID: "building", Phase: "building", Tip: "before"}
	want := ShippingInput([]ShippingEntry{ready})
	if want == "" {
		t.Fatal("missing input")
	}
	for _, phase := range []string{"building", "reviewing"} {
		approaching.Phase = phase
		approaching.Tip += "-new"
		approaching.Decisions++
		if ShippingInput([]ShippingEntry{approaching, ready}) != want {
			t.Errorf("%s progress invalidated reviewed work", phase)
		}
	}
	approaching.Direction.Text = "ship these together"
	if ShippingInput([]ShippingEntry{approaching, ready}) == want {
		t.Fatal("ignored a shipping instruction on approaching work")
	}
	for _, change := range []func(*ShippingEntry){
		func(e *ShippingEntry) { e.Blocked = true },
		func(e *ShippingEntry) { e.Tip = "replacement" },
		func(e *ShippingEntry) { e.Last.Destination = "other" },
		func(e *ShippingEntry) { e.Direction.Text = "expedite" },
		func(e *ShippingEntry) { e.Steps = []EpicReleaseStep{{Target: "fleet"}} },
		func(e *ShippingEntry) { e.Version++ },
	} {
		next := ready
		change(&next)
		if ShippingInput([]ShippingEntry{next}) == want {
			t.Errorf("ignored change to %+v", next)
		}
	}
}
