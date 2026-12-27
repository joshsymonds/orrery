package fleet_test

import (
	"cmp"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/delivery/scheduling/fleet"
)

// The replay runs one synthetic backlog under three placement policies on the same simulated hosts. The Scheduler run
// drives the production Ledger. Durations are simulated, so the results compare policies and say nothing about real
// machines.

const (
	replaySeeds = 20
	// firstSeed starts a range the policy was not tuned on. Seeds 1 to 20 were used to choose Policy.AgeStep.
	firstSeed     = 101
	replayJobs    = 70
	replayCleanup = 10 * time.Second
	starvedAfter  = time.Hour
	replayReport  = 2 * time.Minute // hosts report at least this often
)

// task is one arrival. truth is how long it really runs, which no policy is told.
type task struct {
	request fleet.Request
	arrives time.Duration
	truth   time.Duration
	share   string // tasks with the same key accept each other's result
}

type world struct {
	hosts       []fleet.Host
	tasks       []task
	joins, dies time.Duration // of the transient host
}

func backlog(seed uint64) world {
	rng := rand.New(rand.NewPCG(seed, 8))
	local, small := hostA(), hostB()
	local.Trust, small.Trust = []string{"bindings"}, []string{"bindings"}
	local.BytesPerSecond, small.BytesPerSecond = 50<<20, 50<<20
	w := world{joins: 40 * time.Minute, dies: 75 * time.Minute}
	w.hosts = []fleet.Host{local, small, {
		ID: "elastic", Platform: "linux/amd64", Capacity: size(8, 16, 0), Projects: []string{"orrery"},
		BytesPerSecond: 50 << 20, MicrosPerHour: 340_000, BudgetMicros: 600_000, Transient: true,
		ExpiresAt: epoch().Add(160 * time.Minute), InterruptPPM: 50_000,
	}}
	kinds := []struct {
		name     string
		weight   int
		need     fleet.Resources
		expected time.Duration
		change   func(*fleet.Request)
	}{
		{"lint", 25, size(2, 4, 0), 2 * time.Minute, nil},
		{"test", 35, size(4, 8, 0), 6 * time.Minute, nil},
		{"gpu", 12, size(6, 12, 1), 12 * time.Minute, nil},
		{"build", 12, size(8, 12, 0), 10 * time.Minute, nil},
		{"private", 8, size(2, 6, 0), 5 * time.Minute, func(r *fleet.Request) { r.Trust = []string{"bindings"} }},
		{"bench", 5, size(2, 4, 0), 8 * time.Minute, quiet},
		{"effect", 3, size(1, 2, 0), 3 * time.Minute, func(r *fleet.Request) { r.NonRepeatable = true }},
	}
	at := time.Duration(0)
	for i := range replayJobs {
		pick, k := rng.IntN(100), 0
		for pick >= kinds[k].weight {
			pick -= kinds[k].weight
			k++
		}
		kind := kinds[k]
		if i >= replayJobs/4 { // a quarter of the backlog is already waiting when capacity opens
			at += time.Duration(rng.ExpFloat64() * float64(100*time.Second)).Truncate(time.Second)
		}
		r := job(fmt.Sprintf("%s-%02d", kind.name, i), kind.need, lasting(kind.expected, 2*kind.expected))
		r.Workload, r.Budget, r.Cleanup = kind.name, "design", replayCleanup
		r.Design = fmt.Sprintf("design-%d", rng.IntN(3))
		r.Submitted = epoch().Add(at)
		closure := rng.IntN(4)
		r.Inputs = []fleet.Input{{Digest: fmt.Sprintf("closure-%d", closure), Bytes: int64(1+closure%3) * gib}}
		if kind.change != nil {
			kind.change(&r)
		}
		if rng.IntN(4) == 0 {
			r.Deadline = r.Submitted.Add(4 * kind.expected)
		}
		tk := task{request: r, arrives: at}
		tk.truth = time.Duration((0.6 + rng.Float64()) * float64(kind.expected)).Truncate(time.Second)
		if kind.name == "lint" || kind.name == "test" {
			if rng.IntN(2) == 0 {
				tk.share = fmt.Sprintf("%s-%d", kind.name, rng.IntN(5))
			}
		}
		w.tasks = append(w.tasks, tk)
	}
	return w
}

