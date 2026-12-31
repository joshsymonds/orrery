package delivery

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"

	"connectrpc.com/connect"

	"github.com/joshsymonds/vada/internal/delivery/capture"
	"github.com/joshsymonds/vada/internal/delivery/knowledge"
	"github.com/joshsymonds/vada/internal/delivery/obligation"
	"github.com/joshsymonds/vada/internal/delivery/records"
	"github.com/joshsymonds/vada/internal/delivery/workspace"
	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
	"github.com/joshsymonds/vada/internal/protocol"
	"github.com/joshsymonds/vada/internal/store"
)

const (
	inconclusive   = "inconclusive"
	agreementCause = "agreement"
	ready          = "ready"
	reviewing      = "reviewing"
	availablePhase = "available"
	resumeEvent    = "resume"
	done           = "done"
	accepted       = "accepted"
	released       = "released"
	targetAccepted = obligation.Accepted
	designKind     = v1.SubjectKind_SUBJECT_KIND_DESIGN
	changeKind     = v1.SubjectKind_SUBJECT_KIND_CHANGE
	assignmentKind = v1.SubjectKind_SUBJECT_KIND_ASSIGNMENT
	candidateKind  = v1.SubjectKind_SUBJECT_KIND_CANDIDATE
	waitKind       = v1.SubjectKind_SUBJECT_KIND_WAIT
	releaseKind    = v1.SubjectKind_SUBJECT_KIND_RELEASE

	unstated            = v1.Publication_PUBLICATION_UNSPECIFIED
	publicationRequired = v1.Publication_PUBLICATION_REQUIRED
	acceptanceOnly      = v1.Publication_PUBLICATION_ACCEPTANCE_ONLY
)

func subject(kind v1.SubjectKind, id string) *v1.Subject { return &v1.Subject{Kind: kind, Id: id} }

func validID(id string) bool {
	const maxID = 128
	return id != "" && len(id) <= maxID &&
		strings.Trim(id, "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789._-") == ""
}

func (s *state) invocation(id string) *v1.Invocation {
	// Project the current mandate onto the stable session. A conversation
	// has no delivery step to launch, recover, stop or await on closure.
	if id != "" && id == s.DirectorSession {
		return &v1.Invocation{
			Id: id, Role: director, Subject: subject(designKind, s.id), Generation: s.Generation,
			State: running, Base: s.agreement().Base, Discussion: !s.agreement().AuthorizeWork,
			PriorSignals: s.record.GetDirectorPriorSignals(),
		}
	}
	for _, i := range s.Invocations {
		if i.Id == id {
			return i
		}
	}
	return nil
}

func (s *state) change(id string) *v1.Change {
	return records.Change(s.Design, id)
}

func (s *state) assignment(id string) *v1.Assignment {
	for _, a := range s.Assignments {
		if a.Brief.Id == id {
			return a
		}
	}
	return nil
}
func (s *state) candidate(id string) *v1.Candidate {
	for _, k := range s.Candidates {
		if k.Submission.Id == id {
			return k
		}
	}
	return nil
}
func (s *state) release(id string) *v1.Release {
	// An earlier Release of the same Candidate was restored or ended early.
	for _, r := range slices.Backward(s.Releases) {
		if r.Candidate == id {
			return r
		}
	}
	return nil
}
func (s *state) finding(id string) *v1.Finding {
	for _, f := range s.Findings {
		if f.Id == id {
			return f
		}
	}
	return nil
}

func (s *state) enqueue(role, cause, base string, sub *v1.Subject) *v1.Invocation {
	return s.queue(s.agreement(), role, cause, base, sub)
}

func (s *state) queue(a *v1.AgreeRequest, role, cause, base string, sub *v1.Subject) *v1.Invocation {
	hint := role
	if role == shipper && s.delegated() {
		hint = "delivery"
	}
	if role == "Specialist" {
		role = reviewer
	}
	i := &v1.Invocation{
		Id:           protocol.NewDeliverySession(hint),
		Role:         role,
		Subject:      sub,
		Cause:        cause,
		Generation:   s.Generation,
		Base:         base,
		State:        queued,
		PriorSignals: int64(len(s.Signals)),
		Profile:      profileFor(a, role),
	}
	s.Invocations = append(s.Invocations, i)
	return i
}

func (s *state) assign(ch *v1.Change, cause string) {
	if prior := s.invocation(ch.Engineer); prior != nil && prior.State == queued {
		prior.State = retired
	}
	base := cmp.Or(ch.Revision, ch.Commission.Revision, s.agreement().Base)
	i := s.enqueue(engineer, cause, base, subject(changeKind, ch.Commission.Id))
	i.CommissionVersion = ch.CommissionVersion
	prior := s.invocation(ch.Engineer)
	if prior != nil && prior.CommissionVersion == ch.CommissionVersion &&
		s.currentRecipient(prior) {
		s.transferResponsibility(ch.Engineer, i.Id)
	}
	ch.Engineer = i.Id
	ch.Phase = "engineering"
}

