package store

import (
	"context"
	"fmt"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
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

// KnownHangs returns the open hang items of repository, at most limit of them, newest occurrence first, then highest id
// first, each with its occurrence count and newest occurrence, with the count of the repository's open hang items and
// the ledger slice that says how many open items of the repository the slice leaves out. A limit of zero or less
// returns no items and still counts Open and Ledger.Others.
func (s *Store) KnownHangs(ctx context.Context, repository string, limit int) (HangSlice, error) {
	var slice HangSlice
	err := s.readFailureLedger(ctx, func(queries *sqlcgen.Queries) error {
		open, err := queries.CountOpenHangItems(ctx, sqlcgen.CountOpenHangItemsParams{
			Repository: repository, Kind: FailureKindHang,
		})
		if err != nil {
			return fmt.Errorf("count open hang items of %s: %w", repository, err)
		}
		items := []FailureItem{}
		if limit > 0 {
			var rows []sqlcgen.FailureItem
			rows, err = queries.ListOpenHangItems(ctx, sqlcgen.ListOpenHangItemsParams{
				Repository: repository, Kind: FailureKindHang, Items: int64(limit),
			})
			if err != nil {
				return fmt.Errorf("list open hang items of %s: %w", repository, err)
			}
			if items, err = failureItemsOf(ctx, queries, rows); err != nil {
				return err
			}
		}
		all, err := queries.CountOpenFailureItems(ctx, repository)
		if err != nil {
			return fmt.Errorf("count open failure items of %s: %w", repository, err)
		}
		slice = HangSlice{
			Open:   int(open),
			Items:  items,
			Ledger: LedgerSlice{Repository: repository, Items: items, Others: int(all) - len(items)},
		}
		return nil
	})
	if err != nil {
		return HangSlice{}, err
	}
	return slice, nil
}
