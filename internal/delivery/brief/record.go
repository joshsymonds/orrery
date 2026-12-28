package brief

import (
	"slices"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// view is the record as one invocation reads it.
type view struct {
	d         *v1.Design
	i         *v1.Invocation
	agreement *v1.AgreeRequest
	project   *v1.ShippingInstruction
}

// agreed returns the agreement in force at generation, and the latest when none matches. Each agreement names the
// generation it replaced.
func agreed(d *v1.Design, generation int64) *v1.AgreeRequest {
	all := d.GetAgreements()
	for _, a := range all {
		if a.GetExpectedGeneration()+1 == generation {
			return a
		}
	}
	if len(all) == 0 {
		return nil
	}
	return all[len(all)-1]
}

func (v view) change(id string) *v1.Change {
	for _, c := range v.d.GetChanges() {
		if c.GetCommission().GetId() == id {
			return c
		}
	}
	return nil
}

func (v view) assignment(id string) *v1.Assignment {
	for _, a := range v.d.GetAssignments() {
		if a.GetBrief().GetId() == id {
			return a
		}
	}
	return nil
}

func (v view) candidate(id string) *v1.Candidate {
	for _, c := range v.d.GetCandidates() {
		if c.GetSubmission().GetId() == id {
			return c
		}
	}
	return nil
}

// conclusion describes the latest Review of candidate.
func (v view) conclusion(candidate string) string {
	for _, r := range slices.Backward(v.d.GetReviews()) {
		if r.GetCandidate() != candidate {
			continue
		}
		switch r.GetConclusion() {
		case v1.Conclusion_CONCLUSION_ACCEPTED:
			return acceptedCause
		case v1.Conclusion_CONCLUSION_CHANGES_REQUESTED:
			return "changes requested"
		case v1.Conclusion_CONCLUSION_INCONCLUSIVE:
			return "inconclusive"
		default:
			return "not concluded"
		}
	}
	return "not reviewed"
}

// last returns the latest other invocation of role on the subject that left a return, a fault or work.
func (v view) last(role string, kind v1.SubjectKind, id string) *v1.Invocation {
	for _, i := range slices.Backward(v.d.GetInvocations()) {
		if i.Consultation == "" && i.GetId() != v.i.GetId() && i.GetRole() == role && about(i.GetSubject(), kind, id) &&
			(i.Uncommitted || i.GetStatus()+i.GetFault()+i.GetRevision() != "") {
			return i
		}
	}
	return nil
}

func about(s *v1.Subject, kind v1.SubjectKind, id string) bool {
	return s.GetKind() == kind && s.GetId() == id
}

// responsible reports whether recipient holds, or once held, the invoked role on its subject. Outstanding notices and
// waits pass to a successor.
func (v view) responsible(recipient string) bool {
	if recipient == v.i.GetId() {
		return recipient != ""
	}
	return slices.ContainsFunc(v.d.GetInvocations(), func(i *v1.Invocation) bool {
		return i.GetId() == recipient && i.GetRole() == v.i.GetRole() &&
			about(i.GetSubject(), v.i.GetSubject().GetKind(), v.i.GetSubject().GetId())
	})
}

// authored reports whether the finding came from someone who built the software.
func (v view) authored(f *v1.Finding) bool {
	return slices.ContainsFunc(v.d.GetInvocations(), func(i *v1.Invocation) bool {
		return i.GetId() == f.GetActor() && (i.GetRole() == Engineer || i.GetRole() == Implementer)
	})
}

// concerns reports whether s can involve one of changes. A subject that belongs to other Changes only does not. A
// whole Design does, and so does an unnamed subject.
func (v view) concerns(s *v1.Subject, changes []string) bool {
	var owners []string
	switch s.GetKind() {
	case v1.SubjectKind_SUBJECT_KIND_CHANGE:
		owners = []string{s.GetId()}
	case v1.SubjectKind_SUBJECT_KIND_ASSIGNMENT:
		owners = []string{v.assignment(s.GetId()).GetChange()}
	case v1.SubjectKind_SUBJECT_KIND_CANDIDATE, v1.SubjectKind_SUBJECT_KIND_RELEASE:
		owners = v.candidate(s.GetId()).GetSubmission().GetChanges()
	case v1.SubjectKind_SUBJECT_KIND_BLUEPRINT:
		return slices.Contains(v.blueprintIDs(changes), s.GetId())
	default:
		return true
	}
	return slices.ContainsFunc(owners, func(id string) bool { return slices.Contains(changes, id) })
}

// blueprintIDs returns the Blueprints that changes realize, each once.
func (v view) blueprintIDs(changes []string) []string {
	var ids []string
	for _, id := range changes {
		for _, blueprint := range v.change(id).GetCommission().GetBlueprints() {
			if !slices.Contains(ids, blueprint) {
				ids = append(ids, blueprint)
			}
		}
	}
	return ids
}
