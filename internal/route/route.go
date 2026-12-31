package route

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/joshsymonds/vada/internal/alertinbox"
	"github.com/joshsymonds/vada/internal/deskstream"
	"github.com/joshsymonds/vada/internal/notice"
	"github.com/joshsymonds/vada/internal/push"
	"github.com/joshsymonds/vada/internal/store"
)

const (
	// WatchRecheck is how long a watched notice waits before it is checked again.
	WatchRecheck = 5 * time.Second
	// JudgeDelay is how long a judged notice waits unwatched before it is judged, unless Config.JudgeDelay names
	// another wait.
	JudgeDelay = 10 * time.Second
	// NoJudgeDelay is the Config.JudgeDelay that judges an unwatched judged notice at once. It is negative, since a zero
	// Config.JudgeDelay selects JudgeDelay.
	NoJudgeDelay time.Duration = -1
	// JudgeTimeout is how long a judge may run before its context is canceled, unless Config.JudgeTimeout names another
	// bound. A judge still running then is late.
	JudgeTimeout = 15 * time.Second
)

// Reasons written to the log. Clauses join with "; ", and a verdict's Why follows its word after ": ".
const (
	reasonWatching    = "watching"
	reasonChanged     = "changed"
	reasonSeen        = "seen"
	reasonShutdown    = "shutdown"
	reasonUnneeded    = "unneeded"
	reasonNeeded      = "needed"
	reasonJudgeFailed = "judge failed"
	reasonJudgeLate   = "judge late"
	reasonDeskFailed  = "desk notice failed"
	reasonNoInbox     = "no inbox"
	reasonNotRestored = "not restored"
	reasonRaised      = "raised"
)

// Verdict is Judge's answer on a notice. Needed routes the notice as usual. Why, when not empty, is written to the
// log.
type Verdict struct {
	Needed bool
	Why    string
}

// DeskSink posts notices to the open desk links. *deskstream.Hub satisfies it.
type DeskSink interface {
	Post(deskstream.Notice)
}

// Recorder writes one Line to the notice log. *Log satisfies it.
type Recorder interface {
	Write(Line) error
}

// InboxSink raises the alerts of routed notices in the owner's alert inbox, and records the keys the owner saw there.
type InboxSink interface {
	// Raise records a as an alert of the inbox. settled is called once the inbox has settled the alert, so the notice
	// that raised it can be ended with it. A failed raise is logged, and the notice stays raised.
	Raise(ctx context.Context, a alertinbox.Alert, settled func()) error
	// SeenKey records which notices the owner saw and when, in unix seconds.
	SeenKey(ctx context.Context, target alertinbox.SeenTarget, at int64)
}

// Source is what a notice needs to be rebuilt after a restart. Kind names the source and Data is its bytes. A zero
// Kind means the notice has no source.
type Source struct {
	Kind string
	Data []byte
}

// Notice is one waiting or done notice to route. A non-empty Silent is the reason it goes nowhere. A nil
// Watching is never watched. A nil Judge is never judged. A Source with a Kind keeps the notice's row in the store.
// AlertID, when not empty, is the id of the alert the notice raises in the Inbox; empty mints one.
type Notice struct {
	Key      notice.Key
	State    string
	Silent   string
	Source   Source
	Watching func(context.Context) (bool, error)
	Judge    func(context.Context) (Verdict, error)
	Desk     func(context.Context) (deskstream.Notice, error)
	Push     func(context.Context) (push.Notification, error)
	AlertID  string
}

// ErrChanged is what a Rebuild returns when the notice it rebuilds no longer holds, because its pane has changed
// since the notice was recorded. ErrSeen is what it returns when the notice was seen after it was recorded. A
// restore that fails with either ends the notice with its reason and sends nothing.
var (
	ErrChanged = errors.New("notice changed")
	ErrSeen    = errors.New("notice seen")
)

// Rebuild makes the notice that a stored row of its source kind described, from the row's source data. at is the
// row's recorded time in unix seconds. Its Watching, Judge, Desk and Push are the ones the restored notice routes
// with.
type Rebuild func(ctx context.Context, data []byte, at int64) (Notice, error)

