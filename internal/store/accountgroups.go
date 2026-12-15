package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// ErrNoGroup reports that no account group has the id asked for.
var ErrNoGroup = errors.New("no account group")

// ErrGroupOrder reports that an order does not name every account group exactly once. The store keeps its order as it
// was.
var ErrGroupOrder = errors.New("account group order names other groups")

// AccountGroup is an account group as orrery lists it: a set its owner named, with a colour.
type AccountGroup struct {
	ID, Name, Colour string
}

// NewAccountGroup is an account group to store. It is placed last in the order.
type NewAccountGroup struct {
	ID, Name, Colour string
}

// GroupNameTakenError reports that Holder, a group other than the one being named, already has the name given, without
// regard to case.
type GroupNameTakenError struct {
	Holder AccountGroup
}

// Error names the holder by its name and id.
func (e GroupNameTakenError) Error() string {
	return fmt.Sprintf("account group name %q is held by group %s", e.Holder.Name, e.Holder.ID)
}

// AccountListing is what the account list answers with: every account, the groups in their order, and the default
// account, which is the empty string when no default is stored.
type AccountListing struct {
	Accounts []Account
	Groups   []AccountGroup
	Default  string
}

// ValidGroupColour reports whether colour is one of the six an account group may have.
func ValidGroupColour(colour string) bool {
	switch colour {
	case "blue", "teal", "green", "lavender", "maroon", "rosewater":
		return true
	default:
		return false
	}
}

// AddAccountGroup stores group, placed last in the order, and returns it. It returns a GroupNameTakenError, and stores
// nothing, when another group has group's name without regard to case.
func (s *Store) AddAccountGroup(ctx context.Context, group NewAccountGroup) (AccountGroup, error) {
	err := s.write(ctx, func(queries *sqlcgen.Queries) error {
		if err := checkGroupName(ctx, queries, group.Name, group.ID); err != nil {
			return err
		}
		position, err := queries.NextAccountGroupPosition(ctx)
		if err != nil {
			return fmt.Errorf("next account group position: %w", err)
		}
		err = queries.InsertAccountGroup(ctx, sqlcgen.InsertAccountGroupParams{
			ID: group.ID, Name: group.Name, Colour: group.Colour, Position: position,
		})
		if err != nil {
			return fmt.Errorf("insert account group %s: %w", group.ID, err)
		}
		return nil
	})
	if err != nil {
		return AccountGroup{}, err
	}
	return AccountGroup(group), nil
}

// RenameAccountGroup gives the group with id the name given, and returns the group. It returns an error that matches
// ErrNoGroup when no group has id, and a GroupNameTakenError when another group has name.
func (s *Store) RenameAccountGroup(ctx context.Context, id, name string) (AccountGroup, error) {
	var group AccountGroup
	err := s.write(ctx, func(queries *sqlcgen.Queries) error {
		current, err := readAccountGroup(ctx, queries, id)
		if err != nil {
			return err
		}
		if nameErr := checkGroupName(ctx, queries, name, id); nameErr != nil {
			return nameErr
		}
		err = queries.RenameAccountGroup(ctx, sqlcgen.RenameAccountGroupParams{Name: name, ID: id})
		if err != nil {
			return fmt.Errorf("rename account group %s: %w", id, err)
		}
		current.Name = name
		group = current
		return nil
	})
	if err != nil {
		return AccountGroup{}, err
	}
	return group, nil
}

// RecolourAccountGroup gives the group with id the colour given, and returns the group. It returns an error that
// matches ErrNoGroup when no group has id.
func (s *Store) RecolourAccountGroup(ctx context.Context, id, colour string) (AccountGroup, error) {
	var group AccountGroup
	err := s.write(ctx, func(queries *sqlcgen.Queries) error {
		current, err := readAccountGroup(ctx, queries, id)
		if err != nil {
			return err
		}
		err = queries.RecolourAccountGroup(ctx, sqlcgen.RecolourAccountGroupParams{Colour: colour, ID: id})
		if err != nil {
			return fmt.Errorf("recolour account group %s: %w", id, err)
		}
		current.Colour = colour
		group = current
		return nil
	})
	if err != nil {
		return AccountGroup{}, err
	}
	return group, nil
}

// OrderAccountGroups puts the groups in the order of ids, and returns them in that order. ids must name every group
// exactly once. Any other list returns an error that matches ErrGroupOrder, and the store keeps its order.
func (s *Store) OrderAccountGroups(ctx context.Context, ids []string) ([]AccountGroup, error) {
	var groups []AccountGroup
	err := s.write(ctx, func(queries *sqlcgen.Queries) error {
		current, err := readAccountGroups(ctx, queries)
		if err != nil {
			return err
		}
		if !namesEachGroupOnce(ids, current) {
			return ErrGroupOrder
		}
		for position, id := range ids {
			err = queries.SetAccountGroupPosition(ctx, sqlcgen.SetAccountGroupPositionParams{
				Position: int64(position), ID: id,
			})
			if err != nil {
				return fmt.Errorf("order account group %s: %w", id, err)
			}
		}
		groups, err = readAccountGroups(ctx, queries)
		return err
	})
	if err != nil {
		return nil, err
	}
	return groups, nil
}

