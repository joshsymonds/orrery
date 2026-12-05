package server_test

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/server"
	"github.com/joshsymonds/orrery/internal/store"
)

// hostFixtureStats returns the stats of the parity fixture: one stat with a percent and one without, so the percent is
// present on the first and absent on the second.
func hostFixtureStats() []*orreryv1.HostStat {
	percent := 12.5
	return []*orreryv1.HostStat{
		{Label: "cpu", Value: "12%", Percent: &percent, Level: "ok"},
		{Label: "uptime", Value: "3d", Level: "warn"},
	}
}

// hostClient returns a generated Host client on an httptest server of handler.
func hostClient(t *testing.T, handler http.Handler) orreryv1connect.HostClient {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	httpClient := &http.Client{Transport: headerTransport{base: http.DefaultTransport, login: allowedLogin}}
	return orreryv1connect.NewHostClient(httpClient, srv.URL)
}

// TestHostStatusParity answers the fixture through Host.Status and checks the whole response against the fixture's
// concrete values: the machine's host name, each stat with its percent present exactly where the controller's health
// gave one, and the controller's entry, whose load and memory are the health's readings and whose stats are its stats.
func TestHostStatusParity(t *testing.T) {
	t.Parallel()
	host, err := os.Hostname()
	if err != nil {
		t.Fatalf("Hostname: %v", err)
	}
	path := filepath.Join(t.TempDir(), "orrery.db")
	s := openEventStore(t, path)
	saveHealthMessage(t, s, host, time.Unix(reportUnix, 0), &fleetv1.Health{
		Readings: &fleetv1.HostReadings{LoadPercent: statusLocalLoad, MemoryPercent: statusLocalMemory},
		Stats:    hostFixtureStats(),
	})
	handler := statusHandler(t, server.Config{Sessions: store.NewReader(path), Now: reportNow})

	got, err := hostClient(t, handler).Status(t.Context(), connect.NewRequest(&orreryv1.HostStatusRequest{}))
	if err != nil {
		t.Fatalf("Host.Status: %v", err)
	}
	want := &orreryv1.HostStatusResponse{
		Host:  host,
		Stats: hostFixtureStats(),
		Hosts: []*orreryv1.HostEntry{{
			Name: host, LoadPercent: statusLocalLoad, MemoryPercent: statusLocalMemory, Heard: reportUnix,
			Reachable: true, Stats: hostFixtureStats(),
		}},
	}
	if !proto.Equal(want, got.Msg) {
		t.Fatalf("Host.Status = %v, want %v", got.Msg, want)
	}
}

// TestHostStatusErrorParity checks that a stored health Host.Status cannot decode answers the concrete Connect code and
// message of an internal failure, since a failed read of the store is an error of the whole answer.
func TestHostStatusErrorParity(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "orrery.db")
	s := openEventStore(t, path)
	if err := s.SaveHostHealth(t.Context(), "garbled", time.Unix(reportUnix, 0), time.Unix(reportUnix, 0),
		[]byte("not a health")); err != nil {
		t.Fatalf("SaveHostHealth: %v", err)
	}
	handler := statusHandler(t, server.Config{Sessions: store.NewReader(path), Now: reportNow})

	_, err := hostClient(t, handler).Status(t.Context(), connect.NewRequest(&orreryv1.HostStatusRequest{}))
	assertRPCError(t, "Host.Status", err, connect.CodeInternal, "internal server error")
}

// TestHostStatusNamesThePageBuild answers Host.Status over a page whose build.txt names its build, trimmed, and over
// the same page without one, which names no build, so a page never takes a missing build for a changed one.
func TestHostStatusNamesThePageBuild(t *testing.T) {
	t.Parallel()
	withBuild := pageFS()
	withBuild["build.txt"] = &fstest.MapFile{Data: []byte("synthetic-build-1\n")}
	for _, tc := range []struct {
		name string
		web  fstest.MapFS
		want string
	}{
		{name: "build.txt names the build", web: withBuild, want: "synthetic-build-1"},
		{name: "no build.txt", web: pageFS(), want: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			handler, err := server.New(server.Config{
				Logins: []string{allowedLogin},
				Tmux:   newTmuxClient(t),
				Push:   newPushStore(t),
				Web:    tc.web,
			})
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			got, err := hostClient(t, handler).Status(t.Context(),
				connect.NewRequest(&orreryv1.HostStatusRequest{}))
			if err != nil {
				t.Fatalf("Host.Status: %v", err)
			}
			if got.Msg.GetPageBuild() != tc.want {
				t.Errorf("page_build = %q, want %q", got.Msg.GetPageBuild(), tc.want)
			}
		})
	}
}
