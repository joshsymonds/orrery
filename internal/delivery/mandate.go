package delivery

import (
	"context"
	"slices"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/vada/internal/delivery/capture"
	"github.com/joshsymonds/vada/internal/delivery/obligation"
	"github.com/joshsymonds/vada/internal/delivery/selection"
	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
)

const (
	deliveryCommand = "delivery command"
	deliveryRead    = "delivery readback"
)

func (s *state) validateMandate(i *v1.ShippingInstruction) error {
	i.Generation = 0
	if i.Mandate {
		if !s.owesPublication() || !s.agreement().AuthorizeWork || strings.TrimSpace(i.Text) == "" ||
			i.Dissolve != "" || len(i.Approve) > 0 || i.Change != "" || i.Destination != "" || i.Hold || i.Binding != nil || len(i.Effects) > 0 || i.Withdraw != "" {
			return invalid("delegate the publication owed by this authorized Design in the owner's words")
		}
		if !i.Repository {
			i.Generation = s.Generation
		}
	}
	return nil
}

// The lane keeps the owner's project instruction after its recording Design
// closes. Select before checking withdrawal or expiry so an older mandate
// cannot come back. Instructions can arrive from different Designs.
func (l *lane) projectMandate() *v1.ShippingInstruction {
	var latest *v1.ShippingInstruction
	for _, i := range l.Instructions {
		if i.Repository && i.Mandate && (latest == nil || i.Recorded >= latest.Recorded) {
			latest = i
		}
	}
	if latest == nil || !slices.Contains(inEffect(l.Instructions), latest.Id) {
		return nil
	}
	return latest
}

func (s *state) currentProjectMandate() *v1.ShippingInstruction {
	if s.project != nil && inForce(s.project, s.controller.now()) {
		return s.project
	}
	return nil
}

func (s *state) mandate() *v1.ShippingInstruction {
	return obligation.Mandate(s.Design, s.currentProjectMandate())
}

func (s *state) delegated() bool {
	return obligation.Delegated(s.Design, s.currentProjectMandate())
}

// File rollouts retain their original workspace probes. They have no
// project credentials, cannot confirm a delegated publication and cannot
// serve as a fallback when an owner withdraws a delivery mandate.
func (s *state) deliveryCapture(i *v1.Invocation, a *v1.Capture) bool {
	if i.Role != shipper {
		return false
	}
	if a.Readback || len(s.record.Rollouts[i.Subject.Id]) == 0 || s.delegated() {
		return true
	}
	return slices.ContainsFunc(s.Instructions, func(ins *v1.ShippingInstruction) bool { return ins.Mandate })
}

func deliveryOrigin(a *v1.Capture) string {
	if a.Readback {
		return deliveryRead
	}
	return deliveryCommand
}

func deliveryAttempt(a *v1.CommandAttempt) bool {
	return a.Origin == deliveryCommand || a.Origin == deliveryRead
}

func (s *state) deliveryTargets(k *v1.Candidate) []string {
	return obligation.Targets(s.Design, k.Submission.Id)
}

func (s *state) resumeDelivery(ctx context.Context) {
	for _, k := range s.Candidates {
		if !s.publishable(k) {
			continue
		}
		s.reach(ctx, k)
		r := s.release(k.Submission.Id)
		if r == nil || r.Host != "" || r.Released || r.Failure != "" {
			continue
		}
		if i := s.invocation(r.Execution); live(i) {
			if i.State == running {
				s.notify(
					i.Id,
					r.Candidate,
					"Owner delegated delivery. Inspect shipping for the mandate. Use capture and confirm.",
				)
			}
			continue
		}
		r.Execution = s.enqueue(shipper, accepted, k.Revision, subject(releaseKind, r.Candidate)).Id
	}
}

func (c *Controller) deliverySubject(ctx context.Context, s *state, cmd *v1.CommandAttempt) error {
	i := s.invocation(cmd.Actor)
	r := s.release(cmd.Subject.Id)
	k := s.candidate(cmd.Subject.Id)
	if !s.authorized(i) || i.Role != shipper || r == nil || r.Host != "" || r.Execution != i.Id || r.Failure != "" ||
		!s.publishable(k) || k.Revision != cmd.Manifest.Revision || s.Generation != cmd.Agreement {
		return denied("delivery needs the current accepted Release and its active Shipper")
	}
	return c.deliveryHost(ctx, s, i, cmd)
}

