package grants

import (
	"context"
	"log/slog"
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/pools"
)

// guidanceRig is a broker that hosts testHost and follows otherHost, on a fake clock. Its fleet pool on testHost and its
// remote pool on otherHost have one awake member each, so a second request for either waits behind the first. withWake
// makes its wakes arrive on the rig's wakes channel; without it Config.Wake is
// nil.
type guidanceRig struct {
	*wardenRig
	desk pools.Pool
}

// newGuidanceRig returns a rig on a fresh store, closed when the test ends.
func newGuidanceRig(t *testing.T, withWake bool) *guidanceRig {
	t.Helper()
	clock := newWardenClock()
	var wake func(WardenWake)
	var wakes <-chan WardenWake
	if withWake {
		wake, wakes = wardenWakes()
	}
	b := NewBroker(Config{
		Host: testHost, Hosts: map[string]HostProcesses{otherHost: nil}, Store: openStore(t), Environ: commandEnv(),
		Now: clock.Now, AfterFunc: clock.AfterFunc, Logger: slog.New(slog.DiscardHandler), Wake: wake,
		Expect: func(context.Context, string, string, string, Kind, []string) (Expectation, error) {
			return Expectation{}, nil
		},
	})
	t.Cleanup(b.Close)
	return &guidanceRig{
		wardenRig: &wardenRig{b: b, clock: clock, wakes: wakes, fleet: awakePool(t, "fleet", 1, "m1")},
		desk:      onHost(awakePool(t, "remote", 1, "d1"), otherHost),
	}
}

// guidanceRequest asks for one member of def for project, a capture whose repository is repository on host. An empty
// host is the rig's own host.
func guidanceRequest(def pools.Pool, project, host, repository string) Request {
	req := captureRequest(def, project)
	req.Host = host
	req.Repository = repository
	return req
}

// holdOn starts req, which the pool of its host grants at once, and waits for the grant. The member is awake only after
// its status runs, so the warden of the request's host is woken for the nothing that runs there first, and holdOn takes
// that wake.
func (r *guidanceRig) holdOn(t *testing.T, req Request) {
	t.Helper()
	host := r.b.hostOr(req.Host)
	c := start(t.Context(), r.b, req)
	if e := c.next(t); e.Position != 1 {
		t.Fatalf("holder event = %+v, want position 1", e)
	}
	if w := r.nextWake(t); w.Host != host || !slices.Equal(w.Reasons, []WakeReason{WakeNothingRuns}) {
		t.Fatalf("wake = %+v, want the nothing-runs wake of %s", w, host)
	}
	awaitGrant(t, c)
}

// queueOn starts req and waits for its queue position, so the request is queued behind whatever holds its pool.
func (r *guidanceRig) queueOn(t *testing.T, req Request) {
	t.Helper()
	c := start(t.Context(), r.b, req)
	if e := c.next(t); e.Position < 1 {
		t.Fatalf("event = %+v, want its queue position", e)
	}
}

// wantGuidance fails the test unless w is a wake of host for WakeGuidance alone, with the Why line why.
func wantGuidance(t *testing.T, w WardenWake, host, why string) {
	t.Helper()
	if w.Host != host || !slices.Equal(w.Reasons, []WakeReason{WakeGuidance}) || !slices.Equal(w.Why, []string{why}) {
		t.Fatalf("wake = %+v, want a wake of %s for %v with the Why line %q", w, host, WakeGuidance, why)
	}
}

// repoOnHost is a repository and the host it is on, as a BoardWait or a FleetBoard's first wait names them.
type repoOnHost struct {
	repository string
	host       string
}

// repositoriesOf returns the repository and repository host of each wait of waits, in order.
func repositoriesOf(waits []BoardWait) []repoOnHost {
	named := make([]repoOnHost, 0, len(waits))
	for _, w := range waits {
		named = append(named, repoOnHost{repository: w.Repository, host: w.RepositoryHost})
	}
	return named
}

// TestGuidanceWake_WakesHostWithMatchingWaiter checks that the warden of a host whose board holds a waiting request for
// which match holds is woken once, with WakeGuidance and the why it was given, and that the holder's host is not.
func TestGuidanceWake_WakesHostWithMatchingWaiter(t *testing.T) {
	r := newGuidanceRig(t, true)
	r.holdOn(t, guidanceRequest(r.fleet, "a", "", "/work/a"))
	r.queueOn(t, guidanceRequest(r.fleet, "b", "", "/work/b"))
	r.noWake(t)
	const why = "owner guidance for /work/b changed"
	r.b.WakeOwnerGuidance(func(_, repository string) bool { return repository == "/work/b" }, why)
	wantGuidance(t, r.nextWake(t), testHost, why)
	r.noWake(t)
}

// TestGuidanceWake_IgnoresHostWithOnlyGrantedRun checks that a host whose board holds only granted runs of the matched
// repository is not woken: box runs a request of /work/b and nothing waits on box, while desk's waiting request of
// /work/b wakes desk alone.
func TestGuidanceWake_IgnoresHostWithOnlyGrantedRun(t *testing.T) {
	r := newGuidanceRig(t, true)
	r.holdOn(t, guidanceRequest(r.fleet, "a", "", "/work/b"))
	r.holdOn(t, guidanceRequest(r.desk, "c", otherHost, "/work/c"))
	r.queueOn(t, guidanceRequest(r.desk, "d", otherHost, "/work/b"))
	r.noWake(t)
	const why = "owner guidance for /work/b changed"
	r.b.WakeOwnerGuidance(func(_, repository string) bool { return repository == "/work/b" }, why)
	wantGuidance(t, r.nextWake(t), otherHost, why)
	r.noWake(t)
}

