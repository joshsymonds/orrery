package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync"

	"github.com/joshsymonds/vada/internal/store/postgres"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/joshsymonds/vada/internal/store/sqlcgen"
)

// ErrUnavailable reports a missing or unavailable controller database.
var ErrUnavailable = errors.New("store unavailable")

// Session is one sessions row.
type Session struct {
	ID     string
	Server string
	Pane   string
	Fields Fields
	// Started is the unix seconds the conversation started, 0 when none is stored.
	Started int64
}

// Snapshot is every session row, in id order, with the largest event seq read in the same transaction. Seq is 0
// when there are no events.
type Snapshot struct {
	Sessions []Session
	Seq      int64
}

// Reader opens a read-only PostgreSQL pool per call or shares it until Close.
// Serve's reader holds connections to the store.
// Stop serve before restoring PostgreSQL.
// Stop vadad before replacing the database. This is the controller service that runs `vadad`.
// Start both after verifying the restored controller.
type Reader struct {
	path   string
	pooled bool
	mu     sync.Mutex
	pool   *sql.DB
	closed bool
	// at, when set, runs at each point of a Snapshot or Events read (see readPoint). It is a test seam: production
	// leaves it nil.
	at func(readPoint)
}

// readPoint names a point in a Reader's read at which a test may act, between the read's calls into PostgreSQL.
type readPoint string

const (
	// readOpened is once the database handle exists, before its connection is made.
	readOpened readPoint = "opened"
	// readBegun is once the read transaction has begun on the connection.
	readBegun readPoint = "begun"
	// readQueried is once the transaction's first query has returned.
	readQueried readPoint = "queried"
)

// NewReader returns a Reader for the store file at path. It opens nothing.
func NewReader(path string) *Reader {
	return &Reader{path: path}
}

// NewPooledReader shares read-only connections until Close.
func NewPooledReader(path string) *Reader {
	return &Reader{path: path, pooled: true}
}

// OpenReadPool connects administrative readers to the same controller as
// the daemon. Transactions use a read-only repeatable-read snapshot.
func OpenReadPool(ctx context.Context, path string) (*sql.DB, error) {
	loc, err := location(path)
	if err != nil {
		return nil, err
	}
	db, err := loc.open(ctx, true, readConns, 0)
	if err != nil {
		if !unavailable(err) {
			return nil, err
		}
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	return db, nil
}

// Close releases the shared connection pool.
func (r *Reader) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.closed = true
	if r.pool == nil {
		return nil
	}
	if err := r.pool.Close(); err != nil {
		return fmt.Errorf("close controller reader: %w", err)
	}
	return nil
}

// database returns the database a read runs on, and closeDB, which the read calls once it has run. A pooled reader's
// database is its pool, and its closeDB leaves the pool open for the next read. Any other reader opens a connection for
// the read, and its closeDB closes that connection.
func (r *Reader) database(ctx context.Context) (*sql.DB, func() error, error) {
	if r.pooled {
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.closed {
			return nil, nil, sql.ErrConnDone
		}
		if r.pool != nil {
			return r.pool, func() error { return nil }, nil
		}
	}
	db, err := OpenReadPool(ctx, r.path)
	if err != nil {
		return nil, nil, fmt.Errorf("open store reader: %w", err)
	}
	if r.pooled {
		r.pool = db
		return db, func() error { return nil }, nil
	}
	return db, db.Close, nil
}

// reach runs r.at at point when it is set.
func (r *Reader) reach(point readPoint) {
	if r.at != nil {
		r.at(point)
	}
}

// Snapshot reads every sessions row and the newest event seq in one read transaction. It returns an error that
// matches ErrUnavailable when the file is missing or the database is busy. It never creates the file or its
// directory, and it never writes the database.
func (r *Reader) Snapshot(ctx context.Context) (Snapshot, error) {
	db, closeDB, err := r.database(ctx)
	if err != nil {
		return Snapshot{}, err
	}
	r.reach(readOpened)
	snap, err := readSnapshot(ctx, db, r.reach)
	if closeErr := closeDB(); closeErr != nil {
		err = errors.Join(err, fmt.Errorf("close store reader: %w", closeErr))
	}
	if err != nil {
		if unavailable(err) {
			return Snapshot{}, fmt.Errorf("%w: %w", ErrUnavailable, err)
		}
		return Snapshot{}, err
	}
	return snap, nil
}

// readSnapshot runs both reads in one read transaction, so the rows and the seq describe the same state.
func readSnapshot(ctx context.Context, db *sql.DB, reach func(readPoint)) (Snapshot, error) {
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return Snapshot{}, fmt.Errorf("begin store read: %w", err)
	}
	reach(readBegun)
	snap, err := readInTx(ctx, tx, reach)
	if err != nil {
		return Snapshot{}, errors.Join(err, tx.Rollback())
	}
	if err = tx.Commit(); err != nil {
		return Snapshot{}, fmt.Errorf("end store read: %w", err)
	}
	return snap, nil
}

func readInTx(ctx context.Context, tx *sql.Tx, reach func(readPoint)) (Snapshot, error) {
	queries := sqlcgen.New(tx)
	rows, err := queries.ListSessions(ctx)
	if err != nil {
		return Snapshot{}, fmt.Errorf("list sessions: %w", err)
	}
	reach(readQueried)
	seq, err := queries.NewestEventSeq(ctx)
	if err != nil {
		return Snapshot{}, fmt.Errorf("read newest event seq: %w", err)
	}
	sessions := make([]Session, 0, len(rows))
	for _, row := range rows {
		sessions = append(sessions, Session{
			ID: row.ID, Server: row.Server, Pane: row.Pane, Fields: fieldsOf(row), Started: row.Started,
		})
	}
	return Snapshot{Sessions: sessions, Seq: seq}, nil
}

// Busy recognizes a server-confirmed contention failure, never a lost commit reply.
func Busy(err error) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && (pg.Code == "55P03" || pg.Code == "40001" || pg.Code == "40P01")
}

// RetryOpen reports contention or an interrupted connection to a configured controller.
func RetryOpen(err error) bool { return Busy(err) || postgres.Disconnected(err) }
func unavailable(err error) bool {
	return errors.Is(err, ErrUnavailable) || RetryOpen(err)
}
