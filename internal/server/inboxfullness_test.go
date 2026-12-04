package server_test

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/hosts"
	"github.com/joshsymonds/orrery/internal/hoststatus"
	"github.com/joshsymonds/orrery/internal/server"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

const (
	// inboxHostD and inboxHostE are two more hosts.toml hosts of TestInboxFullnessHostEntryFields.
	inboxHostD = "d"
	inboxHostE = "e"
	// inboxKind is the kind of every item the inbox tests queue.
	inboxKind = fleetv1.WorkKind_WORK_KIND_SCREEN
	// inboxController names the controller of TestInboxFullnessHostEntryFields, which has its own hosts.toml.
	inboxController = "inbox-controller"
)

// queuedItem is one untaken inbox item that a test queues for host, at queued.
type queuedItem struct {
	host   string
	queued time.Time
}

// seedInbox writes a store at a temporary path with each of reports stored as its host's last report and each of items
// queued, and returns the path. The store is a copy of an image that holds the same reports and items, which the test
// binary makes once for each set.
func seedInbox(t *testing.T, reports []storedReport, items []queuedItem) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "orrery.db")
	storetest.SeedFilled(t, path, inboxKey(t, reports, items), func(ctx context.Context, s *store.Store) error {
		if err := reportFill(t, reports)(ctx, s); err != nil {
			return err
		}
		for _, item := range items {
			if _, err := s.QueueWork(
				ctx,
				item.host,
				inboxKind,
				store.WorkOwner{},
				[]byte("synthetic-work"),
				item.queued,
			); err != nil {
				return fmt.Errorf("QueueWork for %s: %w", item.host, err)
			}
		}
		return nil
	})
	return path
}

// inboxKey returns the key of the store image of seedInbox: the reports, then each queued item's host and the unix
// nanosecond it was queued at. Calls that store the same reports and items share a key.
func inboxKey(t *testing.T, reports []storedReport, items []queuedItem) string {
	t.Helper()
	var key strings.Builder
	key.WriteString("server inbox ")
	key.WriteString(reportsKey(t, reports))
	for _, item := range items {
		fmt.Fprintf(&key, "\nqueued %s %d", item.host, item.queued.UnixNano())
	}
	return key.String()
}

// TestInboxFullnessHostEntryFields answers Host.Status over five hosts.toml hosts, against a store that holds their
// reports and untaken inbox items, judged at reportNow. Host b is online with two untaken items, the older queued 90 s
// ago, so it is waiting. Host c is online with one item queued exactly 60 s ago, which is not over
// fleetctl.WaitingAfter, so it is not waiting. Host d is offline, last heard 61 s ago, with one item queued 300 s ago:
// it reads unreachable with its queued count and its age, and is not waiting. Host e is online with no untaken item, so
// it shows neither.
func TestInboxFullnessHostEntryFields(t *testing.T) {
	t.Parallel()
	file := loadHostsFile(t, inboxController, []hosts.Host{
		{Name: statusHostB, Address: refusedAddress(t)},
		{Name: statusHostC, Address: refusedAddress(t)},
		{Name: inboxHostD, Address: refusedAddress(t)},
		{Name: inboxHostE, Address: refusedAddress(t)},
	})
	path := seedInbox(t, []storedReport{
		{host: statusHostB, heard: time.Unix(reportUnix, 0),
			heartbeat: statusHeartbeat(), load: statusBLoad, memory: statusBMemory},
		{host: statusHostC, heard: time.Unix(reportUnix, 0),
			heartbeat: statusHeartbeat(), load: statusCLoad, memory: statusCMemory},
		{host: inboxHostD, heard: time.Unix(reportStaleUnix, 0),
			heartbeat: statusHeartbeat(), load: statusCLoad, memory: statusCMemory},
		{host: inboxHostE, heard: time.Unix(reportUnix, 0),
			heartbeat: statusHeartbeat(), load: statusBLoad, memory: statusBMemory},
	}, []queuedItem{
		{host: statusHostB, queued: time.Unix(reportUnix-90, 0)},
		{host: statusHostB, queued: time.Unix(reportUnix-10, 0)},
		{host: statusHostC, queued: time.Unix(reportUnix-60, 0)},
		{host: inboxHostD, queued: time.Unix(reportUnix-300, 0)},
	})
	handler := statusHandler(t, server.Config{
		HostName:   inboxController,
		HostStatus: hoststatus.New(writeHostStatusScript(t, "[]", 0), statusNow, time.Minute),
		LocalLoad:  statusLocal(),
		Hosts:      statusHostNames(file),
		Sessions:   store.NewReader(path),
		Now:        reportNow,
	})

	requireHostEntries(t, []*orreryv1.HostEntry{
		{Name: inboxController, LoadPercent: statusLocalLoad, MemoryPercent: statusLocalMemory, Reachable: true},
		{Name: statusHostB, LoadPercent: statusBLoad, MemoryPercent: statusBMemory, Heard: reportUnix,
			Reachable: true, InboxQueued: 2, InboxOldestAge: 90, Waiting: true},
		{Name: statusHostC, LoadPercent: statusCLoad, MemoryPercent: statusCMemory, Heard: reportUnix,
			Reachable: true, InboxQueued: 1, InboxOldestAge: 60},
		{Name: inboxHostD, LoadPercent: statusCLoad, MemoryPercent: statusCMemory, Heard: reportStaleUnix,
			InboxQueued: 1, InboxOldestAge: 300},
		{Name: inboxHostE, LoadPercent: statusBLoad, MemoryPercent: statusBMemory, Heard: reportUnix,
			Reachable: true},
	}, statusEntries(t, handler))
}
