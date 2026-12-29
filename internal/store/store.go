// Package store owns Orrery's PostgreSQL controller database.
package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/joshsymonds/orrery/internal/store/postgres"
)

// ErrTooNew is retained for callers which classify incompatible stores.
var ErrTooNew = postgres.ErrSchema

// readConns limits the general read pool. Session routing uses a dedicated reader.
const readConns = 4

// Store is an open controller store.
type Store struct {
	wakeChanges                 wakeChanges
	db, read, routingRead       *pool
	promptWriter, receiptWriter *pool

	liveMu     sync.Mutex
	engineLive func() []string

	deliveryOrigins atomic.Pointer[func(context.Context, *Store) (map[string]bool, error)]

	// observer is the CallObserver WithCallObserver set, nil when none is set. runWrite reports each write to it. The
	// read pool reports its calls through its own report.
	observer CallObserver

	// callerEvent is the hook OnCallerEvent sets, nil when none is set.
	callerEvent atomic.Pointer[func()]
	// sessionEvents is the hook OnSessionEvents sets, nil when none is set.
	sessionEvents atomic.Pointer[func(seq int64, sessions []string)]
	// turnEnded and accountAdded are the hooks OnTurnEnded and OnAccountAdded set, nil when none is set.
	turnEnded    atomic.Pointer[func(session string)]
	accountAdded atomic.Pointer[func(account string)]
}

// SetEngineLive sets the function that Prune calls for the ids of the engine sessions that are live, each time it reads
// them: before its candidate read, and again before each batch of its deletes. The prune keeps those sessions and their
// engine text. It is safe to call while Prune runs on other goroutines.
func (s *Store) SetEngineLive(live func() []string) {
	s.liveMu.Lock()
	defer s.liveMu.Unlock()
	s.engineLive = live
}

// SetDeliveryOrigins gives Prune the sessions that open Designs still need. It
// calls origins before each batch of stale session deletes. A nil function clears the hook.
func (s *Store) SetDeliveryOrigins(origins func(context.Context, *Store) (map[string]bool, error)) {
	if origins == nil {
		s.deliveryOrigins.Store(nil)
		return
	}
	s.deliveryOrigins.Store(&origins)
}

// engineLiveIDs calls the function set by SetEngineLive, outside the lock, and returns its ids. It returns a
// non-nil empty slice when no function is set or it returns none, so the ids always encode as a JSON array.
func (s *Store) engineLiveIDs() []string {
	s.liveMu.Lock()
	live := s.engineLive
	s.liveMu.Unlock()
	ids := []string{}
	if live != nil {
		ids = append(ids, live()...)
	}
	return ids
}

// OnTurnEnded sets fn as the hook that a store write appending an engine session's turn end calls, once for each
// session it ends a turn of, with the session's id, synchronously, right after it commits and its connection is free
// again. A step session's turn end, and a write that rolls back or fails to commit, call nothing. A nil fn clears the
// hook. It is safe to call while writes run.
func (s *Store) OnTurnEnded(fn func(session string)) {
	if fn == nil {
		s.turnEnded.Store(nil)
		return
	}
	s.turnEnded.Store(&fn)
}

// OnAccountAdded sets fn as the hook that a store write adding an LLM account calls, once, with the account's id,
// synchronously, right after it commits and its connection is free again. A write that rolls back or fails to commit,
// as an add of an id already stored does, calls nothing. A nil fn clears the hook. It is safe to call while writes run.
func (s *Store) OnAccountAdded(fn func(account string)) {
	if fn == nil {
		s.accountAdded.Store(nil)
		return
	}
	s.accountAdded.Store(&fn)
}

// fireHousekeep calls, in order, the hook each mark names with the mark's id, when that hook is set. It takes no store
// lock.
func (s *Store) fireHousekeep(marks []housekeepMark) {
	for _, mark := range marks {
		var fn *func(string)
		switch mark.hook {
		case hookTurnEnded:
			fn = s.turnEnded.Load()
		case hookAccountAdded:
			fn = s.accountAdded.Load()
		}
		if fn != nil {
			(*fn)(mark.id)
		}
	}
}

// Path resolves the store file: $XDG_STATE_HOME/orrery/orrery.db when XDG_STATE_HOME is set,
// else $HOME/.local/state/orrery/orrery.db. It returns an error when both are unset.
func Path(getenv func(string) string) (string, error) {
	if stateHome := getenv("XDG_STATE_HOME"); stateHome != "" {
		return filepath.Join(stateHome, "orrery", "orrery.db"), nil
	}
	if home := getenv("HOME"); home != "" {
		return filepath.Join(home, ".local", "state", "orrery", "orrery.db"), nil
	}
	return "", fmt.Errorf("no store path: set XDG_STATE_HOME or HOME")
}

// Synchronous is an SQLite synchronous mode for the store's connection.
type Synchronous string

// The synchronous modes WithSynchronous accepts.
const (
	SynchronousOff    Synchronous = "OFF"
	SynchronousNormal Synchronous = "NORMAL"
	SynchronousFull   Synchronous = "FULL"
)

// BusyTimeout is the default for the daemon lock contention test seam.
// Ordinary transactions wait for their caller context.
const BusyTimeout = 5 * time.Second

// Option changes how Open opens the store.
type Option func(*openConfig)

