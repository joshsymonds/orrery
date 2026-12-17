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

// readConns is how many connections the store's read pool opens at most. Reads run on that pool, so a read waits for
// one of these connections and never for the writer.
const readConns = 4

// Store is an open controller store.
type Store struct {
	proofReads                               proofReadConfig
	deliveryWake                             chan struct{}
	db, read, historyRead, recoveryRead      *pool
	proofWriter, promptWriter, receiptWriter *pool

	liveMu     sync.Mutex
	engineLive func() []string

	// observer is the CallObserver WithCallObserver set, nil when none is set. runWrite reports each write to it. The
	// read pool reports its calls through its own report.
	observer CallObserver

	// callerEvent is the hook OnCallerEvent sets, nil when none is set.
	callerEvent atomic.Pointer[func()]
	// Foreground command waits are transient. Restart restores asynchronous delivery.
	commandWaitMu sync.Mutex
	commandWaits  map[commandWaitKey]int
	// epicsChanged holds the listeners ListenEpicsChanged adds, in the order added (see epicsListeners).
	epicsChanged epicsListeners
	// sessionEvents is the hook OnSessionEvents sets, nil when none is set.
	sessionEvents atomic.Pointer[func(seq int64, sessions []string)]
	// epicStored, epicEnded, firstPrompt, turnEnded and accountAdded are the hooks OnEpicStored, OnEpicEnded,
	// OnFirstPrompt, OnTurnEnded and OnAccountAdded set, nil when none is set.
	epicStored   atomic.Pointer[func(epic string)]
	epicEnded    atomic.Pointer[func(epic string)]
	firstPrompt  atomic.Pointer[func(session string)]
	turnEnded    atomic.Pointer[func(session string)]
	accountAdded atomic.Pointer[func(account string)]
	// processRunRecorded is the hook OnProcessRunRecorded sets, nil when none is set.
	processRunRecorded atomic.Pointer[func(run ProcessRun)]
}

