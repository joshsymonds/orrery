package fleet

import (
	"cmp"
	"iter"
	"maps"
	"math"
	"slices"
	"strings"
	"time"
)

const (
	// window is how many of the first-ranked requests are placed by joint search. The rest are placed one at a time.
	window = 10
	// searchLimit bounds the joint search in steps, so a plan depends only on its inputs.
	searchLimit = 4000
	// Reserve most of the search for ranked starts when a simultaneous start is infeasible.
	startAllLimit = window * window
	// estimated is how many waiting requests get an estimated start.
	estimated = 64
)

// span is capacity in use on a lane for a time. A held span reserves the future start of waiting work.
type span struct {
	start, end time.Time
	latest     time.Time // possible end through cleanup when checking backfills
	use        []int64
	quiet      bool
	held       bool
}

// lane is one host's timeline during planning. Amounts are vectors over planner.kinds.
type lane struct {
	m     *member
	base  []int64
	spans []span
	// left is what the host's own budget still allows, when it has one.
	left int64
}

func (ln *lane) push(sp span) { ln.spans = append(ln.spans, sp) }
func (ln *lane) pop()         { ln.spans = ln.spans[:len(ln.spans)-1] }

// fits reports whether a use can hold from start until end beside every span, including those that begin meanwhile.
func (ln *lane) fits(use []int64, quiet bool, start, end time.Time) bool {
	if !ln.fitsAt(use, quiet, start, false) {
		return false
	}
	for _, sp := range ln.spans {
		if sp.start.After(start) && sp.start.Before(end) && !ln.fitsAt(use, quiet, sp.start, sp.held) {
			return false
		}
	}
	return true
}

func (ln *lane) fitsAt(use []int64, quiet bool, at time.Time, protect bool) bool {
	others := 0
	const inline = 8
	var buffer [inline]int64
	total := append(buffer[:0], use...)
	for _, sp := range ln.spans {
		if sp.start.After(at) || (!sp.end.After(at) && (!protect || !sp.latest.After(at))) {
			continue
		}
		if quiet || sp.quiet {
			return false
		}
		others++
		for i, n := range sp.use {
			total[i] += n
		}
	}
	if slots := ln.m.Host.Slots; slots > 0 && others >= slots {
		return false
	}
	for i, n := range total {
		if n > ln.base[i] {
			return false
		}
	}
	return true
}

// seat is one request on one lane it may use.
type seat struct {
	need      Resources
	use       []int64
	lane      int
	host      string
	est       estimate
	ceiling   int64
	late      bool
	risk      int64
	scarce    int64
	slower    int64 // whole seconds behind the job's fastest seat, so a smaller difference does not decide
	moving    int64
	headroom  int64
	preferred bool
	available bool
	lightLoad int64 // CPU placed on a host the owner prefers to keep lightly loaded
}

// job is a queued request prepared for planning.
type job struct {
	e           *entry
	occupies    time.Duration
	waited      time.Duration
	aged        bool
	pressing    bool
	priority    int
	excess      int64 // aging above the largest priority representable in a Contender
	turn        int
	projectTurn int
	lastTurn    int64
	preferred   bool
	seats       []seat // best first
	blocked     bool   // no enrolled host could run it as things stand

	projectRefusal string
}

func (j *job) id() string { return j.e.Request.ID }

// sameTier reports whether a and b differ only in ways policy does not rank strictly.
func sameTier(a, b *job) bool {
	return !a.aged && !b.aged && a.excess == b.excess && a.priority == b.priority && a.pressing == b.pressing
}

// sameTurn allows a host preference to break a tie only after fairness.
func sameTurn(a, b *job) bool {
	return sameTier(a, b) && a.projectTurn == b.projectTurn && a.lastTurn == b.lastTurn
}

func tiedTurns(order []*job) iter.Seq[[]*job] {
	return func(yield func([]*job) bool) {
		for len(order) > 0 {
			n := 1
			for n < len(order) && sameTurn(order[0], order[n]) {
				n++
			}
			if !yield(order[:n]) {
				return
			}
			order = order[n:]
		}
	}
}

// start is one placement of a plan.
type start struct {
	job         *job
	seat        seat
	displaced   string    // waiting peer that could have taken this seat
	alternative bool      // another host could start this work with the same higher-ranked outcomes
	until       time.Time // protected start this backfill must end by
}

