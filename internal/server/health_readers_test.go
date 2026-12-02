package server_test

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/hosts"
	"github.com/joshsymonds/orrery/internal/hoststatus"
	"github.com/joshsymonds/orrery/internal/server"
	"github.com/joshsymonds/orrery/internal/store"
)

const (
	// healthOlderLoad and healthOlderMemory are the readings of a host's older health in the health tests. The host's
	// newer health replaces them, so an entry that carries them fails the test.
	healthOlderLoad   = 12.5
	healthOlderMemory = 7.75
	// healthHeartbeatLoad and healthHeartbeatMemory are the load and memory of host b's stored heartbeat, which differ
	// from the readings of its newest health, so a choice that takes its load from the heartbeat fails the test.
	healthHeartbeatLoad   = 1.5
	healthHeartbeatMemory = 2.25
	// healthBFolder is the folder host b's stored heartbeat reports, which the picker offers for host b.
	healthBFolder = "/b/health-project"
)

// saveHealth stores a health message of host, received at received, whose readings carry load and memory.
func saveHealth(t *testing.T, s *store.Store, host string, received time.Time, load, memory float64) {
	t.Helper()
	if err := s.SaveHostHealth(t.Context(), host, received, received, healthBytes(t, load, memory)); err != nil {
		t.Fatalf("SaveHostHealth of %s: %v", host, err)
	}
}

// TestHealthInboxHostsViewReadsNewestHealth answers Host.Status over a host whose two stored health messages are
// received 30 s apart, the older first. The entry carries the newer message's load and memory, the unix second it was
// received at, and reads reachable.
func TestHealthInboxHostsViewReadsNewestHealth(t *testing.T) {
	t.Parallel()
	file := loadHostsFile(t, routingController, []hosts.Host{{Name: statusHostB, Address: refusedAddress(t)}})
	path := filepath.Join(t.TempDir(), "orrery.db")
	s := openEventStore(t, path)
	saveHealth(t, s, statusHostB, time.Unix(reportUnix-30, 0), healthOlderLoad, healthOlderMemory)
	saveHealth(t, s, statusHostB, time.Unix(reportUnix, 0), statusBLoad, statusBMemory)
	handler := statusHandler(t, server.Config{
		HostName:   routingController,
		HostStatus: hoststatus.New(writeHostStatusScript(t, "[]", 0), statusNow, time.Minute),
		LocalLoad:  statusLocal(),
		Hosts:      statusHostNames(file),
		Sessions:   store.NewReader(path),
		Now:        reportNow,
	})

	requireHostEntries(t, []*orreryv1.HostEntry{
		{Name: routingController, LoadPercent: statusLocalLoad, MemoryPercent: statusLocalMemory, Reachable: true},
		{Name: statusHostB, LoadPercent: statusBLoad, MemoryPercent: statusBMemory, Heard: reportUnix, Reachable: true},
	}, statusEntries(t, handler))
}

// TestHealthInboxHostsViewHostWithoutHealth answers Host.Status over a host that has a stored heartbeat but no health
// message. The entry reads heard 0, unreachable, with both percents 0, although the heartbeat carries percents.
func TestHealthInboxHostsViewHostWithoutHealth(t *testing.T) {
	t.Parallel()
	file := loadHostsFile(t, routingController, []hosts.Host{{Name: statusHostB, Address: refusedAddress(t)}})
	path := filepath.Join(t.TempDir(), "orrery.db")
	s := openEventStore(t, path)
	saveReport(t, s, storedReport{
		host: statusHostB, heard: time.Unix(reportUnix, 0), heartbeat: statusHeartbeat(statusBLoad, statusBMemory),
	})
	handler := statusHandler(t, server.Config{
		HostName:   routingController,
		HostStatus: hoststatus.New(writeHostStatusScript(t, "[]", 0), statusNow, time.Minute),
		LocalLoad:  statusLocal(),
		Hosts:      statusHostNames(file),
		Sessions:   store.NewReader(path),
		Now:        reportNow,
	})

	requireHostEntries(t, []*orreryv1.HostEntry{
		{Name: routingController, LoadPercent: statusLocalLoad, MemoryPercent: statusLocalMemory, Reachable: true},
		{Name: statusHostB},
	}, statusEntries(t, handler))
}

// TestHealthInboxPickerReadsNewestHealth proposes over a controller whose host b has two health messages, the older
// received 30 s before reportUnix and the newer at reportUnix, and a stored heartbeat with a folder. Host b's choice
// takes its load and memory from the newer message and its folder from the heartbeat. Host c's newest health was
// received 61 s before reportUnix, so c is no choice, although its older health was received at reportUnix.
func TestHealthInboxPickerReadsNewestHealth(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	claude, stdin := installProposeClaude(t, "b "+healthBFolder+"\n")
	path := filepath.Join(t.TempDir(), "orrery.db")
	s := openEventStore(t, path)
	saveReport(t, s, storedReport{
		host: routingHost, heard: time.Unix(reportUnix, 0),
		heartbeat: statusHeartbeat(healthHeartbeatLoad, healthHeartbeatMemory, healthBFolder),
	})
	saveHealth(t, s, routingHost, time.Unix(reportUnix-30, 0), healthOlderLoad, healthOlderMemory)
	saveHealth(t, s, routingHost, time.Unix(reportUnix, 0), statusBLoad, statusBMemory)
	saveReport(t, s, storedReport{
		host: proposeUnreachable, heard: time.Unix(reportStaleUnix, 0),
		heartbeat: statusHeartbeat(statusCLoad, statusCMemory, "/stale/dir-c1"),
	})
	saveHealth(t, s, proposeUnreachable, time.Unix(reportUnix, 0), statusCLoad, statusCMemory)
	saveHealth(t, s, proposeUnreachable, time.Unix(reportStaleUnix, 0), statusCLoad, statusCMemory)
	handler := statusHandler(t, server.Config{
		HostName:  routingController,
		LocalLoad: statusLocal(),
		Hosts:     []string{routingHost, proposeUnreachable},
		Sessions:  store.NewReader(path),
		Picker:    readsPicker(t, root, claude),
		Now:       reportNow,
	})

	got, err := propose(t, handler, "example text")
	if err != nil {
		t.Fatalf("Picker.Propose: %v", err)
	}
	requireProposals(t, []*orreryv1.StartProposal{{Host: routingHost, Dir: healthBFolder}}, got)
	lines := readStdin(t, stdin)
	if !slices.Contains(lines, "host b load 150.5% memory 40.75%") {
		t.Errorf("stdin has no line of host b's newest health readings in %q", lines)
	}
	if slices.ContainsFunc(lines, func(line string) bool { return strings.HasPrefix(line, "host c ") }) {
		t.Errorf("stdin names host c, whose newest health is stale")
	}
}
