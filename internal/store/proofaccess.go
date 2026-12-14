package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync/atomic"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

type proofTxKey struct{ store *Store }

// The synchronous policy can call back into this Store while the reader holds a
// connection. Lend it that transaction, not another slot in the same pool. Clear
// the binding on return even if a policy keeps a copy of the context.
func (s *Store) bindProofTx(ctx context.Context, tx *sql.Tx) (context.Context, func()) {
	var active atomic.Pointer[sql.Tx]
	active.Store(tx)
	return context.WithValue(ctx, proofTxKey{s}, &active), func() { active.Store(nil) }
}

func (s *Store) proofTx(ctx context.Context) *sql.Tx {
	if active, ok := ctx.Value(proofTxKey{s}).(*atomic.Pointer[sql.Tx]); ok {
		return active.Load()
	}
	return nil
}

func (s *Store) accessQueries(ctx context.Context) *sqlcgen.Queries {
	if tx := s.proofTx(ctx); tx != nil {
		return sqlcgen.New(tx)
	}
	return sqlcgen.New(s.read)
}

// ProofChangeDesign checks the execution repository and returns its actual parent Design. Do not load the whole
// delivery and its evidence for every scope on a page. An execution predating agreements can have no parent.
func (s *Store) ProofChangeDesign(ctx context.Context, scope *v1.ProofRecord_Scope) (string, error) {
	var db sqlcgen.DBTX = s.read
	if tx := s.proofTx(ctx); tx != nil {
		db = tx
	}
	queries := sqlcgen.New(db)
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
	contract, err := deliveryRoot(ctx, db, &v1.DeliveryGetRequest{Change: scope.GetChange()})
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
