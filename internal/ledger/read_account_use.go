package ledger

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// AccountUseQuery lists the distinct seat, account, directory and Claude session of the finalized requests that started
// in [?, ?), each once. Its window is on started_at, so it reads through requests_started_at. The caller maps each seat
// and account to the account the request ran on, and counts the sessions in each directory.
const AccountUseQuery = `SELECT DISTINCT seat, account, directory, claude_session
	FROM requests
	WHERE completed_at IS NOT NULL AND started_at >= ? AND started_at < ?`

// AccountMap names the account a request ran on, from the seat and the account its row holds, by usage.md section 4.
// Billed maps each seat to the billed account that names it, and Stored holds the id of each stored account.
type AccountMap struct {
	Billed map[string]string
	Stored map[string]bool
}

// Of identifies native Codex requests by their explicit per-host seat and account. For gateway
// requests it returns the billed account that names the seat, else a stored account, else none.
func (m AccountMap) Of(seat, account string) string {
	if seat == account && strings.HasPrefix(account, codexAccountPrefix) {
		return account
	}
	if billed, ok := m.Billed[seat]; ok {
		return billed
	}
	if m.Stored[account] {
		return account
	}
	return ""
}

// DirectorySessions is one directory an account's requests ran in, and the number of Claude sessions in it. A request
// with no Claude session counts toward no session.
type DirectorySessions struct {
	Directory string
	Sessions  int64
}

// AccountUse is what one account's requests did over a span: the directories they ran in, with the sessions in each,
// and the Claude sessions that made them, sorted. Account is empty for the requests that ran on none.
type AccountUse struct {
	Account        string
	Directories    []DirectorySessions
	ClaudeSessions []string
}

// AccountUse returns, for each account a finalized request in the half-open span [from, to), in unix seconds, ran on,
// the directories its requests ran in and the sessions in each. The account of each request is accounts.Of its seat
// and account, where accounts is an AccountMap. An in-flight request is not counted. It returns nil, and no error, when the ledger file is absent.
func (r *Reader) AccountUse(ctx context.Context, from, to int64, accounts AccountMap) ([]AccountUse, error) {
	db, ok, err := r.open(ctx)
	if err != nil || !ok {
		return nil, err
	}
	uses, err := queryAccountUse(ctx, db, from, to, accounts)
	return uses, errors.Join(err, db.Close())
}

// accountTally collects the directories and Claude sessions of one account while the rows are read.
type accountTally struct {
	directories map[string]map[string]bool
	claude      map[string]bool
}

// queryAccountUse runs AccountUseQuery on db over [from, to) and groups each row under the account accounts maps it to.
func queryAccountUse(
	ctx context.Context,
	db *sql.DB,
	from, to int64,
	accounts AccountMap,
) (uses []AccountUse, err error) {
	rows, err := db.QueryContext(ctx, AccountUseQuery, from, to)
	if err != nil {
		return nil, fmt.Errorf("query account use: %w", err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	tallies := map[string]*accountTally{}
	for rows.Next() {
		var seat, account, directory, claudeSession string
		if err = rows.Scan(&seat, &account, &directory, &claudeSession); err != nil {
			return nil, fmt.Errorf("scan account use: %w", err)
		}
		name := accounts.Of(seat, account)
		tally, found := tallies[name]
		if !found {
			tally = &accountTally{directories: map[string]map[string]bool{}, claude: map[string]bool{}}
			tallies[name] = tally
		}
		if _, found = tally.directories[directory]; !found {
			tally.directories[directory] = map[string]bool{}
		}
		if claudeSession != "" {
			tally.directories[directory][claudeSession] = true
			tally.claude[claudeSession] = true
		}
	}
	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("read account use: %w", err)
	}
	uses = []AccountUse{}
	for name, tally := range tallies {
		uses = append(uses, tally.accountUse(name))
	}
	slices.SortFunc(uses, func(a, b AccountUse) int { return cmp.Compare(a.Account, b.Account) })
	return uses, nil
}

// accountUse returns the AccountUse of tally for the account name, with its directories and Claude sessions sorted.
func (t *accountTally) accountUse(name string) AccountUse {
	use := AccountUse{Account: name, Directories: make([]DirectorySessions, 0, len(t.directories))}
	for directory, sessions := range t.directories {
		use.Directories = append(use.Directories,
			DirectorySessions{Directory: directory, Sessions: int64(len(sessions))})
	}
	slices.SortFunc(use.Directories, func(a, b DirectorySessions) int {
		return cmp.Compare(a.Directory, b.Directory)
	})
	for session := range t.claude {
		use.ClaudeSessions = append(use.ClaudeSessions, session)
	}
	slices.Sort(use.ClaudeSessions)
	return use
}
