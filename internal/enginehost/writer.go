// Package enginehost runs headless engine sessions for orreryd. Manager starts, resumes, answers and stops them, and
// Serve answers the engine, steps, crons, accounts and hosts RPCs that drive them. Writer is the one goroutine
// that stores the engine ops every session queues on it.
package enginehost

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/joshsymonds/orrery/internal/ledger"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/telemetry"
)

const (
	// defaultRetry is how long ops the Applier refused wait before they are sent again, when the config names no
	// positive Retry.
	defaultRetry = 100 * time.Millisecond
	defaultLimit = 256
)

// SessionOps is one session's ops for CommitAll. Each op must carry ID as its session ID.
type SessionOps struct {
	ID  string
	Ops []store.EngineOp
}

// ErrWriterStopped reports a Put, Commit or CommitAll that cannot be stored because Run has returned.
var ErrWriterStopped = errors.New("engine writer stopped")

// Applier stores engine ops in one transaction. *store.Store satisfies it.
type Applier interface {
	ApplyEngine(ctx context.Context, ops []store.EngineOp, now time.Time) error
}

// WriterConfig configures a Writer. Retry is how long ops the Applier refused wait before they are sent again, and a
// Retry that is not positive means 100 ms. NewTimer arms a timer that sends on its channel once, after a duration, and
// returns the timer's stop; a nil NewTimer wraps time.NewTimer. A zero Limit is 256. A nil Now is time.Now, a nil
// Logger discards, and a nil Metrics records nothing.
type WriterConfig struct {
	Usage    *ledger.Ledger
	Applier  Applier
	Retry    time.Duration
	NewTimer func(time.Duration) (<-chan time.Time, func() bool)
	Limit    int
	Now      func() time.Time
	Logger   *slog.Logger
	Metrics  *telemetry.Daemon
}

// outcome is how one queued op ends. done is closed once the op is stored or dropped. err is set before done is
// closed, and only for a dropped op.
type outcome struct {
	done chan struct{}
	err  error
}

// entry is one queued op. result is the op's outcome, and queued is when the op was queued.
type entry struct {
	observation *ledger.Execution
	id          string
	op          store.EngineOp
	result      *outcome
	queued      time.Time
}

// textKey names the unfinished-text row an EngineText or EngineTextDone op addresses.
type textKey struct {
	messageID       string
	index           int
	parentToolUseID string
}

// Writer stores queued engine ops. Each flush sends every queued op, from every session, to Applier in one call. A
// Put, Commit or CommitAll wakes Run to flush at once. Ops the Applier refuses stay queued in order, and are sent again
// when the retry timer fires, except an op whose session row is gone (store.ErrNoEngineSession) or whose step row is
// gone (store.ErrNoStep): that op is dropped, never sent again, and its Commit fails.
type Writer struct {
	sawOutput map[string]bool // Owned by the flush loop.
	usage     *ledger.Ledger
	applier   Applier
	retry     time.Duration
	newTimer  func(time.Duration) (<-chan time.Time, func() bool)
	limit     int
	now       func() time.Time
	logger    *slog.Logger
	metrics   *telemetry.Daemon

	// failing is read and written only by flush, which only Run calls.
	failing bool
	// wake holds one pending wake. putAll fills it after it queues ops, and Run takes it to flush, so a wake that comes
	// while one is pending is absorbed by that one.
	wake chan struct{}

	mu sync.Mutex
	// queue holds the ops not yet in an ApplyEngine call that succeeded, oldest first. A flush takes the whole
	// queue out while it applies, so an op in flight can never be coalesced into.
	queue []entry
	// unstored counts each session's queued or in-flight ops that count against the limit.
	unstored map[string]int
	// changed is closed and replaced whenever a flush stores or drops ops, waking Puts blocked at the limit.
	changed chan struct{}
	// closing is set when Run begins its last flush. From then on nothing would store a newly queued op, so put
	// refuses it.
	closing bool
	// inFlight is set while a flush applies a batch it took out of queue, so an empty queue with inFlight clear means
	// every op put so far is stored or dropped. Tests read it to see the writer's work finished.
	inFlight bool
	// stopped is closed when Run returns.
	stopped chan struct{}
	// report is called by each flush that stores ops, with the consumed offsets it stored (see flushedConsumed), outside mu.
	// Nil reports nothing. setReport sets it.
	report func(ctx context.Context, stored []store.EngineConsumed)
}

