package delivery

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strings"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/vada/internal/delivery/capture"
	"github.com/joshsymonds/vada/internal/delivery/obligation"
	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
	"github.com/joshsymonds/vada/internal/hostrelay"
	"github.com/joshsymonds/vada/internal/protocol"
	"github.com/joshsymonds/vada/internal/store"
)

const (
	ownerMessageCause = "message"
	draftDecision     = v1.DesignDecision_DESIGN_DECISION_DRAFT
	agreeDecision     = v1.DesignDecision_DESIGN_DECISION_AGREE
	startDecision     = v1.DesignDecision_DESIGN_DECISION_START
)

// OwnerPeer marks a private owner or serve connection at the time of a prompt.
// The session calling a tool later cannot set this bit.
func (c *Controller) OwnerPeer(ctx context.Context) bool {
	return c.authorize(ctx, "") == nil
}

func (c *Controller) conversation(ctx context.Context, h http.Header) (string, error) {
	id := h.Get(protocol.HeaderSession)
	if id == "" {
		return "", denied("submit from an owner conversation or use delivery agree outside Vada")
	}
	host := hostrelay.VerifiedSessionHost(ctx, h, id)
	if host == "" {
		if err := c.authorize(ctx, id); err != nil {
			return "", err
		}
		host = c.host
	}
	row, err := c.db.EngineSession(ctx, id)
	if err != nil || row.Host != host || row.Kind != store.KindEngine || protocol.DeliverySession(id) {
		return "", denied("use the owner conversation on its current host")
	}
	return id, nil
}

// SubmitDesigns commits each decision independently. A caller recovering a lost
// response may repeat the batch, including items already committed.
func (c *Controller) SubmitDesigns(
	ctx context.Context,
	r *connect.Request[v1.SubmitDesignsRequest],
) (*connect.Response[v1.SubmitDesignsResponse], error) {
	actor, err := c.conversation(ctx, r.Header())
	if err != nil {
		return nil, err
	}
	if len(r.Msg.Designs) == 0 {
		return nil, invalid("supply at least one Design")
	}
	out := new(v1.SubmitDesignsResponse)
	for _, item := range r.Msg.Designs {
		result := new(v1.DesignReceipt)
		err = c.write(ctx, actor, item, result, func(s *state) error {
			return c.submit(ctx, s, actor, proto.CloneOf(item), result)
		})
		if err != nil {
			if errors.Is(err, store.ErrCommitUnknown) {
				return nil, refuse(
					connect.CodeUnavailable,
					"unconfirmed Design submission; repeat with the same operation IDs",
				)
			}
			if ctx.Err() != nil {
				return nil, errors.Join(ctx.Err())
			}
			result = &v1.DesignReceipt{DesignId: item.DesignId, OperationId: item.OperationId, Refusal: err.Error()}
		}
		out.Results = append(out.Results, result)
	}
	return connect.NewResponse(out), nil
}

func (c *Controller) submit(
	ctx context.Context,
	s *state,
	actor string,
	m *v1.DesignSubmission,
	out *v1.DesignReceipt,
) error {
	if err := s.validateSubmission(m); err != nil {
		return err
	}
	source, err := c.instruction(ctx, s, actor, m.OwnerInstruction, m)
	if err != nil {
		return err
	}
	a, err := s.proposed(m)
	if err != nil {
		return err
	}
	if failure := c.resolveSubmission(ctx, s, actor, m, a); failure != nil {
		return failure
	}
	if failure := amendRoutes(m, a); failure != nil {
		return failure
	}
	if failure := c.submitRevision(ctx, s, actor, m, a); failure != nil {
		return failure
	}
	s.record.Conversation = actor
	h := s.History[len(s.History)-1]
	h.Actor = actor
	h.Detail = strings.TrimSpace(source + "\n" + h.Detail)
	out.DesignId, out.OperationId, out.Decision = s.id, m.OperationId, m.Decision
	out.Generation, out.Execution, out.Publication = s.Generation, s.Execution, a.Publication
	out.Audience, out.DeliveryBounds = a.Audience, a.DeliveryBounds
	if m.Decision != draftDecision {
		out.Publication = obligation.Decision(s.Design)
		out.Mandate = s.mandate().GetId()
	}
	return nil
}

