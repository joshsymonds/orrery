package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"google.golang.org/protobuf/encoding/protojson"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

const (
	deliveryRunning  = "active"
	deliveryAwaiting = "awaiting_owner"
)

// Delivery reads a single snapshot, including the canonical agreement and its
// proof. A Change removed from the current graph still identifies its parent.
func (s *Store) Delivery(ctx context.Context, req *v1.DeliveryGetRequest) (*v1.DeliveryRecord, error) {
	tx, err := s.read.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, fmt.Errorf("begin delivery read: %w", err)
	}
	record, err := readDelivery(ctx, proofReader{tx, s.proofReads.history}, req)
	if err != nil {
		return nil, errors.Join(err, tx.Rollback())
	}
	if err = tx.Commit(); err != nil {
		return nil, fmt.Errorf("end delivery read: %w", err)
	}
	return record, nil
}

func readDelivery(ctx context.Context, db sqlcgen.DBTX, req *v1.DeliveryGetRequest) (*v1.DeliveryRecord, error) {
	id, err := deliveryRoot(ctx, db, req)
	if err != nil {
		return nil, err
	}
	if req.GetSnapshot() != "" {
		return frozenJudgment(ctx, db, id, req)
	}
	record, err := readDeliveryAgreement(ctx, db, req, id)
	if err != nil {
		return nil, err
	}
	if proofErr := loadDeliveryEvidence(ctx, db, record); proofErr != nil {
		return nil, proofErr
	}
	if key := req.GetRequirement(); key != "" {
		for _, requirement := range record.GetRequirements() {
			if requirement.GetId() == key {
				record.Requirements = []*v1.DeliveryRequirement{requirement}
				return record, nil
			}
		}
		return nil, fmt.Errorf("contract %s version %d has no requirement %s", id, record.Version, key)
	}
	return record, nil
}

func readDeliveryAgreement(
	ctx context.Context,
	db sqlcgen.DBTX,
	req *v1.DeliveryGetRequest,
	id string,
) (*v1.DeliveryRecord, error) {
	queries := sqlcgen.New(db)
	listing, err := readContractListing(ctx, queries, id)
	if err != nil {
		return nil, err
	}
	design, err := contractDesignOf(ctx, queries, id)
	if err != nil {
		return nil, err
	}
	record := &v1.DeliveryRecord{
		Contract: id,
		Design:   designOrID(design, id),
		Version:  listing.Version,
		State:    ContractProposed,
	}
	if req.GetVersion() != 0 {
		record.Version = req.GetVersion()
	}
	if planErr := readDeliveryPlan(ctx, db, req, record); planErr != nil {
		return nil, planErr
	}
	if bodyErr := readDeliveryBody(ctx, queries, record); bodyErr != nil {
		return nil, bodyErr
	}
	if decisionsErr := readDeliveryDecisions(ctx, db, record); decisionsErr != nil {
		return nil, decisionsErr
	}
	if startErr := readDeliveryStart(ctx, db, record); startErr != nil {
		return nil, startErr
	}
	return record, nil
}

func deliveryRoot(ctx context.Context, db sqlcgen.DBTX, req *v1.DeliveryGetRequest) (string, error) {
	var roots int
	for _, key := range []string{req.GetContract(), req.GetDesign(), req.GetChange()} {
		if key != "" {
			roots++
		}
	}
	if roots != 1 || req.GetVersion() < 0 || req.GetPlan() < 0 {
		return "", errors.New("name exactly one design, contract or change and nonnegative versions")
	}
	if req.GetContract() != "" {
		return req.GetContract(), nil
	}
	if req.GetDesign() != "" {
		return deliveryDesignContract(ctx, db, req.GetDesign())
	}
	// Before Plans existed the execution of an agreement used its exact id.
	var id string
	err := db.QueryRowContext(ctx, `SELECT contract FROM delivery_changes WHERE change_id=$1
		UNION ALL SELECT contracts.id FROM contracts JOIN epics ON epics.id=contracts.id WHERE contracts.id=$2 LIMIT 1`, req.GetChange(), req.GetChange()).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("change %s has no parent: %w", req.GetChange(), ErrNoContract)
	}
	if err != nil {
		return "", fmt.Errorf("read parent of change %s: %w", req.GetChange(), err)
	}
	return id, nil
}