func (c *Controller) deliveryHost(ctx context.Context, s *state, i *v1.Invocation, cmd *v1.CommandAttempt) error {
	p, profileErr := c.currentProfile(ctx, s)
	if cmd.Manifest.Environment == "" || cmd.Manifest.Environment != s.Environment.GetVersion() ||
		profileErr != nil {
		return denied("restore the approved project environment before delivery")
	}
	if cmd.Schedule != nil && cmd.Host != "" {
		// An adopted flight still needs the Shipper's mandate. Let CheckStart
		// and BeginProbe report a project refusal against its ticket so a
		// fenced, unacknowledged cancellation can be replanned.
		adopted := cmd.Started != 0 && cmd.Ended == 0 && cmd.Placement.GetHost() == cmd.Host &&
			cmd.Placement.GetFence() != 0
		if c.checkScheduledGrant(cmd.Host, p) != nil ||
			!adopted && cmd.Placement.GetLaunches() == 0 &&
				!c.projectAllowed(ctx, cmd.Host, c.placementProject(p.Public)) {
			return denied("select an eligible delivery host with permission for the required inputs")
		}
		return nil
	}
	if _, err := c.commandHost(s, i, cmd.Host); err != nil {
		return err
	}
	return nil
}

func (c *Controller) prepareDelivery(ctx context.Context, s *state, a *v1.CommandAttempt) error {
	if !deliveryAttempt(a) {
		return nil
	}
	a.ReleaseBatch = s.release(a.Subject.Id).GetBatch()
	return c.authorizeDelivery(ctx, s, a, "")
}

// authorizeDelivery checks the actual assignment and the current records again
// when a committed command first leaves the controller. Readbacks have the same
// capabilities as writes. A declaration of purpose never grants access.
func (c *Controller) authorizeDelivery(ctx context.Context, s *state, cmd *v1.CommandAttempt, confirming string) error {
	if !deliveryAttempt(cmd) {
		return nil
	}
	if err := c.deliverySubject(ctx, s, cmd); err != nil {
		return err
	}
	r, k := s.release(cmd.Subject.Id), s.candidate(cmd.Subject.Id)
	a, err := c.approvals(ctx, s)
	if err != nil {
		return err
	}
	if failure := c.deliveryTerms(ctx, s, r, k, a, cmd, confirming); failure != nil {
		return failure
	}
	return c.checkAdmission(ctx, s, r, k, a, cmd)
}

func (c *Controller) checkAdmission(
	ctx context.Context,
	s *state,
	r *v1.Release,
	k *v1.Candidate,
	a *approvals,
	cmd *v1.CommandAttempt,
) error {
	if cmd.ReleaseBatch != r.Batch {
		return denied("the Release changed before dispatch")
	}
	if r.Discovery {
		if cmd.Origin != deliveryRead {
			return denied("resolve the audience and wait for queue admission before publishing")
		}
		return nil
	}
	if r.Batch == "" || len(r.Destinations) == 0 || len(r.Reassessing) > 0 {
		return denied("wait for release queue admission and resolve any paused instructions")
	}
	if err := c.current(ctx, s, r, k, a); err != nil {
		return denied(err.Error())
	}
	if a.policy != nil {
		c.startHosted(s, r, k, a.policy)
	}
	if cmd.Origin == deliveryCommand {
		if err := s.checkRetests(k); err != nil {
			return err
		}
		if r.Released {
			return denied("publication already confirmed; inspect the observed outcome")
		}
		if s.needsReadback(r, cmd.Id) {
			return stale("inspect the prior command and capture a fresh readback before another write")
		}
	}
	return nil
}

func (s *state) deliveryGrant(m *v1.ShippingMember, now time.Time) (*v1.ShippingInstruction, error) {
	if s == nil || s.closed() || s.Execution != active || !s.agreement().AuthorizeWork || !s.owesPublication() ||
		!s.publishable(s.candidate(m.Candidate)) {
		return nil, denied(m.Design + " must still owe the accepted work")
	}
	grant := s.mandate()
	if grant == nil || !inForce(grant, now) {
		return nil, denied("no current owner delivery mandate for " + s.id)
	}
	return grant, nil
}

