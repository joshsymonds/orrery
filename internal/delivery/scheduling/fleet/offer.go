package fleet

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
)

const (
	optionsKept  = 4
	hostsBriefed = 8
	// declineLimit bounds how long one choice keeps a request off a host.
	declineLimit = 30 * time.Minute
)

// variant is one way to order and restrict the contested requests. All respect the same tiers and hard constraints.
type variant struct {
	order   []*job
	free    bool
	plan    *plan
	metrics Metrics
}

func (v *variant) assignment() string {
	parts := make([]string, 0, len(v.plan.starts))
	for _, s := range v.plan.starts {
		parts = append(parts, s.job.id()+"\x00"+s.seat.host)
	}
	slices.Sort(parts)
	return strings.Join(parts, "\x00")
}

// decide returns what to start now. When feasible plans differ in ways policy does not settle, it starts what they
// agree on and records an Offer for the rest.
func (pl *planner) decide() ([]start, string) {
	options, rest, why := pl.choices()
	if len(options) == 0 {
		return pl.fill(rest, nil), why
	}
	chosen := options[0]
	starts := chosen.plan.starts
	var others []*planner
	if len(options) > 1 {
		if common, open := pl.offer(options); open {
			starts = common
			for _, v := range options[1:] {
				other := pl.fork()
				other.replay(v.order, v.plan, v.free)
				other.free = false
				others = append(others, other)
			}
		} else {
			why = "default plan: choices are disabled or none was made in time"
		}
	}
	pl.replay(chosen.order, chosen.plan, chosen.free)
	pl.free = false
	return append(slices.Clone(starts), pl.fill(rest, others)...), why
}

// A preference can bring a job into the search window ahead of an
// earlier peer. If it would start or hold a different host, return it
// to the ordinary queue before offering any plan. Each retry shrinks
// the window, and fill still considers every deferred job.
func (pl *planner) choices() ([]*variant, []*job, string) {
	const ranked = "ranked first among work that fits"
	first, rest := pl.contested()
	pl.peers = solePeers(first, rest, []*planner{pl})
	for len(first) > 0 {
		chosen := pl.variant(first, false)
		options := []*variant{chosen}
		if slices.Contains(chosen.plan.started, false) || chosen.metrics.CeilingMicros > 0 {
			options = pl.alternatives(chosen, first)
		}
		if j := crossedFallback(options, first, rest); j != nil {
			first = slices.DeleteFunc(first, func(candidate *job) bool { return candidate == j })
			i, _ := slices.BinarySearchFunc(rest, j, compareRank)
			rest = slices.Insert(rest, i, j)
			continue
		}
		if options[0] != chosen {
			return options, rest, "starts more waiting work than strict arrival order"
		}
		return options, rest, ranked
	}
	pl.free = false
	return nil, rest, ranked
}

func crossedFallback(options []*variant, first, rest []*job) *job {
	if len(rest) == 0 || compareRank(first[len(first)-1], rest[0]) <= 0 {
		return nil
	}
	// Only the oversized first turn can straddle the cut out of rank
	// order. All its contenders are from distinct projects.
	crossed := func(j *job) bool { return compareRank(j, rest[0]) > 0 }
	for _, v := range options {
		if j := v.plan.fallback(crossed); j != nil {
			return j
		}
	}
	return nil
}

func (pl *planner) variant(order []*job, free bool) *variant {
	v := pl.prefer(order, free)
	trial := pl.fork()
	trial.replay(v.order, v.plan, free)
	v.metrics = trial.metrics(v)
	return v
}

// Try preferred work first within a tied turn. A preference belongs to
// the seat. If the joint plan sends a contender elsewhere, restore its
// ordinary turn and resolve. Every retry drops at least one promotion
// from the bounded search window.
func (pl *planner) prefer(order []*job, free bool) *variant {
	promote := make(map[*job]bool)
	for _, j := range order {
		promote[j] = j.preferred
	}
	for {
		ranked := slices.Clone(order)
		for turn := range tiedTurns(ranked) {
			slices.SortStableFunc(turn, func(a, b *job) int { return compareBool(promote[a], promote[b]) })
		}
		p := pl.solve(ranked, free)
		if j := p.fallback(func(j *job) bool { return promote[j] }); j != nil {
			promote[j] = false
			continue
		}
		return &variant{order: ranked, free: free, plan: p}
	}
}

