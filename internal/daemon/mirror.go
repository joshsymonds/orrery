package daemon

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/tmuxctl"
)

// mirrorLockWait bounds how long a sync or tidy waits for the store to open and then for the mirror lock, so a hook
// never waits on the mirror for longer. One that waits longer is deferred: it runs once the store is open and the lock
// is free.
const mirrorLockWait = 200 * time.Millisecond

// mirrorBusyWait is how long the drain waits before it reruns a sync or tidy whose store write failed busy, so a store
// that Litestream holds is tried again about once each busy timeout plus this, and a drain over a store that refuses
// writes at once does not spin.
const mirrorBusyWait = time.Second

// mirrorSeparator splits the one-command option read. tmux prints it raw, and it cannot appear in a
// single-line option value.
const mirrorSeparator = "\x1f"

// mirrorFieldCount is the number of fields mirrorFormat prints: @orrery_id and the twelve mirrored options.
const mirrorFieldCount = 13

// mirrorFormat is the display-message format that prints @orrery_id, then the twelve mirrored options in the
// order of store.Fields, separated by mirrorSeparator.
const mirrorFormat = "#{" + protocol.OptionID + "}" + mirrorSeparator +
	"#{" + protocol.OptionState + "}" + mirrorSeparator +
	"#{" + protocol.OptionChanged + "}" + mirrorSeparator +
	"#{" + protocol.OptionSeen + "}" + mirrorSeparator +
	"#{" + protocol.OptionQuestion + "}" + mirrorSeparator +
	"#{" + protocol.OptionSummary + "}" + mirrorSeparator +
	"#{" + protocol.OptionLabel + "}" + mirrorSeparator +
	"#{" + protocol.OptionContext + "}" + mirrorSeparator +
	"#{" + protocol.OptionTool + "}" + mirrorSeparator +
	"#{" + protocol.OptionClaudeSession + "}" + mirrorSeparator +
	"#{" + protocol.OptionTranscript + "}" + mirrorSeparator +
	"#{" + protocol.OptionConversationSummary + "}" + mirrorSeparator +
	"#{" + protocol.OptionCwd + "}"

// tidyFieldCount is the number of fields tidyFormat prints: the pane id, its session and window, then mirrorFormat's
// fields.
const tidyFieldCount = mirrorFieldCount + 3

// tidyFormat is the list-panes format for a tidy. It prints each pane's id, its session name and window index, then
// mirrorFormat's fields, separated by mirrorSeparator.
const tidyFormat = "#{pane_id}" + mirrorSeparator +
	"#{session_name}" + mirrorSeparator +
	"#{window_index}" + mirrorSeparator + mirrorFormat

// Mirror syncs tmux panes into the store. Each sync holds one lock across its tmux read, its id mint and
// its store write, so concurrent syncs never mint two ids for one pane or write a stale snapshot over a
// newer one. A sync or tidy that cannot start within mirrorLockWait is deferred, and one drain runs the deferred work
// once the store is open and the lock is free. A sync or tidy whose store write fails busy is deferred too, and the
// drain reruns it mirrorBusyWait later, until it lands or Wait.
type Mirror struct {
	// store is set by Attach before opened closes, so it is read only after a receive from opened.
	store  *store.Store
	opened chan struct{}
	// orrery is the controller's orrery name, the host of every pane the mirror syncs and of every tidy's rows.
	orrery string
	now    func() time.Time
	logger *slog.Logger
	lock   chan struct{}
	// lockWait returns the channel that delivers once a sync or tidy has waited mirrorLockWait. It is time.After of
	// mirrorLockWait; a test replaces it.
	lockWait func() <-chan time.Time
	// busyWait returns the channel that delivers once the drain has waited mirrorBusyWait before rerunning work whose
	// store write failed busy. It is time.After of mirrorBusyWait; a test replaces it.
	busyWait func() <-chan time.Time
	// unreachable holds each server whose last list-panes failed, keyed by its store column. Only the lock
	// holder reads or writes it.
	unreachable map[string]bool

	// deferredMu guards deferredPanes, deferredServers, busy, draining and closing.
	deferredMu sync.Mutex
	// deferredPanes holds each pane whose sync was deferred. A pane deferred again before the drain reaches it is one
	// entry, so its sync runs once and reads tmux as it is then.
	deferredPanes map[paneRef]struct{}
	// deferredServers holds each server whose tidy was deferred.
	deferredServers map[tmuxctl.Server]struct{}
	// busy is set when work was deferred because its store write failed busy, and the drain clears it as it waits
	// mirrorBusyWait before its next run.
	busy bool
	// draining is true while a drain goroutine runs. At most one runs, and it runs until nothing is deferred.
	draining bool
	// closing is set by Wait. From then a store write that fails busy is dropped rather than deferred, so the drain ends.
	closing bool
	// closed is closed by Wait, which ends the drain's wait of mirrorBusyWait.
	closed chan struct{}
	// drains counts the running drain, so Wait can wait for it.
	drains sync.WaitGroup
}

