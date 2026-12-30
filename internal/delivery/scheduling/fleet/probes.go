package fleet

import (
	"cmp"
	"slices"
)

// Probes indexes a single snapshot for sampling and deciding whether to
// wait for slow answers. Only Schedule can grant an admission.
type Probes struct {
	snap   Snapshot
	policy Policy
	live   map[string]occupancy
	pins   map[string][]*Queued
	other  []*Queued
}

// Probes groups single-host requests and live reservations by their only host.
func (l *Ledger) Probes(s Snapshot) *Probes {
	p := &Probes{snap: s, policy: l.policy, live: map[string]occupancy{}, pins: map[string][]*Queued{}}
	for i := range s.Live {
		r := &s.Live[i]
		o := p.live[r.Host]
		o.add(&r.Request)
		p.live[r.Host] = o
	}
	for i := range s.Queue {
		q := &s.Queue[i]
		if hosts := q.Request.Hosts; len(hosts) == 1 {
			p.pins[hosts[0]] = append(p.pins[hosts[0]], q)
		} else {
			p.other = append(p.other, q)
		}
	}
	return p
}

// Activity reports whether live work needs continued sampling and whether it needs quiet.
func (p *Probes) Activity(host string) (live, quiet bool) {
	o := p.live[host]
	return o.count > 0, o.quiet != nil
}

// Relevant reports whether a new sample could make the host a candidate.
func (p *Probes) Relevant(h HostStatus) bool {
	if !p.snap.accepting(h) {
		return false
	}
	fits := func(q *Queued) bool {
		_, ok := p.snap.probeFit(h, q.Request)
		return ok
	}
	return slices.ContainsFunc(p.pins[h.Host.ID], fits) || slices.ContainsFunc(p.other, fits)
}

// ReadyPin reports whether a request pinned here fits the current observation
// alongside the reservations still held. A new sample could change those
// conditions, so they must not prevent periodic sampling.
func (p *Probes) ReadyPin(h HostStatus) bool {
	pins := p.pins[h.Host.ID]
	if len(pins) == 0 || !h.Fresh || !p.snap.accepting(h) {
		return false
	}
	m := member{Host: h.Host, Unmanaged: h.Unmanaged}
	others := p.live[h.Host.ID]
	for _, queued := range pins {
		e := entry{Queued: *queued}
		if e.declines(h.Host.ID, p.snap.At) || e.Request.Quiet && m.noisy(p.policy) {
			continue
		}
		need, ok := p.snap.probeFit(h, e.Request)
		if ok && len(others.conflicts(h.Host, e.Request, need, h.Free)) == 0 {
			return true
		}
	}
	return false
}

func (s Snapshot) accepting(h HostStatus) bool {
	return !s.PlacementOff && !s.At.Before(h.Owner.ReservedUntil) && !h.Draining
}

// Relevant reports whether a new availability sample could make this member a candidate for queued work.
func (s Snapshot) Relevant(h HostStatus) bool {
	return s.accepting(h) && slices.ContainsFunc(s.Queue, func(q Queued) bool {
		_, ok := s.probeFit(h, q.Request)
		return ok
	})
}

// A sample cannot release a budget commitment, including an unanswered
// dispatch. Ledger snapshots sort budgets by ID, so only consult the account
// a priced host would charge, regardless of how many old accounts remain.
func (s Snapshot) probeFit(h HostStatus, q Request) (Resources, bool) {
	st := state{PrivateHosts: s.PrivateHosts}
	if h.Host.MicrosPerHour > 0 {
		if a, ok := s.ProjectLimits[q.Project]; ok && !a.Lifted {
			a.Spent = addCost(a.Spent, s.projectHeld[q.Project])
			st.ProjectLimits = map[string]ProjectLimit{q.Project: a}
		}
		st.Spent = map[string]int64{h.Host.account(): addCost(h.SpentMicros, h.CommittedMicros)}
		i, found := slices.BinarySearchFunc(s.Budgets, q.Budget, func(b BudgetStatus, id string) int {
			return cmp.Compare(b.ID, id)
		})
		if found {
			b := s.Budgets[i]
			st.Budgets = map[string]*budget{
				b.ID: {Limit: b.LimitMicros, Spent: addCost(b.SpentMicros, b.CommittedMicros)},
			}
		}
	}
	m := &member{Host: h.Host, Owner: h.Owner}
	need, measured := s.pinDemand[q.ID]
	if !measured {
		need = st.demand(q, m)
	}
	return need, len(st.unfit(m, q, need, s.At)) == 0
}
