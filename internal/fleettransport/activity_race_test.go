package fleettransport

import (
	"context"
	"errors"
	"os"
	"testing"
)

// hookInventory runs hook inside the owner's independent read, which is the
// point where an exclusion has checked the root but not yet published.
type hookInventory struct {
	view ActivityView
	hook func()
}

func (h *hookInventory) Inventory(context.Context) (ActivityView, error) {
	if h.hook != nil {
		h.hook()
	}
	return h.view, nil
}

// A collection that starts while an exclusion is being decided on the same
// root would race the exclusion's publication. It must be refused.
func TestFleetR12_CollectionCannotStartWhileExclusionIsDecided(t *testing.T) {
	ctx := t.Context()
	fixture := returnCase(t, 1<<20)
	root := fixture.caller
	checkReturn(t, os.MkdirAll(root, 0o700))
	store := NewResultStore(root)
	admitted := false
	inv := &hookInventory{view: soleView(activityWant)}
	inv.hook = func() {
		in, err := store.Begin(ctx, fixture.Workspace.Plan, fixture.Workspace.Policy, nil)
		if err == nil {
			admitted = true
			checkReturn(t, in.Close())
		}
	}
	owner := newActivityOwner(t, root, "boot", 7, inv)
	lease, err := owner.Acquire(ctx, activityWant)
	if err != nil {
		t.Fatal(err)
	}
	if admitted {
		t.Fatal("collection began while an exclusion was being decided")
	}
	checkReturn(t, owner.Release(ctx, lease))
}

// An active collection refuses a competing exclusion without publishing it.
// Once the collection closes, the exclusion is admitted again.
func TestFleetR12_ActiveCollectionRefusesExclusion(t *testing.T) {
	ctx := t.Context()
	fixture := returnCase(t, 1<<20)
	root := fixture.caller
	checkReturn(t, os.MkdirAll(root, 0o700))
	owner := newActivityOwner(t, root, "boot", 7, &fixedInventory{view: soleView(activityWant)})
	in, err := NewResultStore(root).Begin(ctx, fixture.Workspace.Plan, fixture.Workspace.Policy, nil)
	checkReturn(t, err)
	if _, err := owner.Acquire(ctx, activityWant); !errors.Is(err, ErrActivityRefused) {
		t.Fatalf("exclusion under an active collection: %v", err)
	}
	if _, held, err := owner.Recover(ctx, activityWant); held || err != nil {
		t.Fatalf("refused exclusion was published: held=%v err=%v", held, err)
	}
	checkReturn(t, in.Close())
	lease, err := owner.Acquire(ctx, activityWant)
	if err != nil {
		t.Fatalf("exclusion after collection closed: %v", err)
	}
	checkReturn(t, owner.Release(ctx, lease))
}

// Two independent owners on one root: a second owner asked while the first is
// deciding must be refused, and the first must still be admitted.
func TestFleetR12_IndependentOwnersSharingRootNeverInterleave(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	var second *ActivityOwner
	var competing error
	first := newActivityOwner(t, root, "boot", 7, &hookInventory{
		view: soleView(activityWant),
		hook: func() {
			_, competing = second.Acquire(ctx, activityWant)
		},
	})
	second = newActivityOwner(t, root, "boot", 8, &fixedInventory{view: soleView(activityWant)})
	lease, err := first.Acquire(ctx, activityWant)
	if competing == nil {
		t.Fatal("second owner acquired an exclusion while the first was deciding")
	}
	if !errors.Is(competing, ErrActivityRefused) {
		t.Fatalf("second owner refused with the wrong error: %v", competing)
	}
	if err != nil {
		t.Fatalf("first owner refused after the second was refused: %v", err)
	}
	checkReturn(t, first.Release(ctx, lease))
}

// First use with the collection root absent is ordinary work, not refused.
func TestFleetR12_FirstCollectionAdmittedWhenRootAbsent(t *testing.T) {
	fixture := returnCase(t, 1<<20)
	root := fixture.caller + "-absent"
	in, err := NewResultStore(root).Begin(t.Context(), fixture.Workspace.Plan, fixture.Workspace.Policy, nil)
	checkReturn(t, err)
	checkReturn(t, in.Close())
}
