package fleet_test

import (
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/delivery/scheduling/fleet"
)

const gib = int64(1) << 30

func epoch() time.Time { return time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC) }

// clock is the fake time every ledger of a yard shares.
type clock struct {
	mu sync.Mutex
	at time.Time
}

func (c *clock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.at
}

func (c *clock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.at = c.at.Add(d)
}

// yard drives a ledger over simulated hosts through its exported operations only.
type yard struct {
	*fleet.Ledger
	t       *testing.T
	clock   *clock
	storage fleet.Storage
	policy  fleet.Policy
	seen    map[string]fleet.Observation
}

func newYard(t *testing.T, change ...func(*fleet.Policy)) *yard {
	t.Helper()
	policy := fleet.DefaultPolicy()
	policy.DecideWithin = 0
	for _, fn := range change {
		fn(&policy)
	}
	y := &yard{t: t, clock: &clock{at: epoch()}, storage: &fleet.Memory{}, policy: policy,
		seen: map[string]fleet.Observation{}}
	y.Ledger = fleet.New(y.storage, policy, y.clock.now)
	return y
}

func offering(p *fleet.Policy) { p.DecideWithin = 30 * time.Second }

func size(cpus, memory, gpus int64) fleet.Resources {
	r := fleet.Resources{MilliCPU: cpus * 1000, Memory: memory * gib, Storage: 0}
	if gpus > 0 {
		r.Devices = map[string]int64{"gpu": gpus}
	}
	return r
}

func hostA() fleet.Host {
	return fleet.Host{ID: "a", Platform: "linux/amd64", Capacity: size(8, 16, 1), Projects: []string{"orrery"}}
}

func hostB() fleet.Host {
	return fleet.Host{ID: "b", Platform: "linux/amd64", Capacity: size(4, 8, 0), Projects: []string{"orrery"}}
}

func job(id string, need fleet.Resources, change ...func(*fleet.Request)) fleet.Request {
	r := fleet.Request{ID: id, Design: "design", Project: "orrery", Platform: "linux/amd64", Need: need,
		Expected: 10 * time.Minute, Limit: 20 * time.Minute}
	for _, fn := range change {
		fn(&r)
	}
	return r
}

func quiet(r *fleet.Request) { r.Quiet = true }

func lasting(expected, limit time.Duration) func(*fleet.Request) {
	return func(r *fleet.Request) { r.Expected, r.Limit = expected, limit }
}

func (y *yard) must(err error) {
	y.t.Helper()
	if err != nil {
		y.t.Fatal(err)
	}
}

// join enrolls hosts and reports their first boot.
func (y *yard) join(hosts ...fleet.Host) {
	y.t.Helper()
	for _, h := range hosts {
		y.must(y.SetHost(y.t.Context(), h))
		y.report(fleet.Observation{Host: h.ID, Boot: h.ID + "-boot-1"})
	}
}

func (y *yard) report(o fleet.Observation) {
	y.t.Helper()
	o.At = y.clock.now()
	_, err := y.Observe(y.t.Context(), o)
	y.must(err)
	y.seen[o.Host] = o
}

// pass advances the clock in steps short enough to keep every host fresh, repeating its latest report.
func (y *yard) pass(d time.Duration) {
	y.t.Helper()
	for d > 0 {
		step := min(d, 30*time.Second)
		d -= step
		y.clock.advance(step)
		for _, o := range y.seen {
			y.report(o)
		}
	}
}

func (y *yard) enqueue(requests ...fleet.Request) {
	y.t.Helper()
	for _, r := range requests {
		y.must(y.Enqueue(y.t.Context(), r))
	}
}

func (y *yard) round() fleet.Round {
	y.t.Helper()
	r, err := y.Schedule(y.t.Context())
	y.must(err)
	return r
}

func (y *yard) snapshot() fleet.Snapshot {
	y.t.Helper()
	s, err := y.Snapshot(y.t.Context())
	y.must(err)
	return s
}

func (y *yard) launch(r fleet.Reservation) {
	y.t.Helper()
	g, err := y.Launch(y.t.Context(), r.Ticket, r.Boot)
	y.must(err)
	if !g.First {
		y.t.Fatalf("launch of %v was already granted", r.Ticket)
	}
	_, err = y.Started(y.t.Context(), r.Ticket)
	y.must(err)
}

func (y *yard) receipt(r fleet.Reservation, runtime time.Duration) fleet.Receipt {
	return fleet.Receipt{Ticket: r.Ticket, Boot: r.Boot, At: y.clock.now(), Outcome: fleet.OutcomeSucceeded,
		Runtime: runtime}
}

func (y *yard) finish(r fleet.Reservation, runtime time.Duration) fleet.Receipt {
	y.t.Helper()
	done := y.receipt(r, runtime)
	_, err := y.Finish(y.t.Context(), done)
	y.must(err)
	_, err = y.Release(y.t.Context(), r.Ticket)
	y.must(err)
	return done
}

// placed maps each admitted request to its host.
func placed(r fleet.Round) map[string]string {
	got := map[string]string{}
	for _, a := range r.Admitted {
		got[a.Request.ID] = a.Host
	}
	return got
}

func admitted(t *testing.T, r fleet.Round, id string) fleet.Reservation {
	t.Helper()
	i := slices.IndexFunc(r.Admitted, func(a fleet.Reservation) bool { return a.Request.ID == id })
	if i < 0 {
		t.Fatalf("%s was not admitted: %+v", id, r.Decisions)
	}
	return r.Admitted[i]
}

func decision(t *testing.T, r fleet.Round, id string) fleet.Decision {
	t.Helper()
	i := slices.IndexFunc(r.Decisions, func(d fleet.Decision) bool { return d.Request == id })
	if i < 0 {
		t.Fatalf("no decision about %s: %+v", id, r.Decisions)
	}
	return r.Decisions[i]
}

func codes(reasons []fleet.Reason) []string {
	got := make([]string, 0, len(reasons))
	for _, r := range reasons {
		got = append(got, r.Host+":"+string(r.Code))
	}
	slices.Sort(got)
	return got
}

func wantErr(t *testing.T, what string, got, want error) {
	t.Helper()
	if !errors.Is(got, want) {
		t.Errorf("%s = %v, want %v", what, got, want)
	}
}
