package store_test

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/store/pgtest"
	"github.com/joshsymonds/orrery/internal/storetest"
)

// openDeviceStore opens a migrated store file at path that holds no rows, and closes it when the test ends.
func openDeviceStore(t *testing.T, path string) *store.Store {
	t.Helper()
	ctx := t.Context()
	storetest.Seed(t, path)
	s, err := store.Open(ctx, path, store.NoSync())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	return s
}

// rawStore opens a raw handle on the store file at path, for the rows the store's methods do not return, and closes it
// when the test ends.
func rawStore(t *testing.T, path string) *sql.DB {
	t.Helper()
	raw := pgtest.Admin(t, path)
	t.Cleanup(func() {
		if err := raw.Close(); err != nil {
			t.Errorf("close raw handle: %v", err)
		}
	})
	return raw
}

// scalarOf returns the one integer query selects from raw, with args.
func scalarOf(t *testing.T, raw *sql.DB, query string, args ...any) int64 {
	t.Helper()
	var n int64
	if err := raw.QueryRow(query, args...).Scan(&n); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return n
}

// selectAll returns the value of the one column query selects from raw, of each row, in the order query returns them.
func selectAll[T any](t *testing.T, raw *sql.DB, query string) []T {
	t.Helper()
	rows, err := raw.Query(query)
	if err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	defer func() {
		if err := rows.Close(); err != nil {
			t.Errorf("close rows of %s: %v", query, err)
		}
	}()
	var values []T
	for rows.Next() {
		var value T
		if err := rows.Scan(&value); err != nil {
			t.Fatalf("scan rows of %s: %v", query, err)
		}
		values = append(values, value)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read rows of %s: %v", query, err)
	}
	return values
}

// assertDevice fails unless got is want, comparing the times by instant.
func assertDevice(t *testing.T, got, want store.Device) {
	t.Helper()
	sameTimes := got.Created.Equal(want.Created) && got.LastSeen.Equal(want.LastSeen)
	if got.ID != want.ID || got.User != want.User || got.Kind != want.Kind || got.Name != want.Name || !sameTimes {
		t.Fatalf("device = %+v, want %+v", got, want)
	}
}

// seqsOf returns the Seq of each item, in order.
func seqsOf(items []store.DeviceItem) []int64 {
	seqs := make([]int64, 0, len(items))
	for _, item := range items {
		seqs = append(seqs, item.Seq)
	}
	return seqs
}

