package fleet_test

import (
	"cmp"
	"encoding/json"
	"fmt"
	"math"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/delivery/scheduling/fleet"
)

// The replay runs one synthetic backlog under three placement policies on the same simulated hosts. The Scheduler run
// drives the production Ledger. Durations are simulated, so the results compare policies and say nothing about real
// machines.

const (
	replayBudget = 600_000
	replaySeeds  = 20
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
	freshFor    time.Duration
	joins, dies time.Duration // of the transient host
}

func backlog(seed uint64) world {
	rng := rand.New(rand.NewPCG(seed, 8))
	local, small := hostA(), hostB()
	local.Trust, small.Trust = []string{"bindings"}, []string{"bindings"}
	local.BytesPerSecond, small.BytesPerSecond = 50<<20, 50<<20
	w := world{freshFor: 10 * time.Minute, joins: 40 * time.Minute, dies: 75 * time.Minute}
	w.hosts = []fleet.Host{local, small, {
		ID: "elastic", Platform: "linux/amd64", Capacity: size(8, 16, 0), Projects: []string{"orrery"},
		BytesPerSecond: 50 << 20, MicrosPerHour: 340_000, BudgetMicros: replayBudget, Transient: true,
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
	task          *task
	id            string
	host          int
	ends, release time.Time
	transferred   int64
	cleaning      bool
	setup         time.Duration
	began         time.Time
	ticket        fleet.Reservation
}

type waitingTask struct {
	task *task
	id   string
}

// results are measured from the simulation.
type results struct {
	makespan                  time.Duration
	waits                     []time.Duration
	late, starved             int
	idle                      float64 // CPU-hours free on a host that could have run waiting work
	peakCPU, peakGiB          int64
	transferBytes             int64
	timeouts, failedConsumers int
	hits, joined              int
	launches, lost            int
	micros                    int64
	avoided                   time.Duration // estimate: expected runtime of executions that sharing made unnecessary
	violations                []string
	unfinishedRequests        int
}

// site is the simulated fleet. Its own bookkeeping, not the ledger's, decides whether a start broke a constraint.
type site struct {
	w              world
	now            time.Time
	up             []bool
	cached         []map[string]bool
	active         []run
	waiting        []waitingTask
	consumers      map[string][]*task
	first          map[*task]time.Time
	reported       []time.Time
	reportedInputs []int
	spent          []int64
	done           map[string]time.Time // finished share keys
	res            results
}

// policy places waiting work and is told what becomes of it.
type policy interface {
	arrive(id string, r fleet.Request)
	place(s *site)
	finished(r run)
	released(r run)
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

// replayPrice independently rounds the dominant resource rate, billed seconds and micros.
// The synthetic hosts have CPU, memory and at most one GPU.
func replayPrice(h fleet.Host, r fleet.Request, d time.Duration) int64 {
	share := max(float64(r.Need.MilliCPU)/float64(h.Capacity.MilliCPU),
		float64(r.Need.Memory)/float64(h.Capacity.Memory))
	if r.Quiet || r.Need.Devices["gpu"] > 0 {
		share = 1
	}
	rate := int64(math.Ceil(share * float64(h.MicrosPerHour)))
	seconds := int64(math.Ceil(d.Seconds()))
	return (rate*seconds + 3599) / 3600
}

func (s *site) overBudget(r fleet.Request, host int) bool {
	h := s.w.hosts[host]
	if h.MicrosPerHour == 0 {
		return false
	}
	cost := replayPrice(h, r, r.Limit+r.Cleanup)
	if r.Budget != "design" || r.MaxMicros > 0 && cost > r.MaxMicros {
		return true
	}
	total, local := s.res.micros+cost, s.spent[host]+cost
	for _, a := range s.active {
		q := a.task.request
		held := replayPrice(s.w.hosts[a.host], q, q.Limit+q.Cleanup)
		total += held
		if a.host == host {
			local += held
		}
	}
	return total > replayBudget || h.BudgetMicros > 0 && local > h.BudgetMicros
}

// refuses returns the hard constraint that a start now would break, or "".
func (s *site) refuses(r fleet.Request, host int) string {
	h := s.w.hosts[host]
	used, count, quietHeld := s.used(host)
	limit := r.Limit + r.Cleanup
	switch {
	case !s.up[host]:
		return "host is not a member"
	case len(r.Hosts) > 0 && !slices.Contains(r.Hosts, h.ID), r.Platform != h.Platform:
		return "not granted"
	case slices.ContainsFunc(r.Trust, func(binding string) bool { return !slices.Contains(h.Trust, binding) }):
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
	case s.overBudget(r, host):
		return "over budget"
	}
	return ""
}

func (s *site) start(w waitingTask, host int, held fleet.Reservation) {
	r := w.task.request
	if why := s.refuses(r, host); why != "" {
		s.res.violations = append(s.res.violations, fmt.Sprintf("%s on %s: %s", w.id, s.w.hosts[host].ID, why))
	}
	// Concurrent cold starts each transfer their own copy at the synthetic per-job rate.
	var missing int64
	for _, in := range r.Inputs {
		if !s.cached[host][in.Digest] {
			missing += in.Bytes
		}
	}
	rate := s.w.hosts[host].BytesPerSecond
	setup := time.Duration(float64(missing) / float64(rate) * float64(time.Second))
	end := s.now.Add(min(setup+w.task.truth, r.Limit))
	s.active = append(s.active, run{task: w.task, id: w.id, host: host, began: s.now, setup: setup, ticket: held,
		transferred: missing, ends: end, release: end.Add(r.Cleanup)})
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

// The synthetic variant fixes source, command and outputs. Exclude only consumer metadata
// from the execution contract. Private effects and quiet samples never share.
func (tk task) key() string {
	r := tk.request
	if tk.share == "" || r.NonRepeatable || r.Quiet {
		return ""
	}
	r.ID, r.Design, r.Title = "", "", ""
	r.Submitted, r.Deadline = time.Time{}, time.Time{}
	r.Priority = 0
	key, err := json.Marshal([]any{tk.share, r})
	if err != nil {
		panic(err)
	}
	return string(key)
}

func (s *site) arrive(p policy, tk *task) {
	if tk.share != "" {
		finished, ok := s.done[tk.share]
		same := func(o *task) bool { return o.share == tk.share }
		switch {
		case ok && s.w.freshFor > 0 && s.now.Sub(finished) <= s.w.freshFor:
			s.res.hits++
			s.outcome(tk, s.now)
		case slices.ContainsFunc(s.active, func(r run) bool { return !r.cleaning && same(r.task) }),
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

func (r run) bytesAt(h fleet.Host, at time.Time) int64 {
	elapsed := earlier(at, r.ends).Sub(r.began)
	if elapsed >= r.setup {
		return r.transferred
	}
	return int64(elapsed) * h.BytesPerSecond / int64(time.Second)
}

func (r run) timedOut() bool { return r.setup+r.task.truth > r.task.request.Limit }

func (s *site) finish(p policy, r run) {
	p.finished(r)
	key := r.task.share
	if r.timedOut() {
		s.res.timeouts++
		s.res.failedConsumers += 1 + len(s.consumers[key])
	} else if key != "" {
		s.done[key] = s.now
	}
	s.outcome(r.task, s.first[r.task])
	for _, tk := range s.consumers[key] {
		s.outcome(tk, s.first[r.task])
	}
	delete(s.consumers, key)
}

func (s *site) settle(r run, until time.Time) {
	s.res.transferBytes += r.bytesAt(s.w.hosts[r.host], s.now)
	cost := replayPrice(s.w.hosts[r.host], r.task.request, max(0, until.Sub(r.began)))
	s.spent[r.host] += cost
	s.res.micros += cost
	s.res.makespan = s.now.Sub(epoch())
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
		if r.cleaning {
			s.settle(r, r.ends)
			continue
		}
		s.res.lost++
		s.settle(r, s.reported[host])
		s.queue(p, r.task, r.id+"/retry")
	}
}

func replay(w world, build func(*site) policy) results {
	w.tasks = slices.Clone(w.tasks)
	for i, tk := range w.tasks {
		w.tasks[i].share = tk.key()
	}
	s := &site{
		w:              w,
		now:            epoch(),
		up:             []bool{true, true, false},
		consumers:      map[string][]*task{},
		first:          map[*task]time.Time{},
		done:           map[string]time.Time{},
		reported:       make([]time.Time, len(w.hosts)),
		reportedInputs: make([]int, len(w.hosts)),
		spent:          make([]int64, len(w.hosts)),
	}
	for range w.hosts {
		s.cached = append(s.cached, map[string]bool{})
	}
	p := build(s)
	next, joined, died := 0, false, false
	const horizon = 2000
	for range horizon {
		s.progress(p)
		if at := epoch().Add(w.joins); !joined && !at.After(s.now) {
			joined, s.up[len(w.hosts)-1] = true, true
		}
		if at := epoch().Add(w.dies); !died && !at.After(s.now) {
			died = true
			s.interrupt(p)
		}
		for next < len(w.tasks) && !epoch().Add(w.tasks[next].arrives).After(s.now) {
			s.arrive(p, &w.tasks[next])
			next++
		}
		s.report(p)
		p.place(s)
		if next == len(w.tasks) && len(s.active) == 0 && len(s.waiting) == 0 {
			break
		}
		soonest := s.now.Add(replayReport)
		if !joined {
			soonest = earlier(soonest, epoch().Add(w.joins))
		}
		if !died {
			soonest = earlier(soonest, epoch().Add(w.dies))
		}
		if c, ok := p.(*scheduler); ok && c.wake.After(s.now) {
			soonest = earlier(soonest, c.wake)
		}
		for h, at := range s.reported {
			if s.up[h] {
				soonest = earlier(soonest, at.Add(replayReport))
			}
		}
		if next < len(w.tasks) {
			soonest = earlier(soonest, epoch().Add(w.tasks[next].arrives))
		}
		for _, r := range s.active {
			soonest = earlier(soonest, r.release)
			if !r.cleaning {
				soonest = earlier(soonest, r.ends)
			}
			if ready := r.began.Add(r.setup); ready.After(s.now) && ready.Before(r.ends) {
				soonest = earlier(soonest, ready)
			}
		}
		s.elapse(soonest, p)
	}
	s.res.unfinishedRequests = len(w.tasks) - next + len(s.active) + len(s.waiting)
	for _, joinedTasks := range s.consumers {
		s.res.unfinishedRequests += len(joinedTasks)
	}
	if c, ok := p.(*scheduler); ok {
		totals := c.snapshot().Totals
		if totals.Launches != s.res.launches || totals.CostMicros != s.res.micros || totals.Failed != s.res.timeouts ||
			totals.Interrupted != s.res.lost ||
			totals.Succeeded != s.res.launches-s.res.timeouts-s.res.lost {
			c.t.Errorf("ledger %+v disagrees with replay %+v", totals, s.res)
		}
	}
	return s.res
}

// Advance setup, execution and cleanup separately. A terminal receipt survives host loss.
func (s *site) progress(p policy) {
	for i := range s.active {
		r := &s.active[i]
		if r.cleaning {
			continue
		}
		if s.now.Equal(r.began.Add(r.setup)) {
			for _, in := range r.task.request.Inputs {
				s.cached[r.host][in.Digest] = true
			}
		}
		if !r.ends.After(s.now) {
			r.cleaning = true
			s.finish(p, *r)
		}
	}
	s.active = slices.DeleteFunc(s.active, func(r run) bool {
		if r.release.After(s.now) {
			return false
		}
		p.released(r)
		s.settle(r, r.ends)
		return true
	})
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
func (firstFit) released(run)                 {}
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
		y.must(y.SetBudget(t.Context(), "design", replayBudget))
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

func (s *site) report(p policy) {
	for h, host := range s.w.hosts {
		if !s.up[h] {
			continue
		}
		// Cache contents only grow during a boot.
		if s.now.Sub(s.reported[h]) < replayReport && s.reportedInputs[h] == len(s.cached[h]) {
			continue
		}
		s.reported[h], s.reportedInputs[h] = s.now, len(s.cached[h])
		if c, ok := p.(*scheduler); ok {
			c.sync()
			o := fleet.Observation{Host: host.ID, Boot: c.boot[h], At: s.now}
			for digest := range s.cached[h] {
				o.Cached = append(o.Cached, digest)
			}
			c.seen[host.ID] = o
			changed, err := c.Observe(c.t.Context(), o)
			c.must(err)
			c.due = c.due || changed
		}
	}
}

func (c *scheduler) place(s *site) {
	c.sync()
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
	setup := min(r.setup, r.task.request.Limit)
	receipt := c.receipt(r.ticket, r.ends.Sub(r.began)-setup)
	receipt.Setup, receipt.TransferBytes = setup, r.bytesAt(c.s.w.hosts[r.host], r.ends)
	if r.timedOut() {
		receipt.Outcome = fleet.OutcomeFailed
	}
	_, err := c.Finish(c.t.Context(), receipt)
	c.must(err)
	c.due = true
}

func (c *scheduler) released(r run) {
	c.sync()
	_, err := c.Release(c.t.Context(), r.ticket.Ticket)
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
	w := backlog(seed)
	c := contest{
		local:   replay(w, func(*site) policy { return firstFit{hosts: 1} }),
		first:   replay(w, func(*site) policy { return firstFit{hosts: 3} }),
		planned: replay(w, newScheduler(t)),
	}
	for name, r := range map[string]results{"local-only": c.local, "first-fit": c.first, "scheduler": c.planned} {
		if len(r.waits) != replayJobs || r.launches-r.lost+r.hits+r.joined != replayJobs ||
			len(r.violations) > 0 || r.unfinishedRequests != 0 {
			t.Errorf("seed %d %s: %d waits, %d starts, %d losses, %d hits, %d joins, %d unfinished, violations %v",
				seed, name, len(r.waits), r.launches, r.lost, r.hits, r.joined, r.unfinishedRequests, r.violations)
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
		{
			"Timed out launches",
			count(func(r results) int { return r.timeouts }),
			func(r results) float64 { return float64(r.timeouts) },
		},
		{
			"Failed consumers",
			count(func(r results) int { return r.failedConsumers }),
			func(r results) float64 { return float64(r.failedConsumers) },
		},
		{"Deadline misses", count(func(r results) int { return r.late }),
			func(r results) float64 { return float64(r.late) }},
		{"Waited over an hour", count(func(r results) int { return r.starved }),
			func(r results) float64 { return float64(r.starved) }},
		{"Idle CPU-hours with eligible work", func(r results) string { return fmt.Sprintf("%.2f", r.idle) },
			func(r results) float64 { return r.idle }},
		{"Peak CPU / memory", func(r results) string { return fmt.Sprintf("%d / %d GiB", r.peakCPU, r.peakGiB) }, nil},
		{"Transfers", func(r results) string { return fmt.Sprintf("%.2f GiB", float64(r.transferBytes)/float64(gib)) },
			func(r results) float64 { return float64(r.transferBytes) / float64(gib) }},
		{"Reuse hits / joins", func(r results) string { return fmt.Sprintf("%d / %d", r.hits, r.joined) }, nil},
		{"Launches (interrupted)", func(r results) string { return fmt.Sprintf("%d (%d)", r.launches, r.lost) },
			func(r results) float64 { return float64(r.launches) }},
		{"Spend", func(r results) string { return fmt.Sprintf("$%.3f", float64(r.micros)/1e6) },
			func(r results) float64 { return float64(r.micros) }},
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

// The report describes the outcomes. Only safety and consumer accounting are invariants.
func TestReplayConstraints(t *testing.T) {
	t.Parallel()
	all := make([]contest, replaySeeds)
	for i := range all {
		seed := uint64(firstSeed + i)
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			all[i] = compete(t, seed)
		})
	}
	t.Cleanup(func() {
		// A failing seed or a -run filter may leave the comparison incomplete.
		if !t.Failed() && !slices.ContainsFunc(all, func(c contest) bool { return len(c.planned.waits) == 0 }) {
			t.Log("\n" + report(all))
		}
	})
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
