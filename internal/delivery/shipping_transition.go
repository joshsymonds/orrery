package delivery

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/joshsymonds/orrery/internal/delivery/assurance"
	"github.com/joshsymonds/orrery/internal/delivery/obligation"
	"github.com/joshsymonds/orrery/internal/delivery/rollout"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// planTransition records a guarded operation that a Shipper plans for its own
// Release. It answers with the identity that the operation keeps everywhere,
// which the Shipper can wait for.
func (c *Controller) planTransition(
	ctx context.Context,
	s *state,
	i *v1.Invocation,
	m *v1.TransitionProposal,
	out *v1.ActResponse,
) error {
	r, k := s.release(i.Subject.Id), s.candidate(i.Subject.Id)
	t := proposed(m)
	if r == nil || r.Execution != i.Id || !s.publishable(k) && !t.Undoes() {
		return denied("propose an operation only for the Release you carry out, while its Candidate stays accepted")
	}
	if t.Step != "" {
		for _, change := range t.Changes {
			if !assurance.Changes(r, t.Step, change.Key()) {
				return invalid("step " + t.Step + " of the plan does not change " + change.Key() +
					"; name the step that does, or revise the plan first")
			}
		}
	}
	l, err := c.proposeTransition(ctx, s, r, k, t)
	if err != nil {
		return err
	}
	out.Id = l.Find(t.ID).Operation
	return nil
}

// undoable reports a Release that no longer goes forward, because its Candidate
// needs a correction, and that still has something in place to take back. Only
// its own Shipper can propose that.
func (s *state) undoable(candidate string) bool {
	k := s.candidate(candidate)
	if k == nil || s.closed() ||
		!s.sourceReviews(k) && s.lastReview(k).GetConclusion() != v1.Conclusion_CONCLUSION_ACCEPTED {
		return false
	}
	l, err := s.guarded(candidate)
	return err == nil && l.Standing()
}

func use(u *v1.CommandUse) rollout.Call {
	return rollout.Call{Binding: rollout.Binding{ID: u.GetBinding()}, Args: u.GetArgs()}
}

func probing(p *v1.ProposedProbe) rollout.Probe {
	return rollout.Probe{Name: p.GetName(), Call: use(p.GetRun()), Expect: p.GetExpect()}
}

func proposed(m *v1.TransitionProposal) rollout.Transition {
	t := rollout.Transition{
		ID: m.Id, Reason: m.Reason, Evidence: m.Evidence, After: m.After, Replaces: m.Replaces, Restores: m.Restores,
		Reverses: m.Reverses, DeadlineSeconds: m.DeadlineSeconds, RetrySeconds: m.RetrySeconds,
		StartSeconds: m.StartSeconds, Expires: moment(m.Expires), Step: m.Step,
	}
	if m.Apply != nil {
		apply := use(m.Apply)
		t.Apply = &apply
	}
	if m.Told != nil {
		told := use(m.Told)
		t.Told = &told
	}
	for _, change := range m.Changes {
		t.Changes = append(t.Changes, rollout.Change{
			Resource: rollout.Resource{Kind: change.Kind, ID: change.Id}, Action: change.Action, Expect: change.Expect,
			Desired: change.Desired, Indirect: change.Indirect,
			Read: rollout.Read{Call: use(change.Read), Pattern: change.Pattern, EmptyIsAbsent: change.EmptyIsAbsent},
		})
	}
	for _, p := range m.Probes {
		t.Probes = append(t.Probes, probing(p))
	}
	if m.Recovery != nil {
		t.Recovery = &rollout.Recovery{WithinSeconds: m.Recovery.WithinSeconds, Health: probing(m.Recovery.Health)}
		if m.Recovery.Restore != nil {
			restore := use(m.Recovery.Restore)
			t.Recovery.Restore = &restore
		}
		if m.Recovery.Compatible != nil {
			compatible := probing(m.Recovery.Compatible)
			t.Recovery.Compatible = &compatible
		}
	}
	return t
}

// routeless reports a Release that sends no file anywhere: an investigation,
// or one whose Shipper only plans guarded operations.
func routeless(r *v1.Release) bool {
	return r.GetDiscovery() || len(r.GetDestinations()) == 0 && len(r.GetTransitions()) > 0
}

// operated reports a Release that only guarded operations carry out. It can
// have a batch, when the policy queues work for the resources it goes to.
func operated(r *v1.Release) bool {
	return routeless(r) || len(r.GetDestinations()) > 0 && !slices.ContainsFunc(r.Destinations, isFile)
}

func isFile(destination string) bool { return !obligation.Guarded(destination) }

// resources lists what the audience needs from guarded operations.
func (s *state) resources() []string {
	var out []string
	for _, m := range obligation.Members(s.Design) {
		for _, d := range obligation.Destinations(m) {
			if m.State == v1.AudienceState_AUDIENCE_STATE_REQUIRED && obligation.Guarded(d) &&
				!slices.Contains(out, d) {
				out = append(out, d)
			}
		}
	}
	return out
}

// credit judges a Release of guarded operations by its receipts. It is
// published once every resource that the audience needs, or that the batch goes
// to, has one. The first write ends its investigation.
func (s *state) credit(r *v1.Release) {
	if len(r.GetTransitions()) == 0 || r.Host != "" || s.closed() {
		return
	}
	if len(r.Attempts) > 0 {
		r.Discovery = false
	}
	if len(r.Destinations) == 0 && (!s.owesPublication() || len(obligation.Members(s.Design)) == 0) {
		return
	}
	l, err := s.guarded(r.Candidate)
	if err != nil {
		return
	}
	recorded, err := s.rollout(r.Candidate)
	if err != nil {
		return
	}
	if !operated(r) && len(s.owedResources(r.Candidate)) == 0 {
		return
	}
	r.Health = string(s.operationHealth(&l))
	published, health := s.share(r, recorded)
	if r.Released && !published {
		s.unpublished(s.candidate(r.Candidate))
	}
	r.Released, r.Health = published, obligation.Worse(r.Health, health)
}