// paneRef names one pane on one tmux server.
type paneRef struct {
	server tmuxctl.Server
	pane   string
}

// NewMirror returns a Mirror that writes to st and stamps events with now. A nil logger discards.
func NewMirror(st *store.Store, now func() time.Time, logger *slog.Logger) *Mirror {
	m := NewPendingMirror("", now, logger)
	m.Attach(st)
	return m
}

// NewPendingMirror returns a Mirror whose store is still opening, for the controller named orrery, the host of the rows
// it writes. Until Attach, a sync or tidy waits at most mirrorLockWait for it, and one that waits longer runs after
// Attach. A nil logger discards.
func NewPendingMirror(orrery string, now func() time.Time, logger *slog.Logger) *Mirror {
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	return &Mirror{
		opened:      make(chan struct{}),
		orrery:      orrery,
		now:         now,
		logger:      logger,
		lock:        make(chan struct{}, 1),
		lockWait:    func() <-chan time.Time { return time.After(mirrorLockWait) },
		busyWait:    func() <-chan time.Time { return time.After(mirrorBusyWait) },
		unreachable: map[string]bool{},
		closed:      make(chan struct{}),

		deferredPanes:   map[paneRef]struct{}{},
		deferredServers: map[tmuxctl.Server]struct{}{},
	}
}

// Attach gives the mirror the store opened for it, or nil when the open failed. It releases every sync and tidy
// waiting for the store, and the drain of those deferred while it opened; a nil store makes all later syncs and tidies
// return at once, silently, and discards the deferred ones. Attach is called once.
func (m *Mirror) Attach(st *store.Store) {
	m.store = st
	close(m.opened)
}

// awaitStore waits at most mirrorLockWait for Attach. It reports false when the wait expires.
func (m *Mirror) awaitStore() bool {
	select {
	case <-m.opened:
		return true
	default:
	}
	// The wait is armed only once the store is found still opening.
	select {
	case <-m.opened:
		return true
	case <-m.lockWait():
		return false
	}
}

// SyncPane syncs pane on server into the store. It reads the pane's @orrery_id and mirrored options,
// mints and stores an id when the pane has none, writes the snapshot to its row, and sets @orrery_id only
// after the store write commits. A sync that waits more than mirrorLockWait for the store to open or for the lock is
// logged and deferred, and SyncPane returns: the drain syncs the pane once the store is open and the lock is free. A
// sync whose store write fails busy is logged and deferred too, for the drain to rerun mirrorBusyWait later (see
// syncLocked). A sync whose tmux read or store write fails otherwise is logged and dropped. A sync after a failed open
// returns at once, silently.
func (m *Mirror) SyncPane(ctx context.Context, server tmuxctl.Server, pane string) {
	if !m.awaitStore() {
		m.logger.WarnContext(ctx, "mirror sync deferred", "pane", pane, "reason", "store still opening")
		m.deferSync(ctx, server, pane)
		return
	}
	if m.store == nil {
		return
	}
	if !m.acquire() {
		m.logger.WarnContext(ctx, "mirror sync deferred", "pane", pane, "reason", "lock wait exceeded")
		m.deferSync(ctx, server, pane)
		return
	}
	defer m.release()
	m.syncLocked(ctx, server, pane)
}

