package delivery

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/joshsymonds/vada/internal/delivery/brief"
	"github.com/joshsymonds/vada/internal/delivery/capture"
	"github.com/joshsymonds/vada/internal/delivery/obligation"
	"github.com/joshsymonds/vada/internal/delivery/rollout"
	"github.com/joshsymonds/vada/internal/delivery/selection"
	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
)

// investigation is the cause of a Shipper that only looks for a route.
const investigation = "discover"

// owesPublication reports a Design that states that publication is owed.
func (s *state) owesPublication() bool { return len(s.Agreements) > 0 && obligation.Owed(s.Design) }

// profileFor is what runs a role. A Shipper that nobody configured, because
// nothing was authorized yet, runs like the Director.
func profileFor(a *v1.AgreeRequest, role string) string {
	given := cmp.Or(a.Profiles[role], brief.DefaultProfile(role))
	if role == shipper && given == "" {
		return profileFor(a, director)
	}
	return given
}

// resolveAudience records who must have the outcome, or a change to that. It
// moves no authority: grants stay as they are, and nothing is published where
// one is missing.
func (s *state) resolveAudience(
	ctx context.Context,
	op, actor string,
	byOwner bool,
	e *v1.AudienceDecision,
	now time.Time,
) error {
	if b := s.combination(); b != nil {
		return stale("a combination has no audience of its own; decide on its Designs: " + designsOf(b))
	}
	e.Id, e.Actor, e.Generation, e.Recorded = op, actor, s.Generation, now.UnixMilli()
	e.Source, _ = capture.Prose(e.Source)
	for _, m := range e.Members {
		m.Reason, _ = capture.Prose(m.Reason)
	}
	err := obligation.Record(s.Design, e, byOwner)
	if errors.Is(err, obligation.ErrFrozen) {
		return denied(err.Error() + "; ask the owner, and quote their current message in ownerInstruction to change it")
	}
	if err != nil {
		return invalid(err.Error())
	}
	if failure := withinAudience(s.agreement().DeliveryBounds, obligation.Members(s.Design)); failure != nil {
		return failure
	}
	for _, k := range s.Candidates {
		s.reach(ctx, k)
		s.credit(s.release(k.Submission.Id))
	}
	return nil
}

// decideAudience records the audience for a role.
func (c *Controller) decideAudience(
	ctx context.Context,
	s *state,
	i *v1.Invocation,
	op string,
	e *v1.AudienceDecision,
) error {
	if i.Role != director && i.Role != shipper {
		return denied("outside this role; ask the Director to resolve the audience")
	}
	byOwner := e.OwnerInstruction != ""
	if byOwner {
		if i.Id != s.DirectorSession {
			return denied("ask the owner conversation to confirm the audience")
		}
		if _, err := c.instruction(ctx, s, i.Id, e.OwnerInstruction, false); err != nil {
			return err
		}
	}
	return s.resolveAudience(ctx, op, i.Id, byOwner, e, c.now())
}

// authority lists where the records permit a Candidate to go. Only a Design
// that states its scope adds a later grant to the earlier ones, because its
// audience says separately who is owed. There only a revocation takes away.
func (s *state) authority(k *v1.Candidate) []string {
	if k == nil {
		return s.agreement().Destinations
	}
	out := s.agreement().Destinations
	if len(k.Submission.Destinations) > 0 {
		out = k.Submission.Destinations
	}
	out = slices.Clone(out)
	if len(out) == 0 && s.mandate() != nil {
		out = s.deliveryTargets(k)
	}
	for _, g := range s.Grants {
		if g.Grant.Candidate != k.Submission.Id {
			continue
		}
		if g.Grant.Revoke {
			out = slices.DeleteFunc(out, func(d string) bool { return slices.Contains(g.Grant.Destinations, d) })
			continue
		}
		for _, d := range g.Grant.Destinations {
			if !slices.Contains(out, d) {
				out = append(out, d)
			}
		}
	}
	return slices.DeleteFunc(out, func(dest string) bool {
		return !permitsDestination(s.agreement().DeliveryBounds, dest)
	})
}

// needed leaves the destinations at which this Design wants a publication.
func (s *state) needed(destinations []string) []string {
	var out []string
	for _, d := range destinations {
		if obligation.Needs(s.Design, d) {
			out = append(out, d)
		}
	}
	return out
}