func (c *Controller) submitRevision(
	ctx context.Context, s *state, actor string, m *v1.DesignSubmission, a *v1.AgreeRequest,
) error {
	if m.RetryScope {
		if err := s.retryDraftScope(); err != nil {
			return err
		}
		c.history(s, actor, m.OperationId, "retry scope Review", s.Draft.OperationId, subject(designKind, s.id))
		return nil
	}
	if failure := s.resolveDraftScope(m, a); failure != nil {
		return failure
	}
	switch m.Decision {
	case draftDecision:
		if a.Intent == "" {
			return invalid("give the draft an intent")
		}
		if failure := c.reviewDraft(ctx, s, actor, a, m); failure != nil {
			return failure
		}
		maskAgreement(a)
		s.Draft = a
		if s.Generation == 0 {
			s.Execution = paused
		}
		c.history(s, actor, m.OperationId, "draft", "", subject(designKind, s.id))
		s.History[len(s.History)-1].Proposal = a
	case agreeDecision, startDecision:
		return c.submitAgreement(ctx, s, actor, a)
	default:
		return invalid("choose draft, agree or start according to the owner's request")
	}
	return nil
}

func (s *state) validateSubmission(m *v1.DesignSubmission) error {
	if m.ExpectedGeneration != s.Generation || m.ExpectedDraft != s.Draft.GetOperationId() {
		return stale("revision changed; inspect the current agreement and draft")
	}
	if m.RetryScope && !proto.Equal(m, &v1.DesignSubmission{
		OperationId: m.OperationId, DesignId: m.DesignId, OwnerInstruction: m.OwnerInstruction,
		ExpectedGeneration: m.ExpectedGeneration, ExpectedDraft: m.ExpectedDraft,
		Decision: draftDecision, RetryScope: true,
	}) {
		return invalid("use retryScope alone on a draft without changing the frozen revision")
	}
	if invalidReviewRequest(m) {
		return invalid("use review or synthesis only on a draft")
	}
	if m.Decision != draftDecision && !directInstruction(m.OwnerInstruction, m.OwnerInstruction, s.id) {
		return denied("use a direct owner instruction for agreement or START, excluding quotations and examples")
	}
	return nil
}

func (s *state) proposed(m *v1.DesignSubmission) (*v1.AgreeRequest, error) {
	a := &v1.AgreeRequest{
		Intent:      m.Intent,
		Constraints: m.Constraints,
		Repository:  m.Repository,
		Base:        m.Base,
		Blueprints:  m.Blueprints,
		Checks:      m.Checks,
	}
	if proto.Equal(a, &v1.AgreeRequest{}) {
		switch {
		case s.Draft != nil:
			a = proto.CloneOf(s.Draft)
		case s.Generation > 0:
			a = proto.CloneOf(s.agreement())
		default:
			return nil, invalid("supply Design content")
		}
	}
	a.DelegateDelivery = false // Determine authority afresh after resolving the repository.
	// The scope can be all that the owner decided, with the rest unchanged.
	a.Publication = cmp.Or(m.Publication, a.Publication, s.Draft.GetPublication())
	if a.Audience = cmp.Or(m.Audience, a.Audience, s.Draft.GetAudience()); a.Publication == acceptanceOnly {
		// The words that ended publication end the earlier audience too.
		a.Audience = m.Audience
	}
	if s.Generation > 0 {
		s.keepSettings(a)
	}
	if len(m.Checks) > 0 {
		return nil, invalid("describe behavior in Blueprints instead of specifying commands")
	}
	a.Checks = nil
	a.CheckTimeoutSeconds = 0
	if a.Repository != "" {
		a.Repository = filepath.Clean(a.Repository)
	}
	a.DesignId, a.OperationId, a.ExpectedGeneration = m.DesignId, m.OperationId, m.ExpectedGeneration
	a.AuthorizeWork = m.Decision == startDecision
	return a, nil
}

// ownDesigns lists the open Designs of a conversation.
func (c *Controller) ownDesigns(ctx context.Context, actor string) (*connect.Response[v1.ReadDesignResponse], error) {
	ids, err := c.db.OpenDeliveryIDs(ctx)
	if err != nil {
		return nil, fmt.Errorf("list open Designs: %w", err)
	}
	out := new(v1.ReadDesignResponse)
	for _, id := range ids {
		if reserved(id) {
			continue
		}
		s, readErr := c.snapshot(ctx, id)
		if readErr != nil {
			return nil, readErr
		}
		if s.record.Conversation == actor {
			out.Designs = append(out.Designs, id)
		}
	}
	return connect.NewResponse(out), nil
}

