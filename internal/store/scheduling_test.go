package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/delivery/scheduling/fleet"
)

// The fleet's records are shared by every Design and controller, so one of two
// writers that read the same version must lose, and no Design scan may see them.
func TestSchedulingRecordsCompareAndSwap(t *testing.T) {
	t.Parallel()
	s := openSyncStore(t)
	ctx := t.Context()
	version, data, err := s.SchedulingRecord(ctx, "fleet")
	if err != nil || version != 0 || data != nil {
		t.Fatalf("absent record = %q version %d, %v", data, version, err)
	}
	var wg sync.WaitGroup
	results := make(chan error, 2)
	for _, body := range []string{"one", "two"} {
		wg.Go(func() { results <- s.SaveSchedulingRecord(ctx, "fleet", 1, []byte(body)) })
	}
	wg.Wait()
	close(results)
	lost := 0
	for err := range results {
		if errors.Is(err, ErrSchedulingConflict) {
			lost++
		} else if err != nil {
			t.Fatal(err)
		}
	}
	if lost != 1 {
		t.Fatalf("%d writers lost the race for one version, want 1", lost)
	}
	if version, _, err = s.SchedulingRecord(ctx, "fleet"); err != nil || version != 1 {
		t.Fatalf("version %d, %v; want 1", version, err)
	}
	if err = s.SaveSchedulingRecord(ctx, "fleet", 2, []byte("three")); err != nil {
		t.Fatal(err)
	}
	if err = s.SaveSchedulingRecord(ctx, "fleet", 2, []byte("stale")); !errors.Is(err, ErrSchedulingConflict) {
		t.Fatalf("stale write: %v", err)
	}
	version, data, err = s.SchedulingRecord(ctx, "fleet")
	if err != nil || version != 2 || string(data) != "three" {
		t.Fatalf("record = %q version %d, %v", data, version, err)
	}
	if err = s.SaveSchedulingRecord(ctx, "fleet", 4, []byte("skipped")); !errors.Is(err, ErrSchedulingConflict) {
		t.Fatalf("skipped version: %v", err)
	}
	ids, err := s.OpenDeliveryIDs(ctx)
	if err != nil || len(ids) != 0 {
		t.Fatalf("Design scan lists %v, %v", ids, err)
	}
}

// Count bytea payloads crossing the SQL boundary, including writes.
type measuredLedger struct {
	db            *Store
	read, written int
	historyBytes  int
	loseReply     bool
}

func (m *measuredLedger) Load(ctx context.Context) (int64, []byte, error) {
	v, data, err := m.db.SchedulingRecord(ctx, "fleet")
	m.read += len(data)
	return v, data, err
}

func (m *measuredLedger) Save(ctx context.Context, v int64, data []byte) error {
	m.written += len(data)
	return m.db.SaveSchedulingRecord(ctx, "fleet", v, data)
}

func TestSchedulingLedgerTransfer(t *testing.T) {
	ctx := t.Context()
	m := &measuredLedger{db: openSyncStore(t)}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	accounts := map[string]fleet.Reservation{}
	for i := range 1000 {
		id := fmt.Sprintf("old-%d", i)
		accounts[id] = fleet.Reservation{Request: fleet.Request{ID: id}, Phase: fleet.Released}
	}
	data, err := json.Marshal(map[string]any{"schema": 1, "settled": accounts})
	must(err)
	must(m.Save(ctx, 1, data))
	restart := func() *fleet.Ledger { return fleet.New(m, fleet.DefaultPolicy(), time.Now) }
	l := restart()
	q := fleet.Request{
		ID:       "waiting",
		Design:   "design",
		Project:  "orrery",
		Platform: "linux/amd64",
		Need:     fleet.Resources{MilliCPU: 1000, Memory: 1 << 30},
		Expected: time.Minute,
		Limit:    time.Hour,
	}
	must(l.Enqueue(ctx, q))
	must(l.SetBudget(ctx, "design", 1))
	m.read, m.written, m.historyBytes = 0, 0, 0
	for range 3 {
		_, ok, err := l.Lookup(ctx, q.ID)
		must(err)
		if ok {
			t.Fatal("queued reservation")
		}
		must(l.SetBudget(ctx, "design", 1))
		must(l.Enqueue(ctx, q))
		_, err = l.Active(ctx)
		must(err)
	}
	t.Logf("legacy %d bytes, warm reads %d writes %d", len(data), m.read, m.written)
	if m.read != 0 || m.written != 0 {
		t.Error("unchanged version transferred payload")
	}
	peer := restart()
	_, err = peer.Active(ctx)
	must(err)
	m.read, m.written, m.historyBytes = 0, 0, 0
	must(l.SetBudget(ctx, "design", 2))
	snap, err := peer.Active(ctx)
	must(err)
	if len(snap.Budgets) != 1 || snap.Budgets[0].LimitMicros != 2 {
		t.Fatal("peer missed changed budget")
	}
	t.Logf("budget change and peer refresh read %d wrote %d", m.read, m.written)
	if m.read == 0 || m.written == 0 || m.historyBytes != 0 {
		t.Error("active change should transfer only active state")
	}
	for _, reader := range []*fleet.Ledger{peer, restart()} {
		r, ok, err := reader.Lookup(ctx, "old-999")
		must(err)
		if !ok || r.Request.ID != "old-999" {
			t.Fatal("lost history")
		}
	}
}

func (m *measuredLedger) LoadFleetParts(ctx context.Context, v, h int64) (int64, int64, []byte, []byte, error) {
	version, hv, active, history, err := m.db.FleetParts(ctx, v, h)
	m.historyBytes += len(history)
	m.read += len(active) + len(history)
	return version, hv, active, history, err
}

func (m *measuredLedger) SaveFleetParts(ctx context.Context, v int64, active, history []byte) error {
	m.historyBytes += len(history)
	m.written += len(active) + len(history)
	err := m.db.WriteFleetParts(ctx, v, active, history)
	if err == nil && m.loseReply {
		m.loseReply = false
		return ErrCommitUnknown
	}
	return err
}

func TestSchedulingLedgerLostHistoryReply(t *testing.T) {
	ctx := t.Context()
	m := &measuredLedger{db: openSyncStore(t)}
	restart := func() *fleet.Ledger { return fleet.New(m, fleet.DefaultPolicy(), time.Now) }
	if err := m.Save(ctx, 1, []byte(`{"schema":1,"settled":{"old":{"request":{"id":"old"}}}}`)); err != nil {
		t.Fatal(err)
	}
	writer, peer := restart(), restart()
	if err := writer.SetBudget(ctx, "design", 1); err != nil {
		t.Fatal(err)
	}
	if err := m.db.WriteFleetParts(ctx, 2, []byte("stale"), []byte("{}")); !errors.Is(err, ErrSchedulingConflict) {
		t.Fatalf("stale save: %v", err)
	}
	if _, ok, err := peer.Lookup(ctx, "old"); err != nil || !ok {
		t.Fatalf("missing account before prune: %v", err)
	}
	m.loseReply = true
	if _, err := writer.Prune(ctx, time.Now()); !errors.Is(err, ErrCommitUnknown) {
		t.Fatalf("prune: %v", err)
	}
	for _, reader := range []*fleet.Ledger{writer, peer, restart()} {
		if _, ok, err := reader.Lookup(ctx, "old"); err != nil || ok {
			t.Fatalf("pruned account survived: %v", err)
		}
	}
}
