package enginehost

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/engine/transport"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/holderhost"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/roles"
	"github.com/joshsymonds/orrery/internal/startctx"
	"github.com/joshsymonds/orrery/internal/store"
)

// restartedReason is the reason a session whose turn was running when orreryd restarted is recorded interrupted with.
const restartedReason = "orreryd restarted during the turn"

// clearTimeout bounds the re-adoption, or the holder.Clear, of one session's holder directory in Reconcile.
const clearTimeout = 10 * time.Second

// holderStopWait bounds each wait for a holder's Stop: the holder's own stop bound, which covers its child's whole stop
// (SIGQUIT, then SIGTERM, then SIGKILL, each after a grace), plus clearTimeout of margin for the host's answer.
const holderStopWait = holder.StopTimeout + clearTimeout

// resumePrompt is the prompt a restart sends to the session of a working turn it interrupted, so that the turn continues
// on the session's Claude id.
const resumePrompt = "Resume working."

// resumedBody is the body of the notice that tells the owner a restart resumed the turn it interrupted.
const resumedBody = "orreryd restarted during the turn; resumed it"

// Reconcile first reads the quiet sessions and holds each from resume (see readQuiet). It then goes through the holder
// directories under the manager's state directory whose session has no pump in this manager. Each such holder is
// re-adopted when its row allows it (see readoptable). A holder that has ended is drained into the store, and its row
// is settled by that drain. A live holder that cannot be attached is stopped first, then drained the same way. A step's
// holder that has ended or cannot be attached is cleared, never drained or stopped. Each other holder is cleared. Then
// it settles the engine rows that have no process in this manager, as a restart leaves them. A re-adopted session is
// live, so its row is left as its replay gave it, except that a session re-adopted from a holder one version older is
// stopped once it is not busy, at its turn's end or at once (see retireLocked), and that stop records nothing. A step's
// stop keeps it in the drained set, and the step stays held (see StepLive). A drained row is settled by its drain. A
// row whose host's holders could not be listed is left as it is, since its holder may still run there. Each other row
// loses its unfinished text. A row whose turn was running, working or waiting, is recorded interrupted with
// restartedReason and no question. A working turn of an engine row whose session has a Claude id is then resumed with
// resumePrompt, unless its session is quiet, its last prompt is resumePrompt already, or the read of the quiet sessions
// failed, and the owner is told of the resume in place of the interruption (see resumable). A step row is settled
// without a notice. A row in any other state keeps its state. No row is removed. A holder that fails to re-adopt, to
// stop, to drain or to clear is logged and its session is cleared, and the rows are settled anyway. The rows that need
// a write are settled in one store transaction, so a row that needs nothing, with no text and no turn running, is not
// written. A write that fails stops no other row. A host that reads unreachable is passed over as one whose holders cannot
// be listed is: its holders are not asked for, and none of its rows is settled, until its reach changes to reachable, when
// each of its sessions is reconciled (see watchHostAdopting). Its remote rows are adopted by their follows meanwhile,
// without waiting on the host, so a host that is away ends no session (see adoptRows). A holder that holds its lock and
// has not answered its attach is waited for only until its re-adoption reports that it waits: Reconcile returns then, and
// that session, its holder and its step are left as they are until the holder answers or its follow settles (see
// readoptHolder). It returns the first read or write error.
func (m *Manager) Reconcile(ctx context.Context) error {
	if err := m.restoreMoves(ctx); err != nil {
		m.placementUnread.Store(true)
		return err
	}
	m.placementUnread.Store(false)
	defer m.calls.enter()()
	quietErr := m.readQuiet(ctx)
	defer m.clearQuietUnread()
	settled, unlisted, err := m.reconcileHolders(ctx)
	if err != nil {
		return errors.Join(quietErr, fmt.Errorf("reconcile sessions: %w", err))
	}
	// The sessions with a pump are taken before the rows are read: a pump that has ended has stored its state before
	// the read, since its exit line waits for the store (see storeLine), and one that runs at the read is left to
	// record its own.
	pumped := m.pumpingIDs()
	// The rows are read once, after the holder pass, since a drain that failed after it recorded lines has changed them.
	rows, err := m.store.EngineSessions(ctx)
	if err != nil {
		return errors.Join(quietErr, fmt.Errorf("reconcile sessions: %w", err))
	}
	m.holdUnlisted(rows, unlisted)
	text, textErr := m.store.EngineTextSessions(ctx)
	firstErr := quietErr
	if textErr != nil {
		firstErr = errors.Join(firstErr, fmt.Errorf("read unfinished text: %w", textErr))
	}
	pending := m.pendingRows(rows, pumped, settled, unlisted, text, textErr)
	groups := make([]SessionOps, len(pending))
	for i, row := range pending {
		groups[i] = SessionOps{ID: row.ID, Ops: settleOps(row)}
	}
	errs, err := m.writer.CommitAll(ctx, groups)
	if err != nil {
		if firstErr != nil {
			return firstErr
		}
		return fmt.Errorf("reconcile sessions: %w", err)
	}
	writeErr := m.notifySettled(ctx, pending, errs)
	if firstErr != nil {
		return firstErr
	}
	return writeErr
}

// readQuiet reads the ids of the quiet sessions from the store and adds each to m.quiet, so that a caller event or cron
// fire to a session that a restart leaves quiet waits for its owner's Say (see Store.QuietSessions). A failed read sets
// quietUnread, so that Reconcile resumes no row, and its error is returned.
func (m *Manager) readQuiet(ctx context.Context) error {
	ids, err := m.store.QuietSessions(ctx)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.quietUnread = err != nil
	for _, id := range ids {
		m.quiet[id] = struct{}{}
	}
	if err != nil {
		return fmt.Errorf("read quiet sessions: %w", err)
	}
	return nil
}

// clearQuietUnread ends the hold that a failed read of the quiet sessions put on resumes, as Reconcile returns.
func (m *Manager) clearQuietUnread() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.quietUnread = false
}

// pendingRows returns the rows Reconcile settles: each row that had no pump in this manager when pumped was taken and
// that the holder pass did not settle, and that has a running turn or unfinished text in text. A row that leftAlone
// leaves, one placed on a host in unlisted or on no host this controller runs sessions on, is not settled. A failed text
// read, textErr, makes every row count as holding text.
func (m *Manager) pendingRows(
	rows []store.EngineRow, pumped, settled, unlisted, text map[string]bool, textErr error,
) []store.EngineRow {
	var pending []store.EngineRow
	for _, row := range rows {
		if pumped[row.ID] || settled[row.ID] || m.leftAlone(row, unlisted) || m.awaitingAttach(row.ID) {
			continue
		}
		if turnRunning(row) || textErr != nil || text[row.ID] {
			pending = append(pending, row)
		}
	}
	return pending
}

// notifySettled tells the owner of each row in rows whose write, in errs, was stored (see resumeOrNotify). errs holds one
// error per row, in order. A row whose write was dropped is not notified, and the first such error is returned.
func (m *Manager) notifySettled(ctx context.Context, rows []store.EngineRow, errs []error) error {
	var firstErr error
	for i, row := range rows {
		if errs[i] != nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("reconcile session %s: %w", row.ID, errs[i])
			}
			continue
		}
		m.resumeOrNotify(ctx, row)
	}
	return firstErr
}

// reconcileHolders goes through the holder directories under the state directory of each host (see holderHosts). The
// holder of each session with no pump in this manager is re-adopted from the host its row names when its row allows it
// (see readoptable), and drained when it has ended, or stopped and drained when it is live but cannot be attached. Each
// holder's row is read on its own, so the pass reads only the rows of the holders it finds, however many rows the store
// holds. A holder whose row names another host, or no host this controller runs sessions on, is left as it is. A step's
// holder is never drained or stopped. Every other holder is cleared, as is one that fails to re-adopt, to stop or to
// drain, and one whose row cannot be read. A drained holder is cleared by its drain's settle (see reconcileRow), since
// a resume there starts a new holder in the same directory. It returns the ids of the sessions whose holder was
// drained, and whose row the drain settled, the names of the hosts whose holders could not be listed, and the first
// error reading a row other than its absence. A host whose holders cannot be listed is logged and passed over, and its
// holders are not visited. A host that reads unreachable, or that is not ready to take work, is passed over the same way,
// without being waited on, and its reach is watched (see watchHostAdopting). A missing holders directory, or an empty
// state directory, has nothing to go through.
func (m *Manager) reconcileHolders(ctx context.Context) (map[string]bool, map[string]bool, error) {
	settled := map[string]bool{}
	unlisted := map[string]bool{}
	var readErr error
	for _, held := range m.holderHosts() {
		// A host that reads unreachable is not asked for its holders, so this pass does not wait on it. Its reach is
		// watched instead, and its sessions are reconciled once it reads reachable again (see watchHostAdopting). Its
		// remote rows are adopted by their follows meanwhile, by that watch, which does not wait on the host (see
		// adoptRows).
		reachable, changed := held.host.Reach()
		if !reachable {
			m.logger.WarnContext(ctx, "host unreachable; its sessions are left as they are", "host", held.name)
			unlisted[held.name] = true
			m.watchHostAdopting(ctx, held, changed)
			continue
		}
		listed, err := sessionsOf(ctx, held)
		if err != nil {
			m.logger.WarnContext(ctx, "read holders dir", "host", held.name, "err", err)
			unlisted[held.name] = true
			// The host reads reachable but its listing was passed over, as a host not yet ready to take work is. Its reach
			// is read again as the watch starts, so a host that reads reachable is reconciled then, its listing answered
			// once it is ready (see reconcileReachable), with no further change of its reach.
			reread := make(chan struct{})
			close(reread)
			m.watchHostAdopting(ctx, held, reread)
			continue
		}
		readErr = errors.Join(readErr, m.reconcileListed(ctx, held, listed, settled))
	}
	return settled, unlisted, readErr
}

// reconcileListed reconciles each session that reconcileHolders visits on held, the ids held lists among them (see holderIDs),
// and records each session whose drain settled its row in settled. It returns the first error reading a row, or the error
// of reading the rows that name held.
func (m *Manager) reconcileListed(
	ctx context.Context, held placedHost, listed []string, settled map[string]bool,
) error {
	ids, err := m.holderIDs(ctx, held, listed)
	if err != nil {
		return err
	}
	isListed := make(map[string]bool, len(listed))
	for _, id := range listed {
		isListed[id] = true
	}
	var readErr error
	for _, id := range ids {
		if m.pumping(id) {
			continue
		}
		drained, rowErr := m.reconcileHolder(ctx, held, id, isListed[id])
		if drained {
			settled[id] = true
		}
		if rowErr != nil && readErr == nil {
			readErr = rowErr
		}
	}
	return readErr
}

