package store

import (
	"context"
	"errors"
	"fmt"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

type proofObligations map[string]*enginev1.EpicRequirement

func obligationsOf(body string) (proofObligations, error) {
	contract, err := decodeEpicContract(body)
	if err != nil {
		return nil, err
	}
	items := make(proofObligations, len(contract.GetRequirements()))
	for _, requirement := range contract.GetRequirements() {
		items[requirement.GetId()] = requirement
	}
	return items, nil
}

type obligationChange struct {
	version int64
	field   string
}

type proofHistory map[string][]obligationChange

// Follow a canonical ID through each intervening version. Moving a row, revising
// a sibling or changing the title does not alter the obligation. Reusing a
// removed ID or restoring prior wording does not erase the intervening change.
func readProofHistory(
	ctx context.Context,
	db sqlcgen.DBTX,
	record *v1.DeliveryRecord,
) (history proofHistory, err error) {
	history = make(proofHistory)
	first := record.GetVersion()
	for _, change := range record.GetPlan().GetChanges() {
		first = min(first, change.GetAuthorizedVersion())
	}
	if first == record.GetVersion() {
		return history, nil
	}
	rows, err := db.QueryContext(ctx, `SELECT version, body FROM contract_versions
		WHERE contract = $1 AND version BETWEEN $2 AND $3 ORDER BY version`, record.GetContract(), first, record.GetVersion())
	if err != nil {
		return nil, fmt.Errorf("read proof history: %w", err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	var prior proofObligations
	for rows.Next() {
		var version int64
		var body string
		if err = rows.Scan(&version, &body); err != nil {
			return nil, fmt.Errorf("scan proof history: %w", err)
		}
		current, decodeErr := obligationsOf(body)
		if decodeErr != nil {
			return nil, fmt.Errorf("read agreement v%d: %w", version, decodeErr)
		}
		if prior != nil {
			history.compare(record, version, prior, current)
		}
		prior = current
	}
	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("list proof history: %w", err)
	}
	return history, nil
}

func (history proofHistory) compare(record *v1.DeliveryRecord, version int64, prior, current proofObligations) {
	for _, requirement := range record.GetRequirements() {
		id := requirement.GetId()
		if field := obligationDifference(prior[id], current[id]); field != "" {
			history[id] = append(history[id], obligationChange{version: version, field: field})
		}
	}
}

func obligationDifference(before, after *enginev1.EpicRequirement) string {
	switch {
	case (before == nil) != (after == nil):
		return "membership"
	case before.GetText() != after.GetText():
		return "claim"
	case before.GetItem().GetConclusion() != after.GetItem().GetConclusion():
		return "conclusion"
	case before.GetEvidence() != after.GetEvidence(),
		before.GetKind() != after.GetKind(),
		!proto.Equal(before.GetItem(), after.GetItem()):
		return "evidence specification"
	}
	return ""
}

func (history proofHistory) exclusion(proof *v1.DeliveryProof) string {
	for _, delta := range history[proof.Requirement] {
		if delta.version > proof.Version {
			return fmt.Sprintf("%s %s changed in agreement v%d; this run measured v%d",
				proof.Requirement, delta.field, delta.version, proof.Version)
		}
	}
	return ""
}

// The Change projection, not the whole-result specification, names the local
// evidence to collect. Comparing the run only with the mutable execution row
// would let an amendment silently replace that authorized measurement.
func (change *deliveryRevisions) projectedEvidence(proof *v1.DeliveryProof) (string, error) {
	promised := change.projection[proof.Requirement].GetItem()
	if proof.Task != "" || promised == nil {
		return "", nil
	}
	var measured enginev1.EvidenceItem
	if err := protojson.Unmarshal([]byte(proof.Specification), &measured); err != nil {
		return "", fmt.Errorf("decode execution evidence: %w", err)
	}
	if proto.Equal(promised, &measured) {
		return "", nil
	}
	field := "evidence specification"
	if promised.GetConclusion() != measured.GetConclusion() {
		field = "conclusion"
	}
	return fmt.Sprintf(
		"amended %s differs from the authorized Change in Plan %d",
		field,
		change.GetAuthorizedPlan(),
	), nil
}
