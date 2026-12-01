package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/joshsymonds/orrery/internal/accountroute"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// ErrNoPin reports that no directory pin is on the directory asked for.
var ErrNoPin = errors.New("no directory pin")

// ErrAccountDefault reports that RemoveAccount refused the default account. The error wraps it with the account's id.
var ErrAccountDefault = errors.New("account is the default account")

// PinHeldError reports that a pin may not move onto a directory that holds a pin of its own. It names that pin's
// account by id and by name.
type PinHeldError struct {
	Dir         string
	Account     string
	AccountName string
}

func (e *PinHeldError) Error() string {
	return fmt.Sprintf("directory %s already has a pin to account %s (%s)", e.Dir, e.AccountName, e.Account)
}

// PinNamesError reports that RemoveAccount refused an account a directory pin names. Dir is that pin's directory.
type PinNamesError struct {
	Dir string
}

func (e *PinNamesError) Error() string {
	return fmt.Sprintf("account is named by the pin on %s", e.Dir)
}

// PutPin stores pin, which holds its directory, the account it sends to and its creation time, and returns it. With
// from empty, the directory's own pin is replaced when it has one. With from set, the pin on the directory from moves
// to pin.Dir, which must hold no pin of its own. It returns an error that matches ErrNoAccount when no account has
// pin.Account, ErrNoPin when from names no pin, and a *PinHeldError when pin.Dir holds a pin of its own. Each failure
// stores nothing.
func (s *Store) PutPin(ctx context.Context, pin accountroute.Pin, from string) (accountroute.Pin, error) {
	err := s.write(ctx, func(queries *sqlcgen.Queries) error {
		return putPin(ctx, queries, pin, from)
	})
	if err != nil {
		return accountroute.Pin{}, err
	}
	return pin, nil
}

// putPin applies PutPin's rules to queries, inside its write.
func putPin(ctx context.Context, queries *sqlcgen.Queries, pin accountroute.Pin, from string) error {
	if err := requireAccount(ctx, queries, pin.Account); err != nil {
		return err
	}
	if from != "" {
		if err := movePin(ctx, queries, from, pin.Dir); err != nil {
			return err
		}
	}
	if err := queries.UpsertAccountPin(ctx, sqlcgen.UpsertAccountPinParams{
		Dir: pin.Dir, Account: pin.Account, Created: pin.Created,
	}); err != nil {
		return fmt.Errorf("store pin %s: %w", pin.Dir, err)
	}
	return nil
}

// requireAccount returns an error that matches ErrNoAccount when no stored account has id.
func requireAccount(ctx context.Context, queries *sqlcgen.Queries, id string) error {
	held, err := queries.CountLLMAccount(ctx, id)
	if err != nil {
		return fmt.Errorf("count account %s: %w", id, err)
	}
	if held == 0 {
		return fmt.Errorf("account %s: %w", id, ErrNoAccount)
	}
	return nil
}

// movePin checks that the pin on from may move to dir, and moves it when it may: from must hold a pin, and dir must
// hold none of its own. A from equal to dir is the directory's own pin, which stays where it is. It returns ErrNoPin
// when from holds no pin, and a *PinHeldError when dir holds one.
func movePin(ctx context.Context, queries *sqlcgen.Queries, from, dir string) error {
	if _, err := queries.GetAccountPin(ctx, from); err != nil {
		return pinReadError(from, err)
	}
	if from == dir {
		return nil
	}
	if err := refusePinHeld(ctx, queries, dir); err != nil {
		return err
	}
	if _, err := queries.DeleteAccountPin(ctx, from); err != nil {
		return fmt.Errorf("move pin off %s: %w", from, err)
	}
	return nil
}

// refusePinHeld returns a *PinHeldError naming the account of the pin on dir, or nil when dir holds no pin.
func refusePinHeld(ctx context.Context, queries *sqlcgen.Queries, dir string) error {
	holder, err := queries.GetAccountPin(ctx, dir)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read pin %s: %w", dir, err)
	}
	account, err := queries.GetLLMAccount(ctx, holder.Account)
	if err != nil {
		return fmt.Errorf("read account %s: %w", holder.Account, err)
	}
	return &PinHeldError{Dir: dir, Account: holder.Account, AccountName: account.Name}
}

