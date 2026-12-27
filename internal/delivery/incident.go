package delivery

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/alertinbox"
	"github.com/joshsymonds/orrery/internal/delivery/capture"
	"github.com/joshsymonds/orrery/internal/delivery/obligation"
	"github.com/joshsymonds/orrery/internal/delivery/rollout"
	"github.com/joshsymonds/orrery/internal/delivery/selection"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/notice"
)

// The conditions of a Release that need somebody.
const (
	incidentStopped = "stopped"
	incidentBlocked = "blocked"
	// incidentAuthority lacks an approval or a grant.
	incidentAuthority = "authority"
	// incidentUnresolved is a Shipper that ended without a confirmed result.
	incidentUnresolved = "unresolved"
	// incidentUnreported reached the owner by a route that needs no
	// controller, and no record of this controller explains it yet.
	incidentUnreported = "unreported"
	// queuePart marks the ID of an incident that the repository's lane found.
	queuePart = "/queue/"
	// firing is the state the clients know an alert by.
	firing = "firing"
)

// unmet is a decision that work without a Release waits for.
type unmet struct {
	design, candidate, destination, condition, why string
}

// incidents records what now needs somebody, and what no longer does. All of
// it follows from the saved rollouts, so a crash at any point loses nothing.
// The record is committed before the owner hears of it.
func (c *Controller) incidents(ctx context.Context, s *state) error {
	was := proto.CloneOf(&v1.Design{Incidents: s.Incidents})
	found, kept, err := c.look(s)
	if err != nil {
		return err
	}
	matched := map[string]bool{}
	for _, f := range found {
		matched[c.occurs(s, f, "").Id] = true
	}
	for _, i := range s.Incidents {
		if i.Host != s.id || i.Resolved != 0 || kept[i.Candidate] {
			continue
		}
		if !matched[i.Id] {
			err = c.concludeIncident(s, i)
		}
		if err == nil && i.Resolved == 0 {
			err = c.describe(ctx, s, i)
		}
		if err != nil {
			return err
		}
		s.tellDirector(i)
	}
	if !proto.Equal(was, &v1.Design{Incidents: s.Incidents}) {
		err = c.save(ctx, s)
	}
	if err != nil {
		return err
	}
	// A record that ended has no later pass to tell its lane.
	c.wakeLane(s)
	return c.alertOwner(ctx, s)
}

// look finds what the Releases and the accepted work of a record wait for. kept names the Candidates whose incidents
// stay as they are for now.
func (c *Controller) look(s *state) (found []*v1.ReleaseIncident, kept map[string]bool, err error) {
	kept = map[string]bool{}
	for _, r := range s.Releases {
		if r.Host != "" || s.release(r.Candidate) != r {
			// The rollout of a Candidate belongs to its current Release.
			continue
		}
		if c.busy(s, r) || s.Execution == paused {
			// A health check runs, and its waits are half written, or nothing is due until the owner resumes.
			kept[r.Candidate] = true
			continue
		}
		current, lookErr := s.conditions(r)
		if lookErr != nil {
			return nil, nil, lookErr
		}
		found = append(found, current...)
	}
	for _, k := range s.Candidates {
		if s.ungranted(k) {
			found = append(found, &v1.ReleaseIncident{
				Candidate: k.Submission.Id, Condition: incidentAuthority, Observed: "no destination is authorized",
			})
		}
	}
	return found, kept, nil
}

// conditions are what one Release waits for that time alone does not bring.
func (s *state) conditions(r *v1.Release) ([]*v1.ReleaseIncident, error) {
	recorded, err := s.rollout(r.Candidate)
	if err != nil || s.closed() {
		return nil, err
	}
	base := func(condition, destination, observed string) *v1.ReleaseIncident {
		return &v1.ReleaseIncident{
			Candidate: r.Candidate, Batch: r.Batch, Condition: condition, Destination: destination, Observed: observed,
		}
	}
	guarded, active, err := s.guardedConditions(r, base)
	if err != nil {
		return nil, err
	}
	return append(guarded, s.fileConditions(r, recorded, base, len(guarded) > 0 || active)...), nil
}

// raise makes an incident of one Release.
type raise func(condition, destination, observed string) *v1.ReleaseIncident