// NewWriter returns a Writer that is not running. Call Run to start it.
func NewWriter(cfg WriterConfig) *Writer {
	writer := &Writer{sawOutput: map[string]bool{},
		usage:    cfg.Usage,
		applier:  cfg.Applier,
		retry:    cfg.Retry,
		newTimer: cfg.NewTimer,
		limit:    cfg.Limit,
		now:      cfg.Now,
		logger:   cfg.Logger,
		metrics:  cfg.Metrics,
		unstored: map[string]int{},
		changed:  make(chan struct{}),
		wake:     make(chan struct{}, 1),
		stopped:  make(chan struct{}),
	}
	if writer.retry <= 0 {
		writer.retry = defaultRetry
	}
	if writer.newTimer == nil {
		writer.newTimer = func(d time.Duration) (<-chan time.Time, func() bool) {
			timer := time.NewTimer(d)
			return timer.C, timer.Stop
		}
	}
	if writer.limit <= 0 {
		writer.limit = defaultLimit
	}
	if writer.now == nil {
		writer.now = time.Now
	}
	if writer.logger == nil {
		writer.logger = slog.New(slog.DiscardHandler)
	}
	return writer
}

// setReport sets the function that each flush calls with the consumed offsets it stores, after the flush has released mu. Run
// may be running already, so the function is set under mu.
func (w *Writer) setReport(report func(ctx context.Context, stored []store.EngineConsumed)) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.report = report
}

// Run stores queued ops each time a Put, Commit or CommitAll wakes it, and when the retry timer fires, until ctx ends.
// Then it makes one last flush attempt on a context that ignores ctx's cancellation, and returns. A Put or Commit that
// would queue once that last flush has begun returns ErrWriterStopped. Run stops the armed retry timer when it returns.
// Run runs once.
func (w *Writer) Run(ctx context.Context) {
	defer close(w.stopped)
	var retry <-chan time.Time
	var stopRetry func() bool
	defer func() {
		if stopRetry != nil {
			stopRetry()
		}
	}()
	// No flush runs on a context ctx's cancellation reaches: a store write canceled during its commit can report an
	// error for a batch SQLite committed, which would queue that batch and store it twice. The store's busy timeout
	// bounds each write instead.
	flushCtx := context.WithoutCancel(ctx)
	for {
		select {
		case <-ctx.Done():
			w.mu.Lock()
			w.closing = true
			w.mu.Unlock()
			w.flush(flushCtx)
			return
		case <-w.wake:
			// While the retry timer is armed, a wake does not flush: the refused ops wait for the timer.
			if retry != nil {
				continue
			}
		case <-retry:
			retry, stopRetry = nil, nil
		}
		if w.flush(flushCtx) {
			retry, stopRetry = w.newTimer(w.retry)
		}
	}
}

// Put queues ops for session id, in order. A Put with an op that counts against the limit waits while the session has
// as many unstored ops that count as the limit, so a session that cannot store pauses instead of growing without
// bound. Text and consumed-offset ops do not count. The ops must carry id as their session ID.
func (w *Writer) Put(ctx context.Context, id string, ops ...store.EngineOp) error {
	_, err := w.put(ctx, id, ops)
	return err
}

