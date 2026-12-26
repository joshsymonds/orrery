package delivery

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/delivery/assurance"
	"github.com/joshsymonds/orrery/internal/delivery/knowledge"
	"github.com/joshsymonds/orrery/internal/delivery/obligation"
	"github.com/joshsymonds/orrery/internal/delivery/rollout"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

const (
	assurancePart = "assurance"
	// timePassed answers a wait whose own time came before its event.
	timePassed = "The time given for this wait has come. The event was not reported."
)

// The states of a resource that a plan changes.
const (
	resourceConfirmed  = "confirmed"
	resourceUncertain  = "uncertain"
	resourceAuthorized = "authorized"
	resourceWithheld   = "withheld"
)

// revisePlan puts a Shipper's plan in force on its own Release.
func (c *Controller) revisePlan(s *state, i *v1.Invocation, op string, plan *v1.ReleasePlan) error {
	if err := assurance.Plan(s.release(i.Subject.Id), plan, i.Id, op, c.now()); err != nil {
		return invalid(err.Error())
	}
	return nil
}

// assure records a Shipper's judgement of one claim. The evidence must be on
// this record and within the Shipper's commission.
func (c *Controller) assure(s *state, i *v1.Invocation, op string, a *v1.ReleaseAssessment) error {
	visible, err := knowledge.View(s.Design, i, "observations", "")
	if err != nil {
		return invalid(err.Error())
	}
	cited := make([]*v1.Observation, 0, len(a.Observations))
	for _, id := range a.Observations {
		o := observation(visible, id)
		if o == nil {
			return invalid("cite observations that this Release's Shipper can read; there is no " + id)
		}
		cited = append(cited, o)
	}
	if err = assurance.Assess(s.release(i.Subject.Id), a, cited, visible.GetObservations(), i.Id, op, c.now()); err != nil {
		return invalid(err.Error())
	}
	return nil
}

func observation(d *v1.Design, id string) *v1.Observation {
	for _, o := range d.GetObservations() {
		if o.Id == id {
			return o
		}
	}
	return nil
}

// permitWrite adds to a permit what the Release's own Shipper has to do first:
// decide under changed instructions, and supply the evidence that its plan waits
// for. A Shipper starts without either, because nobody else can bring them.
// Restoring earlier software waits for no claim.
func (c *Controller) permitWrite(
	ctx context.Context,
	s *state,
	r *v1.Release,
	k *v1.Candidate,
	dest string,
	rollback bool,
) (rollout.Permit, error) {
	return c.permitStep(ctx, s, r, k, dest, "", rollback)
}

// permitStep is permitWrite for the write of one step of the plan in force. The
// write waits for the claims of that step. An unnamed step leaves it to the plan.
func (c *Controller) permitStep(
	ctx context.Context,
	s *state,
	r *v1.Release,
	k *v1.Candidate,
	dest, step string,
	rollback bool,
) (rollout.Permit, error) {
	given, err := c.permit(ctx, s, r, k, dest, rollback)
	if err != nil || rollback {
		return given, err
	}
	if slices.Contains(r.Reassessing, dest) {
		return rollout.Permit{}, &rollout.RefusalError{
			Reason: "the delivery instructions changed; the Shipper publishes here again when it has reassessed this",
		}
	}
	if awaited := assurance.AwaitedBy(r, dest, step); len(awaited) > 0 {
		return rollout.Permit{}, &rollout.RefusalError{
			Reason: "the plan holds this write until its claims are met: " + strings.Join(awaited, ", "),
		}
	}
	return given, nil
}

// effectAt returns the last publication of a Release at a resource, or nil.
// One that was rolled back since is gone.
func effectAt(r *v1.Release, resource string) *v1.Effect {
	for _, e := range slices.Backward(r.GetAttempts()) {
		if e.Destination == resource {
			if e.Rollback {
				return nil
			}
			return e
		}
	}
	return nil
}