func TestStoreDeviceRegister(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "orrery.db")
	s := openDeviceStore(t, path)
	raw := rawStore(t, path)
	created := time.Unix(1700000000, 0)
	later := created.Add(time.Minute)

	first, err := s.RegisterDevice(ctx, "dev-1", "alice@example.com", "web", "Laptop", created)
	if err != nil {
		t.Fatalf("RegisterDevice: %v", err)
	}
	assertDevice(t, first, store.Device{
		ID: "dev-1", User: "alice@example.com", Kind: "web", Name: "Laptop", Created: created, LastSeen: created,
	})

	again, err := s.RegisterDevice(ctx, "dev-1", "alice@example.com", "web", "Laptop", later)
	if err != nil {
		t.Fatalf("repeated RegisterDevice: %v", err)
	}
	assertDevice(t, again, store.Device{
		ID: "dev-1", User: "alice@example.com", Kind: "web", Name: "Laptop", Created: created, LastSeen: later,
	})
	if n := scalarOf(t, raw, `SELECT count(*) FROM devices`); n != 1 {
		t.Errorf("devices rows after a repeat = %d, want 1", n)
	}
	if n := scalarOf(t, raw, `SELECT count(*) FROM users`); n != 1 {
		t.Errorf("users rows after a repeat = %d, want 1", n)
	}

	renamed, err := s.RegisterDevice(ctx, "dev-1", "alice@example.com", "android", "Phone", later.Add(time.Minute))
	if err != nil {
		t.Fatalf("RegisterDevice with a new name: %v", err)
	}
	assertDevice(t, renamed, store.Device{
		ID: "dev-1", User: "alice@example.com", Kind: "android", Name: "Phone", Created: created,
		LastSeen: later.Add(time.Minute),
	})

	queued, err := s.QueueDeviceItem(ctx, "dev-1", "alert", "a1", created)
	if err != nil {
		t.Fatalf("QueueDeviceItem: %v", err)
	}
	itemsBefore, err := s.DeviceItems(ctx, "dev-1", 0, 10)
	if err != nil {
		t.Fatalf("DeviceItems before the other login: %v", err)
	}

	_, err = s.RegisterDevice(ctx, "dev-1", "bob@example.com", "web", "Stolen", later.Add(2*time.Minute))
	if !errors.Is(err, store.ErrDeviceOfAnotherLogin) {
		t.Fatalf("RegisterDevice by another login error = %v, want ErrDeviceOfAnotherLogin", err)
	}
	held, err := s.Device(ctx, "dev-1")
	if err != nil {
		t.Fatalf("Device after the other login: %v", err)
	}
	assertDevice(t, held, renamed)
	if n := scalarOf(t, raw, `SELECT count(*) FROM users WHERE login = $1`, "bob@example.com"); n != 0 {
		t.Errorf("users rows for the other login = %d, want 0", n)
	}
	if n := scalarOf(t, raw, `SELECT count(*) FROM users`); n != 1 {
		t.Errorf("users rows after the other login = %d, want 1", n)
	}
	itemsAfter, err := s.DeviceItems(ctx, "dev-1", 0, 10)
	if err != nil {
		t.Fatalf("DeviceItems after the other login: %v", err)
	}
	if !slices.Equal(seqsOf(itemsAfter), seqsOf(itemsBefore)) || len(itemsAfter) != 1 || itemsAfter[0].Seq != queued {
		t.Errorf("items after the other login = %+v, want %+v", itemsAfter, itemsBefore)
	}

	mine, err := s.DevicesOf(ctx, "alice@example.com")
	if err != nil {
		t.Fatalf("DevicesOf: %v", err)
	}
	if len(mine) != 1 || mine[0].ID != "dev-1" {
		t.Errorf("DevicesOf alice = %+v, want only dev-1", mine)
	}
}