// Restore only the first misplaced turn. An earlier fallback can be the
// very reason another contender lost access to its preferred host.
func (p *plan) fallback(promoted func(*job) bool) *job {
	for _, st := range p.starts {
		if !st.seat.preferred && promoted(st.job) {
			return st.job
		}
	}
	if h := p.protected; h != nil && !h.seat.preferred && promoted(h.job) {
		return h.job
	}
	return nil
}

func (pl *planner) metrics(v *variant) Metrics {
	out := Metrics{Started: len(v.plan.starts)}
	for _, st := range v.plan.starts {
		out.CeilingMicros += st.seat.ceiling
		if st.seat.late {
			out.Late++
		}
	}
	var waiting []*job
	for i, j := range v.order {
		if !v.plan.started[i] {
			waiting = append(waiting, j)
		}
	}
	expected := pl.forecast(waiting)
	for _, j := range waiting {
		wait, high := j.occupies, j.seats[0].est.high
		if f, ok := expected[j.id()]; ok {
			wait, high = f.at.Sub(pl.now), f.high
		}
		out.TotalWait = addDuration(out.TotalWait, wait)
		if by := j.e.Request.Deadline; !by.IsZero() && pl.now.Add(wait).Add(high).After(by) {
			out.Late++
		}
	}
	return out
}

// Alternative tradeoffs must preserve a waiting project's turn and the
// protection of a preferred waiter even if a smaller backfill fits now.
func reorderable(a, b *job) bool {
	return sameTier(a, b) && a.preferred == b.preferred && a.e.Request.Project == b.e.Request.Project
}

func withinTurns(first []*job, less func(a, b *job) int) []*job {
	order := slices.Clone(first)
	// Reorder work within the project's own turns, even when other
	// projects have turns between them. The search window bounds this scan.
	for i, j := range order {
		for k := i; k > 0; {
			k--
			if !reorderable(order[k], j) {
				continue
			}
			if less(j, order[k]) >= 0 {
				break
			}
			order[i], order[k] = order[k], j
			i = k
		}
	}
	for i, j := range order {
		if j != first[i] {
			moved := *j
			moved.projectTurn = first[i].projectTurn
			order[i] = &moved
		}
	}
	return order
}

// alternatives returns the plans worth considering, default first. A plan no worse in any respect and better in one
// becomes the default. The others each improve on it in some respect and give something up.
func (pl *planner) alternatives(ranked *variant, first []*job) []*variant {
	work := func(j *job) float64 {
		st := j.seats[0]
		return float64(st.need.share(pl.lanes[st.lane].m.Host.Capacity)) * st.est.expected.Seconds()
	}
	found := []*variant{
		ranked,
		// Smallest work first starts more of it.
		pl.variant(withinTurns(first, func(a, b *job) int { return cmp.Compare(work(a), work(b)) }), false),
		// Scarce devices first keeps them from idling behind ordinary work.
		pl.variant(withinTurns(first, func(a, b *job) int {
			return cmp.Compare(len(b.e.Request.Need.Devices), len(a.e.Request.Need.Devices))
		}), false),
		// Unpriced hosts only spends nothing.
		pl.variant(first, true),
	}
	best := ranked
	for _, v := range found[1:] {
		if pl.dominates(v, best) {
			best = v
		}
	}
	options, seen := []*variant{best}, map[string]bool{best.assignment(): true}
	for _, v := range found {
		key := v.assignment()
		if seen[key] || slices.ContainsFunc(found, func(o *variant) bool { return o != v && pl.dominates(o, v) }) ||
			!pl.improves(v.metrics, best.metrics) {
			continue
		}
		seen[key] = true
		options = append(options, v)
	}
	return options[:min(len(options), optionsKept)]
}

// improves reports whether a is better than b in some respect that matters.
func (pl *planner) improves(a, b Metrics) bool {
	return a.Started > b.Started || a.CeilingMicros < b.CeilingMicros || a.Late < b.Late ||
		b.TotalWait-a.TotalWait >= max(pl.p.MaterialWait, 1)
}

func (pl *planner) dominates(a, b *variant) bool {
	return pl.improves(a.metrics, b.metrics) && !pl.improves(b.metrics, a.metrics)
}