// TryRead takes the mirror lock for a sync of pane, without waiting, when the store is open and the lock is free, and
// returns the tmux command that reads the pane for that sync. The caller runs the command in the same tmux invocation
// as the writes it follows, then passes its output to SyncRead, which releases the lock, or calls ReleaseRead when the
// command never ran. ok is false when the store is not open, failed to open, or the lock is held; the caller then syncs
// with SyncPane, which waits for the lock or defers.
func (m *Mirror) TryRead(pane string) (cmd []string, ok bool) {
	select {
	case <-m.opened:
	default:
		return nil, false
	}
	if m.store == nil {
		return nil, false
	}
	select {
	case m.lock <- struct{}{}:
		return mirrorReadCommand(pane), true
	default:
		return nil, false
	}
}

// SyncRead syncs pane on server into the store from out, the output of the command TryRead returned, as SyncPane
// syncs it from its own read, then releases the lock TryRead took. A sync whose store write fails busy is deferred, as
// SyncPane defers it, and one that fails otherwise is logged and dropped.
func (m *Mirror) SyncRead(ctx context.Context, server tmuxctl.Server, pane, out string) {
	defer m.release()
	m.noteSync(ctx, server, pane, m.syncOut(ctx, server, pane, out))
}

// ReleaseRead releases the lock TryRead took, for a read that never ran.
func (m *Mirror) ReleaseRead() { m.release() }

// mirrorReadCommand returns the display-message command that reads pane's @orrery_id and mirrored options.
func mirrorReadCommand(pane string) []string {
	return []string{"display-message", "-p", "-t", pane, mirrorFormat}
}

// syncLocked runs one pane sync and notes its failure (see noteSync). The caller holds m.lock.
func (m *Mirror) syncLocked(ctx context.Context, server tmuxctl.Server, pane string) {
	m.noteSync(ctx, server, pane, m.sync(ctx, server, pane))
}

// noteSync handles the outcome err of a sync of pane on server. A sync whose store write failed busy changed nothing,
// since the write rolled back and @orrery_id is set only after it commits, so it is deferred for the drain to rerun,
// unless Wait has begun. Any other failure is logged and dropped.
func (m *Mirror) noteSync(ctx context.Context, server tmuxctl.Server, pane string, err error) {
	if err == nil {
		return
	}
	if store.Busy(err) &&
		m.deferBusy(ctx, func() { m.deferredPanes[paneRef{server: server, pane: pane}] = struct{}{} }) {
		m.logger.WarnContext(ctx, "mirror sync deferred", "pane", pane, "reason", "store busy", "error", err)
		return
	}
	m.logger.ErrorContext(ctx, "mirror sync dropped", "pane", pane, "error", err)
}

// deferSync records pane on server for the drain, and starts the drain when none runs.
func (m *Mirror) deferSync(ctx context.Context, server tmuxctl.Server, pane string) {
	m.deferredMu.Lock()
	defer m.deferredMu.Unlock()
	m.deferredPanes[paneRef{server: server, pane: pane}] = struct{}{}
	m.startDrainLocked(ctx)
}

// deferTidy records server for the drain, and starts the drain when none runs.
func (m *Mirror) deferTidy(ctx context.Context, server tmuxctl.Server) {
	m.deferredMu.Lock()
	defer m.deferredMu.Unlock()
	m.deferredServers[server] = struct{}{}
	m.startDrainLocked(ctx)
}

// deferBusy records, with record, work whose store write failed busy, marks the drain to wait mirrorBusyWait before it
// reruns it, and starts the drain when none runs. It records nothing and reports false once Wait has begun. record runs
// under deferredMu.
func (m *Mirror) deferBusy(ctx context.Context, record func()) bool {
	m.deferredMu.Lock()
	defer m.deferredMu.Unlock()
	if m.closing {
		return false
	}
	record()
	m.busy = true
	m.startDrainLocked(ctx)
	return true
}

// startDrainLocked starts the drain goroutine unless one runs. A running drain stops only when takeDeferred finds
// nothing recorded, and it clears draining under deferredMu, so every deferral is taken by a drain. The drain keeps
// ctx's values but not its cancel, since the deferring caller's context ends when it returns; orreryd waits for the
// drain with Wait before it closes the store. The caller holds deferredMu.
func (m *Mirror) startDrainLocked(ctx context.Context) {
	if m.draining {
		return
	}
	m.draining = true
	m.drains.Add(1)
	go m.drain(context.WithoutCancel(ctx))
}

