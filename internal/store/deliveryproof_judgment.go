package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/evidence"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

const (
	deliveryFulfilled = "fulfilled"
	deliveryNeedsWork = "needs_work"
)

// judgeDelivery runs under the decision's write lock. The caller has already
// checked the judge's authority and compared the contract and Plan versions.
func judgeDelivery(
	ctx context.Context, db sqlcgen.DBTX, req *v1.DeliveryDecideRequest, current *v1.DeliveryRecord, at time.Time,
) error {
	if current.GetState() != PhaseVerifying || current.GetSnapshot() == "" {
		return errors.New("judge an unreviewed snapshot after all changes have shipped")
	}
	if req.GetSnapshot() != current.GetSnapshot() {
		return fmt.Errorf("delivered revisions or proof changed; read the current snapshot: %w", ErrContractVersion)
	}
	judged, err := judgmentRecord(req, current)
	if err != nil {
		return err
	}
	body, err := protojson.Marshal(judged)
	if err != nil {
		return fmt.Errorf("encode delivery judgment: %w", err)
	}
	_, err = db.ExecContext(ctx, `INSERT INTO delivery_judgments (contract, version, plan, snapshot, body, at)
		VALUES (?, ?, ?, ?, ?, ?)`, current.GetContract(), current.GetVersion(), current.GetPlan().GetRevision(),
		current.GetSnapshot(), string(body), at.Unix())
	if err != nil {
		return fmt.Errorf("record delivery judgment: %w", err)
	}
	return nil
}

// Freeze everything the judge considered, including uncited runs, projections,
// ownership and the agreement baseline. Decision history lives in its own
// append-only log, so each judgment need not duplicate every earlier decision.
func judgmentRecord(req *v1.DeliveryDecideRequest, current *v1.DeliveryRecord) (*v1.DeliveryRecord, error) {
	if len(current.GetRequirements()) == 0 || len(req.GetVerdicts()) != len(current.GetRequirements()) {
		return nil, errors.New("give one verdict for each requirement in the agreement")
	}
	judged := proto.CloneOf(current)
	judged.State, judged.Judgment, judged.Decisions = deliveryFulfilled, req.GetReason(), nil
	remaining := make(map[string]*v1.DeliveryRequirement)
	for _, requirement := range judged.GetRequirements() {
		remaining[requirement.GetId()] = requirement
	}
	for _, verdict := range req.GetVerdicts() {
		key := verdict.GetRequirement()
		requirement, ok := remaining[key]
		if !ok {
			return nil, fmt.Errorf("unknown or repeated requirement %q", key)
		}
		delete(remaining, key)
		if err := validateDeliveryCitations(verdict, requirement); err != nil {
			return nil, fmt.Errorf("requirement %s: %w", key, err)
		}
		requirement.Verdict = proto.CloneOf(verdict)
		if verdict.GetVerdict() != evidence.VerdictHolds {
			judged.State = deliveryNeedsWork
		}
	}
	return judged, nil
}

// Only a model decides whether local measurements settle the combined claim.
// Missing evidence can itself justify an undetermined result.
func validateDeliveryCitations(verdict *v1.DeliveryVerdict, requirement *v1.DeliveryRequirement) error {
	if strings.TrimSpace(verdict.GetReason()) == "" {
		return errors.New("explain the verdict")
	}
	switch verdict.GetVerdict() {
	case evidence.VerdictHolds, evidence.VerdictFails:
		if len(verdict.GetRuns()) == 0 {
			return errors.New("cite evidence at the delivered revision or report undetermined")
		}
	case evidence.VerdictUndetermined:
	default:
		return errors.New("verdict must be holds, fails or undetermined")
	}
	available := make(map[string]bool)
	for _, proof := range requirement.GetEvidence() {
		available[proof.GetRun()] = proof.GetApplicable()
	}
	for _, id := range verdict.GetRuns() {
		if !available[id] {
			return fmt.Errorf("run %q is repeated or inapplicable; read this requirement's applicable evidence", id)
		}
		delete(available, id)
	}
	return nil
}

func storedDeliveryJudgment(
	ctx context.Context,
	db sqlcgen.DBTX,
	id, snapshot string,
	version, plan int64,
) (*v1.DeliveryRecord, error) {
	var body string
	err := db.QueryRowContext(ctx, `SELECT body FROM delivery_judgments
		WHERE contract = ? AND snapshot = ? AND (? = 0 OR version = ?) AND (? = 0 OR plan = ?)`,
		id, snapshot, version, version, plan, plan).Scan(&body)
	if err != nil {
		return nil, fmt.Errorf("read delivery judgment: %w", err)
	}
	judged := new(v1.DeliveryRecord)
	if err = protojson.Unmarshal([]byte(body), judged); err != nil {
		return nil, fmt.Errorf("decode delivery judgment: %w", err)
	}
	return judged, nil
}

// frozenJudgment reads only the filed record and its decision prefix. Neither
// subsequently gathered evidence nor later decisions can alter that history.
func frozenJudgment(
	ctx context.Context,
	db sqlcgen.DBTX,
	id string,
	req *v1.DeliveryGetRequest,
) (*v1.DeliveryRecord, error) {
	judged, err := storedDeliveryJudgment(ctx, db, id, req.GetSnapshot(), req.GetVersion(), req.GetPlan())
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf(
			"contract %s has no matching judgment for snapshot %s: %w",
			id,
			req.GetSnapshot(),
			ErrContractVersion,
		)
	}
	if err != nil {
		return nil, err
	}
	if _, err = readDeliveryDecisionRows(ctx, db, judged); err != nil {
		return nil, err
	}
	if key := req.GetRequirement(); key != "" {
		for _, requirement := range judged.GetRequirements() {
			if requirement.GetId() == key {
				judged.Requirements = []*v1.DeliveryRequirement{requirement}
				return judged, nil
			}
		}
		return nil, fmt.Errorf("contract %s version %d has no requirement %s", id, judged.GetVersion(), key)
	}
	return judged, nil
}

func readDeliveryJudgment(ctx context.Context, db sqlcgen.DBTX, record *v1.DeliveryRecord) error {
	judged, err := storedDeliveryJudgment(
		ctx,
		db,
		record.GetContract(),
		record.GetSnapshot(),
		record.GetVersion(),
		record.GetPlan().GetRevision(),
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	verdicts := make(map[string]*v1.DeliveryVerdict)
	for _, requirement := range judged.GetRequirements() {
		verdicts[requirement.GetId()] = requirement.GetVerdict()
	}
	for _, requirement := range record.GetRequirements() {
		requirement.Verdict = verdicts[requirement.GetId()]
	}
	record.Judgment = judged.GetJudgment()
	if record.GetState() != deliveryAwaiting {
		record.State = judged.GetState()
	}
	return nil
}