// ReadDesign scopes ordinary reads to the originating conversation. A named
// handoff can also inspect the revision needed to attach an unbound Design.
func (c *Controller) ReadDesign(
	ctx context.Context,
	r *connect.Request[v1.ReadDesignRequest],
) (*connect.Response[v1.ReadDesignResponse], error) {
	actor, err := c.conversation(ctx, r.Header())
	if err != nil {
		return nil, err
	}
	m := r.Msg
	if m.Guidance != nil {
		reading, e := readGuide(ctx, m.Guidance)
		if e != nil {
			return nil, e
		}
		return connect.NewResponse(&v1.ReadDesignResponse{Reading: reading}), nil
	}
	if m.DesignId == "" {
		return c.ownDesigns(ctx, actor)
	}
	if !validID(m.DesignId) {
		return nil, invalid("supply a Design ID")
	}
	s, err := c.load(ctx, m.DesignId)
	if err != nil {
		return nil, err
	}
	return c.conversationPart(ctx, s, actor, m)
}

func (c *Controller) conversationPart(
	ctx context.Context, s *state, actor string, m *v1.ReadDesignRequest,
) (*connect.Response[v1.ReadDesignResponse], error) {
	if m.Part == handoffPart && !m.Await {
		return c.handoffView(ctx, s, actor)
	}
	if s.record.Conversation != actor {
		return nil, denied("select a Design from this conversation")
	}
	part := m.Part
	if part == "" {
		part = "index"
	}
	if m.Await && part != deliberationPart {
		return nil, invalid("await deliberation")
	}
	req := &v1.InspectRequest{DesignId: m.DesignId, Part: part, Id: m.Id, Await: m.Await}
	switch part {
	case environmentPart, attemptPart, batchPart, pressurePart:
		return c.readExecution(ctx, s, req)
	}
	view, err := c.view(ctx, s, "", req)
	if errors.Is(err, errAwait) && m.Await {
		view, err = c.inspect(ctx, "", req)
	}
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(
		&v1.ReadDesignResponse{
			Design: view.Msg.Design, Version: view.Msg.Version, Diff: view.Msg.Diff,
			Guidance: view.Msg.Guidance,
		},
	), nil
}

// The Director judges what the owner requested. Bind its decision to the
// actual message, never to provider text, a tool return or a step brief.
func (c *Controller) instruction(
	ctx context.Context, s *state, actor, words string, submission *v1.DesignSubmission,
) (string, error) {
	words = strings.TrimSpace(words)
	if words == "" {
		return "", invalid("cite the owner's instruction")
	}
	if s.version != 0 && s.record.Conversation != actor {
		return "", denied("choose a new Design ID or use the originating conversation")
	}
	return c.sessionInstruction(ctx, s, actor, words, submission, true)
}

func (c *Controller) sessionInstruction(
	ctx context.Context,
	s *state,
	actor, words string,
	submission *v1.DesignSubmission, allowPrivate bool,
) (string, error) {
	seq, text, err := c.db.DesignInstruction(ctx, actor)
	if err != nil {
		return "", fmt.Errorf("check owner instruction: %w", err)
	}
	draft := submission.GetDecision() == draftDecision
	// A private Director message can authorize a decision only while the
	// conversation has no later owner instruction.
	if allowPrivate && actor == s.DirectorSession && actor != "" && seq == s.record.InstructionSeq {
		if source, failure := s.directorInstruction(actor, words, draft); failure == nil {
			s.ownerPrompt = &store.DeliveryInstruction{Session: actor, Seq: seq, AllowAbsent: seq == 0}
			return source, nil
		}
	}
	if strings.TrimSpace(text) != words {
		return "", denied("cite the latest owner message in full and verbatim")
	}
	// A review already in flight at upgrade recorded its prompt on Discovery.
	// It can finish synthesis without reviving authority for a later decision.
	last := s.lastOwnerAction()
	pendingPrivate := last.GetCause() == ownerMessageCause && last.OperationId != s.record.DirectorMessage
	legacySynthesis := !pendingPrivate && seq == s.record.InstructionSeq && submission.GetSynthesis() != nil
	if seq <= s.record.InstructionSeq && !legacySynthesis {
		return "", stale("owner message already recorded for this Design")
	}
	// Recheck the same owner turn in the transaction that commits the
	// decision, including after checkout retention or policy discovery.
	s.ownerPrompt = &store.DeliveryInstruction{Session: actor, Seq: seq}
	// Preparing the draft, including Review and synthesis, does not spend
	// the instruction. Advance the replay boundary only for a decision
	// that takes effect. Every preparation still has its own receipt.
	if !draft {
		s.record.InstructionSeq = seq
	}
	// A newer prompt supersedes older private messages even while drafting.
	if pendingPrivate {
		s.record.DirectorMessage = last.OperationId
	}
	return fmt.Sprintf("owner message %d: %s", seq, capture.Summary(words)), nil
}

