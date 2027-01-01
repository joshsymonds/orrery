package delivery

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/vada/internal/delivery/capture"
	"github.com/joshsymonds/vada/internal/delivery/knowledge"
	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
	"github.com/joshsymonds/vada/internal/protocol"
)

func (s *state) authorized(i *v1.Invocation) bool {
	if i == nil || i.Generation != s.Generation || s.closed() {
		return false
	}
	if i.GetReviewTask().GetDraft() != "" {
		return !s.reviewHeld() && s.responsible(i)
	}
	// An explicit owner message can commission discussion before work
	// is authorized. It confers no permission to launch implementation.
	discuss := i.Role == director && i.Discussion && !s.agreement().AuthorizeWork
	return (s.Execution == active || discuss) && s.responsible(i)
}

func (s *state) responsible(i *v1.Invocation) bool {
	switch i.Role {
	case director:
		return s.DirectorSession != "" && i.Id == s.DirectorSession && !protocol.DeliverySession(i.Id)
	case engineer:
		return s.change(i.Subject.Id).Engineer == i.Id
	case shipper:
		// It ends with the Release that it was started for.
		return s.release(i.Subject.Id).GetExecution() == i.Id &&
			(s.publishable(s.candidate(i.Subject.Id)) || s.undoable(i.Subject.Id))
	case reviewer:
		return s.responsibleReviewer(i)
	case implementer:
		a := s.assignment(i.Subject.Id)
		return s.currentAssignment(i, a)
	default:
		return true
	}
}

func (s *state) responsibleReviewer(i *v1.Invocation) bool {
	if draft := i.GetReviewTask().GetDraft(); draft != "" {
		return s.currentDraftTask(i)
	}
	if i.ReviewTask != nil {
		return s.reviewCurrent(s.reviewFor(i))
	}
	if i.Consultation != "" {
		lead := s.invocation(i.Recipient)
		return lead != nil && (lead.State == running || lead.Status == inconclusive) &&
			s.current(s.candidate(i.Subject.Id)) &&
			s.latest(lead)
	}
	return s.current(s.candidate(i.Subject.Id)) && s.latest(i)
}

func (s *state) permits(i *v1.Invocation, m *v1.ActRequest) bool {
	if i.State != running || i.Generation != m.Generation || i.Role == director && !s.responsible(i) {
		return false
	}
	reviewFinding := i.Role == reviewer && m.GetFinding() != nil
	return m.GetObserve() != nil || reviewFinding || i.Generation == s.Generation && s.responsible(i)
}