// drain runs the deferred tidies and syncs under ctx. It waits, with no bound, for Attach and then for the mirror lock,
// since it runs on its own goroutine and keeps no hook waiting. Under the lock it takes every deferral recorded so far
// and runs it: each tidy, then each sync, each reading tmux as it is then. It repeats until it finds nothing deferred.
// Before a run that follows a busy store write it waits mirrorBusyWait, or until Wait begins. A nil store discards the
// deferrals.
func (m *Mirror) drain(ctx context.Context) {
	defer m.drains.Done()
	<-m.opened
	for {
		if m.store == nil {
			if _, _, ok := m.takeDeferred(); !ok {
				return
			}
			continue
		}
		if m.takeBusy() {
			select {
			case <-m.busyWait():
			case <-m.closed:
			}
		}
		m.lock <- struct{}{}
		panes, servers, ok := m.takeDeferred()
		for server := range servers {
			m.tidyLocked(ctx, server)
		}
		for ref := range panes {
			m.syncLocked(ctx, ref.server, ref.pane)
		}
		m.release()
		if !ok {
			return
		}
	}
}

// takeDeferred takes every deferral recorded so far. It reports false when there was none, and then clears draining
// under the same lock, so a later deferral starts a new drain.
func (m *Mirror) takeDeferred() (map[paneRef]struct{}, map[tmuxctl.Server]struct{}, bool) {
	m.deferredMu.Lock()
	defer m.deferredMu.Unlock()
	panes, servers := m.deferredPanes, m.deferredServers
	if len(panes) == 0 && len(servers) == 0 {
		m.draining = false
		return nil, nil, false
	}
	m.deferredPanes = map[paneRef]struct{}{}
	m.deferredServers = map[tmuxctl.Server]struct{}{}
	return panes, servers, true
}

// takeBusy reports whether work was deferred for a busy store write since the drain last asked, and clears the mark.
func (m *Mirror) takeBusy() bool {
	m.deferredMu.Lock()
	defer m.deferredMu.Unlock()
	busy := m.busy
	m.busy = false
	return busy
}

// Wait returns once no drain runs, so every sync and tidy deferred before the call has run. orreryd calls it after
// Serve and the summaries have returned, when nothing defers more, and before it closes the store. From the call on, a
// store write that fails busy is logged and dropped rather than deferred, and the drain reruns busy work without its
// wait, so a store that stays busy cannot hold Wait: the next start's tidy repairs what was dropped. Wait never returns
// while the store is still opening and work is deferred: orreryd attaches the store before it serves.
func (m *Mirror) Wait() {
	m.deferredMu.Lock()
	if !m.closing {
		m.closing = true
		close(m.closed)
	}
	m.deferredMu.Unlock()
	m.drains.Wait()
}

// acquire takes the mirror lock, waiting at most mirrorLockWait. It reports false when the wait expires.
func (m *Mirror) acquire() bool {
	select {
	case m.lock <- struct{}{}:
		return true
	default:
	}
	// The wait is armed only once the lock is found held.
	select {
	case m.lock <- struct{}{}:
		return true
	case <-m.lockWait():
		return false
	}
}

// release frees the mirror lock that acquire took.
func (m *Mirror) release() { <-m.lock }

// sync runs one pane sync. The caller holds m.lock.
func (m *Mirror) sync(ctx context.Context, server tmuxctl.Server, pane string) error {
	client, err := tmuxctl.New(server)
	if err != nil {
		return fmt.Errorf("resolve tmux server: %w", err)
	}
	out, err := client.Batch(ctx, mirrorReadCommand(pane))
	if err != nil {
		return fmt.Errorf("read pane %s options: %w", pane, err)
	}
	return m.syncOut(ctx, server, pane, out)
}