// holderIDs returns the ids reconcileHolders reconciles on held, in order: each id listed there and, on a host that does not
// keep its holders' spools here (see spoolHost), each session whose row runs there and is readoptable, since its follow is
// adopted whether or not a holder is listed (see readopt). A failed read of the rows is returned.
func (m *Manager) holderIDs(ctx context.Context, held placedHost, listed []string) ([]string, error) {
	ids := make(map[string]bool, len(listed))
	for _, id := range listed {
		ids[id] = true
	}
	if !readsSpools(held.host) {
		rows, err := m.store.EngineSessions(ctx)
		if err != nil {
			return nil, fmt.Errorf("read engine rows of host %s: %w", held.name, err)
		}
		for _, row := range rows {
			if m.runsOn(row, held) && m.readoptable(row) {
				ids[row.ID] = true
			}
		}
	}
	return slices.Sorted(maps.Keys(ids)), nil
}

// sessionsOf returns the ids that have a holder directory on held. A remote host that is not ready to take work (a
// hostReadier that reads not ready) answers no host op until it is, so a pass does not wait on it and it is not asked:
// it answers with an error that matches holderhost.ErrUnreachable at once, as a host with no open Take did before its work
// waited for it, so the pass that asked leaves the host as it is and watches its reach.
func sessionsOf(ctx context.Context, held placedHost) ([]string, error) {
	if ready, isReady := held.host.(hostReadier); isReady {
		if open, _ := ready.Ready(); !open {
			return nil, fmt.Errorf("list the holders of %s: the host is not ready to take work: %w",
				held.name, holderhost.ErrUnreachable)
		}
	}
	ids, err := held.host.Sessions(ctx)
	if err != nil {
		return nil, fmt.Errorf("list the holders of %s: %w", held.name, err)
	}
	return ids, nil
}

// leftAlone reports whether a pass leaves row as it is. That is so when row's host names no host this controller runs
// sessions on, or when row runs on a host in unlisted, whose holders reconcileHolders could not list: the row's holder may
// still run there, so nothing is settled for it.
func (m *Manager) leftAlone(row store.EngineRow, unlisted map[string]bool) bool {
	place, err := m.hostOf(row)
	return err != nil || unlisted[place.name]
}

// resumeQueue holds the rows a pass settles while it holds a session lock, and the losses it records of rows whose turn was
// running (see tellLost). Each row's resume or notice takes that lock itself (see resumeSession), so the pass runs them once
// it has released the lock (see run).
type resumeQueue struct {
	rows []store.EngineRow
	lost []lostResume
}

// lostResume is a loss a pass recorded of row, whose turn was running, as class says, and whose recovery waits for the pass to
// release its session lock (see tellLost).
type lostResume struct {
	row   store.EngineRow
	class lossClass
}

// run carries out what queue holds, once the pass that filled it has released its session lock: each settled row is resumed or
// noticed (see resumeOrNotify), and each recorded loss is recovered (see resumeLost).
func (queue *resumeQueue) run(ctx context.Context, m *Manager) {
	for _, row := range queue.rows {
		m.resumeOrNotify(ctx, row)
	}
	for _, lost := range queue.lost {
		m.resumeLost(context.WithoutCancel(ctx), lost.row, lost.class, false)
	}
}

// resumeQueueKey is the context key a resumeQueue is carried under.
type resumeQueueKey struct{}

// deferResumes returns a context that carries a new resumeQueue, and the queue itself.
func deferResumes(ctx context.Context) (context.Context, *resumeQueue) {
	queue := &resumeQueue{}
	return context.WithValue(ctx, resumeQueueKey{}, queue), queue
}

// hostWatch records the initial pass separately from later reach changes. Until
// the pass finishes a tracked session may still be waiting for its first visit.
type hostWatch struct {
	cancel   context.CancelFunc
	adopting bool // guarded by Manager.mu
}

// watchHostAdopting starts the goroutine that watches held's host for its reach to change, and reconciles the host each
// time it reads reachable (see watchReach). It is started for a host that a Reconcile pass found unreachable or not
// ready to take work, and its watch first adopts the remote rows of the host by their follows (see adoptRows), which
// the pass does not wait for. changed closes at the next change of the host's reach, as the Reach that read the host
// unreachable or unlisted returned it. A host has one watcher, and no watcher starts once Close has begun. Close cancels
// each watcher, and so each reconcile it runs. The watcher keeps ctx's values, not its cancellation, since it outlives
// the call that starts it. It is not under the start context (see startctx.Leave), so its host work waits for the host
// as it does outside the start.
func (m *Manager) watchHostAdopting(ctx context.Context, held placedHost, changed <-chan struct{}) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, watched := m.watching[held.name]; m.closed || watched {
		return
	}
	ctx, cancel := context.WithCancel(startctx.Leave(context.WithoutCancel(ctx)))
	m.watching[held.name] = &hostWatch{cancel: cancel, adopting: true}
	m.watchers.Add(1)
	go m.watchReach(ctx, held, changed)
}

// adoptBeforeResume runs under the session lock. A send that gets here before
// the host watcher must use the saved replay position. Hold the adoption from
// the outset so resumeOrQueue can persist the message even with the host away.
// The watcher will find either the held adoption or its live pump.
func (m *Manager) adoptBeforeResume(ctx context.Context, row store.EngineRow) bool {
	if !m.readoptable(row) || m.awaitingAttach(row.ID) {
		return false
	}
	place, err := m.hostOf(row)
	if err != nil {
		return false
	}
	m.mu.Lock()
	watch := m.watching[place.name]
	pending := !m.closed && watch != nil && watch.adopting
	m.mu.Unlock()
	if !pending {
		return false
	}
	parent := startctx.Leave(context.WithoutCancel(ctx))
	ado, runCtx := newAdoption(parent, row)
	m.holdAdoption(ado)
	go m.adopt(parent, runCtx, ado, row, false)
	return true
}

// adoptRows adopts, by their follows, the sessions whose rows run on held and are readoptable, as readopt adopts a remote
// session whether or not its host is reachable or ready: the follow is queued, and the adoption waits for no more of the
// host than its replay of the stdout already consumed (see readopt). Each row is adopted under its session lock, and its
// resumes are queued until the lock is released (see reconcileSessionOnReach). A row whose session has a pump is left to it.
// A failed read of the rows is logged.
func (m *Manager) adoptRows(ctx context.Context, held placedHost) {
	rows, err := m.store.EngineSessions(ctx)
	if err != nil {
		m.logger.WarnContext(ctx, "read engine rows", "host", held.name, "err", err)
		return
	}
	for _, row := range rows {
		if !m.runsOn(row, held) || !m.readoptable(row) {
			continue
		}
		if m.checkOpen() != nil {
			return
		}
		passCtx, queue := deferResumes(ctx)
		lock := m.lockSession(row.ID)
		// A send can have adopted this session since the snapshot.
		if m.pumping(row.ID) {
			m.unlockSession(row.ID, lock)
			continue
		}
		_, rowErr := m.reconcileHolder(passCtx, held, row.ID, false)
		m.unlockSession(row.ID, lock)
		queue.run(ctx, m)
		if rowErr != nil {
			m.logger.WarnContext(ctx, "adopt session", "session", row.ID, "err", rowErr)
		}
	}
}

// watchReach first adopts the host's remote rows (see adoptRows), then waits for each change of held's reach, and
// reconciles the host whenever it reads reachable and is ready to take work (see awaitHostReady). It ends when ctx
// ends.
func (m *Manager) watchReach(ctx context.Context, held placedHost, changed <-chan struct{}) {
	defer m.watchers.Done()
	m.adoptRows(ctx, held)
	m.mu.Lock()
	m.watching[held.name].adopting = false
	m.mu.Unlock()
	for {
		select {
		case <-changed:
		case <-ctx.Done():
			return
		}
		var reachable bool
		reachable, changed = held.host.Reach()
		if reachable && awaitHostReady(ctx, held.host, changed) {
			m.reconcileReachable(ctx, held)
		}
	}
}

// hostReadier is a host that tells when it is ready to take work, as fleethost.Host does. A host heard again reads
// reachable before it can take work: its heartbeat and its Take arrive apart, and its work waits until its Take opens. A
// host that is not a hostReadier takes work whenever it is reachable.
type hostReadier interface {
	Ready() (bool, <-chan struct{})
}

// awaitHostReady waits until host, which read reachable, is ready to take work, and reports true then. It reports false
// when reach, the channel of the host's next change of reach, closes first, so the caller reads the host's reach again,
// or when ctx ends.
func awaitHostReady(ctx context.Context, host holderhost.Host, reach <-chan struct{}) bool {
	readier, ok := host.(hostReadier)
	if !ok {
		return true
	}
	for {
		ready, changed := readier.Ready()
		if ready {
			return true
		}
		select {
		case <-changed:
		case <-reach:
			return false
		case <-ctx.Done():
			return false
		}
	}
}

// reconcileReachable settles held's sessions once its host reads reachable. It lists the holders the host has, then
// handles each session that has a holder there, and each row that runs on the host, one at a time (see
// reconcileSessionOnReach). The listing is not checked for the host's readiness first: a host's work waits for the host,
// so the listing is answered once the host is ready to take work, and this reconcile needs no further change of the
// host's reach. A host whose holders cannot be listed is left for the next change of its reach. It stops once the manager
// has closed.
func (m *Manager) reconcileReachable(ctx context.Context, held placedHost) {
	if m.checkOpen() != nil {
		return
	}
	ids, err := held.host.Sessions(ctx)
	if err != nil {
		m.logger.WarnContext(ctx, "read holders dir", "host", held.name, "err", err)
		return
	}
	rows, err := m.store.EngineSessions(ctx)
	if err != nil {
		m.logger.WarnContext(ctx, "read engine rows", "host", held.name, "err", err)
		return
	}
	text, err := m.store.EngineTextSessions(ctx)
	if err != nil {
		m.logger.WarnContext(ctx, "read unfinished text", "host", held.name, "err", err)
		return
	}
	holders := make(map[string]bool, len(ids))
	for _, id := range ids {
		holders[id] = true
	}
	handled := maps.Clone(holders)
	for _, row := range rows {
		if m.runsOn(row, held) {
			handled[row.ID] = true
		}
	}
	for _, id := range slices.Sorted(maps.Keys(handled)) {
		if m.checkOpen() != nil {
			return
		}
		m.reconcileSessionOnReach(ctx, held, id, holders[id], text)
	}
}

// reconcileSessionOnReach settles session id on held, as Reconcile does, under the session lock (see lockSession).
// That is the lock a resume of the session takes, so the pass and a resume never start the session's process together.
// holder reports whether held lists a holder for id, and text holds the sessions with unfinished text. The rows the
// pass settles are resumed or noticed once the lock is released, since a resume takes the lock. A step that Reconcile
// held for its host, and whose holder did not come back, is ended once the lock is released (see exitLost).
func (m *Manager) reconcileSessionOnReach(
	ctx context.Context, held placedHost, id string, holder bool, text map[string]bool,
) {
	passCtx, queue := deferResumes(ctx)
	lock := m.lockSession(id)
	m.settleOnReach(passCtx, queue, held, id, holder, text)
	lost := m.releaseUnlisted(ctx, id)
	m.unlockSession(id, lock)
	queue.run(ctx, m)
	if lost {
		m.exitLost(id)
	}
}