// score ranks plans that start the same requests. Earlier fields decide first and lower is better.
type score [12]int64

const (
	headStart  = 3
	lostPeer   = 5
	preference = lostPeer + 1
)

// plan is one feasible outcome for an ordered set of requests. started has one element per request.
type plan struct {
	started   []bool
	starts    []start
	score     score
	protected *start
}

func (p *plan) hostOf(id string) string {
	for _, s := range p.starts {
		if s.job.id() == id {
			return s.seat.host
		}
	}
	return ""
}

// planner searches for placements against a copy of the ledger's capacity. It never changes the ledger.
type planner struct {
	s         *state
	p         Policy
	now       time.Time
	kinds     []string
	lanes     []*lane
	jobs      []*job // ranked
	remaining map[string]int64
	budget    map[string]int64
	free      bool // refuse priced hosts

	peers     []start // sole-fit peers just outside joint search
	order     []*job
	best      *plan
	cur       plan
	protected *start
	steps     int
	truncated bool
}

func newPlanner(s *state, p Policy, now time.Time) *planner {
	pl := &planner{s: s, p: p, now: now, budget: map[string]int64{}}
	pl.remaining = make(map[string]int64)
	for id := range s.ProjectLimits {
		if left, ok := s.projectRemaining(id, ""); ok {
			pl.remaining[id] = left
		}
	}
	all := make([]Resources, 0, len(s.Hosts)+len(s.Live)+len(s.Queue))
	for _, m := range s.Hosts {
		all = append(all, m.Host.Capacity)
	}
	for _, r := range s.Live {
		all = append(all, r.takes())
	}
	for _, e := range s.Queue {
		all = append(all, e.Request.Need)
	}
	pl.kinds = deviceKinds(all...)
	_, committed := s.committed(Request{})
	for id, b := range s.Budgets {
		inBudget, _ := s.committed(Request{Budget: id})
		pl.budget[id] = b.Limit - b.Spent - inBudget
	}
	for _, id := range s.hostIDs() {
		m := s.Hosts[id]
		ln := &lane{
			m:    m,
			base: pl.vector(m.open()),
			left: m.Host.BudgetMicros - s.Spent[m.Host.account()] - committed[m.Host.account()],
		}
		for _, r := range s.liveOn(id) {
			sp := span{start: now, end: s.ends(r, now), use: pl.vector(r.takes()), quiet: r.Request.Quiet}
			// A previous round may already have admitted a backfill beside the waiter.
			switch r.Phase {
			case Reserved:
				sp.latest = r.LaunchBy.Add(r.Request.Limit + r.Request.Cleanup)
				if !r.BackfillUntil.IsZero() && r.BackfillUntil.Before(sp.latest) {
					sp.latest = r.BackfillUntil
				}
			case Launched, Running:
				sp.latest = r.LaunchedAt.Add(r.Request.Limit + r.Request.Cleanup)
			case Cleaning, Released, Interrupted:
				// ends already uses the cleanup bound.
			}
			ln.push(sp)
		}
		pl.lanes = append(pl.lanes, ln)
	}
	for _, id := range slices.Sorted(maps.Keys(s.Queue)) {
		pl.jobs = append(pl.jobs, pl.prepare(s.Queue[id]))
	}
	pl.rank()
	return pl
}

func (pl *planner) vector(r Resources) []int64 {
	v := append(make([]int64, 0, 3+len(pl.kinds)), r.MilliCPU, r.Memory, r.Storage)
	for _, kind := range pl.kinds {
		v = append(v, r.Devices[kind])
	}
	return v
}

func (pl *planner) prepare(e *entry) *job {
	q := e.Request
	j := &job{
		e: e, occupies: q.Limit + q.Cleanup, blocked: true,
		waited: max(0, pl.now.Sub(q.Submitted)), priority: q.Priority,
	}
	j.aged = pl.p.StarveAfter > 0 && j.waited >= pl.p.StarveAfter
	if pl.p.AgeStep > 0 {
		steps := int64(j.waited / pl.p.AgeStep)
		if threshold := math.MaxInt - steps; int64(q.Priority) > threshold {
			j.priority, j.excess = math.MaxInt, int64(q.Priority)-threshold
		} else {
			j.priority = int(int64(q.Priority) + steps)
		}
	}
	pl.prepareSeats(j)
	j.sortSeats()
	// Pressing work misses its deadline unless it starts soon.
	if len(j.seats) > 0 && !q.Deadline.IsZero() {
		latest := q.Deadline.Add(-j.seats[0].est.high)
		j.pressing = !latest.After(pl.now.Add(pl.p.AgeStep)) && !q.Deadline.Before(pl.now.Add(j.seats[0].est.expected))
	}
	return j
}

