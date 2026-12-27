package delivery

import (
	"context"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/delivery/assurance"
	"github.com/joshsymonds/orrery/internal/delivery/obligation"
	"github.com/joshsymonds/orrery/internal/delivery/rollout"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// guardedConditions are what the guarded operations of a Release wait for that
// time alone does not bring. active reports that something still goes on by
// itself. An operation that waits for a claim of the plan does not, because only
// a Shipper can meet it, nor does one that waits for such an operation.
func (s *state) guardedConditions(r *v1.Release, base raise) (out []*v1.ReleaseIncident, active bool, err error) {
	l, err := s.guarded(r.Candidate)
	if err != nil {
		return nil, false, err
	}
	active = len(l.Unreported) > 0
	for n := range l.Transitions {
		p := &l.Transitions[n]
		active = active || p.Pending() && !p.Follows() && !awaitsClaim(r, p)
		if i := s.guardedCondition(&l, p, r, base); i != nil {
			out = append(out, i)
		}
	}
	return out, active, nil
}

// guardedCondition is what one guarded operation needs somebody for, or nil.
func (s *state) guardedCondition(
	l *rollout.Ledger,
	p *rollout.Progress,
	r *v1.Release,
	base raise,
) *v1.ReleaseIncident {
	switch {
	case len(p.ReplacedBy) > 0 || l.Undone(p) || l.Corrected(p):
	case p.Stop != nil:
		i := base(incidentStopped, place(p), headline(p.Stop.Reason))
		i.Id = p.Occurrence()
		return i
	case s.abandoned(r, p):
		return base(incidentUnresolved, pausedAt(r, &p.Transition)[0],
			p.Transition.ID+" is paused, because the delivery instructions changed, and its Shipper ended")
	case p.Wait != nil && len(p.Wait.Needs) > 0:
		// The need names an action and its resource.
		_, where, _ := strings.Cut(p.Wait.Needs[0], " ")
		return base(incidentAuthority, where, headline(p.Wait.Reason))
	case p.Wait != nil && p.Wait.Obsolete:
		return base(incidentBlocked, place(p), headline(p.Wait.Reason))
	}
	return nil
}

func awaitsClaim(r *v1.Release, p *rollout.Progress) bool {
	return !p.Confirmed() && !p.Uncertain() && !p.Transition.Undoes() &&
		slices.ContainsFunc(p.Transition.Changes, func(c rollout.Change) bool {
			return len(assurance.AwaitedBy(r, c.Key(), p.Transition.Step)) > 0
		})
}

// abandoned reports a paused operation whose Shipper ended without a decision
// about it. Waiting for that operation brings none. A command that was handed
// over before the pause ends by itself.
func (s *state) abandoned(r *v1.Release, p *rollout.Progress) bool {
	return !p.Confirmed() && !p.Uncertain() && len(pausedAt(r, &p.Transition)) > 0 &&
		s.invocation(r.Execution).GetState() == ended &&
		!slices.ContainsFunc(s.Waits, func(w *v1.Dependency) bool {
			return !w.Satisfied && w.Recipient == r.Execution && w.Reason.GetEvent() != p.Operation
		})
}

// leavesPause reports whether a Shipper ended and left an operation of its Release paused. Only another one can decide
// about it, also after the Release was published without it.
func (s *state) leavesPause(r *v1.Release) bool {
	if r == nil {
		return false
	}
	l, err := s.guarded(r.Candidate)
	return err == nil && slices.ContainsFunc(l.Transitions, func(p rollout.Progress) bool {
		return p.Stop == nil && len(p.ReplacedBy) == 0 && s.abandoned(r, &p)
	})
}

// place is the resource that an operation did not establish, or its first one.
func place(p *rollout.Progress) string {
	if p == nil {
		return ""
	}
	for _, change := range p.Transition.Changes {
		if p.Receipt(change.Resource) == nil {
			return change.Key()
		}
	}
	return p.Transition.Changes[0].Key()
}

// operationOf finds the operation that an incident is about, or nil.
func operationOf(l *rollout.Ledger, incident string) *rollout.Progress {
	operation, _, _ := strings.Cut(incident, "/")
	for n := range l.Transitions {
		if l.Transitions[n].Operation == operation {
			return &l.Transitions[n]
		}
	}
	return nil
}

// tellsWithin is how long the owner's page waits for the answer of a watch.
const tellsWithin = 15 * time.Second

// heardElsewhere asks, before the owner is paged about a stopped operation,
// whether the independent watch of its plan already did that. A live watch
// can still be delivering. Return only IDs cleared to raise in this pass.
// Asking outside the gate can reveal new incidents that have not been checked.
func (c *Controller) heardElsewhere(ctx context.Context, s *state) (map[string]bool, error) {
	ready := map[string]bool{}
	for _, i := range slices.Clone(s.Incidents) {
		ready[i.Id] = true
		if _, raising := c.raised.Load(i.Alert); raising ||
			i.Host != s.id || i.Resolved != 0 || i.Alerted != 0 || i.Elsewhere != nil {
			continue
		}
		route, pending, err := c.askWatch(ctx, s, i)
		if err != nil {
			return nil, err
		}
		if pending {
			delete(ready, i.Id)
			select {
			case c.retryScan <- struct{}{}:
			default:
			}
			continue
		}
		// The record was read again, because its gate was given up meanwhile.
		n := slices.IndexFunc(s.Incidents, func(now *v1.ReleaseIncident) bool { return now.Id == i.Id })
		if route == "" || n < 0 || s.Incidents[n].Elsewhere != nil {
			continue
		}
		s.Incidents[n].Elsewhere = &v1.IndependentDelivery{
			Incident: i.Id, Candidate: i.Candidate, Route: route,
			Detail: "the watch of this operation reported it", Delivered: c.now().UnixMilli(),
		}
		if failure := c.save(ctx, s); failure != nil {
			return nil, failure
		}
	}
	return ready, nil
}

// askWatch runs the command of an operation that reads its watch, and returns
// the command's binding if that says that the owner was told.
func (c *Controller) askWatch(ctx context.Context, s *state, i *v1.ReleaseIncident) (string, bool, error) {
	l, err := s.guarded(i.Candidate)
	if err != nil {
		return "", false, err
	}
	r, p := s.release(i.Candidate), operationOf(&l, i.Id)
	if r == nil || p == nil || p.Transition.Told == nil {
		return "", false, nil
	}
	call, route, pending := *p.Transition.Told, "", false
	h := &operations{shipment{c: c, s: s, r: r, k: s.candidate(i.Candidate)}}
	err = h.outside(ctx, func() {
		argv := operationArgv(&p.Transition, p.Operation, i.Id, call, time.Time{})
		_, result, failure := h.observe(ctx, call, argv, tellsWithin)
		if failure == nil && result.ExitCode == 0 {
			switch strings.TrimSpace(result.Text) {
			case "told":
				route = call.Binding.ID
			case "pending":
				pending = true
			}
		}
	})
	return route, pending, err
}

// concludeOperation resolves an incident of a guarded operation once its
// outcome is verified and nothing can still pick the stopped version up.
func (c *Controller) concludeOperation(
	s *state,
	i *v1.ReleaseIncident,
	l *rollout.Ledger,
	p *rollout.Progress,
) {
	undone := l.Undone(p)
	for len(p.ReplacedBy) > 0 && !undone {
		p = l.Find(p.ReplacedBy[len(p.ReplacedBy)-1])
		undone = l.Undone(p)
	}
	corrected := l.Corrected(p)
	switch {
	case !undone && !corrected && p.Stop != nil:
		c.resolveIncident(s, i, p.Transition.ID+" stopped again at "+place(p), false)
	case len(l.Exposures(s.unheld()...)) > 0 || !undone && !corrected && !p.Done():
	case undone:
		c.resolveIncident(s, i, "took back "+strings.Join(keys(l.Undone, l), ", "), true)
	case corrected:
		c.resolveIncident(s, i, "a later operation corrected "+p.Transition.ID, true)
	default:
		c.resolveIncident(s, i, p.Transition.ID+" is confirmed"+examined(p), true)
	}
}

func examined(p *rollout.Progress) string {
	if len(p.Transition.Probes) == 0 {
		return ""
	}
	return " and healthy"
}

// keys lists the resources of the operations that a test selects.
func keys(selected func(*rollout.Progress) bool, l *rollout.Ledger) []string {
	var out []string
	for n := range l.Transitions {
		if !selected(&l.Transitions[n]) {
			continue
		}
		for _, change := range l.Transitions[n].Transition.Changes {
			if !slices.Contains(out, change.Key()) {
				out = append(out, change.Key())
			}
		}
	}
	return out
}

// surveyOperations adds what the guarded operations did to the facts of an incident.
func (s *state) surveyOperations(i *v1.ReleaseIncident, r *v1.Release, l *rollout.Ledger) {
	if len(l.Transitions) == 0 {
		return
	}
	if p := operationOf(l, i.Id); p != nil {
		i.Stage, i.Evidence = p.Transition.ID, nil
		for _, change := range p.Transition.Changes {
			if change.Key() == i.Destination {
				i.Expected = change.Desired
			}
		}
		for _, receipt := range l.Receipts() {
			i.Evidence = append(i.Evidence, receipt.ID)
		}
	}
	s.surveyReach(i, r, l)
	// A write with an unknown result is not published, and can expose others all the same.
	exposed := l.Exposures(s.unheld()...)
	for _, key := range slices.Sorted(maps.Keys(exposed)) {
		for _, e := range exposed[key] {
			i.Exposures = append(i.Exposures, &v1.ReleaseExposure{Destination: key, Resource: e.Resource, How: e.How})
		}
	}
}

// surveyReach tells the resources that have the change from those that lost it again or never had it.
func (s *state) surveyReach(i *v1.ReleaseIncident, r *v1.Release, l *rollout.Ledger) {
	latest := map[string]*v1.Effect{}
	for _, e := range r.GetAttempts() {
		latest[e.Destination] = e
	}
	for _, e := range r.GetAttempts() {
		switch {
		case !obligation.Guarded(e.Destination) || latest[e.Destination] != e || !e.Confirmed:
		case e.Rollback:
			i.Restored = including(i.Restored, e.Destination)
		default:
			i.Published = including(i.Published, e.Destination)
		}
	}
	for _, key := range slices.Concat(keys(func(*rollout.Progress) bool { return true }, l), s.resources()) {
		if latest[key] == nil {
			i.Untouched = including(i.Untouched, key)
		}
	}
}

// unheld are the resources of the audience that no receipt covers yet.
func (s *state) unheld() []string {
	var out []string
	for _, m := range obligation.Of(s.Design).Members {
		if m.Confirmed || m.Member.State != v1.AudienceState_AUDIENCE_STATE_REQUIRED {
			continue
		}
		for _, d := range obligation.Destinations(m.Member) {
			if obligation.Guarded(d) {
				out = including(out, d)
			}
		}
	}
	return out
}

func including(all []string, key string) []string {
	if slices.Contains(all, key) {
		return all
	}
	return append(all, key)
}

// offerOperation gives an incident of a guarded operation the choices that the
// owner can make now. What needs another plan is for a Shipper.
func (s *state) offerOperation(i *v1.ReleaseIncident, r *v1.Release, l *rollout.Ledger) {
	if i.Condition == incidentAuthority && obligation.Guarded(i.Destination) {
		i.Actions = permits(i, l)
		return
	}
	p := operationOf(l, i.Id)
	if p == nil || p.Stop == nil {
		return
	}
	for _, choice := range p.Choices() {
		switch choice {
		case "retry":
			a := s.decision(i, "retry", "Look at "+i.Destination+" again")
			a.GetRollout().Transition = p.Transition.ID
			i.Actions = append(i.Actions, a)
		case "verify":
			a := s.decision(i, "retry verification", "Look again at the health of "+p.Transition.ID)
			a.GetRollout().Transition, a.GetRollout().Verify = p.Transition.ID, true
			i.Actions = append(i.Actions, a)
		}
	}
	i.Actions = append(i.Actions, s.reship(r)...)
}

// permits offers every member Design the permission for exactly the effects
// that an operation still lacks.
func permits(i *v1.ReleaseIncident, l *rollout.Ledger) []*v1.IncidentAction {
	var effects []*v1.EffectGrant
	var names []string
	for n := range l.Transitions {
		p := &l.Transitions[n]
		if p.Stop != nil || p.Wait == nil || len(p.ReplacedBy) > 0 || !concerns(p.Wait.Needs, i.Destination) {
			continue
		}
		for _, change := range p.Transition.Changes {
			if slices.Contains(p.Wait.Needs, change.Authority()) && !slices.Contains(names, change.Authority()) {
				names = append(names, change.Authority())
				effects = append(effects, &v1.EffectGrant{Action: change.Action, Kind: change.Kind, Id: change.ID})
			}
		}
	}
	if len(effects) == 0 {
		return nil
	}
	var out []*v1.IncidentAction
	for _, m := range i.Designs {
		detail := "Permit to " + strings.Join(names, ", ") + " for " + m.Design
		out = append(out, &v1.IncidentAction{
			Name: "permit", Detail: detail, Design: m.Design,
			Control: &v1.IncidentAction_Shipping{Shipping: &v1.ShippingInstruction{Text: detail, Effects: effects}},
		})
	}
	return out
}

func concerns(needs []string, resource string) bool {
	return slices.ContainsFunc(needs, func(need string) bool { return strings.HasSuffix(need, " "+resource) })
}

// stillStopped refuses a decision about a stop that is over.
func (s *state) stillStopped(d *v1.RolloutDecision, p *rollout.Progress) error {
	n := slices.IndexFunc(s.Incidents, func(i *v1.ReleaseIncident) bool { return i.Id == d.Incident })
	if n < 0 || s.Incidents[n].Candidate != d.Candidate || p == nil {
		return invalid("name an incident of this Release")
	}
	if i := s.Incidents[n]; i.Resolved != 0 {
		return stale("the incident is over: " + i.Resolution)
	}
	if p.Stop == nil || p.Occurrence() != d.Incident {
		return stale("the incident was already answered")
	}
	return nil
}
