package enginehost

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/joshsymonds/orrery/internal/blueprint"
	"github.com/joshsymonds/orrery/internal/clientinbox"
	"github.com/joshsymonds/orrery/internal/contracttext"
	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
)

const (
	deliveryUnavailable  = "delivery service unavailable"
	deliveryBegin        = "begin"
	deliveryAccept       = "accept"
	deliveryJudge        = "judge"
	deliveryOrchestrator = "orchestrator"
)

// deliveryService answers the same public protocol on the session socket. Only the daemon resolves the caller and
// prepares executions after initial acceptance has been committed.
type deliveryService struct {
	store       *store.Store
	contracts   *contractService
	epics       *epicService
	assessments DirectorAssessments
}

func (s *deliveryService) Get(
	ctx context.Context, req *connect.Request[v1.DeliveryGetRequest],
) (*connect.Response[v1.DeliveryGetResponse], error) {
	if s.store == nil {
		return nil, refuseEpic(connect.CodeUnavailable, deliveryUnavailable)
	}
	if req.Msg.GetProgress() {
		return s.progress(ctx, req.Msg)
	}
	record, err := s.store.Delivery(ctx, req.Msg)
	if err != nil {
		return nil, deliveryError(err)
	}
	if ref := req.Msg.GetReference(); ref != nil {
		return s.pinnedFile(ctx, record, ref)
	}
	if openErr := s.attachOpenItems(ctx, req.Msg, record); openErr != nil {
		return nil, openErr
	}
	return connect.NewResponse(&v1.DeliveryGetResponse{Record: record}), nil
}

// A live progress read ends with the before and candidate receipts of each Requirement. It gives no
// verdict on delivered behavior and has no historical snapshot semantics.
func (s *deliveryService) progress(
	ctx context.Context, q *v1.DeliveryGetRequest,
) (*connect.Response[v1.DeliveryGetResponse], error) {
	if q.Change == "" || q.Contract != "" || q.Design != "" || q.Version != 0 || q.Plan != 0 ||
		q.Requirement != "" || q.Snapshot != "" || q.Reference != nil {
		return nil, refuseEpic(connect.CodeInvalidArgument, "live progress needs a Change id alone")
	}
	p, err := s.store.LiveDeliveryProgress(ctx, q.Change, time.Now())
	if err != nil {
		return nil, deliveryError(err)
	}
	if p.Contract == "" {
		return nil, deliveryError(store.ErrNoContract)
	}
	return connect.NewResponse(&v1.DeliveryGetResponse{Progress: append(p.Lines(), p.LedgerLines()...)}), nil
}

// Only read a pinned file from the selected agreement version on its host.
// Apply the same inline byte ceiling as supplied evidence before fetching the blob.
func (s *deliveryService) pinnedFile(
	ctx context.Context,
	record *v1.DeliveryRecord,
	ref *v1.DeliveryGetRequest_Reference,
) (*connect.Response[v1.DeliveryGetResponse], error) {
	if ref.GetBlueprint() == "" || ref.Index == nil {
		return nil, refuseEpic(connect.CodeInvalidArgument, "give a Blueprint id and zero-based reference index")
	}
	if s.contracts == nil || s.contracts.contracts == nil {
		return nil, refuseEpic(connect.CodeUnavailable, deliveryUnavailable)
	}
	var agreement enginev1.EpicContract
	if err := protojson.Unmarshal([]byte(record.GetBody()), &agreement); err != nil {
		return nil, deliveryError(err)
	}
	host, err := s.contracts.controllerHost()
	if err != nil {
		return nil, deliveryError(err)
	}
	data, err := blueprint.ReadReference(
		ctx,
		host,
		&agreement,
		ref.GetBlueprint(),
		int(ref.GetIndex()),
		evidenceMaxKeptBytes,
	)
	if err != nil {
		return nil, refuseEpic(connect.CodeFailedPrecondition, err.Error())
	}
	if data == nil {
		data = []byte{}
	}
	return connect.NewResponse(&v1.DeliveryGetResponse{Reference: data}), nil
}