// Keep the owner's rule for hosts that would otherwise have been available
// at planning time. A pin, missing device or busy host can rule one out on its own.
func (pl *planner) prepareSeats(j *job) {
	q := j.e.Request
	var refused []string
	for i, ln := range pl.lanes {
		need := pl.s.demand(q, ln.m)
		reasons := pl.s.unfit(ln.m, q, need, pl.now)
		if len(reasons) == 0 {
			j.blocked = false
		} else if len(reasons) != 1 || reasons[0].Code != ReasonProject || len(refused) == reasonsKept {
			continue
		}
		if pl.s.PlacementOff || len(pl.s.unready(pl.p, ln.m, q, need, pl.now)) > 0 ||
			j.e.declines(ln.m.Host.ID, pl.now) {
			continue
		}
		if len(reasons) == 0 {
			j.seats = append(j.seats, pl.seat(j, i, need))
		} else if ln.fits(pl.vector(need), q.Quiet, pl.now, pl.now.Add(j.occupies)) {
			refused = append(refused, ". On "+reasons[0].Host+", "+reasons[0].Detail)
		}
	}
	j.projectRefusal = strings.Join(refused, "")
}

func (j *job) sortSeats() {
	// A preferred waiter can claim the usual backfill protection even while
	// the host is occupied. A start elsewhere gets no such advantage.
	ready := slices.ContainsFunc(j.seats, func(st seat) bool { return st.available })
	fastest := j.e.Request.Limit // no estimate exceeds it
	for _, st := range j.seats {
		fastest = min(fastest, st.est.expected)
		j.preferred = j.preferred || st.preferred && (st.available || !ready)
	}
	for i := range j.seats {
		j.seats[i].slower = int64((j.seats[i].est.expected - fastest) / time.Second)
	}
	slices.SortStableFunc(j.seats, func(a, b seat) int {
		return cmp.Or(
			compareBool(b.late, a.late),
			cmp.Compare(a.ceiling, b.ceiling),
			cmp.Compare(a.risk, b.risk),
			cmp.Compare(a.lightLoad, b.lightLoad),
			compareBool(a.preferred, b.preferred),
			cmp.Compare(a.scarce, b.scarce),
			cmp.Compare(a.slower, b.slower),
			cmp.Compare(a.moving, b.moving),
			cmp.Compare(a.headroom, b.headroom),
		)
	})
}

func (e *entry) declines(host string, now time.Time) bool {
	return now.Before(e.DeclinedUntil) && slices.Contains(e.Declined, host)
}

func (pl *planner) seat(j *job, i int, need Resources) seat {
	ln := pl.lanes[i]
	h, q := ln.m.Host, j.e.Request
	st := seat{
		need: need, use: pl.vector(need),
		lane: i, host: h.ID, est: pl.s.predict(q, ln.m), ceiling: ceiling(h, q, need),
		moving: ln.m.missing(q), preferred: slices.Contains(ln.m.Owner.Preferred, q.Project),
	}
	st.available = ln.fits(st.use, q.Quiet, pl.now, pl.now.Add(j.occupies))
	st.headroom = ln.headroom(st)
	if ln.m.Owner.Light {
		st.lightLoad = need.MilliCPU
	}
	st.risk = ceilDiv(h.InterruptPPM*int64(st.est.expected/time.Second), secondsPerHour)
	st.late = !q.Deadline.IsZero() && pl.now.Add(st.est.high).After(q.Deadline)
	for kind, n := range h.Capacity.Devices {
		if n > 0 && need.Devices[kind] == 0 {
			st.scarce++
		}
	}
	return st
}

// headroom breaks placement ties by filling the busiest host first. Include
// reservations already made by this plan, ignoring future backfill holds.
func (ln *lane) headroom(st seat) int64 {
	free := Resources{MilliCPU: ln.base[0], Memory: ln.base[1]}
	for _, sp := range ln.spans {
		if !sp.held {
			free.MilliCPU -= sp.use[0]
			free.Memory -= sp.use[1]
		}
	}
	return ppm - (Resources{MilliCPU: st.need.MilliCPU, Memory: st.need.Memory}).share(free)
}