func deliveryDesignContract(ctx context.Context, db sqlcgen.DBTX, design string) (string, error) {
	var bound string
	err := db.QueryRowContext(ctx, `SELECT contract FROM delivery_agreements WHERE design=$1`, design).Scan(&bound)
	if err == nil {
		return bound, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("read agreement of design %s: %w", design, err)
	}
	queries := sqlcgen.New(db)
	members, err := queries.ListDesignContracts(ctx, design)
	if err != nil {
		return "", fmt.Errorf("read contracts of design %s: %w", design, err)
	}
	if len(members) == 0 {
		lone, loneErr := queries.GetLoneContract(ctx, design)
		if errors.Is(loneErr, sql.ErrNoRows) {
			return "", fmt.Errorf("design %s has no agreement: %w", design, ErrNoContract)
		}
		if loneErr != nil {
			return "", fmt.Errorf("read standalone agreement: %w", loneErr)
		}
		return lone.ID, nil
	}
	if len(members) == 1 {
		return members[0].Contract, nil
	}
	ids := make([]string, len(members))
	for i, member := range members {
		ids[i] = member.Contract
	}
	return "", fmt.Errorf(
		"design %s has multiple historical agreements; name a contract: %s",
		design,
		strings.Join(ids, ", "),
	)
}

// A Plan pins an exact agreement. An agreement edited before work begins has
// no applicable Plan until a new one is proposed against that version.
func readDeliveryPlan(
	ctx context.Context,
	db sqlcgen.DBTX,
	req *v1.DeliveryGetRequest,
	record *v1.DeliveryRecord,
) error {
	var row *sql.Row
	if req.GetPlan() != 0 {
		row = db.QueryRowContext(
			ctx,
			`SELECT body FROM delivery_plans WHERE contract=$1 AND revision=$2`,
			record.Contract,
			req.GetPlan(),
		)
	} else {
		row = db.QueryRowContext(
			ctx,
			`SELECT body FROM delivery_plans WHERE contract=$1 AND version=$2 ORDER BY revision DESC LIMIT 1`,
			record.Contract,
			record.Version,
		)
	}
	var raw string
	err := row.Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		if req.GetPlan() == 0 {
			return nil
		}
		return fmt.Errorf("contract %s has no plan %d: %w", record.Contract, req.GetPlan(), ErrContractVersion)
	}
	if err != nil {
		return fmt.Errorf("read plan of contract %s: %w", record.Contract, err)
	}
	plan := new(v1.DeliveryPlan)
	if err = protojson.Unmarshal([]byte(raw), plan); err != nil {
		return fmt.Errorf("decode plan of contract %s: %w", record.Contract, err)
	}
	if req.GetVersion() != 0 && plan.GetVersion() != req.GetVersion() {
		return fmt.Errorf("plan %d belongs to version %d; read plan %d and agreement version %d separately: %w",
			plan.GetRevision(), plan.GetVersion(), plan.GetRevision(), req.GetVersion(), ErrContractVersion)
	}
	record.Plan, record.Version = plan, plan.GetVersion()
	return nil
}

// DeliveryClaim reads one immutable agreement version for an already
// authorized stage. Change-local text may describe only a contribution.
// The caller rechecks current authority when applying the result.
func (s *Store) DeliveryClaim(ctx context.Context, contract string, version int64, id string) (string, error) {
	record := &v1.DeliveryRecord{Contract: contract, Version: version}
	if err := readDeliveryBody(ctx, sqlcgen.New(s.read), record); err != nil {
		return "", err
	}
	for _, req := range record.Requirements {
		if req.Id == id {
			return req.Claim, nil
		}
	}
	return "", fmt.Errorf("contract %s version %d has no requirement %s", contract, version, id)
}