func TestStoreDeviceItems(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "orrery.db")
	s := openDeviceStore(t, path)
	raw := rawStore(t, path)
	created := time.Unix(1700000000, 0)
	if _, err := s.RegisterDevice(ctx, "dev-1", "alice@example.com", "web", "Laptop", created); err != nil {
		t.Fatalf("RegisterDevice: %v", err)
	}

	seqs := make([]int64, 0, 3)
	for _, queued := range []struct{ kind, item string }{{"alert", "a1"}, {"receipt", "r1"}, {"cleared", "c1"}} {
		seq, err := s.QueueDeviceItem(ctx, "dev-1", queued.kind, queued.item, created)
		if err != nil {
			t.Fatalf("QueueDeviceItem %s: %v", queued.item, err)
		}
		seqs = append(seqs, seq)
	}
	if !slices.IsSorted(seqs) || seqs[0] == seqs[1] || seqs[1] == seqs[2] {
		t.Fatalf("QueueDeviceItem seqs = %v, want rising", seqs)
	}

	page, err := s.DeviceItems(ctx, "dev-1", 0, 2)
	if err != nil {
		t.Fatalf("DeviceItems: %v", err)
	}
	if !slices.Equal(seqsOf(page), seqs[:2]) {
		t.Fatalf("DeviceItems limit 2 seqs = %v, want %v", seqsOf(page), seqs[:2])
	}
	if page[0].Kind != "alert" || page[0].Item != "a1" {
		t.Errorf("DeviceItems[0] = %+v, want the alert a1", page[0])
	}
	if !page[0].Queued.Equal(created) || !page[0].Settled.IsZero() {
		t.Errorf("DeviceItems[0] = %+v, want queued at %v and unsettled", page[0], created)
	}
	rest, err := s.DeviceItems(ctx, "dev-1", seqs[1], 10)
	if err != nil {
		t.Fatalf("DeviceItems after a cursor: %v", err)
	}
	if !slices.Equal(seqsOf(rest), seqs[2:]) {
		t.Errorf("DeviceItems after %d seqs = %v, want %v", seqs[1], seqsOf(rest), seqs[2:])
	}

	settled, err := s.SettleDeviceItem(ctx, "dev-1", "receipt", "r1", created.Add(time.Minute))
	if err != nil || !settled {
		t.Fatalf("SettleDeviceItem = %v, %v, want true, nil", settled, err)
	}
	again, err := s.SettleDeviceItem(ctx, "dev-1", "receipt", "r1", created.Add(2*time.Minute))
	if err != nil || again {
		t.Errorf("SettleDeviceItem of a settled item = %v, %v, want false, nil", again, err)
	}
	unsettled, err := s.DeviceItems(ctx, "dev-1", 0, 10)
	if err != nil {
		t.Fatalf("DeviceItems after a settle: %v", err)
	}
	if !slices.Equal(seqsOf(unsettled), []int64{seqs[0], seqs[2]}) {
		t.Errorf("DeviceItems after settling r1 = %v, want %v", seqsOf(unsettled), []int64{seqs[0], seqs[2]})
	}

	if _, err := s.QueueDeviceItem(ctx, "missing", "alert", "a2", created); !errors.Is(err, store.ErrDeviceNotFound) {
		t.Errorf("QueueDeviceItem for an unknown device error = %v, want ErrDeviceNotFound", err)
	}
	// r1 is settled and a1 is not. Neither is queued again, however often a caller repeats it.
	for item, want := range map[string]bool{"r1": false, "a1": false, "a2": true} {
		kind := map[string]string{"r1": "receipt"}[item]
		if kind == "" {
			kind = "alert"
		}
		for _, first := range []bool{want, false} {
			if got, err := s.QueueDeviceItemOnce(ctx, "dev-1", kind, item, created); err != nil || got != first {
				t.Errorf("QueueDeviceItemOnce %s = %v, %v, want %v, nil", item, got, err, first)
			}
		}
	}
	if _, err := s.QueueDeviceItemOnce(
		ctx,
		"missing",
		"alert",
		"a2",
		created,
	); !errors.Is(
		err,
		store.ErrDeviceNotFound,
	) {
		t.Errorf("QueueDeviceItemOnce for an unknown device error = %v, want ErrDeviceNotFound", err)
	}
	if n := scalarOf(t, raw, `SELECT count(*) FROM device_inbox WHERE device = $1`, "missing"); n != 0 {
		t.Errorf("items queued for an unknown device = %d, want 0", n)
	}
}

func TestStoreDeviceAck(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "orrery.db")
	s := openDeviceStore(t, path)
	raw := rawStore(t, path)
	created := time.Unix(1700000000, 0)
	if _, err := s.RegisterDevice(ctx, "dev-1", "alice@example.com", "web", "Laptop", created); err != nil {
		t.Fatalf("RegisterDevice: %v", err)
	}

	seqs := make([]int64, 0, 4)
	for _, item := range []string{"a1", "a2", "a3", "a4"} {
		seq, err := s.QueueDeviceItem(ctx, "dev-1", "alert", item, created)
		if err != nil {
			t.Fatalf("QueueDeviceItem %s: %v", item, err)
		}
		seqs = append(seqs, seq)
	}
	firstSettled := created.Add(time.Minute)
	if ok, err := s.SettleDeviceItem(ctx, "dev-1", "alert", "a1", firstSettled); err != nil || !ok {
		t.Fatalf("SettleDeviceItem a1 = %v, %v, want true, nil", ok, err)
	}

	acked := created.Add(time.Hour)
	items, err := s.AckDeviceItems(ctx, "dev-1", seqs[1], acked)
	if err != nil {
		t.Fatalf("AckDeviceItems through %d: %v", seqs[1], err)
	}
	if !slices.Equal(seqsOf(items), seqs[1:2]) {
		t.Fatalf("AckDeviceItems through %d returned seqs %v, want %v", seqs[1], seqsOf(items), seqs[1:2])
	}
	if !items[0].Settled.Equal(acked) {
		t.Errorf("acked item settled at %v, want %v", items[0].Settled, acked)
	}

	rest, err := s.DeviceItems(ctx, "dev-1", 0, 10)
	if err != nil {
		t.Fatalf("DeviceItems after the ack: %v", err)
	}
	if !slices.Equal(seqsOf(rest), seqs[2:]) {
		t.Errorf("unsettled items after the ack = %v, want %v", seqsOf(rest), seqs[2:])
	}
	if n := scalarOf(t, raw, `SELECT settled FROM device_inbox WHERE id = $1`, seqs[0]); n != firstSettled.Unix() {
		t.Errorf("a1 settled = %d, want %d: an earlier settle must stand", n, firstSettled.Unix())
	}
	dev, err := s.Device(ctx, "dev-1")
	if err != nil {
		t.Fatalf("Device after the ack: %v", err)
	}
	if !dev.LastSeen.Equal(acked) {
		t.Errorf("last_seen after the ack = %v, want %v", dev.LastSeen, acked)
	}

	all, err := s.AckDeviceItems(ctx, "dev-1", seqs[3], acked.Add(time.Minute))
	if err != nil {
		t.Fatalf("AckDeviceItems through %d: %v", seqs[3], err)
	}
	if !slices.Equal(seqsOf(all), seqs[2:]) {
		t.Errorf("second AckDeviceItems returned seqs %v, want %v in seq order", seqsOf(all), seqs[2:])
	}
}