// Queue queues op for session id, as Put does, but does not wait for room under the limit, so it takes no context. It is for
// the one op a call's stuck clock queues when it fires, which has no caller to wait for: each call queues at most one, so the
// unstored ops it adds are bounded by the calls open. It returns ErrWriterStopped once Run has begun its last flush.
func (w *Writer) Queue(id string, op store.EngineOp) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closing {
		return ErrWriterStopped
	}
	w.enqueueLocked(id, op)
	select {
	case w.wake <- struct{}{}:
	default:
	}
	return nil
}

// Commit queues ops for session id like Put, then returns once they are stored. It returns an error wrapping
// store.ErrNoEngineSession or store.ErrNoStep when one of the ops was dropped because its session or step row is
// gone.
func (w *Writer) Commit(ctx context.Context, id string, ops ...store.EngineOp) error {
	results, err := w.put(ctx, id, ops)
	if err != nil {
		return err
	}
	for _, result := range results {
		if awaitErr := w.await(ctx, result); awaitErr != nil {
			return awaitErr
		}
		if result.err != nil {
			return result.err
		}
	}
	return nil
}

// CommitAll queues every group's ops like Commit does for one session, then returns once they are all stored. It
// waits for room under the limit for every group before queueing any, and queues them all under one hold of the lock,
// so the flush their wake starts stores them in one ApplyEngine call. It returns one error per group, in order: nil
// when every op of the group was stored, or the error of its dropped op. A dropped op does not stop the other groups.
// When queueing or waiting fails, it returns a nil slice and that error.
func (w *Writer) CommitAll(ctx context.Context, groups []SessionOps) ([]error, error) {
	if !slices.ContainsFunc(groups, hasOps) {
		return make([]error, len(groups)), nil
	}
	queued, err := w.putAll(ctx, groups)
	if err != nil {
		return nil, err
	}
	errs := make([]error, len(groups))
	for i, results := range queued {
		for _, result := range results {
			if awaitErr := w.await(ctx, result); awaitErr != nil {
				return nil, awaitErr
			}
			if errs[i] == nil {
				errs[i] = result.err
			}
		}
	}
	return errs, nil
}

// put queues ops for session id and returns, for each op, its outcome. A text or consumed-offset op coalesced into a
// queued one returns that op's outcome.
func (w *Writer) put(ctx context.Context, id string, ops []store.EngineOp) ([]*outcome, error) {
	results, err := w.putAll(ctx, []SessionOps{{ID: id, Ops: ops}})
	if err != nil {
		return nil, err
	}
	return results[0], nil
}

// putAll queues the ops of every group and returns, for each group's op, its outcome. A group with an op that counts
// against the limit waits while its session has as many unstored ops as the limit, and no op is queued until no group
// waits. The check and the queueing share one hold of w.mu.
func (w *Writer) putAll(ctx context.Context, groups []SessionOps) ([][]*outcome, error) {
	w.mu.Lock()
	for {
		full := w.fullLocked(groups)
		if full == nil {
			break
		}
		changed := w.changed
		w.mu.Unlock()
		if err := w.waitForRoom(ctx, changed, full.ID); err != nil {
			return nil, err
		}
		w.mu.Lock()
	}
	defer w.mu.Unlock()
	if w.closing {
		return nil, ErrWriterStopped
	}

	results := make([][]*outcome, len(groups))
	for i, group := range groups {
		results[i] = make([]*outcome, 0, len(group.Ops))
		for _, op := range group.Ops {
			results[i] = append(results[i], w.enqueueLocked(group.ID, op))
		}
	}
	// Wake Run to flush what is queued. A wake that finds one pending is absorbed by it.
	select {
	case w.wake <- struct{}{}:
	default:
	}
	return results, nil
}

// waitForRoom waits until changed is closed, Run returns, or ctx ends, and records the time it waited. id names the
// session whose Put waits.
func (w *Writer) waitForRoom(ctx context.Context, changed chan struct{}, id string) error {
	start := w.now()
	defer w.recordWait(ctx, start)
	select {
	case <-changed:
		return nil
	case <-w.stopped:
		return ErrWriterStopped
	case <-ctx.Done():
		return fmt.Errorf("queue ops for session %s: %w", id, ctx.Err())
	}
}

