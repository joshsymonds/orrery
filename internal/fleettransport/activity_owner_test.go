package fleettransport

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

type fixedInventory struct {
	view ActivityView
	err  error
}

func (f *fixedInventory) Inventory(context.Context) (ActivityView, error) { return f.view, f.err }

var activityWant = ActivityIdentity{
	ExerciseID: "exercise", RequestID: "request", GrantID: "grant", LeaseID: "lease",
	HolderID: "holder", AttemptID: "attempt", MachineID: "machine", ProviderIncarnation: "incarnation",
	InstanceID: "instance", OperationID: "operation",
}

var activityNow = time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)

func soleView(id ActivityIdentity) ActivityView {
	return ActivityView{
		Running: []ActivityIdentity{id}, Complete: true, CollectionClear: true, Authenticated: true,
		ObservedAt: activityNow, ValidUntil: activityNow.Add(time.Minute),
	}
}

func newActivityOwner(t *testing.T, root, boot string, connection uint64, inv ActivityInventory) *ActivityOwner {
	t.Helper()
	owner, err := NewActivityOwner(root, boot, connection, inv, func() time.Time { return activityNow })
	if err != nil {
		t.Fatal(err)
	}
	return owner
}

func TestActivityOwnerHoldsExactSoleTargetUntilExactRelease(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	owner := newActivityOwner(t, root, "boot", 7, &fixedInventory{view: soleView(activityWant)})

	lease, err := owner.Acquire(ctx, activityWant)
	if err != nil || !lease.Complete() || lease.Identity != activityWant {
		t.Fatalf("acquire = %+v, %v", lease, err)
	}
	// Recovery after a lost reply or a controller restart returns the same lease without acquiring.
	recovered, held, err := owner.Recover(ctx, activityWant)
	if err != nil || !held || recovered != lease {
		t.Fatalf("recover = %+v, %v, %v; want %+v", recovered, held, err, lease)
	}
	reading, err := owner.Read(ctx, lease)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if err := reading.Check(lease, activityNow); err != nil {
		t.Fatalf("reading under the held lease must check: %v", err)
	}
	if err := owner.Release(ctx, lease); err != nil {
		t.Fatalf("release: %v", err)
	}
	if _, held, err := owner.Recover(ctx, activityWant); err != nil || held {
		t.Fatalf("after release recover = %v, %v; want not held", held, err)
	}
}

func TestActivityOwnerRefusesUncertainOrCompetingTargets(t *testing.T) {
	other := activityWant
	other.AttemptID = "other"
	cases := map[string]struct {
		want ActivityIdentity
		view func(ActivityView) ActivityView
		err  error
	}{
		"incomplete identity": {want: ActivityIdentity{}, view: func(v ActivityView) ActivityView { return v }},
		"another running":     {view: func(v ActivityView) ActivityView { v.Running = append(v.Running, other); return v }},
		"other sole running":  {view: func(v ActivityView) ActivityView { v.Running = []ActivityIdentity{other}; return v }},
		"nothing running":     {view: func(v ActivityView) ActivityView { v.Running = nil; return v }},
		"collection pending":  {view: func(v ActivityView) ActivityView { v.CollectionClear = false; return v }},
		"incomplete view":     {view: func(v ActivityView) ActivityView { v.Complete = false; return v }},
		"unauthenticated":     {view: func(v ActivityView) ActivityView { v.Authenticated = false; return v }},
		"expired view":        {view: func(v ActivityView) ActivityView { v.ValidUntil = activityNow; return v }},
		"future view":         {view: func(v ActivityView) ActivityView { v.ObservedAt = activityNow.Add(time.Second); return v }},
		"inventory failure":   {view: func(v ActivityView) ActivityView { return v }, err: errors.New("unreadable")},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			want := activityWant
			if name == "incomplete identity" {
				want = ActivityIdentity{}
			}
			inv := &fixedInventory{view: tc.view(soleView(activityWant)), err: tc.err}
			owner := newActivityOwner(t, t.TempDir(), "boot", 7, inv)
			if _, err := owner.Acquire(ctx, want); !errors.Is(err, ErrActivityRefused) {
				t.Fatalf("acquire err = %v; want refused", err)
			}
			if _, held, err := owner.Recover(ctx, want); err != nil || held {
				t.Fatalf("refused acquire left a lease: held=%v err=%v", held, err)
			}
		})
	}
}

func TestActivityOwnerNeverReissuesWhileHeld(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	owner := newActivityOwner(t, root, "boot", 7, &fixedInventory{view: soleView(activityWant)})
	lease, err := owner.Acquire(ctx, activityWant)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := owner.Acquire(ctx, activityWant); !errors.Is(err, ErrActivityRefused) {
		t.Fatalf("second acquire for the same identity = %v; want refused", err)
	}
	other := activityWant
	other.AttemptID = "other"
	if _, err := owner.Acquire(ctx, other); !errors.Is(err, ErrActivityRefused) {
		t.Fatalf("competing acquire = %v; want refused", err)
	}
	if recovered, held, err := owner.Recover(ctx, activityWant); err != nil || !held || recovered != lease {
		t.Fatalf("held lease changed after refused acquires: %+v %v %v", recovered, held, err)
	}
}

