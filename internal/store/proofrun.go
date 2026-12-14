package store

import "github.com/joshsymonds/orrery/internal/proof"

// ProofRunStore stages ownership alongside the trusted ledger without
// making Store a live coordinator or exposing another write endpoint.
type ProofRunStore struct {
	Ledger *Store
	proof.UnavailableRuns
}

var (
	_ proof.OwnershipStore = (*ProofRunStore)(nil)
	_ proof.Appender       = (*Store)(nil)
	_ proof.Reader         = (*Store)(nil)
)
