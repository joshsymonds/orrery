package fleet

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"
)

func byFence(a, b Reservation) int { return cmp.Compare(a.Ticket.Fence, b.Ticket.Fence) }

func checkRequest(q Request) error {
	switch {
	case q.ID == "" || q.Project == "" || q.Platform == "":
		return fmt.Errorf("%w: a request needs an id, a project and a platform", ErrInvalid)
	case q.SetupStorage < 0 || !q.Need.valid() || q.Need.MilliCPU == 0 || q.Need.Memory == 0:
		return fmt.Errorf("%w: request %s must declare CPU and memory", ErrInvalid, q.ID)
	case q.Limit <= 0 || q.Expected < 0 || q.Cleanup < 0 || q.MaxMicros < 0:
		return fmt.Errorf("%w: request %s needs a time limit", ErrInvalid, q.ID)
	}
	for _, in := range q.Inputs {
		if in.Bytes < 0 {
			return fmt.Errorf("%w: input %s has negative size", ErrInvalid, in.Digest)
		}
	}
	return nil
}

// same reports whether two values have the same stored form.
func same(a, b any) bool {
	x, errX := json.Marshal(a)
	y, errY := json.Marshal(b)
	return errX == nil && errY == nil && string(x) == string(y)
}

// Enqueue adds a Request to the fleet's queue. A Request the ledger already holds, in any phase, is left alone. The
// same ID with different content is refused with ErrConflict. A zero Submitted becomes the current time.
func (l *Ledger) Enqueue(ctx context.Context, q Request) error {
	if err := checkRequest(q); err != nil {
		return err
	}
	return l.apply(ctx, func(s *state, now time.Time) error {
		known, ok, err := s.known(q.ID)
		if err != nil {
			return err
		}
		if ok {
			again := q
			if again.Submitted.IsZero() {
				again.Submitted = known.Submitted
			}
			if !same(known, again) {
				return fmt.Errorf("%w: request %s was enqueued with other content", ErrConflict, q.ID)
			}
			return nil
		}
		if q.Submitted.After(now.Add(clockSkew)) {
			return fmt.Errorf("%w: request %s was submitted in the future", ErrInvalid, q.ID)
		}
		added := q
		if added.Submitted.IsZero() {
			added.Submitted = now
		}
		s.Seq++
		s.Epoch++
		s.Queue[q.ID] = &entry{Queued: Queued{Request: added}, Seq: s.Seq, After: s.Fence}
		return nil
	})
}

func (s *state) known(id string) (Request, bool, error) {
	if e, ok := s.Queue[id]; ok {
		return e.originalRequest(), true, nil
	}
	if r, ok := s.Live[id]; ok {
		return r.originalRequest(), true, nil
	}
	r, ok, err := s.history(id)
	return r.originalRequest(), ok, err
}

// Withdraw removes a Request that has not launched. If it has, Withdraw returns the live reservation: stop the process,
// then Finish and Release it. It returns nil when nothing is left to stop.
func (l *Ledger) Withdraw(ctx context.Context, id string) (*Reservation, error) {
	return update(ctx, l, func(s *state, _ time.Time) (*Reservation, error) {
		var live *Reservation
		if r := s.Live[id]; r != nil && r.Phase == Reserved {
			delete(s.Live, id)
			s.Epoch++
		} else if r != nil {
			live = &r.Reservation
		}
		if s.Queue[id] != nil {
			delete(s.Queue, id)
			s.Epoch++
		}
		return live, nil
	})
}

// Launch rechecks every constraint and permits one start. boot is the boot the worker on that host reports. Dispatch
// only after it returns, and give the worker the Ticket and boot so it can reject a stale start. When the host is no
// longer eligible the error is an *IneligibleError and the Request is back in the queue.
func (l *Ledger) Launch(ctx context.Context, t Ticket, boot string) (Grant, error) {
	return l.LaunchFor(ctx, t, boot, "")
}

// Started records that setup is complete and execution has begun.
func (l *Ledger) Started(ctx context.Context, t Ticket) (Reservation, error) {
	return l.Acknowledge(ctx, t, time.Time{})
}

