package delivery

import (
	"slices"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

const idleCause = "Design idle"

// Check after normal routing, in the return transaction and on recovery.
// A stranded contribution needs a Director. When the Director already
// returned last, tell the owner instead of repeating the same turn.
func (c *Controller) recoverIdle(s *state) bool {
	if s.Execution != active || s.closed() || s.combination() != nil || s.Generation == 0 ||
		!s.agreement().AuthorizeWork || c.pendingChecks(s) {
		return false
	}
	i := s.idleSource()
	if i == nil || s.routedBlocker(i) || s.reviewRouted(i) || s.progressPending() {
		return false
	}
	if i.Role == director {
		s.notify(owner, i.Id, "Director finished with the Design open and no work scheduled to advance it. "+
			"Message the Director to continue.")
	} else {
		s.direct(i.Id, "Design idle after Engineer returned for "+i.Subject.Id, s.agreement().Base)
	}
	c.history(s, controllerActor, "", idleCause, i.Id, i.Subject)
	return true
}

// An origin Director has no queued invocation for progressPending to see.
// The blocker notice itself consumes this return, even after acknowledgment.
func (s *state) routedBlocker(i *v1.Invocation) bool {
	return s.DirectorSession != "" && i.Status == blocked && slices.ContainsFunc(s.Notices, func(n *v1.Notice) bool {
		return n.Recipient == s.DirectorSession && n.Source == i.Id && n.Cause == engineerBlocked
	})
}

// Returns can cross. Use commit order regardless of launch order or wall
// time. The handoff consumes the event even after acknowledgment or a
// failed launch. Only a new return can warrant another one.
func (s *state) idleSource() *v1.Invocation {
	for _, h := range slices.Backward(s.History) {
		if h.Cause == launchFailure && s.invocation(h.Actor).GetReviewTask().GetDraft() != "" {
			continue
		}
		if h.Generation != s.Generation || h.Actor == controllerActor && h.Cause == idleCause ||
			h.Cause == launchFailure || h.Actor == owner && h.Cause == "stop" {
			return nil
		}
		if h.Cause == "return" {
			i := s.invocation(h.Actor)
			if (s.authorized(i) || s.lastCommissionedTurn(i)) && idleReturn(i) {
				return i
			}
			return nil
		}
	}
	return nil
}

func idleReturn(i *v1.Invocation) bool {
	if i.State != ended || i.Stopped || i.Fault != "" {
		return false
	}
	return i.Role == director && i.Status == done || i.Role == engineer && (i.Status == ready || i.Status == blocked)
}

// The owner already has a specific remedy for a failed launch or a
// blocker during pause. Reassignment or retry replaces that responsibility.
// Director questions have their own waits, which can already be satisfied.
func (s *state) routedToOwner() bool {
	for _, n := range s.Notices {
		if n.Recipient != owner {
			continue
		}
		i := s.invocation(n.Source)
		if i != nil && i.Role != director && s.authorized(i) {
			return true
		}
	}
	return false
}

func pendingRole(i *v1.Invocation) bool {
	return i.State == running || i.State == queued || i.Role == engineer && i.Stopped
}

func (s *state) progressPending() bool {
	if s.blockedRevision(s.agreement().Base) || s.Environment.GetStatus().GetPhase() == waiting {
		return true
	}
	for _, i := range s.Invocations {
		if i.GetReviewTask().GetDraft() != "" {
			continue
		}
		if pendingRole(i) && s.authorized(i) {
			return true
		}
	}
	// An internal watch for a Change or its acceptance cannot produce that
	// outcome. If nobody can advance it, surface the stall and keep the wait.
	for _, w := range s.Waits {
		if pendingWait(w) && w.Reason.Change == "" {
			i := s.invocation(w.Recipient)
			if s.currentRecipient(i) && s.responsible(i) {
				return true
			}
		}
	}
	return s.routedToOwner() || s.assessmentPending()
}

// Between Review stages and before admission to a shipping batch there
// need not be a queued role. Leave publication, including authority and
// policy holds, to its own reconciliation.
func (s *state) assessmentPending() bool {
	for _, r := range s.Reviews {
		if r.Stage != "" && s.reviewCurrent(r) {
			return true
		}
	}
	return slices.ContainsFunc(s.Candidates, s.publicationPending)
}

func (s *state) publicationPending(k *v1.Candidate) bool {
	r := s.release(k.Submission.Id)
	if s.publishable(k) && (!completed(r) || r.Waiting != "" || r.Blocked) {
		return true
	}
	// Released is permanent. A later rollback can still be running even
	// after a replacement Candidate has superseded the published one.
	if r == nil || r.Batch == "" || r.Host != "" {
		return false
	}
	recorded, err := s.rollout(r.Candidate)
	return err != nil || recorded != nil &&
		(recorded.Uncertain() || recorded.Active() && s.course(r, recorded) == carriesOn)
}

func (s *state) lastCommissionedTurn(i *v1.Invocation) bool {
	return i.GetRole() == director && s.DirectorSession == "" && i.Generation == s.Generation
}

func (s *state) reviewRouted(i *v1.Invocation) bool {
	ch := s.change(i.Subject.GetId())
	return ch != nil && ch.Candidate != "" && slices.ContainsFunc(s.Notices, func(n *v1.Notice) bool {
		return n.Source == ch.Candidate && n.Cause == "Review incomplete" && n.SupersededBy == 0
	})
}