// fileConditions are those of the rollout and of the Shipper. attended is set
// while guarded operations still go on or already say what they need.
func (s *state) fileConditions(
	r *v1.Release,
	recorded *rollout.State,
	base raise,
	attended bool,
) []*v1.ReleaseIncident {
	if recorded != nil && recorded.Stop != nil {
		stop := recorded.Stop
		i := base(incidentStopped, path(recorded.Plan, stop.Destination), headline(stop.Reason))
		i.Id = recorded.Occurrence(stop.Effect)
		return []*v1.ReleaseIncident{i}
	}
	if r.Blocked {
		return []*v1.ReleaseIncident{base(incidentBlocked, "", headline(r.Waiting))}
	}
	if recorded == nil && len(r.Needs) > 0 {
		return []*v1.ReleaseIncident{base(incidentAuthority, "", headline(r.Waiting))}
	}
	out := ungrantedWaits(recorded, base)
	if !attended && r.Discovery && len(r.Transitions) == 0 && s.invocation(r.Execution).GetFault() == "" &&
		s.unresolved(r, nil) {
		return []*v1.ReleaseIncident{
			base(incidentAuthority, "", "its investigation ended and nothing may be published yet"),
		}
	}
	if len(out) == 0 && !attended && s.unresolved(r, recorded) {
		out = append(out, base(incidentUnresolved, "", "its Shipper ended without a confirmed result"))
	}
	return out
}

// ungrantedWaits are the destinations of a rollout that wait for a permission.
func ungrantedWaits(recorded *rollout.State, base raise) []*v1.ReleaseIncident {
	if recorded == nil || recorded.Restoring() {
		// What a rollback still needs shows with the stop it answers.
		return nil
	}
	var out []*v1.ReleaseIncident
	for _, w := range recorded.Waits {
		if len(w.Needs) > 0 {
			out = append(out, base(incidentAuthority, path(recorded.Plan, w.Destination), headline(w.Reason)))
		}
	}
	return out
}

// unresolved reports a Release that is still owed and whose Shipper ended
// before a confirmed result, without naming an event that it waits for. The
// controller continues a rollout by itself only once it began.
func (s *state) unresolved(r *v1.Release, recorded *rollout.State) bool {
	k := s.candidate(r.Candidate)
	if i := s.invocation(r.Execution); obligation.Delegated(s.Design) && i.GetStatus() == blocked && i.Fault == "" {
		return false // The Director judges the Shipper's question or report.
	}
	return s.invocation(r.Execution).GetState() == ended && !r.Released && r.Failure == "" &&
		(recorded == nil || s.beginning(r, recorded)) && s.publishable(k) && s.publicationOwed(k) &&
		!slices.ContainsFunc(s.Waits, func(w *v1.Dependency) bool {
			return !w.Satisfied && w.Recipient == r.Execution
		})
}

// headline is the part of a reason that may leave this record. What a command
// printed follows on lines of its own.
func headline(reason string) string {
	first, _, _ := strings.Cut(reason, "\n")
	return strings.TrimSuffix(first, ":")
}

// ungranted reports accepted work that only a grant can move on.
func (s *state) ungranted(k *v1.Candidate) bool {
	if s.closed() || s.combination() != nil || !s.publishable(k) || s.release(k.Submission.Id) != nil {
		return false
	}
	return len(s.destinations(k)) == 0 || validateDestinations(s.agreement(), k.Submission) != nil
}

// occurs returns the open incident of a condition, and opens one if it is new.
// part is queuePart for one that the lane found, and empty otherwise.
func (c *Controller) occurs(s *state, f *v1.ReleaseIncident, part string) *v1.ReleaseIncident {
	n := 0
	for _, i := range s.Incidents {
		if i.Host != s.id || strings.Contains(i.Id, queuePart) != (part != "") {
			continue
		}
		if f.Condition == incidentStopped {
			if i.Id == f.Id {
				i.Condition, i.Destination, i.Observed = f.Condition, f.Destination, f.Observed
				return i
			}
			continue
		}
		if i.Candidate != f.Candidate || i.Condition != f.Condition {
			continue
		}
		n++
		if i.Resolved == 0 && i.Destination == f.Destination &&
			(f.Condition != incidentBlocked || i.Observed == f.Observed) {
			i.Observed = f.Observed
			return i
		}
	}
	if f.Condition != incidentStopped {
		f.Id = strings.Join([]string{s.id, f.Candidate, f.Condition}, "/") + cmp.Or(part, "/") + strconv.Itoa(n)
	}
	f.Host, f.Opened, f.Alert = s.id, c.now().UnixMilli(), alertID(f.Id)
	s.Incidents = append(s.Incidents, f)
	c.history(s, controllerActor, "", "release incident", f.Id+" "+f.Observed, subject(releaseKind, f.Candidate))
	return f
}

// alertID is the same for one incident however often it is raised.
func alertID(incident string) string {
	const size = 16
	sum := sha256.Sum256([]byte(incident))
	return "n-" + hex.EncodeToString(sum[:size])
}

