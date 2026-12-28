package knowledge

import (
	"fmt"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

const (
	designKind     = v1.SubjectKind_SUBJECT_KIND_DESIGN
	changeKind     = v1.SubjectKind_SUBJECT_KIND_CHANGE
	assignmentKind = v1.SubjectKind_SUBJECT_KIND_ASSIGNMENT
	candidateKind  = v1.SubjectKind_SUBJECT_KIND_CANDIDATE
	releaseKind    = v1.SubjectKind_SUBJECT_KIND_RELEASE
	blueprintKind  = v1.SubjectKind_SUBJECT_KIND_BLUEPRINT
)

// scope is what one reader is commissioned to work with.
type scope struct {
	// actor is the reader, or nil for the owner.
	actor *v1.Invocation
	// whole is set for the owner and the Director, who read every record.
	whole bool
	// subjects holds the ids of each kind the reader may record knowledge about. A Release has its candidate's id
	// and is in scope with it, before and after it exists.
	subjects map[v1.SubjectKind]map[string]bool
}

// commission returns the scope of an actor, or of the owner when actor is nil.
func commission(d *v1.Design, actor *v1.Invocation) (scope, error) {
	s := scope{actor: actor, subjects: make(map[v1.SubjectKind]map[string]bool)}
	var known bool
	switch kind, id := actor.GetSubject().GetKind(), actor.GetSubject().GetId(); {
	case actor == nil:
		s.addDesign(d)
		known = true
	case actor.Role == director && kind == designKind:
		s.addDesign(d)
		known = s.subjects[designKind][id]
	case actor.Role == engineer && kind == changeKind:
		known = s.addChanges(d, id)
		s.addChanges(d, change(d, id).GetCommission().GetIntegrates()...)
		s.addCandidates(d)
	case actor.Role == implementer && kind == assignmentKind:
		known = s.addAssignment(d, id)
	case actor.Role == reviewer && kind == candidateKind,
		actor.Role == shipper && (kind == candidateKind || kind == releaseKind):
		if c := candidate(d, id); c != nil {
			known = true
			s.addChanges(d, c.Submission.GetChanges()...)
			s.add(candidateKind, id)
			s.add(releaseKind, id)
			s.addCandidates(d)
			s.addBlueprints(d)
		}
	}
	if !known {
		return scope{}, fmt.Errorf("%w: role %q has no commission on %s in this Design", ErrForbidden,
			actor.GetRole(), describe(actor.GetSubject()))
	}
	return s, nil
}

func (s *scope) add(kind v1.SubjectKind, ids ...string) {
	if s.subjects[kind] == nil {
		s.subjects[kind] = make(map[string]bool)
	}
	for _, id := range ids {
		s.subjects[kind][id] = true
	}
}

// addDesign adds every subject.
func (s *scope) addDesign(d *v1.Design) {
	s.whole = true
	if d.Draft != nil {
		s.add(designKind, d.Draft.DesignId)
	}
	for _, a := range d.Agreements {
		s.add(designKind, a.DesignId)
	}
	for _, c := range d.Changes {
		s.add(changeKind, c.Commission.GetId())
	}
	for _, a := range d.Assignments {
		s.add(assignmentKind, a.Brief.GetId())
	}
	for _, c := range d.Candidates {
		s.add(candidateKind, c.Submission.GetId())
		s.add(releaseKind, c.Submission.GetId())
	}
	s.addBlueprints(d)
}

// addBlueprints adds the Blueprints of every agreement revision.
func (s *scope) addBlueprints(d *v1.Design) {
	for _, a := range d.Agreements {
		for _, b := range a.Blueprints {
			s.add(blueprintKind, b.Id)
		}
	}
}

// addChanges adds the named Changes with their Assignments and Blueprints, and reports whether it found any.
func (s *scope) addChanges(d *v1.Design, ids ...string) bool {
	var found bool
	for _, c := range d.Changes {
		if slices.Contains(ids, c.Commission.GetId()) {
			found = true
			s.add(changeKind, c.Commission.GetId())
			s.add(blueprintKind, c.Commission.GetBlueprints()...)
		}
	}
	for _, a := range d.Assignments {
		if s.subjects[changeKind][a.Change] {
			s.add(assignmentKind, a.Brief.GetId())
		}
	}
	return found
}

// addCandidates adds every candidate that assembles a Change in scope, so that the findings of an earlier candidate
// reach whoever corrects or reviews the next.
func (s *scope) addCandidates(d *v1.Design) {
	for _, c := range d.Candidates {
		if slices.ContainsFunc(c.Submission.GetChanges(), func(id string) bool { return s.subjects[changeKind][id] }) {
			s.add(candidateKind, c.Submission.GetId())
			s.add(releaseKind, c.Submission.GetId())
		}
	}
}

// addAssignment adds one Assignment and the Blueprints its Change realizes, but not the Change.
func (s *scope) addAssignment(d *v1.Design, id string) bool {
	a := assignment(d, id)
	if a == nil {
		return false
	}
	s.add(assignmentKind, id)
	s.add(blueprintKind, change(d, a.Change).GetCommission().GetBlueprints()...)
	return true
}

func (s *scope) covers(subject *v1.Subject) bool {
	return s.subjects[subject.GetKind()][subject.GetId()]
}

// sees reports whether the reader is shown a fact about the subject. A fact about the whole Design concerns every role
// except an Implementer, whose brief stands alone.
func (s *scope) sees(subject *v1.Subject) bool {
	return s.whole || s.covers(subject) || subject.GetKind() == designKind && s.actor.GetRole() != implementer
}

// read returns the records in scope. They are shared with d, so the caller copies what it hands out.
func (s *scope) read(d *v1.Design) *v1.Design {
	out := &v1.Design{Generation: d.Generation, Execution: d.Execution, Placement: d.Placement}
	if s.whole {
		out.DirectorSession = d.DirectorSession
		out.Delivered = d.Delivered
		out.Draft = d.Draft
		out.Deliberations = d.Deliberations
	}
	if role := s.actor.GetRole(); role != implementer && role != reviewer {
		out.Audience, out.Scope = d.Audience, d.Scope
	}
	out.Agreements = s.agreements(d)
	out.Changes = keep(d.Changes, func(c *v1.Change) bool { return s.subjects[changeKind][c.Commission.GetId()] })
	out.Assignments = keep(d.Assignments, func(a *v1.Assignment) bool {
		return s.subjects[assignmentKind][a.Brief.GetId()]
	})
	out.Candidates = keep(d.Candidates, func(c *v1.Candidate) bool {
		return s.subjects[candidateKind][c.Submission.GetId()]
	})
	out.Reviews = keep(d.Reviews, func(r *v1.Review) bool { return s.subjects[candidateKind][r.Candidate] })
	out.Releases = keep(d.Releases, func(r *v1.Release) bool { return s.subjects[releaseKind][r.Candidate] })
	out.Incidents = keep(d.Incidents, func(i *v1.ReleaseIncident) bool {
		// The others get what they have to correct as Findings.
		return s.whole || s.actor.GetRole() == shipper && s.subjects[releaseKind][i.Candidate]
	})
	out.Findings = keep(d.Findings, func(f *v1.Finding) bool {
		return s.sees(f.Evidence.GetSubject()) ||
			s.actor.GetRole() == engineer && f.CorrectionChange == s.actor.GetSubject().GetId()
	})
	out.Observations = s.observations(d, out.Findings)

	executions := make(map[string]bool)
	out.Invocations = keep(d.Invocations, func(i *v1.Invocation) bool {
		executions[i.Id] = s.whole || s.covers(i.Subject) || i.Id == s.actor.GetId()
		return executions[i.Id]
	})
	out.History = keep(d.History, func(h *v1.HistoryEntry) bool { return s.sees(h.Subject) || executions[h.Actor] })
	out.Notices = keep(d.Notices, func(n *v1.Notice) bool { return s.whole || executions[n.Recipient] })
	type eventKey struct{ event, question, change string }
	key := func(g *v1.Signal) eventKey { return eventKey{g.GetEvent(), g.GetQuestionId(), g.GetChange()} }
	events := make(map[eventKey]bool)
	out.Waits = keep(d.Waits, func(w *v1.Dependency) bool {
		if !s.whole && !executions[w.Recipient] {
			return false
		}
		events[key(w.Reason)] = true
		return true
	})
	out.Signals = keep(d.Signals, func(g *v1.Signal) bool { return s.whole || events[key(g)] })
	return out
}

// observations returns those the reader sees by their subject and those that a record it sees cites, so that every
// conclusion can be followed to its evidence.
func (s *scope) observations(d *v1.Design, findings []*v1.Finding) []*v1.Observation {
	cited := make(map[string]bool)
	cite := func(ids []string) {
		for _, id := range ids {
			cited[id] = true
		}
	}
	for _, f := range findings {
		cite(f.Evidence.GetObservations())
		for _, r := range f.Dispositions {
			cite(r.Observations)
		}
	}
	// An observation cites only earlier ones, so one pass from the newest follows every chain.
	for _, o := range slices.Backward(d.Observations) {
		if cited[o.Id] || s.sees(o.Evidence.GetSubject()) {
			cited[o.Id] = true
			cite(o.Evidence.GetObservations())
		}
	}
	// A single Reviewer may follow a prior independent Review's evidence.
	// Never expose a project author's capture, even through a cited ID.
	independent := make(map[string]bool)
	if s.actor.GetRole() == reviewer {
		for _, i := range d.Invocations {
			if i.Role == reviewer {
				independent[i.Id] = true
			}
		}
	}
	return keep(d.Observations, func(o *v1.Observation) bool {
		return cited[o.Id] &&
			(s.actor.GetRole() != reviewer || len(o.Argv) == 0 && o.Origin != "capture" || independent[o.Actor])
	})
}

// agreements returns every revision to the owner and the Director. Another role is shown the revision it was
// commissioned under and any later one, cut down to its Blueprints.
func (s *scope) agreements(d *v1.Design) []*v1.AgreeRequest {
	if s.whole {
		return slices.Clone(d.Agreements)
	}
	var out []*v1.AgreeRequest
	for _, a := range d.Agreements[max(inForce(d, s.actor.Generation), 0):] {
		a = proto.CloneOf(a)
		a.Blueprints = keep(a.Blueprints, func(b *v1.Blueprint) bool { return s.subjects[blueprintKind][b.Id] })
		a.Profiles = nil
		if s.actor.Role == implementer {
			a.Intent, a.Repository, a.Artifact, a.Destinations, a.AuthorizeWork = "", "", "", nil, false
		}
		out = append(out, a)
	}
	return out
}

// inForce returns the index of the agreement that governs a generation, or -1 when there is none.
func inForce(d *v1.Design, generation int64) int {
	for i, a := range slices.Backward(d.Agreements) {
		if a.ExpectedGeneration < generation {
			return i
		}
	}
	return -1
}

func change(d *v1.Design, id string) *v1.Change {
	return first(d.Changes, func(c *v1.Change) bool { return c.Commission.GetId() == id })
}

func assignment(d *v1.Design, id string) *v1.Assignment {
	return first(d.Assignments, func(a *v1.Assignment) bool { return a.Brief.GetId() == id })
}

func candidate(d *v1.Design, id string) *v1.Candidate {
	return first(d.Candidates, func(c *v1.Candidate) bool { return c.Submission.GetId() == id })
}

func first[T any](items []*T, match func(*T) bool) *T {
	if i := slices.IndexFunc(items, match); i >= 0 {
		return items[i]
	}
	return nil
}

func keep[T any](items []*T, match func(*T) bool) []*T {
	var out []*T
	for _, item := range items {
		if match(item) {
			out = append(out, item)
		}
	}
	return out
}

// describe names a subject for a refusal.
func describe(subject *v1.Subject) string {
	return fmt.Sprintf("%s %q", kindName(subject), subject.GetId())
}

func kindName(subject *v1.Subject) string {
	return strings.ToLower(strings.TrimPrefix(subject.GetKind().String(), "SUBJECT_KIND_"))
}

// CanRead applies the Observation reader's scope to a command before its result exists.
func CanRead(d *v1.Design, actor *v1.Invocation, subject *v1.Subject) bool {
	return ReadableSubjects(d, actor)(subject)
}

// ReadableSubjects applies CanRead to a batch of subjects with one commission lookup.
func ReadableSubjects(d *v1.Design, actor *v1.Invocation) func(*v1.Subject) bool {
	s, err := commission(d, actor)
	return func(subject *v1.Subject) bool { return err == nil && s.sees(subject) }
}