// Config holds the Router's collaborators. A nil After uses time.AfterFunc and a nil Logger discards. JudgeDelay is how
// long a judged notice waits unwatched before it is judged: zero selects the JudgeDelay constant, and NoJudgeDelay, or
// any negative value, judges at once. JudgeTimeout is how long a judge may run before it is late: zero selects the
// JudgeTimeout constant. StoreAfter arms the bound on each store call the Router makes, and a nil StoreAfter uses
// time.AfterFunc. Viewing reports whether the page views key now: a notice whose key it reports is held as a watched
// notice is, and a nil Viewing reports none. Rebuild maps each source kind to its Rebuild; a stored row of a kind it
// lacks is not restored. Attach calls each Rebuild under the Router's lock, so a Rebuild must not call the Router.
// Inbox, when not nil, raises each routed notice as an alert, and the desk still gets its notice. A nil Inbox posts
// each routed notice to the desk alone, and raises nothing.
type Config struct {
	Host       string
	Now        func() time.Time
	After      func(d time.Duration, f func()) (stop func() bool)
	StoreAfter func(d time.Duration, f func()) (stop func() bool)
	JudgeDelay time.Duration
	// JudgeTimeout bounds each judge; zero selects the JudgeTimeout constant.
	JudgeTimeout time.Duration
	Desk         DeskSink
	Viewing      func(key notice.Key) bool
	Log          Recorder
	Logger       *slog.Logger
	Rebuild      map[string]Rebuild
	Inbox        InboxSink
}

// Router decides where each notice goes and writes one Line per ping or silence.
type Router struct {
	cfg Config

	mu sync.Mutex
	// idle is signaled when running drops to zero. It is tied to mu.
	idle *sync.Cond
	// running counts the routing decisions that have started and not finished.
	running int
	seq     uint64
	pending map[notice.Key]*entry
	// committing remembers Seen only for the lifetime of each event transaction.
	// Its row cannot be deleted until the transaction has returned successfully.
	committing map[*entry]bool
	// putRow and deleteRow write to the store Attach was given, each under the store-call bound; both are nil until
	// Attach.
	// rowID is the highest row id given out.
	putRow    func(store.NoticeRow) error
	deleteRow func(int64) error
	rowID     int64
	// rowPuts are the entries whose last row write failed, and rowDeletes the ids whose delete failed, each with the
	// key it is logged under. A later row write, the retry RowRetry after a failure, or Close retries them.
	rowPuts    map[int64]*entry
	rowDeletes map[int64]notice.Key
	// rowRetry stops the armed retry of the failed row writes, and is nil while none is armed. closed is set once Close
	// has begun, after which no retry is armed.
	rowRetry func() bool
	closed   bool
	// Until restore succeeds, remember newer state changes and seen times so a delayed
	// read cannot revive a stale notice.
	attachRetry      *attachRetry
	beforeAttach     map[notice.Key]bool
	seenBeforeAttach map[alertinbox.SeenTarget]int64
}

// entry is a notice waiting for its route. Its fields are guarded by Router.mu, except n, which never changes. phase
// is the wait ent is in, due is when that wait runs out in unix ms, and row is the id of ent's stored row, 0 for none.
// silent is the Silent flag of that row. alertID is the id of the alert ent raises in the Inbox, kept in its row, and
// empty when no Inbox or explicit ID is set.
type entry struct {
	seq         uint64
	n           Notice
	at          int64
	phase       string
	due         int64
	row         int64
	silent      bool
	ended       bool
	watchLogged bool
	delayed     bool
	alertID     string
	stop        func() bool
}

// New returns a Router for cfg.
func New(cfg Config) *Router {
	if cfg.After == nil {
		cfg.After = afterFunc
	}
	if cfg.StoreAfter == nil {
		cfg.StoreAfter = afterFunc
	}
	switch {
	case cfg.JudgeDelay == 0:
		cfg.JudgeDelay = JudgeDelay
	case cfg.JudgeDelay < 0:
		cfg.JudgeDelay = 0
	}
	if cfg.JudgeTimeout == 0 {
		cfg.JudgeTimeout = JudgeTimeout
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.DiscardHandler)
	}
	router := &Router{
		cfg:              cfg,
		pending:          make(map[notice.Key]*entry),
		committing:       make(map[*entry]bool),
		rowPuts:          make(map[int64]*entry),
		rowDeletes:       make(map[int64]notice.Key),
		beforeAttach:     make(map[notice.Key]bool),
		seenBeforeAttach: make(map[alertinbox.SeenTarget]int64),
	}
	router.idle = sync.NewCond(&router.mu)
	return router
}

