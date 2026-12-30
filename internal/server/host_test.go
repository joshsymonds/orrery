package server_test

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	fleetv1 "github.com/joshsymonds/vada/internal/gen/vada/fleet/v1"
	vadav1 "github.com/joshsymonds/vada/internal/gen/vada/v1"
	"github.com/joshsymonds/vada/internal/gen/vada/v1/vadav1connect"
	"github.com/joshsymonds/vada/internal/server"
	"github.com/joshsymonds/vada/internal/store"
)

// hostFixtureStats returns the stats of the parity fixture: one stat with a percent and one without, so the percent is
// present on the first and absent on the second.
func hostFixtureStats() []*vadav1.HostStat {
	percent := 12.5
	return []*vadav1.HostStat{
		{Label: "cpu", Value: "12%", Percent: &percent, Level: "ok"},
		{Label: "uptime", Value: "3d", Level: "warn"},
	}
}

// hostClient returns a generated Host client on an httptest server of handler.
func hostClient(t *testing.T, handler http.Handler) vadav1connect.HostClient {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	httpClient := &http.Client{Transport: headerTransport{base: http.DefaultTransport, login: allowedLogin}}
	return vadav1connect.NewHostClient(httpClient, srv.URL)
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
	path := filepath.Join(t.TempDir(), "vada.db")
	s := openEventStore(t, path)
	saveHealthMessage(t, s, host, time.Unix(reportUnix, 0), &fleetv1.Health{
		Readings: &fleetv1.HostReadings{LoadPercent: statusLocalLoad, MemoryPercent: statusLocalMemory},
		Stats:    hostFixtureStats(),
	})
	handler := statusHandler(t, server.Config{Sessions: store.NewReader(path), Now: reportNow})

	got, err := hostClient(t, handler).Status(t.Context(), connect.NewRequest(&vadav1.HostStatusRequest{}))
	if err != nil {
		t.Fatalf("Host.Status: %v", err)
	}
	want := &vadav1.HostStatusResponse{
		OwnerScope: "65b1be2dfb511121898d1b2f41aa75b1bc1bd57281f3408bb49464979c95a369",
		Host:       host,
		Stats:      hostFixtureStats(),
		Hosts: []*vadav1.HostEntry{{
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
	path := filepath.Join(t.TempDir(), "vada.db")
	s := openEventStore(t, path)
	if err := s.SaveHostHealth(t.Context(), "garbled", time.Unix(reportUnix, 0), time.Unix(reportUnix, 0),
		[]byte("not a health")); err != nil {
		t.Fatalf("SaveHostHealth: %v", err)
	}
	handler := statusHandler(t, server.Config{Sessions: store.NewReader(path), Now: reportNow})

	_, err := hostClient(t, handler).Status(t.Context(), connect.NewRequest(&vadav1.HostStatusRequest{}))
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
				connect.NewRequest(&vadav1.HostStatusRequest{}))
			if err != nil {
				t.Fatalf("Host.Status: %v", err)
			}
			if got.Msg.GetPageBuild() != tc.want {
				t.Errorf("page_build = %q, want %q", got.Msg.GetPageBuild(), tc.want)
			}
		})
	}
}

func TestHostStatusOwnerScope(t *testing.T) {
	t.Parallel()
	handler := statusHandler(t, server.Config{
		Logins:   []string{allowedLogin, otherLogin},
		Sessions: store.NewReader(seedReports(t, controllerReport())), Now: reportNow,
	})
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	hosts := vadav1connect.NewHostClient(srv.Client(), srv.URL)
	read := func(login string, msg *vadav1.HostStatusRequest) string {
		t.Helper()
		req := connect.NewRequest(msg)
		req.Header().Set(server.HeaderLogin, login)
		req.Header().Set(server.HeaderClient, client)
		res, err := hosts.Status(t.Context(), req)
		if err != nil {
			t.Fatal(err)
		}
		if res.Msg.OwnerScope == "" || strings.Contains(res.Msg.String(), login) {
			t.Errorf("missing scope or exposed login: %v", res.Msg)
		}
		return res.Msg.OwnerScope
	}
	a := read(allowedLogin, &vadav1.HostStatusRequest{})
	b := read(otherLogin, &vadav1.HostStatusRequest{})
	if a == b {
		t.Error("ordinary polls shared a scope across logins")
	}
	for login, want := range map[string]string{allowedLogin: a, otherLogin: b} {
		for _, msg := range []*vadav1.HostStatusRequest{{IncludeFolders: true}, {IncludeCheckouts: true}, {}} {
			if got := read(login, msg); got != want {
				t.Errorf("%s status %v scope = %q, want %q", login, msg, got, want)
			}
		}
	}
}
