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

// activityWant is the exact target identity every activity test asks to exclude.
func activityWant() ActivityIdentity {
	return ActivityIdentity{
		ExerciseID: "exercise", RequestID: "request", GrantID: "grant", LeaseID: "lease",
		HolderID: "holder", AttemptID: "attempt", MachineID: "machine", ProviderIncarnation: "incarnation",
		InstanceID: "instance", OperationID: "operation",
	}
}

// activityNow is the fixed clock every activity test reads its freshness against.
func activityNow() time.Time { return time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC) }

func soleView(id ActivityIdentity) ActivityView {
	return ActivityView{
		Running: []ActivityIdentity{id}, Complete: true, CollectionClear: true, Authenticated: true,
		ObservedAt: activityNow(), ValidUntil: activityNow().Add(time.Minute),
	}
}

func newActivityOwner(t *testing.T, root, boot string, connection uint64, inv ActivityInventory) *ActivityOwner {
	t.Helper()
	owner, err := NewActivityOwner(root, boot, connection, inv, activityNow)
	if err != nil {
		t.Fatal(err)
	}
	return owner
}

func TestActivityOwnerHoldsExactSoleTargetUntilExactRelease(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	owner := newActivityOwner(t, root, "boot", 7, &fixedInventory{view: soleView(activityWant())})

	lease, err := owner.Acquire(ctx, activityWant())
	if err != nil || !lease.Complete() || lease.Identity != activityWant() {
		t.Fatalf("acquire = %+v, %v", lease, err)
	}
	// Recovery after a lost reply or a controller restart returns the same lease without acquiring.
	recovered, held, err := owner.Recover(ctx, activityWant())
	if err != nil || !held || recovered != lease {
		t.Fatalf("recover = %+v, %v, %v; want %+v", recovered, held, err, lease)
	}
	reading, err := owner.Read(ctx, lease)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if err := reading.Check(lease, activityNow()); err != nil {
		t.Fatalf("reading under the held lease must check: %v", err)
	}
	if err := owner.Release(ctx, lease); err != nil {
		t.Fatalf("release: %v", err)
	}
	if _, held, err := owner.Recover(ctx, activityWant()); err != nil || held {
		t.Fatalf("after release recover = %v, %v; want not held", held, err)
	}
}