// Notify ends any pending notice for incoming's key. It then writes incoming's silence, or records incoming as
// pending and decides its route in the background.
func (r *Router) Notify(ctx context.Context, incoming Notice) {
	ctx = context.WithoutCancel(ctx)
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.beforeAttach != nil {
		r.beforeAttach[incoming.Key] = true
	}
	if old := r.pending[incoming.Key]; old != nil {
		r.endLocked(old, None, reasonChanged)
	}
	if incoming.Silent != "" {
		r.lineLocked(incoming.Key, incoming.State, None, incoming.Silent)
		return
	}
	r.seq++
	at := r.cfg.Now().Unix()
	ent := &entry{seq: r.seq, n: incoming, at: at, phase: phaseDeciding, due: at * 1000}
	ent.alertID = incoming.AlertID
	if r.cfg.Inbox != nil {
		ent.mintID()
	}
	r.pending[incoming.Key] = ent
	r.rowLocked(ent)
	r.startLocked(func() { r.decide(ctx, ent) })
}

// Changed ends the pending notice for key, if there is one, because its pane or session changed.
func (r *Router) Changed(key notice.Key) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.beforeAttach != nil {
		r.beforeAttach[key] = true
	}
	if ent := r.pending[key]; ent != nil {
		r.endLocked(ent, None, reasonChanged)
	}
}

// Seen forwards seen to the Inbox, which records that the owner saw key's notices at seen. It ends the pending notice for
// key when that notice was recorded at or before seen. Without an Inbox nothing is forwarded.
func (r *Router) Seen(ctx context.Context, key notice.Key, seen int64) {
	r.seen(ctx, alertinbox.SeenTarget{Key: key}, seen)
}

// SeenPane handles a node report. A delayed guarded report follows the session
// recorded at the transition, even if a different session now owns the same pane.
func (r *Router) SeenPane(ctx context.Context, key notice.Key, seen int64, expected string) {
	r.seen(ctx, alertinbox.PaneTarget(key, expected), seen)
}

// SeenLivePane matches the activity the node checked at write time.
func (r *Router) SeenLivePane(ctx context.Context, key notice.Key, session string, changed int64) {
	r.seen(ctx, alertinbox.LivePaneTarget(key, session, changed), changed)
}

func (r *Router) seen(ctx context.Context, target alertinbox.SeenTarget, seen int64) {
	key := target.Key
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.seenBeforeAttach != nil {
		r.seenBeforeAttach[target] = max(r.seenBeforeAttach[target], seen)
	}
	if r.cfg.Inbox != nil {
		r.cfg.Inbox.SeenKey(ctx, target, seen)
	}
	for ent := range r.committing {
		if ent.n.Key == key && target.Matches(ent.alertID) && target.Covers(seen, ent.at) {
			r.committing[ent] = true
		}
	}
	for pending, ent := range r.pending {
		if (ent.n.Key == key || pending == key) && target.Matches(ent.alertID) && target.Covers(seen, ent.at) {
			r.endLocked(ent, None, reasonSeen)
		}
	}
}

// Wait returns once no routing decision is running. Notices that are held or waiting on a timer are not decisions
// running, so Wait does not wait for them.
func (r *Router) Wait() {
	r.mu.Lock()
	defer r.mu.Unlock()
	for r.running > 0 {
		r.idle.Wait()
	}
}

// Close retries the failed row writes, stops every timer, writes a shutdown line for each pending notice in the order
// they arrived, and waits for routing to finish. A pending notice whose current row is stored is the exception: it
// stops with no line, and its row keeps it for the next start. One whose row could not be stored ends `shutdown`.
func (r *Router) Close() {
	r.mu.Lock()
	r.closed = true
	if r.attachRetry != nil {
		r.attachRetry.stop()
		r.attachRetry = nil
	}
	if r.rowRetry != nil {
		r.rowRetry()
		r.rowRetry = nil
	}
	r.retryLocked()
	for _, ent := range r.sortedPendingLocked() {
		if r.rowStoredLocked(ent) || ent.committedEvent() && ent.row != 0 {
			r.stopLocked(ent)
			continue
		}
		r.endLocked(ent, None, reasonShutdown)
	}
	r.mu.Unlock()
	r.Wait()
}

