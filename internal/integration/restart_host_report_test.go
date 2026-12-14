package integration_test

import (
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"connectrpc.com/connect"
	"golang.org/x/sys/unix"

	"github.com/joshsymonds/orrery/internal/cli"
	"github.com/joshsymonds/orrery/internal/fleetctl"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1/fleetv1connect"
	"github.com/joshsymonds/orrery/internal/inotify"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/waittest"
)

func testHostHeard(reports []store.HostReport) time.Time {
	for _, report := range reports {
		if report.Host == testHost {
			return report.Heard
		}
	}
	return time.Time{}
}

func restartHostReady(reports []store.HostReport, prior, observed time.Time) bool {
	heard := testHostHeard(reports)
	return heard.After(prior) && fleetctl.Online(heard, observed)
}

func (f *engineFixture) hostReports(t *testing.T) []store.HostReport {
	t.Helper()
	reports, err := f.reader.HostReports(t.Context())
	if err != nil {
		t.Fatalf("read host reports: %v", err)
	}
	return reports
}

func (f *engineFixture) priorHostReport(t *testing.T) time.Time {
	t.Helper()
	prior := testHostHeard(f.hostReports(t))
	if prior.IsZero() {
		t.Fatalf("no report for %s after first daemon exited", testHost)
	}
	return prior
}

// The surviving node must have reached the new daemon, not just left it a still-online seed.
// Arm before reading so a commit between the read and the wait stays queued. Both restart checks compare
// against the same seed: the final action needs no extra heartbeat if the first is still fresh.
func (f *engineFixture) waitHostReport(t *testing.T, prior time.Time) {
	t.Helper()
	watch, err := inotify.New()
	if err != nil {
		t.Fatalf("open store watch: %v", err)
	}
	defer func() {
		if closeErr := watch.Close(); closeErr != nil {
			t.Errorf("close store watch: %v", closeErr)
		}
	}()
	if _, err = watch.Add(filepath.Dir(f.dbPath), unix.IN_MODIFY|unix.IN_CREATE|unix.IN_MOVED_TO); err != nil {
		t.Fatalf("watch store directory: %v", err)
	}
	guard, stop := waittest.Guard(t)
	defer stop()
	hosts := fleetv1connect.NewHostsClient(f.client, cli.SessionBaseURL)
	for {
		reports := f.hostReports(t)
		// Use the daemon's response date, at the same second precision as stored heard times.
		resp, listErr := hosts.List(t.Context(), connect.NewRequest(&fleetv1.HostsListRequest{}))
		if listErr != nil {
			t.Fatalf("list hosts on daemon: %v", listErr)
		}
		observed, dateErr := http.ParseTime(resp.Header().Get("Date"))
		if dateErr != nil {
			t.Fatalf("read daemon response date: %v", dateErr)
		}
		heard := testHostHeard(reports)
		if restartHostReady(reports, prior, observed) {
			if !prior.IsZero() {
				t.Logf("%s online after restart: prior heard=%v, new heard=%v", testHost, prior, heard)
			}
			return
		}
		changed := make(chan error, 1)
		go func() {
			_, readErr := watch.Read()
			changed <- readErr
		}()
		select {
		case readErr := <-changed:
			if readErr != nil {
				t.Fatalf("read store watch: %v", readErr)
			}
		case <-guard:
			t.Fatalf("waiting for %s: prior=%v, latest=%v, observed=%v", testHost, prior, heard, observed)
		}
	}
}

func TestRestartHostReportFreshness(t *testing.T) {
	t.Parallel()
	prior := time.Unix(100, 0)
	fresh := prior.Add(time.Second)
	expiredAt := fresh.Add(fleetctl.OfflineAfter + time.Second)
	for _, tc := range []struct {
		name     string
		reports  []store.HostReport
		observed time.Time
		want     bool
	}{
		{"missing", nil, fresh, false},
		{"wrong host", []store.HostReport{{Host: "other", Heard: fresh}}, fresh, false},
		{"old pre-restart", []store.HostReport{{Host: testHost, Heard: prior}}, fresh, false},
		{"expired", []store.HostReport{{Host: testHost, Heard: fresh}}, expiredAt, false},
		{"fresh matching", []store.HostReport{{Host: testHost, Heard: fresh}}, fresh, true},
	} {
		got := restartHostReady(tc.reports, prior, tc.observed)
		t.Logf("%s report: accepted=%t, want %t", tc.name, got, tc.want)
		if got != tc.want {
			t.Errorf("%s report: accepted=%t, want %t", tc.name, got, tc.want)
		}
	}
}
