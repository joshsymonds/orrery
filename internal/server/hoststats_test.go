package server_test

import (
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/server"
	"github.com/joshsymonds/orrery/internal/store"
)

// healthStatsUnread is the stats_unread of a health whose status command failed, in the tests that store one.
const healthStatsUnread = "status command failed"

// percentOf returns a pointer to p, as a HostStat's percent is set.
func percentOf(p float64) *float64 {
	return &p
}

// controllerStats returns the stats of the controller's health in these tests, which saveControllerHealth stores.
func controllerStats() []*orreryv1.HostStat {
	return []*orreryv1.HostStat{
		{Label: "cpu", Value: "12%", Percent: percentOf(12.5), Level: "ok"},
		{Label: "uptime", Value: "3d", Level: "warn"},
	}
}

// healthStatsB returns the stats host b's newest health carries: a disk stat with a percent, and an uptime stat
// without one.
func healthStatsB() []*orreryv1.HostStat {
	return []*orreryv1.HostStat{
		{Label: "disk", Value: "81%", Percent: percentOf(81), Level: "warn"},
		{Label: "uptime", Value: "9d", Level: "ok"},
	}
}

// healthStatsC returns the stats host c's newest health carries, which differ from host b's and from the runner's.
func healthStatsC() []*orreryv1.HostStat {
	return []*orreryv1.HostStat{
		{Label: "swap", Value: "12%", Percent: percentOf(12), Level: "ok"},
	}
}

// olderStatsB returns the stats of host b's older health in the tests that store two, which the newer health replaces.
func olderStatsB() []*orreryv1.HostStat {
	return []*orreryv1.HostStat{
		{Label: "disk", Value: "20%", Percent: percentOf(20), Level: "ok"},
	}
}

// saveHealthMessage stores health as a health message of host, received at received.
func saveHealthMessage(t *testing.T, s *store.Store, host string, received time.Time, health *fleetv1.Health) {
	t.Helper()
	data, err := proto.MarshalOptions{Deterministic: true}.Marshal(health)
	if err != nil {
		t.Fatalf("marshal the health of %s: %v", host, err)
	}
	if err = s.SaveHostHealth(t.Context(), host, received, received, data); err != nil {
		t.Fatalf("SaveHostHealth of %s: %v", host, err)
	}
}

// saveControllerHealth stores the controller's health in s, received at reportUnix: its readings are statusLocalLoad
// and statusLocalMemory, and its stats are controllerStats.
func saveControllerHealth(t *testing.T, s *store.Store) {
	t.Helper()
	saveHealthMessage(t, s, routingController, time.Unix(reportUnix, 0), &fleetv1.Health{
		Readings: &fleetv1.HostReadings{LoadPercent: statusLocalLoad, MemoryPercent: statusLocalMemory},
		Stats:    controllerStats(),
	})
}

// healthStatsHandler serves a controller named routingController over the store at path, whose hosts.toml hosts are
// names in order.
func healthStatsHandler(t *testing.T, path string, names []string) http.Handler {
	t.Helper()
	return statusHandler(t, server.Config{
		HostName: routingController,
		Hosts:    names,
		Sessions: store.NewReader(path),
		Now:      reportNow,
	})
}