// sortedPendingLocked returns the pending notices in the order they arrived. The caller holds r.mu.
func (r *Router) sortedPendingLocked() []*entry {
	return slices.SortedFunc(maps.Values(r.pending), func(a, b *entry) int {
		return cmp.Compare(a.seq, b.seq)
	})
}

// enter counts a decision on ent as running, unless ent has ended, and reports whether the decision should proceed.
// A timer's callback calls enter before it routes, so Wait sees the decision.
func (r *Router) enter(ent *entry) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if ent.ended {
		return false
	}
	r.running++
	return true
}

// startLocked runs f as a routing decision on its own goroutine, counted as running until f returns. The caller holds
// r.mu.
func (r *Router) startLocked(f func()) {
	r.running++
	go func() {
		defer r.finish()
		f()
	}()
}

// finish marks one routing decision as no longer running and wakes Wait when none is left.
func (r *Router) finish() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.running--
	if r.running == 0 {
		r.idle.Broadcast()
	}
}

// decide routes ent: it holds ent while the page views its key or its pane is watched. A judged notice that is not
// watched waits the judge delay and is judged. Any other notice routes at once.
func (r *Router) decide(ctx context.Context, ent *entry) {
	if r.viewed(ent) || (ent.n.Watching != nil && r.watching(ctx, ent)) {
		r.hold(ctx, ent)
		return
	}
	if ent.n.Judge == nil {
		r.route(ctx, ent, "")
		return
	}
	if r.delayServed(ctx, ent) {
		r.judge(ctx, ent)
	}
}

// delayServed reports whether ent has served its judge delay. The first call arms the wait and reports false, and
// the wait's end decides ent again. Later calls report true, so the delay is never served twice. It reports false
// once ent has ended.
func (r *Router) delayServed(ctx context.Context, ent *entry) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if ent.ended {
		return false
	}
	if ent.delayed {
		return true
	}
	ent.delayed = true
	r.laterLocked(ent, r.cfg.JudgeDelay, func() { r.decide(ctx, ent) })
	ent.phase, ent.due = phaseDelayed, r.dueIn(r.cfg.JudgeDelay)
	r.rowLocked(ent)
	return false
}

// judge asks ent's Judge under a context that Config.JudgeTimeout cancels, and routes ent by the answer. A judge that
// fails or runs late routes ent as needed, and the reason says so.
func (r *Router) judge(ctx context.Context, ent *entry) {
	jctx, cancel := context.WithCancel(ctx)
	stop := r.cfg.After(r.cfg.JudgeTimeout, cancel)
	verdict, err := ent.n.Judge(jctx)
	late := !stop()
	cancel()
	switch {
	case late:
		r.route(ctx, ent, "; "+reasonJudgeLate)
	case err != nil:
		r.route(ctx, ent, "; "+reasonJudgeFailed+": "+err.Error())
	case !verdict.Needed:
		r.unneeded(ctx, ent, verdict.Why)
	default:
		r.route(ctx, ent, "; "+reasonNeeded+whyClause(verdict.Why))
	}
}

// unneeded sends ent quietly, at once: raised as a quiet alert when there is an Inbox, and posted quietly to the desk
// otherwise.
func (r *Router) unneeded(ctx context.Context, ent *entry, why string) {
	dn, built := r.buildDesk(ctx, ent)
	dn.Quiet = true
	reason := reasonUnneeded + whyClause(why)
	if r.cfg.Inbox == nil {
		r.deskOnly(ent, dn, built, reasonNoInbox+"; "+reason)
		return
	}
	r.raise(ctx, ent, dn, built, true, reason)
}

// hold keeps ent pending. It writes the watching line the first time and checks ent again after WatchRecheck.
func (r *Router) hold(ctx context.Context, ent *entry) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if ent.ended {
		return
	}
	if !ent.watchLogged {
		ent.watchLogged = true
		r.lineLocked(ent.n.Key, ent.n.State, None, reasonWatching)
	}
	r.laterLocked(ent, WatchRecheck, func() { r.decide(ctx, ent) })
	ent.phase, ent.due = phaseHeld, r.dueIn(WatchRecheck)
	r.rowLocked(ent)
}

