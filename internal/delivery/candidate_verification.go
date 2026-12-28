package delivery

import (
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

// Link a fresh run only to a completed failure. Neither a concurrent run
// nor a command whose retained arguments are ambiguous is a retry.
func (s *state) verificationRetry(a *v1.CommandAttempt, argv []string) string {
	if a.Origin != candidateCapture || !slices.Equal(argv, a.Manifest.Argv) {
		return ""
	}
	for _, arg := range argv {
		if strings.Contains(arg, "[redacted]") || strings.Contains(arg, "[output omitted]") {
			return ""
		}
	}
	for _, prior := range slices.Backward(s.Attempts) {
		if !sameVerification(prior, a) {
			continue
		}
		if prior.Ended != 0 && prior.Status.GetPhase() == failed && prior.Observation == prior.Id {
			return prior.Id
		}
		break
	}
	return ""
}

func sameVerification(a, b *v1.CommandAttempt) bool {
	m, n := a.Manifest, b.Manifest
	return (a.Origin == candidateCapture || a.Origin == priorCapture) && proto.Equal(a.Subject, b.Subject) &&
		a.Agreement == b.Agreement && a.Host == b.Host && slices.Equal(a.Blueprints, b.Blueprints) &&
		m.GetRevision() == n.GetRevision() && m.GetDirectory() == n.GetDirectory() &&
		m.GetEnvironment() == n.GetEnvironment() && slices.Equal(m.GetArgv(), n.GetArgv())
}