func (s *state) transferResponsibility(from, to string) {
	for _, n := range s.Notices {
		if n.Recipient == from && !n.Acknowledged {
			n.Recipient = to
			n.DeliveredTo = ""
		}
	}
	for _, w := range s.Waits {
		if w.Recipient == from && !w.Satisfied {
			w.Recipient = to
		}
	}
}

func targetEdit(current, m *v1.Commission) bool {
	if m.Target != "" && proto.Equal(m, &v1.Commission{Id: m.Id, Target: m.Target}) {
		return true
	}
	prior := proto.CloneOf(current)
	prior.Target = m.Target
	return current.Target != m.Target && proto.Equal(prior, m)
}

func (s *state) validateCommission(ctx context.Context, m *v1.Commission) error {
	if !validID(m.Id) || m.Objective == "" || len(m.Blueprints) == 0 || !paths(m.Owned, nil) {
		return invalid("name a Change, objective, Blueprints and local owned paths")
	}
	for _, id := range m.Blueprints {
		if !slices.ContainsFunc(s.agreement().Blueprints, func(b *v1.Blueprint) bool { return b.Id == id }) {
			return invalid("unknown Blueprint " + id)
		}
	}
	if m.Revision != "" {
		ok, err := exactAncestor(ctx, s.agreement().Repository, m.Revision, s.agreement().Base)
		if err != nil || !ok {
			return invalid("supply existing work descended from the agreement base")
		}
	}
	return nil
}

func (s *state) validTarget(target string) error {
	switch target {
	case "", targetAccepted:
	case "Released", "Delivered":
		if s.agreement().Publication == acceptanceOnly {
			return invalid(
				"the owner agreed that this Design ends at acceptance; use the target Accepted, or have the " +
					"owner agree that publication is required",
			)
		}
	default:
		return invalid("select Accepted, Released or Delivered as the target")
	}
	return nil
}

func (s *state) commission(ctx context.Context, m *v1.Commission) error {
	if err := s.validTarget(m.Target); err != nil {
		return err
	}
	m.Objective, _ = capture.Prose(m.Objective)
	ch := s.change(m.Id)
	if ch != nil && ch.Generation == s.Generation && targetEdit(ch.Commission, m) {
		if ch.Commission.Target == m.Target {
			return nil
		}
		ch.Commission.Target = m.Target
		s.offerRelease(s.candidate(ch.Candidate))
		return nil
	}
	if err := s.validateCommission(ctx, m); err != nil {
		return err
	}
	var prior string
	if ch != nil {
		prior = ch.Engineer
		if ch.Generation == s.Generation || s.Agreements[ch.Generation-1].Base == s.agreement().Base {
			if m.Revision == "" {
				m.Revision = s.revisedBase(ctx, ch, m.Owned)
			}
		}
		ch.Commission = m
		ch.Revision = m.Revision
		ch.Generation = s.Generation
		ch.Candidate = ""
	} else {
		ch = &v1.Change{Commission: m, Generation: s.Generation}
		s.Changes = append(s.Changes, ch)
	}
	ch.PendingReturn = ""
	ch.CommissionVersion++
	s.assign(ch, "commission")
	if prior != "" && s.invocation(prior).Generation == s.Generation {
		s.transferResponsibility(prior, ch.Engineer)
	}
	return nil
}

// A revised commission can adopt committed work that its new scope
// covers. Never move an existing submission or take scratch changes.
func (s *state) revisedBase(ctx context.Context, ch *v1.Change, owned []string) string {
	e := s.invocation(ch.Engineer)
	if e.State == running && e.Workspace != "" {
		rev, err := s.committed(ctx, e, s.agreement().Repository, e.Base, owned)
		if err == nil && rev.Commit != s.agreement().Base {
			return rev.Commit
		}
	}
	if e.OutsideScope && e.Revision != "" &&
		workspace.Covers(ctx, s.agreement().Repository, e.Base, e.Revision, owned) {
		return e.Revision
	}
	return ch.Revision
}