// route sends ent to the Inbox when there is one, and otherwise posts it to the desk alone. clause is added to the reason
// of the line route writes.
func (r *Router) route(ctx context.Context, ent *entry, clause string) {
	if r.cfg.Inbox != nil {
		r.routeInbox(ctx, ent, clause)
		return
	}
	dn, built := r.buildDesk(ctx, ent)
	r.deskOnly(ent, dn, built, reasonNoInbox+clause)
}

// deskOnly posts dn to the desk when it was built, and ends ent with the one line of it: route desk when it was posted,
// and none when the desk notice failed to build, which the reason then says. Without an Inbox this is the whole of a
// routed notice.
func (r *Router) deskOnly(ent *entry, dn deskstream.Notice, built bool, reason string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if ent.ended {
		return
	}
	routed := None
	if built {
		r.cfg.Desk.Post(dn)
		routed = Desk
	} else {
		reason += "; " + reasonDeskFailed
	}
	r.endLocked(ent, routed, reason)
}

// routeInbox routes ent with Config.Inbox set: it raises ent's alert.
func (r *Router) routeInbox(ctx context.Context, ent *entry, clause string) {
	dn, built := r.buildDesk(ctx, ent)
	r.raise(ctx, ent, dn, built, built && dn.Quiet, reasonRaised+clause)
}

// raise raises ent's alert in the Inbox and writes the one line of it, with reason. dn is ent's desk notice: it is
// posted to the desk when built is true, and quiet is whether the alert is quiet, as an unneeded notice's is. ent's row
// is raised before the Inbox sees the alert, so the alert's id is stored first. ent stays pending until it is seen or
// ends.
func (r *Router) raise(ctx context.Context, ent *entry, dn deskstream.Notice, built, quiet bool, reason string) {
	r.mu.Lock()
	if ent.ended {
		r.mu.Unlock()
		return
	}
	if !built {
		reason += "; " + reasonDeskFailed
	}
	ent.mintID()
	ent.phase, ent.due, ent.silent = phaseRaised, 0, quiet
	r.rowLocked(ent)
	if ent.committedEvent() && !r.rowStoredLocked(ent) {
		// The initial row is durable. Retry the whole decision so the desk
		// post cannot run ahead of its raised receipt or repeat on restore.
		delete(r.rowPuts, ent.row)
		ent.phase = phaseDeciding
		r.laterLocked(ent, RowRetry, func() { r.decide(ctx, ent) })
		r.mu.Unlock()
		return
	}
	if built {
		r.cfg.Desk.Post(dn)
	}
	r.lineLocked(ent.n.Key, ent.n.State, Inbox, reason)
	a := alertOf(ent, dn)
	r.mu.Unlock()
	r.raiseAlert(ctx, ent, a)
}

// reraise raises the restored ent again, as reraiseLocked began, with the desk notice it rebuilds to. Nothing is posted
// and no line is written, since the notice's first raise did both.
func (r *Router) reraise(ctx context.Context, ent *entry) {
	dn, _ := r.buildDesk(ctx, ent)
	r.mu.Lock()
	if ent.ended {
		r.mu.Unlock()
		return
	}
	a := alertOf(ent, dn)
	r.mu.Unlock()
	r.raiseAlert(ctx, ent, a)
}

// raiseAlert hands a to the Inbox. The Inbox calls settled once it has settled the alert, which deletes ent's raised
// row: the alert is the record from then on. A failed raise is logged and leaves ent raised, so the next start raises
// it again under the same id.
func (r *Router) raiseAlert(ctx context.Context, ent *entry, alert alertinbox.Alert) {
	settled := func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.settleLocked(ent)
	}
	if err := r.cfg.Inbox.Raise(ctx, alert, settled); err != nil {
		r.cfg.Logger.ErrorContext(ctx, "raise alert", "key", ent.n.Key, "error", err)
	}
}

// settleLocked deletes the raised row once the Inbox owns the alert. Only state
// notices still await a change. Independent events have no later state to track.
// The caller holds r.mu.
func (r *Router) settleLocked(ent *entry) {
	if ent.ended || ent.row == 0 {
		return
	}
	r.deleteRowLocked(ent)
	ent.row = 0
	if ent.committedEvent() {
		r.stopLocked(ent)
	}
}

