package server

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"net/http"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/vada/internal/fleetctl"
	enginev1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
	"github.com/joshsymonds/vada/internal/gen/vada/engine/v1/enginev1connect"
	fleetv1 "github.com/joshsymonds/vada/internal/gen/vada/fleet/v1"
	v1 "github.com/joshsymonds/vada/internal/gen/vada/v1"
	vadav1connect "github.com/joshsymonds/vada/internal/gen/vada/v1/vadav1connect"
	"github.com/joshsymonds/vada/internal/store"
)

// pageBuildFile is the file of the built page that names its build, which scripts/build-web.sh writes beside the bundle.
const pageBuildFile = "build.txt"

// hostServer answers vada.v1.Host with pageBuild, the build of the page serve holds, and with the status of each
// host: the controller, named name, then each of hosts in order. Every host's status, the controller's included, is the
// newest health it sent, read from reader at now.
type hostServer struct {
	control     controlServer
	threads     enginev1connect.ServiceThreadsClient
	defaultHost string
	pageBuild   string
	name        string
	hosts       []string
	reader      *store.Reader
	now         func() time.Time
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

// newHostHandler returns the path and handler that serve Host, naming web's page build, and listing the controller as
// name, then each of hosts. Each host's status is read from the health and inbox reader holds, judged at now.
func newHostHandler(cfg Config, name string, now func() time.Time) (string, http.Handler) {
	answers := hostServer{
		control:     newControlServer(cfg.Engine, cfg.ControlTimeout, cfg.Home, cfg.Steps, name, cfg.Fleet, cfg.Hosts),
		threads:     cfg.Threads,
		defaultHost: cfg.DefaultHost, pageBuild: pageBuildOf(cfg.Web),
		name: name, hosts: cfg.Hosts, reader: cfg.Sessions, now: now,
	}
	return vadav1connect.NewHostHandler(answers, cfg.HandlerOptions...)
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

// Status answers Host.Status with the controller's name, the stats of its newest health, the page build, and the status
// of each host. The controller is one host like the others, so its entry and the answer's stats are read from its
// stored health, and a controller with no health reads as a listed host with none does.
func (s hostServer) Status(
	ctx context.Context,
	req *connect.Request[v1.HostStatusRequest],
) (*connect.Response[v1.HostStatusResponse], error) {
	controller, entries, err := s.hostEntries(ctx)
	if err != nil {
		return nil, connectError(err)
	}
	var scope string
	if login := req.Header().Get(HeaderLogin); login != "" {
		scope = fmt.Sprintf("%x", sha256.Sum256([]byte("field/"+login)))
	}
	checkouts := req.Msg.GetIncludeCheckouts()
	if req.Msg.GetIncludeFolders() || checkouts {
		if folderErr := s.addFolders(ctx, entries, checkouts); folderErr != nil {
			return nil, folderErr
		}
	}
	return connect.NewResponse(&v1.HostStatusResponse{
		OwnerScope: scope,
		Host:       s.name, DefaultHost: s.defaultHost,
		Stats:     controller.GetStats(),
		PageBuild: s.pageBuild,
		Hosts:     entries,
	}), nil
}

func (s hostServer) addFolders(ctx context.Context, entries []*v1.HostEntry, checkouts bool) error {
	var dirs []*enginev1.ProjectDirectory
	reports, readErr := hostReports(ctx, s.reader)
	if readErr != nil {
		return connectError(readErr)
	}
	for _, entry := range entries {
		if !entry.GetReachable() {
			continue
		}
		beat := reports[entry.GetName()].heartbeat
		paths := slices.Concat(beat.GetRoots(), beat.GetFolders())
		slices.Sort(paths)
		entry.Folders = slices.Compact(paths)
		if !checkouts {
			continue
		}
		for _, dir := range entry.Folders {
			if beat.GetCheckouts()[dir] != "" {
				dirs = append(dirs, &enginev1.ProjectDirectory{Host: entry.Name, Dir: dir})
			}
		}
	}
	s.addCheckouts(ctx, entries, dirs)
	return nil
}

// hostEntries returns the controller's entry, then the entry of each of s.hosts in order. Each entry is read from the
// newest stored health and the untaken inbox items of its host. No host is asked, so the answer waits on no host.
func (s hostServer) hostEntries(ctx context.Context) (*v1.HostEntry, []*v1.HostEntry, error) {
	healths, err := hostHealths(ctx, s.reader)
	if err != nil {
		return nil, nil, err
	}
	inbox, err := hostInbox(ctx, s.reader)
	if err != nil {
		return nil, nil, err
	}
	now := s.now()
	controller := remoteEntry(s.name, healths, inbox, now)
	entries := make([]*v1.HostEntry, 0, len(s.hosts)+1)
	entries = append(entries, controller)
	for _, host := range s.hosts {
		entries = append(entries, remoteEntry(host, healths, inbox, now))
	}
	return controller, entries, nil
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