// run is one physical execution in progress.
type run struct {
	task   *task
	id     string
	host   int
	ends   time.Time
	setup  time.Duration
	began  time.Time
	ticket fleet.Reservation
}

type waitingTask struct {
	task *task
	id   string
}

// results are measured from the simulation.
type results struct {
	makespan           time.Duration
	waits              []time.Duration
	late, starved      int
	idle               float64 // CPU-hours free on a host that could have run waiting work
	peakCPU, peakGiB   int64
	transferGiB        int64
	hits, joined       int
	launches, lost     int
	micros             float64
	avoided            time.Duration // estimate: expected runtime of executions that sharing made unnecessary
	violations         []string
	unfinishedRequests int
}

// site is the simulated fleet. Its own bookkeeping, not the ledger's, decides whether a start broke a constraint.
type site struct {
	w         world
	now       time.Time
	up        []bool
	cached    []map[string]bool
	active    []run
	waiting   []waitingTask
	consumers map[string][]*task
	first     map[*task]time.Time
	done      map[string]bool // finished share keys
	res       results
}

// policy places waiting work and is told what becomes of it.
type policy interface {
	arrive(id string, r fleet.Request)
	place(s *site)
	finished(r run)
	lost(host int)
}

func (s *site) used(host int) (total fleet.Resources, count int, quiet bool) {
	total = size(0, 0, 0)
	gpus := int64(0)
	for _, r := range s.active {
		if r.host == host {
			total.MilliCPU += r.task.request.Need.MilliCPU
			total.Memory += r.task.request.Need.Memory
			gpus += r.task.request.Need.Devices["gpu"]
			count++
			quiet = quiet || r.task.request.Quiet
		}
	}
	total.Devices = map[string]int64{"gpu": gpus}
	return total, count, quiet
}

// attributed is the part of the host's price one request carries.
func attributed(h fleet.Host, r fleet.Request) float64 {
	share := max(
		float64(r.Need.MilliCPU)/float64(h.Capacity.MilliCPU),
		float64(r.Need.Memory)/float64(h.Capacity.Memory),
	)
	if r.Quiet {
		share = 1
	}
	return share * float64(h.MicrosPerHour)
}

// refuses returns the hard constraint that a start now would break, or "".
func (s *site) refuses(r fleet.Request, host int) string {
	h := s.w.hosts[host]
	used, count, quietHeld := s.used(host)
	limit := r.Limit + r.Cleanup
	committed := attributed(h, r) * limit.Hours()
	for _, a := range s.active {
		if a.host == host {
			committed += attributed(h, a.task.request) * (a.task.request.Limit + a.task.request.Cleanup).Hours()
		}
	}
	switch {
	case !s.up[host]:
		return "host is not a member"
	case !slices.Contains(h.Projects, r.Project), r.Platform != h.Platform:
		return "not granted"
	case len(r.Trust) > 0 && !slices.Contains(h.Trust, r.Trust[0]):
		return "not trusted"
	case used.MilliCPU+r.Need.MilliCPU > h.Capacity.MilliCPU, used.Memory+r.Need.Memory > h.Capacity.Memory,
		used.Devices["gpu"]+r.Need.Devices["gpu"] > h.Capacity.Devices["gpu"]:
		return "overbooked"
	case quietHeld, r.Quiet && count > 0:
		return "shares a quiet host"
	case r.NonRepeatable && h.InterruptPPM > 0:
		return "work that cannot repeat on an interruptible host"
	case !h.ExpiresAt.IsZero() && s.now.Add(limit).After(h.ExpiresAt):
		return "outlives the membership"
	case h.BudgetMicros > 0 && s.res.micros+committed > float64(h.BudgetMicros)+1:
		return "over budget"
	}
	return ""
}