func readDeliveryBody(ctx context.Context, queries *sqlcgen.Queries, record *v1.DeliveryRecord) error {
	version, err := queries.GetContractVersion(
		ctx,
		sqlcgen.GetContractVersionParams{Contract: record.Contract, Version: record.Version},
	)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("contract %s has no version %d: %w", record.Contract, record.Version, ErrContractVersion)
	}
	if err != nil {
		return fmt.Errorf("read delivery agreement: %w", err)
	}
	body, err := decodeEpicContract(version.Body)
	if err != nil {
		return err
	}
	record.Body, record.Title, record.Intent = version.Body, version.Title, body.GetIntent()
	indexed := make(map[string]*v1.DeliveryRequirement)
	for _, row := range body.GetRequirements() {
		requirement := &v1.DeliveryRequirement{
			Id:         row.GetId(),
			Claim:      row.GetText(),
			Conclusion: row.GetItem().GetConclusion(),
		}
		if requirement.Conclusion == "" {
			requirement.Conclusion = row.GetEvidence()
		}
		indexed[row.GetId()] = requirement
		record.Requirements = append(record.Requirements, requirement)
	}
	for _, change := range record.GetPlan().GetChanges() {
		for _, id := range change.GetOwns() {
			if requirement := indexed[id]; requirement != nil {
				requirement.Owner = change.GetId()
			}
		}
		for _, id := range change.GetContributes() {
			if requirement := indexed[id]; requirement != nil {
				requirement.Contributors = append(requirement.Contributors, change.GetId())
			}
		}
	}
	return nil
}

// Only a decision that advanced the agreement gets the corresponding row
// changes. For example, accepting a new Plan at the same version must not
// attribute the last autonomous revision to the owner.
const deliveryDecisionQuery = `SELECT d.seq, d.action, d.version, d.plan, d.actor, d.session, d.at, d.reason,
	d.quote, d.snapshot, COALESCE(v.changed_rows, '')
	FROM delivery_decisions AS d
	LEFT JOIN delivery_decisions AS prev ON prev.contract=d.contract AND prev.seq=d.seq-1
	LEFT JOIN contract_versions AS v ON v.contract=d.contract AND v.version=d.version
		AND d.action IN ($1,$2) AND prev.version<>d.version
	WHERE d.contract=$3 AND d.version<=$4 AND ($5=0 OR d.plan<=$6) ORDER BY d.seq`