type openConfig struct {
	synchronous Synchronous
	// busyTimeout is how long a statement waits for a lock another connection holds. It is BusyTimeout unless
	// WithBusyTimeout set another.
	busyTimeout time.Duration
	logger      *slog.Logger
	slowCounted func(context.Context)
	// observer is the CallObserver WithCallObserver sets, nil when none is set.
	observer CallObserver
	// callClock is the clock store calls are timed on. It is for tests, and time.Now otherwise.
	callClock func() time.Time
}

// WithLogger sets the logger the store warns on for each call that takes longer than 100 ms, from the call until the
// connection it runs on is free again: the writer's for a write, one of the read pool's for a read. The warning names
// the call's queries and splits its time into the wait for the connection and the run on it. Without WithLogger the
// warnings are discarded.
func WithLogger(logger *slog.Logger) Option {
	return func(c *openConfig) { c.logger = logger }
}

// WithSlowCallCounter sets counted, which the store runs once for each call that takes longer than 100 ms, after its
// warning (see WithLogger).
func WithSlowCallCounter(counted func(context.Context)) Option {
	return func(c *openConfig) { c.slowCounted = counted }
}

// WithCallObserver sets o, which the store calls for each read and write, so a test can count, hold and fail them (see
// CallObserver). Without it nothing is reported and no observer is called. It is for tests.
func WithCallObserver(o CallObserver) Option {
	return func(c *openConfig) { c.observer = o }
}

// withCallClock sets the clock store calls are timed on, in place of time.Now. It is for tests.
func withCallClock(now func() time.Time) Option {
	return func(c *openConfig) { c.callClock = now }
}

// WithBusyTimeout bounds individual lock waits. Zero requests the shortest
// PostgreSQL lock timeout, since the server interprets zero as unlimited.
func WithBusyTimeout(d time.Duration) Option {
	return func(c *openConfig) { c.busyTimeout = d }
}

// WithSynchronous preserves existing fixture options. Controller connections
// always require a durable synchronous commit.
func WithSynchronous(mode Synchronous) Option {
	return func(c *openConfig) { c.synchronous = mode }
}

// DatabaseLocation is read from a file next to the store path. No default
// database or credentials come from the environment.
type DatabaseLocation struct {
	Socket   string `json:"socket"`
	Database string `json:"database"`
	Reader   string `json:"reader"`
	Writer   string `json:"writer"`
}

// ErrCommitUnknown means that retrying the operation could duplicate a committed write.
var ErrCommitUnknown = postgres.ErrCommitUnknown

func location(path string) (DatabaseLocation, error) {
	var loc DatabaseLocation
	data, err := os.ReadFile(filepath.Clean(path + ".postgres"))
	if err != nil {
		return loc, fmt.Errorf("%w: read database location: %w", ErrUnavailable, err)
	}
	if err = json.Unmarshal(data, &loc); err != nil {
		return loc, fmt.Errorf("decode database location: %w", err)
	}
	return loc, nil
}

func (loc DatabaseLocation) open(ctx context.Context, read bool, size int, timeout time.Duration) (*sql.DB, error) {
	role := loc.Writer
	if read {
		role = loc.Reader
	}
	config := postgres.Config{Socket: loc.Socket, Database: loc.Database, Role: role, Connections: size}
	if read {
		config.Wrap = observeReads
	} else if timeout != BusyTimeout {
		config.LockTimeout = max(timeout, time.Millisecond)
	}
	db, err := config.OpenController(ctx, read)
	if err != nil {
		return nil, fmt.Errorf("open controller pool: %w", err)
	}
	return db, nil
}

// Open connects only to a provisioned controller. A missing location or
// incompatible manifest must never initialize an empty production database.
func Open(ctx context.Context, path string, opts ...Option) (*Store, error) {
	cfg := openConfig{busyTimeout: BusyTimeout}
	for _, opt := range opts {
		opt(&cfg)
	}
	if cfg.busyTimeout < 0 {
		return nil, fmt.Errorf("open store: negative busy timeout %v", cfg.busyTimeout)
	}
	switch cfg.synchronous {
	case "", SynchronousFull, SynchronousNormal, SynchronousOff:
	default:
		return nil, fmt.Errorf("unknown synchronous mode %q", cfg.synchronous)
	}
	loc, err := location(path)
	if err != nil {
		return nil, err
	}
	slow := &slowCalls{now: cfg.callClock, logger: cfg.logger, counted: cfg.slowCounted}
	if slow.now == nil {
		slow.now = time.Now
	}
	if slow.logger == nil {
		slow.logger = slog.New(slog.DiscardHandler)
	}
	s := &Store{observer: cfg.observer}
	for _, spec := range []struct {
		dest **pool
		read bool
		size int
	}{
		{&s.db, false, 1}, {&s.promptWriter, false, 1}, {&s.receiptWriter, false, 1},
		{&s.read, true, readConns}, {&s.routingRead, true, 1},
	} {
		db, openErr := loc.open(ctx, spec.read, spec.size, cfg.busyTimeout)
		if openErr != nil {
			return nil, errors.Join(openErr, s.Close())
		}
		opened := &pool{DB: db, slow: slow}
		if spec.read && cfg.observer != nil {
			opened.report = cfg.observer.Read
		}
		*spec.dest = opened
	}
	return s, nil
}

// Close releases all connections including partially opened pools.
func (s *Store) Close() error {
	var err error
	for _, p := range []*pool{s.routingRead, s.read, s.promptWriter, s.receiptWriter, s.db} {
		if p != nil {
			err = errors.Join(err, p.Close())
		}
	}
	return err
}
