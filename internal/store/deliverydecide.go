package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

const (
	deliveryPropose    = "plan"
	deliveryRetryStart = "retry_start"
	deliveryBegin      = "begin"
	deliveryRevise     = "revise"
	deliveryAsk        = "ask"
	deliveryAccept     = "accept"
	deliveryReject     = "reject"
	deliveryJudge      = "judge"
)

// DecideDelivery compares the reviewed versions under the write lock. Agreement,
// plan, executions, attribution and notification commit together or not at all.
func (s *Store) DecideDelivery(
	ctx context.Context,
	req *v1.DeliveryDecideRequest,
	actor, session string,
	at time.Time,
	rows []ChangeRow,
	checkStage func(context.Context, string, []string) (AcceptedOpen, error),
) (*v1.DeliveryRecord, error) {
	if err := validateDeliveryActor(req, actor, session); err != nil {
		return nil, err
	}
	if len(req.GetAccepting()) != 0 && (actor != MakerOwner || req.GetAction() != deliveryBegin) {
		return nil, errors.New("only the owner may accept open stage items at begin")
	}
	decision := proto.CloneOf(req)
	key := &v1.DeliveryGetRequest{Contract: req.GetContract()}
	var result *v1.DeliveryRecord
	err := s.writeDB(ctx, func(db sqlcgen.DBTX) error {
		current, readErr := readDelivery(ctx, db, key)
		if readErr != nil {
			return readErr
		}
		if err := authorizeDeliveryDecision(ctx, db, decision, current, actor, session, rows); err != nil {
			return err
		}
		if applyErr := applyDeliveryAgreement(
			ctx,
			db,
			decision,
			current,
			actor,
			session,
			at,
			checkStage,
		); applyErr != nil {
			return applyErr
		}
		plan, planErr := applyDeliveryPlan(ctx, db, decision, current, at, rows)
		if planErr != nil {
			return planErr
		}
		if writeErr := appendDeliveryDecision(ctx, db, decision, plan, actor, session, at); writeErr != nil {
			return writeErr
		}
		result, readErr = readDelivery(ctx, db, key)
		if readErr != nil {
			return readErr
		}
		return notifyDeliveryDecision(ctx, db, result, at)
	})
	if err != nil {
		return nil, err
	}
	if result.State == DeliveryPreparing {
		select {
		case s.deliveryWake <- struct{}{}:
		default:
		}
	}
	return result, nil
}

func authorizeDeliveryDecision(
	ctx context.Context,
	db sqlcgen.DBTX,
	decision *v1.DeliveryDecideRequest,
	current *v1.DeliveryRecord,
	actor, session string,
	rows []ChangeRow,
) error {
	if checkErr := checkDeliveryDecision(decision, current); checkErr != nil {
		return checkErr
	}
	if authErr := checkDeliveryAuthority(ctx, db, current, actor, session, rows); authErr != nil {
		return authErr
	}
	if err := checkBlueprintRevision(ctx, db, current, decision, actor); err != nil {
		return err
	}
	if actor == StageMakerOwnerConversation {
		if err := checkBeginMessage(ctx, db, current, decision, session); err != nil {
			return err
		}
	}
	return nil
}

func validateDeliveryActor(req *v1.DeliveryDecideRequest, actor, session string) error {
	if strings.TrimSpace(req.GetContract()) == "" || strings.TrimSpace(req.GetReason()) == "" {
		return errors.New("name a contract and explain the decision")
	}
	if actor == MakerOwner && session != "" {
		return fmt.Errorf("a session cannot act as the owner: %w", ErrDeliveryAuthority)
	}
	if actor != MakerOwner && strings.TrimSpace(session) == "" {
		return errors.New("identify the session responsible for this decision")
	}
	if actor == StageMakerOwnerConversation && req.GetAction() == deliveryBegin {
		return nil
	}
	if req.GetQuote() != "" && actor != MakerOwner {
		return errors.New("record an owner quote only with an owner decision")
	}
	return requireDeliveryRole(req.GetAction(), actor, req.GetPendingSeq() != 0)
}

func requireDeliveryRole(action, actor string, pending bool) error {
	delegated := actor == "director" || actor == "orchestrator"
	switch action {
	case deliveryBegin:
		if actor != MakerOwner {
			return errors.New("the owner must accept the initial agreement and plan")
		}
	case deliveryAccept, deliveryReject:
		return requireAnswerRole(actor, pending, delegated)
	case deliveryRetryStart:
		if actor != "director" {
			return ErrDeliveryAuthority
		}
	case deliveryPropose, deliveryRevise, deliveryAsk:
		if actor != MakerOwner && !delegated {
			return errors.New("only the owner, Director or Orchestrator may change the delivery plan")
		}
	case deliveryJudge:
		if actor != deliveryJudge {
			return errors.New("only the delivery judge may record verdicts")
		}
	default:
		return fmt.Errorf("unknown delivery decision %q", action)
	}
	return nil
}