// concludeIncident resolves an incident whose condition has ended. A stop that was
// answered stays open until the outcome is verified and nothing can still pick
// the stopped Release up.
func (c *Controller) concludeIncident(s *state, i *v1.ReleaseIncident) error {
	recorded, err := s.rollout(i.Candidate)
	if err != nil {
		return err
	}
	l, err := s.guarded(i.Candidate)
	if err != nil {
		return err
	}
	s.where(i, recorded, &l)
	if s.closed() {
		if !s.lingers(i, recorded, &l) {
			c.resolveIncident(s, i, "its record ended", false)
		}
		return nil
	}
	if strings.Contains(i.Id, queuePart) {
		// The lane knows whether it still waits, unless it left the queue.
		if s.release(i.Candidate) != nil || !s.publishable(s.candidate(i.Candidate)) {
			c.resolveIncident(s, i, "the work left the queue", false)
		}
		return nil
	}
	if i.Condition != incidentStopped && i.Condition != incidentUnreported {
		c.resolveIncident(s, i, "the Release no longer waits for it", false)
		return nil
	}
	if p := operationOf(&l, i.Id); p != nil {
		c.concludeOperation(s, i, &l, p)
		return nil
	}
	c.concludeStop(s, i, recorded)
	return nil
}

func (c *Controller) concludeStop(s *state, i *v1.ReleaseIncident, recorded *rollout.State) {
	effect, _, _ := strings.Cut(i.Id, "/")
	switch {
	case recorded == nil:
		c.resolveIncident(s, i, "the Release was withdrawn", false)
	case recorded.Stop != nil:
		c.resolveIncident(s, i, "the rollout stopped again at "+path(recorded.Plan, recorded.Stop.Destination), false)
	case !recorded.Recovered(effect) || len(recorded.Exposures()) > 0:
	case recorded.Restoring():
		text := "restored " + strings.Join(i.Restored, ", ")
		if owed := append(slices.Clone(i.Untouched), i.Restored...); len(owed) > 0 {
			text += "; not shipped to " + strings.Join(owed, ", ")
		}
		c.resolveIncident(s, i, text, true)
	default:
		c.resolveIncident(s, i, i.Destination+" was verified healthy", true)
	}
}

func (c *Controller) resolveIncident(s *state, i *v1.ReleaseIncident, why string, recovered bool) {
	i.Resolved, i.Resolution, i.Recovered = c.now().UnixMilli(), why, recovered
	i.Actions, i.Exposures = nil, nil
	c.history(s, controllerActor, "", "release incident resolved", i.Id+" "+why, subject(releaseKind, i.Candidate))
}

// lingers reports whether something can still come of what an incident is about: a resource can pick the version up, or
// a command whose result nobody knows can still write.
func (s *state) lingers(i *v1.ReleaseIncident, recorded *rollout.State, l *rollout.Ledger) bool {
	p := operationOf(l, i.Id)
	return recorded != nil && len(recorded.Exposures()) > 0 || len(l.Exposures(s.unheld()...)) > 0 ||
		p != nil && p.Uncertain() && p.Unsettled()
}

// where records where the Release of an incident is now.
func (s *state) where(i *v1.ReleaseIncident, recorded *rollout.State, l *rollout.Ledger) {
	if recorded == nil && len(l.Transitions) == 0 {
		return
	}
	i.Published, i.Exposures, i.Untouched, i.Restored = nil, nil, nil, nil
	if recorded != nil {
		s.survey(i, recorded)
	}
	s.surveyOperations(i, s.release(i.Candidate), l)
}

// survey adds what a rollout did to the facts of an incident.
func (s *state) survey(i *v1.ReleaseIncident, recorded *rollout.State) {
	paths := func(ids []string) []string {
		out := make([]string, 0, len(ids))
		for _, id := range ids {
			out = append(out, path(recorded.Plan, id))
		}
		return out
	}
	i.Expected, i.Evidence = recorded.Plan.Artifact.Digest, recorded.Evidence()
	i.Restored, i.Untouched = paths(recorded.Status().Restored), paths(recorded.Untouched())
	exposed := recorded.Exposures()
	for _, stage := range recorded.Plan.Stages {
		for _, d := range stage.Destinations {
			if recorded.Holds(d.ID) {
				i.Published = append(i.Published, d.Path)
			}
			if d.Path == i.Destination {
				i.Stage = stage.Name
			}
			for _, e := range exposed[d.ID] {
				i.Exposures = append(i.Exposures, &v1.ReleaseExposure{
					Destination: d.Path, Resource: e.Resource, How: e.How,
				})
			}
		}
	}
}

