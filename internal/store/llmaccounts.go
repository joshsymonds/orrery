package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// ErrNoAccount reports that no LLM account has the id asked for.
var ErrNoAccount = errors.New("no LLM account")

// ErrRoutesRefused reports that the route registry failed llmroutes.Validate, so the store kept its routes as they were.
var ErrRoutesRefused = errors.New("route registry refused")

// fingerprintLen is how many hex characters of its token's SHA-256 an account fingerprint keeps.
const fingerprintLen = 12

// Account is an LLM account as orrery lists it. Fingerprint identifies the account's token without showing it. GroupID
// is the id of the group the account is in, or the empty string for none.
type Account struct {
	ID, Name, Provider, Plan, Fingerprint string
	Created                               int64
	GroupID                               string
}

// NewAccount is an LLM account to store. Token is the account's token, which orrery keeps in plain text and never
// returns.
type NewAccount struct {
	ID, Name, Provider, Plan, Token string
	Created                         int64
}

// AccountFingerprint returns the first 12 lowercase hex characters of the SHA-256 of token. It identifies the token
// without showing it.
func AccountFingerprint(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])[:fingerprintLen]
}

// AddAccount stores account with the fingerprint of its token, and returns the stored account without the token. It
// returns an error, and stores nothing, when an account already has account's id. Once the add commits it calls the
// OnAccountAdded hook with the account's id.
func (s *Store) AddAccount(ctx context.Context, account NewAccount) (Account, error) {
	stored := Account{
		ID: account.ID, Name: account.Name, Provider: account.Provider, Plan: account.Plan,
		Fingerprint: AccountFingerprint(account.Token), Created: account.Created,
	}
	err := s.write(ctx, func(queries *sqlcgen.Queries) error {
		statement := withHousekeepMark(ctx, hookAccountAdded, stored.ID)
		insertErr := queries.InsertLLMAccount(statement, sqlcgen.InsertLLMAccountParams{
			ID: stored.ID, Name: stored.Name, Provider: stored.Provider, Plan: stored.Plan,
			Token: account.Token, Fingerprint: stored.Fingerprint, Created: stored.Created,
		})
		if insertErr != nil {
			return fmt.Errorf("insert account %s: %w", stored.ID, insertErr)
		}
		return nil
	})
	if err != nil {
		return Account{}, err
	}
	return stored, nil
}

// RenameAccount sets the name of the account with id, and returns the account. It returns an error that matches
// ErrNoAccount when no account has id.
func (s *Store) RenameAccount(ctx context.Context, id, name string) (Account, error) {
	var account Account
	err := s.write(ctx, func(queries *sqlcgen.Queries) error {
		renamed, renameErr := queries.RenameLLMAccount(ctx, sqlcgen.RenameLLMAccountParams{Name: name, ID: id})
		if renameErr != nil {
			return fmt.Errorf("rename account %s: %w", id, renameErr)
		}
		if renamed == 0 {
			return fmt.Errorf("account %s: %w", id, ErrNoAccount)
		}
		row, readErr := queries.GetLLMAccount(ctx, id)
		if readErr != nil {
			return fmt.Errorf("read account %s: %w", id, readErr)
		}
		account = Account{
			ID: row.ID, Name: row.Name, Provider: row.Provider, Plan: row.Plan, Fingerprint: row.Fingerprint,
			Created: row.Created, GroupID: row.GroupID,
		}
		return nil
	})
	if err != nil {
		return Account{}, err
	}
	return account, nil
}

// RemoveAccount removes the account with id. It returns an error that matches ErrNoAccount when no account has id.
func (s *Store) RemoveAccount(ctx context.Context, id string) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		held, err := queries.CountLLMAccount(ctx, id)
		if err != nil {
			return fmt.Errorf("count account %s: %w", id, err)
		}
		if held == 0 {
			return fmt.Errorf("account %s: %w", id, ErrNoAccount)
		}
		if err = queries.DeleteLLMAccount(ctx, id); err != nil {
			return fmt.Errorf("delete account %s: %w", id, err)
		}
		return nil
	})
}

// Accounts returns every account, oldest first and ties by id. It never returns an account's token.
func (s *Store) Accounts(ctx context.Context) ([]Account, error) {
	tx, err := s.read.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, fmt.Errorf("begin accounts read: %w", err)
	}
	accounts, err := readAccounts(ctx, sqlcgen.New(tx))
	if err != nil {
		return nil, errors.Join(err, tx.Rollback())
	}
	if err = tx.Commit(); err != nil {
		return nil, fmt.Errorf("end accounts read: %w", err)
	}
	return accounts, nil
}

// Accounts returns the accounts as Store.Accounts does, read without writing the store.
func (r *Reader) Accounts(ctx context.Context) ([]Account, error) {
	var accounts []Account
	err := r.readEngine(ctx, func(queries *sqlcgen.Queries) error {
		var readErr error
		accounts, readErr = readAccounts(ctx, queries)
		return readErr
	})
	return accounts, err
}

// BilledSeats returns the id of the billed account that names each seat, keyed by seat. A seat no billed account names
// has no entry. It returns an error that matches ErrUnavailable when the file is missing or the database is busy.
func (r *Reader) BilledSeats(ctx context.Context) (map[string]string, error) {
	var seats map[string]string
	err := r.readEngine(ctx, func(queries *sqlcgen.Queries) error {
		rows, readErr := queries.ListBilledAccountSeats(ctx)
		if readErr != nil {
			return fmt.Errorf("list billed seats: %w", readErr)
		}
		seats = make(map[string]string, len(rows))
		for _, row := range rows {
			seats[row.Seat] = row.ID
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return seats, nil
}

// readAccounts returns every account, oldest first and ties by id, read with queries. Its query selects no token.
func readAccounts(ctx context.Context, queries *sqlcgen.Queries) ([]Account, error) {
	rows, err := queries.ListLLMAccounts(ctx)
	if err != nil {
		return nil, fmt.Errorf("list accounts: %w", err)
	}
	accounts := make([]Account, 0, len(rows))
	for _, row := range rows {
		accounts = append(accounts, Account{
			ID: row.ID, Name: row.Name, Provider: row.Provider, Plan: row.Plan, Fingerprint: row.Fingerprint,
			Created: row.Created, GroupID: row.GroupID,
		})
	}
	return accounts, nil
}

// Default returns the default account: the account a request uses when no pin holds its directory, or the empty
// string for the caller's own login. It returns the empty string when no default is stored.
func (s *Store) Default(ctx context.Context) (string, error) {
	tx, err := s.read.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return "", fmt.Errorf("begin default read: %w", err)
	}
	account, err := readDefault(ctx, sqlcgen.New(tx))
	if err != nil {
		return "", errors.Join(err, tx.Rollback())
	}
	if err = tx.Commit(); err != nil {
		return "", fmt.Errorf("end default read: %w", err)
	}
	return account, nil
}

// Default returns the default account as Store.Default does, read without writing the store.
func (r *Reader) Default(ctx context.Context) (string, error) {
	var account string
	err := r.readEngine(ctx, func(queries *sqlcgen.Queries) error {
		var readErr error
		account, readErr = readDefault(ctx, queries)
		return readErr
	})
	return account, err
}

// readDefault returns the default account read with queries, or the empty string when no default is stored.
func readDefault(ctx context.Context, queries *sqlcgen.Queries) (string, error) {
	account, err := queries.GetAccountDefault(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read default account: %w", err)
	}
	return account, nil
}
