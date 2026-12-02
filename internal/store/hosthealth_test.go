package store_test

import (
	"bytes"
	"slices"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store"
)

// Synthetic host names and times. The times are fixed, so no test reads a real clock. hostHealthAlpha sorts before
// hostHealthOmega, so host order is not the order the tests store their rows in.
const (
	hostHealthAlpha = "synthetic-host-alpha"
	hostHealthOmega = "synthetic-host-omega"
	hostHealthAt    = int64(1_700_000_000)
)

// saveHostHealth saves health as a message of host, sent at hostTime and received at received, and fails the test on
// an error.
func saveHostHealth(t *testing.T, s *store.Store, host string, hostTime, received time.Time, health string) {
	t.Helper()
	if err := s.SaveHostHealth(t.Context(), host, hostTime, received, []byte(health)); err != nil {
		t.Fatalf("SaveHostHealth of %s: %v", host, err)
	}
}

// sameHostHealth reports whether a and b hold the same host, host time, receipt time and bytes.
func sameHostHealth(a, b store.HostHealth) bool {
	return a.Host == b.Host && a.HostTime.Equal(b.HostTime) && a.Received.Equal(b.Received) &&
		bytes.Equal(a.Health, b.Health)
}

// TestHealthInboxStoreKeepsEveryRow checks that each SaveHostHealth of a host adds a row rather than replacing one.
func TestHealthInboxStoreKeepsEveryRow(t *testing.T) {
	t.Parallel()
	s, _ := openEpicCallStore(t)
	for n, health := range []string{"first health", "second health", "third health"} {
		at := time.Unix(hostHealthAt+int64(n), 0)
		saveHostHealth(t, s, hostHealthOmega, at, at, health)
	}
	if got := store.CountHostHealth(t, s, hostHealthOmega); got != 3 {
		t.Errorf("health messages of %s = %d, want 3", hostHealthOmega, got)
	}
}

// TestHealthInboxStoreNewestRow checks that NewestHostHealth returns the last message saved for a host, with its host
// time, receipt time and bytes, and that a later message of another host does not change it. A host that never saved
// returns false with no error. Reader.NewestHostHealths lists one row per host, the newest, in host order, and that is
// not the order the rows were stored in.
func TestHealthInboxStoreNewestRow(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s, path := openEpicCallStore(t)
	saveHostHealth(t, s, hostHealthOmega, time.Unix(hostHealthAt, 0), time.Unix(hostHealthAt, 0), "first health of omega")
	newest := store.HostHealth{
		Host:     hostHealthOmega,
		HostTime: time.Unix(hostHealthAt+5, 0),
		Received: time.Unix(hostHealthAt+10, 0),
		Health:   []byte("newest health of omega"),
	}
	saveHostHealth(t, s, hostHealthOmega, newest.HostTime, newest.Received, string(newest.Health))
	alpha := store.HostHealth{
		Host:     hostHealthAlpha,
		HostTime: time.Unix(hostHealthAt+20, 0),
		Received: time.Unix(hostHealthAt+20, 0),
		Health:   []byte("health of alpha"),
	}
	saveHostHealth(t, s, hostHealthAlpha, alpha.HostTime, alpha.Received, string(alpha.Health))

	got, ok, err := s.NewestHostHealth(ctx, hostHealthOmega)
	if err != nil {
		t.Fatalf("NewestHostHealth: %v", err)
	}
	if !ok || !sameHostHealth(got, newest) {
		t.Errorf("NewestHostHealth = %+v, %t; want %+v, true", got, ok, newest)
	}

	if _, ok, err := s.NewestHostHealth(ctx, "synthetic-host-never"); err != nil || ok {
		t.Errorf("NewestHostHealth of a host that never saved = ok %t, err %v; want false and no error", ok, err)
	}

	listed, err := store.NewReader(path).NewestHostHealths(ctx)
	if err != nil {
		t.Fatalf("NewestHostHealths: %v", err)
	}
	want := []store.HostHealth{alpha, newest}
	if len(listed) != len(want) || !slices.EqualFunc(listed, want, sameHostHealth) {
		t.Errorf("NewestHostHealths = %+v, want %+v", listed, want)
	}
}

// TestHealthInboxStorePrunesByEventRetention checks that a save prunes every host's rows received more than
// EventRetention before it. A row received at t survives a save at t+EventRetention, since its receipt is not before
// the cutoff, and is gone after a save at t+EventRetention+1s. A row inside the window stays.
func TestHealthInboxStorePrunesByEventRetention(t *testing.T) {
	t.Parallel()
	s, _ := openEpicCallStore(t)
	received := time.Unix(hostHealthAt, 0)
	saveHostHealth(t, s, hostHealthOmega, received, received, "received at t")

	atRetention := received.Add(store.EventRetention)
	saveHostHealth(t, s, hostHealthAlpha, atRetention, atRetention, "saved at t+EventRetention")
	if got := store.CountHostHealth(t, s, hostHealthOmega); got != 1 {
		t.Errorf("health messages of %s after a save at t+EventRetention = %d, want 1", hostHealthOmega, got)
	}

	pastRetention := atRetention.Add(time.Second)
	saveHostHealth(t, s, hostHealthAlpha, pastRetention, pastRetention, "saved at t+EventRetention+1s")
	if got := store.CountHostHealth(t, s, hostHealthOmega); got != 0 {
		t.Errorf("health messages of %s after a save at t+EventRetention+1s = %d, want 0", hostHealthOmega, got)
	}
	if got := store.CountHostHealth(t, s, hostHealthAlpha); got != 2 {
		t.Errorf("health messages of %s inside the window = %d, want 2", hostHealthAlpha, got)
	}
}