func paths(owned, parent []string) bool {
	if len(owned) == 0 {
		return false
	}
	for _, p := range owned {
		plain := strings.TrimSuffix(p, "/")
		if !filepath.IsLocal(plain) || filepath.Clean(plain) != plain || plain == ".git" ||
			strings.HasPrefix(plain, ".git/") {
			return false
		}
		if parent != nil &&
			!slices.ContainsFunc(
				parent,
				func(root string) bool {
					return root == "." || p == root || strings.HasSuffix(root, "/") && strings.HasPrefix(p, root)
				},
			) {
			return false
		}
	}
	return true
}

func (s *state) delegate(ctx context.Context, i *v1.Invocation, m *v1.Delegate) error {
	ch := s.change(i.Subject.Id)
	if !validID(m.Id) || m.Title == "" || m.Brief == "" || s.assignment(m.Id) != nil {
		return invalid("supply a new Assignment with title and brief")
	}
	if !paths(m.Owned, ch.Commission.Owned) {
		return denied("choose paths within this Change")
	}
	repo := s.agreement().Repository
	if m.Base == "" {
		head, err := s.committed(ctx, i, repo, i.Base, s.checkoutPaths(i))
		if err != nil {
			return invalid(err.Error() + ". Supply the full commit ID of an available interface")
		}
		m.Base = head.Commit
	} else if ok, err := exactAncestor(ctx, repo, m.Base, i.Base); err != nil || !ok {
		return invalid(
			"omit base for your committed HEAD or supply a full commit ID descended from your starting revision",
		)
	}
	m.Title, _ = capture.Prose(m.Title)
	m.Brief, _ = capture.Prose(m.Brief)
	s.startAssignment(ch, m)
	return nil
}

func (s *state) startAssignment(ch *v1.Change, m *v1.Delegate) {
	worker := s.enqueue(implementer, "assignment", m.Base, subject(assignmentKind, m.Id))
	worker.Recipient = ch.Engineer
	worker.CommissionVersion = ch.CommissionVersion
	s.Assignments = append(s.Assignments, &v1.Assignment{Brief: m, Change: ch.Commission.Id, Execution: worker.Id})
}

func maskAgreement(a *v1.AgreeRequest) {
	a.Intent, _ = capture.Prose(a.Intent)
	a.Constraints, _ = capture.Prose(a.Constraints)
	a.Audience, _ = capture.Prose(a.Audience)
	for _, b := range a.Blueprints {
		b.Expected, _ = capture.Prose(b.Expected)
	}
}

func validateAgreement(ctx context.Context, a *v1.AgreeRequest) error {
	if a.ReviewLimits.GetOverlapPercent() > sharedPercent {
		return invalid("shared context cannot exceed 20 percent")
	}
	if !filepath.IsAbs(a.Repository) || a.Intent == "" || len(a.Blueprints) == 0 {
		return invalid("supply an absolute repository, intent and Blueprints")
	}
	ok, err := exactAncestor(ctx, a.Repository, a.Base, a.Base)
	if err != nil || !ok {
		return invalid("supply the full base commit in the repository")
	}
	ids := map[string]bool{}
	for _, b := range a.Blueprints {
		if !validID(b.Id) || ids[b.Id] || b.Expected == "" {
			return invalid("supply distinct Blueprint IDs and expectations")
		}
		ids[b.Id] = true
	}
	if refusal := validateScope(a); refusal != nil {
		return refusal
	}
	return validateGrant(a)
}

// validateScope refuses an agreement that contradicts its own decision.
func validateScope(a *v1.AgreeRequest) error {
	switch a.Publication {
	case unstated, publicationRequired:
	case acceptanceOnly:
		if len(a.Destinations) > 0 || a.Audience != "" {
			return invalid("a Design that ends at acceptance has no destination and no audience; agree that " +
				"publication is required instead")
		}
	default:
		return invalid("say that publication is required, or that the Design ends at acceptance")
	}
	if a.Audience != "" && a.Publication != publicationRequired {
		return invalid("agree that publication is required to name an audience")
	}
	return nil
}

func validateGrant(a *v1.AgreeRequest) error {
	if a.Artifact == "." || strings.ContainsRune(a.Artifact, 0) {
		return invalid("name a repository-relative executable")
	}
	if slices.ContainsFunc(a.Destinations, isFile) && !filepath.IsLocal(a.Artifact) {
		return invalid("to install a file, name its relative artifact")
	}
	seen := map[string]bool{}
	for _, dest := range a.Destinations {
		if seen[dest] || isFile(dest) && (!filepath.IsAbs(dest) || dest != filepath.Clean(dest)) {
			return invalid(
				"supply distinct absolute destinations, or resources of guarded operations such as service:api",
			)
		}
		seen[dest] = true
	}
	if len(a.Checks) > 0 || a.CheckTimeoutSeconds != 0 {
		return invalid("describe expected behavior in Blueprints instead of specifying Candidate commands")
	}
	return nil
}