// stepHolderLost is the reason a held step is ended with when its holder did not come back once its host read
// reachable.
const stepHolderLost = "the step's holder did not come back when its host read reachable"

// holdUnlisted holds the step rows of rows that a host in unlisted keeps, as Reconcile leaves them: each is held live
// for its loop (see StepLive), since its holder may still run on that host. A row of another kind, and a row on a host
// this controller runs no session on, is not held.
func (m *Manager) holdUnlisted(rows []store.EngineRow, unlisted map[string]bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, row := range rows {
		if row.Kind != store.KindStep {
			continue
		}
		if place, err := m.hostOf(row); err == nil && unlisted[place.name] {
			m.unlisted[row.ID] = true
		}
	}
}

// releaseUnlisted drops the hold that holdUnlisted put on the step id, once the pass for its host has settled it. It
// reports whether the step was held, has no pump now, is not waiting for its holder's answer, and is not limited, so its
// holder did not come back and the step is lost. A limited step is not lost for that: its holder was the process released
// at its usage limit, and the resume that follows starts the next process (see releasedStep). A step whose limit cannot be
// read is not lost either, and the read error is logged.
func (m *Manager) releaseUnlisted(ctx context.Context, id string) bool {
	m.mu.Lock()
	held := m.unlisted[id]
	delete(m.unlisted, id)
	m.mu.Unlock()
	if !held || m.pumping(id) || m.awaitingAttach(id) {
		return false
	}
	step, err := m.store.Step(ctx, id)
	if err != nil {
		m.logger.WarnContext(ctx, "read step of an unlisted holder", "session", id, "err", err)
		return false
	}
	return !step.LoopLimited
}

// stepEndedWaiting is the reason a held step is ended with when its holder ended while its re-attach waited for the holder's answer. The
// step's loop ends it engine_restarted with this reason (see restartedObserver).
const stepEndedWaiting = "its holder ended while its re-attach waited"

// errEndedWaiting is the cause of a held re-adoption of a step whose follow settled while the attach of the holder waited (see
// settledWhileWaiting). It is carried with errHolderEnded, so readoptOutcome ends the step as an ended holder's, and endUnsettledHeld
// tells the step why.
var errEndedWaiting = errors.New(stepEndedWaiting)

// restartedObserver is a StepObserver that ends its step engine_restarted when its process ended while its restart waited (see
// exitObserver). A StepObserver without it is told the same reason as Exited.
type restartedObserver interface {
	ExitedRestarted(reason string)
}

// exitLost tells the observer of the step id that its process ended on its own, with stepHolderLost, so the step's loop ends it
// failed. It is called off the session lock, since the loop may take that lock to act. A step with no observer is left as it is.
func (m *Manager) exitLost(id string) {
	m.exitObserver(id, stepHolderLost, false)
}

// exitObserver tells the observer of the step id that its process ended on its own with reason. When restarted is set, an observer that
// is a restartedObserver ends its step engine_restarted with reason; any other is told reason as Exited. It is called off the session lock,
// since the loop may take that lock to act. A step with no observer is left as it is.
func (m *Manager) exitObserver(id, reason string, restarted bool) {
	m.mu.Lock()
	observer := m.stepObservers[id]
	m.mu.Unlock()
	if observer == nil {
		return
	}
	if ended, ok := observer.(restartedObserver); ok && restarted {
		ended.ExitedRestarted(reason)
		return
	}
	observer.Exited(reason)
}

// settleOnReach is the work of reconcileSessionOnReach under the lock. A session with a pump is left to it. A holder listed
// for id is re-adopted, drained or cleared as reconcileHolder does, and a drain queues its row. Then a row that still has a
// running turn or unfinished text is settled as Reconcile settles it, and queued for its resume or notice.
func (m *Manager) settleOnReach(
	ctx context.Context, queue *resumeQueue, held placedHost, id string, holder bool, text map[string]bool,
) {
	if m.pumping(id) {
		return
	}
	drained, err := m.reconcileHolder(ctx, held, id, holder)
	if err != nil {
		m.logger.WarnContext(ctx, "reconcile session", "session", id, "err", err)
		return
	}
	if drained || m.pumping(id) || m.awaitingAttach(id) {
		return
	}
	row, err := m.store.EngineSession(ctx, id)
	switch {
	case errors.Is(err, store.ErrNoEngineSession):
		return
	case err != nil:
		m.logger.WarnContext(ctx, "read engine row", "session", id, "err", err)
		return
	}
	if !m.runsOn(row, held) || (!turnRunning(row) && !text[id]) {
		return
	}
	if commitErr := m.writer.Commit(ctx, id, settleOps(row)...); commitErr != nil {
		m.logger.WarnContext(ctx, "reconcile session", "session", id, "err", commitErr)
		return
	}
	queue.rows = append(queue.rows, row)
}

// reconcileHolder reconciles the session id on held, as reconcileHolders describes. listed reports whether held lists a holder
// for id. A readoptable row is adopted whether or not a holder is listed, so a remote session whose holder is absent is
// adopted and its follow settles the answer (see readopt). It reports whether the holder was drained and its row settled,
// and the error of reading the row, unless the row is absent. A failed follow can find a holder after the initial listing,
// or on a host that could not be listed (see clearDetached).
func (m *Manager) reconcileHolder(ctx context.Context, held placedHost, id string, listed bool) (bool, error) {
	// A re-adoption that waits for its holder's answer holds the session as it is, so neither it nor its holder is adopted
	// again, settled or cleared (see readoptHolder).
	if m.awaitingAttach(id) {
		return false, nil
	}
	row, rowErr := m.store.EngineSession(ctx, id)
	if rowErr == nil && !m.runsOn(row, held) {
		m.logger.WarnContext(ctx, "holder is not on its session's host", "session", id, "host", held.name)
		return false, nil
	}
	if rowErr == nil && m.readoptable(row) {
		readopted, settled, err := m.readoptUnreleased(ctx, row, listed)
		if err != nil {
			return false, err
		}
		if readopted {
			return false, nil
		}
		if settled {
			return true, nil
		}
	}
	if listed {
		m.clearHolder(ctx, held.host, id, clearTimeout)
	}
	if rowErr == nil || errors.Is(rowErr, store.ErrNoEngineSession) {
		return false, nil
	}
	return false, fmt.Errorf("read engine row %s: %w", id, rowErr)
}

// readoptUnreleased re-adopts the holder of row as readoptHolder does, unless row is a limited step, whose holder was released
// and is not re-adopted (see releasedStep). listed reports whether the host lists the holder. It reports what readoptHolder
// reports, and an error only when the step cannot be read.
func (m *Manager) readoptUnreleased(
	ctx context.Context, row store.EngineRow, listed bool,
) (readopted, settled bool, err error) {
	released, err := m.releasedStep(ctx, row)
	if err != nil || released {
		return false, false, err
	}
	readopted, settled = m.readoptHolder(ctx, row, listed)
	return readopted, settled, nil
}

// releasedStep reports whether row is a step stored limited. Its process was released at its usage limit, so a holder the
// host lists for it is that released process, and the step's next process is the one a resume starts. Such a holder is
// not re-adopted: its exit would reach the step once a resume has run, and it would end the step. The row's step is read
// from the store, so a resume that has cleared the limit is seen by the pass that follows it.
func (m *Manager) releasedStep(ctx context.Context, row store.EngineRow) (bool, error) {
	if row.Kind != store.KindStep {
		return false, nil
	}
	step, err := m.store.Step(ctx, row.ID)
	if err != nil {
		return false, fmt.Errorf("read step %s: %w", row.ID, err)
	}
	return step.LoopLimited, nil
}

// holderHosts returns the hosts whose holders Reconcile goes through: each host of Config.Hosts, the controller's own among
// them, in the order their names sort.
func (m *Manager) holderHosts() []placedHost {
	hosts := make([]placedHost, 0, len(m.hosts))
	for _, name := range slices.Sorted(maps.Keys(m.hosts)) {
		hosts = append(hosts, placedHost{name: name, host: m.hosts[name]})
	}
	return hosts
}

// runsOn reports whether row's session runs on held, the host one of its holders was found on. A row whose host names
// no host this controller runs sessions on runs on none.
func (m *Manager) runsOn(row store.EngineRow, held placedHost) bool {
	place, err := m.hostOf(row)
	return err == nil && place.name == held.name
}

// readoptable reports whether the holder of row's session may be re-adopted. Row must be tracked by a launch and be neither
// stopped nor failed. An engine row is then re-adopted. A step row is re-adopted only when ExpectStep registered an observer
// for its id. An untracked row, a stopped or failed row, and a step with no expected observer are cleared instead.
func (m *Manager) readoptable(row store.EngineRow) bool {
	if !row.Tracked || row.State == stateStopped || row.State == stateFailed {
		return false
	}
	switch row.Kind {
	case store.KindEngine:
		return true
	case store.KindStep:
		return m.expectsStep(row.ID)
	}
	return false
}

// readoptHolder re-adopts the session of row from its holder on the host row names, and reports whether the session was re-adopted and
// whether it was drained and its row settled. The re-adoption runs as an adoption (see adopt), and readoptHolder waits for it until it
// registers live, settles, or is held: its process reports an attach wait (see holdAdoption), or it has not settled by the end of
// clearTimeout. A held re-adoption leaves its session waiting for the holder's answer, so readoptHolder reports it re-adopted, and the
// rest of the re-adoption runs with no deadline, until the holder answers or its follow settles (see awaitingAttach). No deadline clears
// or ends the session of a holder that holds its lock. listed reports whether the host lists the holder, which a held re-adoption clears
// itself if it then fails. The outcome of a settled re-adoption is the one readoptOutcome gives.
func (m *Manager) readoptHolder(ctx context.Context, row store.EngineRow, listed bool) (readopted, drained bool) {
	ado, runCtx := newAdoption(ctx, row)
	ado.mu.Lock()
	ado.timer = time.AfterFunc(clearTimeout, func() { m.holdAdoption(ado) })
	ado.mu.Unlock()
	// The re-adoption outlives this call, so it runs outside the start context (see startctx.Leave), and its host work
	// waits for the host as it does outside the start.
	go m.adopt(startctx.Leave(ctx), startctx.Leave(runCtx), ado, row, listed)
	select {
	case <-ado.heldCh:
	case <-ado.doneCh:
	}
	return ado.result()
}