// resourceState says what holds a resource, as the gates that write it decide.
// step is the step of the plan that would write it, or empty.
func (c *Controller) resourceState(
	ctx context.Context,
	s *state,
	r *v1.Release,
	k *v1.Candidate,
	resource, step string,
) (string, string, error) {
	switch e := effectAt(r, resource); {
	case e.GetConfirmed():
		return resourceConfirmed, "", nil
	case e != nil:
		return resourceUncertain, e.Uncertainty, nil
	}
	if obligation.Guarded(resource) {
		if awaited := assurance.AwaitedBy(r, resource, step); len(awaited) > 0 {
			return resourceWithheld, "the plan holds it until its claims are met: " + strings.Join(awaited, ", "), nil
		}
		return c.guardedState(ctx, s, r, k, resource)
	}
	if !slices.Contains(r.Destinations, resource) {
		// permit takes the membership of a Release as given.
		return resourceWithheld, "because no grant of this Release covers it", nil
	}
	_, err := c.permitStep(ctx, s, r, k, resource, step, false)
	if err == nil {
		return resourceAuthorized, "", nil
	}
	if ctx.Err() != nil {
		return "", "", err
	}
	return resourceWithheld, err.Error(), nil
}

// awaken ends each wait whose time has come. The time is absolute, so a
// restart neither extends it nor repeats what it caused.
func (c *Controller) awaken(ctx context.Context, s *state) error {
	if s.closed() {
		return nil
	}
	now, due := c.now().UnixMilli(), false
	for _, w := range s.Waits {
		if w.Satisfied || w.Until == 0 || w.Until > now {
			continue
		}
		signal := &v1.Signal{Event: w.Reason.Event, QuestionId: w.Reason.QuestionId, Detail: timePassed}
		s.Signals = append(s.Signals, signal)
		s.match(w, signal)
		due = true
	}
	if !due {
		return nil
	}
	return c.save(ctx, s)
}

// nextWait is the earliest time that a wait of this record names, in Unix
// milliseconds, or zero.
func (s *state) nextWait() int64 {
	var next int64
	if s.closed() {
		return 0
	}
	for _, w := range s.Waits {
		if !w.Satisfied && w.Until != 0 && (next == 0 || w.Until < next) {
			next = w.Until
		}
	}
	return next
}

// wait records what a role waits for. Only a Shipper's wait has a time.
func (c *Controller) wait(s *state, i *v1.Invocation, w *v1.WaitRequest, out *v1.ActResponse) error {
	reason := &v1.Signal{Event: w.Event, Detail: w.Detail, Change: w.Change}
	if err := s.wait(i, reason, w.RequireAcceptance, out); err != nil {
		return err
	}
	return s.until(i, w.Until, c.now())
}

// until gives a Shipper's wait an end of its own.
func (s *state) until(i *v1.Invocation, until int64, now time.Time) error {
	switch {
	case until == 0:
		return nil
	case i.Role != shipper:
		return denied("only a Shipper waits for a time; name the event to wait for")
	case until <= now.UnixMilli():
		return invalid("give a time that is still ahead")
	}
	s.Waits[len(s.Waits)-1].Until = until
	return nil
}

// reassured tells the Director about a published Release again when the
// execution that ended judged one of its claims.
func (s *state) reassured(r *v1.Release, k *v1.Candidate, execution string) {
	if slices.ContainsFunc(r.GetAssessments(), func(a *v1.ReleaseAssessment) bool { return a.Actor == execution }) {
		s.handoff(k)
	}
}

// resume gives a new Release what an earlier one of the same software planned, established and read. Its instructions
// stay as they were selected, and so does the pause of a destination that they affect.
func resume(next, earlier *v1.Release) {
	assurance.Inherit(next, earlier)
	if earlier == nil || len(next.Guidance) > 0 {
		return
	}
	from := proto.CloneOf(earlier)
	next.Guidance, next.Reassessing = from.Guidance, from.Reassessing
	for _, g := range next.Guidance {
		// The texts stay with the record that read them.
		g.Record = cmp.Or(g.Record, from.Host)
	}
}