// RemoveAccountGroup deletes the group with id. Its accounts are left in no group, and the pins stay where they are. It
// returns an error that matches ErrNoGroup when no group has id.
func (s *Store) RemoveAccountGroup(ctx context.Context, id string) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		if _, err := readAccountGroup(ctx, queries, id); err != nil {
			return err
		}
		if err := queries.ClearLLMAccountGroup(ctx, id); err != nil {
			return fmt.Errorf("ungroup accounts of %s: %w", id, err)
		}
		if err := queries.DeleteAccountGroup(ctx, id); err != nil {
			return fmt.Errorf("delete account group %s: %w", id, err)
		}
		return nil
	})
}

// SetAccountGroup puts the account with id in the group with group, or in no group when group is the empty string, and
// returns the account. It returns an error that matches ErrNoAccount when no account has id, and one that matches
// ErrNoGroup when no group has group. The store keeps the account as it was.
func (s *Store) SetAccountGroup(ctx context.Context, id, group string) (Account, error) {
	var account Account
	err := s.write(ctx, func(queries *sqlcgen.Queries) error {
		if group != "" {
			if _, err := readAccountGroup(ctx, queries, group); err != nil {
				return err
			}
		}
		moved, err := queries.SetLLMAccountGroup(ctx, sqlcgen.SetLLMAccountGroupParams{GroupID: group, ID: id})
		if err != nil {
			return fmt.Errorf("set group of account %s: %w", id, err)
		}
		if moved == 0 {
			return fmt.Errorf("account %s: %w", id, ErrNoAccount)
		}
		row, err := queries.GetLLMAccount(ctx, id)
		if err != nil {
			return fmt.Errorf("read account %s: %w", id, err)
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

// UsageAccount describes a stored account for usage attribution. Name is a display label, not identity.
type UsageAccount struct {
	ID, Name, Provider, Kind, Seat string
}

// UsageAccountListing versions the stored account metadata independently of ledger observations.
type UsageAccountListing struct {
	Revision int64
	Accounts []UsageAccount
	Default  string
}

// ReadUsageAccountListing reads the revision, accounts in ID order and default from one read-only snapshot.
func ReadUsageAccountListing(ctx context.Context, r *Reader) (UsageAccountListing, error) {
	var listing UsageAccountListing
	err := r.readEngine(ctx, func(queries *sqlcgen.Queries) error {
		var err error
		if listing.Revision, err = queries.UsageAccountRevision(ctx); err != nil {
			return fmt.Errorf("read usage account revision: %w", err)
		}
		rows, err := queries.ListUsageAccounts(ctx)
		if err != nil {
			return fmt.Errorf("list usage accounts: %w", err)
		}
		listing.Accounts = make([]UsageAccount, len(rows))
		for i, row := range rows {
			listing.Accounts[i] = UsageAccount(row)
		}
		listing.Default, err = readDefault(ctx, queries)
		return err
	})
	if err != nil {
		return UsageAccountListing{}, err
	}
	return listing, nil
}

// ReadAccountListing reads the accounts, the groups in their order and the default account in one read transaction, so
// they describe the same moment. It reads without writing the store, as Reader's methods do.
func ReadAccountListing(ctx context.Context, r *Reader) (AccountListing, error) {
	var listing AccountListing
	err := r.readEngine(ctx, func(queries *sqlcgen.Queries) error {
		var err error
		if listing.Accounts, err = readAccounts(ctx, queries); err != nil {
			return err
		}
		if listing.Groups, err = readAccountGroups(ctx, queries); err != nil {
			return err
		}
		listing.Default, err = readDefault(ctx, queries)
		return err
	})
	if err != nil {
		return AccountListing{}, err
	}
	return listing, nil
}

// readAccountGroup returns the group with id, read with queries. It returns an error that matches ErrNoGroup when no
// group has id.
func readAccountGroup(ctx context.Context, queries *sqlcgen.Queries, id string) (AccountGroup, error) {
	row, err := queries.GetAccountGroup(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return AccountGroup{}, fmt.Errorf("group %s: %w", id, ErrNoGroup)
	}
	if err != nil {
		return AccountGroup{}, fmt.Errorf("read account group %s: %w", id, err)
	}
	return AccountGroup{ID: row.ID, Name: row.Name, Colour: row.Colour}, nil
}

// readAccountGroups returns every group in their order, read with queries.
func readAccountGroups(ctx context.Context, queries *sqlcgen.Queries) ([]AccountGroup, error) {
	rows, err := queries.ListAccountGroups(ctx)
	if err != nil {
		return nil, fmt.Errorf("list account groups: %w", err)
	}
	groups := make([]AccountGroup, 0, len(rows))
	for _, row := range rows {
		groups = append(groups, AccountGroup{ID: row.ID, Name: row.Name, Colour: row.Colour})
	}
	return groups, nil
}

// checkGroupName returns a GroupNameTakenError when a group other than the one with id has name, compared without regard
// to case, and nil otherwise.
func checkGroupName(ctx context.Context, queries *sqlcgen.Queries, name, id string) error {
	groups, err := readAccountGroups(ctx, queries)
	if err != nil {
		return err
	}
	for _, group := range groups {
		if group.ID != id && strings.EqualFold(group.Name, name) {
			return GroupNameTakenError{Holder: group}
		}
	}
	return nil
}

// namesEachGroupOnce reports whether ids names each group in current exactly once and no other group.
func namesEachGroupOnce(ids []string, current []AccountGroup) bool {
	if len(ids) != len(current) {
		return false
	}
	known := make(map[string]bool, len(current))
	for _, group := range current {
		known[group.ID] = true
	}
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		if !known[id] || seen[id] {
			return false
		}
		seen[id] = true
	}
	return true
}
