// Package postgres owns the controller's local PostgreSQL connection and
// transaction boundaries. Only the offline importer reads SQLite snapshots.
package postgres

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

var (
	// ErrConfig marks a missing database, role, local socket or pool bound.
	ErrConfig = errors.New("invalid controller database configuration")
	// ErrCommitUnknown is never a retryable writer error. A disconnected
	// transaction may have committed even though the reply was lost.
	ErrCommitUnknown = errors.New("unknown PostgreSQL commit outcome")
)

// Config describes one bounded local pool. Reader and writer roles authenticate
// through the Unix socket. No passwords or network fallback addresses are used.
type Config struct {
	Socket      string
	Database    string
	Role        string
	Connections int
	LockTimeout time.Duration
	// Wrap instruments driver calls without changing pool ownership.
	Wrap func(driver.Connector) driver.Connector
}

// OpenPool returns a connected pool owned by the caller.
func (c Config) OpenPool(ctx context.Context) (*sql.DB, error) {
	return c.openPool(ctx, false, false)
}

func (c Config) openPool(ctx context.Context, readOnly, controller bool) (*sql.DB, error) {
	if !filepath.IsAbs(c.Socket) || strings.ContainsAny(c.Socket, ",\x00") ||
		c.Database == "" || c.Role == "" || c.Connections < 1 {
		return nil, ErrConfig
	}
	cfg, err := pgx.ParseConfig("host=/ port=5432 sslmode=disable")
	if err != nil {
		return nil, fmt.Errorf("%w: parse local PostgreSQL settings", ErrConfig)
	}
	cfg.Host, cfg.Database, cfg.User = c.Socket, c.Database, c.Role
	cfg.Password, cfg.Fallbacks = "", nil
	cfg.RuntimeParams = map[string]string{
		"application_name":   "orrery",
		"search_path":        "public",
		"synchronous_commit": "on",
	}
	if c.LockTimeout > 0 {
		cfg.RuntimeParams["lock_timeout"] = fmt.Sprintf("%dms", max(1, c.LockTimeout.Milliseconds()))
	}
	if readOnly {
		cfg.RuntimeParams["default_transaction_isolation"] = "repeatable read"
		cfg.RuntimeParams["default_transaction_read_only"] = "on"
	}
	connector := stdlib.GetConnector(*cfg, stdlib.OptionAfterConnect(func(ctx context.Context, conn *pgx.Conn) error {
		if checkErr := checkDurability(ctx, conn); checkErr != nil {
			return checkErr
		}
		if controller {
			if checkErr := checkController(ctx, conn); checkErr != nil {
				return errors.Join(checkErr, conn.Close(ctx))
			}
		}
		return nil
	}))
	if c.Wrap != nil {
		connector = c.Wrap(connector)
	}
	pool := sql.OpenDB(connector)
	pool.SetMaxOpenConns(c.Connections)
	pool.SetMaxIdleConns(c.Connections)
	if err = pool.PingContext(ctx); err != nil {
		return nil, errors.Join(fmt.Errorf("connect to controller database: %w", err), pool.Close())
	}
	return pool, nil
}

// Recheck every physical connection, including replacements after a restart.
func checkDurability(ctx context.Context, conn *pgx.Conn) error {
	const query = `SELECT current_setting('fsync') = 'on'
		AND current_setting('full_page_writes') = 'on'
		AND current_setting('session_replication_role') <> 'replica'
		AND current_setting('synchronous_commit') = 'on'`
	var durable bool
	if err := conn.QueryRow(ctx, query).Scan(&durable); err != nil {
		return errors.Join(fmt.Errorf("check PostgreSQL durability: %w", err), conn.Close(ctx))
	}
	if !durable {
		err := fmt.Errorf("%w: require durable writes and enabled triggers", ErrConfig)
		return errors.Join(err, conn.Close(ctx))
	}
	return nil
}

// Changes names the listeners to wake once Write has returned successfully.
type Changes struct {
	Epics    []string `json:"epics"`
	Sessions []string `json:"sessions"`
	Seq      int64    `json:"seq"`
}

// Scope identifies the independent locks a write needs. The zero value
// takes every lock. A call that touches several domains uses the zero value.
type Scope string

// Independent write scopes for operations audited for concurrent execution.
const (
	Proof   Scope = "proof"
	Prompt  Scope = "prompt"
	Receipt Scope = "receipt"
)