// Act records one decision of an authorized execution.
func (c *Controller) Act(
	ctx context.Context,
	r *connect.Request[v1.ActRequest],
) (*connect.Response[v1.ActResponse], error) {
	actor := r.Header().Get(protocol.HeaderSession)
	if failure := c.authorizeRole(ctx, r.Header(), actor); failure != nil {
		return nil, failure
	}
	if actor == "" {
		return nil, denied("act from a commissioned role")
	}
	m := r.Msg
	out := &v1.ActResponse{Id: m.OperationId}
	err := c.between(ctx, m, actor, func() error {
		return c.write(ctx, actor, m, out, func(s *state) error {
			i := s.invocation(actor)
			if i == nil {
				return denied("use the assigned session")
			}
			if !s.permits(i, m) {
				return stale("this execution cannot act on amended or reassigned work")
			}
			if s.Execution == paused && !recordsDuringPause(m) {
				if !s.agreement().AuthorizeWork {
					return denied("discuss the agreement with the owner and request work authorization before starting")
				}
				return stale("execution paused; record evidence, submit retained work or wait for resume")
			}
			if failure := c.act(ctx, s, i, m, out); failure != nil {
				return failure
			}
			out.Version = s.version + 1
			c.decisionHistory(s, i, m)
			return nil
		})
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(out), nil
}

func recordsDuringPause(m *v1.ActRequest) bool {
	switch m.Action.(type) {
	case *v1.ActRequest_Observe, *v1.ActRequest_Finding, *v1.ActRequest_Note, *v1.ActRequest_Wait,
		*v1.ActRequest_Submit, *v1.ActRequest_Ask, *v1.ActRequest_Answer, *v1.ActRequest_Acknowledge,
		*v1.ActRequest_Resolve, *v1.ActRequest_Assess, *v1.ActRequest_Fulfill, *v1.ActRequest_Plan,
		*v1.ActRequest_Assure, *v1.ActRequest_Audience, *v1.ActRequest_Expectations, *v1.ActRequest_ScopeReport:
		return true
	default:
		return false
	}
}

func (c *Controller) act(ctx context.Context, s *state, i *v1.Invocation, m *v1.ActRequest, out *v1.ActResponse) error {
	if i.ReviewTask != nil {
		return c.reviewAction(ctx, s, i, m, out)
	}
	switch a := m.Action.(type) {
	case *v1.ActRequest_Guide:
		return s.guide(i, m.OperationId, a.Guide)
	case *v1.ActRequest_Discovery:
		if i.Role != director {
			return denied("Director authorization required")
		}
		return s.authorizeDiscovery(a.Discovery, c.now())
	case *v1.ActRequest_Observe, *v1.ActRequest_Finding, *v1.ActRequest_Resolve, *v1.ActRequest_Note:
		id, err := knowledge.Record(s.Design, i, m, c.now())
		if err != nil {
			return invalid(err.Error())
		}
		out.Id = id
		return nil
	case *v1.ActRequest_Capture:
		return c.observe(ctx, s, i, m, out)
	case *v1.ActRequest_RetryReview:
		return s.retryReview(i, a.RetryReview)

	case *v1.ActRequest_RetryCheck,
		*v1.ActRequest_RetryChecks,
		*v1.ActRequest_StopBatch,
		*v1.ActRequest_StopAttempt,
		*v1.ActRequest_RetryAttempt:
		return c.commandAction(ctx, s, i, m, out)
	case *v1.ActRequest_Assess:
		return s.assess(i, a.Assess)
	case *v1.ActRequest_Wait:
		return c.wait(s, i, a.Wait, out)
	case *v1.ActRequest_Ask:
		a.Ask.QuestionId = m.OperationId
		if failure := s.wait(i, a.Ask, false, out); failure != nil {
			return failure
		}
		s.ask(i, a.Ask)
		return nil
	case *v1.ActRequest_Acknowledge:
		return s.acknowledge(i.Id, a.Acknowledge)
	default:
		return c.decision(ctx, s, i, m, out)
	}
}

func (c *Controller) decision(
	ctx context.Context,
	s *state,
	i *v1.Invocation,
	m *v1.ActRequest,
	out *v1.ActResponse,
) error {
	if s.outsideCombination(i, m) {
		return denied("commission, retain and fulfill work on the source Design")
	}
	switch a := m.Action.(type) {
	case *v1.ActRequest_Consult:
		if i.Role == reviewer && i.Consultation == "" {
			if strings.TrimSpace(a.Consult) == "" {
				return invalid("supply the specialist question")
			}
			peer := s.enqueue("Specialist", "specialist", i.Base, i.Subject)
			peer.Recipient = i.Id
			peer.Consultation = capture.Summary(a.Consult)
			out.Id = peer.Id
			return nil
		}
	case *v1.ActRequest_Commission:
		if i.Role == director {
			out.Id = a.Commission.Id
			return s.commission(ctx, a.Commission)
		}
	case *v1.ActRequest_Delegate:
		if i.Role == engineer {
			out.Id = a.Delegate.Id
			return s.delegate(ctx, i, a.Delegate)
		}
	case *v1.ActRequest_Submit:
		if i.Role == engineer {
			out.Id = a.Submit.Id
			if failure := s.submit(ctx, i, a.Submit); failure != nil {
				return failure
			}
			return c.resolve(ctx, s, a.Submit)
		}
	case *v1.ActRequest_Relate, *v1.ActRequest_Request, *v1.ActRequest_Rollout, *v1.ActRequest_Publish,
		*v1.ActRequest_RefreshGuidance, *v1.ActRequest_Plan, *v1.ActRequest_Assure, *v1.ActRequest_Audience,
		*v1.ActRequest_Confirm, *v1.ActRequest_Transition:
		return c.shippingAction(ctx, s, i, m, out)
	default:
		return s.judge(ctx, i, m)
	}
	return denied("outside this role; ask the responsible party")
}

func (c *Controller) shippingAction(
	ctx context.Context,
	s *state,
	i *v1.Invocation,
	m *v1.ActRequest,
	out *v1.ActResponse,
) error {
	switch a := m.Action.(type) {
	case *v1.ActRequest_Audience:
		return c.decideAudience(ctx, s, i, m.OperationId, a.Audience)
	case *v1.ActRequest_Relate:
		if (i.Role == director || i.Role == engineer) && s.combination() == nil {
			return s.relate(i, m.OperationId, a.Relate)
		}
	case *v1.ActRequest_Request:
		if i.Role == engineer || i.Role == shipper {
			return c.requestAcceptance(ctx, s, i.Id, a.Request)
		}
	case *v1.ActRequest_Rollout:
		// The request is hashed again on every try, so it keeps what the Shipper sent.
		rollout := proto.CloneOf(a.Rollout)
		if rollout.Candidate == "" {
			rollout.Candidate = i.Subject.Id
		}
		if i.Role == shipper && rollout.Candidate == i.Subject.Id {
			return c.steer(ctx, s, i.Id, m.OperationId, rollout)
		}
	case *v1.ActRequest_Publish, *v1.ActRequest_RefreshGuidance, *v1.ActRequest_Plan, *v1.ActRequest_Assure,
		*v1.ActRequest_Confirm, *v1.ActRequest_Transition:
		if i.Role == shipper {
			return c.deliverRelease(ctx, s, i, m, out)
		}
	}
	return denied("outside this role; ask the responsible party")
}

// deliverRelease performs what only the Shipper of a Release does.
func (c *Controller) deliverRelease(
	ctx context.Context,
	s *state,
	i *v1.Invocation,
	m *v1.ActRequest,
	out *v1.ActResponse,
) error {
	switch a := m.Action.(type) {
	case *v1.ActRequest_Confirm:
		return c.confirmDelivery(ctx, s, i, m, out)
	case *v1.ActRequest_RefreshGuidance:
		return c.refreshGuidance(ctx, s, i, a.RefreshGuidance, out)
	case *v1.ActRequest_Plan:
		return c.revisePlan(s, i, m.OperationId, a.Plan)
	case *v1.ActRequest_Assure:
		return c.assure(s, i, m.OperationId, a.Assure)
	case *v1.ActRequest_Transition:
		return c.planTransition(ctx, s, i, a.Transition, out)
	default:
		return c.publish(ctx, s, i, m, out)
	}
}

func (s *state) judge(ctx context.Context, i *v1.Invocation, m *v1.ActRequest) error {
	switch a := m.Action.(type) {
	case *v1.ActRequest_Correct:
		if i.Role == director || i.Role == reviewer && i.Consultation == "" {
			return s.correct(i, a.Correct)
		}
	case *v1.ActRequest_Retain:
		if i.Role == director {
			return s.retain(ctx, a.Retain)
		}
	case *v1.ActRequest_Fulfill:
		if i.Role == director {
			return s.fulfill(i, a.Fulfill)
		}
	case *v1.ActRequest_Answer:
		if i.Role == director || i.Role == engineer {
			return s.answer(i, a.Answer)
		}
	default:
		return invalid("choose an action")
	}
	return denied("outside this role; ask the responsible party")
}

func (s *state) notify(recipient, source, cause string) {
	n := &v1.Notice{Id: fmt.Sprintf("notice-%d", len(s.Notices)+1), Recipient: recipient, Source: source, Cause: cause}
	s.Notices = append(s.Notices, n)
}

func (s *state) wait(i *v1.Invocation, signal *v1.Signal, requireAcceptance bool, out *v1.ActResponse) error {
	if signal.Event == "" || signal.Detail == "" {
		return invalid("name an event and the reason to wait")
	}
	signal.Detail, _ = capture.Prose(signal.Detail)
	w := &v1.Dependency{Reason: signal, Recipient: i.Id, OperationId: out.Id, RequireAcceptance: requireAcceptance}
	s.Waits = append(s.Waits, w)
	if captureWait(w) {
		return s.waitForCapture(w, out)
	}
	if signal.Change != "" {
		ch := s.change(signal.Change)
		if ch == nil || signal.QuestionId != "" {
			return invalid("wait for an existing Change")
		}
		if revision := s.contributionRevision(ch, w.RequireAcceptance); revision != "" {
			out.Answer = &v1.Signal{Event: signal.Event, Change: signal.Change, Detail: revision}
			s.Signals = append(s.Signals, out.Answer)
			w.Inline, w.Satisfied = true, true
		}
		return nil
	}
	if signal.Event == resumeEvent && signal.QuestionId == "" && s.Execution == paused {
		return nil
	}
	s.matchEarlier(i, w, out)
	return nil
}

func (s *state) contributionRevision(ch *v1.Change, requireAcceptance bool) string {
	if ch.Generation != s.Generation {
		return ""
	}
	k := s.candidate(ch.Candidate)
	if s.reviewAccepted(k) {
		return k.Revision
	}
	if requireAcceptance {
		return ""
	}
	e := s.invocation(ch.Engineer)
	if e != nil && e.State == ended && e.Status == ready {
		if s.current(k) && k.Assembler == ch.Commission.Id {
			return k.Revision
		}
		if committedReady(e) && e.Revision == ch.Revision {
			return e.Revision
		}
	}
	return ""
}

// A second wait on the same event needs a new signal. Other events still
// have their own histories, including signals that arrived before the wait.
func (s *state) matchEarlier(i *v1.Invocation, w *v1.Dependency, out *v1.ActResponse) {
	signal := w.Reason
	// A completion cannot stand in for the owner's answer to a Director.
	if strings.HasPrefix(signal.Event, captureEvent) {
		return
	}
	offset := i.PriorSignals
	for _, prior := range s.Waits {
		if prior.Recipient == i.Id && prior.Reason.Event == signal.Event {
			offset = max(offset, prior.SignalPosition)
		}
	}
	for n, prior := range slices.Backward(s.Signals[offset:]) {
		if prior.Change == "" && prior.Event == signal.Event && prior.QuestionId == "" &&
			(signal.QuestionId == "" || i.Role == director) {
			w.Inline, w.Satisfied = true, true
			w.SignalPosition = offset + int64(n) + 1
			out.Answer = prior
			break
		}
	}
}

func (s *state) signal(signal *v1.Signal) error {
	if signal.Event == "" {
		return invalid("name the event")
	}
	return s.answer(nil, signal)
}

func (s *state) broadcast(signal *v1.Signal) error {
	s.Signals = append(s.Signals, signal)
	for _, w := range s.Waits {
		if w.Reason.QuestionId == "" && w.Reason.Change == "" && !captureWait(w) {
			s.match(w, signal)
		}
	}
	return nil
}

// Retaining a blocked Change keeps its dependency live without rewriting
// the generation in which the Engineer returned.
func (s *state) currentRecipient(i *v1.Invocation) bool {
	if i.Generation == s.Generation {
		return true
	}
	if i.Role == implementer {
		return s.currentAssignment(i, s.assignment(i.Subject.Id))
	}
	if i.Role != engineer {
		return false
	}
	ch := s.change(i.Subject.Id)
	return ch.Generation == s.Generation && ch.Engineer == i.Id && ch.CommissionVersion == i.CommissionVersion
}

func pendingWait(w *v1.Dependency) bool {
	return !w.Satisfied && w.SupersededBy == 0
}

// An answer can still be waiting for delivery after the signal was recorded.
func (s *state) awaitingAnswer(w *v1.Dependency) bool {
	return w.SupersededBy == 0 && !w.Inline && (!w.Satisfied || !s.consumed(w))
}

func (s *state) match(w *v1.Dependency, signal *v1.Signal) {
	if !pendingWait(w) || signal.Event != w.Reason.Event {
		return
	}
	i := s.invocation(w.Recipient)
	w.Satisfied = true
	w.SignalPosition = int64(len(s.Signals))
	if !s.currentRecipient(i) || !s.responsible(i) {
		return
	}
	switch i.State {
	case ended:
		if i.Stopped {
			s.answerNotice(i.Id, w)
			return
		}
		if i.Consultation != "" {
			s.answerNotice(i.Recipient, w)
			return
		}
		if !resumesOnCompletion(i, w) {
			return
		}
		if awaits(i) {
			s.resumeOnAnswer(i, w)
		} else if i.Role != implementer {
			// An Implementer's own Engineer already has the local result.
			s.direct(i.Id, w.Reason.Event, s.agreement().Base)
		}
	case running, queued:
		s.answerNotice(i.Id, w)
	}
}

func (s *state) answerNotice(recipient string, w *v1.Dependency) {
	s.notify(recipient, w.Reason.Event, "answer "+w.Reason.Event)
	n := s.Notices[len(s.Notices)-1]
	n.QuestionId = w.Reason.QuestionId
	n.SignalPosition = w.SignalPosition
}

func (s *state) resume(i *v1.Invocation, cause string) {
	if i.Role == director {
		next := s.direct(i.Id, cause, i.Base)
		next.Discussion = i.Discussion
		return
	}
	if !s.latest(i) || !s.responsible(i) {
		return
	}
	if i.Role == engineer {
		ch := s.change(i.Subject.Id)
		if ch.Engineer == i.Id {
			s.assign(ch, cause)
		}
		return
	}
	next := s.enqueue(i.Role, cause, i.Base, i.Subject)
	s.transferResponsibility(i.Id, next.Id)
	next.Recipient = i.Recipient
	next.CommissionVersion = i.CommissionVersion
	if i.Role == implementer && i.Revision != "" && !i.OutsideScope {
		next.Base = i.Revision
	}
	if i.Role == reviewer {
		s.continueReview(i, next)
	}
	if i.Role == implementer {
		a := s.assignment(i.Subject.Id)
		a.Execution = next.Id
		a.Outcome = v1.AssignmentOutcome_ASSIGNMENT_OUTCOME_UNSPECIFIED
		a.Disposition = ""
	}
	if i.Role == shipper {
		s.release(i.Subject.Id).Execution = next.Id
	}
}

func (s *state) acknowledge(recipient, id string) error {
	for _, n := range s.Notices {
		if n.Id != id || n.SupersededBy != 0 {
			continue
		}
		// A successor Director receives unresolved notices in its brief.
		if n.Recipient == recipient || s.invocation(recipient).GetRole() == director &&
			s.invocation(n.Recipient).GetRole() == director {
			n.Acknowledged = true
			return nil
		}
	}
	return invalid("select a notice addressed to you")
}
func (s *state) assess(i *v1.Invocation, m *v1.Assessment) error {
	a := s.assignment(m.Assignment)
	if i.Role != engineer || a == nil || a.Change != i.Subject.Id {
		return denied("assess a contribution to your Change")
	}
	if s.invocation(a.Execution).State != ended || strings.TrimSpace(m.Explanation) == "" {
		return invalid("explain how you will use the returned work")
	}
	a.Disposition = capture.Summary(m.Explanation)
	return nil
}

func decisionDetail(m *v1.ActRequest) string {
	switch a := m.Action.(type) {
	case *v1.ActRequest_RetryReview:
		return a.RetryReview
	case *v1.ActRequest_RetryCheck:
		return a.RetryCheck
	case *v1.ActRequest_Retain:
		return a.Retain.Subject.GetId() + " " + capture.Summary(a.Retain.Explanation)
	case *v1.ActRequest_Resolve:
		return a.Resolve.Finding
	case *v1.ActRequest_Correct:
		return a.Correct.Finding
	case *v1.ActRequest_Assess:
		return a.Assess.Assignment
	case *v1.ActRequest_Commission:
		return a.Commission.Id
	case *v1.ActRequest_Delegate:
		return a.Delegate.Id
	case *v1.ActRequest_Submit:
		return a.Submit.Id
	case *v1.ActRequest_Relate:
		return a.Relate.Kind + " " + a.Relate.WithDesign + "/" + a.Relate.WithChange
	case *v1.ActRequest_Request:
		return a.Request
	default:
		return shippingDetail(m)
	}
}

// shippingDetail is the detail of a decision about a Release, or the note.
func shippingDetail(m *v1.ActRequest) string {
	switch a := m.Action.(type) {
	case *v1.ActRequest_Rollout:
		return capture.Summary(a.Rollout.Reason)
	case *v1.ActRequest_RefreshGuidance:
		return capture.Summary(a.RefreshGuidance.Reason)
	case *v1.ActRequest_Plan:
		return capture.Summary(cmp.Or(a.Plan.Reason, a.Plan.Outcome))
	case *v1.ActRequest_Assure:
		return capture.Summary(a.Assure.Claim + " " + a.Assure.Standing + ": " + a.Assure.Explanation)
	case *v1.ActRequest_Audience:
		return audienceDetail(a.Audience)
	case *v1.ActRequest_Transition:
		return capture.Summary(a.Transition.Id + ": " + a.Transition.Reason)
	default:
		return capture.Summary(m.GetNote())
	}
}

func (c *Controller) decisionHistory(s *state, i *v1.Invocation, m *v1.ActRequest) {
	c.history(s, i.Id, m.OperationId, actionName(m), decisionDetail(m), i.Subject)
	h := s.History[len(s.History)-1]
	h.Generation = i.Generation
	switch a := m.Action.(type) {
	case *v1.ActRequest_Guide:
		h.Subject = subject(changeKind, a.Guide.Change)
		h.Detail = capture.Summary(a.Guide.Detail)
	case *v1.ActRequest_Correct:
		h.Subject = subject(changeKind, a.Correct.Change)
	case *v1.ActRequest_Commission:
		h.Subject = subject(changeKind, a.Commission.Id)
		h.Commission = a.Commission
	case *v1.ActRequest_Assess:
		id := a.Assess.Assignment
		h.Subject = subject(assignmentKind, id)
		h.Assessment = &v1.Assessment{Assignment: id, Explanation: s.assignment(id).Disposition}
	}
}

func (s *state) currentAssignment(i *v1.Invocation, a *v1.Assignment) bool {
	ch := s.change(a.GetChange())
	return ch != nil && ch.Generation == s.Generation && a.GetExecution() == i.Id &&
		ch.CommissionVersion == i.CommissionVersion
}

func (s *state) continueReview(i, next *v1.Invocation) {
	for _, peer := range s.Invocations {
		if peer.Consultation != "" && peer.Recipient == i.Id && (peer.State == running || peer.State == queued) {
			peer.Recipient = next.Id
		}
	}
	s.Reviews = append(s.Reviews, &v1.Review{Candidate: i.Subject.Id, Execution: next.Id, Generation: s.Generation})
}

func (s *state) stopAttempt(i *v1.Invocation, id string) error {
	attempt := s.attempt(id)
	if attempt == nil ||
		attempt.Actor != i.Id && !s.scheduledAuthority(i, attempt) &&
			(attempt.Candidate == "" || !s.canRetry(i, s.candidate(attempt.Candidate))) ||
		!s.stopCheck(attempt.Id) {
		return denied("choose an active command within your commission")
	}
	return nil
}

func (c *Controller) commandAction(
	ctx context.Context,
	s *state,
	i *v1.Invocation,
	m *v1.ActRequest,
	out *v1.ActResponse,
) error {
	if m.GetRetryAttempt() != "" {
		return c.retryAttempt(ctx, s, i, m, out)
	}
	switch a := m.Action.(type) {
	case *v1.ActRequest_RetryCheck, *v1.ActRequest_RetryChecks:
		return invalid("Candidate checks retired; request a targeted observation")
	case *v1.ActRequest_StopBatch:
		return c.stopBatch(s, i, a.StopBatch)
	case *v1.ActRequest_StopAttempt:
		return s.stopAttempt(i, a.StopAttempt)
	default:
		return invalid("select a command action")
	}
}

func (s *state) guide(i *v1.Invocation, op string, g *v1.Guidance) error {
	if i.Role != director {
		return denied("only the Director can guide a Change")
	}
	ch := s.change(g.GetChange())
	if ch == nil || ch.Generation != s.Generation || !boundedText(g.Detail) {
		return invalid("select a current Change and give concise guidance")
	}
	if e := s.invocation(ch.Engineer); e.GetState() == running {
		s.notify(e.Id, op, "guide")
	}
	return nil
}

func (s *state) outsideCombination(i *v1.Invocation, m *v1.ActRequest) bool {
	return s.combination() != nil && i.Role == director &&
		(m.GetCommission() != nil || m.GetFulfill() != nil || m.GetRetain() != nil)
}