func (s *site) start(w waitingTask, host int, held fleet.Reservation) {
	r := w.task.request
	if why := s.refuses(r, host); why != "" {
		s.res.violations = append(s.res.violations, fmt.Sprintf("%s on %s: %s", w.id, s.w.hosts[host].ID, why))
	}
	in := r.Inputs[0]
	setup := time.Duration(0)
	if !s.cached[host][in.Digest] {
		setup = time.Duration(in.Bytes/s.w.hosts[host].BytesPerSecond) * time.Second
		s.res.transferGiB += in.Bytes / gib
		s.cached[host][in.Digest] = true
	}
	s.active = append(s.active, run{task: w.task, id: w.id, host: host, began: s.now, setup: setup, ticket: held,
		ends: s.now.Add(min(setup+w.task.truth, r.Limit) + replayCleanup)})
	s.waiting = slices.DeleteFunc(s.waiting, func(x waitingTask) bool { return x.id == w.id })
	s.res.launches++
	if _, ok := s.first[w.task]; !ok {
		s.first[w.task] = s.now
	}
	var cpu, memory int64
	for h := range s.w.hosts {
		used, _, _ := s.used(h)
		cpu, memory = cpu+used.MilliCPU/1000, memory+used.Memory/gib
	}
	s.res.peakCPU, s.res.peakGiB = max(s.res.peakCPU, cpu), max(s.res.peakGiB, memory)
}

// elapse integrates idle capacity up to a time.
func (s *site) elapse(to time.Time, p policy) {
	for h, host := range s.w.hosts {
		if f, ok := p.(firstFit); ok && h >= f.hosts {
			continue
		}
		if slices.ContainsFunc(s.waiting, func(w waitingTask) bool { return s.refuses(w.task.request, h) == "" }) {
			used, _, _ := s.used(h)
			s.res.idle += float64(host.Capacity.MilliCPU-used.MilliCPU) / 1000 * to.Sub(s.now).Hours()
		}
	}
	s.now = to
}

// arrive applies the same sharing rule under every policy: use a finished result, join active work, or launch.
func (s *site) arrive(p policy, tk *task) {
	if tk.share != "" {
		// The workload and source variant fix the command, output contract and limits.
		tk.share = fmt.Sprintf(
			"%s/%s/%s/%v/%v/%v",
			tk.request.Project,
			tk.share,
			tk.request.Platform,
			tk.request.Inputs,
			tk.request.Need,
			tk.request.Limit,
		)
		same := func(o *task) bool { return o.share == tk.share }
		switch {
		case s.done[tk.share]:
			s.res.hits++
			s.outcome(tk, s.now)
		case slices.ContainsFunc(s.active, func(r run) bool { return same(r.task) }),
			slices.ContainsFunc(s.waiting, func(w waitingTask) bool { return same(w.task) }):
			s.res.joined++
			s.consumers[tk.share] = append(s.consumers[tk.share], tk)
		default:
			s.queue(p, tk, tk.request.ID)
			return
		}
		s.res.avoided += tk.request.Expected
		return
	}
	s.queue(p, tk, tk.request.ID)
}

func (s *site) queue(p policy, tk *task, id string) {
	s.waiting = append(s.waiting, waitingTask{task: tk, id: id})
	p.arrive(id, tk.request)
}

func (s *site) finish(p policy, r run) {
	s.res.micros += attributed(s.w.hosts[r.host], r.task.request) * s.now.Sub(r.began).Hours()
	p.finished(r)
	s.res.makespan = s.now.Sub(epoch())
	s.outcome(r.task, s.first[r.task])
	if key := r.task.share; key != "" {
		for _, tk := range s.consumers[key] {
			s.outcome(tk, s.first[r.task])
		}
		delete(s.consumers, key)
		s.done[key] = r.setup+r.task.truth <= r.task.request.Limit
	}
}

// Wait ends at the first physical start or immediately on a hit or an already running join.
func (s *site) outcome(tk *task, start time.Time) {
	waited := max(0, start.Sub(tk.request.Submitted))
	s.res.waits = append(s.res.waits, waited)
	if waited > starvedAfter {
		s.res.starved++
	}
	if by := tk.request.Deadline; !by.IsZero() && s.now.After(by) {
		s.res.late++
	}
	s.res.makespan = s.now.Sub(epoch())
}

// interrupt loses the transient host. Its work is repeated under a new ID.
func (s *site) interrupt(p policy) {
	host := len(s.w.hosts) - 1
	s.up[host] = false
	p.lost(host)
	var lost []run
	s.active = slices.DeleteFunc(s.active, func(r run) bool {
		if r.host == host {
			lost = append(lost, r)
		}
		return r.host == host
	})
	for _, r := range lost {
		s.res.lost++
		s.res.micros += attributed(s.w.hosts[host], r.task.request) * s.now.Sub(r.began).Hours()
		s.queue(p, r.task, r.id+"/retry")
	}
}

