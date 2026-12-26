package server_test

import (
	"context"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/server"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

const (
	// statusHostB and statusHostC are the names of the two hosts.toml hosts of the Host.Status tests, and
	// routingController names their controller, as hosts.toml's top-level name.
	statusHostB = "b"
	statusHostC = "c"
	// statusLocalLoad and statusLocalMemory are the controller's load and memory, in its stored health. Each host's load
	// and memory differ from the controller's and from each other's, so an entry that carries another host's values
	// fails the test.
	statusLocalLoad   = 25.5
	statusLocalMemory = 61.25
	statusBLoad       = 150.5
	statusBMemory     = 40.75
	statusCLoad       = 3.125
	statusCMemory     = 99
	// reportUnix is the unix second the controller's clock reads in the tests of stored host reports. A host heard at
	// it is online, and reportStaleUnix, 61 s before it, is past fleetctl.OfflineAfter.
	reportUnix      = 1_700_000_000
	reportStaleUnix = reportUnix - 61
)

// reportNow is the controller's clock in the tests of stored host reports, which reads reportUnix.
func reportNow() time.Time {
	return time.Unix(reportUnix, 0)
}

// controllerReport returns the stored report of the controller, routingController, heard at reportUnix with the folders
// given. Its health carries statusLocalLoad and statusLocalMemory, the controller's load and memory.
func controllerReport(folders ...string) storedReport {
	return storedReport{
		host: routingController, heard: time.Unix(reportUnix, 0), heartbeat: statusHeartbeat(folders...),
		load: statusLocalLoad, memory: statusLocalMemory,
	}
}

// storedReport is one hosts.toml host's report as a test stores it: when the controller heard the host, the heartbeat
// the host sent then, and the load and memory of the health it sent then.
type storedReport struct {
	host      string
	heard     time.Time
	heartbeat *fleetv1.Heartbeat
	load      float64
	memory    float64
}

// statusHeartbeat returns a heartbeat that reports the given folders, with no panes.
func statusHeartbeat(folders ...string) *fleetv1.Heartbeat {
	return &fleetv1.Heartbeat{Folders: folders}
}

// saveReport stores report in s as its host's last report.
func saveReport(t *testing.T, s *store.Store, report storedReport) {
	t.Helper()
	data, err := proto.Marshal(report.heartbeat)
	if err != nil {
		t.Fatalf("marshal the heartbeat of %s: %v", report.host, err)
	}
	if err = s.SaveHostReport(t.Context(), report.host, report.heard, data); err != nil {
		t.Fatalf("SaveHostReport of %s: %v", report.host, err)
	}
}

// seedReports writes a store at a temporary path with each of reports stored as its host's last report, and returns the
// path. Each report's host also has a health message received at the report's heard time, with the report's load and
// memory as its readings. The store is a copy of an image that holds the same reports, which the test binary makes once
// for each set of reports, so a test that stores reports another test stored too does not write them again.
func seedReports(t *testing.T, reports ...storedReport) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "orrery.db")
	storetest.SeedFilled(t, path, reportsKey(t, reports), reportFill(t, reports))
	return path
}

// reportFill returns the fill that stores each of reports as its host's last report, and a health message of its host
// received at its heard time with the report's load and memory as readings, for storetest.SeedFilled.
func reportFill(t *testing.T, reports []storedReport) func(context.Context, *store.Store) error {
	t.Helper()
	return func(ctx context.Context, s *store.Store) error {
		for _, report := range reports {
			if err := s.SaveHostReport(ctx, report.host, report.heard, heartbeatBytes(t, report)); err != nil {
				return fmt.Errorf("SaveHostReport of %s: %w", report.host, err)
			}
			health := healthBytes(t, report.load, report.memory)
			if err := s.SaveHostHealth(ctx, report.host, report.heard, report.heard, health); err != nil {
				return fmt.Errorf("SaveHostHealth of %s: %w", report.host, err)
			}
		}
		return nil
	}
}

