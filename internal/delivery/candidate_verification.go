package delivery

import (
	"cmp"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

const (
	candidateCapture = "Candidate capture"
	priorCapture     = "required verification"
)

// The agreed base selects a comparison. An explicit Candidate ID
// selects the frozen commit. Both commands record evidence only.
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
	if a.Origin != candidateCapture || s.attempt(a.Id) != nil || !slices.Equal(argv, a.Manifest.Argv) {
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

// A queued capture can reference a failure before the actual host is known.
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
	return isCandidateCapture(a) && isCandidateCapture(b) && proto.Equal(a.Subject, b.Subject) &&
		a.Agreement == b.Agreement && retryHostMatches(a, b) && slices.Equal(a.Blueprints, b.Blueprints) &&
		proto.Equal(verificationSchedule(a), verificationSchedule(b)) &&
		a.Placement.GetComparison() == b.Placement.GetComparison() &&
		m.GetRevision() == n.GetRevision() && m.GetDirectory() == n.GetDirectory() &&
		m.GetEnvironment() == n.GetEnvironment() && slices.Equal(m.GetArgv(), n.GetArgv())
}

func isCandidateCapture(a *v1.CommandAttempt) bool {
	return a.Origin == candidateCapture || a.Origin == priorCapture
}
