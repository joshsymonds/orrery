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
	first, rest := pl.contested()
	if len(first) == 0 {
		return nil, ""
	}
	chosen := pl.variant(first, false)
	options := []*variant{chosen}
	why := "ranked first among work that fits"
	if slices.Contains(chosen.plan.started, false) || chosen.metrics.CeilingMicros > 0 {
		options = pl.alternatives(chosen, first)
	}
	if options[0] != chosen {
		chosen, why = options[0], "starts more waiting work than strict arrival order"
	}
	starts := chosen.plan.starts
	if len(options) > 1 {
		if common, open := pl.offer(options); open {
			starts = common
			for _, v := range options[1:] {
				pl.reserve(v)
			}
		} else {
			why = "default plan: choices are disabled or none was made in time"
		}
	}
	pl.replay(chosen.order, chosen.plan, chosen.free)
	pl.free = false
	return append(slices.Clone(starts), pl.fill(rest)...), why
}

// reserve keeps the capacity an alternative needs away from the rest of the queue while the choice is open.
func (pl *planner) reserve(v *variant) {
	for _, st := range v.plan.starts {
		ln := pl.lanes[st.seat.lane]
		ln.push(
			span{start: pl.now, end: pl.now.Add(st.seat.est.expected), use: st.job.use, quiet: st.job.e.Request.Quiet},
		)
	}
}

func (pl *planner) variant(order []*job, free bool) *variant {
	v := &variant{order: order, free: free, plan: pl.solve(order, free)}
	kept := make([][]span, len(pl.lanes))
	for i, ln := range pl.lanes {
		kept[i] = slices.Clone(ln.spans)
	}
	left, budget := make([]int64, len(pl.lanes)), map[string]int64{}
	for i, ln := range pl.lanes {
		left[i] = ln.left
	}
	for k, n := range pl.budget {
		budget[k] = n
	}
	pl.replay(order, v.plan, free)
	v.metrics = pl.metrics(v)
	for i, ln := range pl.lanes {
		ln.spans, ln.left = kept[i], left[i]
	}
	pl.budget, pl.free = budget, false
	return v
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
		wait := j.occupies
		if f, ok := expected[j.id()]; ok {
			wait = f.at.Sub(pl.now)
		}
		out.TotalWait += wait
		if by := j.e.Request.Deadline; !by.IsZero() && pl.now.Add(wait+j.seats[0].est.high).After(by) {
			out.Late++
		}
	}
	return out
}

// alternatives returns the plans worth considering, default first. A plan no worse in any respect and better in one
// becomes the default. The others each improve on it in some respect and give something up.
func (pl *planner) alternatives(ranked *variant, first []*job) []*variant {
	within := func(less func(a, b *job) int) []*job {
		order := slices.Clone(first)
		for lo := 0; lo < len(order); {
			hi := lo + 1
			for hi < len(order) && sameTier(order[lo], order[hi]) {
				hi++
			}
			slices.SortStableFunc(order[lo:hi], less)
			lo = hi
		}
		return order
	}
	work := func(j *job) float64 {
		return float64(j.need.share(pl.lanes[j.seats[0].lane].m.Host.Capacity)) * j.seats[0].est.expected.Seconds()
	}
	found := []*variant{
		ranked,
		// Smallest work first starts more of it.
		pl.variant(within(func(a, b *job) int { return cmp.Compare(work(a), work(b)) }), false),
		// Scarce devices first keeps them from idling behind ordinary work.
		pl.variant(within(func(a, b *job) int { return cmp.Compare(len(b.need.Devices), len(a.need.Devices)) }), false),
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
				o.Hosts = append(o.Hosts, HostBrief{Host: st.host, Free: pl.s.status(pl.p, m, pl.now).Free,
					MicrosPerHour: m.Host.MicrosPerHour, InterruptPPM: m.Host.InterruptPPM})
			}
		}
	}
	if !pl.now.Before(o.DecideBy) {
		return nil, false
	}
	for i, v := range options {
		o.Options = append(o.Options, pl.option(fmt.Sprintf("plan-%d", i+1), v, differs))
	}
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

func (pl *planner) contender(j *job) Contender {
	q, est := j.e.Request, j.seats[0].est
	return Contender{
		Request:  q.ID,
		Design:   q.Design,
		Title:    q.Title,
		Priority: j.priority,
		Waited:   j.waited,
		Deadline: q.Deadline,
		Need:     j.need,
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
			host := v.plan.starts[next-1].seat.host
			out.Start = append(out.Start, Placement{Request: j.id(), Host: host})
			does = append(does, fmt.Sprintf("start %s on %s", j.id(), host))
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
			e, m := s.Queue[p.Request], s.Hosts[p.Host]
			if e == nil || m == nil {
				return nil, fmt.Errorf("%w: %s on %s", ErrStale, p.Request, p.Host)
			}
			if reasons := s.refusals(l.policy, m, e.Request, s.demand(e.Request), now); len(reasons) > 0 {
				return nil, fmt.Errorf("%w: %s can no longer start on %s: %s %s",
					ErrStale, p.Request, p.Host, reasons[0].Code, reasons[0].Detail)
			}
			r := s.admit(l.policy, e, m, now, why).Reservation
			admitted = append(admitted, r)
			done.Tickets = append(done.Tickets, r.Ticket)
		}
		s.decline(o, option, l.policy, now, why)
		s.Offer, s.Choice = nil, &done
		s.Epoch++
		return admitted, nil
	})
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
		e.Declined, e.DeclinedUntil, e.DeclinedWhy = nil, until, why
		for _, other := range o.Options {
			for _, st := range other.Start {
				if st.Request == id && !slices.Contains(e.Declined, st.Host) {
					e.Declined = append(e.Declined, st.Host)
				}
			}
		}
	}
}