// healthBytes returns the encoding of a health whose readings carry load and memory, deterministically, so the same
// readings always have one encoding.
func healthBytes(t *testing.T, load, memory float64) []byte {
	t.Helper()
	health := &fleetv1.Health{Readings: &fleetv1.HostReadings{LoadPercent: load, MemoryPercent: memory}}
	data, err := proto.MarshalOptions{Deterministic: true}.Marshal(health)
	if err != nil {
		t.Fatalf("marshal the health with load %v and memory %v: %v", load, memory, err)
	}
	return data
}

// reportsKey returns the key of the store image of reports: each host, the unix nanosecond it was heard at, and the
// bytes of its heartbeat. Calls that store the same reports share a key, and calls that store different ones do not.
func reportsKey(t *testing.T, reports []storedReport) string {
	t.Helper()
	var key strings.Builder
	key.WriteString("server stored reports")
	for _, report := range reports {
		fmt.Fprintf(&key, "\n%s %d %x %v %v", report.host, report.heard.UnixNano(), heartbeatBytes(t, report),
			report.load, report.memory)
	}
	return key.String()
}

// heartbeatBytes returns the encoding of the heartbeat of report, deterministically, so one set of reports always has
// one key.
func heartbeatBytes(t *testing.T, report storedReport) []byte {
	t.Helper()
	data, err := proto.MarshalOptions{Deterministic: true}.Marshal(report.heartbeat)
	if err != nil {
		t.Fatalf("marshal the heartbeat of %s: %v", report.host, err)
	}
	return data
}

// statusHandler returns the guarded handler of a Host.Status test over cfg. It admits allowedLogin, and runs over the
// test's own tmux client and push store.
func statusHandler(t *testing.T, cfg server.Config) http.Handler {
	t.Helper()
	cfg.Logins = []string{allowedLogin}
	cfg.Tmux = newTmuxClient(t)
	cfg.Push = newPushStore(t)
	handler, err := server.New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return handler
}

// statusEntries calls Host.Status through handler and returns the entries of its answer.
func statusEntries(t *testing.T, handler http.Handler) []*orreryv1.HostEntry {
	t.Helper()
	res, err := hostClient(t, handler).Status(t.Context(), connect.NewRequest(&orreryv1.HostStatusRequest{}))
	if err != nil {
		t.Fatalf("Host.Status: %v", err)
	}
	return res.Msg.GetHosts()
}

// requireHostEntries requires got to hold the entries of want, in order, and reports each entry that differs.
func requireHostEntries(t *testing.T, want, got []*orreryv1.HostEntry) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("hosts = %v, want %v", got, want)
	}
	for index := range want {
		if !proto.Equal(want[index], got[index]) {
			t.Errorf("hosts[%d] = %v, want %v", index, got[index], want[index])
		}
	}
}