// adoption is one re-adoption of a holder, which adopt runs on its own goroutine for readoptHolder. The ctx readopt runs under is cancelled
// when the caller's ctx ends, until the re-adoption is held (see holdAdoption). heldCh closes once it is held, and doneCh once it has
// settled. mu guards the fields below: held is set with heldCh, and returned once readopt has returned, after which it is not held. process
// is the process readopt attached, and readopted and drained are the outcome finish records.
type adoption struct {
	id     string
	row    store.EngineRow
	cancel context.CancelFunc
	// stopParent ends the cancel that the end of the caller's ctx makes, and timer the deadline. Both are stopped once the re-adoption is
	// held or settles.
	stopParent func() bool
	timer      *time.Timer
	heldCh     chan struct{}
	doneCh     chan struct{}
	// left closes once the re-adoption has ended and is no longer held as waiting (see leaveAttachWait).
	left chan struct{}

	mu        sync.Mutex
	held      bool
	returned  bool
	process   holderhost.Process
	readopted bool
	drained   bool
	// noticeOn is set while the owner's notice of the wait since noticeSince is armed or sent, and noticeStop stops its timer while it is
	// armed (see watchUnanswered).
	noticeOn    bool
	noticeSince time.Time
	noticeStop  func() bool

	// handoff guards sealed, stopped and settling. sealed is set once the re-adoption has read the prompts its session is owed (see
	// sealPrompts), after which no prompt is queued for the session (see queueWaiting). stopped is set while Stop ends the holder of a
	// waiting session (see stopWaiting), so the re-adoption settles nothing. settling is set once the re-adoption has returned and begins to
	// settle its session (see adopt), so the session is no longer waited for, and Stop waits for the settle instead of ending the holder.
	handoff  sync.Mutex
	sealed   bool
	stopped  bool
	settling bool
}

// newAdoption returns the adoption of row's session, and the ctx its re-adoption runs under. That ctx is cancelled when parent ends, until
// the re-adoption is held. It keeps parent's values and not its cancellation, since a held re-adoption outlives the call that starts it.
func newAdoption(parent context.Context, row store.EngineRow) (*adoption, context.Context) {
	ado := &adoption{
		id: row.ID, row: row, heldCh: make(chan struct{}), doneCh: make(chan struct{}), left: make(chan struct{}),
	}
	ctx, cancel := context.WithCancel(context.WithoutCancel(parent))
	ado.cancel = cancel
	ado.stopParent = context.AfterFunc(parent, cancel)
	return ado, ctx
}

// adopt re-adopts the session of row from its holder under ctx, and settles it. parent is the ctx readoptHolder was called with. readopt
// returns once it has registered the session live, has settled it, or has been cancelled, and from then on the re-adoption is not held. A
// re-adoption that was not held settles on parent, as readoptHolder always did, and its caller reads the outcome. A held one has no caller
// left: it settles with the outcome of readoptOutcome, runs the resumes that outcome queues holding no lock, and clears its holder if the
// host confirms it is present (see settleHeld). A held re-adoption that Close ends records nothing (see Close).
func (m *Manager) adopt(parent, ctx context.Context, ado *adoption, row store.EngineRow, listed bool) {
	err := m.readopt(ctx, row, ado)
	ado.mu.Lock()
	held := ado.held
	ado.returned = true
	ado.mu.Unlock()
	switch {
	case !held:
		// No wait was held, so none records a reason now. A reason an earlier manager stored for a wait it ended is cleared here, so the
		// session that re-adopts without waiting does not list that wait (see recordWait).
		m.clearWait(context.WithoutCancel(parent), row.ID)
		readopted, drained := m.readoptOutcome(parent, row, err)
		// The caller clears listed holders. A follow can also find one before
		// listing succeeds; Detach leaves its old child running on replay failure.
		if !listed && !readopted && !drained && ctx.Err() == nil {
			m.clearDetached(parent, ado)
		}
		ado.finish(readopted, drained)
	case m.checkOpen() != nil:
		ado.finish(false, false)
	case !ado.beginSettle():
		// Stop ends the holder and records the session stopped (see stopWaiting), so nothing settles here.
		m.clearWait(context.WithoutCancel(parent), row.ID)
		ado.finish(false, false)
	default:
		// The wait's reason is cleared before the session settles, so the settle's own reason, if it stores one, is what the row keeps.
		m.clearWait(context.WithoutCancel(parent), row.ID)
		m.settleHeld(context.WithoutCancel(parent), ado, row, listed, err)
	}
	ado.cancel()
	m.leaveAttachWait(ado)
}

// clearDetached retires an unlisted holder left running by Detach. A follow
// can be queued while the host is away. Confirm the directory is present
// before clearing it, and never wait for an absent host to come back.
func (m *Manager) clearDetached(ctx context.Context, ado *adoption) {
	if ado.process == nil { // readopt returned before it obtained a follow
		return
	}
	place, err := m.hostOf(ado.row)
	if err != nil || !hostReachable(place.host) {
		return
	}
	listCtx, cancel := context.WithTimeout(ctx, clearTimeout)
	defer cancel()
	ids, err := sessionsOf(listCtx, place)
	if err != nil {
		m.logger.WarnContext(ctx, "check detached holder", "session", ado.id, "err", err)
		return
	}
	if slices.Contains(ids, ado.id) {
		m.clearHolder(ctx, place.host, ado.id, clearTimeout)
	}
}

// settleHeld settles the held re-adoption ado of row, whose readopt returned err once it was no longer held. It runs the outcome
// readoptOutcome gives err, with the resumes that outcome queues run here, since the caller of readoptHolder has returned. A confirmed holder
// that is not re-adopted is cleared here, as readoptHolder's caller clears one otherwise. When the re-adoption is neither re-adopted nor
// drained, its step is told its process ended (see endUnsettledHeld), and its engine session is settled as settleOnReach settles one (see
// settleHeldRow).
func (m *Manager) settleHeld(ctx context.Context, ado *adoption, row store.EngineRow, listed bool, err error) {
	ctx, queue := deferResumes(ctx)
	readopted, drained := m.readoptOutcome(ctx, row, err)
	if !readopted && !drained {
		if !listed {
			m.clearDetached(ctx, ado)
		}
		m.endUnsettledHeld(ctx, row, listed, queue, err)
	}
	ado.finish(readopted, drained)
	queue.run(ctx, m)
}

// endUnsettledHeld ends the held re-adoption of row, which neither re-adopted row's session nor drained it, and whose readopt returned err.
// A listed holder is cleared, as readoptHolder's caller clears one. A step's observer is told its process ended: with stepEndedWaiting,
// engine_restarted, when its holder ended while its re-attach waited (see errEndedWaiting), and with stepHolderLost otherwise (see
// exitLost). An engine session is settled (see settleHeldRow), with its resume or notice queued in queue.
func (m *Manager) endUnsettledHeld(
	ctx context.Context, row store.EngineRow, listed bool, queue *resumeQueue, err error,
) {
	if listed {
		if place, hostErr := m.hostOf(row); hostErr == nil {
			m.clearHolder(ctx, place.host, row.ID, clearTimeout)
		}
	}
	if row.Kind == store.KindStep {
		if errors.Is(err, errEndedWaiting) {
			m.exitObserver(row.ID, stepEndedWaiting, true)
			return
		}
		m.exitLost(row.ID)
		return
	}
	m.settleHeldRow(ctx, row.ID, queue)
}

// settleHeldRow settles the engine session id, whose held re-adoption neither re-adopted it nor drained it, as settleOnReach settles a
// session under its session lock: the session is read again from the store, and a session with a pump is left to it. One whose turn is
// running or whose text is unfinished is committed with settleOps, and queued in queue for its resume or notice. The lock is released before
// the caller runs those, since a resume takes it.
func (m *Manager) settleHeldRow(ctx context.Context, id string, queue *resumeQueue) {
	lock := m.lockSession(id)
	defer m.unlockSession(id, lock)
	if m.pumping(id) {
		return
	}
	row, err := m.store.EngineSession(ctx, id)
	switch {
	case errors.Is(err, store.ErrNoEngineSession):
		return
	case err != nil:
		m.logger.WarnContext(ctx, "read engine row", "session", id, "err", err)
		return
	}
	text, err := m.store.EngineTextSessions(ctx)
	if err != nil {
		m.logger.WarnContext(ctx, "read unfinished text", "session", id, "err", err)
		return
	}
	if !turnRunning(row) && !text[id] {
		return
	}
	if commitErr := m.writer.Commit(ctx, id, settleOps(row)...); commitErr != nil {
		m.logger.WarnContext(ctx, "reconcile session", "session", id, "err", commitErr)
		return
	}
	queue.rows = append(queue.rows, row)
}

// finish records the outcome of ado, and ends its wait for the caller, if the caller has not returned, and its timers.
func (ado *adoption) finish(readopted, drained bool) {
	ado.mu.Lock()
	defer ado.mu.Unlock()
	ado.readopted, ado.drained = readopted, drained
	if ado.timer != nil {
		ado.timer.Stop()
	}
	ado.stopParent()
	close(ado.doneCh)
}

// result returns the outcome that readoptHolder reports for ado: the session is re-adopted once ado is held, and otherwise the outcome
// finish recorded.
func (ado *adoption) result() (readopted, drained bool) {
	ado.mu.Lock()
	defer ado.mu.Unlock()
	if ado.held {
		return true, false
	}
	return ado.readopted, ado.drained
}

// isHeld reports whether ado is held (see holdAdoption).
func (ado *adoption) isHeld() bool {
	ado.mu.Lock()
	defer ado.mu.Unlock()
	return ado.held
}

// attachWait returns the attach wait that the process of ado reports, and the channel that closes at its next change (see processWait).
func (ado *adoption) attachWait() (hostexec.AttachWait, <-chan struct{}) {
	ado.mu.Lock()
	process := ado.process
	ado.mu.Unlock()
	return processWait(process)
}

// processWait returns the attach wait that process reports, and the channel that closes at its next change. A process that reports no
// wait reads as attached, and has no channel.
func processWait(process holderhost.Process) (hostexec.AttachWait, <-chan struct{}) {
	waiter, ok := process.(hostexec.AttachWaiter)
	if !ok {
		return hostexec.AttachWait{}, nil
	}
	return waiter.AttachWait()
}

// settledWhileWaiting reports whether the follow of process has settled while its attach waited, so that its holder ended before
// the holder answered. A process that reports no wait is not a waiting follow, so it reports false. A follow that reports its wait
// is read until the wait resolves: an attach that is reported ends it as attached (false), and the settle of the follow drops the
// wait, which then reads with no channel (true). A ctx that ends first reports false.
func settledWhileWaiting(ctx context.Context, process holderhost.Process) bool {
	if _, waits := process.(hostexec.AttachWaiter); !waits {
		return false
	}
	for {
		wait, changed := processWait(process)
		if changed == nil {
			return true
		}
		if !wait.Waiting {
			return false
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return false
		}
	}
}