func TestActivityOwnerRefusesUncertainOrCompetingTargets(t *testing.T) {
	other := activityWant()
	other.AttemptID = "other"
	cases := map[string]struct {
		want ActivityIdentity
		view func(ActivityView) ActivityView
		err  error
	}{
		"incomplete identity": {want: ActivityIdentity{}, view: func(v ActivityView) ActivityView { return v }},
		"another running": {
			view: func(v ActivityView) ActivityView { v.Running = append(v.Running, other); return v },
		},
		"other sole running": {
			view: func(v ActivityView) ActivityView { v.Running = []ActivityIdentity{other}; return v },
		},
		"nothing running":    {view: func(v ActivityView) ActivityView { v.Running = nil; return v }},
		"collection pending": {view: func(v ActivityView) ActivityView { v.CollectionClear = false; return v }},
		"incomplete view":    {view: func(v ActivityView) ActivityView { v.Complete = false; return v }},
		"unauthenticated":    {view: func(v ActivityView) ActivityView { v.Authenticated = false; return v }},
		"expired view":       {view: func(v ActivityView) ActivityView { v.ValidUntil = activityNow(); return v }},
		"future view": {
			view: func(v ActivityView) ActivityView { v.ObservedAt = activityNow().Add(time.Second); return v },
		},
		"inventory failure": {view: func(v ActivityView) ActivityView { return v }, err: errors.New("unreadable")},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			want := activityWant()
			if name == "incomplete identity" {
				want = ActivityIdentity{}
			}
			inv := &fixedInventory{view: tc.view(soleView(activityWant())), err: tc.err}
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
	owner := newActivityOwner(t, root, "boot", 7, &fixedInventory{view: soleView(activityWant())})
	lease, err := owner.Acquire(ctx, activityWant())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := owner.Acquire(ctx, activityWant()); !errors.Is(err, ErrActivityRefused) {
		t.Fatalf("second acquire for the same identity = %v; want refused", err)
	}
	other := activityWant()
	other.AttemptID = "other"
	if _, err := owner.Acquire(ctx, other); !errors.Is(err, ErrActivityRefused) {
		t.Fatalf("competing acquire = %v; want refused", err)
	}
	if recovered, held, err := owner.Recover(ctx, activityWant()); err != nil || !held || recovered != lease {
		t.Fatalf("held lease changed after refused acquires: %+v %v %v", recovered, held, err)
	}
}

func TestActivityOwnerReleasesExactLeaseOnly(t *testing.T) {
	ctx := t.Context()
	owner := newActivityOwner(t, t.TempDir(), "boot", 7, &fixedInventory{view: soleView(activityWant())})
	lease, err := owner.Acquire(ctx, activityWant())
	if err != nil {
		t.Fatal(err)
	}
	stale := []ActivityLease{
		{
			Identity:   lease.Identity,
			BootID:     lease.BootID,
			Generation: lease.Generation + 1,
			Connection: lease.Connection,
		},
		{
			Identity:   lease.Identity,
			BootID:     lease.BootID,
			Generation: lease.Generation,
			Connection: lease.Connection + 1,
		},
		{Identity: lease.Identity, BootID: "other", Generation: lease.Generation, Connection: lease.Connection},
		{
			Identity:   ActivityIdentity{},
			BootID:     lease.BootID,
			Generation: lease.Generation,
			Connection: lease.Connection,
		},
	}
	for i, wrong := range stale {
		if err := owner.Release(ctx, wrong); err == nil {
			t.Fatalf("release %d of a foreign lease succeeded", i)
		}
	}
	if recovered, held, err := owner.Recover(ctx, activityWant()); err != nil || !held || recovered != lease {
		t.Fatalf("foreign release ended the exclusion: %+v %v %v", recovered, held, err)
	}
}

func TestActivityOwnerRefusesReadingAfterRelease(t *testing.T) {
	ctx := t.Context()
	owner := newActivityOwner(t, t.TempDir(), "boot", 7, &fixedInventory{view: soleView(activityWant())})
	lease, err := owner.Acquire(ctx, activityWant())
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
	inv := &fixedInventory{view: soleView(activityWant())}
	first := newActivityOwner(t, root, "boot", 7, inv)
	lease, err := first.Acquire(ctx, activityWant())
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
	recovered, held, err := restarted.Recover(ctx, activityWant())
	if err != nil || !held || recovered != lease {
		t.Fatalf("restarted recover = %+v %v %v; want the durable lease", recovered, held, err)
	}
	if _, err := restarted.Read(ctx, lease); !errors.Is(err, ErrActivityStale) {
		t.Fatalf("restarted read = %v; want stale", err)
	}
	if _, err := restarted.Acquire(ctx, activityWant()); !errors.Is(err, ErrActivityRefused) {
		t.Fatalf("restarted acquire = %v; want refused while held", err)
	}
	if err := restarted.Release(ctx, lease); err != nil {
		t.Fatalf("exact release after restart: %v", err)
	}
}

func TestActivityOwnerGenerationNeverRepeats(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	owner := newActivityOwner(t, root, "boot", 7, &fixedInventory{view: soleView(activityWant())})
	first, err := owner.Acquire(ctx, activityWant())
	if err != nil {
		t.Fatal(err)
	}
	if err := owner.Release(ctx, first); err != nil {
		t.Fatal(err)
	}
	second, err := owner.Acquire(ctx, activityWant())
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

// activityLegacyRecord is the durable record as the owner has always written it: the untagged
// json.Marshal of ActivityLease. Its keys and their order are the schema a new owner must still read and write.
const activityLegacyRecord = `{"Identity":{"ExerciseID":"exercise","RequestID":"request","GrantID":"grant",` +
	`"LeaseID":"lease","HolderID":"holder","AttemptID":"attempt","MachineID":"machine",` +
	`"ProviderIncarnation":"incarnation","InstanceID":"instance","OperationID":"operation"},` +
	`"BootID":"boot","Generation":1,"Connection":7}`

func TestActivityRecordLegacyRoundtrip(t *testing.T) {
	ctx := t.Context()
	want := ActivityLease{Identity: activityWant(), BootID: "boot", Generation: 1, Connection: 7}

	// A record written by the previous owner is read as the held lease and released exactly.
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, activityRecord), []byte(activityLegacyRecord), 0o600); err != nil {
		t.Fatal(err)
	}
	owner := newActivityOwner(t, root, "boot", 7, &fixedInventory{view: soleView(activityWant())})
	lease, held, err := owner.Recover(ctx, activityWant())
	if err != nil || !held || lease != want {
		t.Fatalf("recover legacy record = %+v, %v, %v; want %+v held", lease, held, err, want)
	}
	if err := owner.Release(ctx, lease); err != nil {
		t.Fatalf("release legacy record: %v", err)
	}

	// A record written now is byte-for-byte the legacy record, and reads back to the same lease.
	fresh := t.TempDir()
	writer := newActivityOwner(t, fresh, "boot", 7, &fixedInventory{view: soleView(activityWant())})
	acquired, err := writer.Acquire(ctx, activityWant())
	if err != nil || acquired != want {
		t.Fatalf("acquire = %+v, %v; want %+v", acquired, err, want)
	}
	written, err := os.ReadFile(filepath.Join(fresh, activityRecord))
	if err != nil {
		t.Fatal(err)
	}
	if string(written) != activityLegacyRecord {
		t.Fatalf("record bytes = %s; want the legacy record %s", written, activityLegacyRecord)
	}
	reread, held, err := writer.Recover(ctx, activityWant())
	if err != nil || !held || reread != acquired {
		t.Fatalf("recover written record = %+v, %v, %v; want %+v", reread, held, err, acquired)
	}
}

