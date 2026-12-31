package fleet

import (
	"fmt"
	"math"
	"slices"
	"time"
)

// Eligibility is decided here and nowhere else. The planner, admission, choices and launch all use these rules.

// unfit lists what no passage of time can fix: enrollment, budget and the request itself.
func (s *state) unfit(m *member, q Request, need Resources, now time.Time) []Reason {
	h := m.Host
	var out []Reason
	add := func(code ReasonCode, format string, args ...any) {
		out = append(out, Reason{Code: code, Host: h.ID, Detail: fmt.Sprintf(format, args...)})
	}
	s.checkMembership(h, q, add)
	if q.Platform != h.Platform {
		add(ReasonPlatform, "needs %s, host is %s", q.Platform, h.Platform)
	}
	if r := m.Owner.ProjectReason(q.Project); r != nil {
		r.Host = h.ID
		out = append(out, *r)
	}
	if !allowedHost(q.Hosts, h.ID) {
		add(ReasonPinned, "restricted to %v", q.Hosts)
	}
	if lacks := missingFrom(h.Trust, q.Trust); len(lacks) > 0 {
		add(ReasonTrust, "not trusted for %v", lacks)
	}
	if lacks := missingFrom(h.Capabilities, q.Capabilities); len(lacks) > 0 {
		add(ReasonCapability, "lacks %v", lacks)
	}
	if q.Isolation != "" && !slices.Contains(h.Isolation, q.Isolation) {
		add(ReasonIsolation, "does not offer %s", q.Isolation)
	}
	if h.SetupOnly && q.Need.Storage > 0 {
		add(ReasonTooLarge, "host offers only workspace setup storage")
	}
	if short := need.shortfall(h.Capacity.minus(h.Protected)); short != "" {
		add(ReasonTooLarge, "%s at most", short)
	}
	if q.NonRepeatable && h.InterruptPPM > 0 {
		add(ReasonInterruptible, "work that cannot repeat needs a host that is not interrupted")
	}
	if detail := s.lifetime(h, q, now); detail != "" {
		add(ReasonLifetime, "%s", detail)
	}
	return append(out, s.unaffordable(m, q, need)...)
}

// The worker enforces an absolute deadline from launch, including transfer.
// Rechecking before a probe must neither extend nor restart that limit.
func (s *state) lifetime(h Host, q Request, now time.Time) string {
	deadline := now.Add(q.Limit)
	if r := s.Live[q.ID]; r != nil && r.Phase == Launched && r.Host == h.ID {
		deadline = r.LaunchedAt.Add(q.Limit)
		if !now.Before(deadline) {
			return "launch deadline has passed"
		}
	}
	if end := deadline.Add(q.Cleanup); !h.ExpiresAt.IsZero() && end.After(h.ExpiresAt) {
		// The queue stores this reason. A hypothetical launch time changes every round.
		return fmt.Sprintf(
			"needs %s from launch plus %s for cleanup, membership ends %s",
			q.Limit, q.Cleanup,
			h.ExpiresAt.Format(time.RFC3339),
		)
	}
	return ""
}

func allowedHost(hosts []string, id string) bool {
	return len(hosts) == 0 || slices.Contains(hosts, id)
}

func missingFrom(have, want []string) []string {
	var lacks []string
	for _, w := range want {
		if !slices.Contains(have, w) {
			lacks = append(lacks, w)
		}
	}
	return lacks
}

// ceiling is the most a request can cost on a host.
func ceiling(h Host, q Request, need Resources) int64 {
	if q.Cleanup > time.Duration(math.MaxInt64)-q.Limit {
		return math.MaxInt64
	}
	return price(rate(h, need, q.Quiet), q.Limit+q.Cleanup)
}