// reportOperations passes on what became of the guarded operations of a Release: to a
// Shipper that waits for one, and to the Director once all is published and
// nobody works on it any more.
func (c *Controller) reportOperations(ctx context.Context, s *state, candidate string) error {
	r := s.release(candidate)
	if r == nil || len(r.Transitions) == 0 || r.Host != "" || s.closed() {
		return nil
	}
	changed := s.answerOperations(r)
	if k := s.candidate(candidate); completed(r) && !s.expects(r) && s.publicationOwed(k) &&
		s.invocation(r.Execution).GetState() == ended {
		s.publicationDone(k)
		changed = true
	}
	if !changed {
		return nil
	}
	return c.save(ctx, s)
}

// answerOperations ends each wait of a Shipper for an operation that is over,
// that stopped, or whose command is no longer approved as it was planned. One
// that lacks a permission goes on by itself when it comes.
func (s *state) answerOperations(r *v1.Release) bool {
	answered := false
	l, err := s.guarded(r.Candidate)
	if err != nil {
		return false
	}
	for _, w := range s.Waits {
		i := s.invocation(w.Recipient)
		if !operationWait(w) ||
			i.GetRole() != shipper || i.Subject.GetId() != r.Candidate {
			continue
		}
		for _, t := range r.Transitions {
			p := l.Find(t.Id)
			obsolete := p != nil && p.Wait != nil && p.Wait.Obsolete
			if t.OperationId != w.Reason.Event || !obsolete &&
				t.State != transitionDone && t.State != transitionStopped && t.State != transitionReplaced {
				continue
			}
			signal := &v1.Signal{
				Event:  w.Reason.Event,
				Detail: strings.TrimSpace(t.Id + " is " + t.State + ". " + t.Detail),
			}
			s.Signals = append(s.Signals, signal)
			s.match(w, signal)
			answered = true
			break
		}
	}
	return answered
}

func operationWait(w *v1.Dependency) bool {
	return !w.Satisfied && w.Reason.QuestionId == "" && w.Reason.Change == "" && !captureWait(w)
}

// guardedState says what holds a guarded resource. A transition that is proposed for it decides, also one that
// restores what is confirmed there. With a step, only what that step did or proposed counts.
func (c *Controller) guardedState(
	ctx context.Context,
	s *state,
	r *v1.Release,
	k *v1.Candidate,
	resource, step string,
) (string, string, error) {
	l, err := s.guarded(r.Candidate)
	if err != nil {
		return "", "", err
	}
	confirmed := effectAt(r, resource).GetConfirmed()
	for n := range slices.Backward(l.Transitions) {
		p := &l.Transitions[n]
		at := slices.IndexFunc(p.Transition.Changes, func(g rollout.Change) bool { return g.Key() == resource })
		if at < 0 || len(p.ReplacedBy) > 0 {
			continue
		}
		if step != "" && p.Transition.Step != "" && p.Transition.Step != step {
			// What another step confirmed here does not do this step.
			confirmed = false
			continue
		}
		if p.Confirmed() {
			confirmed = !p.Transition.Undoes()
			break
		}
		_, err = c.permitTransition(ctx, s, r, k, rollout.Authority{
			Release: l.Release, Transition: p.Transition, Changes: p.Transition.Changes[at : at+1],
			Restoring: p.Transition.Undoes(),
		})
		var refused *rollout.RefusalError
		if errors.As(err, &refused) && ctx.Err() == nil {
			return resourceWithheld, refused.Reason, nil
		}
		return resourceAuthorized, "", err
	}
	if confirmed {
		return resourceConfirmed, "", nil
	}
	if awaited := assurance.AwaitedBy(r, resource, step); len(awaited) > 0 {
		return resourceWithheld, "the plan holds it until its claims are met: " + strings.Join(awaited, ", "), nil
	}
	return resourceWithheld, "because no transition is proposed for it", nil
}

// usable lists the commands that somebody approved and that a transition can
// name now, as the owner would define them.
func (a *approvals) usable() []*v1.CommandBinding {
	var ids []string
	for _, i := range a.standing {
		if i.Binding != nil && !i.Hold && a.defines(i) {
			ids = append(ids, i.Binding.Id)
		}
	}
	if a.policy != nil {
		for _, b := range a.policy.Bindings {
			ids = append(ids, b.ID)
		}
	}
	slices.Sort(ids)
	ids = slices.Compact(ids)
	out := make([]*v1.CommandBinding, 0, len(ids))
	for _, id := range ids {
		b, _ := a.binding(id)
		view := &v1.CommandBinding{
			Id: b.ID, Command: b.Command, Host: b.Host, Enforces: b.Enforces, Synchronous: b.Synchronous,
			Repeatable: b.Repeatable, Revision: b.Revision,
		}
		for _, w := range b.Writes {
			reach := &v1.EffectReach{Kind: w.Kind, Id: w.ID, Action: w.Action, Optional: w.Optional}
			for _, e := range w.Exposes {
				reach.Exposes = append(reach.Exposes, &v1.EffectExposure{Resource: e.Resource, How: e.How})
			}
			view.Writes = append(view.Writes, reach)
		}
		out = append(out, view)
	}
	return out
}
