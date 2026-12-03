package server

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"net/http"
	"strings"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleetctl"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	orreryv1connect "github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/hostload"
	"github.com/joshsymonds/orrery/internal/hoststatus"
	"github.com/joshsymonds/orrery/internal/node"
	"github.com/joshsymonds/orrery/internal/store"
)

// pageBuildFile is the file of the built page that names its build, which scripts/build-web.sh writes beside the bundle.
const pageBuildFile = "build.txt"

// hostServer answers orrery.v1.Host from the host status runner, with pageBuild, the build of the page serve holds, and
// with the status of each host: the controller, named name and read through localLoad, then each of hosts in order. A
// remote host's status is the newest health it sent, read from reader at now.
type hostServer struct {
	runner    *hoststatus.Runner
	pageBuild string
	name      string
	localLoad func() (node.Load, error)
	hosts     []string
	reader    *store.Reader
	now       func() time.Time
}

// storedHost is the last report of one hosts.toml host as the store holds it: when the controller heard the host, and
// the heartbeat the host sent then.
type storedHost struct {
	heard     time.Time
	heartbeat *fleetv1.Heartbeat
}

// noHealthReceived is the stats_unread of a hosts.toml host the controller holds no health message from.
const noHealthReceived = "no health received"

// storedHealth is the newest health message of one hosts.toml host as the store holds it: when the controller received
// it, the readings the host sent in it, nil when the host sent none, and the stats of its status command with the
// reason there are none, as the message carried them.
type storedHealth struct {
	received    time.Time
	readings    *fleetv1.HostReadings
	stats       []*v1.HostStat
	statsUnread string
}

// newHostHandler returns the path and handler that serve Host over runner, naming web's page build, and listing the
// controller as name, with its load from localLoad (hostload.Local when nil), and then each of hosts. Each remote
// host's status is read from the health reader holds, judged at now.
func newHostHandler(
	runner *hoststatus.Runner,
	web fs.FS,
	name string,
	reader *store.Reader,
	now func() time.Time,
	localLoad func() (node.Load, error),
	hosts []string,
	opts ...connect.HandlerOption,
) (string, http.Handler) {
	if localLoad == nil {
		localLoad = hostload.Local
	}
	answers := hostServer{
		runner: runner, pageBuild: pageBuildOf(web), name: name, localLoad: localLoad, hosts: hosts,
		reader: reader, now: now,
	}
	return orreryv1connect.NewHostHandler(answers, opts...)
}

// pageBuildOf returns the build web's build.txt names, trimmed, or "" when web is nil or holds no readable build.txt,
// as a page built without one, or the stub page of a source checkout, does.
func pageBuildOf(web fs.FS) string {
	if web == nil {
		return ""
	}
	build, err := fs.ReadFile(web, pageBuildFile)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(build))
}

// Status answers Host.Status with what hostAnswer returns, the page build, and the status of each host. The error codes
// follow hostAnswer's routeError.
func (s hostServer) Status(
	ctx context.Context,
	_ *connect.Request[v1.HostStatusRequest],
) (*connect.Response[v1.HostStatusResponse], error) {
	answer, err := hostAnswer(ctx, s.runner)
	if err != nil {
		return nil, connectError(err)
	}
	stats := make([]*v1.HostStat, 0, len(answer.Stats))
	for _, stat := range answer.Stats {
		stats = append(stats, &v1.HostStat{
			Label:   stat.Label,
			Value:   stat.Value,
			Percent: stat.Percent,
			Level:   stat.Level,
		})
	}
	entries, err := s.hostEntries(ctx, stats)
	if err != nil {
		return nil, connectError(err)
	}
	return connect.NewResponse(&v1.HostStatusResponse{
		Host:      answer.Host,
		Stats:     stats,
		PageBuild: s.pageBuild,
		Hosts:     entries,
	}), nil
}

// hostEntries returns the status of each host: the controller's first, carrying stats, then each of s.hosts in order,
// each remote host from its newest health and its untaken inbox items. No host is asked, so the answer waits on no
// host.
func (s hostServer) hostEntries(ctx context.Context, stats []*v1.HostStat) ([]*v1.HostEntry, error) {
	healths, err := hostHealths(ctx, s.reader)
	if err != nil {
		return nil, err
	}
	inbox, err := hostInbox(ctx, s.reader)
	if err != nil {
		return nil, err
	}
	now := s.now()
	entries := make([]*v1.HostEntry, 0, len(s.hosts)+1)
	entries = append(entries, s.controllerEntry(stats))
	for _, host := range s.hosts {
		entries = append(entries, remoteEntry(host, healths, inbox, now))
	}
	return entries, nil
}

// controllerEntry returns the controller's entry, with stats, the stats serve's own status command gave. A localLoad
// that fails leaves the controller unreachable with both percents 0, as a remote host whose agent did not answer is,
// and the answer still carries the entry and its stats.
func (s hostServer) controllerEntry(stats []*v1.HostStat) *v1.HostEntry {
	entry := &v1.HostEntry{Name: s.name, Stats: stats}
	load, err := s.localLoad()
	if err != nil {
		return entry
	}
	entry.LoadPercent, entry.MemoryPercent, entry.Reachable = load.LoadPercent, load.MemoryPercent, true
	return entry
}

