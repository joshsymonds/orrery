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

// The controller's own result collection lives in its own root. An exclusion
// held in the destination's root neither refuses it nor is touched by it.
func TestFleetR12_ControllerCollectionIsNotGatedByDestinationExclusion(t *testing.T) {
	ctx := t.Context()
	fixture := returnCase(t, 1<<20)
	checkReturn(t, os.MkdirAll(fixture.caller, 0o700))
	destination := t.TempDir()
	owner := newActivityOwner(t, destination, "boot", 7, &fixedInventory{view: soleView(activityWant())})
	lease, err := owner.Acquire(ctx, activityWant())
	checkReturn(t, err)
	in, err := NewResultStore(fixture.caller).Begin(ctx, fixture.Workspace.Plan, fixture.Workspace.Policy, nil)
	checkReturn(t, err)
	checkReturn(t, in.Close())
	checkReturn(t, owner.Release(ctx, lease))
}

// Two independent owner instances on one root: a second owner asked while the
// first is deciding must be refused, and the first must still be admitted.
func TestFleetR12_IndependentOwnersSharingRootNeverInterleave(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	var second *ActivityOwner
	var competing error
	first := newActivityOwner(t, root, "boot", 7, &hookInventory{
		view: soleView(activityWant()),
		hook: func() {
			_, competing = second.Acquire(ctx, activityWant())
		},
	})
	second = newActivityOwner(t, root, "boot", 8, &fixedInventory{view: soleView(activityWant())})
	lease, err := first.Acquire(ctx, activityWant())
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

// An exact Release is serialized with the root's activity custody, which an
// independent owner instance may hold. While that custody is held, the Release
// is refused and the lease remains; once it is released, the exact Release applies.
func TestFleetR12_ExactReleaseWaitsForIndependentCustody(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	first := newActivityOwner(t, root, "boot", 7, &fixedInventory{view: soleView(activityWant())})
	second := newActivityOwner(t, root, "boot", 8, &fixedInventory{view: soleView(activityWant())})
	lease, err := first.Acquire(ctx, activityWant())
	checkReturn(t, err)
	custody, err := lockActivity(root, true)
	checkReturn(t, err)
	if err := second.Release(ctx, lease); !errors.Is(err, ErrActivityRefused) {
		t.Fatalf("release under independent custody = %v; want refused", err)
	}
	if _, held, err := first.Recover(ctx, activityWant()); !held || err != nil {
		t.Fatalf("refused release removed the lease: held=%v err=%v", held, err)
	}
	checkReturn(t, custody.Close())
	checkReturn(t, second.Release(ctx, lease))
}

// A stale lease from another owner instance cannot end a newer exclusion.
func TestFleetR12_StaleLeaseReleaseCannotEndNewerExclusion(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	first := newActivityOwner(t, root, "boot", 7, &fixedInventory{view: soleView(activityWant())})
	second := newActivityOwner(t, root, "boot", 8, &fixedInventory{view: soleView(activityWant())})
	old, err := first.Acquire(ctx, activityWant())
	checkReturn(t, err)
	checkReturn(t, second.Release(ctx, old))
	newer, err := second.Acquire(ctx, activityWant())
	checkReturn(t, err)
	if err := first.Release(ctx, old); err == nil {
		t.Fatal("stale lease ended a newer exclusion")
	}
	if recovered, held, err := second.Recover(ctx, activityWant()); !held || err != nil || recovered != newer {
		t.Fatalf("newer exclusion lost: %+v held=%v err=%v", recovered, held, err)
	}
	checkReturn(t, second.Release(ctx, newer))
}