func compareRank(a, b *job) int {
	if c := compareBool(a.aged, b.aged); c != 0 {
		return c
	}
	arrival := cmp.Or(a.e.Request.Submitted.Compare(b.e.Request.Submitted), cmp.Compare(a.e.Seq, b.e.Seq))
	if a.aged {
		return arrival
	}
	return cmp.Or(cmp.Compare(b.excess, a.excess), cmp.Compare(b.priority, a.priority),
		compareBool(a.pressing, b.pressing), cmp.Compare(a.projectTurn, b.projectTurn),
		cmp.Compare(a.lastTurn, b.lastTurn),
		cmp.Compare(a.turn, b.turn), arrival)
}

// rank rotates Designs within projects, then projects within each priority tier.
// A project already served while a peer waited yields even after a restart or
// a change of operation ID. Aged jobs retain strict arrival order.
func (pl *planner) rank() {
	type design struct{ project, id string }
	running := map[design]int{}
	projects := map[string]int{}
	for _, r := range pl.s.Live {
		running[design{r.Request.Project, r.Request.Design}]++
		projects[r.Request.Project]++
	}
	slices.SortFunc(pl.jobs, compareRank)
	for lo := 0; lo < len(pl.jobs); {
		hi := lo + 1
		for hi < len(pl.jobs) && sameTier(pl.jobs[lo], pl.jobs[hi]) {
			hi++
		}
		tier := pl.jobs[lo:hi]
		turns := map[design]int{}
		since := pl.s.Fence
		for _, j := range tier {
			if len(j.seats) == 0 {
				continue
			}
			since = min(since, j.e.After)
			q := j.e.Request
			d := design{q.Project, q.Design}
			j.turn = running[d] + turns[d]
			turns[d]++
		}
		slices.SortFunc(tier, compareRank)
		next := map[string]int{}
		for _, j := range tier {
			if len(j.seats) == 0 {
				continue
			}
			id := j.e.Request.Project
			j.projectTurn = projects[id] + next[id]
			next[id]++
			if last := pl.s.LastTurn[id]; last > since {
				j.lastTurn = last
			}
		}
		slices.SortFunc(tier, compareRank)
		lo = hi
	}
}

// contested returns the first-ranked requests that have somewhere to run, for joint search, and the others.
func (pl *planner) contested() (first, rest []*job) {
	var ready []*job
	for _, j := range pl.jobs {
		if len(j.seats) > 0 {
			ready = append(ready, j)
		}
	}
	// Keep a tied turn together when a preference could decide it across
	// the boundary. Fill sees the capacity left by higher-ranked starts.
	n := 0
	for turn := range tiedTurns(ready) {
		if n+len(turn) <= window {
			n += len(turn)
			continue
		}
		if !slices.ContainsFunc(turn, func(j *job) bool { return j.preferred }) {
			n = window
		} else if n == 0 {
			// Select contenders by preference, but preserve ordinary rank
			// on both sides so a fallback can reclaim its original turn.
			rest = ready[:0]
			for i, j := range ready {
				if i < len(turn) && j.preferred && len(first) < window {
					first = append(first, j)
				} else {
					rest = append(rest, j)
				}
			}
			n = window - len(first)
			first = append(first, rest[:n]...)
			slices.SortFunc(first, compareRank)
			return first, rest[n:]
		}
		break
	}
	return ready[:n], ready[n:]
}

// Keep tied waiters with only one open host in view on every lane a
// preferred job could use, including its fallbacks. Look ahead at most
// one window per lane without enlarging joint search or the Offer.
func solePeers(first, rest []*job, plans []*planner) []start {
	if len(first) == 0 || len(rest) == 0 {
		return nil
	}
	lanes := map[int]int{}
	for _, j := range first {
		if j.preferred && len(j.seats) > 1 {
			for _, st := range j.seats {
				lanes[st.lane] = window
			}
		}
	}
	var peers []start
	for _, j := range rest {
		if j == nil {
			continue
		}
		if len(lanes) == 0 || !sameTurn(first[0], j) {
			break
		}
		st, count := openChoices(j, plans)
		if count != 1 || lanes[st.lane] == 0 {
			continue
		}
		peers = append(peers, start{job: j, seat: st})
		lanes[st.lane]--
		if lanes[st.lane] == 0 {
			delete(lanes, st.lane)
		}
	}
	return peers
}

