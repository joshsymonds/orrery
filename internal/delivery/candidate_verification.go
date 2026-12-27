package delivery

import (
	"cmp"
	"slices"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"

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

// Choose a predecessor under the Design gate, before appending the new
// attempt. A worker's end time need not agree with the controller's clock.
func (s *state) verificationRetry(a *v1.CommandAttempt, argv []string) string {
	if a.Origin != requiredCapture || s.attempt(a.Id) != nil || !slices.Equal(argv, a.Manifest.Argv) {
		return ""
	}
	for _, prior := range slices.Backward(s.Attempts) {
		if !sameVerification(prior, a) {
			continue
		}
		if verificationFailure(prior) {
			return prior.Id
		}
		break
	}
	return ""
}

// Explicit retry history also includes stopped and uncertain attempts.
// Only an observed failure with unambiguous arguments can be superseded.
func verificationFailure(a *v1.CommandAttempt) bool {
	if a.Ended == 0 || a.Status.GetPhase() != failed || a.Observation != a.Id || a.Host == "" {
		return false
	}
	for _, arg := range a.Manifest.GetArgv() {
		if strings.Contains(arg, "[redacted]") || strings.Contains(arg, "[output omitted]") {
			return false
		}
	}
	return true
}

// A queued retry is constrained to the failed host by its order.
// Once assigned, require the actual host even before the receipt.
func retryHostMatches(prior, next *v1.CommandAttempt) bool {
	return prior.Host == next.Host ||
		next.Schedule != nil && next.Host == "" && next.Started == 0 && next.Ended == 0
}

// Match writeOrder's timeout resolution even before the retry has an order.
func verificationSchedule(a *v1.CommandAttempt) *v1.Schedule {
	if a.Schedule == nil || a.Schedule.Seconds != 0 {
		return a.Schedule
	}
	n := proto.CloneOf(a.Schedule)
	n.Seconds = cmp.Or(a.Manifest.GetTimeoutSeconds(), int64(defaultSeconds))
	return n
}

func sameVerification(a, b *v1.CommandAttempt) bool {
	m, n := a.Manifest, b.Manifest
	return a.Origin == requiredCapture && b.Origin == requiredCapture && proto.Equal(a.Subject, b.Subject) &&
		a.Agreement == b.Agreement && retryHostMatches(a, b) && slices.Equal(a.Blueprints, b.Blueprints) &&
		proto.Equal(verificationSchedule(a), verificationSchedule(b)) &&
		a.Placement.GetComparison() == b.Placement.GetComparison() &&
		m.GetRevision() == n.GetRevision() && m.GetDirectory() == n.GetDirectory() &&
		m.GetEnvironment() == n.GetEnvironment() && slices.Equal(m.GetArgv(), n.GetArgv())
}

// Only the assembler's explicit Candidate captures count. Workspace experiments,
// base comparisons and shipping checks have separate subjects and purposes.
func (s *state) verificationStatus(k *v1.Candidate) (runningIDs []string, unresolved string) {
	retried := make(map[string]bool)
	for _, a := range slices.Backward(s.Attempts) {
		if a.Origin != requiredCapture || a.Subject.GetKind() != candidateKind || a.Subject.Id != k.Submission.Id {
			continue
		}
		// A chain of failed retries stays unresolved until its last run passes.
		// Compare the completed manifests as well as the dispatch inputs.
		if a.Previous != "" {
			prior := s.attempt(a.Previous)
			if matchesRetry(prior, a) {
				retried[a.Previous] = true
			}
		}
		if retried[a.Id] {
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

func matchesRetry(prior, a *v1.CommandAttempt) bool {
	return prior != nil && verificationFailure(prior) && sameVerification(prior, a) &&
		(a.Ended == 0 || proto.Equal(prior.Manifest, a.Manifest))
}