func requireAnswerRole(actor string, pending, delegated bool) error {
	if pending && actor != MakerOwner {
		return errors.New("only the owner may answer a pending question")
	}
	if !pending && !delegated {
		return errors.New("no pending owner question; a delegated decision requires the Director or Orchestrator")
	}
	return nil
}

func checkDeliveryDecision(req *v1.DeliveryDecideRequest, current *v1.DeliveryRecord) error {
	if req.GetVersion() != current.GetVersion() || req.GetPlan() != current.GetPlan().GetRevision() ||
		req.GetPendingSeq() != current.GetPendingSeq() {
		return fmt.Errorf(
			"read contract %s again: now version %d, plan %d, pending %d: %w",
			current.GetContract(),
			current.GetVersion(),
			current.GetPlan().GetRevision(),
			current.GetPendingSeq(),
			ErrContractVersion,
		)
	}
	if req.GetAction() != deliveryJudge && len(req.GetVerdicts()) != 0 {
		return errors.New("provide proof verdicts only when judging delivery")
	}
	if req.GetSnapshot() != "" && req.GetAction() != deliveryJudge && req.GetAction() != deliveryAsk {
		return errors.New("provide a snapshot only when judging delivery or requesting owner judgment")
	}
	if err := checkPreparationAction(req, current); err != nil {
		return err
	}
	if current.GetPendingSeq() != 0 {
		return settleDeliveryQuestion(req, current)
	}
	if req.GetAction() == deliveryAsk && req.GetSnapshot() != "" {
		return askBlueprintJudgment(req, current)
	}
	return checkDeliveryAction(req, current)
}

func checkPreparationAction(req *v1.DeliveryDecideRequest, current *v1.DeliveryRecord) error {
	if req.GetAction() == deliveryRetryStart &&
		(current.State != DeliveryPreparationFailed || req.GetProposed() != nil || req.GetBody() != "") {
		return errors.New("retry_start requires a failed preparation and no edits")
	}
	if (current.State == DeliveryPreparing || current.State == DeliveryPreparationFailed) &&
		req.GetAction() != deliveryPropose &&
		req.GetAction() != deliveryRetryStart {
		return errors.New("preparation outstanding: retry a failed start or replace the plan")
	}
	return nil
}

func settleDeliveryQuestion(req *v1.DeliveryDecideRequest, current *v1.DeliveryRecord) error {
	if req.GetProposed() != nil || req.GetBody() != "" {
		return errors.New("answer the pending proposal as shown; do not substitute new text or a plan")
	}
	switch req.GetAction() {
	case deliveryAccept:
		req.Body = current.GetPendingBody()
		if current.GetPendingPlan() != nil {
			req.Proposed = proto.CloneOf(current.GetPendingPlan())
		}
	case deliveryReject:
	default:
		return fmt.Errorf("answer pending decision %d with accept or reject first", current.GetPendingSeq())
	}
	return answerBlueprintJudgment(req, current)
}

func checkDeliveryAction(req *v1.DeliveryDecideRequest, current *v1.DeliveryRecord) error {
	if err := checkDeliveryInputs(req); err != nil {
		return err
	}
	begun := current.GetAcceptedPlan() != 0
	switch req.GetAction() {
	case deliveryBegin:
		if begun || current.GetPlan() == nil {
			return errors.New("begin requires an unstarted agreement with a proposed plan")
		}
		_, err := reviewedBlueprints(current)
		return err
	case deliveryRevise, deliveryAsk, deliveryJudge, deliveryAccept, deliveryReject:
		if !begun {
			return errors.New("begin work with owner acceptance before revising or judging delivery")
		}
		// A text-only revision reuses the graph only if its projection still
		// covers the new agreement exactly. No body or graph on an ask means
		// the owner is deciding a threat to the existing scope.
		if req.GetAction() != deliveryReject && req.GetBody() != "" && req.GetProposed() == nil {
			req.Proposed = proto.CloneOf(current.GetPlan())
			req.Proposed.Reason = req.GetReason()
		}
	}
	return nil
}

func checkDeliveryInputs(req *v1.DeliveryDecideRequest) error {
	switch req.GetAction() {
	case deliveryPropose:
		if req.GetBody() != "" {
			return errors.New("use revise to change the agreement")
		}
	case deliveryRevise:
		if req.GetBody() == "" {
			return errors.New("supply a revised agreement body, or use plan to change execution alone")
		}
	case deliveryBegin, deliveryJudge:
		if req.GetBody() != "" || req.GetProposed() != nil {
			return errors.New("begin and judge use only the plan and agreement already shown")
		}
	}
	return nil
}