// syncOut syncs pane on server from out, the output of its mirrorReadCommand: it mints and stores an id when the pane
// has none, writes the snapshot to its row, and sets @orrery_id only after the store write commits. The caller holds
// m.lock.
func (m *Mirror) syncOut(ctx context.Context, server tmuxctl.Server, pane, out string) error {
	id, fields, err := parsePaneRead(out)
	if err != nil {
		return fmt.Errorf("read pane %s options: %w", pane, err)
	}
	minted := id == ""
	if minted {
		if id, err = MintID(); err != nil {
			return err
		}
	}
	if err = m.store.SyncPane(ctx, server.Column(), store.Pane{
		Host: m.orrery, ID: id, Pane: pane, Fields: fields,
	}, m.now()); err != nil {
		return fmt.Errorf("sync pane %s: %w", pane, err)
	}
	if !minted {
		return nil
	}
	return SetPaneID(ctx, server, pane, id)
}

// parsePaneRead decodes the output of mirrorReadCommand: the pane's @orrery_id, which is "" when it has none, and its
// mirrored options.
func parsePaneRead(out string) (string, store.Fields, error) {
	values := strings.Split(strings.TrimSuffix(out, "\n"), mirrorSeparator)
	if len(values) != mirrorFieldCount {
		return "", store.Fields{}, fmt.Errorf("got %d fields, want %d", len(values), mirrorFieldCount)
	}
	return values[0], fieldsOf(values[1:]), nil
}

// SetPaneID sets the @orrery_id of pane on server to id. The mirror sets one only after its row is stored, and a host
// sets the one it mints for a pane that has none.
func SetPaneID(ctx context.Context, server tmuxctl.Server, pane, id string) error {
	client, err := tmuxctl.New(server)
	if err != nil {
		return fmt.Errorf("resolve tmux server: %w", err)
	}
	if err = client.SetPaneOption(ctx, pane, protocol.OptionID, id); err != nil {
		return fmt.Errorf("set pane %s id: %w", pane, err)
	}
	return nil
}

// ListPanes returns every pane of server, read with the mirror's list-panes format: each pane's tmux id, its
// @orrery_id, which is "" when it has none, and its mirrored fields. It mints nothing.
func ListPanes(ctx context.Context, server tmuxctl.Server) ([]store.Pane, error) {
	client, err := tmuxctl.New(server)
	if err != nil {
		return nil, fmt.Errorf("resolve tmux server: %w", err)
	}
	out, err := client.Run(ctx, listPanesArgs()...)
	if err != nil {
		return nil, fmt.Errorf("list panes: %w", err)
	}
	return parseTidyPanes(out)
}

// listPanesArgs returns the list-panes command that reads every pane of a server with tidyFormat.
func listPanesArgs() []string {
	return []string{"list-panes", "-a", "-F", tidyFormat}
}

// MintID returns 128 random bits from crypto/rand in lowercase hex.
func MintID() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("mint pane id: %w", err)
	}
	return hex.EncodeToString(raw[:]), nil
}

// fieldsOf maps the twelve mirrored option values, in mirrorFormat order after @orrery_id, to store.Fields.
func fieldsOf(values []string) store.Fields {
	return store.Fields{
		State:               values[0],
		Changed:             values[1],
		Seen:                values[2],
		Question:            values[3],
		Summary:             values[4],
		Label:               values[5],
		Context:             values[6],
		Tool:                values[7],
		ClaudeSession:       values[8],
		Transcript:          values[9],
		ConversationSummary: values[10],
		Dir:                 values[11],
	}
}

// Tidy matches the store to server's panes: one list-panes -a reads every pane, and SyncServer replaces the
// server's rows with them. A pane without an @orrery_id gets one minted before the store write, and the option is
// set only after the write commits. A failed read or write changes nothing; it is logged, and the next tidy repairs
// it, or the drain reruns it mirrorBusyWait later when its store write failed busy. A failed list-panes is logged as a server transition instead: see noteListPanes. The lock covers the read and
// the write, so a sync and a tidy never interleave. Like a sync, a tidy that waits more than mirrorLockWait for a store
// still opening or for the lock is logged and deferred to the drain, and a tidy returns at once after a failed open.
func (m *Mirror) Tidy(ctx context.Context, server tmuxctl.Server) {
	if !m.awaitStore() {
		m.logger.WarnContext(ctx, "mirror tidy deferred",
			"server", server.Column(), "reason", "store still opening")
		m.deferTidy(ctx, server)
		return
	}
	if m.store == nil {
		return
	}
	if !m.acquire() {
		m.logger.WarnContext(ctx, "mirror tidy deferred", "server", server.Column(), "reason", "lock wait exceeded")
		m.deferTidy(ctx, server)
		return
	}
	defer m.release()
	m.tidyLocked(ctx, server)
}

