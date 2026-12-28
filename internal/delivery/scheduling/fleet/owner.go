package fleet

import (
	"context"
	"fmt"
	"slices"
	"time"
)

// OwnerPolicy applies only to new scheduled work. An operator drain, protected
// capacity and project grants remain independent. Revision changes on a new
// membership or owner edit, never on unrelated observations or placements.
type OwnerPolicy struct {
	// Probes names attempts that may have reached a worker. Only a matching,
	// still unacknowledged grant can hold up an owner reservation.
	Probes        []Ticket  `json:"probes,omitempty"`
	Revision      int64     `json:"revision"`
	Message       string    `json:"message,omitempty"`
	Light         bool      `json:"light,omitempty"`
	ReservedUntil time.Time `json:"reservedUntil,omitzero"`
}

// PolicyChange is the immutable decision for one trusted message. Binding the
// prior revision prevents a delayed cancellation from affecting a later booking.
type PolicyChange struct {
	Host     string    `json:"host"`
	Revision int64     `json:"revision"`
	Message  string    `json:"message"`
	Action   string    `json:"action"`
	Until    time.Time `json:"until,omitzero"`
}

// ApplyPolicy changes only the named member. The caller persists one decision
// per message before applying it, so a lost reply can replay the same edit.
func (l *Ledger) ApplyPolicy(ctx context.Context, change PolicyChange) error {
	return l.apply(ctx, func(s *state, now time.Time) error {
		m := s.Hosts[change.Host]
		if m == nil {
			return fmt.Errorf("%w: host %s", ErrUnknown, change.Host)
		}
		if change.Message == "" {
			return fmt.Errorf("%w: missing owner message", ErrInvalid)
		}
		if m.Owner.Message == change.Message {
			return nil
		}
		if m.Owner.Revision != change.Revision {
			return fmt.Errorf("%w: policy changed on %s", ErrStale, change.Host)
		}
		return s.editPolicy(m, change, now)
	})
}

func (s *state) editPolicy(m *member, change PolicyChange, now time.Time) error {
	switch change.Action {
	case "light":
		m.Owner.Light = true
	case "clear":
		m.Owner.Light = false
	case "cancel":
		if !now.Before(m.Owner.ReservedUntil) {
			return fmt.Errorf("%w: no active reservation on %s", ErrStale, change.Host)
		}
		m.Owner.ReservedUntil = time.Time{}
	case "reserve":
		if !now.Before(change.Until) {
			return fmt.Errorf("%w: reservation has already ended", ErrStale)
		}
		if len(s.pendingProbes(m)) != 0 {
			return fmt.Errorf("%w: waiting for %s to confirm worker start or cancellation", ErrBusy, change.Host)
		}
		m.Owner.Probes = nil
		m.Owner.ReservedUntil = change.Until
		for _, r := range s.liveOn(change.Host) {
			if r.Phase == Reserved {
				s.void(r, m.reservedReason())
			}
		}
	default:
		return fmt.Errorf("%w: unknown host policy", ErrInvalid)
	}
	s.Epoch++
	m.Owner.Message, m.Owner.Revision = change.Message, s.Epoch
	s.Offer = nil
	return nil
}

func (m *member) reservedReason() Reason {
	return Reason{
		Code:   ReasonReserved,
		Host:   m.Host.ID,
		Detail: "for the owner until " + m.Owner.ReservedUntil.UTC().Format(time.RFC3339),
	}
}

// ExpirePolicies reconciles a deadline without admitting work, including
// when the controller restarted with an empty queue.
func (l *Ledger) ExpirePolicies(ctx context.Context) error {
	return l.apply(ctx, func(s *state, now time.Time) error {
		s.expirePolicies(now)
		return nil
	})
}

func (s *state) expirePolicies(now time.Time) bool {
	changed := false
	for _, m := range s.Hosts {
		if until := m.Owner.ReservedUntil; !until.IsZero() && !now.Before(until) {
			m.Owner.ReservedUntil = time.Time{}
			s.Epoch++
			s.Offer = nil
			changed = true
		}
	}
	return changed
}

// CheckTransfer checks owner availability before sending a pack or staging
// private bindings. A grant may predate the owner's reservation.
func (l *Ledger) CheckTransfer(ctx context.Context, host string) error {
	return l.apply(ctx, func(s *state, now time.Time) error {
		m := s.Hosts[host]
		if m == nil {
			return fmt.Errorf("%w: host %s", ErrUnknown, host)
		}
		if now.Before(m.Owner.ReservedUntil) {
			return fmt.Errorf("%w: %s reserved %s", ErrFenced, host, m.reservedReason().Detail)
		}
		return nil
	})
}

// pendingProbes discards settled tickets as well as those for which a worker
// has already acknowledged the start. Keep the list bounded by live work.
func (s *state) pendingProbes(m *member) []Ticket {
	return slices.DeleteFunc(m.Owner.Probes, func(t Ticket) bool {
		r, err := s.find(t)
		return err != nil || r.Host != m.Host.ID || r.Phase != Launched
	})
}

// BeginProbe orders a potentially starting RPC against owner reservations.
// Unlike CheckStart, this commits the decision before sending. If the reply
// is lost, a reservation must wait for acknowledgment or a fenced stop.
func (l *Ledger) BeginProbe(ctx context.Context, t Ticket) error {
	return l.apply(ctx, func(s *state, now time.Time) error {
		r, err := s.find(t)
		if err != nil {
			return err
		}
		m := s.Hosts[r.Host]
		if r.Phase != Launched || m == nil || m.Boot != r.Boot {
			return ErrFenced
		}
		if reasons := s.refusals(l.policy, m, r.Request, r.Held, now); len(reasons) > 0 {
			return &IneligibleError{Ticket: t, Reasons: reasons}
		}
		m.Owner.Probes = s.pendingProbes(m)
		if !slices.Contains(m.Owner.Probes, t) {
			m.Owner.Probes = append(m.Owner.Probes, t)
		}
		return nil
	})
}