// Acknowledge counts a worker start once, including an acknowledgment recovered from a receipt.
func (l *Ledger) Acknowledge(ctx context.Context, t Ticket, at time.Time) (Reservation, error) {
	return update(ctx, l, func(s *state, now time.Time) (Reservation, error) {
		r, err := s.find(t)
		if err != nil && !at.IsZero() {
			return s.resolveDispatch(t, at)
		}
		if err != nil {
			return Reservation{}, err
		}
		switch r.Phase {
		case Reserved:
			return Reservation{}, fmt.Errorf("%w: %s has not launched", ErrInvalid, t.Request)
		case Launched:
			if !at.IsZero() && at.Before(now) {
				now = later(at, r.LaunchedAt)
			}
			r.Phase, r.StartedAt = Running, now
			s.Totals.Launches++
			s.Totals.QueueTime += now.Sub(r.Request.Submitted)
		case Running, Cleaning, Released, Interrupted:
		}
		return r.Reservation, nil
	})
}

func checkReceipt(c Receipt) error {
	switch c.Outcome {
	case OutcomeSucceeded, OutcomeFailed, OutcomeStopped, OutcomeUnknown:
	default:
		return fmt.Errorf("%w: outcome %q", ErrInvalid, c.Outcome)
	}
	if c.At.IsZero() || c.Setup < 0 || c.Runtime < 0 || c.CPUTime < 0 || c.TransferBytes < 0 || !c.Peak.valid() {
		return fmt.Errorf("%w: receipt of %s needs a time and real measurements", ErrInvalid, c.Ticket.Request)
	}
	return nil
}

// Finish records the terminal receipt of a launched execution. The capacity stays held until Release. Repeating a
// receipt changes nothing, a different receipt for the same launch is refused with ErrConflict, and a receipt for work
// that was already declared lost is refused with ErrFenced. Use OutcomeUnknown when no worker can say what happened.
func (l *Ledger) Finish(ctx context.Context, c Receipt) (Reservation, error) {
	if err := checkReceipt(c); err != nil {
		return Reservation{}, err
	}
	return update(ctx, l, func(s *state, now time.Time) (Reservation, error) {
		done, ended, err := s.settled(c.Ticket)
		if err != nil {
			return Reservation{}, err
		}
		if ended && done.Receipt != nil {
			return done, repeated(done, c)
		}
		r, err := s.find(c.Ticket)
		if err != nil {
			return Reservation{}, err
		}
		switch {
		case r.Phase == Reserved:
			return Reservation{}, fmt.Errorf("%w: %s has not launched", ErrInvalid, c.Ticket.Request)
		case r.Phase == Cleaning:
			return r.Reservation, repeated(r.Reservation, c)
		case r.Boot != c.Boot:
			return Reservation{}, fmt.Errorf("%w: receipt from another boot", ErrFenced)
		}
		r.Phase, r.Outcome, r.Receipt = Cleaning, c.Outcome, &c
		r.FinishedAt = later(c.At, r.LaunchedAt)
		if r.FinishedAt.After(now) {
			r.FinishedAt = now
		}
		r.Peak = r.Peak.most(c.Peak)
		if r.Request.Quiet {
			r.watch(l.policy, later(s.Hosts[r.Host].SeenAt, r.LaunchedAt), r.FinishedAt)
			if c.FinalSampleLost && r.Interference == nil {
				r.Interference = &Interference{Detail: "Host rebooted before the final quiet observation"}
			}
		}
		return r.Reservation, nil
	})
}

func repeated(r Reservation, c Receipt) error {
	if !same(r.Receipt, c) {
		return fmt.Errorf("%w: %s already has another receipt", ErrConflict, c.Ticket.Request)
	}
	return nil
}

// Release returns the capacity of a finished execution. Call it only when its processes and workspace are verified
// gone. Repeating it changes nothing.
func (l *Ledger) Release(ctx context.Context, t Ticket) (Reservation, error) {
	return update(ctx, l, func(s *state, now time.Time) (Reservation, error) {
		if done, ended, err := s.settled(t); ended || err != nil {
			return done, err
		}
		r, err := s.find(t)
		if err != nil {
			return Reservation{}, err
		}
		if r.Phase != Cleaning {
			return Reservation{}, fmt.Errorf("%w: %s has no terminal receipt", ErrInvalid, t.Request)
		}
		return s.settle(r, Released, now)
	})
}

// Prune forgets executions settled before a time and returns how many. Totals and budgets keep them. A forgotten ID can
// be enqueued again, so prune only what the caller will never submit again.
func (l *Ledger) Prune(ctx context.Context, before time.Time) (int, error) {
	return l.prune(ctx, before, nil)
}

