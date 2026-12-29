package fleet

import (
	"context"
	"fmt"
	"slices"
	"time"
)

// reasonsKept bounds the refusals listed for one request.
const reasonsKept = 16

// Schedule plans the whole queue against current capacity and admits what should start now, in one atomic step. Run it
// after every operation or observation that could matter, and at NextWake. It is cheap to repeat: with nothing changed
// it admits nothing and stores nothing. The admissions still to be dispatched are the Snapshot's Live reservations in
// the Reserved phase, which also cover those of a controller that stopped before dispatching.
func (l *Ledger) Schedule(ctx context.Context) (Round, error) {
	return update(ctx, l, func(s *state, now time.Time) (Round, error) {
		expired := s.expirePolicies(now)
		s.expire(now)
		pl := newPlanner(s, l.policy, now)
		round := Round{At: now, PolicyExpired: expired}
		var starts []start
		var why string
		if s.Offer != nil && (s.Offer.Epoch != s.Epoch || !now.Before(s.Offer.DecideBy)) {
			s.Offer = nil
		}
		if s.Offer == nil {
			starts, why = pl.decide()
		} else {
			pl.settleBeside(s.Offer)
		}
		for _, st := range starts {
			// The planner uses the same rules. This check is what makes an overbooked admission impossible.
			if m := s.Hosts[st.seat.host]; len(s.refusals(l.policy, m, st.job.e.Request, st.seat.need, now)) == 0 {
				st.job.e.BackfillByHost = nil
				h := s.admit(l.policy, st.job.e, m, now, why)
				s.recordPlacement(st.placement(), h)
				h.BackfillUntil = st.until
				round.Admitted = append(round.Admitted, h.Reservation)
			}
		}
		if s.Offer != nil {
			s.Offer.Epoch = s.Epoch
			round.Offer = s.Offer
		}
		pl.explain(&round)
		round.Epoch, round.Truncated = s.Epoch, pl.truncated
		round.NextWake = pl.nextWake(&round)
		return round, nil
	})
}

// expire returns admissions that no controller launched in time to the queue.
func (s *state) expire(now time.Time) {
	for _, id := range s.hostIDs() {
		for _, r := range s.liveOn(id) {
			if r.Phase == Reserved && !now.Before(r.LaunchBy) {
				s.void(r, Reason{Code: ReasonLaunchBy, Host: id, Detail: "admission was not used in time"})
			}
		}
	}
}

// settleBeside restores the timeline of a round whose offer is still open: nothing has changed since, so nothing more
// can start.
func (pl *planner) settleBeside(o *Offer) {
	first, _ := pl.contested()
	for _, j := range first {
		if !slices.ContainsFunc(o.Contenders, func(c Contender) bool { return c.Request == j.id() }) {
			pl.hold(j)
		}
	}
}

// explain describes every request in rank order, after admission.
func (pl *planner) explain(round *Round) {
	admitted := map[string]Reservation{}
	for _, r := range round.Admitted {
		admitted[r.Request.ID] = r
	}
	offered := func(id string) bool {
		return round.Offer != nil &&
			slices.ContainsFunc(round.Offer.Contenders, func(c Contender) bool { return c.Request == id })
	}
	var waiting []*job
	for _, j := range pl.jobs {
		if _, ok := admitted[j.id()]; !ok && len(j.seats) > 0 {
			waiting = append(waiting, j)
		}
	}
	expected := pl.forecast(waiting)
	for _, j := range pl.jobs {
		d := Decision{Request: j.id(), Waited: j.waited, Aged: j.aged}
		q := j.e.Request
		if r, ok := admitted[j.id()]; ok {
			d.Action, d.Host, d.Fence = ActionStart, r.Host, r.Ticket.Fence
			i := slices.IndexFunc(j.seats, func(st seat) bool { return st.host == r.Host })
			d.Late = i >= 0 && j.seats[i].late
			round.Decisions = append(round.Decisions, d)
			continue
		}
		d.Action = ActionWait
		if j.blocked {
			d.Action = ActionBlocked
		} else if offered(j.id()) {
			d.Action = ActionOffered
		}
		d.Reasons = pl.reasons(j)
		j.e.LastAction, j.e.LastReasons = d.Action, d.Reasons
		if len(j.seats) > 0 {
			d.Late = j.seats[0].late
		}
		if f, ok := expected[j.id()]; ok {
			d.Earliest, d.EarliestHost = f.at, f.host
			d.Late = !q.Deadline.IsZero() && f.at.Add(f.high).After(q.Deadline)
		}
		round.Decisions = append(round.Decisions, d)
	}
}

