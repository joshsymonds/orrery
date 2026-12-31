package fleet

import (
	"context"
	"fmt"
	"slices"
	"time"
)

// ErrTransferring means an input send prevents this policy change.
var ErrTransferring = fmt.Errorf("%w: transfer in progress", ErrBusy)

// OwnerPolicy applies only to new scheduled work. An operator drain, protected
// capacity and private input permissions remain independent. Revision changes on a new
// membership or owner edit, never on unrelated observations or placements.
type OwnerPolicy struct {
	Preferred []string `json:"preferred,omitempty"`
	Excluded  []string `json:"excluded,omitempty"`
	Only      string   `json:"only,omitempty"`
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
	PrivateOnly  bool      `json:"privateOnly,omitempty"`
	PriorPrivate string    `json:"priorPrivate,omitempty"`
	Limit        *int64    `json:"limit,omitempty"`
	Prior        string    `json:"prior,omitempty"`
	Project      string    `json:"project,omitempty"`
	Host         string    `json:"host"`
	Revision     int64     `json:"revision"`
	Message      string    `json:"message"`
	Action       string    `json:"action"`
	Until        time.Time `json:"until,omitzero"`
}

// ApplyPolicy changes the named member and optional project ceiling atomically. The caller persists one decision
// per message before applying it, so a lost reply can replay the same edit.
func (l *Ledger) ApplyPolicy(ctx context.Context, change PolicyChange) error {
	return l.apply(ctx, func(s *state, now time.Time) error {
		if change.Limit != nil {
			if err := s.changeLimit(change); err != nil || change.Host == "" {
				return err
			}
		}
		return l.applyMember(s, change, now)
	})
}

func (l *Ledger) applyMember(s *state, change PolicyChange, now time.Time) error {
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
	if change.Action == excludeProject || change.Action == onlyProject {
		for _, t := range s.pendingProbes(m) {
			if l.unresolved(s.Live[t.Request].Request.Project) {
				return fmt.Errorf("%w: unconfirmed project on %s", ErrBusy, change.Host)
			}
		}
	}
	if change.PrivateOnly {
		if err := s.restrictPrivate(m, change); err != nil {
			return err
		}
	}
	return s.editPolicy(m, change, now)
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
			if r.Phase == Launched && r.TransferProject != "" {
				return ErrTransferring
			}
			if r.Phase == Reserved {
				s.void(r, m.reservedReason())
			}
		}
	default:
		if err := s.editProject(m, change); err != nil {
			return err
		}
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

// CheckTransfer checks availability before preparing the destination.
// Only BeginTransfer orders an actual send against owner policy changes.
func (l *Ledger) CheckTransfer(ctx context.Context, host, project string) error {
	return l.apply(ctx, func(s *state, now time.Time) error {
		return s.checkTransfer(host, project, now)
	})
}

func (s *state) checkTransfer(host, project string, now time.Time) error {
	m := s.Hosts[host]
	if m == nil {
		return fmt.Errorf("%w: host %s", ErrUnknown, host)
	}
	if project == "" {
		return fmt.Errorf("%w: project required for transfer to %s", ErrFenced, host)
	}
	if m.Host.Unavailable || m.Host.ForProject != "" && m.Host.ForProject != project ||
		m.Host.ForProject != "" &&
			(m.Draining || s.PlacementOff || !m.Host.ExpiresAt.IsZero() && !now.Before(m.Host.ExpiresAt)) {
		return fmt.Errorf("%w: machine enrollment does not permit this transfer", ErrFenced)
	}
	if reason := m.Owner.ProjectReason(project); reason != nil {
		return fmt.Errorf("%w: %s %s", ErrFenced, host, reason.Detail)
	}
	if now.Before(m.Owner.ReservedUntil) {
		return fmt.Errorf("%w: %s reserved %s", ErrFenced, host, m.reservedReason().Detail)
	}
	return nil
}