// readDeliveryDecisionRows restores the immutable decision prefix without
// consulting today's state, owner baseline or outstanding questions. A frozen
// judgment ends at its own decision, including it but no later evidence.
func readDeliveryDecisionRows(ctx context.Context, db sqlcgen.DBTX, record *v1.DeliveryRecord) (seq int64, err error) {
	plan := record.GetPlan().GetRevision()
	rows, err := db.QueryContext(
		ctx,
		deliveryDecisionQuery,
		deliveryRevise,
		deliveryAccept,
		record.Contract,
		record.Version,
		plan,
		plan,
	)
	if err != nil {
		return 0, fmt.Errorf("list delivery decisions: %w", err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	for rows.Next() {
		var changed string
		decision := new(v1.DeliveryDecision)
		if err = rows.Scan(
			&seq,
			&decision.Action,
			&decision.Version,
			&decision.Plan,
			&decision.Actor,
			&decision.Session,
			&decision.At,
			&decision.Reason,
			&decision.Quote,
			&decision.Snapshot,
			&changed,
		); err != nil {
			return 0, fmt.Errorf("read delivery decision: %w", err)
		}
		if changed != "" {
			decision.ChangedRows, err = decodeList[string](changed)
			if err != nil {
				return 0, fmt.Errorf("read changed rows of delivery decision %d: %w", seq, err)
			}
		}
		record.Decisions = append(record.Decisions, decision)
		if record.Snapshot != "" && decision.Action == deliveryJudge && decision.Snapshot == record.Snapshot {
			return seq, nil
		}
	}
	if err = rows.Err(); err != nil {
		return 0, fmt.Errorf("list delivery decisions: %w", err)
	}
	if record.Snapshot != "" {
		return 0, fmt.Errorf("no judgment decision for contract %s snapshot %s", record.Contract, record.Snapshot)
	}
	return seq, nil
}

func readDeliveryDecisions(ctx context.Context, db sqlcgen.DBTX, record *v1.DeliveryRecord) error {
	seq, err := readDeliveryDecisionRows(ctx, db, record)
	if err != nil {
		return err
	}
	var prior *v1.DeliveryDecision
	for _, decision := range record.Decisions {
		applyDeliveryAttribution(record, prior, decision)
		prior = decision
	}
	if baselineErr := readDeliveryBaseline(ctx, db, record); baselineErr != nil {
		return baselineErr
	}
	if prior.GetAction() == deliveryAsk {
		return readPendingDelivery(ctx, db, record, seq)
	}
	return nil
}

// A Plan-only answer must never imply acceptance of intermediate autonomous
// edits. An accepted replacement agreement, unlike a Plan change, has a new
// version relative to the pending question immediately before it.
func applyDeliveryAttribution(record *v1.DeliveryRecord, prior, decision *v1.DeliveryDecision) {
	if decision.Actor != MakerOwner && decision.Actor != StageMakerOwnerConversation {
		return
	}
	switch decision.Action {
	case deliveryBegin:
		record.State = deliveryRunning
		record.OwnerVersion, record.AcceptedPlan = decision.Version, decision.Plan
	case deliveryRevise:
		record.OwnerVersion, record.AcceptedPlan = decision.Version, decision.Plan
	case deliveryAccept:
		// A threat can be resolved without a change to either baseline.
		// Each baseline can be read independently by its own selector.
		if decision.Plan != prior.GetPlan() {
			record.AcceptedPlan = decision.Plan
		}
		if decision.Version != prior.GetVersion() {
			record.OwnerVersion = decision.Version
		}
	}
}

func readDeliveryBaseline(ctx context.Context, db sqlcgen.DBTX, record *v1.DeliveryRecord) error {
	// Unattributed historical acceptance may have been delegated. Only explicit
	// owner makers establish an owner baseline in the absence of a Begin.
	if record.OwnerVersion == 0 {
		err := db.QueryRowContext(ctx, `SELECT version FROM contract_states WHERE contract=$1 AND version<=$2
			AND state=$3 AND maker IN ($4,$5) ORDER BY seq DESC LIMIT 1`, record.Contract, record.Version, ContractAccepted, StageMakerOwnerServe, StageMakerOwnerConversation).Scan(&record.OwnerVersion)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("read delivery owner version: %w", err)
		}
	}
	if record.OwnerVersion == record.Version {
		record.OwnerBody = record.Body
		return nil
	}
	err := db.QueryRowContext(ctx, `SELECT body FROM contract_versions WHERE contract=$1 AND version=$2`, record.Contract, record.OwnerVersion).
		Scan(&record.OwnerBody)
	if err != nil {
		return fmt.Errorf("read owner agreement: %w", err)
	}
	return nil
}

func readPendingDelivery(ctx context.Context, db sqlcgen.DBTX, record *v1.DeliveryRecord, seq int64) error {
	var raw string
	err := db.QueryRowContext(ctx, `SELECT pending_body, pending_plan FROM delivery_decisions WHERE contract=$1 AND seq=$2
		AND seq=(SELECT MAX(seq) FROM delivery_decisions WHERE contract=$3)`, record.Contract, seq, record.Contract).
		Scan(&record.PendingBody, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil // A later Plan settled the question on this historical one.
	}
	if err != nil {
		return fmt.Errorf("read delivery question: %w", err)
	}
	record.State, record.PendingSeq = deliveryAwaiting, seq
	if raw == "" {
		return nil // The owner was asked about a threat, without a replacement Plan.
	}
	record.PendingPlan = new(v1.DeliveryPlan)
	if err = protojson.Unmarshal([]byte(raw), record.PendingPlan); err != nil {
		return fmt.Errorf("decode pending plan: %w", err)
	}
	return nil
}