// remoteEntry returns the entry of the host named name from its newest health in healths and its untaken inbox items in
// inbox, judged at now. A host with no health has heard 0, is unreachable, has both percents 0, and has no stats, with
// stats_unread noHealthReceived. Otherwise the entry carries the unix seconds the health was received at, the load and
// memory percents of its readings, 0 where they are unset, and the stats and stats_unread of the health as they are.
// An offline host keeps all of these. It is reachable while fleetctl.Online counts the host as heard, and waiting
// while it is reachable and its oldest untaken item was queued over fleetctl.WaitingAfter ago. Its queued count and
// oldest age come from inbox whether or not the host has a health, and an offline host keeps them.
func remoteEntry(
	name string,
	healths map[string]storedHealth,
	inbox map[string]store.InboxStat,
	now time.Time,
) *v1.HostEntry {
	entry := &v1.HostEntry{Name: name}
	var age time.Duration
	if stat, ok := inbox[name]; ok {
		age = inboxAge(stat, now)
		entry.InboxQueued = untakenCount(stat.Untaken)
		entry.InboxOldestAge = int64(age / time.Second)
	}
	health, ok := healths[name]
	if !ok {
		entry.StatsUnread = noHealthReceived
		return entry
	}
	entry.LoadPercent = health.readings.GetLoadPercent()
	entry.MemoryPercent = health.readings.GetMemoryPercent()
	entry.Heard = health.received.Unix()
	entry.Reachable = fleetctl.Online(health.received, now)
	entry.Waiting = entry.Reachable && age > fleetctl.WaitingAfter
	entry.Stats = health.stats
	entry.StatsUnread = health.statsUnread
	return entry
}

// inboxAge returns how long before now the oldest untaken item of stat was queued. An item whose queue time is after
// now, as after the clock steps back, is 0 old.
func inboxAge(stat store.InboxStat, now time.Time) time.Duration {
	return max(0, now.Sub(stat.FirstQueued))
}

// untakenCount returns n, a host's untaken item count, as the uint32 a HostEntry carries. A count above the uint32
// range is the largest uint32.
func untakenCount(n int) uint32 {
	if n < 0 {
		return 0
	}
	if int64(n) > math.MaxUint32 {
		return math.MaxUint32
	}
	return uint32(n)
}

// hostInbox returns the untaken inbox items of each host that has any, by the host's name. A nil reader, and a store
// that is unavailable, hold no items, as they hold no report. Any other failed read is an error.
func hostInbox(ctx context.Context, reader *store.Reader) (map[string]store.InboxStat, error) {
	if reader == nil {
		return make(map[string]store.InboxStat), nil
	}
	stats, err := reader.InboxStats(ctx)
	if errors.Is(err, store.ErrUnavailable) {
		return make(map[string]store.InboxStat), nil
	}
	if err != nil {
		return nil, fmt.Errorf("read inbox stats: %w", err)
	}
	return stats, nil
}

// hostHealths returns the newest health message of each host the store holds, by the host's name, with its readings,
// stats and stats_unread. A nil reader, and a store that is unavailable, hold no health, so every host reads as never
// heard. A stored health that does not decode, and any other failed read, is an error.
func hostHealths(ctx context.Context, reader *store.Reader) (map[string]storedHealth, error) {
	healths := make(map[string]storedHealth)
	if reader == nil {
		return healths, nil
	}
	rows, err := reader.NewestHostHealths(ctx)
	if errors.Is(err, store.ErrUnavailable) {
		return healths, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read host health: %w", err)
	}
	for _, row := range rows {
		health := &fleetv1.Health{}
		if err = proto.Unmarshal(row.Health, health); err != nil {
			return nil, fmt.Errorf("decode the health of %s: %w", row.Host, err)
		}
		healths[row.Host] = storedHealth{
			received:    row.Received,
			readings:    health.GetReadings(),
			stats:       health.GetStats(),
			statsUnread: health.GetStatsUnread(),
		}
	}
	return healths, nil
}

// hostReports returns the stored report of each host the store holds, by the host's name. A nil reader, and a store
// that is unavailable, hold no report, so every host reads as never heard. A stored heartbeat that does not decode,
// and any other failed read, is an error.
func hostReports(ctx context.Context, reader *store.Reader) (map[string]storedHost, error) {
	reports := make(map[string]storedHost)
	if reader == nil {
		return reports, nil
	}
	rows, err := reader.HostReports(ctx)
	if errors.Is(err, store.ErrUnavailable) {
		return reports, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read host reports: %w", err)
	}
	for _, row := range rows {
		heartbeat := &fleetv1.Heartbeat{}
		if err = proto.Unmarshal(row.Heartbeat, heartbeat); err != nil {
			return nil, fmt.Errorf("decode the heartbeat of %s: %w", row.Host, err)
		}
		reports[row.Host] = storedHost{heard: row.Heard, heartbeat: heartbeat}
	}
	return reports, nil
}