func TestStoreDeviceForget(t *testing.T) {
	t.Parallel()
	base := time.Unix(1700000000, 0)
	cutoff := base.Add(time.Hour)

	t.Run("ForgetDevices", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		path := filepath.Join(t.TempDir(), "orrery.db")
		s := openDeviceStore(t, path)
		raw := rawStore(t, path)
		for _, id := range []string{"open-old", "gone-old", "idle-old"} {
			if _, err := s.RegisterDevice(ctx, id, "alice@example.com", "web", id, base); err != nil {
				t.Fatalf("RegisterDevice %s: %v", id, err)
			}
		}
		recent := cutoff.Add(time.Minute)
		if _, err := s.RegisterDevice(ctx, "recent", "alice@example.com", "web", "recent", recent); err != nil {
			t.Fatalf("RegisterDevice recent: %v", err)
		}
		for _, queue := range []struct{ device, item string }{
			{"gone-old", "g1"}, {"gone-old", "g2"}, {"gone-old", "g3"}, {"open-old", "o1"}, {"recent", "r1"},
		} {
			if _, err := s.QueueDeviceItem(ctx, queue.device, "alert", queue.item, base); err != nil {
				t.Fatalf("QueueDeviceItem %s: %v", queue.item, err)
			}
		}

		forget := func(open []string, limit, want int) {
			t.Helper()
			got, err := s.ForgetDevices(ctx, cutoff, open, limit)
			if err != nil {
				t.Fatalf("ForgetDevices limit %d: %v", limit, err)
			}
			if got != want {
				t.Fatalf("ForgetDevices limit %d deleted %d, want %d", limit, got, want)
			}
		}
		keep := []string{"open-old"}

		forget(keep, 2, 2)
		if n := scalarOf(t, raw, `SELECT count(*) FROM device_inbox WHERE device = $1`, "gone-old"); n != 1 {
			t.Errorf("items of gone-old after the first call = %d, want 1", n)
		}
		if n := scalarOf(t, raw, `SELECT count(*) FROM devices WHERE id = $1`, "gone-old"); n != 1 {
			t.Errorf("devices row of gone-old = %d rows while its items remain, want 1", n)
		}
		forget(keep, 2, 1)
		if n := scalarOf(t, raw, `SELECT count(*) FROM device_inbox WHERE device = $1`, "gone-old"); n != 0 {
			t.Errorf("items of gone-old after the second call = %d, want 0", n)
		}
		forget(keep, 1, 1)
		forget(keep, 1, 1)
		forget(keep, 1, 0)
		ids := selectAll[string](t, raw, `SELECT id FROM devices ORDER BY id`)
		if !slices.Equal(ids, []string{"open-old", "recent"}) {
			t.Errorf("devices after forgetting = %v, want the open and the recent device", ids)
		}
		if n := scalarOf(t, raw, `SELECT count(*) FROM device_inbox`); n != 2 {
			t.Errorf("items after forgetting = %d, want the open device's and the recent device's", n)
		}

		if _, err := s.ForgetDevices(ctx, cutoff, keep, 0); err == nil {
			t.Errorf("ForgetDevices limit 0 returned no error, want one: a negative LIMIT would delete every row")
		}

		// A nil open keeps no device, so the open device goes too, then its row, and the recent device stays.
		forget(nil, 10, 1)
		forget(nil, 10, 1)
		forget(nil, 10, 0)
		ids = selectAll[string](t, raw, `SELECT id FROM devices ORDER BY id`)
		if !slices.Equal(ids, []string{"recent"}) {
			t.Errorf("devices after forgetting with a nil open = %v, want the recent device", ids)
		}
	})

	t.Run("PruneAckedDeviceItems", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		path := filepath.Join(t.TempDir(), "orrery.db")
		s := openDeviceStore(t, path)
		raw := rawStore(t, path)
		if _, err := s.RegisterDevice(ctx, "dev-p", "alice@example.com", "web", "Laptop", base); err != nil {
			t.Fatalf("RegisterDevice: %v", err)
		}
		seqs := make([]int64, 0, 4)
		for _, item := range []string{"p1", "p2", "p3", "p4"} {
			seq, err := s.QueueDeviceItem(ctx, "dev-p", "alert", item, base)
			if err != nil {
				t.Fatalf("QueueDeviceItem %s: %v", item, err)
			}
			seqs = append(seqs, seq)
		}
		// p1 and p2 settle before the cutoff, p3 settles after it, and p4 stays unsettled.
		settles := []struct {
			item string
			at   time.Time
		}{
			{"p1", base.Add(10 * time.Second)},
			{"p2", base.Add(20 * time.Second)},
			{"p3", cutoff.Add(time.Second)},
		}
		for _, settle := range settles {
			if ok, err := s.SettleDeviceItem(ctx, "dev-p", "alert", settle.item, settle.at); err != nil || !ok {
				t.Fatalf("SettleDeviceItem %s = %v, %v, want true, nil", settle.item, ok, err)
			}
		}

		for _, want := range []int{1, 1, 0} {
			got, err := s.PruneAckedDeviceItems(ctx, cutoff, 1)
			if err != nil {
				t.Fatalf("PruneAckedDeviceItems: %v", err)
			}
			if got != want {
				t.Fatalf("PruneAckedDeviceItems limit 1 deleted %d, want %d", got, want)
			}
		}
		kept := selectAll[int64](t, raw, `SELECT id FROM device_inbox ORDER BY id`)
		if !slices.Equal(kept, seqs[2:]) {
			t.Errorf("items after pruning = %v, want the settled-after-cutoff and the unsettled %v", kept, seqs[2:])
		}
		if _, err := s.PruneAckedDeviceItems(ctx, cutoff, 0); err == nil {
			t.Errorf("PruneAckedDeviceItems limit 0 returned no error, want one: a negative LIMIT deletes every row")
		}
	})
}

func TestStoreDeviceReader(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "orrery.db")
	s := openDeviceStore(t, path)
	created := time.Unix(1700000000, 0)
	if _, err := s.RegisterDevice(ctx, "dev-r", "alice@example.com", "web", "Desk", created); err != nil {
		t.Fatalf("RegisterDevice: %v", err)
	}

	r := store.NewReader(path)
	got, err := r.Device(ctx, "dev-r")
	if err != nil {
		t.Fatalf("Reader.Device: %v", err)
	}
	assertDevice(t, got, store.Device{
		ID: "dev-r", User: "alice@example.com", Kind: "web", Name: "Desk", Created: created, LastSeen: created,
	})
	if _, err := r.Device(ctx, "unknown"); !errors.Is(err, store.ErrDeviceNotFound) {
		t.Errorf("Reader.Device of an unknown device error = %v, want ErrDeviceNotFound", err)
	}
}
