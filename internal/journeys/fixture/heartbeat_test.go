package fixture

import (
	"context"
	"errors"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/joshsymonds/orrery/internal/clock"
	"github.com/joshsymonds/orrery/internal/fleetctl"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// heartbeatNode follows the node's report loop on a driven clock: it arms the heartbeat, signals fired once the
// heartbeat is due, reports, and arms the next one. A loaded machine can hold it inside report for any time.
func heartbeatNode(t *testing.T, report func()) (*clock.Driver, <-chan struct{}) {
	t.Helper()
	driver, err := clock.NewDriver(t.TempDir(), time.Unix(1000, 0))
	if err != nil {
		t.Fatal(err)
	}
	node, err := clock.OpenDriven(driver.Path())
	if err != nil {
		t.Fatal(err)
	}
	fired, done := make(chan struct{}), make(chan struct{})
	due := node.After(fleetctl.HeartbeatInterval)
	go func() {
		defer close(done)
		<-due
		close(fired)
		report()
		node.After(fleetctl.HeartbeatInterval)
	}()
	t.Cleanup(func() {
		<-done
		if closeErr := node.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	})
	return driver, fired
}

// A world handed over before its node has reported lets the first gate read a host with no health, which wakes the
// host Warden. The start must not succeed while the report is still on its way.
func TestFirstHeartbeatIsNotOverWhileTheNodeStillReports(t *testing.T) {
	t.Parallel()
	release := make(chan struct{})
	driver, fired := heartbeatNode(t, func() { <-release })
	defer close(release)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() {
		<-fired
		cancel()
	}()
	w := &World{}
	err := w.firstHeartbeat(ctx, newRecorder(), driver, func(context.Context) error {
		t.Error("read the report before the node finished it")
		return nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("start ended with %v while the node was still reporting", err)
	}
	if w.stopTime != nil {
		t.Error("an unreported world follows the wall clock")
		if err = w.stopTime(); err != nil {
			t.Error(err)
		}
	}
}

func TestFirstHeartbeatNeedsTheReportToHaveLanded(t *testing.T) {
	t.Parallel()
	missing := errors.New("no health")
	for _, want := range []error{nil, missing} {
		var sent atomic.Bool
		driver, _ := heartbeatNode(t, func() { sent.Store(true) })
		w, rec := &World{}, newRecorder()
		err := w.firstHeartbeat(t.Context(), rec, driver, func(context.Context) error {
			if !sent.Load() {
				t.Error("read the report before the node sent it")
			}
			return want
		})
		if !errors.Is(err, want) {
			t.Errorf("got %v, want %v", err, want)
		}
		if got := len(rec.Snapshot()); (got == 1) != (want == nil) {
			t.Errorf("%d heartbeat events after %v", got, want)
		}
		if w.stopTime != nil {
			if err = w.stopTime(); err != nil {
				t.Error(err)
			}
		}
	}
}

// The controller's stored health is what the broker judges a gate by, so an absent or unread one is no report.
func TestHostReportedReadsTheControllersStoredReadings(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "orrery.db")
	if err := provisionStore(t.Context(), path); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if closeErr := st.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	})
	if err = hostReported(t.Context(), path, controllerName); err == nil {
		t.Error("a controller with no health passed")
	}
	now := time.Unix(2000, 0)
	readings := &fleetv1.HostReadings{Cpus: 4}
	for _, step := range []struct {
		host   string
		health *fleetv1.Health
		want   bool
	}{
		{"worker-a", &fleetv1.Health{Readings: readings}, false},
		{controllerName, &fleetv1.Health{ReadingsUnread: "no meminfo"}, false},
		{controllerName, &fleetv1.Health{Readings: readings}, true},
	} {
		step.health.Time = timestamppb.New(now)
		data, marshalErr := proto.Marshal(step.health)
		if marshalErr != nil {
			t.Fatal(marshalErr)
		}
		if err = st.SaveHostHealth(t.Context(), step.host, now, now, data); err != nil {
			t.Fatal(err)
		}
		if err = hostReported(t.Context(), path, controllerName); (err == nil) != step.want {
			t.Errorf("after %s sent %v: %v", step.host, step.health, err)
		}
	}
}