// planned is what a new Release of a Candidate continues from.
func (s *state) planned(candidate string) *v1.Release {
	if r := s.release(candidate); r != nil {
		return r
	}
	return s.record.Withdrawn[candidate]
}

// remember keeps what a Release learned that is withdrawn before it wrote.
func (s *state) remember(r *v1.Release) {
	if len(r.Plans)+len(r.Guidance) == 0 {
		return
	}
	if s.record.Withdrawn == nil {
		s.record.Withdrawn = map[string]*v1.Release{}
	}
	kept := &v1.Release{Candidate: r.Candidate}
	resume(kept, r)
	// A shared receipt of a dissolved combination has no pause of its own. A pause that the member's Release had stays
	// until its Shipper decides about it.
	if earlier := s.record.Withdrawn[r.Candidate]; earlier != nil {
		for _, at := range earlier.Reassessing {
			if !slices.Contains(kept.Reassessing, at) {
				kept.Reassessing = append(kept.Reassessing, at)
			}
		}
	}
	s.record.Withdrawn[r.Candidate] = kept
}

// assuranceView explains one Release from the records. Publication, health,
// the claims and fulfillment stay separate facts in it.
func (c *Controller) assuranceView(
	ctx context.Context,
	s *state,
	i *v1.Invocation,
	id string,
) (*v1.AssuranceView, error) {
	ctx = readOnce(ctx)
	if id == "" && i.GetRole() == shipper {
		id = i.Subject.Id
	}
	r, k := s.release(id), s.candidate(id)
	if r == nil || k == nil || !knowledge.CanRead(s.Design, i, subject(releaseKind, id)) {
		return nil, invalid("select a Release by its Candidate; part releases lists them")
	}
	out := &v1.AssuranceView{
		Candidate: id, Revision: s.publishedRevision(id), Plan: assurance.Current(r), Released: r.Released,
		Health: r.Health, Assurance: assurance.Standing(r), Delivered: s.Delivered != nil,
	}
	// A shared Release was planned and observed on the record that carries it out.
	host := s
	if r.Host != "" {
		var err error
		if host, err = c.snapshot(ctx, r.Host); err != nil {
			return nil, err
		}
	}
	claimViews(out, r, host.Design)
	if r.Host == "" {
		if err := c.stepViews(ctx, out, s, r, k); err != nil {
			return nil, err
		}
		a, err := c.approvals(ctx, s)
		if err != nil {
			return nil, err
		}
		out.Bindings = a.usable()
	}
	for _, w := range host.Waits {
		if !w.Satisfied && host.invocation(w.Recipient).GetSubject().GetKind() == releaseKind {
			out.Waits = append(out.Waits, w)
		}
	}
	return out, c.prior(ctx, s, r, out)
}

func claimViews(out *v1.AssuranceView, r *v1.Release, host *v1.Design) {
	var written int64
	for _, e := range r.Attempts {
		written = max(written, e.UnixMillis)
	}
	seen := map[string]bool{}
	for _, claim := range assurance.Claims(r) {
		var newest int64
		for _, a := range append(slices.Clone(claim.Contrary), claim.Latest) {
			for _, id := range a.GetObservations() {
				o := observation(host, id)
				if o == nil {
					continue
				}
				if a == claim.Latest {
					newest = max(newest, o.UnixMillis)
				}
				if !seen[id] {
					seen[id] = true
					out.Observations = append(out.Observations, o)
				}
			}
		}
		out.Claims = append(out.Claims, &v1.ClaimView{
			Claim: claim.ReleaseClaim, Standing: claim.Standing, Assessment: claim.Latest, Contrary: claim.Contrary,
			Carried: claim.Carried, BeforeLastWrite: newest != 0 && newest < written,
		})
	}
}

