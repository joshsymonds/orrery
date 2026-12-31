package fleet

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"time"
)

const (
	// clockSkew is how far ahead a host's clock may run.
	clockSkew = 5 * time.Second
	// materialPart is the fraction of a host's capacity by which unmanaged use must move to matter: one part in this.
	materialPart = 20
)

func checkHost(h Host) error {
	free := h.Capacity.minus(h.Protected)
	switch {
	case h.ID == "" || h.Platform == "":
		return fmt.Errorf("%w: a host needs an id and a platform", ErrInvalid)
	case !h.Capacity.valid() || !h.Protected.valid() || !free.valid() || free.MilliCPU == 0 || free.Memory == 0:
		return fmt.Errorf("%w: host %s needs CPU and memory capacity above its protected share", ErrInvalid, h.ID)
	case min(int64(h.Slots), h.BytesPerSecond, h.MicrosPerHour, h.BudgetMicros, h.InterruptPPM) < 0:
		return fmt.Errorf("%w: host %s has a negative limit", ErrInvalid, h.ID)
	case h.Transient && h.ExpiresAt.IsZero():
		return fmt.Errorf("%w: transient host %s needs an expiry", ErrInvalid, h.ID)
	case h.Transient && h.MicrosPerHour > 0 && h.BudgetMicros == 0:
		return fmt.Errorf("%w: transient priced host %s needs a budget", ErrInvalid, h.ID)
	}
	return nil
}

// SetHost enrolls a host or replaces its enrollment. Existing reservations keep running. Those not yet launched are
// checked against the new enrollment at launch.
func (l *Ledger) SetHost(ctx context.Context, h Host) error {
	if err := checkHost(h); err != nil {
		return err
	}
	return l.apply(ctx, func(s *state, _ time.Time) error {
		m := s.Hosts[h.ID]
		if m == nil {
			m = &member{Owner: OwnerPolicy{Revision: s.Epoch + 1}}
			s.Hosts[h.ID] = m
		}
		if !reflect.DeepEqual(m.Host, h) {
			// Storage use is relative to the capacity at measurement. Until
			// the next sample preserve contact, but promise no checkout space.
			if m.Host.Capacity.Storage != h.Capacity.Storage && !m.SeenAt.IsZero() {
				m.Unmanaged.Storage = h.Capacity.Storage
			}
			if m.Host.Membership != h.Membership {
				m.Owner.Revision = s.Epoch + 1
			}
			m.Host = h
			s.Epoch++
		}
		return nil
	})
}

// RemoveHost ends a membership. It is refused with ErrBusy while the host holds reservations: drain it, or report its
// loss with Interrupt. Removing an unknown host does nothing.
func (l *Ledger) RemoveHost(ctx context.Context, id string) error {
	return l.RemoveHosts(ctx, []string{id})
}

// RemoveHosts ends a machine type in one transaction, including when
// a racing admission prevents removal of the last instance.
func (l *Ledger) RemoveHosts(ctx context.Context, ids []string) error {
	return l.apply(ctx, func(s *state, _ time.Time) error {
		for _, id := range ids {
			if n := len(s.liveOn(id)); n > 0 {
				return fmt.Errorf("%w: %s holds %d", ErrBusy, id, n)
			}
			if s.Hosts[id] != nil {
				delete(s.Hosts, id)
				s.Epoch++
			}
		}
		return nil
	})
}

// Drain stops new work on a host and returns its unlaunched reservations to the queue. by is when the host goes away,
// or zero when that is not known. Launched work continues.
func (l *Ledger) Drain(ctx context.Context, id string, by time.Time) error {
	return l.apply(ctx, func(s *state, _ time.Time) error {
		m := s.Hosts[id]
		if m == nil {
			return fmt.Errorf("%w: host %s", ErrUnknown, id)
		}
		if !m.Draining || !m.DrainBy.Equal(by) {
			m.Draining, m.DrainBy = true, by
			s.Epoch++
		}
		for _, r := range s.liveOn(id) {
			if r.Phase == Reserved {
				s.void(r, Reason{Code: ReasonDraining, Host: id})
			}
		}
		return nil
	})
}

// Resume lets a draining host accept work again.
func (l *Ledger) Resume(ctx context.Context, id string) error {
	return l.apply(ctx, func(s *state, _ time.Time) error {
		m := s.Hosts[id]
		if m == nil {
			return fmt.Errorf("%w: host %s", ErrUnknown, id)
		}
		if m.Draining {
			m.Draining, m.DrainBy = false, time.Time{}
			s.Epoch++
		}
		return nil
	})
}

// SetBudget sets what may be spent in total against a named budget.
func (l *Ledger) SetBudget(ctx context.Context, id string, micros int64) error {
	if id == "" || micros < 0 {
		return fmt.Errorf("%w: budget %q of %d micros", ErrInvalid, id, micros)
	}
	return l.apply(ctx, func(s *state, _ time.Time) error {
		b := s.Budgets[id]
		if b == nil {
			b = &budget{}
			s.Budgets[id] = b
			s.Epoch++
		}
		if b.Limit != micros {
			b.Limit = micros
			s.Epoch++
		}
		return nil
	})
}

// SetPlacement enables or disables new starts. Launched work, history and the queue are unaffected.
func (l *Ledger) SetPlacement(ctx context.Context, on bool) error {
	return l.apply(ctx, func(s *state, _ time.Time) error {
		if s.PlacementOff == on {
			s.PlacementOff = !on
			s.Epoch++
		}
		return nil
	})
}