// fullLocked returns the first group whose session has as many unstored ops as the limit, when the group has an op
// that counts against the limit. It returns nil when no group waits. w.mu must be held.
func (w *Writer) fullLocked(groups []SessionOps) *SessionOps {
	for i := range groups {
		group := &groups[i]
		if slices.ContainsFunc(group.Ops, countsAgainstLimit) && w.unstored[group.ID] >= w.limit {
			return group
		}
	}
	return nil
}

// hasOps reports whether group has any ops.
func hasOps(group SessionOps) bool {
	return len(group.Ops) > 0
}

// enqueueLocked appends op to the queue, or coalesces an EngineText or EngineConsumed into the queued one it merges
// with, and returns the outcome of op.
func (w *Writer) enqueueLocked(id string, op store.EngineOp) *outcome {
	if text, ok := op.(store.EngineText); ok {
		if coalesced, done := w.coalesceLocked(id, text); done {
			return coalesced
		}
	}
	var observation *ledger.Execution
	if v, ok := op.(observedOp); ok {
		op, observation = v.EngineOp, &v.observation
	}
	if consumed, ok := op.(store.EngineConsumed); ok && observation == nil {
		if coalesced, done := w.coalesceConsumedLocked(id, consumed); done {
			return coalesced
		}
	}
	result := &outcome{done: make(chan struct{})}
	w.queue = append(w.queue, entry{id: id, op: op, result: result, queued: w.now(), observation: observation})
	if countsAgainstLimit(op) {
		w.unstored[id]++
	}
	return result
}

// coalesceLocked replaces the queued EngineText for the same block with text, when no EngineTextDone or
// EngineTextClear for that session sits between them in the queue.
func (w *Writer) coalesceLocked(id string, text store.EngineText) (*outcome, bool) {
	block := blockOf(text.MessageID, text.Index, text.ParentToolUseID)
	for i := len(w.queue) - 1; i >= 0; i-- {
		queued := &w.queue[i]
		if queued.id != id {
			continue
		}
		if queued.observation != nil {
			return nil, false
		}
		switch prev := queued.op.(type) {
		case store.EngineTextClear:
			return nil, false
		case store.EngineTextDone:
			if blockOf(prev.MessageID, prev.Index, prev.ParentToolUseID) == block {
				return nil, false
			}
		case store.EngineText:
			if blockOf(prev.MessageID, prev.Index, prev.ParentToolUseID) == block {
				queued.op = text
				return queued.result, true
			}
		}
	}
	return nil, false
}

// coalesceConsumedLocked merges consumed into the queued EngineConsumed of the same session, and reports whether it
// did. The merged op takes the later offset, and each optional field takes consumed's value when set. The search stops
// at a queued EngineAdd, EngineLaunch or EngineUntrack of the session: EngineAdd creates the row the offset is written
// to, and EngineLaunch and EngineUntrack reset the offset, so moving consumed back past any one of them would change what
// the store keeps.
func (w *Writer) coalesceConsumedLocked(id string, consumed store.EngineConsumed) (*outcome, bool) {
	for i := len(w.queue) - 1; i >= 0; i-- {
		queued := &w.queue[i]
		if queued.id != id {
			continue
		}
		if queued.observation != nil {
			return nil, false
		}
		switch prev := queued.op.(type) {
		case store.EngineAdd, store.EngineLaunch, store.EngineUntrack:
			return nil, false
		case store.EngineConsumed:
			prev.Consumed = consumed.Consumed
			if consumed.ReplayFrom != nil {
				prev.ReplayFrom = consumed.ReplayFrom
			}
			if consumed.Output != nil {
				prev.Output = consumed.Output
			}
			if consumed.Background != nil {
				prev.Background = consumed.Background
			}
			if consumed.Awaited != nil {
				prev.Awaited = consumed.Awaited
			}
			queued.op = prev
			return queued.result, true
		}
	}
	return nil, false
}