// further lists where a Release that has ended must still be followed by
// another, because authority or the audience grew since it was frozen.
func (s *state) further(r *v1.Release) []string {
	if !s.owesPublication() || !completed(r) || r.Failure != "" || r.Health != "" && r.Health != healthy {
		return nil
	}
	return slices.DeleteFunc(s.needed(s.authority(s.candidate(r.Candidate))), func(d string) bool {
		return obligation.Holds(s.Design, r.Candidate, d) != nil ||
			slices.Contains(r.Destinations, d) && !slices.Contains(r.Dropped, d)
	})
}

// needs reports whether a member of a batch still wants a write at a
// destination. A Design that stated its scope wants nothing after it closed.
func (s *state) needs(dest string) bool {
	if s.owesPublication() && s.closed() {
		return false
	}
	return obligation.Needs(s.Design, dest)
}

// declines reports a destination that the Design's audience names, and at which
// it wants nothing. What no audience names, such as a pin that only leads to a
// member, is the Shipper's choice.
func (s *state) declines(dest string) bool {
	if s.owesPublication() && s.closed() {
		return true
	}
	return !obligation.Needs(s.Design, dest) && slices.ContainsFunc(
		obligation.Members(s.Design),
		func(m *v1.AudienceMember) bool { return slices.Contains(obligation.Destinations(m), dest) },
	)
}

// Before member scopes were recorded every member had the same destinations.
func memberDestinations(m *v1.ShippingMember, common []string) []string {
	if len(m.Destinations) > 0 {
		return m.Destinations
	}
	return common
}

func servesDestination(m *v1.ShippingMember, dest string) bool {
	return len(m.Destinations) == 0 || slices.Contains(m.Destinations, dest)
}

// wanting leaves the members of a batch for which a write would happen.
func wanting(designs []*state, members []*v1.ShippingMember, dest string) []*v1.ShippingMember {
	return slices.DeleteFunc(slices.Clone(members), func(m *v1.ShippingMember) bool {
		s := find(designs, m.Design)
		return !servesDestination(m, dest) || s != nil && !s.needs(dest)
	})
}

// excused lists the members that want nothing at the target of the batch that
// has it. They are in the batch for its other destinations.
func (l *lane) excused(designs []*state, target string, kept selection.State) []selection.Covered {
	if kept.Batch == nil {
		return nil
	}
	b := l.batch(l.batchID(target, kept.Batch.ID))
	if b == nil {
		return nil
	}
	wanted := wanting(designs, b.Members, target)
	// Excusing every member would count the whole batch as published
	// while the remaining destinations can still need a correction.
	if len(wanted) == 0 && !completed(hosted(designs, b)) {
		return nil
	}
	return covers(slices.DeleteFunc(slices.Clone(b.Members), func(m *v1.ShippingMember) bool {
		return slices.Contains(wanted, m)
	}))
}

// share says whether one Design has everything that it wants of a Release,
// and how healthy that is. Another Design can want more of the same Release.
func (s *state) share(r *v1.Release, recorded *rollout.State) (published bool, health string) {
	published, health = r.Released, r.Health
	if recorded != nil {
		status := recorded.Status()
		published, health = status.Released, string(status.Health)
	}
	wanted := s.needed(r.Destinations)
	switch {
	case routeless(r):
		wanted = s.owedResources(r.Candidate)
	case operated(r) && recorded == nil:
		// Only the receipts say what became of a batch of guarded operations.
	case !s.owesPublication() || len(obligation.Members(s.Design)) == 0:
		return published, health
	}
	if !operated(r) {
		wanted = append(wanted, s.owedResources(r.Candidate)...)
	}
	return reached(r, recorded, wanted)
}

// reached says whether a Release has every destination of a list, and how
// healthy those are.
func reached(r *v1.Release, recorded *rollout.State, wanted []string) (published bool, health string) {
	held, open := map[string]*v1.Effect{}, false
	for _, e := range r.Attempts {
		held[e.Destination] = e
	}
	for _, d := range wanted {
		e := held[d]
		if e.GetConfirmed() && !e.Rollback {
			published = true
			health = obligation.Worse(health, e.Health)
		} else if !slices.Contains(r.Dropped, d) && !optional(recorded, d) {
			open = true
		}
	}
	if recorded != nil && published {
		// A destination that no verification has examined yet is pending.
		health = cmp.Or(health, string(rollout.Pending))
	}
	return published && !open, health
}

