package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// ErrLandingSet reports that an epic's landing is already stored, so SetEpicLanding leaves the stored time where it is.
var ErrLandingSet = errors.New("epic landing already set")

// EpicMagnum is an epic's place in its design and its landing: its fixed number, its colour index, and the time it
// reached a shipped phase. Landing is the zero time until the epic has shipped.
type EpicMagnum struct {
	Number, ColourIndex int64
	Landing             time.Time
}

// EpicMagnumOf returns the number, colour index and landing of epic. An unknown epic is ErrNoEpic.
func (s *Store) EpicMagnumOf(ctx context.Context, epic string) (EpicMagnum, error) {
	row, err := sqlcgen.New(s.read).GetEpicMagnum(ctx, epic)
	if errors.Is(err, sql.ErrNoRows) {
		return EpicMagnum{}, fmt.Errorf("epic %s: %w", epic, ErrNoEpic)
	}
	if err != nil {
		return EpicMagnum{}, fmt.Errorf("get number, colour and landing of epic %s: %w", epic, err)
	}
	out := EpicMagnum{Number: row.Number, ColourIndex: row.ColourIndex}
	if row.Landing != 0 {
		out.Landing = time.Unix(row.Landing, 0)
	}
	return out, nil
}

// landingOf returns the time a stored landing names, or the zero time when it is 0, the landing of an epic that has not
// landed.
func landingOf(landing int64) time.Time {
	if landing == 0 {
		return time.Time{}
	}
	return time.Unix(landing, 0)
}

// SetEpicNumber stores number as epic's fixed number within its design. An unknown epic is ErrNoEpic.
func (s *Store) SetEpicNumber(ctx context.Context, epic string, number int64) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		if err := requireEpic(ctx, queries, epic); err != nil {
			return err
		}
		if err := queries.SetEpicNumber(ctx, sqlcgen.SetEpicNumberParams{Number: number, ID: epic}); err != nil {
			return fmt.Errorf("set number of epic %s: %w", epic, err)
		}
		return nil
	})
}

// SetEpicColourIndex stores index as epic's colour index. An unknown epic is ErrNoEpic.
func (s *Store) SetEpicColourIndex(ctx context.Context, epic string, index int64) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		if err := requireEpic(ctx, queries, epic); err != nil {
			return err
		}
		params := sqlcgen.SetEpicColourIndexParams{ColourIndex: index, ID: epic}
		if err := queries.SetEpicColourIndex(ctx, params); err != nil {
			return fmt.Errorf("set colour index of epic %s: %w", epic, err)
		}
		return nil
	})
}

// SetEpicLanding stores at as epic's landing, the time it reached a shipped phase. A landing is set once: when epic
// already has one, SetEpicLanding stores nothing and returns an error matching ErrLandingSet. An unknown epic is
// ErrNoEpic.
func (s *Store) SetEpicLanding(ctx context.Context, epic string, at time.Time) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		if err := requireEpic(ctx, queries, epic); err != nil {
			return err
		}
		set, err := queries.SetEpicLanding(ctx, sqlcgen.SetEpicLandingParams{Landing: at.Unix(), ID: epic})
		if err != nil {
			return fmt.Errorf("set landing of epic %s: %w", epic, err)
		}
		if set == 0 {
			return fmt.Errorf("epic %s: %w", epic, ErrLandingSet)
		}
		return nil
	})
}