func openInAll(j *job, st seat, plans []*planner) bool {
	return !slices.ContainsFunc(plans, func(p *planner) bool { return !p.open(j, st) })
}

const multipleChoices = 2

// openChoices stops counting as soon as the job has an alternative.
func openChoices(j *job, plans []*planner) (seat, int) {
	var first seat
	count := 0
	for _, st := range j.seats {
		if openInAll(j, st, plans) {
			if count > 0 {
				return first, multipleChoices
			}
			first, count = st, 1
		}
	}
	return first, count
}

// Count peers that would have to wait. As in fillTurn, a start occupies
// every option, but each option protects its own first feasible waiter.
func lostStarts(peers []start, plans []*planner) int64 {
	type trial struct {
		started *start
		held    *planner
	}
	var buffer [window]trial
	undo := buffer[:0]
	var lost int64
	for i := range peers {
		peer := &peers[i]
		if openInAll(peer.job, peer.seat, plans) {
			for _, p := range plans {
				p.occupy(peer.job, peer.seat)
			}
			undo = append(undo, trial{started: peer})
			continue
		}
		lost++
		if i+1 == len(peers) {
			break
		}
		for _, p := range plans {
			if p.hold(peer.job) {
				undo = append(undo, trial{held: p})
			}
		}
	}
	for _, step := range slices.Backward(undo) {
		if step.held != nil {
			step.held.unhold()
			continue
		}
		for _, p := range plans {
			p.vacate(step.started.job, step.started.seat)
		}
	}
	return lost
}

// solve finds the best plan for jobs in the given order. An earlier request that can start always does. Among plans
// that start the same requests, score decides.
func (pl *planner) solve(order []*job, free bool) *plan {
	pl.order, pl.free = order, free
	pl.best, pl.cur, pl.protected, pl.steps = nil, plan{}, nil, 0
	// Backtrack at the first wait before spending the budget on placements
	// of later, flexible jobs. Once everyone starts, no plan with a wait
	// can improve the result, so keep comparing only complete starts.
	pl.search(0, true)
	if pl.best == nil {
		pl.search(0, false)
	}
	return pl.best
}

func (pl *planner) search(i int, startAll bool) {
	if pl.steps >= searchLimit {
		pl.truncated = true
		return
	}
	if startAll && pl.best == nil && pl.steps >= startAllLimit {
		return
	}
	pl.steps++
	if pl.best != nil && compareStarted(pl.cur.started, pl.best.started[:i]) > 0 {
		return
	}
	if i == len(pl.order) {
		pl.consider()
		return
	}
	j, before := pl.order[i], pl.cur.score
	placed := false
	for _, st := range j.seats {
		if !pl.open(j, st) {
			continue
		}
		placed = true
		pl.take(j, st)
		pl.search(i+1, startAll)
		pl.undo(j, st)
		pl.cur.score = before
	}
	if !placed && !startAll {
		held := pl.hold(j)
		if held {
			pl.cur.score[headStart] += int64(pl.protected.until.Sub(pl.now) / time.Second)
		}
		pl.cur.started = append(pl.cur.started, false)
		pl.search(i+1, false)
		pl.cur.started = pl.cur.started[:len(pl.cur.started)-1]
		if held {
			pl.unhold()
		}
		pl.cur.score = before
	}
}

// consider remembers whether project preference distinguished a host from
// another feasible plan with the same starts, deadlines, spend, risk,
// protected wait and light-work penalty. Never infer this from policy later.
func (pl *planner) consider() {
	pl.cur.score[lostPeer] = lostStarts(pl.peers, []*planner{pl})
	best, other := pl.best, &pl.cur
	if best == nil ||
		cmp.Or(compareStarted(other.started, best.started), slices.Compare(other.score[:], best.score[:])) < 0 {
		best, other = &plan{
			started:   slices.Clone(other.started),
			starts:    slices.Clone(other.starts),
			score:     other.score,
			protected: pl.protected,
		}, best
		pl.best = best
	}
	if other == nil || !slices.Equal(best.started, other.started) ||
		!slices.Equal(best.score[:preference], other.score[:preference]) {
		return
	}
	for i, st := range best.starts {
		alt := other.starts[i]
		distinguished := !alt.seat.preferred && best.score[preference] < other.score[preference]
		if st.seat.preferred && (distinguished || alt.alternative) {
			best.starts[i].alternative = true
		}
	}
}