// blockOf names the unfinished-text row of one block.
func blockOf(messageID string, index int, parentToolUseID string) textKey {
	return textKey{messageID: messageID, index: index, parentToolUseID: parentToolUseID}
}

// flush sends every queued op in one ApplyEngine call. An op whose session or step row is gone is dropped, and the
// rest are sent again in the same flush, so it never holds up the others. On any other failure flush puts the ops
// back at the front of the queue to be sent again when the retry timer fires, and returns true. Each flush that stores
// or drops ops wakes the Puts blocked at the limit. Each flush also records the backlog age once it has finished.
func (w *Writer) flush(ctx context.Context) bool {
	defer w.recordBacklog(ctx)
	w.mu.Lock()
	batch := w.queue
	w.queue = nil
	w.inFlight = len(batch) > 0
	w.mu.Unlock()
	if len(batch) == 0 {
		return false
	}

	batch, dropped, err := w.applyBatch(ctx, batch)
	if err == nil && len(batch) > 0 {
		w.observe(ctx, batch)
		w.metrics.SessionPersisted(ctx, w.now().Sub(batch[0].queued))
	}
	w.mu.Lock()
	w.inFlight = false
	for _, queued := range dropped {
		w.settleLocked(queued)
	}
	var stored []store.EngineConsumed
	if err != nil {
		w.keepLocked(ctx, batch, err)
	} else {
		stored = w.storedLocked(ctx, batch)
	}
	if err == nil || len(dropped) > 0 {
		close(w.changed)
		w.changed = make(chan struct{})
	}
	report := w.report
	w.mu.Unlock()
	// The report runs once the flush has stored its ops, and outside mu, so a report that waits on the writer cannot block it.
	if len(stored) > 0 && report != nil {
		report(ctx, stored)
	}
	return err != nil
}

func (w *Writer) applyBatch(ctx context.Context, batch []entry) ([]entry, []entry, error) {
	var dropped []entry
	var err error
	for len(batch) > 0 {
		err = w.applier.ApplyEngine(ctx, opsOf(batch), w.now())
		if errors.Is(err, store.ErrCommitUnknown) {
			w.logger.ErrorContext(ctx, "engine commit unresolved, cannot replay batch", "ops", len(batch), "err", err)
			for _, queued := range batch {
				queued.result.err = err
			}
			dropped = append(dropped, batch...)
			batch = nil
			err = nil
			break
		}
		var opErr *store.EngineOpError
		rowGone := errors.Is(err, store.ErrNoEngineSession) || errors.Is(err, store.ErrNoStep)
		if err == nil || !rowGone || !errors.As(err, &opErr) {
			break
		}
		gone := batch[opErr.Index]
		batch = slices.Delete(batch, opErr.Index, opErr.Index+1)
		w.logger.WarnContext(ctx, "engine op dropped: its session or step row is gone, so it is not retried",
			"session", gone.id, "err", err)
		gone.result.err = fmt.Errorf("op for session %s dropped: %w", gone.id, err)
		dropped = append(dropped, gone)
		err = nil
	}

	return batch, dropped, err
}

// keepLocked puts batch back at the front of the queue, to be sent again, after the store refused it with err. The caller holds mu.
func (w *Writer) keepLocked(ctx context.Context, batch []entry, err error) {
	w.queue = append(batch, w.queue...)
	if !w.failing {
		w.logger.WarnContext(ctx, "engine store write failed; ops kept for retry", "ops", len(batch), "err", err)
	}
	w.failing = true
}

// storedLocked settles the ops of batch, which the store has stored, and returns the consumed offsets they leave (see
// flushedConsumed). The caller holds mu.
func (w *Writer) storedLocked(ctx context.Context, batch []entry) []store.EngineConsumed {
	if w.failing {
		w.logger.InfoContext(ctx, "engine store write recovered", "ops", len(batch))
	}
	w.failing = false
	for _, queued := range batch {
		w.settleLocked(queued)
	}
	return flushedConsumed(batch)
}