// pinReadError returns the error for a read of the pin on dir that failed with err: one that matches ErrNoPin when no
// pin is on dir.
func pinReadError(dir string, err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("pin %s: %w", dir, ErrNoPin)
	}
	return fmt.Errorf("read pin %s: %w", dir, err)
}

// RemovePin deletes the pin on dir, so the directory falls back to the next holding pin or to the default. It returns
// an error that matches ErrNoPin when no pin is on dir.
func (s *Store) RemovePin(ctx context.Context, dir string) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		removed, err := queries.DeleteAccountPin(ctx, dir)
		if err != nil {
			return fmt.Errorf("delete pin %s: %w", dir, err)
		}
		if removed == 0 {
			return fmt.Errorf("pin %s: %w", dir, ErrNoPin)
		}
		return nil
	})
}

// SetDefault stores account as the default account, or the empty string as the caller's own login. It returns an error
// that matches ErrNoAccount, and stores nothing, when account is neither empty nor the id of a stored account.
func (s *Store) SetDefault(ctx context.Context, account string) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		if account != "" {
			if err := requireAccount(ctx, queries, account); err != nil {
				return err
			}
		}
		if err := queries.UpsertAccountDefault(ctx, account); err != nil {
			return fmt.Errorf("set default account: %w", err)
		}
		return nil
	})
}

// PinsSnapshot is what Pins.List and Pins.Resolve read: every pin in directory order, the default account, the directory
// of each conversation the serving host holds that has a directory stored, and the workspace of each step the host runs.
type PinsSnapshot struct {
	// Pins holds every pin, ordered by directory.
	Pins []accountroute.Pin

	// Default is the default account's id, or the empty string for the caller's own login.
	Default string

	// ConversationDirs holds the stored directory of each conversation the host holds: each pane and headless session
	// that names the host and has a directory, in id order.
	ConversationDirs []string

	// StepDirs holds the workspace of each step the host runs that has one, in id order. A step's worktree is not a
	// directory a pin holds, so it is left out.
	StepDirs []string
}

// PinsSnapshot reads the pins, the default account, the conversation directories and the step workspaces of host in one
// read transaction. It returns an error that matches ErrUnavailable when the file is missing or the database is busy. It
// never writes the database.
func (r *Reader) PinsSnapshot(ctx context.Context, host string) (PinsSnapshot, error) {
	var snap PinsSnapshot
	err := r.readEngine(ctx, func(queries *sqlcgen.Queries) error {
		var readErr error
		snap, readErr = readPinsSnapshot(ctx, queries, host)
		return readErr
	})
	return snap, err
}

// readPinsSnapshot returns the pins, the default account, the conversation directories and the step workspaces of host,
// read with queries.
func readPinsSnapshot(ctx context.Context, queries *sqlcgen.Queries, host string) (PinsSnapshot, error) {
	rows, err := queries.ListAccountPins(ctx)
	if err != nil {
		return PinsSnapshot{}, fmt.Errorf("list account pins: %w", err)
	}
	pins := make([]accountroute.Pin, 0, len(rows))
	for _, row := range rows {
		pins = append(pins, accountroute.Pin{Dir: row.Dir, Account: row.Account, Created: row.Created})
	}
	defaultAccount, err := readDefault(ctx, queries)
	if err != nil {
		return PinsSnapshot{}, err
	}
	dirs, err := queries.ListConversationDirs(ctx, host)
	if err != nil {
		return PinsSnapshot{}, fmt.Errorf("list conversation dirs: %w", err)
	}
	stepDirs, err := queries.ListHostStepWorkspaces(ctx, host)
	if err != nil {
		return PinsSnapshot{}, fmt.Errorf("list step workspaces: %w", err)
	}
	return PinsSnapshot{Pins: pins, Default: defaultAccount, ConversationDirs: dirs, StepDirs: stepDirs}, nil
}
