package acceptance

import (
	"fmt"
	"slices"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// requested is the reason of an Item whose Work is outstanding.
const requested = "requested"

// proof is one effective check result and the inputs it actually had.
type proof struct {
	Proof

	signature string
	host      string
	passed    bool
	reason    string
	// unplaced marks a check from before attempts recorded where a check ran. Only its own Candidate can use it.
	unplaced bool
}

// lookup finds an attempt or Observation by ID. IDs are unique only within one record.
type lookup struct {
	attempts     []*v1.CommandAttempt
	observations []*v1.Observation
}

func (r lookup) attempt(id string) *v1.CommandAttempt {
	for _, a := range r.attempts {
		if id != "" && a.Id == id {
			return a
		}
	}
	return nil
}

func (r lookup) observation(id string) *v1.Observation {
	for _, o := range r.observations {
		if id != "" && o.Id == id {
			return o
		}
	}
	return nil
}

// recorded returns the records that can hold the results of a subject.
func (in Inputs) recorded(id Ref) lookup {
	r := lookup{attempts: in.Evidence.Attempts, observations: in.Evidence.Observations}
	for _, d := range in.Designs {
		if id.Design != "" && designID(d.Design) == id.Design {
			r.attempts = slices.Concat(d.Design.Attempts, r.attempts)
			r.observations = slices.Concat(d.Design.Observations, r.observations)
		}
	}
	return r
}

// result reads one check Observation for the subject and revision it was run on.
func (r lookup) result(id Ref, revision, observation, sig string) proof {
	p := proof{Proof: Proof{Subject: id, Observation: observation}, signature: sig}
	o := r.observation(observation)
	if o == nil {
		p.reason = "Observation " + observation + " is not in the record"
		return p
	}
	p.Revision = o.Revision
	a := r.attempt(o.Attempt)
	if p.unplaced = o.Attempt == ""; p.unplaced {
		a = &v1.CommandAttempt{Actor: o.Actor, Ended: o.UnixMillis, Manifest: &v1.InputManifest{}}
	} else if a == nil || a.Observation != o.Id || a.Manifest.GetRevision() != o.Revision {
		p.reason = "no attempt records the environment of " + observation
		return p
	}
	p.host, p.Environment = a.Host, a.Manifest.Environment
	sub := o.Evidence.GetSubject()
	if sub.GetKind() != v1.SubjectKind_SUBJECT_KIND_CANDIDATE || sub.GetId() != id.Candidate || o.Revision != revision {
		p.reason = observation + " examined another subject"
		return p
	}
	p.passed, p.reason = outcome(o, a)
	return p
}

// outcome says whether a run by the controller passed, and why.
func outcome(o *v1.Observation, a *v1.CommandAttempt) (bool, string) {
	switch {
	case o.Actor != controllerActor || a.Actor != controllerActor:
		return false, o.Id + " is a report, not a check the controller ran"
	case a.Cancel != "" || a.Ended == 0 || o.ExitCode == nil || *o.ExitCode < 0:
		return false, o.Id + " has no certain outcome"
	case *o.ExitCode != 0:
		return false, fmt.Sprintf("%s failed with exit status %d", o.Id, *o.ExitCode)
	}
	return true, o.Id + " passed"
}

// effective returns the Observation that fills each check of the current agreement for a Candidate.
func (o origin) effective() []string {
	slots := make([]string, len(o.agreement.Checks))
	for _, seen := range o.design.Observations {
		if !slices.Contains(o.candidate.Checks, seen.Id) {
			continue
		}
		if n := o.position(seen.Generation, seen.Id); n >= 0 {
			slots[n] = seen.Id
		}
	}
	return slots
}

// proofs lists the effective result of every check in the records. A retry replaces what it retried.
func (l *Ledger) proofs(in Inputs) []proof {
	var all []proof
	for _, record := range in.Designs {
		d := record.Design
		if d.GetGeneration() < 1 || d.Generation != int64(len(d.Agreements)) {
			continue
		}
		agreement := d.Agreements[d.Generation-1]
		records := lookup{attempts: d.Attempts, observations: d.Observations}
		for _, k := range d.Candidates {
			id := Ref{Design: designID(d), Candidate: k.GetSubmission().GetId()}
			at := origin{design: d, agreement: agreement, candidate: k}
			for n, observation := range at.effective() {
				if observation != "" {
					sig := signature(KindCheck, agreement.Checks[n], occurrence(agreement.Checks, n))
					all = append(all, records.result(id, k.Revision, observation, sig))
				}
			}
		}
	}
	return append(all, l.dispatched(in)...)
}

// dispatched lists the results recorded under Work IDs.
func (l *Ledger) dispatched(in Inputs) []proof {
	var all []proof
	at := map[string]int{}
	for _, w := range l.Work {
		if w.Kind == KindReview {
			continue
		}
		records := in.recorded(w.Subject)
		a := records.attempt(w.ID)
		if a.GetEnded() == 0 || a.GetObservation() == "" {
			continue
		}
		p := records.result(w.Subject, w.Revision, a.Observation, w.Obligation.Signature)
		slot := short(w.Subject, w.Revision, w.Obligation.ID)
		if n, ok := at[slot]; ok {
			all[n] = p
			continue
		}
		at[slot] = len(all)
		all = append(all, p)
	}
	return all
}

// open returns the outstanding Work for an Item, or an empty ID. Work whose attempt has ended waits for no result.
func (l *Ledger) open(in Inputs, key string, kind Kind, obligation string) string {
	for _, w := range slices.Backward(l.Work) {
		if w.Key == key && w.Kind == kind && w.Obligation.ID == obligation && w.Settled == 0 &&
			in.recorded(w.Subject).attempt(w.ID).GetEnded() == 0 {
			return w.ID
		}
	}
	return ""
}

func (e Environment) covers(host, version string) bool {
	return host == e.Host && version != "" && (version == e.Version || slices.Contains(e.preserved, version))
}

// covers reports whether a result came from the obligation's environment, or from one the owner kept checks from.
func (s Subject) covers(o Obligation, p proof) bool {
	return slices.ContainsFunc(s.Sources, func(source Source) bool {
		e := source.Environment
		return e.Host == o.Host && e.Version == o.Environment && e.covers(p.host, p.Environment)
	})
}

// examination derives one subject's Items.
type examination struct {
	ledger  *Ledger
	in      Inputs
	subject Subject
	key     string
	proofs  []proof
	origins []origin
}

// check explains one obligation. The subject's own result decides whenever there is one.
func (x examination) check(o Obligation) Item {
	i := Item{Kind: o.Kind, Obligation: o, Standing: Missing, Reason: "never run on this subject"}
	i.Work = x.ledger.open(x.in, x.key, o.Kind, o.ID)
	running := i.Work != "" || x.running(o)
	var elsewhere []proof
	for _, p := range x.proofs {
		if p.signature != o.Signature {
			continue
		}
		own := p.Subject == x.subject.Ref
		if !x.subject.covers(o, p) && (!own || !p.unplaced) {
			if own {
				i.Reason = fmt.Sprintf("%s ran in environment %q on %q, not %q on %q", p.Observation,
					p.Environment, p.host, o.Environment, o.Host)
			}
			continue
		}
		if own {
			i.Proof, i.Applicability, i.Reason, i.Standing = p.Proof, Exact, p.reason, Failed
			switch {
			case p.passed:
				i.Standing, i.Work = Satisfied, ""
			case running:
				i.Standing, i.Reason = Pending, "retrying after "+p.reason
			}
			return i
		}
		if p.Revision == x.subject.Revision {
			elsewhere = append(elsewhere, p)
		}
	}
	return x.reuse(i, elsewhere, running)
}

// reuse looks for a result that already establishes the obligation before calling it pending or missing.
func (x examination) reuse(i Item, elsewhere []proof, running bool) Item {
	if len(elsewhere) > 0 {
		if !slices.ContainsFunc(elsewhere, func(p proof) bool { return !p.passed }) {
			i.Standing, i.Applicability, i.Proof, i.Work = Satisfied, Exact, elsewhere[0].Proof, ""
			i.Reason = elsewhere[0].reason + " on the same revision and environment"
			return i
		}
		i.Reason = "results on the same revision and environment include a failure"
	}
	if running {
		i.Standing, i.Reason = Pending, requested
	}
	return i
}

// running reports whether the controller is already running a Candidate's own check.
func (x examination) running(o Obligation) bool {
	if x.subject.Design == "" || o.Kind != KindCheck {
		return false
	}
	at := x.origins[0]
	owes := func(n int) bool {
		return n >= 0 &&
			slices.ContainsFunc(o.Owed, func(s Slot) bool { return s.Design == x.subject.Design && s.Index == n })
	}
	k := at.candidate
	if k.RunningCheck != "" && owes(at.position(at.design.Generation, k.RunningCheck)) {
		return true
	}
	return slices.ContainsFunc(at.design.Attempts, func(a *v1.CommandAttempt) bool {
		return a.Subject.GetId() == k.Submission.Id && a.Ended == 0 && a.Origin == "shipping" &&
			a.Manifest.GetRevision() == k.Revision && owes(at.position(a.Agreement, a.Id))
	})
}

// review explains a Candidate's own Review the way the controller concludes it.
func (o origin) review() Item {
	i := Item{Kind: KindReview, Standing: Missing, Reason: "no Review of this submission"}
	for _, r := range slices.Backward(o.design.Reviews) {
		if r.Candidate == o.candidate.Submission.Id && r.Generation == o.candidate.Generation {
			i.Proof = Proof{Subject: o.pin.Ref, Execution: r.Execution, Revision: o.pin.Revision}
			i.conclude(r)
			break
		}
	}
	return i
}

func (i *Item) conclude(r *v1.Review) {
	i.Applicability = Exact
	switch {
	case r.Conclusion == v1.Conclusion_CONCLUSION_ACCEPTED:
		i.Standing, i.Reason = Satisfied, "accepted by "+r.Execution
	case r.Conclusion == v1.Conclusion_CONCLUSION_UNSPECIFIED && r.Sealed == 0:
		i.Standing, i.Reason, i.Applicability = Pending, "Review in progress "+r.Stage, ""
	case r.Conclusion == v1.Conclusion_CONCLUSION_CHANGES_REQUESTED:
		i.Standing, i.Reason = Failed, "changes requested by "+r.Execution
	default:
		i.Standing, i.Reason = Failed, "inconclusive "+r.Gap
	}
}

// verdict explains the Review of an Assembly. Nobody else has checked that its author is independent of the work, so
// that is part of the derivation.
func (x examination) verdict() Item {
	i := Item{Kind: KindReview, Standing: Missing, Reason: "no verdict on this combination"}
	i.Work = x.ledger.open(x.in, x.key, KindReview, "")
	var last *v1.Review
	for _, r := range x.in.Evidence.Reviews {
		if r.Candidate == x.subject.Candidate {
			last = r
		}
	}
	if last == nil {
		if i.Work != "" {
			i.Standing, i.Reason = Pending, requested
		}
		return i
	}
	i.Proof = Proof{Subject: x.subject.Ref, Execution: last.Execution, Revision: x.subject.Revision}
	i.conclude(last)
	if i.Standing == Satisfied {
		if why := x.unfit(last); why != "" {
			i.Standing, i.Reason = Failed, why
		}
	}
	if i.Standing != Pending {
		i.Work = ""
	}
	return i
}

// unfit says why an accepting Review cannot accept the combination.
func (x examination) unfit(r *v1.Review) string {
	if x.subject.Policy.Bounded && (r.Stage == "" || r.Sealed == 0) {
		return "the verdict did not come from a sealed bounded Review"
	}
	n := slices.IndexFunc(x.in.Evidence.Invocations, func(i *v1.Invocation) bool {
		return r.Execution != "" && i.Id == r.Execution
	})
	if n < 0 {
		return "no execution is recorded for the verdict"
	}
	i := x.in.Evidence.Invocations[n]
	if i.Role != "Reviewer" || i.Subject.GetKind() != v1.SubjectKind_SUBJECT_KIND_CANDIDATE ||
		i.Subject.GetId() != x.subject.Candidate || i.Base != x.subject.Revision {
		return "the verdict's execution did not review this combination"
	}
	for _, o := range x.origins {
		for _, ch := range o.design.Changes {
			if ch.Engineer == i.Id {
				return "the verdict came from an Engineer of a source Design"
			}
		}
	}
	return ""
}