func replay(w world, build func(*site) policy) results {
	s := &site{
		w:         w,
		now:       epoch(),
		up:        []bool{true, true, false},
		consumers: map[string][]*task{},
		first:     map[*task]time.Time{},
		done:      map[string]bool{},
	}
	for range w.hosts {
		s.cached = append(s.cached, map[string]bool{})
	}
	p := build(s)
	next, joined, died := 0, false, false
	const horizon = 2000
	for range horizon {
		for next < len(w.tasks) && !epoch().Add(w.tasks[next].arrives).After(s.now) {
			s.arrive(p, &w.tasks[next])
			next++
		}
		s.active = slices.DeleteFunc(s.active, func(r run) bool {
			if r.ends.After(s.now) {
				return false
			}
			s.finish(p, r)
			return true
		})
		if at := epoch().Add(w.joins); !joined && !at.After(s.now) {
			joined, s.up[len(w.hosts)-1] = true, true
		}
		if at := epoch().Add(w.dies); !died && !at.After(s.now) {
			died = true
			s.interrupt(p)
		}
		p.place(s)
		if next == len(w.tasks) && len(s.active) == 0 && len(s.waiting) == 0 {
			break
		}
		soonest := s.now.Add(replayReport)
		if next < len(w.tasks) {
			soonest = earlier(soonest, epoch().Add(w.tasks[next].arrives))
		}
		for _, r := range s.active {
			soonest = earlier(soonest, r.ends)
		}
		s.elapse(soonest, p)
	}
	s.res.unfinishedRequests = len(w.tasks) - next + len(s.active) + len(s.waiting)
	return s.res
}

func earlier(a, b time.Time) time.Time {
	if b.Before(a) {
		return b
	}
	return a
}

// firstFit takes waiting work in arrival order and the first host with room. With one host it is the local-only policy.
type firstFit struct{ hosts int }

func (firstFit) arrive(string, fleet.Request) {}
func (firstFit) finished(run)                 {}
func (firstFit) lost(int)                     {}

func (f firstFit) place(s *site) {
	for _, w := range slices.Clone(s.waiting) {
		for h := range f.hosts {
			if s.refuses(w.task.request, h) == "" {
				s.start(w, h, fleet.Reservation{})
				break
			}
		}
	}
}

// scheduler drives the production ledger as a controller would, without inference.
type scheduler struct {
	*yard
	s    *site
	boot []string
	due  bool // something happened since the last round
	wake time.Time
}

func newScheduler(t *testing.T) func(*site) policy {
	t.Helper()
	return func(s *site) policy {
		y := newYard(t, func(p *fleet.Policy) { p.FreshFor = 2 * replayReport })
		y.must(y.SetBudget(t.Context(), "design", 600_000))
		for _, h := range s.w.hosts {
			y.must(y.SetHost(t.Context(), h))
		}
		return &scheduler{yard: y, s: s, boot: []string{"a-1", "b-1", "elastic-1"}}
	}
}

func (c *scheduler) sync() { c.clock.advance(c.s.now.Sub(c.clock.now())) }

func (c *scheduler) arrive(id string, r fleet.Request) {
	c.sync()
	r.ID = id
	c.enqueue(r)
	c.due = true
}

func (c *scheduler) place(s *site) {
	c.sync()
	for h, host := range s.w.hosts {
		if !s.up[h] {
			continue
		}
		o := fleet.Observation{Host: host.ID, Boot: c.boot[h]}
		for digest := range s.cached[h] {
			o.Cached = append(o.Cached, digest)
		}
		o.At = s.now
		if last := c.seen[host.ID]; len(last.Cached) == len(o.Cached) && s.now.Sub(last.At) < replayReport {
			continue // nothing new to report yet
		}
		c.seen[host.ID] = o
		changed, err := c.Observe(c.t.Context(), o)
		c.must(err)
		c.due = c.due || changed
	}
	if !c.due && (c.wake.IsZero() || s.now.Before(c.wake)) {
		return
	}
	r := c.round()
	c.due, c.wake = false, r.NextWake
	for _, a := range r.Admitted {
		c.launch(a)
		h := slices.IndexFunc(s.w.hosts, func(x fleet.Host) bool { return x.ID == a.Host })
		w := s.waiting[slices.IndexFunc(s.waiting, func(x waitingTask) bool { return x.id == a.Request.ID })]
		s.start(w, h, a)
	}
}

