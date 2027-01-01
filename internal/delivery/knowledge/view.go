package knowledge

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
)

const (
	partIndex        = "index"
	partAgreement    = "agreement"
	partWork         = "work"
	partObservations = "observations"
	partFindings     = "findings"
	partHistory      = "history"
	partReleases     = "releases"
)

// headline is the most characters of one text that an index repeats.
const headline = 160

// View returns a copy of what the actor may read of d, or of anything in it for the owner, who is a nil actor. Every
// view carries the Design's current generation and execution intent.
//
// The parts are index, agreement, work, observations, findings, history and releases. An empty part is the index for a
// role and the whole record for the owner. The index holds what a successor needs to resume: the current agreement, the
// work, what is known, and the waits and notices still outstanding. It shortens long texts, ending them with "…", and
// leaves out lists of files, commands and artifacts. The other parts hold their records in full.
//
// An id selects the records of the part with that identity. A Review and a Release answer to their candidate, a Review
// and an Assignment to their execution, a wait and a signal to their event, a History entry to its operation, and an
// agreement to its operation or to one of its Blueprints.
func View(d *v1.Design, actor *v1.Invocation, part, id string) (*v1.Design, error) {
	s, err := commission(d, actor)
	if err != nil {
		return nil, err
	}
	if part == "" && id == "" && actor == nil {
		return proto.CloneOf(d), nil
	}
	if part == "" && actor != nil {
		part = partIndex
	}
	out, err := section(s.read(d), part)
	if err != nil {
		return nil, err
	}
	if id != "" {
		if out = named(out, id); out == nil {
			return nil, s.missing(d, part, id)
		}
	}
	out = proto.CloneOf(out)
	if len(out.Invocations) > 0 {
		joinScopeReports(d, out.Invocations)
	}
	if part == partIndex {
		const recentObservations = 16
		out.ObservationCount = int64(len(out.Observations))
		out.Observations = out.Observations[max(len(out.Observations)-recentObservations, 0):]
		compact(out, actor.GetRole())
	}
	return out, nil
}

// missing explains why a part has no record with the id: it is outside the actor's commission, or it does not exist.
func (s *scope) missing(d *v1.Design, part, id string) error {
	owner, err := commission(d, nil)
	if err != nil {
		return err
	}
	all, err := section(owner.read(d), part)
	if err != nil {
		return err
	}
	if named(all, id) != nil {
		return s.outside(part+" record", id)
	}
	if part == "" {
		return fmt.Errorf("%w: the Design has no record %q", ErrNotFound, id)
	}
	return fmt.Errorf(
		"%w: %s has no record %q; read %s without an id to list what it holds",
		ErrNotFound,
		part,
		id,
		part,
	)
}

// section returns the records of one part of d, sharing them. It may reuse d, which scope.read made for this call.
func section(d *v1.Design, part string) (*v1.Design, error) {
	out := &v1.Design{Generation: d.Generation, Execution: d.Execution}
	switch part {
	case "":
		return d, nil
	case partIndex:
		d.Agreements = d.Agreements[max(len(d.Agreements)-1, 0):]
		d.Waits = keep(d.Waits, func(w *v1.Dependency) bool { return !w.Satisfied && w.SupersededBy == 0 })
		d.Notices = keep(d.Notices, func(n *v1.Notice) bool { return !n.Acknowledged && n.SupersededBy == 0 })
		d.Incidents = keep(d.Incidents, func(i *v1.ReleaseIncident) bool { return i.Resolved == 0 })
		d.History, d.Signals = nil, nil
		return d, nil
	case partAgreement:
		out.Agreements, out.Audience = d.Agreements, d.Audience
		out.Draft = d.Draft
	case partWork:
		out.Changes, out.Assignments, out.Candidates = d.Changes, d.Assignments, d.Candidates
		out.Reviews, out.Invocations = d.Reviews, d.Invocations
		out.Waits, out.Signals, out.Notices = d.Waits, d.Signals, d.Notices
	case partObservations:
		out.Observations = d.Observations
	case partFindings:
		out.Findings = d.Findings
	case partHistory:
		out.History = d.History
	case partReleases:
		out.Releases, out.Delivered, out.Scope = d.Releases, d.Delivered, d.Scope
		out.Incidents = d.Incidents
	default:
		return nil, fmt.Errorf("%w: no part %q; the parts are %s, %s, %s, %s, %s, %s and %s", ErrInvalid, part,
			partIndex, partAgreement, partWork, partObservations, partFindings, partHistory, partReleases)
	}
	return out, nil
}

