package delivery

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/vada/internal/delivery/knowledge"
	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
)

// A failed policy check establishes only that this assembly failed this
// obligation. Its Engineer investigates the cause. Save the route with
// the receipt so replay cannot start a second correction.
func (s *state) failedShippingCheck(k *v1.Candidate, o *v1.Observation) {
	ch := s.change(k.Assembler)
	source := o.Id
	if s.combination() != nil {
		source = "check/" + o.Id
		s.Findings = append(s.Findings, &v1.Finding{
			Id:               source,
			Actor:            controllerActor,
			Generation:       s.Generation,
			UnixMillis:       o.UnixMillis,
			Revision:         k.Revision,
			CorrectionActor:  controllerActor,
			CorrectionChange: ch.Commission.Id,
			Evidence: &v1.Evidence{
				Subject:      o.Evidence.Subject,
				Observations: []string{o.Id},
				Text: fmt.Sprintf(
					"Release check %s exited %d on %s. Inspect the attempt and test the affected interaction.",
					o.Id,
					o.GetExitCode(),
					k.Revision,
				),
			},
		})
	}
	s.returnForCorrection(ch, source, "shipping check failed")
}

const correctionEvent = "correction:"

// Only the combined Director can route a Finding held on this record.
// Other delegated questions still go through the lead source.
func (s *state) correctionQuestion(i *v1.Invocation, q *v1.Signal) bool {
	id, ok := strings.CutPrefix(q.Event, correctionEvent)
	if !ok || s.combination() == nil || i.GetRole() != shipper {
		return false
	}
	f := s.finding(id)
	return f != nil && f.Actor == i.Id && f.Evidence.GetSubject().GetId() == i.Subject.Id && f.Revision == i.Base
}

// Restore only the question of the responsible Shipper with its still
// pending wait. A matching event name alone cannot transfer an owner notice.
func (s *state) pendingCorrectionNotice(n *v1.Notice) bool {
	return n.QuestionId != "" && slices.ContainsFunc(s.Waits, func(w *v1.Dependency) bool {
		return w.Recipient == n.Source && w.Reason.QuestionId == n.QuestionId &&
			n.Cause == "question "+w.Reason.Event &&
			s.correctionQuestion(s.questionAsker(w), w.Reason)
	})
}

func (s *state) returnCombination(d *v1.Invocation, ch *v1.Change, f *v1.Finding) error {
	k := s.candidate(ch.Candidate)
	if !s.current(k) || f.Generation != s.Generation || f.Revision != "" && f.Revision != k.Revision {
		return stale("select a Finding on the current assembly")
	}
	r := s.release(ch.Candidate)
	if r != nil && !s.beforePublication(r) {
		return stale("reconcile publication and any uncertain effects before replacing this Release")
	}
	if s.invocation(f.Actor).GetRole() == shipper {
		if r == nil || f.Evidence.GetSubject().GetId() != r.Candidate || f.Revision != k.Revision ||
			len(s.probes(f)) == 0 {
			return stale("cite a Shipper readback on this assembly")
		}
	}
	if r == nil {
		return nil
	}
	s.withdraw(r)
	s.endCorrectionWait(d, r, f)
	return nil
}

// The superseded Shipper has no work to resume. Its wait ends in
// the same transaction as the Director's decision.
func (s *state) endCorrectionWait(d *v1.Invocation, r *v1.Release, f *v1.Finding) {
	for _, w := range s.Waits {
		if pendingWait(w) && w.Recipient == r.Execution && w.Reason.Event == correctionEvent+f.Id {
			s.retireReminder(d, w.Reason)
			w.Satisfied, w.Inline = true, true
		}
	}
}

const dispatchWithheld = "withheld"

func (s *state) beforePublication(r *v1.Release) bool {
	if r.Released || r.SourceEvidence != nil || len(r.Attempts) > 0 || len(r.Transitions) > 0 ||
		s.unknown(r.Candidate) {
		return false
	}
	return !slices.ContainsFunc(s.Attempts, func(a *v1.CommandAttempt) bool {
		return a.Subject.GetId() == r.Candidate && deliveryAttempt(a) &&
			(a.Ended == 0 || a.Origin == deliveryCommand && a.Cancel != dispatchWithheld)
	})
}

// Finish an active correction and its checks before replanning against a
// new target. The dispatch gate still checks main, holds and each source.
func (s *state) finishingCorrection() bool {
	if s == nil || s.combination() == nil || s.Execution != active || s.closed() {
		return false
	}
	if s.awaitingCorrection() {
		return true
	}
	ch := s.change(combinationChange)
	if len(s.Reviews) != 0 || len(s.Candidates) == 0 {
		return false
	}
	if live(s.invocation(ch.GetEngineer())) {
		return true
	}
	k := s.candidate(ch.GetCandidate())
	if !s.publishable(k) || k.Previous == "" {
		return false
	}
	for n, command := range s.agreement().Checks {
		a := s.attempt(s.shippingID(k, n, command))
		if a.GetStatus().GetPhase() != passed {
			return a.GetEnded() == 0
		}
	}
	return false
}

