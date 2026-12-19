package store

import "testing"

// The middle Change shares a deployment with A and a checkout with C.
// Looking through its queue must not make A and C contend with each other.
func TestShippingIndependentNeighbours(t *testing.T) {
	t.Parallel()
	entry := func(id, repo, deployment string) ShippingEntry {
		e := ShippingEntry{ID: id, Repository: repo, Phase: PhaseReleasing, Path: "release",
			Steps: []EpicReleaseStep{{Target: deployment}}}
		e.Last = Shipping{ID: "choice-" + id, State: ShippingSelected, Target: repo, Members: []string{id}}
		e.Last.Bindings = map[string]string{id: e.binding()}
		return e
	}
	a := entry("A", "left", "shared")
	b := entry("B", "right", "shared")
	b.Last = Shipping{State: ShippingReady}
	c := entry("C", "right", "distinct")
	queue := []ShippingEntry{a, b, c}
	if !b.Conflicts(a) || !b.Conflicts(c) || a.Conflicts(c) {
		t.Fatal("invalid conflict fixture")
	}
	for _, d := range []Shipping{a.Last, c.Last} {
		if _, err := SelectedShipping(queue, d); err != nil {
			t.Errorf("independent selection %s revoked via neighbour: %v", d.ID, err)
		}
	}
	queue[2].Steps[0].Target = "shared"
	if _, err := SelectedShipping(queue, a.Last); err == nil {
		t.Fatal("same deployment allowed competing publishers")
	}
}