// describe refreshes the facts and the choices of an open incident.
func (c *Controller) describe(ctx context.Context, s *state, i *v1.ReleaseIncident) error {
	recorded, err := s.rollout(i.Candidate)
	if err != nil {
		return err
	}
	lane, _, err := c.laneOf(ctx, s)
	if lane == nil {
		return err
	}
	r, k := s.release(i.Candidate), s.candidate(i.Candidate)
	i.Designs = nil
	if b := lane.batch(i.Batch); b != nil {
		for _, m := range b.Members {
			i.Designs = append(i.Designs, proto.CloneOf(m))
		}
	} else {
		i.Designs = []*v1.ShippingMember{{
			Design: s.id, Candidate: i.Candidate, Changes: k.GetSubmission().GetChanges(), Revision: k.GetRevision(),
		}}
	}
	l, err := s.guarded(i.Candidate)
	if err != nil {
		return err
	}
	s.where(i, recorded, &l)
	ship := s.invocation(r.GetExecution())
	if (i.Condition == incidentStopped || i.Condition == incidentUnresolved) &&
		(ship == nil || ship.State != running && ship.State != queued) {
		i.Unattended = true
	}
	i.Actions = nil
	if !s.closed() {
		c.offer(ctx, s, i, r, k, recorded)
		s.offerOperation(i, r, &l)
	}
	return nil
}

// offer gives an incident the choices that the owner can make now.
func (c *Controller) offer(
	ctx context.Context,
	s *state,
	i *v1.ReleaseIncident,
	r *v1.Release,
	k *v1.Candidate,
	recorded *rollout.State,
) {
	switch i.Condition {
	case incidentStopped, incidentUnreported:
		if recorded != nil && !obligation.Guarded(i.Destination) {
			c.answers(ctx, s, r, k, i, recorded)
		}
	case incidentBlocked:
		if r != nil && recorded == nil && r.Execution == "" &&
			(r.GetBuilds() > 0 || k.GetSubmission().GetPackage() != nil) {
			i.Actions = append(i.Actions, s.decision(i, "retry", "Prepare the package again"))
		}
		if obligation.Guarded(i.Destination) {
			i.Actions = append(i.Actions, s.reship(r)...)
		}
	case incidentUnresolved:
		i.Actions = append(i.Actions, s.reship(r)...)
	case incidentAuthority:
		if !obligation.Guarded(i.Destination) {
			i.Actions = s.authorize(i, r, k, recorded)
		}
	}
}

// reship offers a new Shipper in the place of one that ended without success.
func (s *state) reship(r *v1.Release) []*v1.IncidentAction {
	ship := s.invocation(r.GetExecution())
	if ship.GetState() != ended || ship.GetFault() == "" && ship.GetStatus() != blocked &&
		ship.GetStatus() != inconclusive && !s.leavesPause(r) {
		return nil
	}
	return []*v1.IncidentAction{{
		Name: "retry", Detail: "Start another Shipper", Design: s.id,
		Control: &v1.IncidentAction_Retry{Retry: ship.Id},
	}}
}

func (s *state) decision(i *v1.ReleaseIncident, name, detail string) *v1.IncidentAction {
	return &v1.IncidentAction{
		Name: name, Detail: detail, Design: s.id,
		Control: &v1.IncidentAction_Rollout{Rollout: &v1.RolloutDecision{
			Candidate: i.Candidate, Incident: i.Id, Reason: detail,
		}},
	}
}

// answers are the decisions a stopped rollout takes now, with the approvals
// that a restoration still lacks.
func (c *Controller) answers(
	ctx context.Context,
	s *state,
	r *v1.Release,
	k *v1.Candidate,
	i *v1.ReleaseIncident,
	recorded *rollout.State,
) {
	if stop := recorded.Stop; stop != nil {
		switch {
		case stop.Changed:
			i.Actions = append(i.Actions, s.decision(i, "replace", "Replace what "+i.Destination+" holds now"))
		case recorded.Verifying(stop.Effect):
			i.Actions = append(
				i.Actions,
				s.decision(i, "retry verification", "Look again at the health of "+i.Destination),
			)
		default:
			i.Actions = append(i.Actions, s.decision(i, "retry", "Try "+i.Destination+" again"))
		}
	} else if !recorded.Restoring() {
		// A decision was made and its outcome is not known yet.
		return
	}
	var lacking []string
	for _, id := range recorded.Restorable() {
		dest := path(recorded.Plan, id)
		a := s.decision(i, "restore", "Restore what "+dest+" held before")
		a.GetRollout().Rollback = []string{dest}
		given, err := c.permit(ctx, s, r, k, dest, true)
		if err != nil {
			a.Detail += ". It waits: " + headline(err.Error())
		}
		for _, name := range recorded.RollbackApprovals(id) {
			if err == nil && !slices.Contains(given.Approvals, name) {
				a.Needs = append(a.Needs, name)
			}
		}
		lacking = append(lacking, a.Needs...)
		i.Actions = append(i.Actions, a)
	}
	i.Actions = append(i.Actions, approvalsFor(i, lacking)...)
}

