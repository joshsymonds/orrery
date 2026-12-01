package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/joshsymonds/orrery/internal/accountroute"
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

// LimitAnswers returns every standing answer, ordered by account and reset. It returns an error that matches
// ErrUnavailable when the file is missing or the database is busy. It never writes the database.
func (r *Reader) LimitAnswers(ctx context.Context) ([]LimitAnswer, error) {
	var answers []LimitAnswer
	err := r.readEngine(ctx, func(queries *sqlcgen.Queries) error {
		var readErr error
		answers, readErr = readLimitAnswers(ctx, queries)
		return readErr
	})
	return answers, err
}

// readLimitAnswers returns every standing answer, ordered by account and reset, read with queries.
func readLimitAnswers(ctx context.Context, queries *sqlcgen.Queries) ([]LimitAnswer, error) {
	rows, err := queries.ListAccountLimitAnswers(ctx)
	if err != nil {
		return nil, fmt.Errorf("list limit answers: %w", err)
	}
	answers := make([]LimitAnswer, 0, len(rows))
	for _, row := range rows {
		answers = append(answers, LimitAnswer{
			Account: row.Account, Reset: row.Reset, Claim: row.Claim, Choice: row.Choice, Answered: row.Answered,
		})
	}

	return answers, nil
}

// LimitMembers returns what the limit questions know of each account in accounts: its name, whether it is billed, and the
// group it is in, which is empty for an account in none.
func LimitMembers(accounts []Account) map[string]accountroute.Member {
	members := make(map[string]accountroute.Member, len(accounts))
	for _, account := range accounts {
		members[account.ID] = accountroute.Member{
			Name: account.Name, Billed: account.Kind == KindBilled, Group: account.GroupID,
		}
	}

	return members
}

// LimitAnswerRoutes returns answers as the limit questions judge them.
func LimitAnswerRoutes(answers []LimitAnswer) []accountroute.Answer {
	routed := make([]accountroute.Answer, 0, len(answers))
	for _, answer := range answers {
		routed = append(routed, accountroute.Answer{
			Account: answer.Account, Reset: answer.Reset, Claim: answer.Claim, Choice: answer.Choice,
		})
	}

	return routed
}
