package delivery

import (
	"context"
	"slices"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/delivery/knowledge"
	"github.com/joshsymonds/orrery/internal/delivery/obligation"
	"github.com/joshsymonds/orrery/internal/delivery/selection"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

const (
	shippingPart   = "shipping"
	acceptancePart = "acceptance"
	// recentBatches is how many finished batches the queue still shows.
	recentBatches = 10
)

func (c *Controller) shipmentView(
	ctx context.Context,
	s *state,
	i *v1.Invocation,
	r *v1.InspectRequest,
) (*connect.Response[v1.InspectResponse], error) {
	if i.GetRole() == implementer || i.GetConsultation() != "" {
		return nil, denied("ask your Engineer about release decisions")
	}
	if len(s.Agreements) == 0 {
		return nil, invalid("the draft has no agreement to ship under yet")
	}
	out := &v1.InspectResponse{Version: s.version}
	var err error
	if r.Part == assurancePart {
		if out.Assurance, err = c.assuranceView(ctx, s, i, r.Id); err != nil {
			return nil, err
		}
		return connect.NewResponse(out), nil
	}
	if r.Part == shippingPart {
		// The version is read first, so a later one shows whatever this misses.
		if out.Version, err = c.queueVersion(ctx, s, r.AfterVersion); err != nil {
			return nil, err
		}
		out.Shipping, err = c.shippingView(ctx, s)
	} else {
		if _, scope := knowledge.View(s.Design, i, "work", r.Id); scope != nil {
			return nil, invalid(scope.Error())
		}
		out.Acceptance, err = c.acceptanceView(ctx, s, r.Id)
	}
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(out), nil
}

// shippingView explains one repository's releases from the current records.
// It reads the committed decision and commits none of its own.
func (c *Controller) shippingView(ctx context.Context, s *state) (*v1.ShippingView, error) {
	l, policy, policyErr := c.laneOf(ctx, s)
	if l == nil {
		return nil, policyErr
	}
	designs, err := c.designs(ctx, l)
	if err != nil {
		return nil, err
	}
	out := &v1.ShippingView{Repository: l.Repository, Policy: l.PolicyVersion, Instructions: l.Instructions}
	for _, d := range designs {
		out.Instructions = merge(out.Instructions, d.Instructions)
		out.Hosted = append(out.Hosted, hostedResults(d)...)
	}
	l.scopes(out, designs)
	for n, b := range l.Batches {
		if !unfinished(b) && n < len(l.Batches)-recentBatches {
			continue
		}
		host := find(designs, b.Host)
		if host == nil && b.Host == b.Id {
			// A finished combination keeps its record.
			if host, err = c.snapshot(ctx, b.Host); err != nil {
				return nil, err
			}
		}
		out.Batches = append(out.Batches, batchView(b, host, designs))
	}
	if policyErr != nil {
		out.Targets = []*v1.ShippingTarget{{
			Action: "blocked", Why: "the shipping policy is invalid: " + policyErr.Error(),
		}}
		return out, nil //nolint:nilerr // The view carries the problem.
	}
	targets := l.targets(policy, designs)
	if len(targets) == 0 {
		// Work without a destination still shows what its Designs owe.
		targets = []string{"none"}
	}
	for _, target := range targets {
		in, inputErr := c.input(ctx, l, policy, designs, target)
		if inputErr != nil {
			return nil, inputErr
		}
		d, _, decideErr := selection.Decide(in)
		if decideErr != nil {
			return nil, invalid(decideErr.Error())
		}
		out.Targets = append(out.Targets, targetView(l, d, in))
		l.owed(out, d, target)
	}
	return out, nil
}

// scopes adds what each open Design owes its own audience.
func (l *lane) scopes(out *v1.ShippingView, designs []*state) {
	for _, d := range designs {
		if d.combination() == nil && !d.closed() {
			owes := obligation.Of(d.Design)
			out.Scopes = append(out.Scopes, owes)
			out.Obligations = append(out.Obligations, l.publications(d, owes)...)
		}
	}
}

// publications lists what a Design that states its scope still has to publish,
// for each Change and each destination of its audience, authorized or not.
func (l *lane) publications(s *state, owes *v1.DesignScope) []*v1.ShippingObligation {
	if !s.owesPublication() {
		return nil
	}
	var out []*v1.ShippingObligation
	for _, ch := range s.Changes {
		if ch.Generation != s.Generation {
			continue
		}
		if len(owes.Members) == 0 {
			out = append(out, l.publication(s, ch, "", obligation.Unresolved))
		}
		for _, m := range owes.Members {
			for _, d := range s.lacking(ch, m.Member) {
				out = append(out, l.publication(s, ch, d, obligation.Lacks(m)))
			}
		}
	}
	return out
}

// lacking lists the destinations of a member that do not have a Change yet.
func (s *state) lacking(ch *v1.Change, m *v1.AudienceMember) []string {
	if m.State == v1.AudienceState_AUDIENCE_STATE_EXCLUDED {
		return nil
	}
	done := s.reviewAccepted(s.candidate(ch.Candidate))
	return slices.DeleteFunc(slices.Clone(obligation.Destinations(m)), func(d string) bool {
		return done && obligation.Holds(s.Design, ch.Candidate, d) != nil
	})
}

func (l *lane) publication(s *state, ch *v1.Change, destination, detail string) *v1.ShippingObligation {
	out := &v1.ShippingObligation{
		Design: s.id, Change: ch.Commission.Id, Owed: string(selection.OwedRelease), Destination: destination,
		Detail: detail,
	}
	b := l.latest(&v1.ShippingMember{Design: s.id, Candidate: ch.Candidate})
	if b != nil && unfinished(b) && slices.Contains(b.Destinations, destination) {
		out.Batch = b.Id
	}
	return out
}

// owed adds what each open Design still has left, once across all targets.
func (l *lane) owed(out *v1.ShippingView, d selection.Decision, target string) {
	for _, o := range d.Obligations {
		next := &v1.ShippingObligation{
			Design: o.Design, Change: o.Change, Owed: string(o.Owed), Destination: o.Destination,
		}
		if o.Batch != "" {
			next.Batch = l.batchID(target, o.Batch)
		}
		if !slices.ContainsFunc(out.Obligations, func(other *v1.ShippingObligation) bool {
			return other.Design == next.Design && other.Change == next.Change && other.Owed == next.Owed &&
				other.Destination == next.Destination
		}) {
			out.Obligations = append(out.Obligations, next)
		}
	}
}

func targetView(l *lane, d selection.Decision, in selection.Input) *v1.ShippingTarget {
	out := &v1.ShippingTarget{
		Destination: d.Target.Destination, Action: string(d.Action), Why: d.Why, Wake: millis(d.Wake),
		Ready: entries(d.Ready), Coming: entries(d.Coming),
	}
	if d.Batch != nil && in.State.Batch != nil {
		out.Batch = l.batchID(d.Target.Destination, d.Batch.ID)
	}
	for _, r := range d.Rules {
		out.Rules = append(out.Rules, &v1.ShippingRule{Name: r.Name, Value: r.Value, Source: r.Source})
	}
	for _, companion := range d.Companions {
		r := companion.Relation
		out.Companions = append(out.Companions, &v1.ShippingCompanion{
			Relation: &v1.ShippingRelation{
				Id: r.Source, Kind: string(r.Kind), Change: r.Of.Design + "/" + r.Of.Change,
				WithDesign: r.With.Design, WithChange: r.With.Change, Reason: r.Reason, Expected: millis(r.Expected),
			},
			Waiting: companion.Waiting, Why: companion.Why,
		})
	}
	return out
}

func entries(all []selection.Entry) []*v1.ShippingEntry {
	out := make([]*v1.ShippingEntry, 0, len(all))
	for _, e := range all {
		next := &v1.ShippingEntry{
			Revision: e.Revision, Phase: e.Phase, Ready: millis(e.ReadyAt), Deadline: millis(e.Deadline),
			Expected: millis(e.Expected), Uncertain: e.Uncertain,
		}
		for _, covered := range e.Covers {
			next.Covers = append(next.Covers, &v1.ShippingMember{
				Design: covered.Design, Candidate: covered.Candidate, Changes: covered.Changes,
			})
		}
		for _, d := range e.Dependencies {
			next.Dependencies = append(next.Dependencies, &v1.ShippingDependency{
				Design: d.On.Design, Change: d.On.Change, Met: d.Met, Source: d.Source, Reason: d.Reason,
			})
		}
		for _, b := range e.Blockers {
			next.Blockers = append(next.Blockers, &v1.ShippingBlocker{Kind: string(b.Kind), Detail: b.Detail})
		}
		out = append(out, next)
	}
	return out
}

func batchView(b *v1.ShippingBatch, host *state, designs []*state) *v1.ShippingBatchView {
	out := &v1.ShippingBatchView{Batch: b}
	r := hosted(designs, b)
	if r == nil {
		// The record that shipped it has closed. Any member still open has the receipt.
		for _, m := range b.Members {
			if s := find(designs, m.Design); s != nil && s.release(m.Candidate).GetBatch() == b.Id {
				r = s.release(m.Candidate)
			}
		}
	}
	if r != nil {
		out.Receipts, out.Released, out.Health, out.Waiting = r.Attempts, r.Released, r.Health, r.Waiting
		out.Builds = r.Builds
	}
	combinationView(out, host)
	for _, s := range append([]*state{host}, designs...) {
		if s != nil && len(out.Incidents) == 0 {
			out.Incidents = slices.Clone(s.about(b.Id))
		}
	}
	return out
}

// combinationView adds what the record of a combination did to be accepted.
func combinationView(out *v1.ShippingBatchView, host *state) {
	if host == nil || host.combination() == nil {
		return
	}
	// A combination has no Director and is not listed with the Designs, so
	// what only the owner can decide about it shows here.
	for _, n := range host.Notices {
		if n.Recipient == owner && !n.Acknowledged {
			out.Notices = append(out.Notices, n)
		}
	}
	out.Reviews = uint32(len(host.Reviews)) //nolint:gosec // The count fits in uint32 for any stored record.
	for _, a := range host.Attempts {
		// A reused result was never dispatched here.
		if a.Origin == shippingOrigin && a.Execution != "" {
			out.Checks++
		}
	}
}

func hostedResults(s *state) []*v1.HostedResult {
	var out []*v1.HostedResult
	for _, a := range s.Attempts {
		if a.Origin != hostedOrigin {
			continue
		}
		next := &v1.HostedResult{
			Design: s.id, Candidate: a.Subject.GetId(), Name: a.Id, Revision: a.Manifest.GetRevision(),
			State: pending, Observation: a.Observation,
		}
		if a.Ended != 0 {
			next.State = failed
			if a.Status.GetPhase() == passed {
				next.State = passed
			}
			if slices.ContainsFunc(s.Observations, func(o *v1.Observation) bool {
				return o.Id == a.Observation && o.GetExitCode() == noResult
			}) {
				next.State = "no result"
			}
		}
		out = append(out, next)
	}
	return out
}