// approvalsFor offers what every member Design has to approve.
func approvalsFor(i *v1.ReleaseIncident, names []string) []*v1.IncidentAction {
	slices.Sort(names)
	names = slices.DeleteFunc(slices.Compact(names), func(name string) bool { return name == grantApproval })
	if len(names) == 0 {
		return nil
	}
	var out []*v1.IncidentAction
	for _, m := range i.Designs {
		detail := "Approve " + strings.Join(names, ", ") + " for " + m.Design
		out = append(out, &v1.IncidentAction{
			Name: "approve", Detail: detail, Design: m.Design,
			Control: &v1.IncidentAction_Shipping{Shipping: &v1.ShippingInstruction{Text: detail, Approve: names}},
		})
	}
	return out
}

// authorize offers the grant or the approval that a Release waits for.
func (s *state) authorize(
	i *v1.ReleaseIncident,
	r *v1.Release,
	k *v1.Candidate,
	recorded *rollout.State,
) []*v1.IncidentAction {
	needs, destinations := slices.Clone(r.GetNeeds()), r.GetDestinations()
	if r == nil {
		needs, destinations = []string{grantApproval}, s.destinations(k)
	}
	if r.GetDiscovery() {
		needs, destinations = []string{grantApproval}, s.grantable()
	}
	if recorded != nil && i.Destination != "" {
		needs = nil
		for _, w := range recorded.Waits {
			if path(recorded.Plan, w.Destination) == i.Destination {
				needs = append(needs, w.Needs...)
			}
		}
	}
	var out []*v1.IncidentAction
	if slices.Contains(needs, grantApproval) && len(destinations) > 0 {
		for _, m := range i.Designs {
			out = append(out, &v1.IncidentAction{
				Name: "grant", Detail: "Authorize " + strings.Join(destinations, ", ") + " for " + m.Design,
				Design: m.Design,
				Control: &v1.IncidentAction_Grant{Grant: &v1.PublicationGrant{
					Candidate: m.Candidate, Destinations: destinations,
				}},
			})
		}
	}
	return append(out, approvalsFor(i, slices.DeleteFunc(needs, func(name string) bool {
		return name == string(selection.BlockedPublisher)
	}))...)
}

// grantable lists where the resolved audience still lacks the work and a grant could send it.
func (s *state) grantable() []string {
	var out []string
	for _, m := range obligation.Of(s.Design).Members {
		if m.Confirmed || m.Member.State != v1.AudienceState_AUDIENCE_STATE_REQUIRED {
			continue
		}
		for _, d := range obligation.Destinations(m.Member) {
			// Without an executable to install, a grant for a file is refused.
			if filepath.IsAbs(d) && filepath.IsLocal(s.agreement().Artifact) && !slices.Contains(out, d) {
				out = append(out, d)
			}
		}
	}
	return out
}

// tellDirector starts or notifies the Director of an open Design once nobody
// works on a Release that stopped, and again when its software was taken back.
// A Shipper that ended by itself is the owner's to replace and starts nobody.
// A published Release already reaches its Director with its health.
func (s *state) tellDirector(i *v1.ReleaseIncident) {
	if s.closed() || s.combination() != nil || !s.agreement().AuthorizeWork {
		return
	}
	if slices.ContainsFunc(i.Designs, func(m *v1.ShippingMember) bool {
		r := s.release(m.Candidate)
		return m.Design == s.id && r.GetReleased() && !s.expects(r)
	}) {
		return
	}
	switch {
	case i.Condition == incidentStopped && i.Resolved == 0 && i.Unattended && !i.Directed:
		i.Directed = true
		s.direct(i.Id, "release "+i.Condition, s.agreement().Base)
	case i.Resolved != 0 && i.Directed && i.Recovered && len(i.Restored) > 0:
		s.direct(i.Id, "release restored", s.agreement().Base)
	}
}

// shareIncidents gives every other member Design the incidents of a batch
// before anything is Released. Only the record that ships it alerts the owner.
func (c *Controller) shareIncidents(ctx context.Context, b *v1.ShippingBatch, designs []*state) error {
	if b.Host == "" || len(b.Members) == 1 && b.Members[0].Design == b.Host {
		return nil
	}
	host := find(designs, b.Host)
	if host == nil {
		if !slices.ContainsFunc(designs, func(s *state) bool { return s.linked(b) }) {
			return nil
		}
		// The combination ended before its members learned how the incident did.
		var err error
		if host, err = c.load(ctx, b.Host); err != nil {
			return err
		}
	}
	all := host.about(b.Id)
	if len(all) == 0 {
		return nil
	}
	told := map[string]bool{host.id: true}
	for _, m := range b.Members {
		if told[m.Design] {
			continue
		}
		told[m.Design] = true
		if err := c.change(ctx, m.Design, func(s *state) bool { return s.link(all) }); err != nil {
			return err
		}
	}
	return nil
}