// heldStepEnded reports whether row is a step whose held re-adoption ado settles as its follow settled while the attach of process
// waited, so that the step ends as its holder ended (see settledWhileWaiting).
func heldStepEnded(ctx context.Context, ado *adoption, row store.EngineRow, process holderhost.Process) bool {
	return row.Kind == store.KindStep && ado.isHeld() && settledWhileWaiting(ctx, process)
}

// attached records process as the process of ado, which readopt has attached, and watches its attach wait when it reports one (see
// watchWait).
func (m *Manager) attached(ctx context.Context, ado *adoption, process holderhost.Process) {
	ado.mu.Lock()
	ado.process = process
	ado.mu.Unlock()
	if waiter, ok := process.(hostexec.AttachWaiter); ok {
		go m.watchWait(startctx.Leave(context.WithoutCancel(ctx)), ado, waiter)
	}
}

// watchWait holds ado once waiter reports an attach wait (see holdAdoption), and records the wait as its session's reason, since the wait's
// start (see recordWait). When the holder answers, its reason is cleared as the attach ends (see answerWait), and the watch clears it once
// more when it sees the wait end (see clearWait). It also arms or ends the owner's notice of that wait (see watchUnanswered). It watches
// until ado has settled and no live session runs its process. A re-adoption that registers its session live settles while the holder may
// still withhold its answer, so the wait goes on being watched while that session's pump runs, and ends with the pump (see liveDone). The
// notice ends with the watch. A process that reports no wait is only waited for until the watch ends. Its writes keep ctx's values, not its
// cancellation, since a held re-adoption outlives the call that starts it.
func (m *Manager) watchWait(ctx context.Context, ado *adoption, waiter hostexec.AttachWaiter) {
	ctx = context.WithoutCancel(ctx)
	defer ado.cancelNotice()
	settled := ado.doneCh
	var pumped <-chan struct{}
	waiting := false
	for {
		wait, changed := waiter.AttachWait()
		switch {
		case wait.Waiting && !waiting:
			waiting = true
			if m.holdAdoption(ado) {
				m.recordWait(ctx, ado)
			}
		case !wait.Waiting && waiting:
			waiting = false
			m.clearWait(ctx, ado.id)
		}
		m.watchUnanswered(ctx, ado, wait)
		select {
		case <-changed:
		case <-settled:
			settled = nil
			if pumped = m.liveDone(ado); pumped == nil {
				return
			}
		case <-pumped:
			return
		}
	}
}

// holdAdoption holds ado, which is not yet settled, as waiting for its holder's answer: it has reported an attach wait, or it has not
// settled by the end of clearTimeout (see readoptHolder). Its session is then held (see awaitingAttach) until ado settles, and its re-adoption
// runs with no deadline: a cancel of the caller's ctx no longer reaches it. A hold made once Close has begun is cancelled at once, since Close
// ends each waiting re-adoption. Nothing is held once ado has returned from readopt. It reports whether ado is held when it returns.
func (m *Manager) holdAdoption(ado *adoption) bool {
	ado.mu.Lock()
	defer ado.mu.Unlock()
	if ado.returned {
		return false
	}
	if ado.held {
		return true
	}
	ado.held = true
	if ado.timer != nil {
		ado.timer.Stop()
	}
	ado.stopParent()
	close(ado.heldCh)
	m.mu.Lock()
	closing := m.closed
	if !closing {
		m.attachWaits[ado.id] = ado
	}
	m.mu.Unlock()
	if closing {
		ado.cancel()
	}
	return true
}

// recordWait stores the reason of ado's session, that its re-adoption waits for its holder's answer since the start of the wait its
// process reports now (see AwaitingHolderReason). Only the reason is written, so the session keeps its state. It is written under ado's
// handoff, and only while the re-adoption has not begun to settle its session, Stop has not begun on it, and the holder has not answered
// the wait since watchWait read it. The check of the wait is made here, under the handoff, so a write never lands after the answer's
// clear (see answerWait).
func (m *Manager) recordWait(ctx context.Context, ado *adoption) {
	ado.handoff.Lock()
	defer ado.handoff.Unlock()
	if ado.settling || ado.stopped {
		return
	}
	wait, _ := ado.attachWait()
	if !wait.Waiting {
		return
	}
	m.setReason(ctx, ado.id, AwaitingHolderReason(wait.Since))
}

// answerWait clears the reason of ado's session once its holder has answered its attach, so that the session is not registered live
// with the reason of the wait still on its row (see awaitAttached). It runs under ado's handoff, so a recordWait that read the wait
// before the answer has either stored its reason before this clear, or finds the answer and stores nothing.
func (m *Manager) answerWait(ctx context.Context, ado *adoption) {
	ado.handoff.Lock()
	defer ado.handoff.Unlock()
	m.clearWait(context.WithoutCancel(ctx), ado.id)
}

// clearWait clears the reason that recordWait stored for session id, once its wait has ended. A reason that is not a wait's is left as it
// is, since a settle of the session may have stored one. The reason is read first, and the clear is then stored only while the reason is
// still a wait's: the store checks the reason again in the same step that clears it (see store.EngineClearReason), so a settle's reason
// that is stored between the read and the clear is never cleared.
func (m *Manager) clearWait(ctx context.Context, id string) {
	if m.closing() {
		return
	}
	row, err := m.store.EngineSession(ctx, id)
	if err != nil {
		if !errors.Is(err, store.ErrNoEngineSession) {
			m.logger.WarnContext(ctx, "read session reason", "session", id, "err", err)
		}
		return
	}
	if !IsAwaitingHolderReason(row.Reason) {
		return
	}
	wrote := func() {}
	if m.clearHeld != nil {
		wrote = m.clearHeld(id)
	}
	err = m.writer.Commit(ctx, id, store.EngineClearReason{ID: id, Prefix: awaitingReasonPrefix})
	wrote()
	if err != nil && !errors.Is(err, store.ErrNoEngineSession) {
		m.logger.WarnContext(ctx, "clear session reason", "session", id, "err", err)
	}
}

// setReason stores reason as the reason of session id, or clears the reason when it is "", and returns once it is stored. It writes nothing
// once the manager has closed, since Close records nothing for a waiting re-adoption (see Close). A failed write is logged.
func (m *Manager) setReason(ctx context.Context, id, reason string) {
	if m.closing() {
		return
	}
	changes := store.EngineChanges{Reason: &reason}
	if err := m.writer.Commit(ctx, id, store.EngineSet{ID: id, Changes: changes}); err != nil {
		m.logger.WarnContext(ctx, "record session reason", "session", id, "err", err)
	}
}

// closing reports whether Close has begun.
func (m *Manager) closing() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.closed
}

// beginStop marks that Stop ends the holder of ado's session (see stopWaiting). It reports false, marking nothing, once the re-adoption
// has begun to settle its session, since the session is then settled and not waited for.
func (ado *adoption) beginStop() bool {
	ado.handoff.Lock()
	defer ado.handoff.Unlock()
	if ado.settling {
		return false
	}
	ado.stopped = true
	return true
}

// setStopped clears the mark beginStop set, when the holder could not be ended, so the re-adoption settles its session as it would.
func (ado *adoption) setStopped(stopped bool) {
	ado.handoff.Lock()
	defer ado.handoff.Unlock()
	ado.stopped = stopped
}

// beginSettle marks that the re-adoption settles its session (see adopt). It reports false, marking nothing, once Stop has begun ending the
// holder, which then settles nothing.
func (ado *adoption) beginSettle() bool {
	ado.handoff.Lock()
	defer ado.handoff.Unlock()
	if ado.stopped {
		return false
	}
	ado.settling = true
	return true
}

// isSettling reports whether the re-adoption has begun to settle its session (see beginSettle).
func (ado *adoption) isSettling() bool {
	ado.handoff.Lock()
	defer ado.handoff.Unlock()
	return ado.settling
}

// attachWaitsLocked returns the re-adoptions that wait for their holders' answers. The caller holds m.mu.
func (m *Manager) attachWaitsLocked() []*adoption {
	waiting := make([]*adoption, 0, len(m.attachWaits))
	for _, ado := range m.attachWaits {
		waiting = append(waiting, ado)
	}
	return waiting
}

// awaitingAttach reports whether the re-adoption of session id is held as waiting for its holder's answer (see holdAdoption). Such a session
// is not settled, cleared, stopped or killed, and a step of it counts as live (see StepLive).
func (m *Manager) awaitingAttach(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, waiting := m.attachWaits[id]
	return waiting
}

// leaveAttachWait ends the waiting of ado, once ado has settled, so its session is no longer held as waiting. It closes ado's left, which
// a caller that waits on the session's holder waits for (see awaitEnded).
func (m *Manager) leaveAttachWait(ado *adoption) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.attachWaits[ado.id] == ado {
		delete(m.attachWaits, ado.id)
		// A Goal may have become ready during the wait. An idle holder
		// produces no turn end to wake the scheduler after registration.
		if !m.closed {
			m.wakeCron(ado.id)
		}
	}
	close(ado.left)
}

// stopWaiting stops session id, whose re-adoption ado waits for its holder's answer, as Stop stops a live session. A holder that holds its
// lock and has not answered its attach gives no answer to a stop, so it is killed as a holder that gave no answer is (see killUnanswered),
// and the re-adoption, which settles nothing once stopped, ends with the holder. A re-adoption that has begun to settle its session is
// waited for instead, and the holder is not touched. Once the re-adoption has ended, a session that went live is stopped as a live one is,
// and any other is recorded stopped, with its text and unsent prompts discarded, and its holder directory cleared (see recordStoppedWait).
// A failed kill of the holder is returned with the wait unchanged, so the session still waits.
//
// lock is the session lock Stop holds for id. The re-adoption may need that lock to settle its session, so stopWaiting releases it while it
// waits for the re-adoption to end, and takes it again before it records the session, so the caller's unlock still holds.
func (m *Manager) stopWaiting(ctx context.Context, id string, ado *adoption, lock *sync.Mutex) error {
	row, err := m.engineRow(ctx, id)
	if err != nil {
		return fmt.Errorf("stop session %s: %w", id, err)
	}
	place, err := m.hostOf(row)
	if err != nil {
		return fmt.Errorf("stop session %s: %w", id, err)
	}
	if ado.beginStop() {
		killCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), clearTimeout)
		err = place.host.Kill(killCtx, id)
		cancel()
		if err != nil {
			ado.setStopped(false)
			return fmt.Errorf("kill holder of session %s: %w", id, err)
		}
	}
	lock.Unlock()
	<-ado.left
	lock.Lock()
	m.mu.Lock()
	live := m.sessions[id]
	m.mu.Unlock()
	if live != nil {
		return m.stopLive(ctx, live)
	}
	return m.recordStoppedWait(ctx, place, row)
}