// reshare applies a change of the audience to a Release that this Design
// carries out, and reports whether that changed what the Design has of it.
func (s *state) reshare(r *v1.Release, recorded *rollout.State) bool {
	if r == nil || recorded == nil || r.Host != "" || r.Failure != "" || !s.owesPublication() || s.closed() {
		return false
	}
	published, health := s.share(r, recorded)
	if published == r.Released && health == r.Health {
		return false
	}
	if r.Released && !published {
		s.unpublished(s.candidate(r.Candidate))
	}
	r.Released, r.Health = published, health
	return true
}

func optional(recorded *rollout.State, dest string) bool {
	if recorded == nil {
		return false
	}
	for _, stage := range recorded.Plan.Stages {
		for _, d := range stage.Destinations {
			if d.Path == dest {
				return d.Optional
			}
		}
	}
	return false
}

// reach applies the authority and the audience as they are now to a Release
// that its own Design carries out alone. The lane does it for a batch.
func (s *state) reach(ctx context.Context, k *v1.Candidate) {
	if !s.owesPublication() || !s.publishable(k) {
		return
	}
	r := s.release(k.Submission.Id)
	if r == nil || routeless(r) {
		s.offerRelease(k)
		if s.owesMore(r, k) && !live(s.invocation(r.Execution)) {
			r.Execution = s.enqueue(shipper, accepted, k.Revision, subject(releaseKind, r.Candidate)).Id
		}
		return
	}
	if carried(s, r) || s.inLane() {
		return
	}
	next := s.reached(k, r)
	if sameDestinations(r.Destinations, next) {
		return
	}
	r.Destinations = next
	prior := s.invocation(r.Execution)
	if s.activeShipper(prior) {
		// Its Shipper publishes what the Release lacks now.
		s.owesMore(r, k)
		s.notify(prior.Id, r.Candidate, "destinations changed")
		return
	}
	switch was := r.Released; {
	case len(next) == 0:
	case s.confirmed(ctx, r, ""):
		if r.Released = true; !was && !s.expects(r) {
			s.publicationDone(k)
		}
	default:
		r.Released = false
		s.unpublished(k)
		r.Execution = s.enqueue(shipper, accepted, k.Revision, subject(releaseKind, r.Candidate)).Id
	}
}

// owesMore takes back that a Release is complete, when something that it lacks is
// required since.
func (s *state) owesMore(r *v1.Release, k *v1.Candidate) bool {
	if !r.GetReleased() {
		return false
	}
	owed := slices.Concat(r.Destinations, s.owedResources(r.Candidate))
	if !slices.ContainsFunc(owed, func(d string) bool {
		return s.needs(d) && obligation.Holds(s.Design, r.Candidate, d) == nil
	}) {
		return false
	}
	r.Released = false
	s.unpublished(k)
	return true
}

// reached lists where a Release of its own Design goes now. A place that
// already has the software stays on it.
func (s *state) reached(k *v1.Candidate, r *v1.Release) []string {
	out := s.needed(s.authority(k))
	for _, d := range r.Destinations {
		if !slices.Contains(out, d) && obligation.Holds(s.Design, r.Candidate, d) != nil {
			out = append(out, d)
		}
	}
	return out
}

// owedResources lists what the audience needs of one Candidate from guarded operations.
func (s *state) owedResources(candidate string) []string {
	return slices.DeleteFunc(s.resources(), func(d string) bool { return !obligation.Owes(s.Design, candidate, d) })
}

// expects reports a Release whose files are published while an operation of it still has to bring the audience a
// resource. The Director judges both together.
func (s *state) expects(r *v1.Release) bool {
	if !s.owesPublication() || operated(r) {
		return false
	}
	owed := s.owedResources(r.Candidate)
	for _, resource := range owed {
		if obligation.Holds(s.Design, r.Candidate, resource) == nil {
			return true
		}
	}
	return slices.ContainsFunc(r.Transitions, func(t *v1.ReleaseTransition) bool {
		if t.State == transitionDone || t.State == transitionReplaced {
			return false
		}
		return slices.ContainsFunc(t.Changes, func(c *v1.ReleaseChange) bool {
			resource := rollout.Resource{Kind: c.Kind, ID: c.Id}.Key()
			return slices.Contains(owed, resource) &&
				(t.State != transitionStopped || obligation.Holds(s.Design, r.Candidate, resource) == nil)
		})
	})
}