// BeginTransfer commits permission for one send. The caller holds the
// exclusive spool transfer lock through EndTransfer, including on replay.
// Sending inputs cannot start a worker, so it never creates a probe.
func (l *Ledger) BeginTransfer(ctx context.Context, t Ticket, host, project string) error {
	return l.apply(ctx, func(s *state, now time.Time) error {
		r, err := s.find(t)
		if err != nil {
			return err
		}
		if r.Phase != Launched || r.Host != host {
			return ErrFenced
		}
		if m := s.Hosts[host]; m != nil && len(r.Request.Trust) > 0 {
			rule, restricted := s.PrivateHosts[project]
			if r.Request.Project != project || m.Host.SourceOnly || restricted && !rule.Allows(m.Host) {
				return ErrFenced
			}
		}
		if failure := s.checkTransfer(host, project, now); failure != nil {
			return failure
		}
		r.TransferProject = project
		return nil
	})
}

// EndTransfer also clears a crashed sender's marker when the next holder
// takes the spool lock. Settlement or replacement already ended the hold.
func (l *Ledger) EndTransfer(ctx context.Context, t Ticket) error {
	return l.apply(ctx, func(s *state, _ time.Time) error {
		if r, err := s.find(t); err == nil {
			r.TransferProject = ""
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

// A storage upgrade can leave some identities unresolved while the
// rest of the fleet continues to operate. An unknown project cannot
// establish that a new exclusion and a worker start are disjoint.
func (l *Ledger) unresolved(project string) bool {
	u, ok := l.storage.(interface{ UnresolvedProject(string) bool })
	return ok && u.UnresolvedProject(project)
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
		if r.Phase != Launched || m == nil || m.Boot != r.Boot || l.unresolved(r.Request.Project) {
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

// ProjectReason reports an explicit scheduling restriction. A preference never excludes work.
func (p OwnerPolicy) ProjectReason(project string) *Reason {
	switch {
	case slices.Contains(p.Excluded, project):
		return &Reason{Code: ReasonProject, Detail: "owner excluded project " + project}
	case p.Only != "" && p.Only != project:
		return &Reason{Code: ReasonProject, Detail: "owner permits only project " + p.Only}
	}
	return nil
}

const (
	preferProject  = "prefer"
	excludeProject = "exclude"
	onlyProject    = "only"
)

func (s *state) editProject(m *member, c PolicyChange) error {
	p, id := &m.Owner, c.Project
	if id == "" {
		return fmt.Errorf("%w: project required", ErrInvalid)
	}
	switch c.Action {
	case preferProject, "unprefer":
		p.Preferred = membership(p.Preferred, id, c.Action == preferProject)
	case excludeProject, "unexclude":
		p.Excluded = membership(p.Excluded, id, c.Action == excludeProject)
	case onlyProject:
		p.Only = id
	case "unonly":
		if p.Only != id {
			return fmt.Errorf("%w: %s is not exclusive to %s", ErrStale, c.Host, id)
		}
		p.Only = ""
	default:
		return fmt.Errorf("%w: unknown host policy", ErrInvalid)
	}
	if p.Only != "" && slices.Contains(p.Excluded, p.Only) {
		return fmt.Errorf("%w: exclusive project %s is excluded", ErrInvalid, p.Only)
	}
	if c.Action != onlyProject && c.Action != excludeProject {
		return nil
	}
	return s.enforceProjects(m)
}

func (s *state) enforceProjects(m *member) error {
	p := &m.Owner
	p.Probes = s.pendingProbes(m)
	for _, r := range s.liveOn(m.Host.ID) {
		if r.Phase == Launched && r.TransferProject != "" && p.ProjectReason(r.TransferProject) != nil {
			return ErrTransferring
		}
		reason := p.ProjectReason(r.Request.Project)
		if reason == nil {
			continue
		}
		if slices.Contains(p.Probes, r.Ticket) {
			return fmt.Errorf("%w: waiting for %s to confirm worker start or cancellation", ErrBusy, m.Host.ID)
		}
		if r.Phase == Reserved {
			reason.Host = m.Host.ID
			s.void(r, *reason)
		}
	}
	return nil
}

func membership(ids []string, id string, include bool) []string {
	i, found := slices.BinarySearch(ids, id)
	switch {
	case found && !include:
		return slices.Delete(ids, i, i+1)
	case !found && include:
		return slices.Insert(ids, i, id)
	default:
		return ids
	}
}
