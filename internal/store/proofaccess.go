package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// ProofChangeDesign checks the execution repository and returns its actual parent Design. Do not load the whole
// delivery and its evidence for every scope on a page. An execution predating agreements can have no parent.
func (s *Store) ProofChangeDesign(ctx context.Context, scope *v1.ProofRecord_Scope) (string, error) {
	queries := sqlcgen.New(s.read)
	repository, err := queries.GetEpicRepository(ctx, scope.GetChange())
	if errors.Is(err, sql.ErrNoRows) {
		return "", proof.ErrForbidden
	}
	if err != nil {
		return "", fmt.Errorf("read proof repository: %w", err)
	}
	if repository == "" || repository != scope.GetRepository() {
		return "", proof.ErrForbidden
	}
	contract, err := deliveryRoot(ctx, s.read, &v1.DeliveryGetRequest{Change: scope.GetChange()})
	if errors.Is(err, ErrNoContract) && scope.GetDesign() == "" {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	design, err := contractDesignOf(ctx, queries, contract)
	if err != nil {
		return "", err
	}
	design = designOrID(design, contract)
	if scope.GetDesign() != "" && scope.GetDesign() != design {
		return "", proof.ErrForbidden
	}
	return design, nil
}

// PreGraphRun verifies that there is neither a graph nor a link for run. A missing index is an error, not
// an empty graph. Once any proof has been written, only the full artifact guard can grant access.
func (s *Store) PreGraphRun(ctx context.Context, run string) (bool, error) {
	queries := sqlcgen.New(s.read)
	seq, err := queries.ProofHighWater(ctx)
	if err != nil {
		return false, fmt.Errorf("check proof writes: %w", err)
	}
	if seq != 0 {
		return false, nil
	}
	outputs, err := queries.ProofOutputsForRun(ctx, run)
	if err != nil {
		return false, fmt.Errorf("check proof outputs: %w", err)
	}
	return len(outputs) == 0, nil
}
