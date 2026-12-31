package knowledge

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/vada/internal/delivery/capture"
	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
)

// Reported is the origin of an observation that rests on its author's account, with no captured execution.
const Reported = "reported"

// Record appends the observation, finding or disposition that req carries to d, and returns its operation id, which is
// the id of the new observation or finding. On an error d is unchanged. Evidence that names no subject is about the
// actor's own. Credentials are redacted from what is appended and req is left as it came.
//
// A note is only validated. Its text belongs in the History entry the caller writes, redacted by the controller.
func Record(d *v1.Design, actor *v1.Invocation, req *v1.ActRequest, now time.Time) (string, error) {
	if actor == nil {
		return "", fmt.Errorf("%w: knowledge is recorded by an active role", ErrForbidden)
	}
	s, err := commission(d, actor)
	if err != nil {
		return "", err
	}
	id := req.GetOperationId()
	if id == "" {
		return "", fmt.Errorf("%w: name the operation", ErrInvalid)
	}
	switch action := req.Action.(type) {
	case *v1.ActRequest_Observe:
		err = s.observe(d, id, action.Observe, now)
	case *v1.ActRequest_Finding:
		err = s.find(d, id, action.Finding, now)
	case *v1.ActRequest_Resolve:
		err = s.resolve(d, action.Resolve)
	case *v1.ActRequest_Note:
		err = written("note", action.Note)
	default:
		err = fmt.Errorf("%w: only an observation, finding, disposition or note records knowledge", ErrInvalid)
	}
	if err != nil {
		return "", err
	}
	return id, nil
}

func (s *scope) observe(d *v1.Design, id string, given *v1.Evidence, now time.Time) error {
	evidence, redacted, err := s.evidence(d, "observation", given)
	if err != nil {
		return err
	}
	references := evidence.Artifacts
	evidence.Artifacts = nil
	d.Observations = append(d.Observations, &v1.Observation{
		Id:         id,
		Actor:      s.actor.Id,
		Generation: s.actor.Generation,
		UnixMillis: now.UnixMilli(),
		Artifacts:  references,
		Revision:   s.revision(d, evidence.Subject),
		Evidence:   evidence,
		Origin:     Reported,
		Redacted:   redacted,
	})
	return nil
}

func (s *scope) find(d *v1.Design, id string, given *v1.Evidence, now time.Time) error {
	evidence, _, err := s.evidence(d, "finding", given)
	if err != nil {
		return err
	}
	execution := s.actor.Id
	if s.actor.Consultation != "" {
		execution = s.actor.Recipient
	}
	review := first(d.Reviews, func(r *v1.Review) bool { return r.Execution == execution })
	if review == nil && s.actor.Role == reviewer {
		return fmt.Errorf("%w: execution %q has no Review to hold its finding", ErrNotFound, s.actor.Id)
	}
	d.Findings = append(d.Findings, &v1.Finding{
		Id:         id,
		Actor:      s.actor.Id,
		Generation: s.actor.Generation,
		Evidence:   evidence,
		Revision:   s.revision(d, evidence.Subject),
		UnixMillis: now.UnixMilli(),
	})
	if review != nil {
		review.Findings = append(review.Findings, id)
	}
	return nil
}

func (s *scope) resolve(d *v1.Design, given *v1.Disposition) error {
	if s.actor.Role == implementer || s.actor.Role == shipper || s.actor.Consultation != "" {
		return fmt.Errorf("%w: the Director, the responsible Engineer or a Reviewer disposes of a finding; "+
			"record an observation or a finding with what you know", ErrForbidden)
	}
	if err := written("disposition's explanation", given.GetExplanation()); err != nil {
		return err
	}
	named := func(f *v1.Finding) bool { return f.Id == given.Finding }
	finding := first(d.Findings, named)
	if finding == nil {
		return fmt.Errorf("%w: the Design has no finding %q", ErrNotFound, given.Finding)
	}
	if finding.CorrectionChange != "" && s.actor.Role == engineer && s.actor.Subject.Id != finding.CorrectionChange {
		return s.outside("correction", given.Finding)
	}
	visible := s.read(d)
	if first(visible.Findings, named) == nil {
		return s.outside("finding", given.Finding)
	}
	if err := s.cites(d, visible, given.Observations); err != nil {
		return err
	}
	disposition := proto.CloneOf(given)
	disposition.Explanation, _ = capture.Prose(disposition.Explanation)
	finding.Dispositions = append(finding.Dispositions, disposition)
	return nil
}

