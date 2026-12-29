package delivery

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// WakeDesign reads one committed snapshot for a conversation that can yield
// and resume. The caller authenticates actor and rechecks before delivery.
// FailedPrecondition holds an existing wait without disclosing progress.
// Mandatory means the existing notice path covers exactly this fingerprint,
// even if notice delivery and acknowledgment won the race with this read.
func (c *Controller) WakeDesign(
	ctx context.Context, actor, design string,
) (fingerprint string, allowed, mandatory bool, err error) {
	if actor == "" || !validID(design) {
		return "", false, false, nil
	}
	s, err := c.snapshot(ctx, design)
	if err != nil {
		return "", false, false, err
	}
	if s.DirectorSession == actor && s.directorWakePaused() {
		return "", false, false, stale("Design paused")
	}
	if s.DirectorSession != actor || !s.canWakeDirector() {
		return "", false, false, nil
	}
	sum, err := designWakeDigest(s.Design, s.savedNotice)
	if err != nil {
		return "", false, false, err
	}
	return hex.EncodeToString(sum), true, bytes.Equal(sum, s.record.DirectorNoticeDigest), nil
}

func (s *state) canWakeDirector() bool {
	return s.DirectorSession != "" && len(s.Agreements) > 0 && s.Execution == active &&
		s.authorized(s.invocation(s.DirectorSession))
}

// Only a mandate that can resume in this generation can hold a wake.
func (s *state) directorWakePaused() bool {
	return s.Execution == paused && s.DirectorSession != "" && len(s.Agreements) > 0 &&
		s.agreement().AuthorizeWork && !s.closed() && s.responsible(s.invocation(s.DirectorSession))
}

func latestDirectorNotice(d *v1.Design) *v1.Notice {
	if d.DirectorSession != "" {
		for _, n := range slices.Backward(d.Notices) {
			if n.Recipient == d.DirectorSession {
				return n
			}
		}
	}
	return nil
}

// Stamp a newly owed notice in the same snapshot as the decision that
// created it. Reusing an older unacknowledged notice here would suppress
// unrelated progress. Transferring a notice can change its recipient in place.
func (s *state) prepareDesignWake() ([]byte, error) {
	held := s.directorWakePaused()
	if !held && !s.canWakeDirector() {
		// Distinguish loss of authority from an empty cache after restart.
		return []byte("inactive"), nil
	}
	n := latestDirectorNotice(s.Design)
	stamp := n != nil && n != s.savedNotice && !n.Acknowledged && n.SupersededBy == 0
	// A paused message covers its own snapshot, even if more work arrives
	// before resume. Keep the change callback on the pause marker meanwhile.
	var sum []byte
	if !held || stamp {
		var err error
		sum, err = designWakeDigest(s.Design, n)
		if err != nil {
			return nil, err
		}
		if stamp {
			s.record.DirectorNoticeDigest = sum
		}
	}
	if held {
		// A transfer, amendment or closure during pause must also recheck
		// the original Director's waits, even if this Design never resumes.
		return fmt.Appendf(nil, "paused:%d:%s", s.Generation, s.DirectorSession), nil
	}
	return sum, nil
}

// A Director sees the whole Design. Follow decisions, evidence and outcomes,
// excluding scheduling, notes, wait registration and delivery receipts.
// Observations are immutable and append-only, with large bodies stored apart.
func designWakeDigest(d *v1.Design, notice *v1.Notice) ([]byte, error) {
	parts := &v1.Design{
		DirectorSession:  d.DirectorSession,
		Generation:       d.Generation,
		Draft:            d.Draft,
		Deliberations:    d.Deliberations,
		Changes:          d.Changes,
		Assignments:      d.Assignments,
		Candidates:       d.Candidates,
		Reviews:          d.Reviews,
		Releases:         d.Releases,
		Grants:           d.Grants,
		Audience:         d.Audience,
		Incidents:        d.Incidents,
		Findings:         d.Findings,
		ObservationCount: int64(len(d.Observations)),
	}
	// A prerequisite can block or clear with only an owner notice. Track
	// readiness without the condition timestamp, attempt or scheduling policy.
	if phase := d.Environment.GetStatus().GetPhase(); phase != "" {
		parts.Environment = &v1.ProjectEnvironment{Status: &v1.ExecutionStatus{Phase: phase}}
	}
	for _, i := range d.Invocations {
		if i.State == ended {
			parts.Invocations = append(parts.Invocations, &v1.Invocation{
				Id: i.Id, Status: i.Status, Fault: i.Fault, Revision: i.Revision,
			})
		}
	}
	// A question or owner message can create a notice without changing
	// work. Only its arrival matters, never its delivery or acknowledgment.
	if notice != nil {
		parts.Notices = []*v1.Notice{{Id: notice.Id}}
	}
	data, err := proto.MarshalOptions{Deterministic: true}.Marshal(parts)
	if err != nil {
		return nil, fmt.Errorf("encode Design for wake: %w", err)
	}
	sum := sha256.Sum256(data)
	return sum[:], nil
}