// PruneClosed limits Prune to accounts the caller has finished recording.
func (l *Ledger) PruneClosed(ctx context.Context, before time.Time, closed map[string]bool) (int, error) {
	if len(closed) == 0 {
		return 0, nil
	}
	return l.prune(ctx, before, closed)
}

func (l *Ledger) prune(ctx context.Context, before time.Time, closed map[string]bool) (int, error) {
	return update(ctx, l, func(s *state, _ time.Time) (int, error) {
		n := 0
		for id := range s.Settled {
			if s.Unanswered[id] != nil || closed != nil && !closed[id] {
				continue
			}
			r, _, err := s.history(id)
			if err != nil {
				return 0, err
			}
			if r.ReleasedAt.Before(before) {
				delete(s.editHistory(), id)
				n++
			}
		}
		return n, nil
	})
}

// Snapshot reads the ledger without changing it. Reservations are in admission order and the queue in arrival order.
func (l *Ledger) Snapshot(ctx context.Context) (Snapshot, error) {
	return l.snapshot(ctx, true, nil)
}

// Active reads a Snapshot without settled accounts.
func (l *Ledger) Active(ctx context.Context) (Snapshot, error) {
	return l.snapshot(ctx, false, nil)
}

// Pending includes only settled accounts still needing closure. It removes
// pruned IDs from the caller's closed set.
func (l *Ledger) Pending(ctx context.Context, closed map[string]bool) (Snapshot, error) {
	return l.snapshot(ctx, true, closed)
}

func (l *Ledger) snapshot(ctx context.Context, history bool, closed map[string]bool) (Snapshot, error) {
	l.mu.Lock()
	rec, err := l.load(ctx)
	l.mu.Unlock()
	if err != nil {
		return Snapshot{}, err
	}
	s, err := rec.state()
	if err != nil {
		return Snapshot{}, err
	}
	now := l.now()
	out := Snapshot{
		PrivateHosts:  s.PrivateHosts,
		ProjectLimits: s.ProjectLimits,
		Version:       rec.version,
		Epoch:         s.Epoch,
		At:            now,
		PlacementOff:  s.PlacementOff,
		Offer:         s.Offer,
		Totals:        s.Totals,
	}
	for _, id := range s.hostIDs() {
		if until := s.Hosts[id].Owner.ReservedUntil; !until.IsZero() &&
			(out.PolicyDeadline.IsZero() || until.Before(out.PolicyDeadline)) {
			out.PolicyDeadline = until
		}
		out.Hosts = append(out.Hosts, s.status(l.policy, s.Hosts[id], now))
	}
	s.snapshotHolds(&out)
	if history {
		if out.Settled, err = s.pending(closed); err != nil {
			return Snapshot{}, err
		}
		for id := range closed {
			if _, ok := s.Settled[id]; !ok {
				delete(closed, id)
			}
		}
	}
	slices.SortFunc(out.Live, byFence)
	s.snapshotQueue(&out)
	for id, b := range s.Budgets {
		committed, _ := s.committed(Request{Budget: id})
		out.Budgets = append(out.Budgets,
			BudgetStatus{ID: id, LimitMicros: b.Limit, CommittedMicros: committed, SpentMicros: b.Spent})
	}
	slices.SortFunc(out.Budgets, func(a, b BudgetStatus) int { return cmp.Compare(a.ID, b.ID) })
	return out, nil
}

// Compute demand for measured pins once while the sample and host indexes
// are available. Probes need neither settled accounts nor another ledger read.
func (s *state) snapshotQueue(out *Snapshot) {
	waiting := make([]*entry, 0, len(s.Queue))
	for _, e := range s.Queue {
		waiting = append(waiting, e)
	}
	slices.SortFunc(waiting, func(a, b *entry) int { return cmp.Compare(a.Seq, b.Seq) })
	for _, e := range waiting {
		out.Queue = append(out.Queue, e.Queued)
		q := &e.Request
		if len(q.Hosts) != 1 || len(s.Samples[q.Workload]) == 0 {
			continue
		}
		if m := s.Hosts[q.Hosts[0]]; m != nil {
			fill(&out.pinDemand)
			out.pinDemand[q.ID] = s.demand(*q, m)
		}
	}
}

