package enginehost

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/holderhost"
	"github.com/joshsymonds/orrery/internal/schedule"
)

// scheduleAwayHost is the remote host of the placement tests. Its reach is the test's to set: Flip sets it and closes the
// channel the last Reach returned, as a change of the host's reach does. Reached is signaled at each Reach, so a test
// knows the check is waiting on the host.
type scheduleAwayHost struct {
	holderhost.Host
	reached chan struct{}

	mu        sync.Mutex
	reachable bool
	changed   chan struct{}
}

func newScheduleAwayHost() *scheduleAwayHost {
	return &scheduleAwayHost{reached: make(chan struct{}, 1), changed: make(chan struct{})}
}

// Reach reports the reach the test set, and the channel that closes at the next Flip.
func (h *scheduleAwayHost) Reach() (bool, <-chan struct{}) {
	h.mu.Lock()
	defer h.mu.Unlock()
	select {
	case h.reached <- struct{}{}:
	default:
	}
	return h.reachable, h.changed
}

// Flip sets the reach of the host, and closes the channel the last Reach returned.
func (h *scheduleAwayHost) Flip(reachable bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.reachable = reachable
	close(h.changed)
	h.changed = make(chan struct{})
}

// scheduleAwayName is the orrery name of the remote host in the placement tests.
const scheduleAwayName = "far-desk"

// newPlacementManager returns a real Manager whose controller is testHostName and whose remote host is away.
func newPlacementManager(t *testing.T, away *scheduleAwayHost) *Manager {
	t.Helper()
	sh := "/bin/sh"
	return newHostedManager(t, Config{
		Shell:   sh,
		Claude:  "claude",
		Environ: []string{"HOME=" + t.TempDir(), "PATH=/usr/bin:/bin"},
		Now:     fixedClock,
		Hosts:   map[string]holderhost.Host{scheduleAwayName: away},
	})
}

// checkInBackground runs CheckSelection for selection under ctx in a goroutine, and returns the channel of its result.
func checkInBackground(ctx context.Context, m *Manager, selection schedule.Selection) <-chan error {
	done := make(chan error, 1)
	go func() { done <- m.CheckSelection(ctx, selection) }()
	return done
}

// awaitSignal waits for the signal, and fails the test when it does not come: the guard only ends a hung test.
func awaitSignal(t *testing.T, signal <-chan struct{}) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(30 * time.Second):
		t.Fatal("timed out waiting for the check to read the host's reach")
	}
}

// awaitResult waits for the result of a check, and fails the test when it does not come.
func awaitResult(t *testing.T, done <-chan error) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(30 * time.Second):
		t.Fatal("timed out waiting for CheckSelection to return")
		return nil
	}
}

// TestCheckSelectionAwayHostWaitsAndReportsAway shows that a scheduled run on a host that does not answer is held, not
// launched elsewhere or against its directory: the check waits on the host's reach, and when its context ends first it
// reports the host as not answering, wrapping ErrHostUnreachable.
func TestCheckSelectionAwayHostWaitsAndReportsAway(t *testing.T) {
	t.Parallel()
	away := newScheduleAwayHost()
	m := newPlacementManager(t, away)
	selection := schedule.Selection{Host: scheduleAwayName, Dir: t.TempDir()}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := checkInBackground(ctx, m, selection)
	awaitSignal(t, away.reached)
	cancel()

	err := awaitResult(t, done)
	if !errors.Is(err, ErrHostUnreachable) {
		t.Fatalf("CheckSelection = %v, want an error matching ErrHostUnreachable", err)
	}
	if want := "host " + scheduleAwayName + " is not answering"; !strings.Contains(err.Error(), want) {
		t.Fatalf("CheckSelection = %q, want it to name the away host with %q", err, want)
	}
}

// TestCheckSelectionAwayHostMissingDirReportsAway shows that the wait on an away host comes before the directory check:
// a directory that does not exist is not reported while the host is away.
func TestCheckSelectionAwayHostMissingDirReportsAway(t *testing.T) {
	t.Parallel()
	away := newScheduleAwayHost()
	m := newPlacementManager(t, away)
	selection := schedule.Selection{Host: scheduleAwayName, Dir: t.TempDir() + "/missing"}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := checkInBackground(ctx, m, selection)
	awaitSignal(t, away.reached)
	cancel()

	err := awaitResult(t, done)
	if !errors.Is(err, ErrHostUnreachable) {
		t.Fatalf("CheckSelection = %v, want ErrHostUnreachable, not the directory error", err)
	}
	if errors.Is(err, ErrBadDir) {
		t.Fatalf("CheckSelection = %v, must not report the directory while the host is away", err)
	}
}

// TestCheckSelectionAwayHostReturnsThenChecksDir shows that a check which waited on an away host proceeds once the host
// answers, and then reports the directory: a missing one is ErrBadDir, and an existing one passes.
func TestCheckSelectionAwayHostReturnsThenChecksDir(t *testing.T) {
	t.Parallel()
	t.Run("existing directory passes", func(t *testing.T) {
		t.Parallel()
		away := newScheduleAwayHost()
		m := newPlacementManager(t, away)
		selection := schedule.Selection{Host: scheduleAwayName, Dir: t.TempDir()}

		done := checkInBackground(t.Context(), m, selection)
		awaitSignal(t, away.reached)
		away.Flip(true)

		if err := awaitResult(t, done); err != nil {
			t.Fatalf("CheckSelection after the host answers = %v, want nil", err)
		}
	})
	t.Run("missing directory is refused", func(t *testing.T) {
		t.Parallel()
		away := newScheduleAwayHost()
		m := newPlacementManager(t, away)
		selection := schedule.Selection{Host: scheduleAwayName, Dir: t.TempDir() + "/missing"}

		done := checkInBackground(t.Context(), m, selection)
		awaitSignal(t, away.reached)
		away.Flip(true)

		err := awaitResult(t, done)
		if !errors.Is(err, ErrBadDir) {
			t.Fatalf("CheckSelection after the host answers = %v, want ErrBadDir", err)
		}
	})
}
