package store

import (
	"context"
	"path/filepath"
	"slices"
	"testing"
	"time"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// TestFleetIsProtobufStoreKeepsKindAsEnumNumber shows that the host inbox keeps the kind of each item as the
// WorkKind's enum number in an integer column, not as its name, and that UnsettledWork reads each item back with that
// same WorkKind. The compiler fixes the type of InboxItem.Kind; this checks the stored form, which it cannot.
func TestFleetIsProtobufStoreKeepsKindAsEnumNumber(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openWriterAt(t, filepath.Join(t.TempDir(), "orrery.db"))
	queued := time.Unix(1700006000, 0)
	const host = "b"

	type queuedKind struct {
		id   int64
		kind fleetv1.WorkKind
	}
	numbers := make([]int32, 0, len(fleetv1.WorkKind_name))
	for number := range fleetv1.WorkKind_name {
		numbers = append(numbers, number)
	}
	slices.Sort(numbers)
	var queuedKinds []queuedKind
	for i, number := range numbers {
		kind := fleetv1.WorkKind(number)
		if kind == fleetv1.WorkKind_WORK_KIND_UNSPECIFIED {
			continue
		}
		at := queued.Add(time.Duration(i) * time.Second)
		id, err := s.QueueWork(ctx, host, kind, WorkOwner{}, []byte(kind.String()), at)
		if err != nil {
			t.Fatalf("QueueWork %s: %v", kind, err)
		}
		queuedKinds = append(queuedKinds, queuedKind{id: id, kind: kind})
	}
	if len(queuedKinds) == 0 {
		t.Fatal("fleetv1.WorkKind_name has no kind other than WORK_KIND_UNSPECIFIED")
	}

	for _, item := range queuedKinds {
		var storedType string
		var stored int64
		if err := s.db.QueryRowContext(ctx, `SELECT pg_typeof(kind)::text, kind FROM host_inbox WHERE id = $1`, item.id).
			Scan(
				&storedType, &stored); err != nil {
			t.Fatalf("read kind of item %d: %v", item.id, err)
		}
		if storedType != "bigint" || stored != int64(item.kind) {
			t.Errorf("item %d kind is stored as %s %d, want integer %d (%s)",
				item.id, storedType, stored, int64(item.kind), item.kind)
		}
	}

	items, err := s.UnsettledWork(ctx, host)
	if err != nil {
		t.Fatalf("UnsettledWork: %v", err)
	}
	if len(items) != len(queuedKinds) {
		t.Fatalf("UnsettledWork has %d items, want %d", len(items), len(queuedKinds))
	}
	for i, item := range items {
		if item.ID != queuedKinds[i].id || item.Kind != queuedKinds[i].kind {
			t.Errorf("UnsettledWork item %d is id %d kind %s, want id %d kind %s",
				i, item.ID, item.Kind, queuedKinds[i].id, queuedKinds[i].kind)
		}
	}
}