// tidyLocked runs one tidy of server and logs its failure. A tidy whose store write failed busy changed nothing, so it
// is deferred for the drain to rerun, unless Wait has begun. The caller holds m.lock.
func (m *Mirror) tidyLocked(ctx context.Context, server tmuxctl.Server) {
	client, err := tmuxctl.New(server)
	if err != nil {
		m.logger.ErrorContext(ctx, "mirror tidy dropped", "server", server.Column(),
			"error", fmt.Errorf("resolve tmux server: %w", err))
		return
	}
	out, err := client.Run(ctx, listPanesArgs()...)
	m.noteListPanes(ctx, server, err)
	if err != nil {
		return
	}
	err = m.tidy(ctx, server, client, out)
	switch {
	case err == nil:
	case store.Busy(err) && m.deferBusy(ctx, func() { m.deferredServers[server] = struct{}{} }):
		m.logger.WarnContext(ctx, "mirror tidy deferred", "server", server.Column(), "reason", "store busy",
			"error", err)
	default:
		m.logger.ErrorContext(ctx, "mirror tidy dropped", "server", server.Column(), "error", err)
	}
}

// tidy applies one list-panes listing out to the store. The caller holds m.lock.
func (m *Mirror) tidy(ctx context.Context, server tmuxctl.Server, client *tmuxctl.Client, out string) error {
	panes, err := parseTidyPanes(out)
	if err != nil {
		return err
	}

	var minted []store.Pane
	for i := range panes {
		if panes[i].ID != "" {
			continue
		}
		if panes[i].ID, err = MintID(); err != nil {
			return err
		}
		minted = append(minted, panes[i])
	}
	if err = m.store.SyncServer(ctx, m.orrery, server.Column(), panes, m.now()); err != nil {
		return fmt.Errorf("sync server %s: %w", server.Column(), err)
	}

	var errs []error
	for _, pane := range minted {
		if setErr := client.SetPaneOption(ctx, pane.Pane, protocol.OptionID, pane.ID); setErr != nil {
			errs = append(errs, fmt.Errorf("set pane %s id: %w", pane.Pane, setErr))
		}
	}
	return errors.Join(errs...)
}

// noteListPanes logs a server's list-panes outcome when it changes that server's state. A failure logs
// "tmux server unreachable" when the previous list-panes on the server succeeded, and nothing while it keeps
// failing. The first success after a failure logs "tmux server reachable again". The caller holds m.lock.
func (m *Mirror) noteListPanes(ctx context.Context, server tmuxctl.Server, err error) {
	key := server.Column()
	switch {
	case err != nil:
		if m.unreachable[key] {
			return
		}
		m.unreachable[key] = true
		m.logger.WarnContext(ctx, "tmux server unreachable", "server", key, "error", err)
	case m.unreachable[key]:
		delete(m.unreachable, key)
		m.logger.InfoContext(ctx, "tmux server reachable again", "server", key)
	}
}

// parseTidyPanes decodes list-panes -a output printed with tidyFormat, one pane per line. The pane's @orrery_id
// is empty when the pane has none.
func parseTidyPanes(out string) ([]store.Pane, error) {
	var panes []store.Pane
	for line := range strings.SplitSeq(out, "\n") {
		if line == "" {
			continue
		}
		values := strings.Split(line, mirrorSeparator)
		if len(values) != tidyFieldCount {
			return nil, fmt.Errorf("read panes: got %d fields, want %d", len(values), tidyFieldCount)
		}
		window, err := strconv.Atoi(values[2])
		if err != nil {
			return nil, fmt.Errorf("read panes: window index %q: %w", values[2], err)
		}
		panes = append(panes, store.Pane{
			Pane:    values[0],
			Session: values[1],
			Window:  window,
			ID:      values[3],
			Fields:  fieldsOf(values[4:]),
		})
	}
	return panes, nil
}
