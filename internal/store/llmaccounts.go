package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"

	"github.com/joshsymonds/orrery/internal/llmroutes"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// ErrNoAccount reports that no LLM account has the id asked for.
var ErrNoAccount = errors.New("no LLM account")

// ErrAccountRefused reports that AddAccount refused a billed account, so it stored nothing. The error's text names
// the seat the account asked for.
var ErrAccountRefused = errors.New("account refused")

// ErrRoutesRefused reports that the route registry failed llmroutes.Validate, so the store kept its routes as they were.
var ErrRoutesRefused = errors.New("route registry refused")

// fingerprintLen is how many hex characters of its token's SHA-256 an account fingerprint keeps.
const fingerprintLen = 12

// The kinds an account is of, as llm_accounts.kind stores them.
const (
	KindSubscription = "subscription"
	KindBilled       = "billed"
)

// billingMetered is the billing class a billed account's inject seat must have, as the route registry stores it.
const billingMetered = "metered"

// Account is an LLM account as orrery lists it. Fingerprint identifies the account's token without showing it, and for
// a billed account is empty as stored: the fingerprint of its seat's key is read from the ledger. Kind is
// KindSubscription or KindBilled, and Seat is the seat a billed account names, empty on a subscription account. GroupID
// is the id of the group the account is in, or the empty string for none.
type Account struct {
	ID, Name, Provider, Plan, Fingerprint, Kind, Seat string
	Created                                           int64
	GroupID                                           string
}

// NewAccount is an LLM account to store. Token is the account's token, which orrery keeps in plain text and never
// returns. Seat, when set, makes the account a billed account that names that seat and holds no token.
type NewAccount struct {
	ID, Name, Provider, Plan, Token, Seat string
	Created                               int64
}

// AccountFingerprint returns the first 12 lowercase hex characters of the SHA-256 of token. It identifies the token
// without showing it.
func AccountFingerprint(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])[:fingerprintLen]
}

// AddAccount stores account, and returns the stored account without the token. An account with no seat is a
// subscription account, stored with the fingerprint of its token. An account with a seat is a billed account: it must
// hold no token, its seat must be one the stored route registry has that is a metered inject seat or a sigv4 seat, and
// no other billed account may name that seat. Its fingerprint is stored empty. A refused billed account returns an
// error that matches ErrAccountRefused and names the seat, and stores nothing. It returns an error, and stores nothing,
// when an account already has account's id. Once the add commits it calls the OnAccountAdded hook with the id.
func (s *Store) AddAccount(ctx context.Context, account NewAccount) (Account, error) {
	stored := Account{
		ID: account.ID, Name: account.Name, Provider: account.Provider, Plan: account.Plan,
		Kind: KindSubscription, Created: account.Created,
	}
	if account.Seat != "" {
		stored.Kind, stored.Seat = KindBilled, account.Seat
	} else {
		stored.Fingerprint = AccountFingerprint(account.Token)
	}
	err := s.write(ctx, func(queries *sqlcgen.Queries) error {
		if stored.Kind == KindBilled {
			if seatErr := checkBilledAccount(ctx, queries, account); seatErr != nil {
				return seatErr
			}
		}
		statement := withHousekeepMark(ctx, hookAccountAdded, stored.ID)
		insertErr := queries.InsertLLMAccount(statement, sqlcgen.InsertLLMAccountParams{
			ID: stored.ID, Name: stored.Name, Provider: stored.Provider, Plan: stored.Plan,
			Token: account.Token, Fingerprint: stored.Fingerprint, Created: stored.Created,
			Kind: stored.Kind, Seat: stored.Seat,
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

// checkBilledAccount refuses a billed account that holds a token, names a seat the stored route registry does not have
// or has as a seat that cannot be billed, or names a seat another billed account already names. Each refusal wraps
// ErrAccountRefused and names the seat. It reads with queries, in the caller's write transaction.
func checkBilledAccount(ctx context.Context, queries *sqlcgen.Queries, account NewAccount) error {
	seat := account.Seat
	if account.Token != "" {
		return fmt.Errorf("%w: seat %q: a billed account holds no token", ErrAccountRefused, seat)
	}
	seats, err := queries.ListRouteSeats(ctx)
	if err != nil {
		return fmt.Errorf("list route seats: %w", err)
	}
	i := slices.IndexFunc(seats, func(row sqlcgen.RouteSeat) bool { return row.ID == seat })
	if i < 0 {
		return fmt.Errorf("%w: seat %q: the route registry has no such seat", ErrAccountRefused, seat)
	}
	if !billableSeat(llmroutes.AuthMode(seats[i].AuthMode), seats[i].Billing) {
		return fmt.Errorf(
			"%w: seat %q: auth mode %q and billing %q; only a metered inject or a sigv4 seat can be billed",
			ErrAccountRefused, seat, seats[i].AuthMode, seats[i].Billing,
		)
	}
	named, err := queries.ListBilledAccountSeats(ctx)
	if err != nil {
		return fmt.Errorf("list billed seats: %w", err)
	}
	if slices.ContainsFunc(named, func(row sqlcgen.ListBilledAccountSeatsRow) bool { return row.Seat == seat }) {
		return fmt.Errorf("%w: seat %q: already named by another billed account", ErrAccountRefused, seat)
	}
	return nil
}

// billableSeat reports whether a seat of auth mode and billing may be a billed account's seat: a metered inject seat or
// a sigv4 seat. The rest serve no billed account.
func billableSeat(mode llmroutes.AuthMode, billing string) bool {
	return mode == llmroutes.AuthSigV4 || (mode == llmroutes.AuthInject && billing == billingMetered)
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
			Created: row.Created, Kind: row.Kind, Seat: row.Seat, GroupID: row.GroupID,
		}
		return nil
	})
	if err != nil {
		return Account{}, err
	}
	return account, nil
}

// RemoveAccount removes the account with id. It returns an error that matches ErrNoAccount when no account has id. It
// refuses an account the default account names, with an error that matches ErrAccountDefault, and an account a pin
// names, with a *PinNamesError naming that pin. A refusal removes nothing.
func (s *Store) RemoveAccount(ctx context.Context, id string) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		held, err := queries.CountLLMAccount(ctx, id)
		if err != nil {
			return fmt.Errorf("count account %s: %w", id, err)
		}
		if held == 0 {
			return fmt.Errorf("account %s: %w", id, ErrNoAccount)
		}
		defaultAccount, err := readDefault(ctx, queries)
		if err != nil {
			return err
		}
		if defaultAccount == id {
			return fmt.Errorf("account %s: %w", id, ErrAccountDefault)
		}
		pin, err := queries.GetAccountPinNaming(ctx, id)
		if err == nil {
			return &PinNamesError{Dir: pin.Dir}
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("read pins of account %s: %w", id, err)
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
			Created: row.Created, Kind: row.Kind, Seat: row.Seat, GroupID: row.GroupID,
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