// TestGuidanceWake_IgnoresHostWithNothingOfIt checks that a host whose board holds no waiting request of the matched
// repository is not woken: box waits for /work/c, which match does not hold for, while desk's waiting request of
// /work/b wakes desk alone.
func TestGuidanceWake_IgnoresHostWithNothingOfIt(t *testing.T) {
	r := newGuidanceRig(t, true)
	r.holdOn(t, guidanceRequest(r.fleet, "a", "", "/work/a"))
	r.holdOn(t, guidanceRequest(r.desk, "c", otherHost, "/work/e"))
	r.queueOn(t, guidanceRequest(r.fleet, "b", "", "/work/c"))
	r.queueOn(t, guidanceRequest(r.desk, "d", otherHost, "/work/b"))
	r.noWake(t)
	const why = "owner guidance for /work/b changed"
	r.b.WakeOwnerGuidance(func(_, repository string) bool { return repository == "/work/b" }, why)
	wantGuidance(t, r.nextWake(t), otherHost, why)
	r.noWake(t)
}

// TestGuidanceWake_MatchReceivesRepositoryHostAndRepository checks that match is called once for each waiting request's
// repository host and repository: a local request names the broker's own host, and a request from another host names
// that host. Match holds for none, so no host is woken.
func TestGuidanceWake_MatchReceivesRepositoryHostAndRepository(t *testing.T) {
	r := newGuidanceRig(t, true)
	r.holdOn(t, guidanceRequest(r.fleet, "a", "", "/work/a"))
	r.holdOn(t, guidanceRequest(r.desk, "c", otherHost, "/work/c"))
	r.queueOn(t, guidanceRequest(r.fleet, "b", "", "/work/b"))
	r.queueOn(t, guidanceRequest(r.desk, "d", otherHost, "/work/d"))
	var got []string
	r.b.WakeOwnerGuidance(func(host, repository string) bool {
		got = append(got, host+" "+repository)
		return false
	}, "owner guidance changed")
	want := []string{testHost + " /work/b", otherHost + " /work/d"}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("match called with %q, want %q", got, want)
	}
	r.noWake(t)
}

// TestGuidanceWake_BoardAndFleetCarryRepository checks that the waits of a host's Board and the first waits of the
// FleetBoard carry the repository each request belongs to and its repository host, the broker's own host for a local
// request.
func TestGuidanceWake_BoardAndFleetCarryRepository(t *testing.T) {
	r := newGuidanceRig(t, true)
	r.holdOn(t, guidanceRequest(r.fleet, "a", "", "/work/a"))
	r.holdOn(t, guidanceRequest(r.desk, "c", otherHost, "/work/c"))
	r.queueOn(t, guidanceRequest(r.fleet, "b", "", "/work/b"))
	r.queueOn(t, guidanceRequest(r.desk, "d", otherHost, "/work/d"))
	localWant := []repoOnHost{{"/work/b", testHost}}
	if got := repositoriesOf(r.b.Board(testHost).Waiting); !slices.Equal(got, localWant) {
		t.Fatalf("Board(%s) waits name %v, want %v", testHost, got, localWant)
	}
	deskWant := []repoOnHost{{"/work/d", otherHost}}
	if got := repositoriesOf(r.b.Board(otherHost).Waiting); !slices.Equal(got, deskWant) {
		t.Fatalf("Board(%s) waits name %v, want %v", otherHost, got, deskWant)
	}
	want := []repoOnHost{{"/work/b", testHost}, {"/work/d", otherHost}}
	if got := repositoriesOf(r.b.FleetBoard().First); !slices.Equal(got, want) {
		t.Fatalf("FleetBoard first waits name %v, want %v", got, want)
	}
}

// TestGuidanceWake_NothingAfterCloseOrWithoutWake checks that match is not called, and no wake is delivered, when the
// broker has no Config.Wake or is closed.
func TestGuidanceWake_NothingAfterCloseOrWithoutWake(t *testing.T) {
	t.Run("nil wake", func(t *testing.T) {
		r := newGuidanceRig(t, false)
		held := start(t.Context(), r.b, guidanceRequest(r.fleet, "a", "", "/work/a"))
		if e := held.next(t); e.Position != 1 {
			t.Fatalf("holder event = %+v, want position 1", e)
		}
		awaitGrant(t, held)
		r.queueOn(t, guidanceRequest(r.fleet, "b", "", "/work/b"))
		calls := 0
		r.b.WakeOwnerGuidance(func(string, string) bool { calls++; return true }, "owner guidance changed")
		if calls != 0 {
			t.Fatalf("match called %d times with no Config.Wake, want none", calls)
		}
	})
	t.Run("after close", func(t *testing.T) {
		r := newGuidanceRig(t, true)
		r.holdOn(t, guidanceRequest(r.fleet, "a", "", "/work/a"))
		r.queueOn(t, guidanceRequest(r.fleet, "b", "", "/work/b"))
		r.b.Close()
		calls := 0
		r.b.WakeOwnerGuidance(func(string, string) bool { calls++; return true }, "owner guidance changed")
		if calls != 0 {
			t.Fatalf("match called %d times after Close, want none", calls)
		}
		r.noWake(t)
	})
}