// compareStarted prefers the plan that starts the first request on which they differ.
func compareStarted(a, b []bool) int { return slices.CompareFunc(a, b, compareBool) }

// A ceiling remains committed until settlement. Predicted execution ends cannot release it.
// Include the waiter's ceiling only while testing backfills, leaving ledger balances and forecasts unchanged.
func (pl *planner) affords(j *job, st seat, h *start) bool {
	ln := pl.lanes[st.lane]
	budget, left := pl.budget[j.e.Request.Budget], ln.left
	if available, ok := pl.remaining[j.e.Request.Project]; ok && st.ceiling > 0 {
		if h != nil && h.job.e.Request.Project == j.e.Request.Project {
			available -= h.seat.ceiling
		}
		if st.ceiling > available {
			return false
		}
	}
	if h != nil {
		if h.job.e.Request.Budget == j.e.Request.Budget {
			budget -= h.seat.ceiling
		}
		if pl.lanes[h.seat.lane].m.Host.account() == ln.m.Host.account() && ln.m.Host.BudgetMicros != 0 {
			left -= h.seat.ceiling
		}
	}
	return st.ceiling == 0 || (!pl.free && st.ceiling <= budget &&
		(ln.m.Host.BudgetMicros == 0 || st.ceiling <= left))
}

// open reports whether a job can start on a seat now without delaying protected work.
func (pl *planner) open(j *job, st seat) bool {
	ln := pl.lanes[st.lane]
	return pl.affords(j, st, pl.protected) && ln.fits(st.use, j.e.Request.Quiet, pl.now, pl.now.Add(j.occupies))
}

// cost includes placements already made in this round, both during
// joint search and when filling the remaining capacity afterwards.
func (ln *lane) cost(st seat) score {
	var fresh, preference int64
	if len(ln.spans) == 0 && ln.m.Unmanaged.MilliCPU == 0 && ln.m.Unmanaged.Memory == 0 {
		fresh = 1
	}
	if st.preferred {
		preference = -1
	}
	late := int64(0)
	if st.late {
		late = 1
	}
	return score{
		late,
		st.ceiling,
		st.risk,
		0,
		st.lightLoad,
		0, // lostPeer depends on the complete plan
		preference,
		st.scarce,
		st.slower,
		st.moving,
		fresh,
		ln.headroom(st),
	}
}

func (pl *planner) take(j *job, st seat) {
	delta := pl.lanes[st.lane].cost(st)
	pl.occupy(j, st)
	pl.cur.started = append(pl.cur.started, true)
	pl.cur.starts = append(pl.cur.starts, start{job: j, seat: st, until: pl.backfillUntil(j, st)})
	for i, n := range delta {
		pl.cur.score[i] += n
	}
}

func (pl *planner) undo(j *job, st seat) {
	pl.cur.started = pl.cur.started[:len(pl.cur.started)-1]
	pl.cur.starts = pl.cur.starts[:len(pl.cur.starts)-1]
	pl.vacate(j, st)
}

func (pl *planner) vacate(j *job, st seat) {
	pl.lanes[st.lane].pop()
	pl.adjustAccount(pl.lanes[st.lane], st.ceiling)
	pl.adjustBudget(j.e.Request, st.ceiling)
}

func (pl *planner) occupy(j *job, st seat) {
	ln := pl.lanes[st.lane]
	ln.push(
		span{
			start:  pl.now,
			end:    pl.now.Add(st.est.expected),
			latest: pl.now.Add(j.occupies),
			use:    st.use,
			quiet:  j.e.Request.Quiet,
		},
	)
	pl.adjustAccount(ln, -st.ceiling)
	pl.adjustBudget(j.e.Request, -st.ceiling)
}

// hold protects the earliest start of the first waiting request from everything ranked after it. Aged work ranks by age,
// so each aged request in turn becomes the first one waiting. It reports whether it added a hold.
func (pl *planner) hold(j *job) bool {
	if pl.protected != nil {
		return false
	}
	at, st, ok := pl.earliest(j)
	if !ok {
		return false
	}
	ln := pl.lanes[st.lane]
	ln.push(span{start: at, end: at.Add(j.occupies), use: st.use, quiet: j.e.Request.Quiet, held: true})
	pl.protected = &start{job: j, seat: st, until: at}
	return true
}