// named returns the records of d with the identity id, or nil when there are none.
func named(d *v1.Design, id string) *v1.Design {
	none := &v1.Design{Generation: d.Generation, Execution: d.Execution}
	out := proto.CloneOf(none)
	if d.Draft.GetOperationId() == id {
		out.Draft = d.Draft
	}
	for _, a := range d.Agreements {
		blueprints := keep(a.Blueprints, func(b *v1.Blueprint) bool { return b.Id == id })
		if a.OperationId != id && len(blueprints) == 0 {
			continue
		}
		if a.OperationId != id {
			a = proto.CloneOf(a)
			a.Blueprints = blueprints
		}
		out.Agreements = append(out.Agreements, a)
	}
	out.Changes = keep(d.Changes, func(c *v1.Change) bool { return c.Commission.GetId() == id })
	out.Assignments = keep(d.Assignments, func(a *v1.Assignment) bool {
		return a.Brief.GetId() == id || a.Execution == id
	})
	out.Candidates = keep(d.Candidates, func(c *v1.Candidate) bool { return c.Submission.GetId() == id })
	out.Reviews = keep(d.Reviews, func(r *v1.Review) bool { return r.Candidate == id || r.Execution == id })
	out.Releases = keep(d.Releases, func(r *v1.Release) bool { return r.Candidate == id })
	out.Incidents = keep(d.Incidents, func(i *v1.ReleaseIncident) bool {
		return i.Id == id || i.Candidate == id || slices.ContainsFunc(i.Designs, func(m *v1.ShippingMember) bool {
			return m.Candidate == id
		})
	})
	out.Observations = keep(d.Observations, func(o *v1.Observation) bool { return o.Id == id })
	out.Findings = keep(d.Findings, func(f *v1.Finding) bool { return f.Id == id })
	out.Invocations = keep(d.Invocations, func(i *v1.Invocation) bool { return i.Id == id })
	out.History = keep(d.History, func(h *v1.HistoryEntry) bool { return h.OperationId == id })
	out.Waits = keep(d.Waits, func(w *v1.Dependency) bool { return w.Reason.GetEvent() == id })
	out.Signals = keep(d.Signals, func(g *v1.Signal) bool { return g.Event == id })
	out.Notices = keep(d.Notices, func(n *v1.Notice) bool { return n.Id == id })
	if proto.Equal(out, none) {
		return nil
	}
	return out
}

// compact turns a private copy of the records into an index of them.
func compact(d *v1.Design, role string) {
	compactAgreements(d.Agreements)
	if d.Draft != nil {
		compactAgreements([]*v1.AgreeRequest{d.Draft})
	}
	for _, r := range d.Reviews {
		r.Plan = nil
		r.Delta = nil
		shorten(&r.Gap, &r.Risk)
	}
	for _, review := range d.Deliberations {
		review.Request, review.Assignments, review.Findings = nil, nil, nil
		shorten(&review.ScopeResolution)
		if summary := review.Synthesis; summary != nil {
			summary.Resolutions = nil
			shorten(&summary.Summary, &summary.Extras)
		}
	}
	compactWork(d)
	compactKnowledge(d)
	for _, i := range d.Invocations {
		i.Profile, i.Paths = "", nil
		if t := i.ReviewTask; t != nil {
			t.ScopeReport, t.Expectations = nil, ""
			t.Verdicts = nil
			t.Routes = nil
		}
		// A Reviewer derives its challenges before it reads the author's account, which stays in the work part.
		if role == reviewer && (i.Role == engineer || i.Role == implementer) {
			i.Summary = ""
		}
		shorten(&i.Summary, &i.Fault, &i.Consultation)
	}
}

func compactAgreements(agreements []*v1.AgreeRequest) {
	for _, a := range agreements {
		a.Repository, a.Artifact, a.Checks, a.Profiles = "", "", nil, nil
		shorten(&a.Intent, &a.Constraints)
		for _, b := range a.Blueprints {
			b.References = nil
			shorten(&b.Expected)
		}
	}
}

