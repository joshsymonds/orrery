package store

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// WriterUpgrade records a reviewed policy adopted after preparation. Only
// newly bound writer gates use it. The original agreement still owns claims.
type WriterUpgrade struct {
	AgreementBase string         `json:"agreementBase"`
	Policy        proof.StagePin `json:"policy"`
}

// UpgradeWriterProof commits a first writer policy and its decision together.
// Check the director and execution again after the remote blob reads.
func (s *Store) UpgradeWriterProof(ctx context.Context, row ChangeRow, reason string, maker Maker, at time.Time) error {
	if err := validateWriterUpgrade(row, reason); err != nil {
		return err
	}
	return s.writeDB(ctx, func(db sqlcgen.DBTX) error {
		q := sqlcgen.New(db)
		current, e := q.GetEpic(ctx, row.ID)
		if e != nil {
			return fmt.Errorf("writer change: %w", e)
		}
		if !matchesWriterUpgrade(current, row) {
			return proof.ErrStale
		}
		record, e := readDelivery(ctx, db, &v1.DeliveryGetRequest{Change: row.ID})
		if e != nil {
			return fmt.Errorf("writer agreement: %w", e)
		}
		if record.State != deliveryRunning || record.PendingSeq != 0 {
			return proof.ErrStale
		}
		if authErr := authorizeUpgrade(ctx, q, record.Design, maker, current.Steerer, row.Steerer); authErr != nil {
			return authErr
		}
		for _, member := range record.Plan.Changes {
			if member.Id == row.ID && member.Base != "" && member.Repository == row.Repository &&
				member.Host == row.Host {
				row.WriterUpgrade = &WriterUpgrade{AgreementBase: member.Base, Policy: *row.ProofStages}
				row.ProofStages = nil
				return saveWriterUpgrade(ctx, q, row, reason, maker, at)
			}
		}
		return proof.ErrStale
	})
}

func saveWriterUpgrade(
	ctx context.Context,
	q *sqlcgen.Queries,
	row ChangeRow,
	reason string,
	maker Maker,
	at time.Time,
) error {
	if err := insertProofPin(ctx, q, row); err != nil {
		return fmt.Errorf("insert first writer proof pin: %w", err)
	}
	owed, err := ownerRecipient(ctx, q, row.ID, maker)
	if err != nil {
		return err
	}
	note := fmt.Sprintf(
		"Adopt writer gates from %s (declaration %s, policy %s) for future steps. Agreement base %s. %s",
		row.Base,
		row.ProofPin.SHA256,
		row.WriterUpgrade.Policy.SHA256,
		row.WriterUpgrade.AgreementBase,
		reason,
	)
	_, err = appendDecision(ctx, q, row.ID, "writer-proof-upgrade", note, 0, maker, owed, at)
	return err
}

func validateWriterUpgrade(row ChangeRow, reason string) error {
	if row.ProofStages == nil || row.ProofPin == nil || row.ProofPin.Overrides != nil ||
		strings.TrimSpace(reason) == "" {
		return proof.ErrInvalid
	}
	policy, err := row.ProofStages.Policy(row.ProofPin)
	if err != nil {
		return fmt.Errorf("writer policy: %w", err)
	}
	if !slices.ContainsFunc(
		policy.Bindings,
		func(b proof.StageBinding) bool { return b.Stage == writerGateStage && b.Gate != "" && b.Scope.Required },
	) {
		return proof.ErrInvalid
	}
	return nil
}

func authorizeUpgrade(
	ctx context.Context,
	q *sqlcgen.Queries,
	design string,
	maker Maker,
	current, expected string,
) error {
	director, e := readDesignConversation(ctx, q, design)
	if e != nil {
		return fmt.Errorf("writer director: %w", e)
	}
	if director == "" ||
		maker.By != MakerOwner &&
			(maker.By != MakerConversation || maker.Session != director || current != expected) {
		return proof.ErrForbidden
	}
	return nil
}

func matchesWriterUpgrade(current sqlcgen.Epic, row ChangeRow) bool {
	return current.Base == row.Base && current.StoredBase == row.StoredBase && current.Host == row.Host &&
		current.Repository == row.Repository && current.SupersededBy == "" && TakeMainRefusal(row.ID, current.Phase) == ""
}