func (c *scheduler) finished(r run) {
	c.sync()
	receipt := c.receipt(r.ticket, min(r.task.truth, r.task.request.Limit-r.setup))
	receipt.Setup, receipt.At = r.setup, c.s.now.Add(-replayCleanup)
	_, err := c.Finish(c.t.Context(), receipt)
	c.must(err)
	_, err = c.Release(c.t.Context(), r.ticket.Ticket)
	c.must(err)
	_, err = c.Prune(c.t.Context(), c.s.now.Add(-replayReport))
	c.must(err)
	c.due = true
}

func (c *scheduler) lost(host int) {
	c.sync()
	_, err := c.Interrupt(c.t.Context(), c.s.w.hosts[host].ID, c.boot[host])
	c.must(err)
	c.due = true
}

func percentile(waits []time.Duration, p int) time.Duration {
	sorted := slices.Sorted(slices.Values(waits))
	return sorted[min(len(sorted)-1, len(sorted)*p/100)]
}

type contest struct{ local, first, planned results }

func compete(t *testing.T, seed uint64) contest {
	t.Helper()
	c := contest{
		local:   replay(backlog(seed), func(*site) policy { return firstFit{hosts: 1} }),
		first:   replay(backlog(seed), func(*site) policy { return firstFit{hosts: 3} }),
		planned: replay(backlog(seed), newScheduler(t)),
	}
	for name, r := range map[string]results{"local-only": c.local, "first-fit": c.first, "scheduler": c.planned} {
		if len(r.waits) != replayJobs || r.launches-r.lost+r.hits+r.joined != replayJobs {
			t.Errorf(
				"seed %d %s: %d waits, %d starts, %d losses, %d hits, %d joins",
				seed,
				name,
				len(r.waits),
				r.launches,
				r.lost,
				r.hits,
				r.joined,
			)
		}
		if len(r.violations) > 0 || r.unfinishedRequests > 0 {
			t.Errorf(
				"seed %d, %s: %d unfinished, broken constraints %v",
				seed,
				name,
				r.unfinishedRequests,
				r.violations,
			)
		}
	}
	return c
}

type metric struct {
	name string
	show func(results) string
	rank func(results) float64 // lower is better, nil when neither direction is
}

func metrics() []metric {
	minutes := func(d time.Duration) string { return fmt.Sprintf("%.1f min", d.Minutes()) }
	count := func(n func(results) int) func(results) string {
		return func(r results) string { return fmt.Sprint(n(r)) }
	}
	return []metric{
		{"Makespan", func(r results) string { return minutes(r.makespan) },
			func(r results) float64 { return r.makespan.Minutes() }},
		{"Median wait", func(r results) string { return minutes(percentile(r.waits, 50)) },
			func(r results) float64 { return percentile(r.waits, 50).Minutes() }},
		{"p95 wait", func(r results) string { return minutes(percentile(r.waits, 95)) },
			func(r results) float64 { return percentile(r.waits, 95).Minutes() }},
		{"Longest wait", func(r results) string { return minutes(slices.Max(r.waits)) },
			func(r results) float64 { return slices.Max(r.waits).Minutes() }},
		{"Deadline misses", count(func(r results) int { return r.late }),
			func(r results) float64 { return float64(r.late) }},
		{"Waited over an hour", count(func(r results) int { return r.starved }),
			func(r results) float64 { return float64(r.starved) }},
		{"Idle CPU-hours with eligible work", func(r results) string { return fmt.Sprintf("%.2f", r.idle) },
			func(r results) float64 { return r.idle }},
		{"Peak CPU / memory", func(r results) string { return fmt.Sprintf("%d / %d GiB", r.peakCPU, r.peakGiB) }, nil},
		{"Transfers", func(r results) string { return fmt.Sprintf("%d GiB", r.transferGiB) },
			func(r results) float64 { return float64(r.transferGiB) }},
		{"Reuse hits / joins", func(r results) string { return fmt.Sprintf("%d / %d", r.hits, r.joined) }, nil},
		{"Launches (interrupted)", func(r results) string { return fmt.Sprintf("%d (%d)", r.launches, r.lost) },
			func(r results) float64 { return float64(r.launches) }},
		{"Spend", func(r results) string { return fmt.Sprintf("$%.3f", r.micros/1e6) },
			func(r results) float64 { return r.micros }},
	}
}

