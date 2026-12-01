package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/joshsymonds/orrery/internal/accountroute"
	"github.com/joshsymonds/orrery/internal/llmroutes"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// RoutesSnapshot is the route registry with the default account, the token of each account and the directories the
// gateway resolves requests by. Default is the id of the account a request uses when no pin holds its directory, or the
// empty string for the caller's own login. AccountTokens maps the id of every stored account to its token, so that a
// caller may name any account.
type RoutesSnapshot struct {
	Routes        llmroutes.Registry
	Default       string
	AccountTokens map[string]string

	// Pins holds every directory pin, ordered by directory. A request's directory is held by the longest pin holding it.
	Pins []accountroute.Pin

	// Accounts maps the id of every stored account to its kind, seat and group.
	Accounts map[string]AccountRouting

	// LimitAnswers holds every standing answer to a limit question. A request whose account is limited on the claim an
	// answer names runs on the answer's choice, or stays on its account when the choice is waiting.
	LimitAnswers []LimitAnswer

	// Directories maps the Claude session of each stored orrery session to the directory the session works in: the
	// stored dir of a pane or headless session, and the workspace of a step session, never its worktree. A session with
	// no directory is left out. A Claude session that several rows carry takes the first row in id order.
	Directories map[string]string

	// StepWorkspaces maps the worktree of each step to the step's workspace. A request whose working directory is a
	// step's worktree works in that step's workspace.
	StepWorkspaces map[string]string

	// SessionDirectory reads, at the call, the directory of the stored orrery session that carries claudeSession. It is
	// the lookup for a session Directories does not map. It reports false when no stored session carries claudeSession
	// with a directory.
	SessionDirectory func(ctx context.Context, claudeSession string) (string, bool, error)
}

// AccountRouting is what the gateway routes by for one stored account: its kind, the seat it names and the group it is
// in. Seat is the seat a billed account bills, and the empty string for a subscription account. Group is the id of the
// group the account is in, and the empty string for an account in none.
type AccountRouting struct {
	Kind  string
	Seat  string
	Group string
}

// FailoverAccounts returns what failover knows of each account in accounts: whether it is a subscription account, and
// the group it is in.
func FailoverAccounts(accounts map[string]AccountRouting) map[string]accountroute.Account {
	known := make(map[string]accountroute.Account, len(accounts))
	for id, acct := range accounts {
		known[id] = accountroute.Account{Subscription: acct.Kind == KindSubscription, Group: acct.Group}
	}
	return known
}

// readAccountRoutings returns the kind, seat and group of every stored account, read with queries.
func readAccountRoutings(ctx context.Context, queries *sqlcgen.Queries) (map[string]AccountRouting, error) {
	rows, err := queries.ListLLMAccounts(ctx)
	if err != nil {
		return nil, fmt.Errorf("list llm accounts: %w", err)
	}
	accounts := make(map[string]AccountRouting, len(rows))
	for _, row := range rows {
		accounts[row.ID] = AccountRouting{Kind: row.Kind, Seat: row.Seat, Group: row.GroupID}
	}
	return accounts, nil
}

// RoutesSnapshot reads the route registry, the default account, the pins, the kind and seat of each account, the tokens
// of the accounts, the standing limit answers and the session directories, in one read transaction. It is the gateway's
// one token-bearing read, and it is Go-only: nothing else returns a token. It returns an error that matches
// ErrUnavailable when the file is missing or the database is busy. It never creates the file or its directory, and it
// never writes the database.
func (r *Reader) RoutesSnapshot(ctx context.Context) (RoutesSnapshot, error) {
	var snap RoutesSnapshot
	err := r.readEngine(ctx, func(queries *sqlcgen.Queries) error {
		var readErr error
		snap, readErr = readRoutesSnapshot(ctx, queries)
		if readErr != nil {
			return readErr
		}
		snap.LimitAnswers, readErr = readLimitAnswers(ctx, queries)
		return readErr
	})
	snap.SessionDirectory = r.claudeSessionDirectory
	return snap, err
}

// readRoutesSnapshot returns the route registry, the default account, the tokens of every stored account and the
// session directories, read with queries.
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
	accounts, err := readAccountRoutings(ctx, queries)
	if err != nil {
		return RoutesSnapshot{}, err
	}
	pinRows, err := queries.ListAccountPins(ctx)
	if err != nil {
		return RoutesSnapshot{}, fmt.Errorf("list account pins: %w", err)
	}
	pins := make([]accountroute.Pin, 0, len(pinRows))
	for _, row := range pinRows {
		pins = append(pins, accountroute.Pin{Dir: row.Dir, Account: row.Account, Created: row.Created})
	}
	directoryRows, err := queries.ListClaudeSessionDirectories(ctx)
	if err != nil {
		return RoutesSnapshot{}, fmt.Errorf("list claude session directories: %w", err)
	}
	directories := make(map[string]string, len(directoryRows))
	for _, row := range directoryRows {
		if _, known := directories[row.ClaudeSession]; !known {
			directories[row.ClaudeSession] = row.Dir
		}
	}
	worktreeRows, err := queries.ListStepWorkspaces(ctx)
	if err != nil {
		return RoutesSnapshot{}, fmt.Errorf("list step workspaces: %w", err)
	}
	stepWorkspaces := make(map[string]string, len(worktreeRows))
	for _, row := range worktreeRows {
		if _, known := stepWorkspaces[row.Worktree]; !known {
			stepWorkspaces[row.Worktree] = row.Workspace
		}
	}
	return RoutesSnapshot{
		Routes:         routes,
		Default:        defaultAccount,
		AccountTokens:  accountTokens,
		Pins:           pins,
		Accounts:       accounts,
		Directories:    directories,
		StepWorkspaces: stepWorkspaces,
	}, nil
}

// claudeSessionDirectory reads the directory of the stored orrery session that carries claude, in one read transaction
// that uses the sessions_claude_session index. It reports false when no stored session carries claude with a directory.
func (r *Reader) claudeSessionDirectory(ctx context.Context, claude string) (string, bool, error) {
	var dir string
	var found bool
	err := r.readEngine(ctx, func(queries *sqlcgen.Queries) error {
		value, readErr := queries.GetClaudeSessionDirectory(ctx, claude)
		if errors.Is(readErr, sql.ErrNoRows) {
			return nil
		}
		if readErr != nil {
			return fmt.Errorf("get claude session directory: %w", readErr)
		}
		dir, found = value, true
		return nil
	})
	return dir, found, err
}