// unaffordable reports limits that settled spending alone already exceeds.
func (s *state) unaffordable(m *member, q Request, need Resources) []Reason {
	h := m.Host
	if h.MicrosPerHour == 0 {
		return nil
	}
	cost := ceiling(h, q, need)
	refuse := func(format string, args ...any) []Reason {
		return []Reason{{Code: ReasonBudget, Host: h.ID, Detail: fmt.Sprintf(format, args...)}}
	}
	if a, ok := s.ProjectLimits[q.Project]; ok && !a.Lifted && cost > a.Total-a.Spent {
		return refuse("may cost %d micros, owner project limit has %d", cost, max(a.Total-a.Spent, 0))
	}
	b := s.Budgets[q.Budget]
	switch {
	case cost == math.MaxInt64 || cost <= 0:
		return refuse("price outside accounting range")
	case b == nil:
		return refuse("priced host, and budget %q does not exist", q.Budget)
	case q.MaxMicros > 0 && cost > q.MaxMicros:
		return refuse("may cost %d micros, request allows %d", cost, q.MaxMicros)
	case cost > b.Limit-b.Spent:
		return refuse("may cost %d micros, budget %s has %d", cost, q.Budget, b.Limit-b.Spent)
	case h.BudgetMicros > 0 && cost > h.BudgetMicros-s.Spent[h.account()]:
		short := refuse("may cost %d micros, host budget has %d", cost, h.BudgetMicros-s.Spent[h.account()])
		short[0].Code = ReasonHostBudget
		return short
	}
	return nil
}

// unready lists what the next observation, decision or settlement can fix. It leaves out the request's own reservation.
func (s *state) unready(p Policy, m *member, q Request, need Resources, now time.Time) []Reason {
	h := m.Host
	var out []Reason
	add := func(code ReasonCode, detail string) {
		out = append(out, Reason{Code: code, Host: h.ID, Detail: detail})
	}
	switch {
	case m.Boot == "":
		add(ReasonUnobserved, "no current observation")
	case !m.fresh(p, now):
		add(ReasonStale, "last observed "+m.SeenAt.Format(time.RFC3339))
	}
	if now.Before(m.Owner.ReservedUntil) {
		out = append(out, m.reservedReason())
	}
	if m.Draining {
		add(ReasonDraining, "accepts no new work")
	}
	if q.Quiet && m.noisy(p) {
		add(ReasonNoise, fmt.Sprintf("unmanaged work uses %s CPU", cpus(m.Unmanaged.MilliCPU)))
	}
	if h.MicrosPerHour > 0 && len(s.unaffordable(m, q, need)) == 0 {
		cost := ceiling(h, q, need)
		inBudget, onHost := s.committed(q)
		b := s.Budgets[q.Budget]
		left, limited := s.projectRemaining(q.Project, q.ID)
		switch {
		case limited && cost > left:
			a := s.ProjectLimits[q.Project]
			add(ReasonCommitted, s.commitmentDetail(cost, a.Total-a.Spent-left, "project limit", func(r *holding) bool {
				return r.Request.Project == q.Project
			}))
		case cost > b.Limit-b.Spent-inBudget:
			add(ReasonCommitted, s.commitmentDetail(cost, inBudget, "budget "+q.Budget, func(r *holding) bool {
				return r.Request.Budget == q.Budget
			}))
		case h.BudgetMicros > 0 && cost > h.BudgetMicros-s.Spent[h.account()]-onHost[h.account()]:
			add(ReasonCommitted, s.commitmentDetail(cost, onHost[h.account()], "host budget", func(r *holding) bool {
				return r.account() == h.account()
			}))
		}
	}
	return out
}

func (s *state) commitmentDetail(cost, committed int64, scope string, applies func(*holding) bool) string {
	detail := fmt.Sprintf("may cost %d micros, %s already has %d micros committed", cost, scope, committed)
	var awaiting int64
	for _, r := range s.Unanswered {
		if applies(r) {
			awaiting = addCost(awaiting, r.CeilingMicros)
		}
	}
	if awaiting > 0 {
		detail += fmt.Sprintf(", including %d held for unanswered dispatches", awaiting)
	}
	return detail
}

// committed sums the ceilings of live reservations, other than q's own, against q's budget and each host.
func (s *state) committed(q Request) (inBudget int64, onHost map[string]int64) {
	onHost = map[string]int64{}
	for id, r := range s.Live {
		if id == q.ID {
			continue
		}
		onHost[r.account()] = addCost(onHost[r.account()], r.CeilingMicros)
		if r.Request.Budget == q.Budget {
			inBudget = addCost(inBudget, r.CeilingMicros)
		}
	}
	for _, r := range s.Unanswered {
		onHost[r.account()] = addCost(onHost[r.account()], r.CeilingMicros)
		if r.Request.Budget == q.Budget {
			inBudget = addCost(inBudget, r.CeilingMicros)
		}
	}
	return inBudget, onHost
}

type occupancy struct {
	count int
	quiet *Request
}

func (o *occupancy) add(q *Request) {
	o.count++
	if q.Quiet {
		o.quiet = q
	}
}

