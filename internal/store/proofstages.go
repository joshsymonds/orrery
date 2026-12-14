package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// stageLedger is private to the lifecycle transaction. The caller must verify
// live actor, agreement, pin and task/node generation before registering or
// using a composition. Public proofGraph.candidate never consults this ledger.
type stageLedger struct{ q *sqlcgen.Queries }

func (l stageLedger) register(ctx context.Context, activation proof.Activation) error {
	var spec proof.ActivationSpec
	if err := json.Unmarshal([]byte(activation.Identity()), &spec); err != nil {
		return fmt.Errorf("decode activation: %w", err)
	}
	row := sqlcgen.RegisterProofActivationParams{
		ActivationKey: activation.Key(),
		ChangeID:      spec.Change,
		Candidate:     spec.Candidate,
		IdentityJson:  []byte(activation.Identity()),
	}
	if spec.Provisional {
		row.Provisional = 1
	}
	if err := l.q.RegisterProofActivation(ctx, row); err != nil {
		return fmt.Errorf("register activation: %w", err)
	}
	return nil
}

func (l stageLedger) provisional(ctx context.Context, activation proof.Activation, change, candidate string) error {
	row, err := l.q.LiveProofActivation(ctx, sqlcgen.LiveProofActivationParams{
		ActivationKey: activation.Key(), ChangeID: change, Candidate: candidate,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return proof.ErrStale
	}
	if err != nil {
		return fmt.Errorf("lookup activation: %w", err)
	}
	if row.Provisional != 1 || string(row.IdentityJson) != activation.Identity() {
		return proof.ErrForbidden
	}
	return nil
}

func (l stageLedger) retire(ctx context.Context, activation proof.Activation, reason string) error {
	if strings.TrimSpace(reason) == "" {
		return proof.ErrInvalid
	}
	affected, err := l.q.RetireProofActivation(ctx, sqlcgen.RetireProofActivationParams{
		ActivationKey: activation.Key(), Reason: sql.NullString{String: reason, Valid: true},
	})
	if err != nil {
		return fmt.Errorf("retire activation: %w", err)
	}
	if affected != 1 {
		return proof.ErrStale
	}
	return nil
}
