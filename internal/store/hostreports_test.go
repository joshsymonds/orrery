package store_test

import (
	"bytes"
	"slices"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store"
)

// Synthetic host names and times. The times are fixed, so no test reads a real clock.
const (
	hostReportHostA = "synthetic-host-a"
	hostReportHostB = "synthetic-host-b"
	hostReportHeard = int64(1_700_000_000)
)

// sameHostReport reports whether a and b hold the same host, heard time and heartbeat.
func sameHostReport(a, b store.HostReport) bool {
	return a.Host == b.Host && a.Heard.Equal(b.Heard) && bytes.Equal(a.Heartbeat, b.Heartbeat)
}

// TestHostReportsStoreKeepsLatestHeartbeat checks that a second SaveHostReport of a host replaces its first: HostReport
// and the reader's listing both return the second heartbeat and its heard time, and the host is listed once.
func TestHostReportsStoreKeepsLatestHeartbeat(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s, path := openEpicCallStore(t)
	first := time.Unix(hostReportHeard, 0)
	second := time.Unix(hostReportHeard+10, 0)
	if err := s.SaveHostReport(ctx, hostReportHostA, first, []byte("first heartbeat")); err != nil {
		t.Fatalf("SaveHostReport first: %v", err)
	}
	if err := s.SaveHostReport(ctx, hostReportHostA, second, []byte("second heartbeat")); err != nil {
		t.Fatalf("SaveHostReport second: %v", err)
	}

	got, ok, err := s.HostReport(ctx, hostReportHostA)
	if err != nil {
		t.Fatalf("HostReport: %v", err)
	}
	want := store.HostReport{Host: hostReportHostA, Heard: second, Heartbeat: []byte("second heartbeat")}
	if !ok || !sameHostReport(got, want) {
		t.Errorf("HostReport = %+v, %t; want %+v, true", got, ok, want)
	}

	listed, err := store.NewReader(path).HostReports(ctx)
	if err != nil {
		t.Fatalf("HostReports: %v", err)
	}
	if len(listed) != 1 || !sameHostReport(listed[0], want) {
		t.Errorf("HostReports = %+v, want the one host with %+v", listed, want)
	}
}

// TestHostReportsStoreListsEachHost checks that each host keeps its own heartbeat, that HostReports lists the hosts in
// host order, and that a host which has never reported is absent: HostReport returns false with no error.
func TestHostReportsStoreListsEachHost(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s, path := openEpicCallStore(t)
	heardB := time.Unix(hostReportHeard, 0)
	heardA := time.Unix(hostReportHeard+5, 0)
	if err := s.SaveHostReport(ctx, hostReportHostB, heardB, []byte("heartbeat of b")); err != nil {
		t.Fatalf("SaveHostReport of %s: %v", hostReportHostB, err)
	}
	if err := s.SaveHostReport(ctx, hostReportHostA, heardA, []byte("heartbeat of a")); err != nil {
		t.Fatalf("SaveHostReport of %s: %v", hostReportHostA, err)
	}

	listed, err := store.NewReader(path).HostReports(ctx)
	if err != nil {
		t.Fatalf("HostReports: %v", err)
	}
	want := []store.HostReport{
		{Host: hostReportHostA, Heard: heardA, Heartbeat: []byte("heartbeat of a")},
		{Host: hostReportHostB, Heard: heardB, Heartbeat: []byte("heartbeat of b")},
	}
	if len(listed) != len(want) || !slices.EqualFunc(listed, want, sameHostReport) {
		t.Errorf("HostReports = %+v, want %+v", listed, want)
	}

	if _, ok, err := s.HostReport(ctx, "synthetic-host-never"); err != nil || ok {
		t.Errorf("HostReport of a host that never reported = ok %t, err %v; want false and no error", ok, err)
	}
}