// attachOpenItems uses the acceptance check's stage data only on live reads before Begin.
func (s *deliveryService) attachOpenItems(
	ctx context.Context,
	key *v1.DeliveryGetRequest,
	record *v1.DeliveryRecord,
) error {
	if key.GetSnapshot() != "" || key.GetVersion() != 0 || key.GetPlan() != 0 || record.GetAcceptedPlan() != 0 {
		return nil
	}
	if s.contracts == nil || s.contracts.contracts == nil || s.contracts.contracts.AcceptOpenItems == nil {
		return nil
	}
	items, err := s.contracts.contracts.AcceptOpenItems(ctx, record.GetContract())
	if err != nil {
		return acceptCheckError(err)
	}
	record.OpenItems = epicMap(items, func(item store.ContractLeft) *v1.ContractLeft {
		return &v1.ContractLeft{Kind: item.Kind, Ref: item.Ref, Text: item.Text}
	})
	return nil
}

func (s *deliveryService) Decide(
	ctx context.Context, req *connect.Request[v1.DeliveryDecideRequest],
) (*connect.Response[v1.DeliveryDecideResponse], error) {
	if s.store == nil || s.contracts.contracts == nil {
		return nil, refuseEpic(connect.CodeUnavailable, deliveryUnavailable)
	}
	msg := req.Msg
	if msg.GetCaller() != "" {
		return nil, refuseEpic(connect.CodePermissionDenied, "caller: identity comes from the session")
	}
	current, err := s.store.Delivery(ctx, &v1.DeliveryGetRequest{Contract: msg.GetContract()})
	if err != nil {
		return nil, deliveryError(err)
	}
	director, err := s.store.DesignConversation(ctx, current.GetDesign())
	if err != nil {
		return nil, deliveryError(err)
	}
	actor, session, err := s.authority(ctx, req.Header(), msg, director, current)
	if err != nil {
		return nil, err
	}
	if deliveryMoved(msg, current) {
		return nil, refuseEpic(
			connect.CodeAborted,
			"agreement, plan or outstanding question moved; read delivery again",
		)
	}
	if msg.GetAction() == deliveryAssess {
		return s.assess(ctx, msg, session, current)
	}
	if validationErr := s.validateAgreement(ctx, msg); validationErr != nil {
		return nil, validationErr
	}
	if pinErr := s.pinPlanBases(ctx, msg); pinErr != nil {
		return nil, pinErr
	}
	at := s.contracts.contracts.Now()
	rows, err := s.prepare(ctx, msg, current, director, at)
	if err != nil {
		return nil, err
	}
	if keepErr := s.keepDecision(ctx, msg, current, actor, session); keepErr != nil {
		return nil, keepErr
	}
	result, err := s.store.DecideDelivery(ctx, msg, actor, session, at, rows, s.contracts.acceptOpenOf)
	if err != nil {
		return nil, deliveryError(err)
	}
	if s.assessments != nil {
		s.assessments.Refresh()
	}
	return connect.NewResponse(&v1.DeliveryDecideResponse{Record: result}), nil
}

// Host Git may itself record work through the controller writer. Keep
// objects outside the decision transaction. The transaction rechecks the
// exact agreement, actor and message before it can authorize delivery.
func (s *deliveryService) keepDecision(
	ctx context.Context,
	msg *v1.DeliveryDecideRequest,
	current *v1.DeliveryRecord,
	actor, session string,
) error {
	if msg.GetAction() == deliveryBegin && current.GetAcceptedPlan() == 0 {
		if actor == store.StageMakerOwnerConversation {
			if err := s.store.CheckBlueprintBegin(ctx, current, msg, session); err != nil {
				return deliveryError(err)
			}
		} else if actor != store.MakerOwner {
			return nil
		}
		return s.keepReferences(ctx, current.GetBody())
	}
	if actor == store.MakerOwner {
		return s.keepRevision(ctx, msg, current)
	}
	return nil
}

// Only an authenticated owner can change the pins. An answer accepts the
// stored proposal verbatim. An ask, rejection or plan-only answer keeps nothing.
func (s *deliveryService) keepRevision(
	ctx context.Context, msg *v1.DeliveryDecideRequest, current *v1.DeliveryRecord,
) error {
	if current.GetAcceptedPlan() == 0 {
		return nil
	}
	if msg.GetAction() == "revise" && current.GetPendingSeq() == 0 {
		return s.keepReferences(ctx, msg.GetBody())
	}
	if msg.GetAction() == deliveryAccept && current.GetPendingSeq() != 0 &&
		msg.GetBody() == "" && msg.GetProposed() == nil {
		return s.keepReferences(ctx, current.GetPendingBody())
	}
	return nil
}