func (s *state) activeShipper(i *v1.Invocation) bool {
	return live(i) && i.Generation == s.Generation
}

func live(i *v1.Invocation) bool { return i.GetState() == running || i.GetState() == queued }

// unpublished returns the Changes of a Candidate to the work that awaits it.
func (s *state) unpublished(k *v1.Candidate) {
	for _, id := range k.Submission.Changes {
		if ch := s.change(id); ch.Candidate == k.Submission.Id && ch.Phase == released {
			ch.Phase = accepted
		}
	}
}

// investigate starts one Shipper that looks for a route for work that is owed
// and cannot be published yet. Its Release names no destination, so nothing
// can be written under it. Work accepted meanwhile reaches the same Shipper. An
// amendment ends the authority of a Shipper, so retained work gets another.
func (s *state) investigate(k *v1.Candidate) bool {
	if !s.owesPublication() || !s.publishable(k) {
		return false
	}
	if r := s.release(k.Submission.Id); r != nil {
		if !r.Discovery || s.invocation(r.Execution).GetGeneration() == s.Generation {
			return false
		}
		r.Execution = s.enqueue(shipper, investigation, k.Revision, subject(releaseKind, r.Candidate)).Id
		return true
	}
	for _, r := range s.Releases {
		i := s.invocation(r.Execution)
		if !r.Discovery || !live(i) || i.Generation != s.Generation || !s.responsible(i) {
			continue
		}
		if slices.ContainsFunc(s.Notices, func(n *v1.Notice) bool {
			return n.Recipient == i.Id && n.Source == k.Submission.Id
		}) {
			return false
		}
		s.notify(i.Id, k.Submission.Id, "also accepted")
		return true
	}
	i := s.enqueue(shipper, investigation, k.Revision, subject(releaseKind, k.Submission.Id))
	next := &v1.Release{Candidate: k.Submission.Id, Revision: k.Revision, Discovery: true, Execution: i.Id}
	resume(next, s.planned(k.Submission.Id))
	s.Releases = append(s.Releases, next)
	return true
}

// begin turns an investigation into the publication that is now authorized.
// A Shipper that still investigates goes on with what it learned.
func (s *state) begin(r *v1.Release, k *v1.Candidate, destinations []string) {
	r.Discovery, r.Destinations, r.Revision = false, destinations, ""
	s.owesMore(r, k)
	if i := s.invocation(r.Execution); s.activeShipper(i) {
		s.notify(i.Id, r.Candidate, "publication authorized")
		return
	}
	r.Execution = s.enqueue(shipper, accepted, k.Revision, subject(releaseKind, r.Candidate)).Id
}

// unroutable starts an investigation for work in the queue that has a
// destination without a publisher.
func (c *Controller) unroutable(ctx context.Context, policy *shippingPolicy, designs []*state) error {
	for _, d := range designs {
		if d.mandate() != nil || !d.owesPublication() || d.closed() || d.combination() != nil {
			continue
		}
		for _, k := range d.Candidates {
			if !d.publishable(k) || d.release(k.Submission.Id) != nil ||
				!slices.ContainsFunc(
					d.destinations(k),
					func(dest string) bool { return policy.timing(dest).Publisher == "" },
				) {
				continue
			}
			if err := c.change(
				ctx,
				d.id,
				func(s *state) bool { return s.investigate(s.candidate(k.Submission.Id)) },
			); err != nil {
				return err
			}
		}
	}
	return nil
}

// unwanted lists where a Release of a batch has nothing and no member wants it.
func unwanted(designs []*state, b *v1.ShippingBatch, r *v1.Release) []string {
	if r == nil || r.Failure != "" || r.Discovery {
		return nil
	}
	held := holding(r)
	return slices.DeleteFunc(slices.Clone(r.Destinations), func(d string) bool {
		return slices.Contains(held, d) || slices.Contains(r.Dropped, d) || len(wanting(designs, b.Members, d)) > 0
	})
}