// versus counts the seeds in which the Scheduler did better, the same and worse than a baseline.
func versus(all []contest, baseline func(contest) results, rank func(results) float64) string {
	var better, equal, worse int
	for _, c := range all {
		switch cmp.Compare(rank(c.planned), rank(baseline(c))) {
		case -1:
			better++
		case 0:
			equal++
		default:
			worse++
		}
	}
	return fmt.Sprintf("%d / %d / %d", better, equal, worse)
}

func median(all []contest, of func(contest) results, rank func(results) float64) float64 {
	values := make([]float64, 0, len(all))
	for _, c := range all {
		values = append(values, rank(of(c)))
	}
	slices.Sort(values)
	return values[len(values)/2]
}

func report(all []contest) string {
	local := func(c contest) results { return c.local }
	first := func(c contest) results { return c.first }
	planned := func(c contest) results { return c.planned }
	var b strings.Builder
	fmt.Fprintf(&b, "Seed %d, %d requests:\n\n", firstSeed, replayJobs)
	b.WriteString("| Measured in simulation | Local only | First fit | Scheduler |\n|---|---|---|---|\n")
	for _, m := range metrics() {
		fmt.Fprintf(&b, "| %s | %s | %s | %s |\n",
			m.name, m.show(all[0].local), m.show(all[0].first), m.show(all[0].planned))
	}
	fmt.Fprintf(&b, "\nSeeds %d to %d, medians, and in how many the Scheduler was better / equal / worse:\n\n",
		firstSeed, firstSeed+len(all)-1)
	b.WriteString(
		"| Measured in simulation | Local only | First fit | Scheduler | Against local only | Against first fit |\n" +
			"|---|---|---|---|---|---|\n",
	)
	for _, m := range metrics() {
		if m.rank == nil {
			continue
		}
		scale, unit := 1.0, ""
		if m.name == "Spend" {
			scale, unit = 1e6, " USD"
		}
		fmt.Fprintf(&b, "| %s%s | %.2f | %.2f | %.2f | %s | %s |\n", m.name, unit, median(all, local, m.rank)/scale,
			median(all, first, m.rank)/scale, median(all, planned, m.rank)/scale,
			versus(all, local, m.rank), versus(all, first, m.rank))
	}
	fmt.Fprintf(
		&b,
		"\n| Estimate, not measured (seed %d) | Local only | First fit | Scheduler |\n|---|---|---|---|\n",
		firstSeed,
	)
	hours := func(r results) string { return fmt.Sprintf("%.1f h", r.avoided.Hours()) }
	fmt.Fprintf(&b, "| Runtime avoided by reuse, from declared estimates | %s | %s | %s |\n",
		hours(all[0].local), hours(all[0].first), hours(all[0].planned))
	return b.String()
}

// wantClaims checks what the report says about the tables in words, so rewriting the tables cannot hide a planner that
// became worse than a baseline.
func TestReplayConstraints(t *testing.T) {
	t.Parallel()
	all := make([]contest, replaySeeds)
	var wg sync.WaitGroup
	for i := range all {
		wg.Go(func() { all[i] = compete(t, uint64(firstSeed+i)) })
	}
	wg.Wait()
	t.Log("\n" + report(all))
}

func TestReplayConsumers(t *testing.T) {
	t.Parallel()
	w := backlog(firstSeed)
	w.tasks = nil
	for i, closure := range []string{"one", "two", "one", "one"} {
		r := job(fmt.Sprint(i), size(2, 2, 0))
		r.Submitted = epoch()
		r.Inputs = []fleet.Input{{Digest: closure, Bytes: gib}}
		if i == 2 {
			r.Deadline = epoch().Add(time.Second)
		}
		if i == 3 {
			r.Submitted = epoch().Add(10 * time.Minute)
		}
		w.tasks = append(
			w.tasks,
			task{request: r, truth: time.Minute, share: "lint", arrives: r.Submitted.Sub(epoch())},
		)
	}
	got := replay(w, func(*site) policy { return firstFit{hosts: 1} })
	if got.launches != 2 || got.joined != 1 || got.hits != 1 || len(got.waits) != 4 || got.late != 1 {
		t.Fatalf("%+v", got)
	}
}