func (s *deliveryService) keepReferences(ctx context.Context, body string) error {
	if body == "" {
		return nil
	}
	var agreement enginev1.EpicContract
	if err := protojson.Unmarshal([]byte(body), &agreement); err != nil {
		return deliveryError(err)
	}
	if len(agreement.GetBlueprints()) == 0 {
		return nil
	}
	host, err := s.contracts.controllerHost()
	if err != nil {
		return epicStoreError(err)
	}
	if err = blueprint.KeepReferences(ctx, host, &agreement); err != nil {
		return refuseEpic(connect.CodeFailedPrecondition, err.Error())
	}
	return nil
}

func deliveryMoved(msg *v1.DeliveryDecideRequest, current *v1.DeliveryRecord) bool {
	return msg.GetVersion() != current.GetVersion() || msg.GetPlan() != current.GetPlan().GetRevision() ||
		msg.GetPendingSeq() != current.GetPendingSeq()
}

// pinPlanBases resolves each repository/ref pair once, before the Plan is stored for review.
// ID-only references inherit their saved pins. Check both supplied bases agree before rewriting either.
func (s *deliveryService) pinPlanBases(ctx context.Context, msg *v1.DeliveryDecideRequest) error {
	plan := msg.GetProposed()
	if plan == nil || ownerDecision(msg) {
		return nil
	}
	host, _, hostErr := s.epics.createEnv()
	if hostErr != nil {
		return hostErr
	}
	type revision struct{ repository, ref string }
	pins := make(map[revision]string)
	for _, change := range plan.GetChanges() {
		if change.GetSpecification() == "" {
			continue
		}
		spec, err := store.DeliverySpecification(change)
		if err != nil {
			return refuseEpic(connect.CodeInvalidArgument, fmt.Sprintf("change %s: %v", change.GetId(), err))
		}
		key := revision{change.GetRepository(), change.GetBase()}
		commit, ok := pins[key]
		if !ok {
			if err = checkEpicRepository(ctx, host, key.repository); err != nil {
				return refuseEpic(connect.CodeInvalidArgument, fmt.Sprintf("change %s: %v", change.GetId(), err))
			}
			commit, err = resolveEpicBase(ctx, host, spec)
			if err != nil {
				return refuseEpic(connect.CodeInvalidArgument, fmt.Sprintf("change %s: %v", change.GetId(), err))
			}
			pins[key] = commit
		}
		if commit == key.ref {
			continue
		}
		spec.Base = commit
		data, err := protojson.Marshal(spec)
		if err != nil {
			return epicStoreError(err)
		}
		change.Base, change.Specification = commit, string(data)
	}
	return nil
}

// A revised agreement passes the same checks as a proposal. Normalize before showing it to the owner, never
// on acceptance, when the pending body and plan are already fixed.
func (s *deliveryService) validateAgreement(ctx context.Context, msg *v1.DeliveryDecideRequest) error {
	if msg.GetBody() == "" || ownerDecision(msg) || msg.GetAction() == "reject" {
		return nil
	}
	body := new(enginev1.EpicContract)
	if err := protojson.Unmarshal([]byte(msg.GetBody()), body); err != nil {
		return refuseEpic(connect.CodeInvalidArgument, "body: "+err.Error())
	}
	checks := body.GetChecks()
	if err := s.contracts.checkContract(ctx, msg.GetContract(), body, nil); err != nil {
		return err
	}
	if checks != body.GetChecks() {
		data, err := protojson.Marshal(body)
		if err != nil {
			return epicStoreError(err)
		}
		msg.Body = string(data)
	}
	return nil
}

// Public owner actions require a verified serve connection. For conversational Begin,
// the store verifies the message under the writer lock before recording acceptance.
func (s *deliveryService) authority(
	ctx context.Context, header http.Header, msg *v1.DeliveryDecideRequest, director string, current *v1.DeliveryRecord,
) (string, string, error) {
	caller, named := epicCallerOf(header)
	denied := refuseEpic(
		connect.CodePermissionDenied,
		"use the design's working conversation or an authorized change step",
	)
	if !named {
		return s.publicAuthority(ctx, header, msg)
	}
	conversationBegin := conversationApproval(msg)
	if (!conversationBegin && (ownerDecision(msg) || msg.GetQuote() != "")) ||
		header.Get(protocol.HeaderOwnerLogin) != "" {
		return "", "", refuseEpic(
			connect.CodePermissionDenied,
			"the owner must decide through the authenticated public API",
		)
	}
	session, found, err := s.store.CallerSession(ctx, caller)
	if err != nil {
		return "", "", epicStoreError(err)
	}
	if !found {
		return "", "", denied
	}
	if conversationBegin && session != director {
		return "", "", denied
	}
	if session == director {
		actor, directorErr := s.directorAuthority(ctx, session, msg, current)
		if conversationBegin && directorErr == nil {
			actor = store.StageMakerOwnerConversation
		}
		return actor, session, directorErr
	}
	if isDeliveryJudgment(msg.GetAction()) {
		return "", "", refuseEpic(connect.CodePermissionDenied,
			"only the Design's working Director can judge or assess delivery")
	}
	if roleErr := s.store.CheckDeliveryOrchestrator(ctx, session, current); roleErr != nil {
		return "", "", deliveryError(roleErr)
	}
	return deliveryOrchestrator, session, nil
}