// flushedConsumed returns the EngineConsumed that batch leaves stored for each session that it stores one for: the later
// Consumed, and the later ReplayFrom that is set, merged as coalesceConsumedLocked merges them. An EngineAdd or EngineLaunch
// of a session resets its offset, so an offset that batch stored before it is not returned. Sessions are listed in the order
// batch first names them. Only the fields the cursor of a session needs are set.
func flushedConsumed(batch []entry) []store.EngineConsumed {
	var ids []string
	named := map[string]bool{}
	merged := map[string]*store.EngineConsumed{}
	for _, queued := range batch {
		switch op := queued.op.(type) {
		case store.EngineAdd, store.EngineLaunch:
			delete(merged, queued.id)
		case store.EngineConsumed:
			if !named[queued.id] {
				named[queued.id] = true
				ids = append(ids, queued.id)
			}
			cur := merged[queued.id]
			if cur == nil {
				cur = &store.EngineConsumed{ID: queued.id}
				merged[queued.id] = cur
			}
			cur.Consumed = op.Consumed
			if op.ReplayFrom != nil {
				cur.ReplayFrom = op.ReplayFrom
			}
		}
	}
	var stored []store.EngineConsumed
	for _, id := range ids {
		if cur := merged[id]; cur != nil {
			stored = append(stored, *cur)
		}
	}
	return stored
}

// settleLocked closes the outcome of an op that is stored or dropped, and frees its session's slot when it counted
// against the limit. w.mu must be held.
func (w *Writer) settleLocked(e entry) {
	close(e.result.done)
	if countsAgainstLimit(e.op) {
		w.unstored[e.id]--
		if w.unstored[e.id] == 0 {
			delete(w.unstored, e.id)
		}
	}
}

// recordBacklog records the age of the oldest op not yet stored, or 0 when none is queued. flush is its only caller,
// so the queue holds every op not yet stored.
func (w *Writer) recordBacklog(ctx context.Context) {
	w.mu.Lock()
	var age time.Duration
	if len(w.queue) > 0 {
		age = w.now().Sub(w.queue[0].queued)
	}
	w.mu.Unlock()
	w.metrics.WriterBacklog(ctx, age)
}

// recordWait adds the time since start to the writer wait metric.
func (w *Writer) recordWait(ctx context.Context, start time.Time) {
	w.metrics.WriterWaited(ctx, w.now().Sub(start))
}

// await waits for result to settle, or for ctx to end or Run to return without settling it. It returns nil once the op
// is settled, whether stored or dropped; the op's error, when it was dropped, is result.err.
func (w *Writer) await(ctx context.Context, result *outcome) error {
	start := w.now()
	defer w.recordWait(ctx, start)
	select {
	case <-result.done:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("wait for stored ops: %w", ctx.Err())
	case <-w.stopped:
		if isClosed(result.done) {
			return nil
		}
		return ErrWriterStopped
	}
}

// opsOf returns the ops of batch, in order.
func opsOf(batch []entry) []store.EngineOp {
	ops := make([]store.EngineOp, len(batch))
	for i, e := range batch {
		ops[i] = e.op
	}
	return ops
}

// countsAgainstLimit reports whether op counts against a session's limit. The unfinished-text ops, the consumed offset and
// its untrack do not.
func countsAgainstLimit(op store.EngineOp) bool {
	if v, ok := op.(observedOp); ok {
		op = v.EngineOp
	}
	switch op.(type) {
	case store.EngineText, store.EngineTextDone, store.EngineTextClear, store.EngineConsumed, store.EngineUntrack:
		return false
	default:
		return true
	}
}

// isClosed reports whether ch is closed, without blocking.
func isClosed(ch chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}