// Writer runs transactional work once. Background and interactive writers use
// separate pools, so a blocked background writer cannot consume the last
// connection needed for admission.
type Writer struct {
	Pool  *sql.DB
	Scope Scope
}

// Write serializes general writes. A multi-stream transaction declares its
// streams before the first append so they are locked in a consistent order.
func (w Writer) Write(ctx context.Context, streams []string, fn func(*sql.Tx) error) (result Changes, retErr error) {
	conn, err := w.Pool.Conn(ctx)
	if err != nil {
		return Changes{}, fmt.Errorf("acquire writer: %w", err)
	}
	// database/sql keeps the BeginTx context until commit. Keep cancellation
	// for each statement, and check it again immediately before committing.
	tx, err := conn.BeginTx(context.WithoutCancel(ctx), nil)
	if err != nil {
		return Changes{}, errors.Join(fmt.Errorf("begin write: %w", err), conn.Close())
	}
	var closed bool
	defer func() {
		if !closed {
			retErr = errors.Join(retErr, tx.Rollback(), conn.Close())
		}
	}()
	changed, xid, err := w.prepare(ctx, tx, streams, fn)
	if err != nil {
		return Changes{}, err
	}
	commitErr := tx.Commit()
	// Release before resolving the outcome, even when the pool has one slot.
	closeErr := conn.Close()
	closed = true
	if commitErr != nil {
		if err = w.resolve(ctx, xid, commitErr); err != nil {
			return Changes{}, errors.Join(err, closeErr)
		}
	}
	// A confirmed commit must never be retried due to a closed connection.
	return changed, nil
}

func (w Writer) prepare(
	ctx context.Context, tx *sql.Tx, streams []string, fn func(*sql.Tx) error,
) (Changes, string, error) {
	scope := w.Scope
	if scope == "" {
		scope = "all"
	}
	if _, err := tx.ExecContext(ctx, "SELECT orrery_internal.begin_write($1)", string(scope)); err != nil {
		return Changes{}, "", fmt.Errorf("arm change capture: %w", err)
	}
	if len(streams) > 1 {
		if _, err := tx.ExecContext(ctx, "SELECT orrery_internal.lock_streams($1::text[])", streams); err != nil {
			return Changes{}, "", fmt.Errorf("lock streams: %w", err)
		}
	}
	if err := fn(tx); err != nil {
		return Changes{}, "", err
	}
	var raw []byte
	var xid string
	err := tx.QueryRowContext(ctx, "SELECT pg_current_xact_id()::text, orrery_internal.finish_write()").Scan(&xid, &raw)
	if err != nil {
		return Changes{}, "", fmt.Errorf("finish write: %w", err)
	}
	var changed Changes
	if err = json.Unmarshal(raw, &changed); err != nil {
		return Changes{}, "", fmt.Errorf("decode committed changes: %w", err)
	}
	if err = ctx.Err(); err != nil {
		return Changes{}, "", fmt.Errorf("write canceled before commit: %w", err)
	}
	return changed, xid, nil
}

// Disconnected separates an unavailable server from a bad role, database or manifest.
func Disconnected(err error) bool {
	var pg *pgconn.PgError
	if errors.As(err, &pg) {
		return strings.HasPrefix(pg.Code, "08") || pg.Code == "57P01" || pg.Code == "57P02" || pg.Code == "57P03"
	}
	var conn *pgconn.ConnectError
	return errors.As(err, &conn) || errors.Is(err, driver.ErrBadConn) || errors.Is(err, io.EOF) ||
		errors.Is(err, io.ErrUnexpectedEOF)
}

func (w Writer) resolve(ctx context.Context, xid string, cause error) error {
	// Even on caller cancellation, make one independent attempt to learn the outcome.
	for {
		check, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		var status sql.NullString
		err := w.Pool.QueryRowContext(check, "SELECT pg_xact_status($1::text::xid8)", xid).Scan(&status)
		cancel()
		switch {
		case err == nil && status.String == "committed":
			return nil
		case err == nil && status.String == "aborted":
			return fmt.Errorf("commit aborted: %w", cause)
		case (err == nil && status.String == "in progress") || Disconnected(err) || errors.Is(err, context.DeadlineExceeded):
			select {
			case <-time.After(100 * time.Millisecond):
				continue
			case <-ctx.Done():
			}
		}
		// Never expose a wrapped driver.ErrBadConn as permission to replay.
		return fmt.Errorf("%w for transaction %s", ErrCommitUnknown, xid)
	}
}
