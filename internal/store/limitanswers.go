package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// LimitAnswer is the owner's answer to the limit question of one account at one reset. Account is the account's id, and
// Reset the limit's reset in unix seconds: together they name the question. Choice is an account id or 'wait', and
// Answered is the unix second of the answer. Claim is stored as the caller gives it. The store keeps every field as
// given.
type LimitAnswer struct {
	Account  string
	Reset    int64
	Claim    string
	Choice   string
	Answered int64
}

// PutLimitAnswer stores answer under its account and reset, or replaces the claim, choice and answered time of the
// answer already stored under them.
func (s *Store) PutLimitAnswer(ctx context.Context, answer LimitAnswer) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		if err := queries.UpsertAccountLimitAnswer(ctx, sqlcgen.UpsertAccountLimitAnswerParams{
			Account: answer.Account, Reset: answer.Reset, Claim: answer.Claim, Choice: answer.Choice,
			Answered: answer.Answered,
		}); err != nil {
			return fmt.Errorf("put limit answer of account %q reset %d: %w", answer.Account, answer.Reset, err)
		}
		return nil
	})
}

// GetLimitAnswer returns the answer stored under account and reset, and whether one is stored.
func (s *Store) GetLimitAnswer(ctx context.Context, account string, reset int64) (LimitAnswer, bool, error) {
	row, err := sqlcgen.New(s.read).GetAccountLimitAnswer(ctx, sqlcgen.GetAccountLimitAnswerParams{
		Account: account, Reset: reset,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return LimitAnswer{}, false, nil
	}
	if err != nil {
		return LimitAnswer{}, false, fmt.Errorf("get limit answer of account %q reset %d: %w", account, reset, err)
	}
	return LimitAnswer{
		Account: row.Account, Reset: row.Reset, Claim: row.Claim, Choice: row.Choice, Answered: row.Answered,
	}, true, nil
}

// DeleteLimitAnswer removes the answer stored under account and reset. An answer that is not stored is not an error.
func (s *Store) DeleteLimitAnswer(ctx context.Context, account string, reset int64) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		if err := queries.DeleteAccountLimitAnswer(ctx, sqlcgen.DeleteAccountLimitAnswerParams{
			Account: account, Reset: reset,
		}); err != nil {
			return fmt.Errorf("delete limit answer of account %q reset %d: %w", account, reset, err)
		}
		return nil
	})
}