// recordStoppedWait records the session of row stopped once its re-adoption has ended without settling it (see stopWaiting), with its
// unfinished text removed, each prompt it has not sent discarded, and each owner message it is owed discarded, as stopLive records a live
// session stopped. It then clears the holder directory on its host, once the host is reachable, as clearStopped does.
func (m *Manager) recordStoppedWait(ctx context.Context, place placedHost, row store.EngineRow) error {
	stopped := stateStopped
	ops := []store.EngineOp{
		store.EngineTextClear{ID: row.ID}, store.EnginePromptsDiscard{ID: row.ID}, store.EngineOwedDiscard{ID: row.ID},
		store.EngineSet{ID: row.ID, Changes: store.EngineChanges{State: &stopped}},
	}
	if err := m.writer.Commit(ctx, row.ID, ops...); err != nil {
		return fmt.Errorf("stop session %s: record it stopped: %w", row.ID, err)
	}
	if row.Kind != store.KindStep {
		m.changed(ctx, row.ID)
	}
	if hostReachable(place.host) {
		m.clearHolder(context.WithoutCancel(ctx), place.host, row.ID, clearTimeout)
	}
	return nil
}

// readoptOutcome settles the session of row once its re-adoption has returned err, and reports what readoptHolder reports. When the
// holder has ended, it settles the session instead: a holder on a remote host that its host reports gone, or that wrote no
// exit record, is lost (see drainOrLose), and any other ended holder is drained from the lines its follow pushed (see
// registerErr). A live holder that cannot be attached is stopped, then drained. A step's holder that has ended or cannot
// be attached is left for the caller to clear, neither drained nor stopped; one that gave no answer (holder.ErrNoAnswer)
// is killed first, so the clear does not ask it to stop and wait out the same silence again. A failure is logged, and the
// holder is left for the caller to clear. A holder that has ended or cannot be attached counts one holder loss. It reports
// whether the session was re-adopted, and whether it was drained and its row settled.
func (m *Manager) readoptOutcome(ctx context.Context, row store.EngineRow, err error) (readopted, drained bool) {
	if holderEnded(err) {
		m.metrics.HolderLost(ctx)
	}
	switch {
	case err == nil:
		return true, false
	case errors.Is(err, errStepRunning):
		// The step's live process owns the holder, so the holder is left as it is, not cleared.
		return true, false
	case row.Kind == store.KindStep && errors.Is(err, holder.ErrNoAnswer):
		m.killUnanswered(ctx, row)
		return false, false
	case row.Kind == store.KindStep && holderEnded(err):
		return false, false
	case errors.Is(err, holder.ErrGone), errors.Is(err, holder.ErrNoExitRecord):
		return false, m.drainOrLose(ctx, row, err)
	case errors.Is(err, errHolderEnded):
		return false, m.drainFollowed(ctx, row, settledEnd(err))
	case errors.Is(err, holder.ErrUnattachable):
		return false, m.stopThenDrain(ctx, row, err)
	default:
		m.logger.WarnContext(ctx, "re-adopt session", "session", row.ID, "err", err)
		return false, false
	}
}

// errHolderEnded is the settlement of a follow whose holder ended with an exit record, or whose stdout ended, and which the
// host did not report gone. Its session is drained: the holder is on the host, and its lines are recorded (see registerErr).
var errHolderEnded = errors.New("holder ended")

func holderGone(err error) bool { return errors.Is(err, holder.ErrGone) }

// holderEnded reports whether err is the end of a holder, or its loss, that readopt returns: the host reports it gone, or
// unattachable, or with no exit record, or the holder ended with an exit record.
func holderEnded(err error) bool {
	return holderGone(err) || errors.Is(err, holder.ErrUnattachable) ||
		errors.Is(err, holder.ErrNoExitRecord) || errors.Is(err, errHolderEnded)
}

// stopThenDrain stops the live holder of row on its host, which could not be attached, bounded by holderStopWait of its
// own, then drains the session as a gone holder. attachErr is why the attach failed. A holder that gave no answer
// (holder.ErrNoAnswer) is killed at once with the host's Kill, since asking it to stop would only wait out the same
// silence again; that Kill is bounded by clearTimeout. Any other holder is asked with the host's Stop, which kills it
// when it does not answer. A failed stop is logged, and the holder is left for the caller to clear. It reports whether
// the row was settled by the drain.
func (m *Manager) stopThenDrain(ctx context.Context, row store.EngineRow, attachErr error) bool {
	place, err := m.hostOf(row)
	if err != nil {
		m.logger.WarnContext(ctx, "stop unattachable holder", "session", row.ID, "err", err)
		return false
	}
	stop, bound := place.host.Stop, holderStopWait
	if errors.Is(attachErr, holder.ErrNoAnswer) {
		stop, bound = place.host.Kill, clearTimeout
	}
	stopCtx, cancel := context.WithTimeout(ctx, bound)
	defer cancel()
	if err = stop(stopCtx, row.ID); err != nil {
		m.logger.WarnContext(ctx, "stop unattachable holder", "session", row.ID, "err", err)
		return false
	}
	return m.drainGone(ctx, row)
}

// stopUnattached stops the holder of row's session on the host of row, which the host reports cannot be attached, as
// stopThenDrain stops one: the Kill when the holder gave no answer (holder.ErrNoAnswer), since a Stop would wait out the same
// silence again, else the Stop. The Kill is bounded by clearTimeout, the Stop by holderStopWait. It reports whether the
// holder was stopped. A failure is logged, and the holder is left as it is.
func (m *Manager) stopUnattached(ctx context.Context, row store.EngineRow, attachErr error) bool {
	place, err := m.hostOf(row)
	if err != nil {
		m.logger.WarnContext(ctx, "stop unattachable holder", "session", row.ID, "err", err)
		return false
	}
	stop, bound := place.host.Stop, holderStopWait
	if errors.Is(attachErr, holder.ErrNoAnswer) {
		stop, bound = place.host.Kill, clearTimeout
	}
	// The pump's context may have ended with the close of the manager, which does not end the stop of the holder.
	stopCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), bound)
	defer cancel()
	if err = stop(stopCtx, row.ID); err != nil {
		m.logger.WarnContext(ctx, "stop unattachable holder", "session", row.ID, "err", err)
		return false
	}
	return true
}

// followedEnd is the end of a session whose holder a remote follow carries: exit is the exit the follow settled the session
// with, and record is the holder's exit record as its process reports it, found when the holder wrote one.
type followedEnd struct {
	exit   session.Exited
	record holder.Exit
	found  bool
}

// followedEndOf returns the end of a followed session whose exit is exit, with the exit record process reports for it.
func followedEndOf(exit session.Exited, process holderhost.Process) *followedEnd {
	record, found := process.Exit()
	return &followedEnd{exit: exit, record: record, found: found}
}

// recordsExit reports whether the end records the child's own exit: the holder's exit record says the child ended on its own,
// the reason drain applies to a spool (see drain). A stopped or limited child, or one with no record, records nothing.
func (e *followedEnd) recordsExit() bool {
	return e != nil && e.found && e.record.Reason == holder.ReasonExited
}

// endedError is the settlement of a follow whose holder ended with an exit record, or whose stdout ended (see registerErr). It is
// errHolderEnded, and carries the end the follow settled with, so the drain of the session records the child's exit.
type endedError struct {
	id  string
	end *followedEnd
}

func (e *endedError) Error() string {
	return fmt.Sprintf("register session %s: its holder ended: %v", e.id, errHolderEnded)
}

// Is reports whether target is errHolderEnded, so errors.Is finds it through an endedError.
func (e *endedError) Is(target error) bool {
	return target == errHolderEnded
}

// settledEnd returns the end of the followed session that err settled with, or nil when err is not an endedError.
func settledEnd(err error) *followedEnd {
	var ended *endedError
	if errors.As(err, &ended) {
		return ended.end
	}
	return nil
}

// drainGone drains the session of row from its ended holder on the host of row. A failure is logged. It reports whether the row was
// settled by the drain.
func (m *Manager) drainGone(ctx context.Context, row store.EngineRow) bool {
	return m.drainHolder(ctx, row, nil)
}

// drainFollowed drains the session of row from its holder, which a remote follow carried and which ended as end says. A failure is
// logged. It reports whether the row was settled by the drain.
func (m *Manager) drainFollowed(ctx context.Context, row store.EngineRow, end *followedEnd) bool {
	return m.drainHolder(ctx, row, end)
}

// drainHolder drains the session of row from its ended holder, with end, the end of a followed holder, nil for any other. A followed
// holder whose child ended on its own has that exit recorded before the drain (see recordEnded). A failure is logged. It reports whether
// the row was settled by the drain.
func (m *Manager) drainHolder(ctx context.Context, row store.EngineRow, end *followedEnd) bool {
	if err := m.recordEnded(ctx, row, end); err != nil {
		m.logger.WarnContext(ctx, "record exit of session", "session", row.ID, "err", err)
		return false
	}
	if err := m.drain(ctx, row); err != nil {
		m.logger.WarnContext(ctx, "drain session", "session", row.ID, "err", err)
		return false
	}
	return true
}

// recordEnded records, as a spool's drain does (see drain), the exit of the child of a followed holder that ended on its own, so
// the row settles failed with the child's reason or stopped, not as a holder that ended with nothing to say. It writes nothing for
// an end that does not record an exit (see followedEnd.recordsExit), for a host that reads its spools here, or for a holder its host
// no longer lists, which drain loses instead.
func (m *Manager) recordEnded(ctx context.Context, row store.EngineRow, end *followedEnd) error {
	if !end.recordsExit() {
		return nil
	}
	place, err := m.hostOf(row)
	if err != nil {
		return err
	}
	if readsSpools(place.host) {
		return nil
	}
	recordCtx := context.WithoutCancel(ctx)
	absent, err := m.holderAbsent(recordCtx, place, row.ID)
	if err != nil {
		return err
	}
	if absent {
		return nil
	}
	rec := savedRecorder(row)
	if err = m.writer.Commit(recordCtx, row.ID, rec.exitedOps(exitChanges(end.exit))...); err != nil {
		return fmt.Errorf("record exit of session %s: %w", row.ID, err)
	}
	return nil
}

// drainEnded drains the session id that the pump of a session re-adopted over a remote follow has just ended, with end, the end its
// follow settled with (see drainsOnExit). The pump has recorded every line the holder spooled, and it does not record the exit as the
// child's own exit would, so the session's row is read as it stands now. A holder the host reports unattachable is stopped first, as
// stopThenDrain stops one; any other is drained as a gone holder is (see drainGone). A row that cannot be read is logged, since no drain
// runs.
func (m *Manager) drainEnded(ctx context.Context, id string, end *followedEnd) {
	row, err := m.engineRow(ctx, id)
	if err != nil {
		m.logger.WarnContext(ctx, "read session before its drain", "session", id, "err", err)
		return
	}
	if errors.Is(end.exit.ExitErr, holder.ErrUnattachable) {
		m.stopThenDrain(ctx, row, end.exit.ExitErr)
		return
	}
	m.drainFollowed(ctx, row, end)
}

