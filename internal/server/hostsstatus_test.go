package server_test

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/exectest"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/hosts"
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
	// statusArmedMax bounds how many armed timers statusClock notes before the test reads them.
	statusArmedMax = 8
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

// refusedAddress returns a loopback address that refuses connections, since the listener that held it is closed.
func refusedAddress(t *testing.T) string {
	t.Helper()
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := ln.Addr().String()
	if err = ln.Close(); err != nil {
		t.Fatalf("close the listener: %v", err)
	}
	return addr
}

// loadHostsFile writes a hosts.toml that names controller and lists each of entries in order, and returns the file as
// hosts.Load reads it from the XDG config home the file is in.
func loadHostsFile(t *testing.T, controller string, entries []hosts.Host) hosts.File {
	t.Helper()
	config := t.TempDir()
	lines := make([]string, 0, 1+4*len(entries))
	lines = append(lines, fmt.Sprintf("name = %q", controller))
	for _, entry := range entries {
		lines = append(lines, "", "[[hosts]]", fmt.Sprintf("name = %q", entry.Name),
			fmt.Sprintf("address = %q", entry.Address))
	}
	if err := os.MkdirAll(filepath.Join(config, "orrery"), 0o700); err != nil {
		t.Fatalf("make the orrery config directory: %v", err)
	}
	exectest.WriteFile(t, filepath.Join(config, "orrery", "hosts.toml"), []byte(strings.Join(lines, "\n")+"\n"), 0o600)
	file, err := hosts.Load(func(key string) string {
		if key == "XDG_CONFIG_HOME" {
			return config
		}
		return ""
	})
	if err != nil {
		t.Fatalf("hosts.Load: %v", err)
	}
	return file
}

// statusHostNames returns the orrery name of each host of file, in file order, as serve names them in Config.Hosts.
func statusHostNames(file hosts.File) []string {
	names := make([]string, 0, len(file.Hosts))
	for _, host := range file.Hosts {
		names = append(names, host.Name)
	}
	return names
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

// statusResult is the answer of one Host.Status call: its entries, or the error it answered with.
type statusResult struct {
	entries []*orreryv1.HostEntry
	err     error
}

// startStatus calls Host.Status through handler on a goroutine, and returns the channel its answer arrives on. The call
// runs apart from the test, so the test can move a clock while the call waits on it.
func startStatus(t *testing.T, handler http.Handler) <-chan statusResult {
	t.Helper()
	client := hostClient(t, handler)
	done := make(chan statusResult, 1)
	go func() {
		got, err := client.Status(t.Context(), connect.NewRequest(&orreryv1.HostStatusRequest{}))
		if err != nil {
			done <- statusResult{err: err}
			return
		}
		done <- statusResult{entries: got.Msg.GetHosts()}
	}()
	return done
}

// statusEntries calls Host.Status through handler and returns the entries of its answer.
func statusEntries(t *testing.T, handler http.Handler) []*orreryv1.HostEntry {
	t.Helper()
	result := <-startStatus(t, handler)
	if result.err != nil {
		t.Fatalf("Host.Status: %v", result.err)
	}
	return result.entries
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

// statusClock is a holder.Clock that moves only when the test advances it. Each timer it arms is noted on armed, so the
// test can wait for a timer to be armed before it moves the clock past the timer's deadline.
type statusClock struct {
	armed chan time.Duration

	mu      sync.Mutex
	now     time.Duration
	waiters []statusWaiter
}

// statusWaiter is one timer that statusClock has armed. It fires once the clock reaches deadline.
type statusWaiter struct {
	deadline time.Duration
	fire     chan time.Time
}

// newStatusClock returns a statusClock at its zero time, with no timers armed.
func newStatusClock() *statusClock {
	return &statusClock{armed: make(chan time.Duration, statusArmedMax)}
}

// After arms a timer that fires once the clock has moved d past its time at the call.
func (c *statusClock) After(d time.Duration) <-chan time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	fire := make(chan time.Time, 1)
	c.waiters = append(c.waiters, statusWaiter{deadline: c.now + d, fire: fire})
	select {
	case c.armed <- d:
	default:
	}
	return fire
}

// Advance moves the clock forward by d, and fires each timer whose deadline has then passed.
func (c *statusClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now += d
	pending := c.waiters[:0]
	for _, waiter := range c.waiters {
		if waiter.deadline > c.now {
			pending = append(pending, waiter)
			continue
		}
		waiter.fire <- time.Time{}
	}
	c.waiters = pending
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
	file := loadHostsFile(t, routingController, []hosts.Host{
		{Name: statusHostB, Address: refusedAddress(t)},
		{Name: statusHostC, Address: refusedAddress(t)},
	})
	path := seedReports(t,
		controllerReport(),
		storedReport{host: statusHostB, heard: time.Unix(reportUnix, 0),
			heartbeat: statusHeartbeat(), load: statusBLoad, memory: statusBMemory},
		storedReport{host: statusHostC, heard: time.Unix(reportUnix, 0),
			heartbeat: statusHeartbeat(), load: statusCLoad, memory: statusCMemory},
	)
	handler := statusHandler(t, server.Config{
		HostName: routingController,
		Hosts:    statusHostNames(file),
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
	file := loadHostsFile(t, routingController, []hosts.Host{
		{Name: statusHostB, Address: refusedAddress(t)},
		{Name: statusHostC, Address: refusedAddress(t)},
	})
	path := seedReports(t,
		controllerReport(),
		storedReport{host: statusHostB, heard: time.Unix(reportUnix, 0),
			heartbeat: statusHeartbeat(), load: statusBLoad, memory: statusBMemory},
		storedReport{host: statusHostC, heard: time.Unix(reportStaleUnix, 0),
			heartbeat: statusHeartbeat(), load: statusCLoad, memory: statusCMemory},
	)
	handler := statusHandler(t, server.Config{
		HostName: routingController,
		Hosts:    statusHostNames(file),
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

// TestHostsStatusControllerWithoutHealth answers Host.Status over a controller that has stored no health. The
// controller reads as a listed host with no health does: unreachable, with both percents 0, and no stats, since no
// health gave any.
func TestHostsStatusControllerWithoutHealth(t *testing.T) {
	t.Parallel()
	handler := statusHandler(t, server.Config{
		HostName: routingController,
		Sessions: store.NewReader(seedReports(t)),
		Now:      reportNow,
	})

	requireHostEntries(t, []*orreryv1.HostEntry{
		{Name: routingController, StatsUnread: "no health received"},
	}, statusEntries(t, handler))
}
