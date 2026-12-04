package telemetry_test

import (
	"path/filepath"
	"testing"
	"time"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
	"github.com/joshsymonds/orrery/internal/telemetry"
)

// inboxNowUnix is the unix second the inbox gauge's clock reads in TestInboxFullnessGaugePerHeardHost.
const inboxNowUnix = 1_700_000_000

// TestInboxFullnessGaugePerHeardHost collects the host inbox gauge over a store whose hosts are: gnomon, online, with
// untaken items queued 120 s and 10 s ago; wren, online, with none; kestrel, offline, last heard 61 s ago, with an item
// queued 200 s ago; and lark, never heard, with an item queued 300 s ago. The gauge has one series for each online
// host, at the age of its oldest untaken item: gnomon at 120 s, and wren at 0. Kestrel and lark have no series.
func TestInboxFullnessGaugePerHeardHost(t *testing.T) {
	t.Parallel()
	now := time.Unix(inboxNowUnix, 0)
	path := filepath.Join(t.TempDir(), "orrery.db")
	storetest.Seed(t, path)
	s, err := store.Open(t.Context(), path, storetest.NoSync())
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	heartbeat := []byte("synthetic-heartbeat")
	for _, report := range []struct {
		host  string
		heard time.Time
	}{
		{host: "gnomon", heard: now},
		{host: "wren", heard: now},
		{host: "kestrel", heard: now.Add(-61 * time.Second)},
	} {
		if err = s.SaveHostReport(t.Context(), report.host, report.heard, heartbeat); err != nil {
			t.Fatalf("SaveHostReport of %s: %v", report.host, err)
		}
	}
	for _, item := range []struct {
		host   string
		queued time.Time
	}{
		{host: "gnomon", queued: now.Add(-120 * time.Second)},
		{host: "gnomon", queued: now.Add(-10 * time.Second)},
		{host: "kestrel", queued: now.Add(-200 * time.Second)},
		{host: "lark", queued: now.Add(-300 * time.Second)},
	} {
		work := []byte("synthetic-work")
		if _, err = s.QueueWork(
			t.Context(),
			item.host,
			fleetv1.WorkKind_WORK_KIND_SCREEN,
			store.WorkOwner{},
			work,
			item.queued,
		); err != nil {
			t.Fatalf("QueueWork for %s: %v", item.host, err)
		}
	}
	if err = s.Close(); err != nil {
		t.Fatalf("Close store: %v", err)
	}

	p, err := telemetry.New()
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	reader := store.NewReader(path)
	if _, err = telemetry.NewDaemon(t.Context(), p, now,
		telemetry.WithInbox(reader, func() time.Time { return now })); err != nil {
		t.Fatalf("NewDaemon: %v", err)
	}

	families := scrape(t, p)
	family, ok := families["orrery_host_inbox_oldest_age_seconds"]
	if !ok {
		t.Fatal("scrape has no orrery_host_inbox_oldest_age_seconds family")
	}
	if got := len(family.GetMetric()); got != 2 {
		t.Fatalf("orrery_host_inbox_oldest_age_seconds series = %d, want 2: one per online host", got)
	}
	const name = "orrery_host_inbox_oldest_age_seconds"
	if got := sample(t, families, name, map[string]string{"host": "gnomon"}); got != 120 {
		t.Fatalf("%s{host=gnomon} = %v, want 120", name, got)
	}
	if got := sample(t, families, name, map[string]string{"host": "wren"}); got != 0 {
		t.Fatalf("%s{host=wren} = %v, want 0", name, got)
	}
}
