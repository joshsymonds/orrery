package server

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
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
// remote host's status is the report it last stored, read from reader at now.
type hostServer struct {
	runner    *hoststatus.Runner
	pageBuild string
	name      string
	localLoad func() (node.Load, error)
	hosts     []*node.Client
	reader    *store.Reader
	now       func() time.Time
}

// storedHost is the last report of one hosts.toml host as the store holds it: when the controller heard the host, and
// the heartbeat the host sent then.
type storedHost struct {
	heard     time.Time
	heartbeat *fleetv1.Heartbeat
}

// newHostHandler returns the path and handler that serve Host over runner, naming web's page build, and listing the
// controller as name, with its load from localLoad (hostload.Local when nil), and then each of hosts. Each remote
// host's status is read from the reports reader holds, judged at now.
func newHostHandler(
	runner *hoststatus.Runner,
	web fs.FS,
	name string,
	reader *store.Reader,
	now func() time.Time,
	localLoad func() (node.Load, error),
	hosts []*node.Client,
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
	entries, err := s.hostEntries(ctx)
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

// hostEntries returns the status of each host: the controller's first, then each of s.hosts in order, each remote host
// from its stored report. No host is asked, so the answer waits on no host.
func (s hostServer) hostEntries(ctx context.Context) ([]*v1.HostEntry, error) {
	reports, err := hostReports(ctx, s.reader)
	if err != nil {
		return nil, err
	}
	now := s.now()
	entries := make([]*v1.HostEntry, 0, len(s.hosts)+1)
	entries = append(entries, s.controllerEntry())
	for _, client := range s.hosts {
		entries = append(entries, remoteEntry(client.Name(), reports, now))
	}
	return entries, nil
}

// controllerEntry returns the controller's entry, which is reachable since this controller answers. A localLoad that
// fails leaves both percents 0, and the answer still carries the entry.
func (s hostServer) controllerEntry() *v1.HostEntry {
	entry := &v1.HostEntry{Name: s.name, Reachable: true}
	load, err := s.localLoad()
	if err != nil {
		return entry
	}
	entry.LoadPercent, entry.MemoryPercent = load.LoadPercent, load.MemoryPercent
	return entry
}

// remoteEntry returns the entry of the host named name from its stored report in reports, judged at now. A host with
// no report has heard 0, is unreachable, and has both percents 0. Otherwise the entry carries the unix seconds the
// host was heard at and the percents it last reported, which an offline host keeps. It is reachable while
// fleetctl.Online counts the host as heard.
func remoteEntry(name string, reports map[string]storedHost, now time.Time) *v1.HostEntry {
	entry := &v1.HostEntry{Name: name}
	report, ok := reports[name]
	if !ok {
		return entry
	}
	entry.LoadPercent = report.heartbeat.GetLoadPercent()
	entry.MemoryPercent = report.heartbeat.GetMemoryPercent()
	entry.Heard = report.heard.Unix()
	entry.Reachable = fleetctl.Online(report.heard, now)
	return entry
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