func TestActivityOwnerRefusesGenerationReachedOutsideRoot(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	outside := filepath.Join(t.TempDir(), "generation")
	if err := os.WriteFile(outside, []byte("41"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, activitySeq)); err != nil {
		t.Fatal(err)
	}
	owner := newActivityOwner(t, root, "boot", 7, &fixedInventory{view: soleView(activityWant())})
	if _, err := owner.Acquire(ctx, activityWant()); !errors.Is(err, ErrActivityRefused) {
		t.Fatalf("acquire through an escaping generation link = %v; want refused", err)
	}
	if data, err := os.ReadFile(outside); err != nil || string(data) != "41" {
		t.Fatalf("generation outside the root changed to %q, %v", data, err)
	}
	if _, held, err := owner.Recover(ctx, activityWant()); err != nil || held {
		t.Fatalf("refused acquire left a lease: held=%v err=%v", held, err)
	}
}

func TestActivityOwnerRefusesRecordReachedOutsideRoot(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	outside := filepath.Join(t.TempDir(), "record.json")
	if err := os.WriteFile(outside, []byte(activityLegacyRecord), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, activityRecord)); err != nil {
		t.Fatal(err)
	}
	owner := newActivityOwner(t, root, "boot", 7, &fixedInventory{view: soleView(activityWant())})
	lease, held, err := owner.Recover(ctx, activityWant())
	if held || !errors.Is(err, ErrActivityLost) {
		t.Fatalf("recover through an escaping record link = %+v, held=%v, %v; want lost, not held", lease, held, err)
	}
}

func TestActivityOwnerUnreadableRecordIsLostNotMissing(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, activityRecord), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	owner := newActivityOwner(t, root, "boot", 7, &fixedInventory{view: soleView(activityWant())})
	if _, held, err := owner.Recover(ctx, activityWant()); held || !errors.Is(err, ErrActivityLost) {
		t.Fatalf("recover unreadable record: held=%v err=%v; want lost, not missing", held, err)
	}
	if _, err := owner.Acquire(ctx, activityWant()); !errors.Is(err, ErrActivityRefused) {
		t.Fatalf("acquire over an unreadable record = %v; want refused", err)
	}
}

func TestActivityOwnerNewBootReadsDurableLeaseAsStale(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	inv := &fixedInventory{view: soleView(activityWant())}
	lease, err := newActivityOwner(t, root, "boot", 7, inv).Acquire(ctx, activityWant())
	if err != nil {
		t.Fatal(err)
	}
	// A reboot keeps the durable record, but no reading under the old boot's lease is current.
	rebooted := newActivityOwner(t, root, "boot-2", 7, inv)
	if recovered, held, err := rebooted.Recover(ctx, activityWant()); err != nil || !held || recovered != lease {
		t.Fatalf("recover after reboot = %+v, %v, %v; want the durable lease", recovered, held, err)
	}
	if _, err := rebooted.Read(ctx, lease); !errors.Is(err, ErrActivityStale) {
		t.Fatalf("read after reboot = %v; want stale", err)
	}
}