// crowded lists conflicts with other reservations on the host.
func (s *state) crowded(m *member, q Request, need Resources) []Reason {
	free := m.open()
	var others occupancy
	for _, r := range s.liveOn(m.Host.ID) {
		if r.Request.ID == q.ID {
			continue
		}
		others.add(&r.Request)
		free = free.minus(r.takes())
	}
	return others.conflicts(m.Host, q, need, free)
}

func (o *occupancy) conflicts(h Host, q Request, need, free Resources) []Reason {
	var out []Reason
	add := func(code ReasonCode, detail string) {
		out = append(out, Reason{Code: code, Host: h.ID, Detail: detail})
	}
	switch {
	case o.quiet != nil:
		add(ReasonQuiet, "host is reserved quiet for "+o.quiet.ID)
	case q.Quiet && o.count > 0:
		add(ReasonQuiet, fmt.Sprintf("needs the whole host, which holds %d reservations", o.count))
	}
	if h.Slots > 0 && o.count >= h.Slots {
		add(ReasonSlots, fmt.Sprintf("all %d slots are in use", h.Slots))
	}
	if short := need.shortfall(free); short != "" {
		add(ReasonCapacity, short)
	}
	return out
}

// refusals is the complete check for starting q on a host now. Empty means it may start.
func (s *state) refusals(p Policy, m *member, q Request, need Resources, now time.Time) []Reason {
	if s.PlacementOff {
		return []Reason{{Code: ReasonPlacementOff, Detail: "new placement is disabled"}}
	}
	out := append(s.unfit(m, q, need, now), s.unready(p, m, q, need, now)...)
	// A reservation commits both a ceiling and the rate used at settlement.
	// Requeue it if re-enrollment changed either, even if both prices fit.
	if r := s.Live[q.ID]; r != nil && (r.Phase == Reserved || r.Phase == Launched) && r.Host == m.Host.ID &&
		(r.Pool != m.Host.Pool || r.Rate != rate(m.Host, need, q.Quiet) || r.CeilingMicros != ceiling(m.Host, q, need)) {
		out = append(
			out,
			Reason{Code: ReasonBudget, Host: m.Host.ID, Detail: "reservation price changed; reserve again"},
		)
	}
	return append(out, s.crowded(m, q, need)...)
}

// admit moves a queued request into a new reservation. The caller has checked refusals.
func (s *state) admit(p Policy, e *entry, m *member, now time.Time, why string) *holding {
	need := s.demand(e.Request, m)
	if m.Owner.Light {
		why += ". Using a host preferred for light work because it fits this plan"
	}
	s.Fence++
	s.Epoch++
	r := &holding{
		Reservation: Reservation{
			Ticket: Ticket{Request: e.Request.ID, Fence: s.Fence}, Request: e.Request, Host: m.Host.ID, Boot: m.Boot,
			Phase: Reserved, Held: need, ReservedAt: now, LaunchBy: now.Add(p.LaunchWithin),
			CeilingMicros: ceiling(m.Host, e.Request, need), Outcome: OutcomeUnknown, Why: why,
		},
		Pool: m.Host.Pool, Rate: rate(m.Host, need, e.Request.Quiet), Entry: *e,
	}
	r.Entry.Request = Request{}
	r.Entry.Declined, r.Entry.DeclinedUntil, r.Entry.DeclinedWhy = nil, time.Time{}, ""
	s.Live[e.Request.ID] = r
	delete(s.Queue, e.Request.ID)
	if len(s.Queue) == 0 {
		s.LastTurn = nil
	} else {
		fill(&s.LastTurn)
		s.LastTurn[e.Request.Project] = s.Fence
	}
	return r
}

func (s *state) checkMembership(h Host, q Request, add func(ReasonCode, string, ...any)) {
	if rule, restricted := s.PrivateHosts[q.Project]; restricted && len(q.Trust) > 0 && !rule.Allows(h) {
		add(ReasonTrust, "%s", rule.reason())
	}

	if h.Unavailable {
		add(ReasonTrust, "waiting for verified machine inventory")
	}
	if h.ForProject != "" && h.ForProject != q.Project {
		add(ReasonProject, "machine enrolled only for %s", h.ForProject)
	}
	if h.SourceOnly && len(q.Trust) > 0 {
		add(ReasonTrust, "machine enrolled without private bindings")
	}
}