func TestActivityOwnerReleasesExactLeaseOnly(t *testing.T) {
	ctx := t.Context()
	owner := newActivityOwner(t, t.TempDir(), "boot", 7, &fixedInventory{view: soleView(activityWant)})
	lease, err := owner.Acquire(ctx, activityWant)
	if err != nil {
		t.Fatal(err)
	}
	stale := []ActivityLease{
		{Identity: lease.Identity, BootID: lease.BootID, Generation: lease.Generation + 1, Connection: lease.Connection},
		{Identity: lease.Identity, BootID: lease.BootID, Generation: lease.Generation, Connection: lease.Connection + 1},
		{Identity: lease.Identity, BootID: "other", Generation: lease.Generation, Connection: lease.Connection},
		{Identity: ActivityIdentity{}, BootID: lease.BootID, Generation: lease.Generation, Connection: lease.Connection},
	}
	for i, wrong := range stale {
		if err := owner.Release(ctx, wrong); err == nil {
			t.Fatalf("release %d of a foreign lease succeeded", i)
		}
	}
	if recovered, held, err := owner.Recover(ctx, activityWant); err != nil || !held || recovered != lease {
		t.Fatalf("foreign release ended the exclusion: %+v %v %v", recovered, held, err)
	}
}

func TestActivityOwnerRefusesReadingAfterRelease(t *testing.T) {
	ctx := t.Context()
	owner := newActivityOwner(t, t.TempDir(), "boot", 7, &fixedInventory{view: soleView(activityWant)})
	lease, err := owner.Acquire(ctx, activityWant)
	if err != nil {
		t.Fatal(err)
	}
	if err := owner.Release(ctx, lease); err != nil {
		t.Fatal(err)
	}
	if _, err := owner.Read(ctx, lease); !errors.Is(err, ErrActivityRefused) {
		t.Fatalf("read after release = %v; want refused", err)
	}
}

func TestActivityOwnerDoesNotFollowExclusionAcrossOwnerProcesses(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	inv := &fixedInventory{view: soleView(activityWant)}
	first := newActivityOwner(t, root, "boot", 7, inv)
	lease, err := first.Acquire(ctx, activityWant)
	if err != nil {
		t.Fatal(err)
	}
	// A reconnect within the same owner process still reads the same lease.
	sameProcess := newActivityOwner(t, root, "boot", 7, inv)
	if _, err := sameProcess.Read(ctx, lease); err != nil {
		t.Fatalf("same-process read: %v", err)
	}
	// A new owner process keeps the exclusion durable but never reads it as current.
	restarted := newActivityOwner(t, root, "boot", 8, inv)
	recovered, held, err := restarted.Recover(ctx, activityWant)
	if err != nil || !held || recovered != lease {
		t.Fatalf("restarted recover = %+v %v %v; want the durable lease", recovered, held, err)
	}
	if _, err := restarted.Read(ctx, lease); !errors.Is(err, ErrActivityStale) {
		t.Fatalf("restarted read = %v; want stale", err)
	}
	if _, err := restarted.Acquire(ctx, activityWant); !errors.Is(err, ErrActivityRefused) {
		t.Fatalf("restarted acquire = %v; want refused while held", err)
	}
	if err := restarted.Release(ctx, lease); err != nil {
		t.Fatalf("exact release after restart: %v", err)
	}
}

func TestActivityOwnerGenerationNeverRepeats(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	owner := newActivityOwner(t, root, "boot", 7, &fixedInventory{view: soleView(activityWant)})
	first, err := owner.Acquire(ctx, activityWant)
	if err != nil {
		t.Fatal(err)
	}
	if err := owner.Release(ctx, first); err != nil {
		t.Fatal(err)
	}
	second, err := owner.Acquire(ctx, activityWant)
	if err != nil {
		t.Fatal(err)
	}
	if second.Generation <= first.Generation {
		t.Fatalf("generation reused: %d then %d", first.Generation, second.Generation)
	}
	if _, err := os.Stat(filepath.Join(root, activityRecord)); err != nil {
		t.Fatalf("durable record missing: %v", err)
	}
}

// Collection into the destination's private root waits for the same exact
// exclusion that refuses competing custody.
func TestFleetR12_ActivityExclusionRefusesCollection(t *testing.T) {
	ctx := t.Context()
	fixture := returnCase(t, 1<<20)
	root := fixture.caller
	checkReturn(t, os.MkdirAll(root, 0o700))
	owner := newActivityOwner(t, root, "boot", 7, &fixedInventory{view: soleView(activityWant)})
	lease, err := owner.Acquire(ctx, activityWant)
	if err != nil {
		t.Fatal(err)
	}
	if in, err := NewResultStore(root).Begin(ctx, fixture.Workspace.Plan, fixture.Workspace.Policy, nil); err == nil {
		_ = in.Close()
		t.Fatal("collection began under a held exclusion")
	}
	if err := owner.Release(ctx, lease); err != nil {
		t.Fatal(err)
	}
	in, err := NewResultStore(root).Begin(ctx, fixture.Workspace.Plan, fixture.Workspace.Policy, nil)
	if err != nil {
		t.Fatalf("collection after exact release: %v", err)
	}
	checkReturn(t, in.Close())
}