func (s *state) finishedDelivery(m *v1.ShippingMember, batch string) bool {
	r := s.lastRelease(m.Candidate)
	return s != nil && s.Delivered != nil && r.GetReleased() && r.Batch == batch
}

func (c *Controller) deliveryTerms(
	ctx context.Context,
	s *state,
	r *v1.Release,
	k *v1.Candidate,
	a *approvals,
	cmd *v1.CommandAttempt,
	confirming string,
) error {
	covered := confirming == ""
	members := a.lane.members(s, r, k)
	grants := make([]string, 0, len(members))
	now := c.now()
	for _, m := range members {
		d := find(a.designs, m.Design)
		if d.finishedDelivery(m, r.Batch) {
			// Its confirmed effects stand. A closed Design grants no further work.
			if err := d.combinedBounds(r); err != nil {
				return err
			}
			continue
		}
		grant, failure := d.deliveryGrant(m, now)
		if failure != nil {
			return failure
		}
		if d.Environment.GetVersion() != cmd.Manifest.Environment {
			return denied("restore the approved source profile of " + m.Design + " before joint delivery")
		}
		covered = covered || servesDestination(m, confirming)
		grants = append(grants, grant.Id)
		guardMandate(cmd, grant.Until)
		if err := d.checkDestinations(ctx, a, m, r, now); err != nil {
			return err
		}
	}
	if !covered {
		return denied("no active Design authorizes confirmation for " + confirming)
	}
	if len(grants) == 0 || len(cmd.DeliveryMandates) > 0 && !slices.Equal(grants, cmd.DeliveryMandates) {
		return stale("the owner's mandate changed; review it before continuing")
	}
	cmd.DeliveryMandates = grants
	return nil
}

func guardMandate(cmd *v1.CommandAttempt, until int64) {
	if until != 0 && (cmd.Guard == nil || until < cmd.Guard.StartBy) {
		cmd.Guard = &v1.CommandGuard{StartBy: until}
	}
}

func (s *state) allowedDestinations(candidate string) map[string]bool {
	if s.owesPublication() && s.closed() {
		return nil
	}
	needed := obligation.RequiredDestinations(obligation.Members(s.Design))
	allowed := make(map[string]bool)
	for _, dest := range s.authority(s.candidate(candidate)) {
		if needed == nil || needed[dest] {
			allowed[dest] = true
		}
	}
	return allowed
}

func (s *state) checkDestinations(
	ctx context.Context,
	a *approvals,
	m *v1.ShippingMember,
	r *v1.Release,
	now time.Time,
) error {
	if err := s.dispatchPublication(ctx, a.lane, m, r); err != nil {
		return err
	}
	// Nothing can mechanically infer an arbitrary command's indirect effects.
	// Respect even a narrow hold on this job before starting the process.
	for _, i := range a.standing {
		if i.Hold && appliesTo(i, m) {
			return denied("delivery held by " + i.Id + " " + i.Text)
		}
	}
	targets := r.Destinations
	if len(targets) == 0 {
		targets = []string{"discovery"}
	}
	var allowed map[string]bool
	if !r.Discovery {
		allowed = s.allowedDestinations(m.Candidate)
	}
	for _, dest := range targets {
		if !servesDestination(m, dest) || slices.Contains(r.Dropped, dest) {
			continue
		}
		if !r.Discovery && !allowed[dest] {
			return denied(s.id + " no longer authorizes delivery to " + dest)
		}
		in := a.lane.terms(a.policy, a.designs, dest, now)
		if r.Discovery {
			in.Delegated = append(in.Delegated, s.id)
		}
		if _, err := selection.Check(in, covers([]*v1.ShippingMember{m}), false); err != nil {
			return denied(err.Error())
		}
	}
	return nil
}