// stepViews says, for each step of the plan in force, what holds it, from the gates that would write each of its
// resources. A step is held when a resource is not authorized for it, when it names nothing, or when it would repeat
// a confirmed effect.
func (c *Controller) stepViews(
	ctx context.Context,
	out *v1.AssuranceView,
	s *state,
	r *v1.Release,
	k *v1.Candidate,
) error {
	resources := slices.Clone(r.Destinations)
	for _, step := range out.Plan.GetSteps() {
		var held []string
		if len(step.Resources) == 0 {
			held = append(held, "the step names nothing that it changes")
		}
		for _, resource := range step.Resources {
			state, detail, err := c.resourceState(ctx, s, r, k, resource, step.Id)
			if err != nil {
				return err
			}
			if state != resourceAuthorized {
				held = append(held, strings.TrimSpace(resource+" is "+state+" "+detail))
			}
		}
		out.Steps = append(out.Steps, &v1.StepView{Id: step.Id, Held: strings.Join(held, "; ")})
		resources = append(resources, step.Resources...)
	}
	for _, e := range r.Attempts {
		resources = append(resources, e.Destination)
	}
	slices.Sort(resources)
	for _, resource := range slices.Compact(resources) {
		state, detail, err := c.resourceState(ctx, s, r, k, resource, "")
		if err != nil {
			return err
		}
		out.Resources = append(out.Resources, &v1.ResourceView{Resource: resource, State: state, Detail: detail})
	}
	return nil
}

// prior lists what went wrong with other Releases of the repository that open
// Designs still hold, for a Shipper to consider before it takes a risk.
func (c *Controller) prior(ctx context.Context, s *state, own *v1.Release, out *v1.AssuranceView) error {
	l, err := c.loadLane(ctx, laneID(s.agreement().Repository))
	if err != nil {
		return err
	}
	l.Repository = s.agreement().Repository
	designs, err := c.designs(ctx, l)
	if err != nil {
		return err
	}
	for _, d := range designs {
		for _, r := range d.Releases {
			if d.id == s.id && r.Candidate == own.Candidate && r.Batch == own.Batch || r.Host != "" {
				continue
			}
			if one := d.summary(r); one != nil {
				one.Design = d.id
				out.Prior = append(out.Prior, one)
			}
		}
	}
	return nil
}

// summary says what went wrong with a Release and which records show it, or nil.
func (s *state) summary(r *v1.Release) *v1.PriorReleaseSummary {
	out := &v1.PriorReleaseSummary{Candidate: r.Candidate}
	var parts []string
	for _, i := range s.Incidents {
		if i.Candidate == r.Candidate && i.Batch == r.Batch &&
			(i.Condition == incidentStopped || i.Condition == incidentUnreported) {
			out.Incidents = append(out.Incidents, i.Id)
			parts = append(parts, i.Condition+" at "+i.Destination+": "+i.Observed, i.Resolution)
		}
	}
	if r.Failure != "" {
		parts = append(parts, r.Failure)
	}
	if r.Health == failed || r.Health == "unknown" {
		parts = append(parts, "health "+r.Health, r.Waiting)
	}
	for _, claim := range assurance.Claims(r) {
		if claim.Standing == assurance.Failed {
			parts = append(parts, claim.Id+" failed: "+claim.Latest.Explanation)
			out.Observations = append(out.Observations, claim.Latest.Observations...)
		}
	}
	out.Detail = strings.Join(slices.DeleteFunc(parts, func(p string) bool { return p == "" }), "; ")
	if out.Detail == "" {
		return nil
	}
	if n := len(r.Attempts); n > 0 {
		out.OperationId = r.Attempts[n-1].OperationId
	}
	return out
}

// sharedAssurance reports whether two receipts of a Release judge it alike.
func sharedAssurance(a, b *v1.Release) bool {
	return assurance.Standing(a) == assurance.Standing(b) &&
		slices.Equal(assurance.Outstanding(a), assurance.Outstanding(b))
}
