package store

import (
	"context"
	"fmt"

	"github.com/joshsymonds/orrery/internal/llmroutes"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// RoutesSnapshot is the route registry with the default account and the token of each account. Default is the id of
// the account a request uses when no pin holds its directory, or the empty string for the caller's own login.
// AccountTokens maps the id of every stored account to its token, so that a caller may name any account.
type RoutesSnapshot struct {
	Routes        llmroutes.Registry
	Default       string
	AccountTokens map[string]string
}

// RoutesSnapshot reads the route registry, the default account and the tokens of the accounts, in one read transaction.
// It is the gateway's one token-bearing read, and it is Go-only: nothing else returns a token. It returns an error that
// matches ErrUnavailable when the file is missing or the database is busy. It never creates the file or its directory,
// and it never writes the database.
func (r *Reader) RoutesSnapshot(ctx context.Context) (RoutesSnapshot, error) {
	var snap RoutesSnapshot
	err := r.readEngine(ctx, func(queries *sqlcgen.Queries) error {
		var readErr error
		snap, readErr = readRoutesSnapshot(ctx, queries)
		return readErr
	})
	return snap, err
}

// readRoutesSnapshot returns the route registry, the default account and the tokens of every stored account, read with
// queries.
func readRoutesSnapshot(ctx context.Context, queries *sqlcgen.Queries) (RoutesSnapshot, error) {
	routes, err := readRoutes(ctx, queries)
	if err != nil {
		return RoutesSnapshot{}, err
	}
	defaultAccount, err := readDefault(ctx, queries)
	if err != nil {
		return RoutesSnapshot{}, err
	}
	rows, err := queries.ListLLMAccountTokens(ctx)
	if err != nil {
		return RoutesSnapshot{}, fmt.Errorf("list llm account tokens: %w", err)
	}
	accountTokens := make(map[string]string, len(rows))
	for _, row := range rows {
		accountTokens[row.ID] = row.Token
	}
	return RoutesSnapshot{Routes: routes, Default: defaultAccount, AccountTokens: accountTokens}, nil
}