// TestServeHostStatsFromHealth answers Host.Status over stored health messages that carry stats, and checks that each
// entry carries the stats of its own host's newest health, as the health sent them, along with the receipt time of that
// health, and that serve makes up no stats of its own for a host. The controller's stats come from its own stored
// health the same way. Each subtest stores its health messages in a store of its own.
func TestServeHostStatsFromHealth(t *testing.T) {
	t.Parallel()

	t.Run("each host carries its own newest health's stats", func(t *testing.T) {
		t.Parallel()
		path := filepath.Join(t.TempDir(), "orrery.db")
		s := openEventStore(t, path)
		saveControllerHealth(t, s)
		saveHealthMessage(t, s, statusHostB, time.Unix(reportUnix, 0), &fleetv1.Health{Stats: healthStatsB()})
		saveHealthMessage(t, s, statusHostC, time.Unix(reportUnix, 0), &fleetv1.Health{Stats: healthStatsC()})
		handler := healthStatsHandler(t, path, []string{statusHostB, statusHostC})

		requireHostEntries(t, []*orreryv1.HostEntry{
			{
				Name: routingController, LoadPercent: statusLocalLoad, MemoryPercent: statusLocalMemory,
				Heard: reportUnix, Reachable: true, Stats: controllerStats(),
			},
			{Name: statusHostB, Heard: reportUnix, Reachable: true, Stats: healthStatsB()},
			{Name: statusHostC, Heard: reportUnix, Reachable: true, Stats: healthStatsC()},
		}, statusEntries(t, handler))
	})

	t.Run("an older health's stats are not used once a newer one is stored", func(t *testing.T) {
		t.Parallel()
		path := filepath.Join(t.TempDir(), "orrery.db")
		s := openEventStore(t, path)
		saveControllerHealth(t, s)
		saveHealthMessage(t, s, statusHostB, time.Unix(reportUnix-30, 0), &fleetv1.Health{Stats: olderStatsB()})
		saveHealthMessage(t, s, statusHostB, time.Unix(reportUnix, 0), &fleetv1.Health{Stats: healthStatsB()})
		handler := healthStatsHandler(t, path, []string{statusHostB})

		// Heard is the newer health's receipt at reportUnix, not the older one's receipt 30 s before it.
		requireHostEntries(t, []*orreryv1.HostEntry{
			{
				Name: routingController, LoadPercent: statusLocalLoad, MemoryPercent: statusLocalMemory,
				Heard: reportUnix, Reachable: true, Stats: controllerStats(),
			},
			{Name: statusHostB, Heard: reportUnix, Reachable: true, Stats: healthStatsB()},
		}, statusEntries(t, handler))
	})

	t.Run("a host with no health has no stats and says no health received", func(t *testing.T) {
		t.Parallel()
		path := filepath.Join(t.TempDir(), "orrery.db")
		s := openEventStore(t, path)
		saveControllerHealth(t, s)
		saveHealthMessage(t, s, statusHostB, time.Unix(reportUnix, 0), &fleetv1.Health{Stats: healthStatsB()})
		handler := healthStatsHandler(t, path, []string{statusHostB, statusHostC})

		requireHostEntries(t, []*orreryv1.HostEntry{
			{
				Name: routingController, LoadPercent: statusLocalLoad, MemoryPercent: statusLocalMemory,
				Heard: reportUnix, Reachable: true, Stats: controllerStats(),
			},
			{Name: statusHostB, Heard: reportUnix, Reachable: true, Stats: healthStatsB()},
			{Name: statusHostC, StatsUnread: "no health received"},
		}, statusEntries(t, handler))
	})

	t.Run("a host whose newest health has no stats has none and that health's stats_unread", func(t *testing.T) {
		t.Parallel()
		path := filepath.Join(t.TempDir(), "orrery.db")
		s := openEventStore(t, path)
		saveControllerHealth(t, s)
		saveHealthMessage(t, s, statusHostB, time.Unix(reportUnix-30, 0), &fleetv1.Health{Stats: olderStatsB()})
		saveHealthMessage(t, s, statusHostB, time.Unix(reportUnix, 0), &fleetv1.Health{StatsUnread: healthStatsUnread})
		handler := healthStatsHandler(t, path, []string{statusHostB})

		requireHostEntries(t, []*orreryv1.HostEntry{
			{
				Name: routingController, LoadPercent: statusLocalLoad, MemoryPercent: statusLocalMemory,
				Heard: reportUnix, Reachable: true, Stats: controllerStats(),
			},
			{Name: statusHostB, Heard: reportUnix, Reachable: true, StatsUnread: healthStatsUnread},
		}, statusEntries(t, handler))
	})

	t.Run("an offline host keeps its newest health's stats and stats_unread", func(t *testing.T) {
		t.Parallel()
		path := filepath.Join(t.TempDir(), "orrery.db")
		s := openEventStore(t, path)
		saveControllerHealth(t, s)
		saveHealthMessage(t, s, statusHostB, time.Unix(reportStaleUnix, 0), &fleetv1.Health{Stats: healthStatsB()})
		saveHealthMessage(t, s, statusHostC, time.Unix(reportStaleUnix, 0),
			&fleetv1.Health{StatsUnread: healthStatsUnread})
		handler := healthStatsHandler(t, path, []string{statusHostB, statusHostC})

		requireHostEntries(t, []*orreryv1.HostEntry{
			{
				Name: routingController, LoadPercent: statusLocalLoad, MemoryPercent: statusLocalMemory,
				Heard: reportUnix, Reachable: true, Stats: controllerStats(),
			},
			{Name: statusHostB, Heard: reportStaleUnix, Stats: healthStatsB()},
			{Name: statusHostC, Heard: reportStaleUnix, StatsUnread: healthStatsUnread},
		}, statusEntries(t, handler))
	})

	t.Run("no entry carries a load or memory stat its health did not send", func(t *testing.T) {
		t.Parallel()
		path := filepath.Join(t.TempDir(), "orrery.db")
		s := openEventStore(t, path)
		saveControllerHealth(t, s)
		saveHealthMessage(t, s, statusHostB, time.Unix(reportUnix, 0), &fleetv1.Health{
			Readings: &fleetv1.HostReadings{LoadPercent: statusBLoad, MemoryPercent: statusBMemory},
			Stats:    healthStatsB(),
		})
		handler := healthStatsHandler(t, path, []string{statusHostB, statusHostC})

		entries := statusEntries(t, handler)
		for _, entry := range entries {
			for _, stat := range entry.GetStats() {
				if label := stat.GetLabel(); label == "load" || label == "memory" {
					t.Errorf("%s carries a %s stat, which its health did not send", entry.GetName(), label)
				}
			}
		}
		requireHostEntries(t, []*orreryv1.HostEntry{
			{
				Name: routingController, LoadPercent: statusLocalLoad, MemoryPercent: statusLocalMemory,
				Heard: reportUnix, Reachable: true, Stats: controllerStats(),
			},
			{
				Name: statusHostB, LoadPercent: statusBLoad, MemoryPercent: statusBMemory, Heard: reportUnix,
				Reachable: true, Stats: healthStatsB(),
			},
			{Name: statusHostC, StatsUnread: "no health received"},
		}, entries)
	})

	t.Run("the controller's entry carries its own health's stats, not a listed host's", func(t *testing.T) {
		t.Parallel()
		path := filepath.Join(t.TempDir(), "orrery.db")
		s := openEventStore(t, path)
		saveControllerHealth(t, s)
		// Host c is not listed, and its health holds other stats, which the controller's entry never reads.
		saveHealthMessage(t, s, statusHostC, time.Unix(reportUnix, 0), &fleetv1.Health{Stats: healthStatsC()})
		handler := healthStatsHandler(t, path, []string{statusHostB})

		requireHostEntries(t, []*orreryv1.HostEntry{
			{
				Name: routingController, LoadPercent: statusLocalLoad, MemoryPercent: statusLocalMemory,
				Heard: reportUnix, Reachable: true, Stats: controllerStats(),
			},
			{Name: statusHostB, StatsUnread: "no health received"},
		}, statusEntries(t, handler))
	})
}
