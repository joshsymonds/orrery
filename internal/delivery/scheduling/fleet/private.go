package fleet

import "slices"

// PrivateHost narrows existing grants. Removing or replacing a machine
// cannot redirect a project's private inputs to another enrolled machine.
type PrivateHost struct {
	Host       string `json:"host"`
	Membership string `json:"membership,omitempty"`
	Message    string `json:"message"`
}

// Allows requires the same enrolled destination even after replacement.
func (p PrivateHost) Allows(h Host) bool {
	return p.Host == h.ID && p.Membership == h.Membership
}

func (s *state) restrictPrivate(m *member, change PolicyChange) error {
	id := change.Project
	if change.Action != preferProject || id == "" {
		return ErrInvalid
	}
	if s.PrivateHosts[id].Message != change.PriorPrivate {
		return ErrStale
	}
	rule := PrivateHost{Host: m.Host.ID, Membership: m.Host.Membership, Message: change.Message}
	for _, r := range s.Live {
		if r.Request.Project != id || len(r.Request.Trust) == 0 || r.Host == rule.Host {
			continue
		}
		if r.TransferProject != "" {
			return ErrTransferring
		}
		if h := s.Hosts[r.Host]; h != nil && r.Phase == Launched && slices.Contains(h.Owner.Probes, r.Ticket) {
			return ErrBusy
		}
		if r.Phase == Reserved {
			s.void(r, Reason{Host: r.Host, Code: ReasonTrust, Detail: rule.reason()})
		}
	}
	fill(&s.PrivateHosts)
	s.PrivateHosts[id] = rule
	s.Offer = nil
	return nil
}

func (p PrivateHost) reason() string {
	return "owner restricted private inputs to the enrolled " + p.Host
}
