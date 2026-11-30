package ledger

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
)

// Reader reads the ledger file at its path without writing it. Each read opens the file, reads it and closes it, so a
// Reader holds no connection between reads. A Reader names no account until WithAccounts gives it the seats and stored
// accounts, so a read that groups by account puts every request on none until then.
type Reader struct {
	path     string
	accounts AccountMap
}

// NewReader returns a Reader for the ledger file at path. It opens nothing.
func NewReader(path string) *Reader {
	return &Reader{path: path}
}

// WithAccounts returns a Reader of the same ledger that names each request's account by accounts, which holds the
// billed account that names each seat and the stored accounts, as usage.md section 4 gives them. The reads that group
// by account use it: SessionTotals and EpicTotals.
func (r *Reader) WithAccounts(accounts AccountMap) *Reader {
	return &Reader{path: r.path, accounts: accounts}
}

// open opens the ledger file for one read, read-only, and never creates it. It returns ok false, with a nil error,
// when the file is absent. The caller closes the database it returns when ok is true.
func (r *Reader) open(_ context.Context) (*sql.DB, bool, error) {
	if _, err := os.Stat(r.path); errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	} else if err != nil {
		return nil, false, fmt.Errorf("stat ledger: %w", err)
	}
	dsn := (&url.URL{Scheme: "file", Path: r.path, RawQuery: "mode=ro"}).String()
	db, err := sql.Open("sqlite3", dsn)
	if err != nil {
		return nil, false, fmt.Errorf("open ledger reader: %w", err)
	}
	return db, true, nil
}