func compactWork(d *v1.Design) {
	for _, c := range d.Changes {
		if c.Commission != nil {
			c.Commission.Owned = nil
			shorten(&c.Commission.Objective)
		}
		for _, condition := range c.Conditions {
			shorten(&condition.Reason)
		}
	}
	for _, a := range d.Assignments {
		a.Paths = nil
		if a.Brief != nil {
			a.Brief.Owned = nil
			shorten(&a.Brief.Title, &a.Brief.Brief)
		}
	}
	for _, c := range d.Candidates {
		if c.Submission != nil {
			c.Submission.Inputs = nil
		}
	}
	for _, r := range d.Releases {
		compactRelease(r)
	}
	for _, i := range d.Incidents {
		i.Evidence, i.Actions = nil, nil
		shorten(&i.Observed)
	}
	for _, w := range d.Waits {
		if w.Reason != nil {
			shorten(&w.Reason.Detail)
		}
	}
	if d.Delivered != nil {
		shorten(&d.Delivered.Explanation, &d.Delivered.Limitations)
	}
}

func compactRelease(r *v1.Release) {
	compactGuidance(r)
	// The part assurance has the plan in force and part releases every plan.
	r.Plans = nil
	for _, a := range r.Assessments {
		shorten(&a.Explanation)
	}
	for _, e := range r.Attempts {
		shorten(&e.Uncertainty)
	}
}

// compactGuidance keeps the names of the instructions in force. The guidance part has the rest.
func compactGuidance(r *v1.Release) {
	r.Guidance = r.Guidance[max(len(r.Guidance)-1, 0):]
	for _, g := range r.Guidance {
		for n, document := range g.Documents {
			g.Documents[n] = &v1.GuidanceDocument{Path: document.Path, Source: document.Source}
		}
		shorten(&g.Reason)
	}
}

func compactKnowledge(d *v1.Design) {
	for _, o := range d.Observations {
		o.Argv, o.Artifacts = nil, nil
		if o.Evidence != nil {
			shorten(&o.Evidence.Text, &o.Evidence.Limitations)
		}
	}
	for _, f := range d.Findings {
		f.Claim = nil
		if f.Evidence != nil {
			f.Evidence.Artifacts = nil
			shorten(&f.Evidence.Text, &f.Evidence.Limitations)
		}
		for _, r := range f.Dispositions {
			shorten(&r.Explanation)
		}
	}
}

// shorten cuts each text to a headline and marks the cut.
func shorten(texts ...*string) {
	for _, text := range texts {
		if utf8.RuneCountInString(*text) > headline {
			*text = string([]rune(*text)[:headline-1]) + "…"
		}
	}
}

// joinScopeReports consults the full record even when a named work read selects
// just one Reviewer. A retry may reuse an already sealed sibling.
func joinScopeReports(d *v1.Design, calls []*v1.Invocation) {
	const scopeStage = "scope"
	const reviewerCount = 2
	isScope := func(i *v1.Invocation) bool { return i.GetReviewTask().GetStage() == scopeStage }
	if !slices.ContainsFunc(calls, isScope) {
		return
	}
	sealed := map[string]bool{}
	for _, i := range d.Invocations {
		if isScope(i) {
			sealed[i.Id] = CompleteScopeReport(i)
		}
	}
	joined := map[string]bool{}
	check := func(ids []string) {
		var pair []string
		for _, id := range ids {
			if sealed[id] {
				pair = append(pair, id)
			}
		}
		if len(pair) == reviewerCount {
			joined[pair[0]], joined[pair[1]] = true, true
		}
	}
	for _, draft := range d.Deliberations {
		check(draft.ScopeReviewers)
	}
	for _, review := range d.Reviews {
		check(review.Assignments)
	}
	for _, i := range calls {
		if isScope(i) && !joined[i.Id] {
			i.Summary, i.ReviewTask.Expectations, i.ReviewTask.ScopeReport = "", "", nil
		}
	}
}

// CompleteScopeReport is the shared boundary for revealing an opinion and
// using it to decide whether the reviewed work can advance.
func CompleteScopeReport(i *v1.Invocation) bool {
	t := i.GetReviewTask()
	return t.GetStage() == "scope" && i.State == "ended" && !i.Stopped && i.Fault == "" &&
		i.Status == "done" && strings.TrimSpace(i.Summary) != "" && t.Sealed != 0 &&
		t.Expectations != "" && t.ScopeReport != nil
}
