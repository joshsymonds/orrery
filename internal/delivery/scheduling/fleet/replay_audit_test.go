package fleet_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/delivery/scheduling/fleet"
)

func replayExample(arrivals ...time.Duration) world {
	w := backlog(firstSeed)
	w.tasks = nil
	for i, at := range arrivals {
		r := job(fmt.Sprint(i), size(2, 4, 0))
		r.Submitted, r.Budget, r.Cleanup = epoch().Add(at), "design", replayCleanup
		r.Inputs = []fleet.Input{{Digest: "one", Bytes: gib}}
		w.tasks = append(w.tasks, task{request: r, arrives: at, truth: time.Minute})
	}
	return w
}

func TestReplayCleanupAtLoss(t *testing.T) {
	t.Parallel()
	w := replayExample(0)
	for i := range 2 {
		w.hosts[i].Projects = []string{"other"}
	}
	w.hosts[2].BytesPerSecond = gib
	w.joins = 31 * time.Second
	w.dies = w.joins + 65*time.Second
	for _, build := range []func(*site) policy{func(*site) policy { return firstFit{3} }, newScheduler(t)} {
		got := replay(w, build)
		// 61 seconds from start to receipt at one quarter of 340000 micros per hour.
		if len(got.waits) != 1 || got.waits[0] != w.joins || got.lost != 0 || got.micros != 1441 ||
			got.makespan != w.dies {
			t.Errorf("%+v", got)
		}
	}
}

func TestReplayColdStarts(t *testing.T) {
	t.Parallel()
	w := replayExample(0, time.Second)
	w.hosts[0].BytesPerSecond = gib / 4
	got := replay(w, func(*site) policy { return firstFit{1} })
	if got.makespan != 75*time.Second {
		t.Errorf("second start used an incomplete transfer: %+v", got)
	}
}

func TestReplayTimeout(t *testing.T) {
	t.Parallel()
	w := replayExample(0, 0, time.Minute)
	for i := range w.tasks {
		w.tasks[i].share = "lint"
		w.tasks[i].request.Limit = 10 * time.Second
	}
	// Both attempts expire during setup. Neither the result nor the partial input can be reused.
	got := replay(w, newScheduler(t))
	if got.timeouts != 2 || got.failedConsumers != 3 || got.hits != 0 || got.joined != 1 ||
		got.transferBytes != 1000<<20 {
		t.Errorf("%+v", got)
	}
}

func TestReplayReuseBounds(t *testing.T) {
	t.Parallel()
	w := replayExample(0, 0, 2*time.Minute, 12*time.Minute)
	for i := range w.tasks {
		w.tasks[i].share = "lint"
	}
	w.tasks[1].request.Trust = []string{"bindings"}
	for _, age := range []time.Duration{0, 10 * time.Minute} {
		w.freshFor = age
		got := replay(w, func(*site) policy { return firstFit{1} })
		want := 0
		if age > 0 {
			want = 1
		}
		if got.joined != 0 || got.hits != want || got.launches != 4-want || w.tasks[0].share != "lint" {
			t.Errorf("fresh for %v: %+v", age, got)
		}
	}
}

func TestReplayInterruptedTransfer(t *testing.T) {
	t.Parallel()
	w := replayExample(0, time.Second)
	w.joins, w.dies = time.Second, 131*time.Second
	w.hosts[2].BytesPerSecond = gib / 256
	// Keep the only other large host busy until the transfer is underway.
	w.tasks[0].request.Need = size(8, 16, 1)
	w.tasks[0].request.Inputs = nil
	w.tasks[1].request.Need = size(8, 16, 0)
	for _, build := range []func(*site) policy{func(*site) policy { return firstFit{3} }, newScheduler(t)} {
		got := replay(w, build)
		// Loss after 130 seconds bills only through the 120-second report. Retry transfers a full copy.
		if got.lost != 1 || got.launches != 3 || got.micros != 11334 || got.transferBytes != gib+130*(gib/256) {
			t.Errorf("%+v", got)
		}
	}
}
