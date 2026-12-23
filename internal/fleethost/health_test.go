package fleethost_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/fleethost"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/node"
)

// healthReceivedAt returns the time the controller received the health that the tests' host sends.
func healthReceivedAt() time.Time {
	return time.Date(2026, time.December, 2, 9, 30, 0, 0, time.UTC)
}

// healthKeeper is the fleethost.Keeper of the health tests. Its Health answers health, received at received, or readErr when
// readErr is set. It counts each CallHost, so a test sees whether the Host queued any Work for its host.
type healthKeeper struct {
	health   *fleetv1.Health
	received time.Time
	readErr  error
	// calls counts the CallHost calls.
	calls int
}

// Compile-time check that *healthKeeper is a fleethost.Keeper.
var _ fleethost.Keeper = (*healthKeeper)(nil)

// CallHost counts the call and refuses it, since a health read queues no Work.
func (k *healthKeeper) CallHost(context.Context, string, *fleetv1.Work) (*fleetv1.Result, error) {
	k.calls++
	return nil, errors.New("health keeper: unexpected work")
}

// Ready reports the host ready, with a channel that never closes.
func (*healthKeeper) Ready(string) (bool, <-chan struct{}) {
	return true, make(chan struct{})
}

// Reach reports the host reachable, with a channel that never closes.
func (*healthKeeper) Reach(string) (bool, <-chan struct{}) {
	return true, make(chan struct{})
}

// Heard returns the zero time, since the tests read no heard time.
func (*healthKeeper) Heard(string) time.Time {
	return time.Time{}
}

// Heartbeat has no heartbeat to return, since the tests read none.
func (*healthKeeper) Heartbeat(context.Context, string) (*fleetv1.Heartbeat, time.Time, error) {
	return nil, time.Time{}, errors.New("health keeper: no heartbeat")
}

// Health returns the health the test sets, with the time it was received, or the read error the test sets.
func (k *healthKeeper) Health(context.Context, string) (*fleetv1.Health, time.Time, error) {
	if k.readErr != nil {
		return nil, time.Time{}, k.readErr
	}
	return k.health, k.received, nil
}

// Follow counts the call and refuses it, since a health read queues no Work.
func (k *healthKeeper) Follow(context.Context, string, *fleetv1.Work) (string, error) {
	k.calls++
	return "", errors.New("health keeper: unexpected follow")
}

// Feed returns a FollowFeed with no pushes, since a health read runs no follow.
func (k *healthKeeper) Feed(string, string, int64) fleethost.FollowFeed {
	return refusedFeed{}
}

// Cursor counts the call and refuses it, since a health read queues no Work.
func (k *healthKeeper) Cursor(context.Context, string, *fleetv1.Cursor) error {
	k.calls++
	return errors.New("health keeper: unexpected cursor")
}

// requireNoWork fails t unless the Keeper was asked for no Work: no CallHost.
func (k *healthKeeper) requireNoWork(t *testing.T) {
	t.Helper()
	if k.calls != 0 {
		t.Fatalf("the host was asked %d calls, want none: a health read queues no Work", k.calls)
	}
}

// healthReadings returns the readings of the tests' host: its load and memory.
func healthReadings() *fleetv1.HostReadings {
	return &fleetv1.HostReadings{
		LoadPercent:   42.5,
		MemoryPercent: 61.25,
	}
}

// requireNamed fails t unless err is an error that names hostName and each of reasons.
func requireNamed(t *testing.T, op string, err error, reasons []string) {
	t.Helper()
	if err == nil {
		t.Fatalf("%s = nil error, want one naming %s", op, hostName)
	}
	for _, want := range slices.Concat([]string{hostName}, reasons) {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("%s error = %v, want it to name %q", op, err, want)
		}
	}
}

// TestHealthInboxLoadReadsNewestHealth checks that Load is the load and memory percents that the newest health's readings
// hold, read again from the Keeper on each call, and that a read queues no Work for the host.
func TestHealthInboxLoadReadsNewestHealth(t *testing.T) {
	t.Parallel()
	keeper := &healthKeeper{health: &fleetv1.Health{Readings: healthReadings()}, received: healthReceivedAt()}
	host := fleethost.New(fleethost.Config{Name: hostName, Keeper: keeper})

	load, err := host.Load(t.Context())
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if want := (node.Load{LoadPercent: 42.5, MemoryPercent: 61.25}); load != want {
		t.Fatalf("Load = %+v, want %+v", load, want)
	}

	keeper.health = &fleetv1.Health{Readings: &fleetv1.HostReadings{LoadPercent: 10, MemoryPercent: 20}}
	load, err = host.Load(t.Context())
	if err != nil {
		t.Fatalf("Load after a newer health: %v", err)
	}
	if want := (node.Load{LoadPercent: 10, MemoryPercent: 20}); load != want {
		t.Fatalf("Load after a newer health = %+v, want %+v", load, want)
	}
	keeper.requireNoWork(t)
}

// TestHealthInboxLoadWithoutReadings checks that a host with no health, whose health says its readings are unread, or
// whose health carries no readings has no load: the read is an error that names the host and the reason.
func TestHealthInboxLoadWithoutReadings(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		health   *fleetv1.Health
		received time.Time
		// reasons are the texts that each error must name, besides the host.
		reasons []string
	}{
		{
			name:    "no health",
			health:  &fleetv1.Health{Readings: healthReadings()},
			reasons: []string{"sent no health"},
		},
		{
			name:     "readings unread",
			health:   &fleetv1.Health{ReadingsUnread: "the host has no /proc/meminfo"},
			received: healthReceivedAt(),
			reasons:  []string{"no readings", "the host has no /proc/meminfo"},
		},
		{
			name:     "no readings",
			health:   &fleetv1.Health{},
			received: healthReceivedAt(),
			reasons:  []string{"no readings"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			keeper := &healthKeeper{health: tc.health, received: tc.received}
			host := fleethost.New(fleethost.Config{Name: hostName, Keeper: keeper})

			_, err := host.Load(t.Context())
			requireNamed(t, "Load", err, tc.reasons)
			keeper.requireNoWork(t)
		})
	}
}

// TestHealthInboxLoadReadError checks that a read of the health that fails is returned wrapped, so that Load
// matches the read's own error.
func TestHealthInboxLoadReadError(t *testing.T) {
	t.Parallel()
	readErr := errors.New("read the health: the store is closed")
	keeper := &healthKeeper{readErr: readErr}
	host := fleethost.New(fleethost.Config{Name: hostName, Keeper: keeper})

	if _, err := host.Load(t.Context()); !errors.Is(err, readErr) {
		t.Fatalf("Load = %v, want an error matching the read error", err)
	}
	keeper.requireNoWork(t)
}