func TestHostsStatusFoldersAreOptInAndHostScoped(t *testing.T) {
	t.Parallel()
	path := seedReports(t,
		controllerReport("/home/local"),
		storedReport{host: statusHostB, heard: reportNow(), heartbeat: &fleetv1.Heartbeat{
			Roots: []string{"/work"}, Folders: []string{"/work/tool", "/work", "/work/a"},
		}},
		storedReport{host: statusHostC, heard: time.Unix(reportStaleUnix, 0), heartbeat: statusHeartbeat("/offline")},
	)
	handler := statusHandler(t, server.Config{
		HostName: routingController, Hosts: []string{statusHostB, statusHostC},
		Sessions: store.NewReader(path), Now: reportNow,
	})
	for _, entry := range statusEntries(t, handler) {
		if len(entry.GetFolders()) != 0 {
			t.Fatalf("ordinary status included folders for %q", entry.GetName())
		}
	}
	req := connect.NewRequest(&orreryv1.HostStatusRequest{IncludeFolders: true})
	resp, err := hostClient(t, handler).Status(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	want := [][]string{{"/home/local"}, {"/work", "/work/a", "/work/tool"}, nil}
	if len(resp.Msg.GetHosts()) != len(want) {
		t.Fatalf("hosts = %v", resp.Msg.GetHosts())
	}
	for i, entry := range resp.Msg.GetHosts() {
		if !slices.Equal(entry.GetFolders(), want[i]) {
			t.Errorf("%s folders = %v, want %v", entry.GetName(), entry.GetFolders(), want[i])
		}
	}
}

// TestHostsStatusListsEveryHost answers Host.Status over a controller and two hosts.toml hosts whose reports are
// stored, each heard within a minute. The controller's entry carries the load and memory of its stored health. Each
// host's entry carries the load and memory it last reported and the unix second it was heard at, and reads reachable.
func TestHostsStatusListsEveryHost(t *testing.T) {
	t.Parallel()
	path := seedReports(t,
		controllerReport(),
		storedReport{host: statusHostB, heard: time.Unix(reportUnix, 0),
			heartbeat: statusHeartbeat(), load: statusBLoad, memory: statusBMemory},
		storedReport{host: statusHostC, heard: time.Unix(reportUnix, 0),
			heartbeat: statusHeartbeat(), load: statusCLoad, memory: statusCMemory},
	)
	handler := statusHandler(t, server.Config{
		HostName: routingController,
		Hosts:    []string{statusHostB, statusHostC},
		Sessions: store.NewReader(path),
		Now:      reportNow,
	})

	requireHostEntries(t, []*orreryv1.HostEntry{
		{Name: routingController, LoadPercent: statusLocalLoad, MemoryPercent: statusLocalMemory, Heard: reportUnix,
			Reachable: true},
		{Name: statusHostB, LoadPercent: statusBLoad, MemoryPercent: statusBMemory, Heard: reportUnix, Reachable: true},
		{Name: statusHostC, LoadPercent: statusCLoad, MemoryPercent: statusCMemory, Heard: reportUnix, Reachable: true},
	}, statusEntries(t, handler))
}

// TestHostsStatusUnreachableHost answers Host.Status over a host whose last report is 61 s old. That host reads
// unreachable, and keeps the load and memory it last reported and the unix second it was heard at. The other host still
// reads its load. The answer waits on no host, so it comes at once.
func TestHostsStatusUnreachableHost(t *testing.T) {
	t.Parallel()
	path := seedReports(t,
		controllerReport(),
		storedReport{host: statusHostB, heard: time.Unix(reportUnix, 0),
			heartbeat: statusHeartbeat(), load: statusBLoad, memory: statusBMemory},
		storedReport{host: statusHostC, heard: time.Unix(reportStaleUnix, 0),
			heartbeat: statusHeartbeat(), load: statusCLoad, memory: statusCMemory},
	)
	handler := statusHandler(t, server.Config{
		HostName: routingController,
		Hosts:    []string{statusHostB, statusHostC},
		Sessions: store.NewReader(path),
		Now:      reportNow,
	})

	requireHostEntries(t, []*orreryv1.HostEntry{
		{Name: routingController, LoadPercent: statusLocalLoad, MemoryPercent: statusLocalMemory, Heard: reportUnix,
			Reachable: true},
		{Name: statusHostB, LoadPercent: statusBLoad, MemoryPercent: statusBMemory, Heard: reportUnix, Reachable: true},
		{Name: statusHostC, LoadPercent: statusCLoad, MemoryPercent: statusCMemory, Heard: reportStaleUnix},
	}, statusEntries(t, handler))
}

// A controller heartbeat makes its panes reachable even before the first health message arrives.
func TestHostsStatusControllerWithoutHealth(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "orrery.db")
	saveReport(t, openEventStore(t, path), storedReport{
		host: routingController, heard: reportNow(), heartbeat: heartbeatWithPanes(&orreryv1.Pane{Id: "%1"}),
	})
	handler := statusHandler(t, server.Config{
		HostName: routingController,
		Sessions: store.NewReader(path),
		Fleet:    noFleetCalls(t),
		Now:      reportNow,
	})

	requirePanes(t, []*orreryv1.Pane{{Id: "%1", Host: routingController}}, listPanes(t, handler))
	requireHostEntries(t, []*orreryv1.HostEntry{
		{Name: routingController, StatsUnread: "no health received"},
	}, statusEntries(t, handler))
}