// SetEngineLive sets the function that Prune calls for the ids of the engine sessions that are live, each time it reads
// them: before its candidate read, and again before each batch of its deletes. The prune keeps those sessions and their
// engine text. It is safe to call while Prune runs on other goroutines.
func (s *Store) SetEngineLive(live func() []string) {
	s.liveMu.Lock()
	defer s.liveMu.Unlock()
	s.engineLive = live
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

// OnCallerEvent sets fn as the hook that a store write creating an epic or contract caller event calls. Such a write
// inserts an epic question, adds a tell, sets an epic's phase, stops a release, or records an accept, a set aside or a
// reopen of a contract, and it calls the hook once, synchronously, right after it commits. A write that rolls back or
// fails to commit calls nothing. A nil fn clears the hook. It is safe to call while writes run.
func (s *Store) OnCallerEvent(fn func()) {
	if fn == nil {
		s.callerEvent.Store(nil)
		return
	}
	s.callerEvent.Store(&fn)
}

// fireCallerEvent calls the hook OnCallerEvent set, when one is set. It takes no store lock.
func (s *Store) fireCallerEvent() {
	if fn := s.callerEvent.Load(); fn != nil {
		(*fn)()
	}
}

// OnEpicStored sets fn as the hook that a store write creating an epic calls, once, with the epic's id, synchronously,
// right after it commits and its connection is free again. A write that rolls back or fails to commit calls nothing. A
// nil fn clears the hook. It is safe to call while writes run.
func (s *Store) OnEpicStored(fn func(epic string)) {
	if fn == nil {
		s.epicStored.Store(nil)
		return
	}
	s.epicStored.Store(&fn)
}

// OnEpicEnded sets fn as the hook that a store write setting an epic to a phase ListUnreportedEpics reports calls, once
// for the epic, with its id, synchronously, right after it commits and its connection is free again. A write of any
// other phase, and a write that rolls back or fails to commit, calls nothing. A nil fn clears the hook. It is safe to
// call while writes run.
func (s *Store) OnEpicEnded(fn func(epic string)) {
	if fn == nil {
		s.epicEnded.Store(nil)
		return
	}
	s.epicEnded.Store(&fn)
}

// OnFirstPrompt sets fn as the hook that a store write appending an engine session's first prompt calls, once, with
// the session's id, synchronously, right after it commits and its connection is free again. A later prompt, a prompt of
// a step session, and a write that rolls back or fails to commit call nothing. A nil fn clears the hook. It is safe to
// call while writes run.
func (s *Store) OnFirstPrompt(fn func(session string)) {
	if fn == nil {
		s.firstPrompt.Store(nil)
		return
	}
	s.firstPrompt.Store(&fn)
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

// OnProcessRunRecorded sets fn as the hook that RecordProcessRun calls, once, with the run as recorded and its ID set,
// synchronously, right after its write commits and its connection is free again. A run whose write fails or does not
// commit calls nothing. A nil fn clears the hook. It is safe to call while writes run.
func (s *Store) OnProcessRunRecorded(fn func(run ProcessRun)) {
	if fn == nil {
		s.processRunRecorded.Store(nil)
		return
	}
	s.processRunRecorded.Store(&fn)
}

// fireHousekeep calls, in order, the hook each mark names with the mark's id, when that hook is set. It takes no store
// lock.
func (s *Store) fireHousekeep(marks []housekeepMark) {
	for _, mark := range marks {
		switch mark.hook {
		case hookEpicStored:
			if fn := s.epicStored.Load(); fn != nil {
				(*fn)(mark.id)
			}
		case hookEpicEnded:
			if fn := s.epicEnded.Load(); fn != nil {
				(*fn)(mark.id)
			}
		case hookFirstPrompt:
			if fn := s.firstPrompt.Load(); fn != nil {
				(*fn)(mark.id)
			}
		case hookTurnEnded:
			if fn := s.turnEnded.Load(); fn != nil {
				(*fn)(mark.id)
			}
		case hookAccountAdded:
			if fn := s.accountAdded.Load(); fn != nil {
				(*fn)(mark.id)
			}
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

// BusyTimeout is how long a store write waits for SQLite's write lock while another connection holds it, before it
// fails with SQLITE_BUSY. The other writer of orreryd's store is Litestream, which takes the write lock for its
// checkpoints. Over a large store those holds outlast 200 ms often enough to fail writes, and Litestream recommends a
// 5 s busy timeout for the processes that share its database. Writes run on the store's one writer in turn, so the
// writes behind one wait out Litestream's hold whatever the timeout is: the timeout decides only whether the write at
// the front fails. Reads run on the read pool, so a write queued on the writer does not hold them up.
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
	// connectGate and closeWaiting are the trackedConnector's gate and waiting. They are for tests and nil otherwise.
	connectGate  func(context.Context)
	closeWaiting func()
	// callClock is the clock store calls are timed on. It is for tests, and time.Now otherwise.
	callClock func() time.Time
	// migrationsOnly makes an empty database through the migrations, one at a time, in place of freshSchema. It is for
	// the test that checks freshSchema against the migrations, and false otherwise.
	migrationsOnly bool
}

// withMigrationsOnly makes Open build an empty database through the migrations rather than from freshSchema.
func withMigrationsOnly() Option {
	return func(c *openConfig) { c.migrationsOnly = true }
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

// WithBusyTimeout sets how long a store statement waits for a lock another connection holds, in place of BusyTimeout.
// It is for tests: 0 fails a write at once with SQLITE_BUSY while a test's second connection holds the write lock, so
// the test waits out no timeout.
func WithBusyTimeout(d time.Duration) Option {
	return func(c *openConfig) { c.busyTimeout = d }
}

// WithSynchronous sets the connection's synchronous mode in place of the store's default, FULL. It is for tests: OFF
// skips the fsync each commit and checkpoint costs, which a test's throwaway store does not need. orreryd never
// passes it, because restart and re-adoption rely on committed rows surviving an OS crash or power loss.
func WithSynchronous(mode Synchronous) Option {
	return func(c *openConfig) { c.synchronous = mode }
}

// DatabaseLocation is installed next to the former database path after the
// offline import. No default database or credentials come from the environment.
type DatabaseLocation struct {
	Socket   string
	Database string
	Reader   string
	Writer   string
}

func location(path string) (DatabaseLocation, error) {
	var loc DatabaseLocation
	data, err := os.ReadFile(path + ".postgres")
	if err != nil {
		return loc, fmt.Errorf("%w: read database location: %w", ErrUnavailable, err)
	}
	if err = json.Unmarshal(data, &loc); err != nil {
		return loc, fmt.Errorf("decode database location: %w", err)
	}
	return loc, nil
}

func (loc DatabaseLocation) open(ctx context.Context, read bool, size int) (*sql.DB, error) {
	role := loc.Writer
	if read {
		role = loc.Reader
	}
	config := postgres.Config{Socket: loc.Socket, Database: loc.Database, Role: role, Connections: size}
	if read {
		config.Wrap = observeReads
	}
	return config.OpenController(ctx, read)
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
	s := &Store{
		observer:     cfg.observer,
		deliveryWake: make(chan struct{}, 1),
		proofReads:   newProofReadConfig(filepath.Dir(path)),
	}
	for _, spec := range []struct {
		dest **pool
		read bool
		size int
	}{
		{&s.db, false, 1}, {&s.proofWriter, false, 1}, {&s.promptWriter, false, 1}, {&s.receiptWriter, false, 1},
		{&s.read, true, readConns}, {&s.historyRead, true, 1}, {&s.recoveryRead, true, 1},
	} {
		db, err := loc.open(ctx, spec.read, spec.size)
		if err != nil {
			return nil, errors.Join(err, s.Close())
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
	for _, p := range []*pool{s.recoveryRead, s.historyRead, s.read, s.proofWriter, s.promptWriter, s.receiptWriter, s.db} {
		if p != nil {
			err = errors.Join(err, p.Close())
		}
	}
	return err
}