// offer records a choice between options and returns the starts they share. It reports false when the contested
// requests have already had their time, or choices are disabled.
func (pl *planner) offer(options []*variant) ([]start, bool) {
	chosen := options[0]
	differs := func(j *job) bool {
		return slices.ContainsFunc(options, func(v *variant) bool {
			return v.plan.hostOf(j.id()) != chosen.plan.hostOf(j.id())
		})
	}
	o := &Offer{}
	var common []start
	for _, st := range chosen.plan.starts {
		if !differs(st.job) {
			common = append(common, st)
		}
	}
	o.DecideBy = pl.now.Add(pl.p.DecideWithin)
	briefed := map[string]bool{}
	for _, j := range chosen.order {
		if !differs(j) {
			continue
		}
		if by := j.e.ContestedAt; !by.IsZero() && by.Add(pl.p.DecideWithin).Before(o.DecideBy) {
			o.DecideBy = by.Add(pl.p.DecideWithin)
		}
		o.Contenders = append(o.Contenders, pl.contender(j))
		for _, st := range j.seats {
			if m := pl.lanes[st.lane].m; !briefed[st.host] && len(o.Hosts) < hostsBriefed {
				briefed[st.host] = true
				o.Hosts = append(
					o.Hosts,
					HostBrief{Host: st.host, Light: m.Owner.Light, Free: pl.s.status(pl.p, m, pl.now).Free,
						MicrosPerHour: m.Host.MicrosPerHour, InterruptPPM: m.Host.InterruptPPM},
				)
			}
		}
	}
	if !pl.now.Before(o.DecideBy) {
		return nil, false
	}
	pl.describeOptions(o, options, common, differs)
	o.Default = o.Options[0].ID
	o.ID = identify(o.Options, pl.s.Seq, pl.s.Fence, pl.s.Epoch)
	for _, c := range o.Contenders {
		if e := pl.s.Queue[c.Request]; e.ContestedAt.IsZero() {
			e.ContestedAt = pl.now
		}
	}
	pl.s.Offer = o
	return common, true
}

func (pl *planner) describeOptions(o *Offer, options []*variant, common []start, differs func(*job) bool) {
	for _, c := range o.Contenders {
		pl.s.Queue[c.Request].BackfillByHost = nil
	}
	for i, v := range options {
		for _, st := range v.plan.starts {
			st.rememberBoundary(common)
		}
		o.Options = append(o.Options, pl.option(fmt.Sprintf("plan-%d", i+1), v, differs))
	}
}

// Common starts must meet the tightest boundary in any plan. Contested
// starts keep their per-host boundary until Choose consumes the offer.
func (st *start) rememberBoundary(common []start) {
	if st.until.IsZero() {
		return
	}
	for k := range common {
		if common[k].job.e == st.job.e {
			common[k].protect(st.until)
			return
		}
	}
	e := st.job.e
	if e.BackfillByHost == nil {
		e.BackfillByHost = map[string]time.Time{}
	}
	if old := e.BackfillByHost[st.seat.host]; old.IsZero() || st.until.Before(old) {
		e.BackfillByHost[st.seat.host] = st.until
	}
}

func (pl *planner) contender(j *job) Contender {
	q, est := j.e.Request, j.seats[0].est
	return Contender{
		Request:  q.ID,
		Design:   q.Design,
		Title:    q.Title,
		Priority: j.priority,
		Waited:   j.waited,
		Deadline: q.Deadline,
		Need:     j.seats[0].need,
		Quiet:    q.Quiet,
		Expected: est.expected,
		High:     est.high,
		Samples:  est.samples,
	}
}

func (pl *planner) option(id string, v *variant, differs func(*job) bool) Option {
	out := Option{ID: id, Metrics: v.metrics}
	var does []string
	next := 0
	for i, j := range v.order {
		started := v.plan.started[i]
		if started {
			next++
		}
		switch {
		case !differs(j):
		case started:
			p := v.plan.starts[next-1].placement()
			out.Start = append(out.Start, p)
			does = append(does, fmt.Sprintf("start %s on %s", j.id(), p.Host))
		default:
			out.Wait = append(out.Wait, j.id())
			does = append(does, "keep "+j.id()+" waiting")
		}
	}
	out.Summary = strings.Join(does, ", ")
	return out
}

func identify(parts ...any) string {
	hash := sha256.New()
	if err := json.NewEncoder(hash).Encode(parts); err != nil {
		return ""
	}
	const kept = 8
	return hex.EncodeToString(hash.Sum(nil)[:kept])
}