// readopt re-adopts the session of row from its holder on the host row names. It reads the spec the session is
// registered with, attaches the holder at row's replay-from, replays the stdout from there to row's consumed offset,
// and registers the session live, primed from that replay (see prime). It owes the session the prompts the previous
// controller left unanswered (see owedPrompts). A holder one version older than the controller's is re-adopted as well,
// but its session is draining, so it is retired once no turn runs (see retireLocked); a step is retired at its
// hand-off and enters the drained set. A failure after the holder is attached ends the session with Detach, which
// leaves the holder running for the caller to clear. The attach bound is the manager's attachTimeout, when it is not
// zero and the host takes one. The process readopt attaches is recorded on ado, which watches its attach wait (see attached).
func (m *Manager) readopt(ctx context.Context, row store.EngineRow, ado *adoption) error {
	place, err := m.hostOf(row)
	if err != nil {
		return err
	}
	sp, err := m.readoptSpec(ctx, row)
	if err != nil {
		return err
	}
	sp.host, sp.hostName = place.host, place.name
	if timer, ok := place.host.(attachTimer); ok {
		timer.SetAttachTimeout(m.attachTimeout)
	}
	process, written, err := place.host.Reattach(ctx, row.ID, row.ReplayFrom, m.holderVersion)
	if err != nil {
		return fmt.Errorf("attach holder of session %s: %w", row.ID, err)
	}
	m.attached(ctx, ado, process)
	owed, err := m.owedPrompts(ctx, row.ID, written)
	if err != nil {
		return errors.Join(err, process.Detach())
	}
	draining := process.Version() == m.holderVersion-1
	sess, lines, err := sp.readopt(ctx, process, row, session.ReadoptOptions{
		From: row.ReplayFrom, Consumed: row.Consumed, Written: written, Owed: owed,
	}, false)
	if err != nil {
		return replayErr(row.ID, process, err)
	}
	// A held step whose follow settled while its attach waited is not registered: the step ends as its holder ended, with
	// errEndedWaiting (see endUnsettledHeld), and its session is detached as a failed register is.
	if heldStepEnded(ctx, ado, row, process) {
		return errors.Join(fmt.Errorf("session %s: %w: %w", row.ID, errEndedWaiting, errHolderEnded), sess.Detach())
	}
	// The writes of the session's prime wait for its host, which a host that is away answers only once it is back. So once ctx
	// ends, as the close of the manager ends the watch that re-adopts the session, the session is detached, and its writes end.
	stop := context.AfterFunc(ctx, func() {
		if detachErr := sess.Detach(); detachErr != nil {
			m.logger.WarnContext(ctx, "detach session ended with its re-adoption", "session", row.ID, "err", detachErr)
		}
	})
	defer stop()
	rec := savedRecorder(row)
	re := &readoption{
		row: row, lines: lines, written: written, draining: draining, followed: !sp.step && !readsSpools(place.host),
		process: process, ado: ado,
	}
	// A session whose holder has not answered its attach is not registered until it answers: the wait is held (see watchWait), so the
	// session is left as it is meanwhile, however little the replay needed of its holder. Its wait's reason is cleared as it answers.
	if err = m.awaitAttached(ctx, ado, process); err != nil {
		return errors.Join(err, sess.Detach())
	}
	if _, err = m.register(ctx, sess, row.ID, row.Dir, sp, rec, re); err != nil {
		if re.followed && followSettles(err) {
			// The detach that ctx's end starts would close the settled follow's lines short, so it is taken off before they are
			// read. Had it run already, the lines are not all readable, and the adoption fails as any other does.
			if !stop() {
				return errors.Join(
					fmt.Errorf("session %s was detached before its settled follow was read: %w", row.ID, ctx.Err()),
					sess.Detach(),
				)
			}
			return m.endFollowed(ctx, row, sess, lines, process, err)
		}
		return errors.Join(registerErr(row.ID, process, err), sess.Detach())
	}
	return nil
}

// awaitAttached waits until process, the followed holder of ado, has answered its attach, if it reports an attach wait (see
// hostexec.AttachWaiter). A session is registered only once its holder answers, since its writes go to the holder, and the wait's reason
// is cleared (see answerWait) before it is registered, so a live session never shows the reason of a wait its holder has answered. The
// wait is not bounded here: the re-adoption it is part of is held while it lasts (see watchWait), so the caller is not held up by it. It
// returns an error wrapping ctx's when ctx ends first.
func (m *Manager) awaitAttached(ctx context.Context, ado *adoption, process holderhost.Process) error {
	for {
		wait, changed := processWait(process)
		if !wait.Waiting {
			m.answerWait(ctx, ado)
			return nil
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return fmt.Errorf("wait for the holder's answer: %w", ctx.Err())
		}
	}
}

// followSettles reports whether a register or a write that failed with err failed because its follow had settled: a write to
// a settled follow fails as gone, and a settled stdout ends as the transport's stdout end.
func followSettles(err error) bool {
	return holderGone(err) || errors.Is(err, transport.ErrStdoutEnded)
}

// endFollowed settles the session of row, a remote session re-adopted over its follow, whose register failed once the follow
// had settled (see followSettles). The register started no pump, so the lines the settled follow pushed past row's consumed
// offset are read here and recorded as a pump records them, each once, before the row settles: the settle clears the holder's
// directory, so a line not recorded would be lost. The lines of a settled follow are finite, so they are read to the end of
// the stream, as drain reads a spool, with the record path not ended by ctx. The exit line the session ends with is not a line
// of the holder's output, so it is not recorded. Then the settlement is read from the follow's word (see registerErr).
func (m *Manager) endFollowed(
	ctx context.Context,
	row store.EngineRow,
	sess *session.Attached,
	lines []session.Line,
	process holderhost.Process,
	cause error,
) error {
	recordCtx := context.WithoutCancel(ctx)
	live := replaySession(row, sess)
	reply, err := m.replayCalls(recordCtx, live, live.rec, row.ID, lines)
	if err != nil {
		return errors.Join(err, registerErr(row.ID, process, cause), sess.Detach())
	}
	for line := range sess.Lines() {
		if !exitLine(line) {
			reply = m.recordLine(recordCtx, live, live.rec, line, reply)
		}
	}
	return errors.Join(registerErr(row.ID, process, cause), sess.Detach())
}

// exitLine reports whether line is the exit a session's stream ends with, whose only event is the process's exit.
func exitLine(line session.Line) bool {
	for _, event := range line.Events {
		if _, exited := event.(session.Exited); exited {
			return true
		}
	}
	return false
}

// settler is a process that reports when its follow has settled with the host's word, as a remote session's follow process
// does (see fleethost.followProcess).
type settler interface {
	Settled() <-chan struct{}
}

// replayErr is the error of the replay of session id on process that failed with err. A replay whose stream ended because the
// follow settled, before it reached the row's consumed offset, failed for the host's word on the holder, which process.Wait
// reports, so that word is returned as registerErr returns it: a holder the host reports gone or with no exit record is lost
// (see drainOrLose), and one it cannot attach is stopped and drained. The word is read only once the follow has settled, so
// the read never waits. Any other failure is returned as the replay's.
func replayErr(id string, process holderhost.Process, err error) error {
	replay := fmt.Errorf("replay session %s: %w", id, err)
	settled, ok := process.(settler)
	if !ok || !errors.Is(err, transport.ErrStdoutEnded) {
		return replay
	}
	select {
	case <-settled.Settled():
	default:
		return replay
	}
	word := process.Wait()
	if errors.Is(word, holder.ErrUnattachable) || errors.Is(word, holder.ErrGone) ||
		errors.Is(word, holder.ErrNoExitRecord) {
		return fmt.Errorf("%w; its follow settled before the replay reached its consumed offset: %w", replay, word)
	}
	return replay
}

// registerErr is the error of a register of session id on process that failed with err. A write to a follow that has settled
// fails as gone, or, when the settled stdout cannot give its ack, as the stdout's end (see followSettles). Then the follow's
// settlement is the host's word, which process.Wait reports: a holder the host cannot attach is stopped and drained (see
// readoptHolder), a holder the host reports gone or with no exit record is lost (see drainOrLose), and any other settlement is
// an ended holder, which is drained (see errHolderEnded). Any other error is returned as it is.
func registerErr(id string, process holderhost.Process, err error) error {
	if !followSettles(err) {
		return fmt.Errorf("register session %s: %w", id, err)
	}
	word := process.Wait()
	switch {
	case errors.Is(word, holder.ErrUnattachable):
		return fmt.Errorf("follow of session %s settled with its holder unattachable: %w", id, word)
	case errors.Is(word, holder.ErrGone):
		return fmt.Errorf("follow of session %s settled with its holder gone: %w", id, word)
	case errors.Is(word, holder.ErrNoExitRecord):
		return fmt.Errorf("follow of session %s settled with no exit record: %w", id, word)
	}
	exit := session.Exited{ExitErr: word, Stderr: process.Stderr()}
	return &endedError{id: id, end: followedEndOf(exit, process)}
}

// owedPrompts returns how many prompts the previous controller wrote to the holder of session id that no later stored turn
// end answers, and which the re-adopted session did not send. It is the store's count less the prompts sendUnwritten sends,
// since Prompt counts those itself, and never below 0. written holds the write ids the holder has applied.
func (m *Manager) owedPrompts(ctx context.Context, id string, written []string) (int, error) {
	unanswered, err := m.store.HolderPromptsUnanswered(ctx, id)
	if err != nil {
		return 0, fmt.Errorf("count prompts of session %s no turn end answers: %w", id, err)
	}
	prompts, err := m.store.HolderPrompts(ctx, id)
	if err != nil {
		return 0, fmt.Errorf("read prompts of session %s: %w", id, err)
	}
	return max(unanswered-len(unwrittenPrompts(prompts, written)), 0), nil
}

// A controller can restart partway through the history scan before
// the store has retired the carried prompts. Trimmed spools have long
// since finished setup and never need a second scan.
func (m *Manager) readoptSession(ctx context.Context, row store.EngineRow, saved spawnSpec) (spawnSpec, error) {
	if saved.harness != roles.HarnessCodex {
		return saved, nil
	}
	if saved.threadID == "" {
		saved.appendSystemPrompt = activityHint
		if err := m.handoff(ctx, row, &saved); err != nil {
			return spawnSpec{}, err
		}
	} else if row.ReplayFrom == 0 {
		owed, err := m.store.OwedPrompts(ctx, row.ID)
		if err != nil {
			return spawnSpec{}, fmt.Errorf("read owed prompts of session %s: %w", row.ID, err)
		}
		saved.carried = carriedPrompts(owed)
	}
	return saved, nil
}