// reasons says why a request is not on each host.
func (pl *planner) reasons(j *job) []Reason {
	if pl.s.PlacementOff {
		return []Reason{{Code: ReasonPlacementOff, Detail: "new placement is disabled"}}
	}
	if len(pl.lanes) == 0 {
		return []Reason{{Code: ReasonUnobserved, Detail: "no hosts are enrolled"}}
	}
	var out []Reason
	for _, ln := range pl.lanes {
		h := ln.m.Host.ID
		need := pl.s.demand(j.e.Request, ln.m)
		out = append(out, pl.s.refusals(pl.p, ln.m, j.e.Request, need, pl.now)...)
		if r := pl.s.Live[j.e.WaitingFor.Request]; r != nil && r.Ticket == j.e.WaitingFor && r.Host == h {
			out = append(out, Reason{Code: ReasonHeld, Host: h, Detail: r.Why})
		}
		if j.e.declines(h, pl.now) {
			out = append(out, Reason{Code: ReasonDeclined, Host: h, Detail: j.e.DeclinedWhy})
		}
		if by, at := pl.heldFrom(j, ln, need); by != "" {
			out = append(out, Reason{Code: ReasonHeld, Host: h,
				Detail: fmt.Sprintf("would delay %s, expected to start %s", by, at.Format(time.RFC3339))})
		}
	}
	if len(out) <= reasonsKept {
		return out
	}
	return pl.summarizeReasons(j, out)
}

// summarizeReasons favors hosts that could run the request without changing enrollment,
// budget or the request itself. Within each group show one blocker per host before extras.
func (pl *planner) summarizeReasons(j *job, reasons []Reason) []Reason {
	type group struct {
		first, extra []Reason
	}
	var suitable, other, unpinned group
	var current *group
	for i, r := range reasons {
		if i == 0 || reasons[i-1].Host != r.Host {
			current = &other
			m := pl.s.Hosts[r.Host]
			if !allowedHost(j.e.Request.Hosts, r.Host) {
				current = &unpinned
			} else if !j.blocked && len(pl.s.unfit(m, j.e.Request, pl.s.demand(j.e.Request, m), pl.now)) == 0 {
				current = &suitable
			}
			current.first = append(current.first, r)
		} else {
			current.extra = append(current.extra, r)
		}
	}
	out := make([]Reason, 0, reasonsKept)
	for _, batch := range [][]Reason{suitable.first, suitable.extra, other.first, other.extra, unpinned.first, unpinned.extra} {
		out = append(out, batch[:min(len(batch), reasonsKept-1-len(out))]...)
	}
	return append(out, Reason{Code: "omitted", Detail: fmt.Sprintf("%d more reasons", len(reasons)-len(out))})
}

// nextWake is the first future time at which the result can change without an event.
func (pl *planner) nextWake(round *Round) time.Time {
	var next time.Time
	consider := func(at time.Time) {
		if at.After(pl.now) && (next.IsZero() || at.Before(next)) {
			next = at
		}
	}
	for _, m := range pl.s.Hosts {
		consider(m.Owner.ReservedUntil)
	}
	for _, r := range pl.s.Live {
		if r.Phase == Reserved {
			consider(r.LaunchBy)
		}
	}
	if round.Offer != nil {
		consider(round.Offer.DecideBy)
	}
	for _, j := range pl.jobs {
		if pl.s.Queue[j.id()] != nil {
			for _, at := range pl.turnsAt(j) {
				consider(at)
			}
		}
	}
	return next
}

// turnsAt lists when waiting alone changes how a request is ranked or where it may go.
func (pl *planner) turnsAt(j *job) []time.Time {
	times := []time.Time{j.e.DeclinedUntil}
	if len(j.seats) == 0 {
		return times
	}
	q := j.e.Request
	if !j.aged {
		times = append(times, q.Submitted.Add(pl.p.StarveAfter))
		if step := pl.p.AgeStep; step > 0 {
			times = append(times, pl.now.Add(step-j.waited%step))
		}
	}
	if !q.Deadline.IsZero() {
		times = append(times, q.Deadline.Add(-j.seats[0].est.high-pl.p.AgeStep))
	}
	return times
}

// Record the deciding rule before policy or visibility changes. A matching
// preference alone says nothing about whether it decided a placement.
func (st *start) placement() Placement {
	j := st.job
	p := Placement{Request: j.id(), Host: st.seat.host, Displaced: st.displaced}
	switch {
	case st.displaced != "":
		p.Why = fmt.Sprintf(". Owner preference for project %s on %s broke a tie", j.e.Request.Project, p.Host)
	case st.alternative:
		p.Why = fmt.Sprintf(
			". Owner preference for project %s favored %s among feasible placements",
			j.e.Request.Project,
			p.Host,
		)
	case !slices.ContainsFunc(j.seats, func(s seat) bool { return s.lane != st.seat.lane && s.available }):
		p.Why = ". " + p.Host + " was the only feasible host"
	}
	p.Why += j.projectRefusal
	return p
}

func (s *state) recordPlacement(p Placement, h *holding) {
	h.Why += p.Why
	if peer := s.Queue[p.Displaced]; peer != nil {
		peer.WaitingFor = h.Ticket
	}
}

// Replay has already charged all earlier starts and holds. Only an actual
// competitor for this seat can lose a tie here.
func (pl *planner) displacedPeer(st start, order []*job, chosen *plan) string {
	for i, peer := range order {
		if peer == nil || chosen != nil && chosen.started[i] || !sameTurn(st.job, peer) {
			continue
		}
		for _, s := range peer.seats {
			if s.lane == st.seat.lane && !s.preferred && pl.open(peer, s) {
				return peer.id()
			}
		}
	}
	return ""
}