// An unknown worker outcome can mean the write happened. Only a later
// successful inspection permits the Shipper to choose another method.
func (s *state) needsReadback(r *v1.Release, except string) bool {
	var inspected *v1.CommandAttempt
	for _, a := range slices.Backward(s.Attempts) {
		if !deliveryAttempt(a) || a.Subject.Id != r.Candidate || a.Id == except {
			continue
		}
		if a.Origin == deliveryCommand {
			return a.Ended == 0 || a.Status.Phase != passed && !s.readAfter(inspected, a)
		}
		if a.Status.Phase == passed && inspected == nil {
			inspected = a
		}
	}
	return false
}

func (c *Controller) confirmDelivery(
	ctx context.Context,
	s *state,
	i *v1.Invocation,
	m *v1.ActRequest,
	out *v1.ActResponse,
) error {
	proof := m.GetConfirm()
	r := s.release(i.Subject.Id)
	if r == nil || r.Discovery || proof.Destination != "" && !slices.Contains(r.Destinations, proof.Destination) ||
		slices.Contains(r.Dropped, proof.Destination) {
		return invalid("select an owed destination of the admitted Release")
	}
	a := s.attempt(proof.Observation)
	if a == nil || a.Origin != deliveryRead || a.Subject.Id != r.Candidate || a.Status.Phase != passed ||
		!s.freshResult(a) {
		return invalid("cite a successful separate readback after the last delivery command")
	}
	current := proto.CloneOf(a)
	current.Actor = i.Id
	if err := c.authorizeDelivery(ctx, s, current, proof.Destination); err != nil {
		return err
	}
	if err := s.checkRetests(s.candidate(r.Candidate)); err != nil {
		return err
	}
	proof.Explanation, _ = capture.Prose(proof.Explanation)
	if strings.TrimSpace(proof.Explanation) == "" ||
		!slices.Contains([]string{"", "healthy", "failed", "unknown"}, proof.Health) {
		return invalid("explain what the readback establishes; health may be healthy, failed or unknown")
	}
	return c.recordDeliveryProof(s, i, m, out, a, r)
}

func (c *Controller) recordDeliveryProof(
	s *state,
	i *v1.Invocation,
	m *v1.ActRequest,
	out *v1.ActResponse,
	a *v1.CommandAttempt,
	r *v1.Release,
) error {
	proof := m.GetConfirm()
	if proof.Destination == "" {
		if proof.Health != "" || r.SourceEvidence != nil {
			return invalid("confirm source once, without destination health")
		}
		r.SourceEvidence = proof
		c.history(s, i.Id, m.OperationId, "source published", proof.Observation, i.Subject)
		return nil
	}
	e := &v1.Effect{OperationId: m.OperationId, Destination: proof.Destination, Confirmation: proof,
		UnixMillis: a.Ended, Digest: a.Manifest.Revision, Confirmed: true, Health: proof.Health}
	r.Attempts = append(r.Attempts, e)
	r.Released, r.Health = reached(r, nil, r.Destinations)
	out.Effect = e
	c.history(s, i.Id, m.OperationId, "publication observed", proof.Destination+" "+proof.Observation, i.Subject)
	return nil
}

// Submission and completion are serialized by the Design. Worker clocks
// cannot establish whether a read observed a completed write.
func (s *state) readAfter(read, write *v1.CommandAttempt) bool {
	if read == nil || write.Ended == 0 {
		return false
	}
	completed := false
	for _, entry := range s.History {
		if entry.OperationId == read.Id {
			return completed
		}
		if entry.OperationId == write.Id && entry.Cause == "capture completed" {
			completed = true
		}
	}
	return false
}

func (s *state) freshResult(a *v1.CommandAttempt) bool {
	later := false
	for _, other := range s.Attempts {
		if other == a {
			later = true
		}
		if other.Origin == deliveryCommand && other.Subject.Id == a.Subject.Id &&
			(later || !s.readAfter(a, other)) {
			return false
		}
	}
	return slices.ContainsFunc(s.Observations, func(o *v1.Observation) bool {
		return o.Id == a.Id && o.Attempt == a.Id && o.Origin == deliveryRead && strings.TrimSpace(o.Evidence.Text) != ""
	})
}

func (s *state) deliveredByCommand(r *v1.Release) bool {
	return r.Released && slices.ContainsFunc(r.Attempts, func(e *v1.Effect) bool { return e.Confirmation != nil })
}