func (s *deliveryService) publicAuthority(
	ctx context.Context,
	header http.Header,
	msg *v1.DeliveryDecideRequest,
) (string, string, error) {
	if isDeliveryJudgment(msg.GetAction()) {
		return "", "", refuseEpic(connect.CodePermissionDenied,
			"only the Design's working Director can judge or assess delivery")
	}
	if err := s.verifyOwner(ctx, header); err != nil {
		return "", "", err
	}
	return store.MakerOwner, "", nil
}

func conversationApproval(msg *v1.DeliveryDecideRequest) bool {
	return msg.GetAction() == deliveryBegin && msg.GetQuote() != "" && len(msg.GetAccepting()) == 0
}

func (s *deliveryService) verifyOwner(ctx context.Context, header http.Header) error {
	denied := refuseEpic(connect.CodePermissionDenied, "use the authenticated public API with a registered device")
	trusted, ok := ctx.Value(publicPeerKey{}).(bool)
	login, id := header.Get(protocol.HeaderOwnerLogin), header.Get(clientinbox.HeaderDevice)
	if !ok || !trusted || login == "" || id == "" {
		return denied
	}
	for _, key := range []string{protocol.HeaderSession, protocol.HeaderTmux, protocol.HeaderTmuxPane} {
		if header.Values(key) != nil {
			return denied
		}
	}
	device, err := s.store.Device(ctx, id)
	if errors.Is(err, store.ErrDeviceNotFound) {
		return denied
	}
	if err != nil {
		return epicStoreError(err)
	}
	if device.User != login {
		return denied
	}
	return nil
}

func ownerDecision(msg *v1.DeliveryDecideRequest) bool {
	return msg.GetAction() == deliveryBegin || (msg.GetPendingSeq() != 0 &&
		(msg.GetAction() == deliveryAccept || msg.GetAction() == "reject"))
}

func (s *deliveryService) directorAuthority(
	ctx context.Context, session string, msg *v1.DeliveryDecideRequest, current *v1.DeliveryRecord,
) (string, error) {
	maker, err := s.store.CallerMaker(ctx, store.EpicCaller{Session: session})
	if err != nil {
		return "", epicStoreError(err)
	}
	if maker.By != store.MakerConversation {
		return "", refuseEpic(connect.CodePermissionDenied, "only a conversation can act as the design's Director")
	}
	if isDeliveryJudgment(msg.GetAction()) {
		if current.GetAcceptedPlan() == 0 {
			return "", refuseEpic(connect.CodePermissionDenied, "the Director judges the delivered work after begin")
		}
		return msg.GetAction(), nil
	}
	return "director", nil
}

// Only the stored plan can begin, and only the stored question can be accepted. A replacement plan needs
// preparation for additions alone: existing executions keep their pinned workflows, checkouts and proof.
func (s *deliveryService) prepare(
	ctx context.Context, msg *v1.DeliveryDecideRequest, current *v1.DeliveryRecord, director string, at time.Time,
) ([]store.ChangeRow, error) {
	var plan *v1.DeliveryPlan
	if current.State == store.DeliveryPreparing || current.State == store.DeliveryPreparationFailed {
		return nil, nil
	}
	switch msg.GetAction() {
	case deliveryBegin:
		return nil, nil
	case deliveryAccept:
		plan = current.GetPendingPlan()
		if current.GetPendingSeq() == 0 {
			plan = msg.GetProposed()
		}
	case "plan", "revise":
		if current.GetAcceptedPlan() != 0 {
			plan = msg.GetProposed()
		}
	}
	if plan == nil {
		return nil, nil
	}
	return s.prepareAdditions(ctx, plan, current, director, at)
}

