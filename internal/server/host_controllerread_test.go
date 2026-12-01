package server_test

import (
	"testing"
	"testing/fstest"
	"time"

	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/hostload"
	"github.com/joshsymonds/orrery/internal/hosts"
	"github.com/joshsymonds/orrery/internal/hoststatus"
	"github.com/joshsymonds/orrery/internal/node"
	"github.com/joshsymonds/orrery/internal/server"
	"github.com/joshsymonds/orrery/internal/store"
)

const (
	// controllerReadCPUs is the CPU count the controller's proc files are read over, so the loadavg below is 37.5 percent.
	controllerReadCPUs = 4
	// controllerReadLoadavg and controllerReadMeminfo are the controller's proc files of the working read. Their load is
	// 37.5 percent over controllerReadCPUs, and their memory in use is 75 percent.
	controllerReadLoadavg = "1.50 1.00 0.50 2/300 99\n"
	controllerReadMeminfo = "MemTotal:       1000 kB\nMemAvailable:   250 kB\n"
	controllerReadLoad    = 37.5
	controllerReadMemory  = 75
)

// controllerProc returns the proc filesystem hostload.Read reads for the controller. An empty loadavg or meminfo leaves
// that file out, so the read of it fails.
func controllerProc(loadavg, meminfo string) fstest.MapFS {
	fsys := fstest.MapFS{}
	if loadavg != "" {
		fsys["proc/loadavg"] = &fstest.MapFile{Data: []byte(loadavg)}
	}
	if meminfo != "" {
		fsys["proc/meminfo"] = &fstest.MapFile{Data: []byte(meminfo)}
	}
	return fsys
}

// controllerReadEntries answers Host.Status over a controller whose own load is read from fsys by hostload.Read, with
// one remote host whose stored report, heard at reportUnix, carries statusBLoad and statusBMemory. It returns the
// entries of the answer.
func controllerReadEntries(t *testing.T, fsys fstest.MapFS) []*orreryv1.HostEntry {
	t.Helper()
	file := hosts.File{Name: routingController, Hosts: []hosts.Host{{Name: statusHostB, Address: refusedAddress(t)}}}
	path := seedReports(t, storedReport{host: statusHostB, heard: time.Unix(reportUnix, 0),
		heartbeat: statusHeartbeat(statusBLoad, statusBMemory)})
	handler := statusHandler(t, server.Config{
		HostName:   routingController,
		HostStatus: hoststatus.New(writeHostStatusScript(t, "[]", 0), statusNow, time.Minute),
		LocalLoad: func() (node.Load, error) {
			return hostload.Read(fsys, controllerReadCPUs)
		},
		Hosts:    statusClients(file, instantClocks),
		Sessions: store.NewReader(path),
		Now:      reportNow,
	})
	return statusEntries(t, handler)
}

// TestHostStatusControllerReadLoadFails answers Host.Status over a controller whose loadavg cannot be read. The
// controller reads unreachable with both percents 0, and the remote host beside it reads as its stored report says.
func TestHostStatusControllerReadLoadFails(t *testing.T) {
	t.Parallel()
	requireHostEntries(t, []*orreryv1.HostEntry{
		{Name: routingController},
		{Name: statusHostB, LoadPercent: statusBLoad, MemoryPercent: statusBMemory, Heard: reportUnix, Reachable: true},
	}, controllerReadEntries(t, controllerProc("", controllerReadMeminfo)))
}

// TestHostStatusControllerReadMemoryFails answers Host.Status over a controller whose meminfo cannot be read, while its
// loadavg reads. The controller still reads unreachable with both percents 0, since one failed read fails the entry,
// and the remote host beside it reads as its stored report says.
func TestHostStatusControllerReadMemoryFails(t *testing.T) {
	t.Parallel()
	requireHostEntries(t, []*orreryv1.HostEntry{
		{Name: routingController},
		{Name: statusHostB, LoadPercent: statusBLoad, MemoryPercent: statusBMemory, Heard: reportUnix, Reachable: true},
	}, controllerReadEntries(t, controllerProc(controllerReadLoadavg, "")))
}

// TestHostStatusControllerReadWorks answers Host.Status over a controller whose loadavg and meminfo both read. The
// controller reads reachable with its load and memory percents, and the remote host beside it reads as its stored
// report says.
func TestHostStatusControllerReadWorks(t *testing.T) {
	t.Parallel()
	requireHostEntries(t, []*orreryv1.HostEntry{
		{
			Name:          routingController,
			LoadPercent:   controllerReadLoad,
			MemoryPercent: controllerReadMemory,
			Reachable:     true,
		},
		{Name: statusHostB, LoadPercent: statusBLoad, MemoryPercent: statusBMemory, Heard: reportUnix, Reachable: true},
	}, controllerReadEntries(t, controllerProc(controllerReadLoadavg, controllerReadMeminfo)))
}