// link takes over what the record that ships a batch knows of its incidents.
func (s *state) link(all []*v1.ReleaseIncident) bool {
	changed := false
	for _, i := range all {
		next := proto.CloneOf(i)
		next.Directed = false
		n := slices.IndexFunc(s.Incidents, func(o *v1.ReleaseIncident) bool { return o.Id == i.Id })
		if n < 0 {
			s.Incidents = append(s.Incidents, next)
			s.tellDirector(next)
			changed = true
			continue
		}
		was := s.Incidents[n]
		next.Directed = was.Directed
		if proto.Equal(was, next) {
			continue
		}
		s.Incidents[n], changed = next, true
		if next.Resolved == 0 || was.Resolved != next.Resolved {
			// Otherwise only what the inbox did with it changed.
			s.tellDirector(next)
		}
	}
	return changed
}

// linked reports a member that still shows an open incident of a batch.
func (s *state) linked(b *v1.ShippingBatch) bool {
	return slices.ContainsFunc(s.about(b.Id), func(i *v1.ReleaseIncident) bool {
		return i.Host == b.Host && i.Host != s.id && i.Resolved == 0
	})
}

// about returns the incidents of a batch that this record knows.
func (s *state) about(batch string) []*v1.ReleaseIncident {
	if s == nil {
		return nil
	}
	var out []*v1.ReleaseIncident
	for _, i := range s.Incidents {
		if i.Batch == batch {
			out = append(out, i)
		}
	}
	return out
}

// unrecovered reports an open incident that the next pass of this record can
// end. Its recorded exposures can be older than the rollout.
func (s *state) unrecovered() bool {
	return slices.ContainsFunc(s.Incidents, func(i *v1.ReleaseIncident) bool {
		if i.Host != s.id || i.Resolved != 0 {
			return false
		}
		recorded, err := s.rollout(i.Candidate)
		l, ledgerErr := s.guarded(i.Candidate)
		return err != nil || ledgerErr != nil || !s.lingers(i, recorded, &l)
	})
}

// lacks notes the ready work of a target that only a decision lets go on.
func (l *lane) lacks(target string, d selection.Decision) {
	for _, e := range d.Ready {
		for _, b := range e.Blockers {
			need := b.Needs()
			if need == "" {
				continue
			}
			condition := incidentAuthority
			if need == string(selection.BlockedPublisher) {
				condition = incidentBlocked
			}
			for _, m := range e.Covers {
				if slices.ContainsFunc(e.Covers, func(o selection.Covered) bool {
					return o.Design != m.Design && strings.HasPrefix(b.Detail, o.Design+" ")
				}) {
					// Another member of the same revision lacks its grant.
					continue
				}
				l.unmet = append(l.unmet, unmet{m.Design, m.Candidate, target, condition, b.Detail})
			}
		}
	}
}

// unread notes the accepted work that an unreadable policy holds.
func (l *lane) unread(designs []*state, problem error) {
	for _, d := range designs {
		for _, k := range d.Candidates {
			l.unmet = append(l.unmet, unmet{d.id, k.Submission.Id, "", incidentBlocked, problem.Error()})
		}
	}
}

// queueIncidents records on each Design what its queued work waits for.
func (c *Controller) queueIncidents(ctx context.Context, l *lane, designs []*state) error {
	for _, b := range l.Batches {
		if unfinished(b) && b.Host == "" && b.Detail != "" {
			for _, m := range b.Members {
				l.unmet = append(l.unmet, unmet{m.Design, m.Candidate, "", incidentBlocked, b.Detail})
			}
		}
	}
	for _, d := range designs {
		if d.combination() != nil || d.closed() || !l.queued(d) {
			continue
		}
		if err := c.change(ctx, d.id, func(s *state) bool { return c.queueIncident(s, l.unmet) }); err != nil {
			return err
		}
	}
	return nil
}

// queued reports a Design whose queued work has or had something to decide.
func (l *lane) queued(s *state) bool {
	return slices.ContainsFunc(l.unmet, func(u unmet) bool { return u.design == s.id }) ||
		slices.ContainsFunc(s.Incidents, func(i *v1.ReleaseIncident) bool {
			return i.Resolved == 0 && i.Host == s.id && strings.Contains(i.Id, queuePart)
		})
}

func (c *Controller) queueIncident(s *state, all []unmet) bool {
	was := proto.CloneOf(&v1.Design{Incidents: s.Incidents})
	matched := map[string]bool{}
	for _, u := range all {
		if u.design != s.id || s.closed() || s.release(u.candidate) != nil || !s.publishable(s.candidate(u.candidate)) {
			continue
		}
		matched[c.occurs(s, &v1.ReleaseIncident{
			Candidate: u.candidate, Destination: u.destination, Condition: u.condition, Observed: headline(u.why),
		}, queuePart).Id] = true
	}
	for _, i := range s.Incidents {
		if i.Resolved == 0 && i.Host == s.id && strings.Contains(i.Id, queuePart) && !matched[i.Id] {
			c.resolveIncident(s, i, "the queue no longer waits for it", false)
		}
	}
	return !proto.Equal(was, &v1.Design{Incidents: s.Incidents})
}