func applyDeliveryPlan(
	ctx context.Context,
	db sqlcgen.DBTX,
	req *v1.DeliveryDecideRequest,
	current *v1.DeliveryRecord,
	at time.Time,
	rows []ChangeRow,
) (*v1.DeliveryPlan, error) {
	plan := current.GetPlan()
	switch req.GetAction() {
	case deliveryJudge:
		return plan, judgeDelivery(ctx, db, req, current, at)
	case deliveryRetryStart:
		return plan, queueDeliveryStart(ctx, db, current.Contract, at)
	case deliveryBegin:
		if rows == nil {
			return plan, queueDeliveryStart(ctx, db, current.Contract, at)
		}
		return plan, startDeliveryChanges(ctx, db, current, plan, rows, at)
	case deliveryReject:
		return plan, nil
	case deliveryAccept, deliveryAsk:
		if req.GetProposed() == nil {
			return plan, nil // Record the question or endorsement without creating a revision.
		}
	}
	return applyProposedPlan(ctx, db, req, current, at, rows)
}

func applyProposedPlan(
	ctx context.Context,
	db sqlcgen.DBTX,
	req *v1.DeliveryDecideRequest,
	current *v1.DeliveryRecord,
	at time.Time,
	rows []ChangeRow,
) (*v1.DeliveryPlan, error) {
	// A pending proposal has not reserved new ids. Check that no other
	// agreement has claimed one in the meantime before starting any work.
	if err := prepareDeliveryPlan(ctx, db, req, current); err != nil {
		return nil, err
	}
	if req.GetAction() == deliveryAsk {
		return current.GetPlan(), nil
	}
	plan := req.GetProposed()
	if current.GetPendingSeq() != 0 && !proto.Equal(plan, current.GetPendingPlan()) {
		return nil, errors.New("pending plan identity changed; reject it and request a fresh proposal")
	}
	if current.State == DeliveryPreparing || current.State == DeliveryPreparationFailed {
		if err := queueDeliveryStart(ctx, db, current.Contract, at); err != nil {
			return nil, err
		}
	} else if current.GetAcceptedPlan() != 0 {
		if err := startDeliveryChanges(ctx, db, current, plan, rows, at); err != nil {
			return nil, err
		}
	}
	if err := appendDeliveryPlan(ctx, db, current, plan); err != nil {
		return nil, err
	}
	return plan, nil
}

func appendDeliveryPlan(ctx context.Context, db sqlcgen.DBTX, current *v1.DeliveryRecord, plan *v1.DeliveryPlan) error {
	contract := current.GetContract()
	if current.GetPlan() == nil {
		parent, err := deliveryDesignContract(ctx, db, current.GetDesign())
		if err != nil {
			return err
		}
		if parent != contract {
			return fmt.Errorf("design %s already has an agreement: %s", current.GetDesign(), parent)
		}
		if _, err = db.ExecContext(
			ctx,
			`INSERT INTO delivery_agreements (design,contract) VALUES ($1,$2) ON CONFLICT(design) DO NOTHING`,
			current.GetDesign(),
			contract,
		); err != nil {
			return fmt.Errorf("bind delivery agreement: %w", err)
		}
	}
	raw, err := protojson.Marshal(plan)
	if err != nil {
		return fmt.Errorf("encode delivery plan: %w", err)
	}
	_, err = db.ExecContext(
		ctx,
		`INSERT INTO delivery_plans (contract,revision,version,body) VALUES ($1,$2,$3,$4)`,
		contract,
		plan.Revision,
		plan.Version,
		string(raw),
	)
	if err != nil {
		return fmt.Errorf("append delivery plan: %w", err)
	}
	for _, change := range plan.GetChanges() {
		_, err = db.ExecContext(ctx, `INSERT INTO delivery_changes
			(change_id,contract,revision,version,number,colour_index,authorized_version,authorized_plan)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8)`, change.Id, contract, plan.Revision, plan.Version, change.Number, change.ColourIndex, change.AuthorizedVersion, change.AuthorizedPlan)
		if err != nil {
			return fmt.Errorf("record plan membership of %s: %w", change.Id, err)
		}
	}
	if plan.Revision == 1 {
		return bindBlueprintPins(ctx, db, current, plan)
	}
	return nil
}

func appendDeliveryDecision(
	ctx context.Context,
	db sqlcgen.DBTX,
	req *v1.DeliveryDecideRequest,
	plan *v1.DeliveryPlan,
	actor, session string,
	at time.Time,
) error {
	var proposal, body string
	if req.GetAction() == deliveryAsk || req.GetAction() == deliveryReject {
		body = req.GetBody()
		if req.GetProposed() != nil {
			raw, err := protojson.Marshal(req.GetProposed())
			if err != nil {
				return fmt.Errorf("encode proposed plan: %w", err)
			}
			proposal = string(raw)
		}
	}
	const insert = `INSERT INTO delivery_decisions
		(contract,seq,action,version,plan,actor,session,at,reason,quote,pending_body,pending_plan,snapshot)
		SELECT $1,COALESCE(MAX(seq),0)+1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12
		FROM delivery_decisions WHERE contract=$1`
	_, err := db.ExecContext(withEpicEvent(ctx), insert, req.GetContract(), req.GetAction(),
		plan.GetVersion(), plan.GetRevision(), actor, session, at.Unix(), req.GetReason(), req.GetQuote(),
		body, proposal, req.GetSnapshot())
	if err != nil {
		return fmt.Errorf("record delivery decision: %w", err)
	}
	return nil
}
