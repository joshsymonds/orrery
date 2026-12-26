package delivery

import (
	"strings"
	"time"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

const (
	awaitingVerification = "awaiting_verification"
	requiredCapture      = "required verification"
)

// The agreed base selects a comparison. Only an explicit Candidate ID
// before Review registers a required check on the frozen commit.
func (s *state) captureCandidate(i *v1.Invocation, revision string) (*v1.Candidate, error) {
	k := s.candidate(revision)
	if i.Role == engineer && revision == s.agreement().Base {
		if s.current(k) && k.Assembler == i.Subject.Id {
			return nil, invalid("Candidate ID matches the agreed base; submit under a distinct ID")
		}
		return nil, nil //nolint:nilnil // The Engineer selected a base comparison.
	}
	if i.Role != engineer || !s.current(k) || k.Assembler != i.Subject.Id || s.lastReview(k) != nil {
		return nil, denied("select the agreed base for comparison or your submitted Candidate ID before Review")
	}
	return k, nil
}

// Only the assembler's explicit Candidate captures count. Workspace experiments,
// base comparisons and shipping checks have separate subjects and purposes.
func (s *state) verificationStatus(k *v1.Candidate) (runningIDs []string, unresolved string) {
	for _, a := range s.Attempts {
		if a.Origin != requiredCapture || a.Subject.GetKind() != candidateKind || a.Subject.Id != k.Submission.Id {
			continue
		}
		if a.Ended == 0 {
			runningIDs = append(runningIDs, a.Id)
			continue
		}
		if a.Status.GetPhase() != passed || a.Observation != a.Id || a.Agreement != k.Generation ||
			a.Manifest.GetRevision() != k.Revision || a.Manifest.GetEnvironment() != s.Environment.GetVersion() {
			return nil, a.Id
		}
	}
	return runningIDs, ""
}

// Keep the independent execution and its sealed verdicts. Only the Review
// conclusion confers acceptance, including for readers outside the controller.
func (s *state) recordApproval(r *v1.Review, sealed int64) {
	runningIDs, unresolved := s.verificationStatus(s.candidate(r.Candidate))
	if unresolved != "" || len(runningIDs) > 0 {
		r.Stage = awaitingVerification
		r.Gap = verificationGap(runningIDs, unresolved)
		return
	}
	r.Sealed = sealed
	r.Conclusion = v1.Conclusion_CONCLUSION_ACCEPTED
}

func verificationGap(runningIDs []string, unresolved string) string {
	if unresolved != "" {
		return "Required verification did not establish a pass: " + unresolved
	}
	return "Required verification outstanding: " + strings.Join(runningIDs, ", ")
}

func (s *state) finishVerification(r *v1.Review, now time.Time) bool {
	k := s.candidate(r.Candidate)
	runningIDs, unresolved := s.verificationStatus(k)
	if len(runningIDs) > 0 {
		gap := verificationGap(runningIDs, unresolved)
		changed := r.Gap != gap
		r.Gap = gap
		return changed
	}
	r.Stage = s.invocation(r.Execution).GetReviewTask().GetStage()
	r.Sealed = now.UnixMilli()
	if unresolved != "" {
		r.Gap = verificationGap(nil, unresolved)
		r.Conclusion = v1.Conclusion_CONCLUSION_CHANGES_REQUESTED
		ch := s.change(k.Assembler)
		s.correctionBase(ch, k)
		ch.Candidate = ""
		s.inform(ch, unresolved, "required verification unresolved")
		return true
	}
	r.Gap = ""
	r.Conclusion = v1.Conclusion_CONCLUSION_ACCEPTED
	s.offer(k)
	return true
}