// alertOf is the alert ent raises in the Inbox, with dn as its desk notice. It is quiet when ent's row is silent, and
// its push is silent then too. The caller holds r.mu.
func alertOf(ent *entry, dn deskstream.Notice) alertinbox.Alert {
	build := ent.n.Push
	if ent.silent {
		build = silent(build)
	}
	return alertinbox.Alert{
		ID:    ent.alertID,
		Key:   ent.n.Key,
		State: dn.State,
		Title: dn.Title,
		Body:  dn.Body,
		Quiet: ent.silent,
		Push:  build,
	}
}

// mintID gives ent an alert id when it has none, a new one from alertinbox.MintID. The caller holds r.mu.
func (ent *entry) mintID() {
	if ent.alertID == "" {
		ent.alertID = alertinbox.MintID()
	}
}

// laterLocked runs f as a decision on ent after d, unless ent ends first. The caller holds r.mu.
func (r *Router) laterLocked(ent *entry, d time.Duration, f func()) {
	ent.stop = r.cfg.After(d, func() {
		if r.enter(ent) {
			defer r.finish()
			f()
		}
	})
}

// endLocked ends ent. It stops ent's timer, stops treating ent as pending, writes the one line that ends it, and
// deletes ent's row. The caller holds r.mu and has checked that ent has not ended.
func (r *Router) endLocked(ent *entry, routed, reason string) {
	r.stopLocked(ent)
	r.lineLocked(ent.n.Key, ent.n.State, routed, reason)
	if ent.row != 0 {
		r.deleteRowLocked(ent)
	}
}

// stopLocked stops ent's timer and stops treating ent as pending, without a line. The caller holds r.mu.
func (r *Router) stopLocked(ent *entry) {
	ent.ended = true
	if ent.stop != nil {
		ent.stop()
	}
	ent.stop = nil
	if key := alertinbox.SupersessionKey(ent.n.Key, ent.alertID); r.pending[key] == ent {
		delete(r.pending, key)
	}
}

// lineLocked writes one line for the notice at key and state. The caller holds r.mu.
func (r *Router) lineLocked(key notice.Key, state, routed, reason string) {
	line := Line{
		Time:    r.cfg.Now().Unix(),
		Host:    r.cfg.Host,
		Pane:    key.Pane,
		Session: key.Session,
		State:   state,
		Route:   routed,
		Reason:  reason,
	}
	if err := r.cfg.Log.Write(line); err != nil {
		r.cfg.Logger.Error("write notice line", "error", err)
	}
}

// viewed reports whether the page views ent's key. Without a Config.Viewing nothing is viewed.
func (r *Router) viewed(ent *entry) bool {
	return r.cfg.Viewing != nil && r.cfg.Viewing(ent.n.Key)
}

// watching reports whether ent's pane is watched. An error reads as not watched.
func (r *Router) watching(ctx context.Context, ent *entry) bool {
	watching, err := ent.n.Watching(ctx)
	if err != nil {
		r.cfg.Logger.ErrorContext(ctx, "check watching", "error", err)
		return false
	}
	return watching
}

// buildDesk builds ent's desk notice. It reports false when the build fails.
func (r *Router) buildDesk(ctx context.Context, ent *entry) (deskstream.Notice, bool) {
	dn, err := ent.n.Desk(ctx)
	if err != nil {
		r.cfg.Logger.ErrorContext(ctx, "build desk notice", "error", err)
		return deskstream.Notice{}, false
	}
	return dn, true
}

// whyClause is the ": why" that follows a verdict's word in a reason, or nothing when why is empty.
func whyClause(why string) string {
	if why == "" {
		return ""
	}
	return ": " + why
}

// silent wraps build so the notification it makes is silent.
func silent(build func(context.Context) (push.Notification, error)) func(context.Context) (push.Notification, error) {
	return func(ctx context.Context) (push.Notification, error) {
		note, err := build(ctx)
		note.Silent = true
		return note, err
	}
}

func afterFunc(d time.Duration, f func()) func() bool {
	return time.AfterFunc(d, f).Stop
}