// Observe records a host's report. A new Boot proves that every process of the previous one is gone. It returns
// whether anything changed that could alter placement, in which case Schedule is due. Reports from a retired boot, or
// older than the last one, are refused with ErrStale.
func (l *Ledger) Observe(ctx context.Context, o Observation) (bool, error) {
	return update(ctx, l, func(s *state, now time.Time) (bool, error) {
		m := s.Hosts[o.Host]
		switch {
		case m == nil:
			return false, fmt.Errorf("%w: host %s", ErrUnknown, o.Host)
		case o.Boot == "" || o.At.IsZero() || o.At.After(now.Add(clockSkew)) || !o.Unmanaged.valid():
			return false, fmt.Errorf("%w: observation of %s needs a boot, a time that has passed and real use",
				ErrInvalid, o.Host)
		case slices.Contains(m.Retired, o.Boot) || o.At.Before(m.SeenAt):
			return false, fmt.Errorf("%w: observation of %s", ErrStale, o.Host)
		}
		before := s.Epoch
		if o.Boot != m.Boot {
			if err := s.retire(m, now); err != nil {
				return false, err
			}
			m.Boot, m.SeenAt = o.Boot, o.At
			s.Epoch++
		}
		s.absorb(l.policy, m, o, now)
		return s.Epoch != before, nil
	})
}

// absorb applies a report from the current boot.
func (s *state) absorb(p Policy, m *member, o Observation, now time.Time) {
	wasFresh, wasNoisy, wasFree := m.fresh(p, now), m.noisy(p), s.free(m)
	previous := m.SeenAt
	m.SeenAt, m.Unmanaged, m.Detail = o.At, o.Unmanaged, o.Detail
	cached := slices.Compact(slices.Sorted(slices.Values(o.Cached)))
	if wasFresh != m.fresh(p, now) || wasNoisy != m.noisy(p) || !slices.Equal(cached, m.Cached) {
		s.Epoch++
	}
	m.Cached = cached
	for _, r := range s.liveOn(m.Host.ID) {
		use := o.Usage[r.Ticket.Fence]
		r.Overrun = max(0, use.MilliCPU-r.Held.MilliCPU)
		if use.valid() {
			charged := r.charge()
			r.Peak = r.Peak.most(use)
			if !charged.equal(r.charge()) {
				s.Epoch++
			}
		}
		if r.Request.Quiet && (r.Phase == Launched || r.Phase == Running) {
			r.watch(p, later(previous, r.LaunchedAt), o.At)
			if m.noisy(p) || r.Held.Memory > m.open().Memory {
				r.disturb(m, o.At)
			}
		}
	}
	if m.moved(wasFree.minus(s.free(m))) {
		s.Epoch++
	}
}

// moved reports whether a change of free capacity is large enough to plan again. Smaller ones still bind admission.
func (m *member) moved(change Resources) bool {
	part := func(n, of int64) bool { return max(n, -n) > of/materialPart }
	return part(change.MilliCPU, m.Host.Capacity.MilliCPU) || part(change.Memory, m.Host.Capacity.Memory) ||
		part(change.Storage, m.Host.Capacity.Storage) || len(change.Devices) > 0
}

// watch records a stretch of a quiet run that nobody observed.
func (r *Reservation) watch(p Policy, from, to time.Time) {
	if gap := to.Sub(from); gap > p.FreshFor {
		if r.Interference == nil {
			r.Interference = &Interference{}
		}
		r.Interference.Unobserved += gap
	}
}

func (r *Reservation) disturb(m *member, at time.Time) {
	if r.Interference == nil {
		r.Interference = &Interference{}
	}
	i := r.Interference
	if i.Count > 0 && i.Last.Equal(at) {
		return
	}
	if i.Count == 0 {
		i.First = at
	}
	i.Count++
	i.Last = at
	i.Worst = i.Worst.most(m.Unmanaged)
	if m.Detail != "" {
		i.Detail = m.Detail
	}
}

// Interrupt records that a boot of a host is confirmed gone, such as after termination. Its launched work settles as
// Interrupted with an unknown outcome, and that work is returned. Whether to repeat it is the caller's decision. Loss
// of contact alone is not confirmation: capacity stays held. Repeating the call returns the same reservations.
func (l *Ledger) Interrupt(ctx context.Context, host, boot string) ([]Reservation, error) {
	return update(ctx, l, func(s *state, now time.Time) ([]Reservation, error) {
		m := s.Hosts[host]
		switch {
		case m == nil:
			return nil, fmt.Errorf("%w: host %s", ErrUnknown, host)
		case boot != "" && m.Boot == boot:
			if err := s.retire(m, now); err != nil {
				return nil, err
			}
			s.Epoch++
		case !slices.Contains(m.Retired, boot):
			return nil, fmt.Errorf("%w: %s is on another boot", ErrStale, host)
		}
		all, err := s.histories()
		return slices.DeleteFunc(all, func(r Reservation) bool {
			return r.Host != host || r.Boot != boot || r.Phase != Interrupted
		}), err
	})
}

// retire ends the current boot. Its processes no longer exist, so finished work needs no further cleanup, launched work
// has an unknown outcome, and unlaunched work returns to the queue. Interrupted work is charged to the last contact.
func (s *state) retire(m *member, now time.Time) error {
	if m.Boot == "" {
		return nil
	}
	for _, r := range s.liveOn(m.Host.ID) {
		switch r.Phase {
		case Reserved:
			s.void(r, Reason{Code: ReasonRebooted, Host: m.Host.ID})
		case Cleaning:
			if _, err := s.settle(r, Released, now); err != nil {
				return err
			}
		default:
			if _, err := s.settle(r, Interrupted, m.SeenAt); err != nil {
				return err
			}
		}
	}
	m.Retired = append(m.Retired, m.Boot)
	m.Boot, m.SeenAt = "", time.Time{}
	m.Unmanaged, m.Cached, m.Detail = Resources{}, nil, ""
	return nil
}