// narrow stops waiting for destinations that no Design of a batch wants any
// more, and lets the rest of the Release complete.
func (c *Controller) narrow(ctx context.Context, b *v1.ShippingBatch, designs []*state) error {
	host := find(designs, b.Host)
	if host.closed() || len(unwanted(designs, b, hosted(designs, b))) == 0 {
		return nil
	}
	gate := c.gate(b.Host)
	gate.Lock()
	defer gate.Unlock()
	s, err := c.load(ctx, b.Host)
	if err != nil {
		return err
	}
	r := s.hosted(b)
	gone := unwanted(designs, b, r)
	if len(gone) == 0 || c.busy(s, r) {
		return nil
	}
	recorded, err := s.rollout(r.Candidate)
	if err != nil {
		return err
	}
	return c.drop(ctx, s, r, recorded, gone)
}

// drop gives up destinations of one Release, whether it is planned or not.
func (c *Controller) drop(
	ctx context.Context,
	s *state,
	r *v1.Release,
	recorded *rollout.State,
	gone []string,
) error {
	note := func() {
		detail := capture.Summary(r.Batch + " " + strings.Join(gone, ", "))
		c.history(s, controllerActor, "", "destinations dropped", detail, subject(releaseKind, r.Candidate))
	}
	if recorded != nil {
		ids := destinationIDs(recorded.Plan, gone)
		if !recorded.Droppable(ids) {
			return nil
		}
		note()
		_, err := c.engine(s, r, s.candidate(r.Candidate)).Drop(ctx, *recorded, ids)
		return errors.Join(err)
	}
	if operated(r) && len(r.Attempts) > 0 {
		if slices.ContainsFunc(
			r.Attempts,
			func(e *v1.Effect) bool { return !e.Confirmed && slices.Contains(gone, e.Destination) },
		) {
			return nil
		}
		r.Dropped = append(r.Dropped, gone...)
		s.credit(r)
		note()
		return c.save(ctx, s)
	}
	if len(r.Attempts) > 0 || len(gone) == len(r.Destinations) {
		return nil
	}
	r.Destinations = slices.DeleteFunc(slices.Clone(r.Destinations), func(d string) bool {
		return slices.Contains(gone, d)
	})
	note()
	return c.save(ctx, s)
}

func destinationIDs(plan rollout.Plan, paths []string) []string {
	out := make([]string, 0, len(paths))
	for _, p := range paths {
		out = append(out, destinationID(plan, p))
	}
	return out
}

// orphaned reports that the Design that carries out a batch has closed while
// another one still wants a destination of it. That one ships the rest itself.
func orphaned(designs []*state, b *v1.ShippingBatch, r *v1.Release) bool {
	host := find(designs, b.Host)
	if r == nil || host == nil || !host.closed() {
		return false
	}
	// An explicitly fenced writer can leave an unreadable resource.
	// Keep the uncertainty on this Release. The successor must read and
	// enforce its own preconditions before it can change that resource.
	if !settled(r) && (!operated(r) || host.unknown(r.Candidate)) {
		return false
	}
	held := holding(r)
	return slices.ContainsFunc(b.Members, func(m *v1.ShippingMember) bool {
		s := find(designs, m.Design)
		return s.owesPublication() && stands(s, m) &&
			slices.ContainsFunc(s.needed(memberDestinations(m, r.Destinations)), func(d string) bool {
				return !slices.Contains(held, d) && !slices.Contains(r.Dropped, d)
			})
	})
}

// established refuses to close a Design whose stated publication is still
// owed. Deferral keeps it owed. Only the owner can take something off.
func (s *state) established(m *v1.Fulfillment) error {
	if !s.owesPublication() {
		return nil
	}
	var omit []string
	for _, ch := range s.Changes {
		if omitted(m, ch.Commission.Id) {
			omit = append(omit, ch.Commission.Id)
		}
	}
	if left := obligation.Outstanding(s.Design, omit...); len(left) > 0 {
		return stale("publication is still owed: " + strings.Join(left, "; ") + ". Establish it, or have the owner " +
			"exclude a member of the audience or agree that the Design ends at acceptance")
	}
	return nil
}

func audienceDetail(e *v1.AudienceDecision) string {
	names := make([]string, 0, len(e.Members))
	for _, m := range e.Members {
		names = append(names, m.Target+" "+strings.ToLower(strings.TrimPrefix(m.State.String(), "AUDIENCE_STATE_")))
	}
	return capture.Summary(strings.Join(names, ", ") + ": " + e.Source)
}