// Agree records a versioned agreement and its grants.
func (c *Controller) Agree(
	ctx context.Context,
	r *connect.Request[v1.AgreeRequest],
) (*connect.Response[v1.AgreeResponse], error) {
	if err := c.authorize(ctx, ""); err != nil {
		return nil, err
	}
	if r.Header().Get(protocol.HeaderSession) != "" {
		return nil, denied("only the owner can agree")
	}
	a := proto.CloneOf(r.Msg)
	a.Repository = filepath.Clean(a.Repository)
	if filepath.IsLocal(a.Artifact) {
		a.Artifact = filepath.Clean(a.Artifact)
	}
	out := &v1.AgreeResponse{DesignId: a.DesignId, Generation: a.ExpectedGeneration + 1}
	err := c.write(ctx, owner, a, out, func(s *state) error {
		if a.DirectorSession != "" && a.DirectorSession != s.DirectorSession {
			if s.Generation != 0 {
				return invalid("attach the conversation with delivery control")
			}
			if err := c.checkDirector(ctx, s, a.DirectorSession); err != nil {
				return err
			}
			s.record.Conversation, s.DirectorSession = a.DirectorSession, a.DirectorSession
		}
		a.DirectorSession = "" // Routing belongs to the Design, not its versioned terms.
		if err := c.applyAgreement(ctx, s, a); err != nil {
			return err
		}
		if a.DelegateDelivery {
			if err := s.instruct(
				a.OperationId,
				&v1.ShippingInstruction{Mandate: true, Text: a.Intent},
				nil,
				c.now(),
			); err != nil {
				return err
			}
		}
		out.Generation, out.Publication = s.Generation, obligation.Decision(s.Design)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(out), nil
}

// applyAgreement is shared by the owner's private command and a Director
// recording an owner decision. Both have the same generation and retention rules.
func (c *Controller) applyAgreement(ctx context.Context, s *state, a *v1.AgreeRequest) error {
	if combines(a.DesignId) {
		return invalid("this ID belongs to a combination; amend the Design of one of its sources")
	}
	if a.ExpectedGeneration != s.Generation {
		return stale("agreement changed")
	}
	if s.Generation > 0 {
		keepScope(s.agreement(), a)
	}
	if err := validateAgreement(ctx, a); err != nil {
		return err
	}
	maskAgreement(a)
	s.Draft = nil
	s.record.DraftCheckoutId = ""
	cause := agreementCause
	if s.Generation > 0 {
		if a.SingleReviewer && !s.agreement().SingleReviewer {
			return denied("keep bounded Review on this Design")
		}
		if a.Repository != s.agreement().Repository {
			return invalid("a different repository needs a new Design")
		}
		if settingsOnly(s.agreement(), a) {
			c.updateSettings(s, a)
			return nil
		}
		cause = "amendment"
		s.retireQueued()
	}
	if err := workspace.Pin(ctx, a.Repository, a.Base); err != nil {
		return fmt.Errorf("retain agreement base: %w", err)
	}
	c.recordAgreement(s, a, cause)
	if (a.AuthorizeWork || s.Environment != nil) && (s.Environment == nil || s.Checkout != nil) {
		c.discover(ctx, s)
	}
	return nil
}

// keepScope carries the owner's stated decision into an amendment that does
// not mention it. Only words can end or change what is owed.
func keepScope(before, a *v1.AgreeRequest) {
	if a.Publication == unstated {
		a.Publication = before.Publication
	}
	if a.Publication == publicationRequired && a.Audience == "" {
		a.Audience = before.Audience
	}
}

func (c *Controller) recordAgreement(s *state, a *v1.AgreeRequest, cause string) {
	// First authorization starts work. Amending authorized work does
	// not revoke the owner's explicit pause.
	keepPaused := s.Generation > 0 && s.agreement().AuthorizeWork && s.Execution == paused
	s.Generation++
	s.Agreements = append(s.Agreements, a)
	s.beginDirectorGeneration()
	s.Execution = paused
	if !a.AuthorizeWork && s.Environment == nil && s.Checkout == nil && s.agreementPath == "" {
		// Agreement alone records identity independently of any draft,
		// without activating a profile or changing execution permissions.
		s.record.AgreementCheckoutId = workspace.CheckoutID(a.Repository)
	}
	sub := subject(designKind, s.id)
	if a.AuthorizeWork {
		if !keepPaused {
			s.Execution = active
		}
		s.direct(a.OperationId, cause, a.Base)
	}
	c.history(s, owner, a.OperationId, cause, "", sub)
}

// The conversation keeps its identity across agreements. Retire its pending
// work before routing the amendment, keeping the original recipients and
// signal positions for inspection. A commissioned Design can transfer later.
func (s *state) beginDirectorGeneration() {
	s.record.DirectorPriorSignals = int64(len(s.Signals))
	if s.DirectorSession == "" {
		return
	}
	for _, w := range s.Waits {
		if w.Recipient == s.DirectorSession && s.awaitingAnswer(w) {
			w.SupersededBy = s.Generation
		}
	}
	for _, n := range s.Notices {
		// A transferred question can still name the original Director as its source.
		question := n.Recipient == owner && n.QuestionId != "" && s.invocation(n.Source).GetRole() == director
		unanswered := n.Forwarded != nil && n.SignalPosition == 0
		if (n.Recipient == s.DirectorSession || question) && (!n.Acknowledged || unanswered) && n.SupersededBy == 0 {
			n.SupersededBy = s.Generation
		}
	}
}

func (c *Controller) updateSettings(s *state, a *v1.AgreeRequest) {
	current := s.agreement()
	detail := fmt.Sprintf("profiles %v to %v", current.Profiles, a.Profiles)
	current.Profiles = maps.Clone(a.Profiles)
	for _, pending := range s.Invocations {
		if pending.State == queued {
			role := pending.Role
			if pending.GetReviewTask().GetStage() == experiment {
				role = engineer
			}
			pending.Profile = profileFor(current, role)
		}
	}

	c.history(s, owner, a.OperationId, "execution settings", detail, subject(designKind, s.id))
}

// Future role profiles leave the agreement in force.
func settingsOnly(before, after *v1.AgreeRequest) bool {
	prior := proto.CloneOf(before)
	prior.Profiles = after.Profiles
	prior.OperationId, prior.ExpectedGeneration = after.OperationId, after.ExpectedGeneration
	prior.Checks = nil
	prior.CheckTimeoutSeconds = 0
	return proto.Equal(prior, after)
}

func (s *state) retireQueued() {
	for _, i := range s.Invocations {
		if i.State == queued && i.GetReviewTask().GetStarted() == 0 {
			i.State = retired
		}
	}
}

// Control applies an owner intervention to the current agreement.
func (c *Controller) Control(
	ctx context.Context,
	r *connect.Request[v1.ControlRequest],
) (*connect.Response[v1.ControlResponse], error) {
	actor := owner
	conversation := r.Header().Get(protocol.HeaderSession) != ""
	if conversation {
		id, err := c.conversation(ctx, r.Header())
		if err != nil {
			return nil, err
		}
		actor = id
	} else if err := c.authorize(ctx, ""); err != nil {
		return nil, err
	}
	m := r.Msg
	if m.GetEnvironment() != nil {
		c.profileMu.Lock()
		defer c.profileMu.Unlock()
	}
	out := new(v1.ControlResponse)
	err := c.write(ctx, actor, m, out, func(s *state) error {
		draftControl := s.Draft != nil &&
			(m.GetMoveHost() != "" || m.GetExecution() == withdrawn || s.invocation(m.GetStop()).GetReviewTask().GetDraft() != "")
		if s.Generation != m.Generation || s.Generation == 0 && !draftControl {
			return stale("unknown Design revision")
		}
		decision := proto.CloneOf(m)
		if conversation {
			if err := c.conversationControl(ctx, s, actor, decision, out); err != nil {
				return err
			}
		} else if err := c.control(ctx, s, decision, out); err != nil {
			return err
		}
		out.Version = s.version + 1
		c.history(
			s,
			actor,
			m.OperationId,
			actionName(decision),
			controlDetail(decision),
			subject(designKind, s.id),
		)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(out), nil
}

func (c *Controller) control(ctx context.Context, s *state, m *v1.ControlRequest, out *v1.ControlResponse) error {
	switch a := m.Action.(type) {
	case *v1.ControlRequest_DirectorSession:
		return c.takeDirection(ctx, s, a.DirectorSession)
	case *v1.ControlRequest_MoveHost:
		return c.move(ctx, s, a.MoveHost, out)
	case *v1.ControlRequest_Discovery:
		return s.authorizeDiscovery(a.Discovery, c.now())
	case *v1.ControlRequest_Message:
		// Bind this private instruction to the conversation's current position.
		if s.DirectorSession != "" {
			seq, _, err := c.db.DesignInstruction(ctx, s.DirectorSession)
			if err != nil {
				return fmt.Errorf("check conversation before owner message: %w", err)
			}
			s.record.InstructionSeq = seq
		}
		return s.message(m.OperationId, a.Message)
	case *v1.ControlRequest_Observe:
		if err := knowledge.OwnerObservation(s.Design, m, c.now()); err != nil {
			return invalid(err.Error())
		}
		return nil
	case *v1.ControlRequest_Grant, *v1.ControlRequest_Shipping, *v1.ControlRequest_Rollout,
		*v1.ControlRequest_Audience:
		return c.shippingControl(ctx, s, m)
	case *v1.ControlRequest_DeliveredElsewhere:
		return s.deliveredElsewhere(a.DeliveredElsewhere, c.now())
	case *v1.ControlRequest_Acknowledge:
		return s.acknowledge(owner, a.Acknowledge)
	case *v1.ControlRequest_Execution:
		return s.execution(a.Execution)
	case *v1.ControlRequest_ReplaceEngineer:
		return c.replaceEngineer(ctx, s, a.ReplaceEngineer)
	case *v1.ControlRequest_Signal:
		return s.signal(a.Signal)
	default:
		return c.controlCommands(ctx, s, m)
	}
}

func (c *Controller) controlCommands(
	ctx context.Context,
	s *state,
	m *v1.ControlRequest,
) error {
	switch a := m.Action.(type) {
	case *v1.ControlRequest_Retry:
		return s.retry(a.Retry)
	case *v1.ControlRequest_RetryChecks:
		return invalid("Candidate checks retired; request a targeted observation")
	case *v1.ControlRequest_StopBatch:
		return c.stopBatch(s, nil, a.StopBatch)
	case *v1.ControlRequest_Environment:
		return c.configure(ctx, s, a.Environment, m.PreserveChecksFrom)
	case *v1.ControlRequest_Stop:
		return c.stopWork(ctx, s, a.Stop)
	default:
		return invalid("select an owner action")
	}
}

func (c *Controller) shippingControl(ctx context.Context, s *state, m *v1.ControlRequest) error {
	if b := s.combination(); b != nil && ownAuthority(m) {
		return stale("a combination has no authority of its own; decide on its Designs: " + designsOf(b))
	}
	switch a := m.Action.(type) {
	case *v1.ControlRequest_Grant:
		return s.grant(ctx, m.OperationId, a.Grant, c.now())
	case *v1.ControlRequest_Shipping:
		l, err := c.loadLane(ctx, laneID(s.agreement().Repository))
		if err != nil {
			return err
		}
		if failure := s.instruct(m.OperationId, a.Shipping, l, c.now()); failure != nil {
			return failure
		}
		if a.Shipping.Mandate {
			if a.Shipping.Repository {
				s.project = a.Shipping
			}
			s.resumeDelivery(ctx)
		}
		return nil
	case *v1.ControlRequest_Audience:
		return s.resolveAudience(ctx, m.OperationId, owner, true, a.Audience, c.now())
	default:
		return c.steer(ctx, s, owner, m.OperationId, m.GetRollout())
	}
}

// ownAuthority reports a decision about one Design's own authority or timing.
func ownAuthority(m *v1.ControlRequest) bool {
	i := m.GetShipping()
	return m.GetGrant() != nil || i != nil && !i.Repository && i.Dissolve == "" && i.Withdraw == ""
}

func designsOf(b *v1.ShippingBatch) string {
	names := make([]string, 0, len(b.Members))
	for _, m := range b.Members {
		if !slices.Contains(names, m.Design) {
			names = append(names, m.Design)
		}
	}
	return strings.Join(names, ", ")
}

func (c *Controller) replaceEngineer(ctx context.Context, s *state, id string) error {
	ch := s.change(id)
	if ch == nil || ch.Generation != s.Generation || s.Execution != active {
		return stale("choose an active Change")
	}
	// A live predecessor has not returned its revision yet. Adopt only
	// a verified commit. Its scratch changes stay in its own checkout.
	if e := s.invocation(ch.Engineer); e != nil && e.State == running && e.Workspace != "" {
		s.recordCheckout(ctx, e)
		rev, err := s.archive(ctx, e, s.returnPaths(e))
		if err == nil {
			ch.Revision = rev.Commit
		} else {
			c.history(
				s,
				owner,
				"",
				"replacement retained prior base",
				capture.Sanitize(err.Error()).Text,
				e.Subject,
			)
		}
	}
	s.assign(ch, "replacement")
	return nil
}

func exactAncestor(ctx context.Context, repo, head, base string) (bool, error) {
	for _, id := range []string{head, base} {
		const sha1Length, sha256Length = 40, 64
		if len(id) != sha1Length && len(id) != sha256Length || strings.Trim(id, "0123456789abcdef") != "" {
			return false, nil
		}
	}
	ok, err := workspace.Contains(ctx, repo, head, base)
	return ok, errors.Join(err)
}

func (s *state) execution(intent v1.ExecutionIntent) error {
	switch intent {
	case active:
		if !s.agreement().AuthorizeWork {
			return denied("agree a revision authorizing work first")
		}
	case paused:
	case withdrawn:
		s.retireQueued()
	default:
		return invalid("select active, paused or withdrawn")
	}
	resuming := s.Execution == paused && intent == active
	s.Execution = intent
	if resuming {
		s.resumeWaiters()
	}
	return nil
}

// retryable reports an execution that ended without what it was for.
func retryable(i *v1.Invocation) bool {
	return i.State == ended && (i.Fault != "" || i.Status == blocked || i.Status == inconclusive)
}

func (s *state) retry(id string) error {
	i := s.invocation(id)
	if i.GetReviewTask() != nil {
		return stale("bounded Review cannot be retried as a step")
	}
	pause := false
	if i.GetRole() == shipper {
		r := s.release(i.Subject.Id)
		pause = r.GetExecution() == id && s.leavesPause(r)
		if r.GetReleased() && !pause {
			return stale("already released")
		}
		if i.Generation != s.Generation && s.retryRetained(i) {
			return nil
		}
	}
	if !s.authorized(i) || !s.latest(i) || !retryable(i) && (!pause || i.State != ended) {
		return stale("choose a failed, blocked or inconclusive current execution")
	}
	if i.Role == reviewer {
		return s.retrySingleReviewer(i)
	}
	s.resume(i, "retry")
	return nil
}

func (s *state) retrySingleReviewer(i *v1.Invocation) error {
	if !s.agreement().SingleReviewer {
		return stale("name the remaining risk with discovery for an inconclusive legacy Review")
	}
	// A scratch checkout fault does not undo a recorded verdict.
	v := s.lastReview(s.candidate(i.Subject.Id)).GetConclusion()
	if v == v1.Conclusion_CONCLUSION_ACCEPTED || v == v1.Conclusion_CONCLUSION_CHANGES_REQUESTED {
		return stale("select an inconclusive or failed Review")
	}
	s.resume(i, "retry")
	return nil
}

// latest prevents another retry of the same interrupted execution after a
// successor was commissioned, even if the successor has already returned.
func (s *state) latest(i *v1.Invocation) bool {
	for n := len(s.Invocations) - 1; n >= 0; n-- {
		next := s.Invocations[n]
		if next.Consultation == "" && next.Role == i.Role && next.Subject.Kind == i.Subject.Kind &&
			next.Subject.Id == i.Subject.Id {
			return next == i
		}
	}
	return false
}

func environmentDetail(m *v1.ControlRequest) string {
	if env := m.GetEnvironment(); env.GetActivate() == reuseRelease {
		return reuseRelease + " " + env.ApprovedRevision
	}
	return m.PreserveChecksFrom
}

func controlDetail(m *v1.ControlRequest) string {
	switch a := m.Action.(type) {
	case *v1.ControlRequest_DirectorSession, *v1.ControlRequest_MoveHost:
		return cmp.Or(m.GetDirectorSession(), m.GetMoveHost())
	case *v1.ControlRequest_Execution:
		return a.Execution.String()
	case *v1.ControlRequest_ReplaceEngineer:
		return a.ReplaceEngineer
	case *v1.ControlRequest_Stop:
		return a.Stop
	case *v1.ControlRequest_Environment:
		return environmentDetail(m)
	case *v1.ControlRequest_Retry:
		return a.Retry
	case *v1.ControlRequest_Acknowledge:
		return a.Acknowledge
	case *v1.ControlRequest_Message:
		return capture.Summary(a.Message)
	case *v1.ControlRequest_Grant:
		return fmt.Sprintf("%s %q", a.Grant.Candidate, a.Grant.Destinations)
	case *v1.ControlRequest_Shipping:
		return capture.Summary(a.Shipping.Text)
	case *v1.ControlRequest_Audience:
		return audienceDetail(a.Audience)
	case *v1.ControlRequest_Rollout:
		return capture.Summary(a.Rollout.Candidate + " " + a.Rollout.Reason)
	case *v1.ControlRequest_Signal:
		return a.Signal.Event + " " + a.Signal.Detail
	case *v1.ControlRequest_DeliveredElsewhere:
		return capture.Summary(a.DeliveredElsewhere.Incident + " " + a.DeliveredElsewhere.Route)
	default:
		return ""
	}
}

func (s *state) message(id, text string) error {
	if strings.TrimSpace(text) == "" {
		return invalid("supply a message for the Director")
	}
	if !s.closed() {
		turn := s.direct(id, "owner message", s.agreement().Base)
		turn.Discussion = !s.agreement().AuthorizeWork
	}
	return nil
}

// Retention is a Director decision on the existing commission. A live worker
// receives the amendment before it can act under the new generation. Historical
// returns and observations keep their original generation.
func (s *state) retainChange(a *v1.Accounting) error {
	ch := s.change(a.Subject.Id)
	if ch == nil || ch.Generation == s.Generation || a.Explanation == "" {
		return invalid("select an earlier Change and explain why it remains applicable")
	}
	prior := ch.Generation
	if s.Agreements[prior-1].Base != s.agreement().Base {
		return stale("commission against the new base")
	}
	ch.Generation = s.Generation
	for _, a := range s.Assignments {
		if a.Change != ch.Commission.Id {
			continue
		}
		i := s.invocation(a.Execution)
		if i != nil && s.currentAssignment(i, a) {
			s.retainWorker(ch, i, prior)
		}
	}
	s.retainEngineer(ch, prior)
	// Either end of an assembly can be retained last.
	for _, id := range ch.Commission.Integrates {
		input := s.change(id)
		if input != nil && input != ch {
			s.offerInput(ch, input)
		}
	}
	for _, w := range s.Waits {
		if !w.Satisfied && w.Reason.Change != "" {
			s.offerContribution(s.change(w.Reason.Change), w)
		}
	}
	return nil
}

func (s *state) retainWorker(ch *v1.Change, i *v1.Invocation, prior int64) {
	if i.State == retired && i.Generation == prior {
		// Amendment retired this queued start before its worker could receive the event.
		i.Generation, i.State = s.Generation, queued
	}
	if i.State == ended && !i.Stopped {
		s.resumeAnswered(i)
	}
	if i.State == running && i.Generation == prior {
		i.Generation = s.Generation
		s.notify(
			i.Id,
			ch.Commission.Id,
			fmt.Sprintf("retained for generation %d. Read the amended agreement before acting.", s.Generation),
		)
	}
}

func (s *state) retainEngineer(ch *v1.Change, prior int64) {
	priorEngineer := s.invocation(ch.Engineer)
	if priorEngineer.State != ended {
		s.retainWorker(ch, priorEngineer, prior)
		return
	}
	// A return between amendment and retention belongs to the earlier
	// generation. The Director has now chosen to continue that work.
	contribution := ch.Candidate == "" && priorEngineer.Revision != "" && !priorEngineer.OutsideScope
	available := ch.Revision == priorEngineer.Revision
	if contribution && priorEngineer.Generation == prior {
		ch.Revision = priorEngineer.Revision
	}
	s.retainWorker(ch, priorEngineer, prior)
	if awaits(priorEngineer) && s.continuing(ch, priorEngineer) {
		return
	}
	if contribution && committedReady(priorEngineer) && ch.Revision == priorEngineer.Revision &&
		(s.shareContribution(ch) || available || s.hadAssembler(ch, prior)) {
		ch.Phase = availablePhase
		return
	}
	s.assign(ch, "retained")
}

func (s *state) continuing(ch *v1.Change, i *v1.Invocation) bool {
	return ch.Engineer != i.Id || s.forwardWork(i) || s.awaitingAssignment(ch) || s.waitingForAnswer(i.Id)
}

func (c *Controller) stopWork(ctx context.Context, s *state, id string) error {
	if id != "" && id == s.DirectorSession {
		return invalid("pause the Design or manage the conversation separately")
	}
	if s.stopCheck(id) {
		return nil
	}
	i := s.invocation(id)
	if s.closed() && i != nil && i.State == ended {
		return nil
	}
	if i != nil && i.State == queued {
		// A crash after starting the step can leave it queued in the Design.
		if _, err := c.db.Step(ctx, id); errors.Is(err, store.ErrNoStep) {
			i.State, i.Fault = ended, "stopped before launch"
			if i.GetReviewTask().GetDraft() != "" {
				i.ReviewTask.Sealed = c.now().UnixMilli()
			} else if s.responsible(i) {
				s.stopped(i)
			}
			return nil
		}
		return errors.Join(c.steps.Stop(ctx, id))
	}
	if i == nil || i.State != running {
		return stale("select a queued or running execution or check")
	}
	return errors.Join(c.steps.Stop(ctx, id))
}

func (s *state) resumeWaiters() {
	answer := &v1.Signal{Event: resumeEvent, Detail: "Owner resumed execution"}
	s.Signals = append(s.Signals, answer)
	for _, w := range s.Waits {
		if w.Satisfied || w.Reason.Event != resumeEvent || w.Reason.Change != "" || w.Reason.QuestionId != "" {
			continue
		}
		s.match(w, answer)
	}
}
