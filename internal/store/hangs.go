package store

import (
	"context"
	"errors"
	"fmt"
)

// HangSlice is the hang items of a repository a prompt shows: the open items of kind hang, the newest occurrences shown
// and the ledger lines that say what the rest are. Open counts the repository's open items of kind hang. Items holds at
// most the limit shown, newest occurrence first. Ledger.Repository is the repository and Ledger.Others counts every open
// item of the repository, of any kind, that Items does not hold, so Ledger.OthersLine() is the hang list's last line.
type HangSlice struct {
	Open   int
	Items  []FailureItem
	Ledger LedgerSlice
}

// KnownHangs returns the open hang items of repository, at most limit of them, newest occurrence first, with the
// ledger slice that says how many open items of the repository the slice leaves out. It is not implemented yet: it
// returns the repository's ledger slice and an error wrapping errors.ErrUnsupported.
func (s *Store) KnownHangs(_ context.Context, repository string, _ int) (HangSlice, error) {
	return HangSlice{Ledger: LedgerSlice{Repository: repository}},
		fmt.Errorf("known hangs of %s: %w", repository, errors.ErrUnsupported)
}
