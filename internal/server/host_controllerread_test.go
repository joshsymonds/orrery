package server_test

import (
	"path/filepath"
	"testing"
	"time"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/hosts"
	"github.com/joshsymonds/orrery/internal/server"
	"github.com/joshsymonds/orrery/internal/store"
)

const (
	// controllerReadLoad and controllerReadMemory are the load and memory percents of the controller's health in the
	// working read, which its node sampled from a loadavg of 37.5 percent and a memory in use of 75 percent.
	controllerReadLoad   = 37.5
	controllerReadMemory = 75
)

// controllerReadEntries answers Host.Status over a controller whose stored health is health, with one remote host
// whose health, heard at reportUnix, carries statusBLoad and statusBMemory. It returns the entries of the answer.
func controllerReadEntries(t *testing.T, health *fleetv1.Health) []*orreryv1.HostEntry {
	t.Helper()
	file := hosts.File{Name: routingController, Hosts: []hosts.Host{{Name: statusHostB, Address: refusedAddress(t)}}}
	path := filepath.Join(t.TempDir(), "orrery.db")
	s := openEventStore(t, path)
	saveHealthMessage(t, s, routingController, time.Unix(reportUnix, 0), health)
	saveHealth(t, s, statusHostB, time.Unix(reportUnix, 0), statusBLoad, statusBMemory)
	handler := statusHandler(t, server.Config{
		HostName: routingController,
		Hosts:    statusHostNames(file),
		Sessions: store.NewReader(path),
		Now:      reportNow,
	})
	return statusEntries(t, handler)
}

// TestHostStatusControllerReadLoadFails answers Host.Status over a controller whose node could not read its loadavg, so
// its health sent no readings. The controller reads reachable, as its health was heard, with both percents 0, and the
// remote host beside it reads as its stored health says.
func TestHostStatusControllerReadLoadFails(t *testing.T) {
	t.Parallel()
	requireHostEntries(t, []*orreryv1.HostEntry{
		{Name: routingController, Heard: reportUnix, Reachable: true},
		{Name: statusHostB, LoadPercent: statusBLoad, MemoryPercent: statusBMemory, Heard: reportUnix, Reachable: true},
	}, controllerReadEntries(t, &fleetv1.Health{ReadingsUnread: "loadavg unreadable"}))
}

// TestHostStatusControllerReadMemoryFails answers Host.Status over a controller whose node could not read its meminfo,
// so its health sent no readings. The controller reads reachable with both percents 0, since one failed read leaves
// the readings absent, and the remote host beside it reads as its stored health says.
func TestHostStatusControllerReadMemoryFails(t *testing.T) {
	t.Parallel()
	requireHostEntries(t, []*orreryv1.HostEntry{
		{Name: routingController, Heard: reportUnix, Reachable: true},
		{Name: statusHostB, LoadPercent: statusBLoad, MemoryPercent: statusBMemory, Heard: reportUnix, Reachable: true},
	}, controllerReadEntries(t, &fleetv1.Health{ReadingsUnread: "meminfo unreadable"}))
}

// TestHostStatusControllerReadWorks answers Host.Status over a controller whose health sent its readings. The
// controller reads reachable with its load and memory percents, and the remote host beside it reads as its stored
// health says.
func TestHostStatusControllerReadWorks(t *testing.T) {
	t.Parallel()
	requireHostEntries(t, []*orreryv1.HostEntry{
		{
			Name:          routingController,
			LoadPercent:   controllerReadLoad,
			MemoryPercent: controllerReadMemory,
			Heard:         reportUnix,
			Reachable:     true,
		},
		{Name: statusHostB, LoadPercent: statusBLoad, MemoryPercent: statusBMemory, Heard: reportUnix, Reachable: true},
	}, controllerReadEntries(t, &fleetv1.Health{Readings: &fleetv1.HostReadings{
		LoadPercent: controllerReadLoad, MemoryPercent: controllerReadMemory,
	}}))
}