func (s *state) awaitingCorrection() bool {
	return slices.ContainsFunc(s.Waits, func(w *v1.Dependency) bool {
		return pendingWait(w) && w.Reason.QuestionId != "" && s.correctionQuestion(s.questionAsker(w), w.Reason)
	})
}

func (s *state) probes(f *v1.Finding) []*v1.Observation {
	var out []*v1.Observation
	for _, id := range f.Evidence.GetObservations() {
		o := observation(s.Design, id)
		if o.GetOrigin() == deliveryRead && o.Revision == f.Revision &&
			o.Evidence.GetSubject().GetId() == f.Evidence.GetSubject().GetId() {
			out = append(out, o)
		}
	}
	return out
}

// Only the same ordered sources inherit the independent retest. Carry
// the original counterexample under its origin, never the command grant,
// execution or a passing result as evidence on the new target.
func (c *Controller) carryRetests(ctx context.Context, s, from *state) error {
	if !sameSources(from, s) {
		return nil
	}
	named := func(id string) string {
		if reserved(id) {
			return id
		}
		return from.id + "/" + id
	}
	for _, f := range from.Findings {
		if f.CorrectionChange != combinationChange {
			continue
		}
		probes := from.probes(f)
		if len(probes) == 0 {
			continue
		}
		next := proto.CloneOf(f)
		next.Id = named(f.Id)
		next.Evidence.Subject = subject(changeKind, combinationChange)
		next.Evidence.Observations = nil
		for _, probe := range probes {
			id := named(probe.Id)
			next.Evidence.Observations = append(next.Evidence.Observations, id)
			if observation(s.Design, id) != nil {
				continue
			}
			o := proto.CloneOf(probe)
			if err := c.restoreOutput(ctx, from, o); err != nil {
				return err
			}
			o.Id, o.Attempt = id, ""
			o.Evidence.Subject = next.Evidence.Subject
			o.Evidence.Observations = nil
			s.Observations = append(s.Observations, o)
		}
		s.Findings = append(s.Findings, next)
	}
	return nil
}

// The Shipper judges the interaction, linking the counterexample to a
// successful independent probe in the new accepted checkout. An Engineer's
// report or a bare passing command alone cannot establish that link.
func (s *state) checkRetests(k *v1.Candidate) error {
	if s.combination() == nil {
		return nil
	}
	if s.awaitingCorrection() {
		return stale("await the Director's correction decision")
	}
	for _, f := range s.Findings {
		if f.CorrectionChange != combinationChange {
			continue
		}
		if probes := s.probes(f); len(probes) > 0 && !s.retested(probes, k) {
			return stale(
				"retest " + f.Id + " on " + k.Revision + " and record an observation citing the original probe and passing readback",
			)
		}
	}
	return nil
}

func (s *state) retested(probes []*v1.Observation, k *v1.Candidate) bool {
	for _, o := range s.Observations {
		if o.Origin != knowledge.Reported || o.Revision != k.Revision ||
			o.Evidence.GetSubject().GetId() != k.Submission.Id {
			continue
		}
		i := s.invocation(o.Actor)
		if i.GetRole() != shipper || i.Subject.Id != k.Submission.Id || i.Base != k.Revision {
			continue
		}
		cited := o.Evidence.Observations
		if slices.ContainsFunc(probes, func(probe *v1.Observation) bool { return slices.Contains(cited, probe.Id) }) &&
			slices.ContainsFunc(cited, func(id string) bool { return s.passingRetest(k, id) }) {
			return true
		}
	}
	return false
}

func (s *state) passingRetest(k *v1.Candidate, id string) bool {
	a := s.attempt(id)
	return a != nil && a.Origin == deliveryRead && a.Observation == id && a.ReleaseBatch == s.id &&
		a.Subject.Id == k.Submission.Id && a.Manifest.Revision == k.Revision &&
		a.Manifest.Environment == s.Environment.GetVersion() && a.Status.Phase == passed
}

// A new Candidate ID alone cannot repair a failed input. A disposition
// can explain why a fresh attempt on the same commit now makes sense.
func (s *state) unchangedCorrection(k *v1.Candidate) bool {
	return k.Previous != "" && slices.ContainsFunc(s.Findings, func(f *v1.Finding) bool {
		return f.CorrectionChange == combinationChange && f.Revision == k.Revision &&
			f.Evidence.GetSubject().GetId() == k.Previous &&
			int64(len(f.Dispositions)) == f.DispositionsBeforeCorrection
	})
}