func (pl *planner) unhold() {
	pl.lanes[pl.protected.seat.lane].pop()
	pl.protected = nil
}

// earliest estimates when and where waiting work can start, from the predicted ends of everything placed so far.
func (pl *planner) earliest(j *job) (time.Time, seat, bool) {
	var when time.Time
	var where seat
	found := false
	for _, st := range j.seats {
		if !pl.affords(j, st, pl.protected) {
			continue
		}
		ln := pl.lanes[st.lane]
		times := append(make([]time.Time, 0, 1+len(ln.spans)), pl.now)
		for _, sp := range ln.spans {
			times = append(times, sp.end)
		}
		slices.SortFunc(times, time.Time.Compare)
		for _, at := range times {
			if found && !at.Before(when) {
				break
			}
			end := at.Add(j.occupies)
			if expires := ln.m.Host.ExpiresAt; !expires.IsZero() && end.After(expires) {
				break
			}
			if ln.fits(st.use, j.e.Request.Quiet, at, end) {
				when, where, found = at, st, true
				break
			}
		}
	}
	return when, where, found
}

// replay puts a plan on the lanes for good, including the starts it protects.
func (pl *planner) replay(order []*job, chosen *plan, free bool) {
	pl.free, pl.protected = free, nil
	next := 0
	for i, j := range order {
		if chosen.started[i] {
			st := &chosen.starts[next]
			if st.seat.preferred {
				st.displaced = pl.displacedPeer(*st, order, chosen)
			}
			pl.occupy(j, st.seat)
			next++
			continue
		}
		pl.hold(j)
	}
}

// backfillUntil records the boundary that makes a short backfill safe. Dispatch can
// occur later than planning, so launch must check the full execution and cleanup again.
func (pl *planner) backfillUntil(j *job, st seat) time.Time {
	if h := pl.protected; h != nil && h.seat.lane == st.lane && !pl.now.Add(j.occupies).After(h.until) {
		return h.until
	}
	return time.Time{}
}

func (r *holding) delaysHead(now time.Time) bool {
	return !r.BackfillUntil.IsZero() && now.Add(r.Request.Limit+r.Request.Cleanup).After(r.BackfillUntil)
}

// fill admits a later start only if it fits on the same host in every open option.
// Each option spends its own remaining budget and protects its own first feasible waiter.
func (pl *planner) fill(rest []*job, others []*planner) []start {
	plans := append([]*planner{pl}, others...)
	var out []start
	for turn := range tiedTurns(rest) {
		begin := len(out)
		out = pl.fillTurn(out, turn, plans, true)
		out = pl.fillTurn(out, turn, plans, false)
		clearStartedPeers(out[begin:])
	}
	return out
}

// The first pass can use only the preferred host. Leave a fallback for
// the ordinary pass, which rechecks the remaining capacity in rank order.
func (pl *planner) fillTurn(out []start, turn []*job, plans []*planner, preferred bool) []start {
	for i, j := range turn {
		if j == nil || preferred && !j.preferred {
			continue
		}
		st, ok := pl.fillChoice(j, turn, plans)
		if preferred && !st.seat.preferred && (ok || !pl.preferredWait(j)) {
			continue
		}
		turn[i] = nil
		if !ok {
			for _, p := range plans {
				p.hold(j)
			}
			continue
		}
		pl.fillSeat(&st, turn, plans)
		out = append(out, st)
	}
	return out
}

func (pl *planner) preferredWait(j *job) bool {
	if pl.protected != nil {
		return false
	}
	_, st, ok := pl.earliest(j)
	return ok && st.preferred
}

func (pl *planner) fillSeat(st *start, turn []*job, plans []*planner) {
	if st.seat.preferred {
		st.displaced = pl.displacedPeer(*st, turn, nil)
	}
	for _, p := range plans {
		st.protect(p.backfillUntil(st.job, st.seat))
		p.occupy(st.job, st.seat)
	}
}

// A peer may still have found a different seat in the same turn.
func clearStartedPeers(starts []start) {
	for i, st := range starts {
		if st.displaced != "" && slices.ContainsFunc(starts, func(s start) bool { return s.job.id() == st.displaced }) {
			starts[i].displaced = ""
		}
	}
}