// Choose carries out one Option of the open Offer and returns what it admitted. Every placement is checked again, and
// either all are admitted or none. It is refused with ErrStale once anything material has changed or the round after
// DecideBy has applied the default, and with ErrInvalid for an option that was not offered. Repeating an applied choice
// returns the same admissions.
func (l *Ledger) Choose(ctx context.Context, c Choice) ([]Reservation, error) {
	return update(ctx, l, func(s *state, now time.Time) ([]Reservation, error) {
		if s.Choice != nil && s.Choice.Choice.Offer == c.Offer && s.Choice.Choice.Option == c.Option {
			return s.recall(s.Choice.Tickets)
		}
		o := s.Offer
		if o == nil || o.ID != c.Offer || o.Epoch != s.Epoch {
			return nil, fmt.Errorf("%w: offer %s is no longer open", ErrStale, c.Offer)
		}
		i := slices.IndexFunc(o.Options, func(x Option) bool { return x.ID == c.Option })
		if i < 0 {
			return nil, fmt.Errorf("%w: offer %s has no option %q", ErrInvalid, c.Offer, c.Option)
		}
		option := o.Options[i]
		why := strings.TrimSuffix("chosen: "+option.Summary+". "+c.Reason, " ")
		var admitted []Reservation
		done := settledChoice{Choice: c}
		for _, p := range option.Start {
			r, err := s.chooseStart(l.policy, p, now, why)
			if err != nil {
				return nil, err
			}
			admitted = append(admitted, r)
			done.Tickets = append(done.Tickets, r.Ticket)
		}
		s.decline(o, option, l.policy, now, why)
		s.Offer, s.Choice = nil, &done
		s.Epoch++
		return admitted, nil
	})
}

func (s *state) chooseStart(policy Policy, p Placement, now time.Time, why string) (Reservation, error) {
	e, m := s.Queue[p.Request], s.Hosts[p.Host]
	if e == nil || m == nil {
		return Reservation{}, fmt.Errorf("%w: %s on %s", ErrStale, p.Request, p.Host)
	}
	if reasons := s.refusals(policy, m, e.Request, s.demand(e.Request, m), now); len(reasons) > 0 {
		return Reservation{}, fmt.Errorf("%w: %s can no longer start on %s: %s %s",
			ErrStale, p.Request, p.Host, reasons[0].Code, reasons[0].Detail)
	}
	until := e.BackfillByHost[p.Host]
	if !until.IsZero() && now.Add(e.Request.Limit+e.Request.Cleanup).After(until) {
		return Reservation{}, fmt.Errorf("%w: %s would delay protected work", ErrStale, p.Request)
	}
	e.BackfillByHost = nil
	h := s.admit(policy, e, m, now, why)
	s.recordPlacement(p, h)
	h.BackfillUntil = until
	return h.Reservation, nil
}

func (s *state) recall(tickets []Ticket) ([]Reservation, error) {
	var out []Reservation
	for _, t := range tickets {
		if r, err := s.find(t); err == nil {
			out = append(out, r.Reservation)
			continue
		}
		done, ended, err := s.settled(t)
		if err != nil {
			return nil, err
		}
		if ended {
			out = append(out, done)
		}
	}
	return out, nil
}

// decline remembers what a choice passed over, so the next round does not undo it. The memory lapses when the waiting
// work was expected to start.
func (s *state) decline(o *Offer, chosen Option, p Policy, now time.Time, why string) {
	until := now.Add(min(declineLimit, max(p.MaterialWait, chosen.Metrics.TotalWait)))
	for _, id := range chosen.Wait {
		e := s.Queue[id]
		if e == nil {
			continue
		}
		e.BackfillByHost = nil
		e.Declined, e.DeclinedUntil, e.DeclinedWhy = nil, time.Time{}, ""
		e.LastAction, e.LastReasons = ActionWait, nil
		for _, other := range o.Options {
			for _, st := range other.Start {
				// Where the chosen starts already occupy the host, the choice
				// was an ordering. Let release make the host available immediately.
				if st.Request == id && !slices.Contains(e.Declined, st.Host) &&
					len(s.crowded(s.Hosts[st.Host], e.Request, s.demand(e.Request, s.Hosts[st.Host]))) == 0 {
					e.DeclinedUntil, e.DeclinedWhy = until, why
					e.Declined = append(e.Declined, st.Host)
					e.LastReasons = append(e.LastReasons, Reason{Code: ReasonDeclined, Host: st.Host, Detail: why})
				}
			}
		}
		if len(e.Declined) == 0 {
			e.LastReasons = []Reason{{Code: ReasonHeld, Detail: why}}
		}
	}
}