// outstanding refuses a decision about an incident that is over, so that a
// device that still shows it cannot answer a later one by mistake.
func (s *state) outstanding(id, candidate string, recorded *rollout.State) error {
	n := slices.IndexFunc(s.Incidents, func(i *v1.ReleaseIncident) bool { return i.Id == id })
	if n < 0 || s.Incidents[n].Candidate != candidate {
		return invalid("name an incident of this Release")
	}
	if i := s.Incidents[n]; i.Resolved != 0 {
		return stale("the incident is over: " + i.Resolution)
	}
	switch {
	case recorded == nil:
	case recorded.Stop != nil && recorded.Occurrence(recorded.Stop.Effect) != id:
		return stale("the rollout stopped again at " + recorded.Stop.Destination)
	case recorded.Stop == nil && !recorded.Restoring():
		return stale("the incident was already answered and the rollout goes on")
	}
	return nil
}

// deliveredElsewhere records that an independent route already told the owner.
// The incident then reaches the inbox without another page. It decides
// nothing: a lost connection is no evidence about the destination.
func (s *state) deliveredElsewhere(d *v1.IndependentDelivery, now time.Time) error {
	recorded, err := s.rollout(d.Candidate)
	if err != nil {
		return err
	}
	if d.Route == "" || d.Delivered <= 0 {
		return invalid("name the route and when it delivered the alert")
	}
	n := slices.IndexFunc(s.Incidents, func(i *v1.ReleaseIncident) bool { return i.Id == d.Incident })
	if n < 0 {
		// The watch is armed with the ID that a stop of the effect would have.
		where, known := s.armed(d, recorded)
		if !known {
			return invalid("name an incident of this Release")
		}
		r := s.release(d.Candidate)
		s.Incidents = append(s.Incidents, &v1.ReleaseIncident{
			Id: d.Incident, Host: s.id, Candidate: d.Candidate, Batch: r.GetBatch(), Condition: incidentUnreported,
			Destination: where, Observed: headline(d.Detail),
			Opened: now.UnixMilli(), Alert: alertID(d.Incident),
		})
		n = len(s.Incidents) - 1
	}
	if i := s.Incidents[n]; i.Candidate != d.Candidate || i.Host != s.id {
		return invalid("name an incident of this Release")
	}
	if s.Incidents[n].Elsewhere == nil {
		s.Incidents[n].Elsewhere = d
	}
	return nil
}

// armed finds the effect that an independent watch was told to look after.
func (s *state) armed(d *v1.IndependentDelivery, recorded *rollout.State) (string, bool) {
	effect, _, _ := strings.Cut(d.Incident, "/")
	if recorded != nil && recorded.At(effect) != "" {
		return path(recorded.Plan, recorded.At(effect)), recorded.Occurrence(effect) == d.Incident
	}
	l, err := s.guarded(d.Candidate)
	if err != nil {
		return "", false
	}
	p := operationOf(&l, d.Incident)
	return place(p), p != nil && p.Occurrence() == d.Incident
}

// Alerts is the owner's inbox. Raising the same alert ID again changes nothing.
type Alerts interface {
	Raise(ctx context.Context, a alertinbox.Alert, settled func()) error
	// Resolve ends an alert that asks for nothing any more, and reports whether the inbox ever took it.
	Resolve(ctx context.Context, id string) (taken bool, err error)
}

// alertOwner passes on what the inbox has not recorded yet. A crash after the
// inbox accepted an alert raises the same one again.
func (c *Controller) alertOwner(ctx context.Context, s *state) error {
	if c.Alerts == nil {
		return nil
	}
	ready, watchErr := c.heardElsewhere(ctx, s)
	if watchErr != nil {
		return watchErr
	}
	changed := false
	for _, i := range s.Incidents {
		if i.Host != s.id {
			continue
		}
		switch {
		case i.Resolved == 0 && i.Alerted == 0 && ready[i.Id]:
			done, err := c.raise(ctx, s.id, incidentAlert(i))
			if err != nil {
				return err
			}
			if !done {
				continue
			}
			i.Alerted = c.now().UnixMilli()
		case i.Resolved != 0 && i.Settled == 0:
			c.raised.Delete(i.Alert)
			if err := c.settleAlert(ctx, i); err != nil {
				return err
			}
			i.Settled = c.now().UnixMilli()
		default:
			continue
		}
		changed = true
	}
	if !changed {
		return nil
	}
	return c.save(ctx, s)
}