func (s *state) directorInstruction(actor, words string, draft bool) (string, error) {
	i := s.invocation(actor)
	if i == nil || i.Role != director || i.State != running || !s.authorized(i) {
		return "", denied("submit as the active Director of this Design")
	}
	h := s.lastOwnerAction()
	if h == nil || h.Generation != s.Generation || h.Cause != ownerMessageCause ||
		strings.TrimSpace(h.Detail) != words {
		return "", denied("cite the current owner message for this Design")
	}
	if h.OperationId == s.record.DirectorMessage {
		return "", stale("owner message already recorded for this Design")
	}
	if !draft {
		s.record.DirectorMessage = h.OperationId
	}
	return "owner message " + h.OperationId, nil
}

func (s *state) lastOwnerAction() *v1.HistoryEntry {
	for n := len(s.History) - 1; n >= 0; n-- {
		if s.History[n].Actor == owner {
			return s.History[n]
		}
	}
	return nil
}

func (c *Controller) submitAgreement(ctx context.Context, s *state, actor string, a *v1.AgreeRequest) error {
	// Only the first agreement establishes a conversation as Director.
	// Existing commissions change hands by explicit owner control.
	if s.Generation == 0 && !protocol.DeliverySession(actor) {
		s.DirectorSession = actor
	}
	if err := c.publicationAgreement(ctx, s, a); err != nil {
		return err
	}
	if err := c.applyAgreement(ctx, s, a); err != nil {
		return err
	}
	// Reaffirming identical terms is a settings update. Keep any withdrawal,
	// and leave queued commands bound to their original instruction.
	if !a.DelegateDelivery || s.Generation == a.ExpectedGeneration {
		return nil
	}
	if err := withinAudience(a.DeliveryBounds, obligation.Members(s.Design)); err != nil {
		return err
	}
	return s.instruct(a.OperationId, &v1.ShippingInstruction{
		Mandate: true, Text: "Deliver the accepted work to " + a.Audience + " within this agreement.",
	}, nil, c.now())
}

// transferDirector runs under the Design gate after the controller checks
// the selected conversation. Private recovery cannot change a bound origin.
func (s *state) transferDirector(id string) error {
	if id == "" || id != s.record.Conversation || protocol.DeliverySession(id) {
		return invalid("select the originating owner conversation")
	}
	if s.DirectorSession == id {
		return nil
	}
	for _, i := range s.Invocations {
		if i.Role == director && i.State == running {
			return stale("let the commissioned Director finish or stop its turn before transfer")
		}
	}
	if s.DirectorSession != "" {
		s.transferDirectorEvents(s.DirectorSession, id)
	}
	s.DirectorSession = id
	for _, i := range s.Invocations {
		if i.Role != director || i.Generation != s.Generation {
			continue
		}
		if i.State == queued {
			i.State = retired
		}
		s.transferDirectorEvents(i.Id, id)
	}
	if s.combination() != nil {
		s.transferBatchNotices(id)
	} else {
		s.notify(id, owner, "Director transferred; inspect outstanding questions and work")
	}
	return nil
}

func (s *state) transferBatchNotices(id string) {
	for _, n := range s.Notices {
		if n.Recipient == owner && !n.Acknowledged && n.SupersededBy == 0 &&
			(n.Cause == "Review incomplete" || n.Cause == "combination not assembled" || s.pendingCorrectionNotice(n)) {
			n.Recipient = id
			n.DeliveredTo = ""
		}
	}
}

func (s *state) transferDirectorEvents(from, id string) {
	questions := make(map[string]bool)
	for _, w := range s.Waits {
		if w.Recipient == from && s.awaitingAnswer(w) {
			w.Recipient = id
		}
		if pendingWait(w) && w.GetReason().GetQuestionId() != "" {
			questions[w.Reason.QuestionId] = true
		}
	}
	// The original question and its reminder represent one obligation.
	// Transfer the latest notice even if the old Director saw it.
	for _, n := range slices.Backward(s.Notices) {
		if n.Recipient != from || n.SupersededBy != 0 || !pendingDirectorNotice(n, questions) {
			continue
		}
		delete(questions, n.QuestionId)
		n.Recipient, n.DeliveredTo, n.Acknowledged = id, "", false
	}
}

func pendingDirectorNotice(n *v1.Notice, questions map[string]bool) bool {
	switch {
	case n.Forwarded != nil:
		return n.SignalPosition == 0
	case n.QuestionId != "" && strings.HasPrefix(n.Cause, "question "):
		return questions[n.QuestionId]
	default:
		return !n.Acknowledged && n.DeliveredTo == ""
	}
}
