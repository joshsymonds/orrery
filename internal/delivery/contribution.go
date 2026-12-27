package delivery

import (
	"slices"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// A ready return can serve several assemblers and explicit waiters. Offer it
// before matching waits, since a match can replace the waiting Engineer.
func (s *state) shareContribution(ch *v1.Change) bool {
	used := false
	for _, a := range s.Changes {
		if a != ch && a.Generation == s.Generation && slices.Contains(a.Commission.Integrates, ch.Commission.Id) {
			s.offerInput(a, ch)
			used = true
		}
	}
	return s.contribution(ch) || used
}

func (s *state) offerInput(a, ch *v1.Change) {
	if ch.Revision == "" || s.contributionRevision(ch, false) != ch.Revision {
		return
	}
	// A wait for this input supplies its own answer, possibly only after
	// acceptance. Other waits stay with the assembler across a fresh start.
	for _, w := range s.Waits {
		if !w.Satisfied && w.Recipient == a.Engineer && w.Reason.Change == ch.Commission.Id {
			return
		}
	}
	if s.alreadyOffered(a, ch) {
		return
	}
	// Cite the frozen submission directly. A later checkout commit on
	// the same execution cannot replace that input.
	if k := s.candidate(ch.Candidate); s.current(k) && k.Assembler == ch.Commission.Id {
		s.inform(a, k.Submission.Id, "submitted contribution")
		return
	}
	cause := "contribution"
	for _, k := range slices.Backward(s.Candidates) {
		if s.applicable(k) && k.Assembler == a.Commission.Id &&
			slices.Contains(k.Submission.Changes, ch.Commission.Id) {
			cause = "reassemble"
			break
		}
	}
	s.inform(a, ch.Engineer, cause)
}

// A follow-up can return the same commit. Compare just the last offer of
// this input so a later reversion is still a change for the assembler.
func (s *state) alreadyOffered(a, ch *v1.Change) bool {
	for _, n := range slices.Backward(s.Notices) {
		if n.Recipient != a.Engineer {
			continue
		}
		switch n.Cause {
		case "submitted contribution":
			if k := s.candidate(n.Source); k.GetAssembler() == ch.Commission.Id {
				return k.Revision == ch.Revision
			}
		case "contribution", "reassemble":
			if source := s.invocation(n.Source); source.GetSubject().GetId() == ch.Commission.Id {
				return source.Revision == ch.Revision
			}
		}
	}
	return false
}

// Retention can bring the contributor forward before its assembler. Keep
// that commit available. A standalone Change needs an Engineer to continue
// from a late commit when nobody was waiting for the contribution.
func (s *state) hadAssembler(ch *v1.Change, generation int64) bool {
	return slices.ContainsFunc(s.Changes, func(a *v1.Change) bool {
		return a != ch && a.Generation == generation && slices.Contains(a.Commission.Integrates, ch.Commission.Id)
	})
}
