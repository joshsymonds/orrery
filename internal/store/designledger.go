package store

import (
	"context"
	"fmt"
	"time"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// AddDesignDisposition appends disposition to its design's dispositions, numbered as the design's next disposition:
// counted from 1 within the design, one more than the highest number the design already holds. disposition.Seq is
// ignored. Rows only append, so an earlier disposition of an item stays stored after a later one.
func (s *Store) AddDesignDisposition(ctx context.Context, disposition DesignDisposition) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		return addDesignDisposition(ctx, queries, disposition)
	})
}

// addDesignDisposition appends disposition to its design's dispositions as AddDesignDisposition does, with queries, so
// that a write may append dispositions in the same transaction as its other statements.
func addDesignDisposition(ctx context.Context, queries *sqlcgen.Queries, disposition DesignDisposition) error {
	next, err := queries.NextDesignDispositionSeq(ctx, disposition.Design)
	if err != nil {
		return fmt.Errorf("number a disposition of design %s: %w", disposition.Design, err)
	}
	if err = queries.InsertDesignDisposition(ctx, sqlcgen.InsertDesignDispositionParams{
		Design: disposition.Design, Seq: next, Item: disposition.Item, Disposition: disposition.Disposition,
		Reason: disposition.Reason, Boundary: disposition.Boundary, Maker: disposition.Maker.Kind,
		Quote: disposition.Maker.Quote, MakerReason: disposition.Maker.Reason,
		Delegation: disposition.Maker.Delegation, Session: disposition.Session, At: disposition.At.Unix(),
		Revised: disposition.Revised,
	}); err != nil {
		return fmt.Errorf("insert disposition %d of design %s: %w", next, disposition.Design, err)
	}
	return nil
}

// DesignDispositions returns the dispositions stored against the design, oldest first, which is by seq. A design with
// no dispositions has none.
func (s *Store) DesignDispositions(ctx context.Context, design string) ([]DesignDisposition, error) {
	rows, err := sqlcgen.New(s.read).ListDesignDispositions(ctx, design)
	if err != nil {
		return nil, fmt.Errorf("list dispositions of design %s: %w", design, err)
	}
	dispositions := make([]DesignDisposition, 0, len(rows))
	for _, row := range rows {
		dispositions = append(dispositions, DesignDisposition{
			Design: row.Design, Seq: row.Seq, Item: row.Item, Disposition: row.Disposition, Reason: row.Reason,
			Boundary: row.Boundary, Revised: row.Revised,
			Maker: StageMaker{
				Kind: row.Maker, Quote: row.Quote, Reason: row.MakerReason, Delegation: row.Delegation,
			},
			Session: row.Session, At: time.Unix(row.At, 0),
		})
	}
	return dispositions, nil
}