// HostChangeDelay returns how long until membership or sample freshness
// changes without a new observation, or zero if neither will change.
func (l *Ledger) HostChangeDelay(s Snapshot) time.Duration {
	var next time.Time
	consider := func(at time.Time) {
		if at.After(s.At) && (next.IsZero() || at.Before(next)) {
			next = at
		}
	}
	for _, h := range s.Hosts {
		consider(h.Host.ExpiresAt)
		if h.Fresh {
			// A sample is still fresh at exactly FreshFor.
			consider(h.SeenAt.Add(l.policy.FreshFor).Add(time.Nanosecond))
		}
	}
	if next.IsZero() {
		return 0
	}
	// A transition since the snapshot needs an immediate wake.
	return max(next.Sub(l.now()), time.Nanosecond)
}

func (s *state) status(p Policy, m *member, now time.Time) HostStatus {
	st := HostStatus{
		Owner: m.Owner,
		Host:  m.Host, Boot: m.Boot, SeenAt: m.SeenAt, Fresh: m.fresh(p, now), Draining: m.Draining, DrainBy: m.DrainBy,
		Unmanaged: m.Unmanaged, SpentMicros: s.Spent[m.Host.account()],
	}
	if !now.Before(st.Owner.ReservedUntil) {
		st.Owner.ReservedUntil = time.Time{}
	}
	live := s.liveOn(m.Host.ID)
	for _, r := range live {
		st.Held = st.Held.plus(r.charge())
		st.OverrunMilliCPU += r.Overrun
	}
	for _, r := range s.Live {
		if r.account() == m.Host.account() {
			st.CommittedMicros = addCost(st.CommittedMicros, r.CeilingMicros)
		}
	}
	for _, r := range s.Unanswered {
		if r.account() == m.Host.account() {
			st.CommittedMicros = addCost(st.CommittedMicros, r.CeilingMicros)
		}
	}
	st.Free = s.free(m)
	st.Drained = m.Draining && len(live) == 0
	return st
}

// CheckStart revalidates a dispatch after transfer, before the first worker probe.
func (l *Ledger) CheckStart(ctx context.Context, t Ticket) error {
	return l.apply(ctx, func(s *state, now time.Time) error {
		r, err := s.find(t)
		if err != nil {
			return err
		}
		if r.Phase != Launched || s.Hosts[r.Host].Boot != r.Boot {
			return ErrFenced
		}
		if reasons := s.refusals(l.policy, s.Hosts[r.Host], r.Request, r.Held, now); len(reasons) > 0 {
			return &IneligibleError{Ticket: t, Reasons: reasons}
		}
		return nil
	})
}

// ConfirmUnstarted releases an interrupted dispatch's hold after its node
// has fenced the command and verified it did not accept a launch.
func (l *Ledger) ConfirmUnstarted(ctx context.Context, t Ticket) error {
	return l.apply(ctx, func(s *state, _ time.Time) error {
		_, err := s.resolveDispatch(t, time.Time{})
		return err
	})
}

func (s *state) resolveDispatch(t Ticket, at time.Time) (Reservation, error) {
	r, ok, err := s.settled(t)
	if err != nil {
		return Reservation{}, err
	}
	if !ok || r.Phase != Interrupted {
		return Reservation{}, ErrFenced
	}
	held := s.Unanswered[t.Request]
	if held == nil {
		return r, nil
	}
	if !at.IsZero() {
		r.StartedAt = later(r.LaunchedAt, at)
		r.CostMicros = held.cost(r.StartedAt, r.ReleasedAt)
		s.Totals.Launches++
		s.Totals.QueueTime += r.StartedAt.Sub(r.Request.Submitted)
		s.Totals.CostMicros = addCost(s.Totals.CostMicros, r.CostMicros)
		s.chargeHost(held, r.CostMicros)
		if b := s.Budgets[r.Request.Budget]; b != nil {
			b.Spent = addCost(b.Spent, r.CostMicros)
		}
		data, failure := json.Marshal(r)
		if failure != nil {
			return Reservation{}, fmt.Errorf("encode recovered launch: %w", failure)
		}
		s.editHistory()[t.Request] = data
	}
	delete(s.Unanswered, t.Request)
	s.Epoch++
	return r, nil
}

func (s *state) snapshotHolds(out *Snapshot) {
	hold := func(r *holding) {
		id := r.Request.Project
		if _, ok := s.ProjectLimits[id]; ok && r.CeilingMicros > 0 {
			fill(&out.projectHeld)
			out.projectHeld[id] = addCost(out.projectHeld[id], r.CeilingMicros)
		}
	}
	for _, r := range s.Live {
		out.Live = append(out.Live, r.Reservation)
		hold(r)
	}
	for _, r := range s.Unanswered {
		hold(r)
	}
}