// evidence returns a checked copy of what the actor gave, with its subject filled in and its credentials redacted, and
// reports whether it held any.
func (s *scope) evidence(d *v1.Design, what string, given *v1.Evidence) (*v1.Evidence, bool, error) {
	if err := written(what, given.GetText()); err != nil {
		return nil, false, err
	}
	e := proto.CloneOf(given)
	if e.Subject == nil {
		e.Subject = proto.CloneOf(s.actor.Subject)
	}
	if err := s.about(d, e.Subject); err != nil {
		return nil, false, err
	}
	for _, id := range e.Blueprints {
		if err := s.expects(d, id); err != nil {
			return nil, false, err
		}
	}
	if err := s.cites(d, s.read(d), e.Observations); err != nil {
		return nil, false, err
	}
	e.Text, _ = capture.Prose(e.Text)
	e.Limitations, _ = capture.Prose(e.Limitations)
	for n, ref := range e.Artifacts {
		e.Artifacts[n], _ = capture.Prose(ref)
	}
	return e, e.Text != given.Text || e.Limitations != given.Limitations ||
		!slices.Equal(e.Artifacts, given.Artifacts), nil
}

// about checks that the subject exists and is the actor's to describe.
func (s *scope) about(d *v1.Design, subject *v1.Subject) error {
	var exists bool
	switch subject.Kind {
	case designKind:
		exists = slices.ContainsFunc(d.Agreements, func(a *v1.AgreeRequest) bool { return a.DesignId == subject.Id })
	case changeKind:
		exists = change(d, subject.Id) != nil
	case assignmentKind:
		exists = assignment(d, subject.Id) != nil
	case candidateKind:
		exists = candidate(d, subject.Id) != nil
	case releaseKind:
		exists = slices.ContainsFunc(d.Releases, func(r *v1.Release) bool { return r.Candidate == subject.Id })
	case blueprintKind:
		return s.expects(d, subject.Id)
	default:
		return fmt.Errorf("%w: name the kind of subject %q, or leave the subject out for your own %s", ErrInvalid,
			subject.Id, describe(s.actor.Subject))
	}
	if !exists {
		return fmt.Errorf("%w: the Design has no %s", ErrNotFound, describe(subject))
	}
	if !s.covers(subject) {
		return s.outside(kindName(subject), subject.Id)
	}
	return nil
}

// expects checks that a Blueprint is in the agreement the actor was commissioned under.
func (s *scope) expects(d *v1.Design, id string) error {
	i := inForce(d, s.actor.Generation)
	if i < 0 || !slices.ContainsFunc(d.Agreements[i].Blueprints, func(b *v1.Blueprint) bool { return b.Id == id }) {
		return fmt.Errorf("%w: agreement revision %d has no blueprint %q", ErrNotFound, s.actor.Generation, id)
	}
	return nil
}

// cites checks that each observation exists and is one the actor can read.
func (s *scope) cites(d, visible *v1.Design, ids []string) error {
	for _, id := range ids {
		named := func(o *v1.Observation) bool { return o.Id == id }
		if first(d.Observations, named) == nil {
			return fmt.Errorf("%w: the Design has no observation %q; record it first or leave it out", ErrNotFound, id)
		}
		if first(visible.Observations, named) == nil {
			return s.outside("observation", id)
		}
	}
	return nil
}

// outside refuses a reference beyond the actor's commission.
func (s *scope) outside(kind, id string) error {
	return fmt.Errorf("%w: %s %q is outside this %s's commission on %s; describe the concern on your own subject",
		ErrForbidden, kind, id, s.actor.Role, describe(s.actor.Subject))
}

// revision returns the exact software an observation of the subject is about, or nothing when that is not recorded. The
// actor's own Change or Assignment moves while it works, so only a revision recorded for this execution identifies it.
func (s *scope) revision(d *v1.Design, subject *v1.Subject) string {
	switch {
	case subject.Kind == candidateKind || subject.Kind == releaseKind:
		return candidate(d, subject.Id).GetRevision()
	case proto.Equal(subject, s.actor.Subject):
		return s.actor.Revision
	case subject.Kind == changeKind:
		return change(d, subject.Id).GetRevision()
	case subject.Kind == assignmentKind:
		return assignment(d, subject.Id).GetRevision()
	}
	return ""
}

func written(what, text string) error {
	if strings.TrimSpace(text) == "" {
		return fmt.Errorf("%w: the %s has no text", ErrInvalid, what)
	}
	return nil
}

// CheckBlueprints verifies a capture's references before launching the command.
func CheckBlueprints(d *v1.Design, actor *v1.Invocation, ids []string) error {
	s, err := commission(d, actor)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if failure := s.expects(d, id); failure != nil {
			return failure
		}
	}
	return nil
}

// OwnerObservation records a report under the authenticated owner's identity.
// It has no execution, wake or decision attached.
func OwnerObservation(d *v1.Design, m *v1.ControlRequest, now time.Time) error {
	return ConversationObservation(d, "owner", m, now)
}

// ConversationObservation attributes an owner-directed report to the conversation that recorded it.
func ConversationObservation(d *v1.Design, actor string, m *v1.ControlRequest, now time.Time) error {
	s, err := commission(d, nil)
	if err != nil {
		return err
	}
	s.actor = &v1.Invocation{
		Id:         actor,
		Generation: m.Generation,
		Subject:    &v1.Subject{Kind: designKind, Id: m.DesignId},
	}
	return s.observe(d, m.OperationId, m.GetObserve(), now)
}