// readoptSpec restores a running process's protocol from its row, even if its role
// has since changed or disappeared. A native step needs its schema for every new turn.
func (m *Manager) readoptSpec(ctx context.Context, row store.EngineRow) (spawnSpec, error) {
	saved := savedSelection(row)
	if err := roles.CheckHarness(saved.harness); err != nil {
		return spawnSpec{}, fmt.Errorf("readopt session %s: %w", row.ID, err)
	}
	if row.Kind != store.KindStep {
		return m.readoptSession(ctx, row, saved)
	}
	step, err := m.store.Step(ctx, row.ID)
	if err != nil {
		return spawnSpec{}, fmt.Errorf("read step %s: %w", row.ID, err)
	}
	m.mu.Lock()
	observer := m.stepObservers[row.ID]
	m.mu.Unlock()
	sp, err := m.stepSpawn(
		StepSession{
			ID:       row.ID,
			Agent:    step.Agent,
			Agents:   step.Agents,
			Schema:   step.Schema,
			ReadOnly: step.ReadOnlyFilesystem(),
			Observer: observer,
		},
	)
	if err != nil && !errors.Is(err, roles.ErrNoRole) {
		return spawnSpec{}, err
	}
	if sp.harness != saved.harness {
		sp = spawnSpec{
			agent: step.Agent, schema: step.Schema, readOnly: step.ReadOnlyFilesystem(), step: true, observer: observer,
		}
	}
	sp.harness, sp.threadID = saved.harness, saved.threadID
	if row.Harness != "" {
		sp.model, sp.effort = saved.model, saved.effort
	}
	return sp, nil
}

// expectsStep reports whether ExpectStep registered an observer for the step id.
func (m *Manager) expectsStep(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.stepObservers[id] != nil
}

// attachTimer is a host whose attach bound can be set, as holderhost.Local's is. A host that cannot take one attaches
// within the bound its own transport sets.
type attachTimer interface {
	SetAttachTimeout(d time.Duration)
}

// killUnanswered kills the holder of row's session on the host of row, which gave no answer to its attach, bounded by
// clearTimeout. A failed kill is logged, and the clear that follows stops the holder as it stops any other.
func (m *Manager) killUnanswered(ctx context.Context, row store.EngineRow) {
	place, err := m.hostOf(row)
	if err != nil {
		m.logger.WarnContext(ctx, "kill unanswering holder", "session", row.ID, "err", err)
		return
	}
	killCtx, cancel := context.WithTimeout(ctx, clearTimeout)
	defer cancel()
	if err = place.host.Kill(killCtx, row.ID); err != nil {
		m.logger.WarnContext(ctx, "kill unanswering holder", "session", row.ID, "err", err)
	}
}

// clearHolder clears the holder directory of session id on host within bound. A failed clear is logged with
// the session's name.
func (m *Manager) clearHolder(ctx context.Context, host holderhost.Host, id string, bound time.Duration) {
	clearCtx, cancel := context.WithTimeout(ctx, bound)
	defer cancel()
	if err := host.Clear(clearCtx, id); err != nil {
		m.logger.WarnContext(ctx, "clear holder", "session", id, "err", err)
	}
}

// clearStopped clears the holder directory of live's session on the host that ran it, once its process has stopped,
// so the host keeps no directory of a session that has ended. The clear is not cut short by ctx. On a reachable host the
// stop is only stored, so holderStopWait covers both waiting for the stop and removing the directory (see Host.Clear).
// A host that reads unreachable cannot answer the clear, so the clear is not sent: the stop stays stored and the directory
// stays until Reconcile lists it when the host reads reachable again, which clears a stopped row's holder (see
// reconcileHolder). So a stop of a session on an absent host ends its row at once.
func (m *Manager) clearStopped(ctx context.Context, live *liveSession) {
	if !hostReachable(live.host) {
		return
	}
	m.clearHolder(context.WithoutCancel(ctx), live.host, live.id, holderStopWait)
}

// pumpingIDs returns the ids of the sessions that a pump in this manager is still running (see pumping).
func (m *Manager) pumpingIDs() map[string]bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	ids := make(map[string]bool, len(m.sessions)+len(m.stopping))
	for id := range m.sessions {
		ids[id] = true
	}
	for id := range m.stopping {
		ids[id] = true
	}
	return ids
}

// pumping reports whether a pump in this manager is still running the session with id: the session is live, or it is
// retired and its pump has not ended (see retireLocked). Such a pump records the session's state itself, so Reconcile
// leaves its row and holder to that pump.
func (m *Manager) pumping(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, live := m.sessions[id]
	_, stopping := m.stopping[id]
	return live || stopping
}

// ExpectStep registers observer for the step id before Reconcile. Reconcile re-adopts the holder of the step as a live
// step that hands its events, turn ends and exit to observer. A step with no registered observer has its holder cleared
// instead. A nil observer leaves the step with no observer.
func (m *Manager) ExpectStep(id string, observer StepObserver) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.stepObservers[id] = observer
}

// StepLive reports whether this manager holds the step id for its loop: a live step session, a drained one kept for its
// next Continue (see retireLocked), a step Reconcile held for a host it could not list (see holdUnlisted), or a step whose
// holder is waiting for its answer (see readoptHolder). A step held for a host it could not list is held until its host
// reads reachable, when its holder is re-adopted, or the step is ended as lost.
func (m *Manager) StepLive(id string) bool {
	// A settling adoption stays registered until after it tells the observer of the
	// exit. Check the handoff before m.mu, then look for a successful registration.
	if m.waitingAttach(id) {
		return true
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	live, ok := m.sessions[id]
	return (ok && live.step) || m.kept[id] != nil || m.unlisted[id]
}

// reconcileRow settles row in one write as a restart leaves it (see settleOps), and untracks it, since its holder has ended
// (see store.EngineUntrack). The drain of its holder on host has read that holder to its end, so the holder directory is
// cleared on host next, before a resume starts a new holder in it. Then the owner is told of the row's interruption, or the row is resumed (see resumeOrNotify). A pass that carries a
// resumeQueue has the row queued instead, since its resume takes the lock the pass holds (see reconcileSessionOnReach). It
// returns the error of the write.
func (m *Manager) reconcileRow(ctx context.Context, host holderhost.Host, row store.EngineRow) error {
	ops := append(settleOps(row), store.EngineUntrack{ID: row.ID})
	if err := m.writer.Commit(ctx, row.ID, ops...); err != nil {
		return fmt.Errorf("reconcile session %s: %w", row.ID, err)
	}
	m.clearHolder(ctx, host, row.ID, clearTimeout)
	if queue, ok := ctx.Value(resumeQueueKey{}).(*resumeQueue); ok {
		queue.rows = append(queue.rows, row)
		return nil
	}
	m.resumeOrNotify(ctx, row)
	return nil
}

// settleOps returns the ops that settle row as a restart leaves it: its unfinished text is removed, each prompt its holder had
// not started is discarded (see store.EngineUnstartedDiscard), and when its turn was running it is recorded interrupted with
// restartedReason and no question.
func settleOps(row store.EngineRow) []store.EngineOp {
	textClear := store.EngineTextClear{ID: row.ID}
	discard := store.EngineUnstartedDiscard{ID: row.ID}
	if !turnRunning(row) {
		return []store.EngineOp{textClear, discard}
	}
	interrupted := stateInterrupted
	question := ""
	reason := restartedReason
	return []store.EngineOp{textClear, discard, store.EngineSet{ID: row.ID,
		Changes: store.EngineChanges{State: &interrupted, Question: &question, Reason: &reason}}}
}

// turnRunning reports whether the turn of row was running: its row is working or waiting.
func turnRunning(row store.EngineRow) bool {
	return row.State == string(protocol.StateWorking) || row.State == string(protocol.StateWaiting)
}

// resumeOrNotify tells the owner that the turn of row, which the settle write has stored, was interrupted by the restart,
// when row is an engine row whose turn was running. A step row sends no notice. A row that resumable accepts is resumed
// instead, and its resume notice replaces the interruption's.
func (m *Manager) resumeOrNotify(ctx context.Context, row store.EngineRow) {
	if !turnRunning(row) || row.Kind != store.KindEngine {
		return
	}
	if m.resumable(ctx, row) {
		m.resumeInterrupted(ctx, row)
		return
	}
	m.notify(ctx, row.ID, row.Dir, stateInterrupted, restartedReason)
}

// resumable reports whether row, an engine row whose turn was running, is resumed rather than only interrupted. Its turn
// must have been working, not waiting for an answer, and its session must have a Claude id to resume. Reconcile holds
// it from resume when it is quiet, or when the read of the quiet sessions failed (see resumeHeld). Its last prompt must
// not be resumePrompt already, so that a turn a restart interrupts again after its resume is interrupted, not resumed
// again. A prompt that cannot be read leaves the turn interrupted.
func (m *Manager) resumable(ctx context.Context, row store.EngineRow) bool {
	if row.State != string(protocol.StateWorking) || savedThread(row) == "" || m.resumeHeld(row.ID) {
		return false
	}
	prompts, err := m.store.HolderPrompts(ctx, row.ID)
	if err != nil {
		m.logger.WarnContext(ctx, "read prompts of session", "session", row.ID, "err", err)
		return false
	}
	return len(prompts) == 0 || prompts[len(prompts)-1].Text != resumePrompt
}

// resumeHeld reports whether Reconcile holds the session id from resume: the session is quiet, or the read of the quiet
// sessions failed, so that no session is known to be quiet and none is resumed.
func (m *Manager) resumeHeld(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, quiet := m.quiet[id]
	return quiet || m.quietUnread || m.isMoving(id)
}

// resumeInterrupted resumes the session of row with resumePrompt, after the settle write of row is stored, so the resume
// starts from the interrupted row. The resume's notice replaces the interruption's. A resume refused before it starts a
// process leaves the row interrupted, and the interruption's notice stands. A resume whose spawn or send fails records the
// session failed and notifies that failure itself, so no interruption notice follows it.
func (m *Manager) resumeInterrupted(ctx context.Context, row store.EngineRow) {
	err := m.sayAs(ctx, SayRequest{ID: row.ID, Text: resumePrompt}, store.PromptSenderEngine)
	if err == nil {
		m.notify(ctx, row.ID, row.Dir, stateInterrupted, resumedBody)
		return
	}
	m.logger.WarnContext(ctx, "resume interrupted session", "session", row.ID, "err", err)
	after, readErr := m.engineRow(ctx, row.ID)
	if readErr != nil {
		m.logger.WarnContext(ctx, "read session after resume", "session", row.ID, "err", readErr)
	}
	if readErr == nil && after.State == stateFailed {
		return
	}
	m.notify(ctx, row.ID, row.Dir, stateInterrupted, restartedReason)
}