// Score a preferred job's alternatives against the same tied peers as
// joint search. A fallback still waits for its ordinary rank in fillTurn.
func (pl *planner) fillChoice(j *job, turn []*job, plans []*planner) (start, bool) {
	var peers []start
	if j.preferred && len(j.seats) > 1 && len(turn) > 1 {
		if only, n := openChoices(j, plans); n < multipleChoices {
			return start{job: j, seat: only}, n == 1
		}
		peers = solePeers([]*job{j}, turn, plans)
	}
	var best, fallback score
	var st start
	hasFallback := false
	for _, candidate := range j.seats {
		if !openInAll(j, candidate, plans) {
			continue
		}
		cost := pl.fillCost(j, candidate, peers, plans)
		if !candidate.preferred && (!hasFallback || slices.Compare(cost[:], fallback[:]) < 0) {
			fallback, hasFallback = cost, true
		}
		if st.job == nil || slices.Compare(cost[:], best[:]) < 0 {
			st, best = start{job: j, seat: candidate}, cost
		}
	}
	st.alternative = st.seat.preferred && hasFallback && slices.Equal(fallback[:preference], best[:preference])
	return st, st.job != nil
}

func (pl *planner) fillCost(j *job, candidate seat, peers []start, plans []*planner) score {
	cost := pl.lanes[candidate.lane].cost(candidate)
	if len(peers) == 0 {
		return cost
	}
	for _, p := range plans {
		p.occupy(j, candidate)
	}
	cost[lostPeer] = lostStarts(peers, plans)
	for _, p := range plans {
		p.vacate(j, candidate)
	}
	return cost
}

func (st *start) protect(at time.Time) {
	if !at.IsZero() && (st.until.IsZero() || at.Before(st.until)) {
		st.until = at
	}
}

// fork isolates the mutable timeline and remaining balances of one alternative.
func (pl *planner) fork() *planner {
	p := *pl
	p.budget = maps.Clone(pl.budget)
	p.remaining = maps.Clone(pl.remaining)
	p.lanes = make([]*lane, len(pl.lanes))
	for i, ln := range pl.lanes {
		copyLane := *ln
		copyLane.spans = slices.Clone(ln.spans)
		p.lanes[i] = &copyLane
	}
	return &p
}

// forecast estimates the start of waiting jobs, assuming each takes its expected time. It uses copies of the lanes.
func (pl *planner) forecast(waiting []*job) map[string]forecast {
	pl = pl.fork()
	// The winning order can differ from the original queue. Forecast
	// the protected waiter first so later work cannot spend its ceiling.
	if h := pl.protected; h != nil {
		if i := slices.IndexFunc(waiting, func(j *job) bool { return j.e == h.job.e }); i > 0 {
			copy(waiting[1:i+1], waiting[:i])
			waiting[0] = h.job
		}
	}
	pl.protected = nil
	// Remove the tentative hold before forecasting the queue. The protected job
	// itself is forecast once and must still fit the remaining budget.
	for _, ln := range pl.lanes {
		ln.spans = slices.DeleteFunc(ln.spans, func(sp span) bool { return sp.held })
	}
	out := map[string]forecast{}
	for _, j := range waiting[:min(len(waiting), estimated)] {
		if at, st, ok := pl.earliest(j); ok {
			ln := pl.lanes[st.lane]
			ln.push(span{start: at, end: at.Add(st.est.expected), use: st.use, quiet: j.e.Request.Quiet})
			pl.adjustAccount(ln, -st.ceiling)
			pl.adjustBudget(j.e.Request, -st.ceiling)
			out[j.id()] = forecast{at: at, host: st.host, high: st.est.high}
		}
	}
	return out
}

type forecast struct {
	at   time.Time
	host string
	high time.Duration
}

// heldFrom names the waiter whose budget or capacity prevents a backfill.
func (pl *planner) heldFrom(j *job, ln *lane, need Resources) (string, time.Time) {
	h := pl.protected
	if h == nil || h.job.e == j.e {
		return "", time.Time{}
	}
	if pl.lanes[h.seat.lane] == ln && h.until.Before(pl.now.Add(j.occupies)) &&
		!ln.fitsAt(pl.vector(need), j.e.Request.Quiet, h.until, true) {
		return h.job.id(), h.until
	}
	if h.seat.ceiling > 0 {
		for _, st := range j.seats {
			if pl.lanes[st.lane] == ln && pl.affords(j, st, nil) && !pl.affords(j, st, h) {
				return h.job.id(), h.until
			}
		}
	}
	return "", time.Time{}
}