func (s *deliveryService) prepareAdditions(
	ctx context.Context, plan *v1.DeliveryPlan, current *v1.DeliveryRecord, director string, at time.Time,
) ([]store.ChangeRow, error) {
	started := make(map[string]bool)
	if current.GetAcceptedPlan() != 0 {
		for _, change := range current.GetPlan().GetChanges() {
			started[change.GetId()] = true
		}
	}
	var rows []store.ChangeRow
	for _, change := range plan.GetChanges() {
		if started[change.GetId()] {
			continue
		}
		row, err := s.prepareChange(ctx, change, at)
		if err != nil {
			return nil, fmt.Errorf("change %s: %w", change.GetId(), err)
		}
		row.Steerer = director
		rows = append(rows, row)
	}
	if len(rows) > 0 {
		_, found, err := s.store.CallerSession(ctx, store.EpicCaller{Session: director})
		if err != nil {
			return nil, epicStoreError(err)
		}
		if !found {
			return nil, refuseEpic(
				connect.CodeFailedPrecondition,
				"continue the design to restore its working conversation before starting changes",
			)
		}
	}
	return rows, nil
}

func (s *deliveryService) prepareChange(
	ctx context.Context,
	change *v1.DeliveryChange,
	at time.Time,
) (store.ChangeRow, error) {
	spec, err := store.DeliverySpecification(change)
	if err != nil {
		return store.ChangeRow{}, refuseEpic(connect.CodeInvalidArgument, err.Error())
	}
	spec.Checks = contracttext.WithQualityBar(spec.GetChecks())
	site, err := s.epics.createPlace(change.GetHost())
	if err != nil {
		return store.ChangeRow{}, err
	}
	row, err := s.epics.prepareExecution(ctx, site, spec, nil, change.GetWorkflow(), at)
	if err != nil {
		return store.ChangeRow{}, err
	}
	if candidate := spec.GetAssignment().GetCandidate(); candidate != "" {
		resolved, resolveErr := stepGitResolve(ctx, site.host, row.Repository, candidate)
		if resolveErr != nil || resolved != candidate || resolved == row.Base {
			return store.ChangeRow{}, refuseEpic(
				connect.CodeInvalidArgument,
				"assignment.candidate must name a different, available full commit",
			)
		}
		base, baseErr := stepGit(ctx, site.host, row.Repository, "merge-base", row.Base, resolved)
		if baseErr != nil || base != row.Base {
			return store.ChangeRow{}, refuseEpic(
				connect.CodeInvalidArgument,
				"assignment.candidate must descend from the accepted base",
			)
		}
	}
	if s.epics.stages == nil {
		return store.ChangeRow{}, refuseEpic(connect.CodeFailedPrecondition, "delivery proof service unavailable")
	}
	if err = s.epics.stages.CheckDeliveryPolicy(row); err != nil {
		return store.ChangeRow{}, refuseEpic(connect.CodeInvalidArgument, err.Error())
	}
	if row.Base != change.GetBase() {
		return store.ChangeRow{}, refuseEpic(
			connect.CodeInvalidArgument,
			"base: give the full commit to pin in the plan",
		)
	}
	return row, nil
}

func deliveryError(err error) error {
	var working *store.WorkingConversationError
	var stageRefusal *connect.Error
	switch {
	case errors.As(err, &stageRefusal):
		return err
	case errors.Is(err, store.ErrNoContract), errors.Is(err, store.ErrNoDesign), errors.Is(err, store.ErrNoEpic):
		return refuseEpic(connect.CodeNotFound, err.Error())
	case errors.Is(err, store.ErrDeliveryAuthority):
		return refuseEpic(connect.CodePermissionDenied, err.Error())
	case errors.As(err, &working):
		return workingRefusal(working)
	case errors.Is(err, store.ErrContractVersion):
		return refuseEpic(connect.CodeAborted, err.Error())
	case errors.Is(err, store.ErrEpicExists), errors.Is(err, store.ErrContractExists):
		return refuseEpic(connect.CodeAlreadyExists, err.Error())
	case errors.Is(err, store.ErrOpenDecisions), errors.Is(err, store.ErrContractState):
		return refuseEpic(connect.CodeFailedPrecondition, err.Error())
	default:
		return refuseEpic(connect.CodeInvalidArgument, err.Error())
	}
}

func isDeliveryJudgment(action string) bool {
	return action == deliveryJudge || action == deliveryAssess
}