// raise reports whether the inbox is done with an alert. While a device could
// still receive it, the push to the phone waits in the inbox's memory only, so
// the incident counts as alerted after that. Until then a restart raises it
// again.
func (c *Controller) raise(ctx context.Context, design string, a alertinbox.Alert) (bool, error) {
	if held, again := c.raised.LoadOrStore(a.ID, false); again {
		if held == true {
			c.raised.Delete(a.ID)
		}
		return held == true, nil
	}
	if err := c.Alerts.Raise(ctx, a, func() {
		c.raised.Store(a.ID, true)
		c.wakeDesign(design)
	}); err != nil {
		c.raised.Delete(a.ID)
		return false, fmt.Errorf("alert the owner: %w", err)
	}
	return c.raised.CompareAndDelete(a.ID, true), nil
}

// settleAlert ends the alert of a resolved incident. A raise that was cut short
// can have reached the inbox, so the inbox says whether there is one and not
// this record. A recovery is worth knowing, so it replaces the alert quietly.
func (c *Controller) settleAlert(ctx context.Context, i *v1.ReleaseIncident) error {
	taken, err := c.Alerts.Resolve(ctx, i.Alert)
	if err != nil {
		return fmt.Errorf("clear the owner's alert: %w", err)
	}
	if !taken || !i.Recovered {
		return nil
	}
	if err = c.Alerts.Raise(ctx, incidentRecovery(i), func() {}); err != nil {
		return fmt.Errorf("tell the owner of the recovery: %w", err)
	}
	return nil
}

// incidentKey names what an incident is about. The next occurrence of the same
// condition at the same place replaces its alert.
func incidentKey(i *v1.ReleaseIncident) notice.Key {
	return notice.Key{Alert: strings.Join([]string{"release", i.Host, i.Candidate, i.Condition, i.Destination}, "/")}
}

// incidentText builds what a device shows. It never repeats what a command
// printed, which only the record keeps.
type incidentText struct{ parts []string }

func (i *incidentText) line(label string, values []string) {
	if len(values) > 0 {
		i.parts = append(i.parts, label+strings.Join(values, ", ")+".")
	}
}

func incidentAlert(i *v1.ReleaseIncident) alertinbox.Alert {
	where := cmp.Or(i.Destination, i.Candidate)
	title := map[string]string{
		incidentStopped:    "Release stopped at " + where,
		incidentBlocked:    "Release cannot start: " + i.Candidate,
		incidentAuthority:  "Release needs your approval: " + i.Candidate,
		incidentUnresolved: "Release has no confirmed result: " + i.Candidate,
		incidentUnreported: "Release was interrupted at " + where,
	}[i.Condition]
	text := new(incidentText)
	text.line("", []string{designNames(i) + ": " + strings.TrimSuffix(i.Observed, ".")})
	text.line("Published: ", i.Published)
	text.line("Untouched: ", i.Untouched)
	for _, e := range i.Exposures {
		text.line("Warning: ", []string{
			e.Resource + " can still pick this version up from " + e.Destination + " by " + e.How,
		})
	}
	choices := make([]string, 0, len(i.Actions))
	for _, a := range i.Actions {
		choices = append(choices, a.Detail)
	}
	text.line("You can: ", choices)
	text.line("Release ", []string{i.Candidate + " of " + i.Host})
	return alertinbox.Alert{
		ID:    i.Alert,
		Key:   incidentKey(i),
		State: firing,
		Title: title,
		Body:  capture.Summary(strings.Join(text.parts, " ")),
		Quiet: i.Elsewhere != nil,
		Told:  i.Elsewhere != nil,
	}
}

func incidentRecovery(i *v1.ReleaseIncident) alertinbox.Alert {
	return alertinbox.Alert{
		ID: alertID(i.Id + "/resolved"), Key: incidentKey(i), State: "resolved",
		Title: "Release recovered: " + cmp.Or(i.Destination, i.Candidate),
		Body: capture.Summary(designNames(i) + ": " + i.Resolution + ". It had stopped because " +
			strings.TrimSuffix(i.Observed, ".") + "."),
		Quiet: true, Told: i.Elsewhere != nil,
	}
}

func designNames(i *v1.ReleaseIncident) string {
	var names []string
	for _, m := range i.Designs {
		if !slices.Contains(names, m.Design) {
			names = append(names, m.Design)
		}
	}
	return strings.Join(names, ", ")
}

// alerting reports an incident that this record still has to end or to tell
// the owner. A warning about what can still spread needs no more of either.
func (c *Controller) alerting(s *state) bool {
	return c.Alerts != nil && slices.ContainsFunc(s.Incidents, func(i *v1.ReleaseIncident) bool {
		return i.Host == s.id && (i.Resolved != 0 && i.Settled == 0 ||
			i.Resolved == 0 && (i.Alerted == 0 || len(i.Exposures) == 0))
	})
}
