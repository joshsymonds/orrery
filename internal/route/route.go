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

	"github.com/joshsymonds/orrery/internal/alertinbox"
	"github.com/joshsymonds/orrery/internal/deskstream"
	"github.com/joshsymonds/orrery/internal/notice"
	"github.com/joshsymonds/orrery/internal/push"
	"github.com/joshsymonds/orrery/internal/store"
)

const (
	// WatchRecheck is how long a watched notice waits before it is checked again.
	WatchRecheck = 5 * time.Second
	// DeskWindow is how long after the desk's last input the desk still counts as at hand.
	DeskWindow = 2 * time.Minute
	// Escalation is how long a notice at the desk waits unseen before the phone is pushed.
	Escalation = 5 * time.Minute
	// JudgeDelay is how long a judged notice waits unwatched before it is judged, unless Config.JudgeDelay names
	// another wait.
	JudgeDelay = 10 * time.Second
	// NoJudgeDelay is the Config.JudgeDelay that judges an unwatched judged notice at once. It is negative, since a zero
	// Config.JudgeDelay selects JudgeDelay.
	NoJudgeDelay time.Duration = -1
	// JudgeTimeout is how long a judge may run before its context is canceled. A judge still running then is late.
	JudgeTimeout = 15 * time.Second
)

// Reasons written to the log. Clauses join with "; ", and a verdict's Why follows its word after ": ".
const (
	reasonAtDesk         = "at the desk"
	reasonAway           = "away"
	reasonWatching       = "watching"
	reasonUnseen         = "unseen after 5 minutes"
	reasonChanged        = "changed"
	reasonSeen           = "seen"
	reasonShutdown       = "shutdown"
	reasonUnneeded       = "unneeded"
	reasonNeeded         = "needed"
	reasonJudgeFailed    = "judge failed"
	reasonJudgeLate      = "judge late"
	reasonDeskFailed     = "desk notice failed"
	reasonNoSubscription = "no push subscription"
	reasonNotRestored    = "not restored"
	reasonRaised         = "raised"
)

// Verdict is Judge's answer on a notice. Needed routes the notice as usual. Why, when not empty, is written to the
// log.
type Verdict struct {
	Needed bool
	Why    string
}

// DeskSink posts notices to the open desk links and reports the newest web input, in unix seconds. *deskstream.Hub
// satisfies it.
type DeskSink interface {
	Post(deskstream.Notice)
	Desk() int64
}

// PageSink shows a notice in open web pages until it ends. *inapp.Hub satisfies it.
type PageSink interface {
	Show(key notice.Key, n deskstream.Notice)
	End(key notice.Key)
}

// PhoneSink sends push notices and clears. *notice.Notices satisfies it.
type PhoneSink interface {
	Notify(ctx context.Context, key notice.Key, build func(context.Context) (push.Notification, error), sent func())
	Seen(ctx context.Context, key notice.Key, seen int64)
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
	// SeenKey records that the owner saw the notices of key at at, in unix seconds.
	SeenKey(ctx context.Context, key notice.Key, at int64)
}

// Source is what a notice needs to be rebuilt after a restart. Kind names the source and Data is its bytes. A zero
// Kind means the notice has no source.
type Source struct {
	Kind string
	Data []byte
}

// Notice is one waiting or done notice to route. A non-empty Silent is the reason it goes nowhere. A nil
// Watching is never watched. A nil Judge is never judged. A Source with a Kind keeps the notice's row in the store,
// and a non-nil Told is written into each of those rows, marking its turn or tell told in the same write. AlertID, when
// not empty, is the id of the alert the notice raises in the Inbox; empty mints one.
type Notice struct {
	Key      notice.Key
	State    string
	Silent   string
	Source   Source
	Told     *store.ToldMark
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
// any negative value, judges at once. StoreAfter arms
// the bound on each store call the Router makes, and a nil StoreAfter uses time.AfterFunc. A nil Pages shows nothing.
// Viewing reports whether the page views key now: a notice whose key it reports is held as a watched notice is, and a
// nil Viewing reports none. Rebuild maps each source kind to its Rebuild; a stored row of a kind it lacks is not
// restored. Attach calls each Rebuild under the Router's lock, so a Rebuild must not call the Router. Inbox, when not
// nil, raises each routed notice as an alert in place of the pages and the phone: the desk still gets its notice, and
// the phone and the pages get nothing. A nil Inbox keeps the desk, pages and phone path.
type Config struct {
	Host       string
	Now        func() time.Time
	After      func(d time.Duration, f func()) (stop func() bool)
	StoreAfter func(d time.Duration, f func()) (stop func() bool)
	JudgeDelay time.Duration
	Desk       DeskSink
	Phone      PhoneSink
	Pages      PageSink
	Viewing    func(key notice.Key) bool
	Subscribed func() (bool, error)
	Log        Recorder
	Logger     *slog.Logger
	Rebuild    map[string]Rebuild
	Inbox      InboxSink
}

// Router decides where each notice goes and writes one Line per ping or silence. Each notice it delivers to the desk is
// also kept in the notice history of the store Attach was given, and Seen and ReadAll mark those rows read.
type Router struct {
	cfg Config

	mu sync.Mutex
	// idle is signaled when running drops to zero. It is tied to mu.
	idle *sync.Cond
	// running counts the routing decisions that have started and not finished.
	running int
	seq     uint64
	pending map[notice.Key]*entry
	// putRow and deleteRow write to the store Attach was given, each under the store-call bound; both are nil until
	// Attach.
	// rowID is the highest row id given out.
	putRow    func(store.NoticeRow) error
	deleteRow func(int64) error
	rowID     int64
	// history is the store the notice history is kept in, and unread the keys that have an unread history row, as far
	// as the Router knows. Both are set by Attach: history is nil until then, and so is unread.
	history Rows
	unread  map[notice.Key]bool
	// rowPuts are the entries whose last row write failed, and rowDeletes the ids whose delete failed, each with the
	// key it is logged under. A later row write, the retry RowRetry after a failure, or Close retries them.
	rowPuts    map[int64]*entry
	rowDeletes map[int64]notice.Key
	// rowRetry stops the armed retry of the failed row writes, and is nil while none is armed. closed is set once Close
	// has begun, after which no retry is armed.
	rowRetry func() bool
	closed   bool
	// beforeAttach holds the keys that saw a Notify before Attach, so a stored row for one of them is older than a
	// notice. It is nil once Attach has run.
	beforeAttach map[notice.Key]bool
}

// entry is a notice waiting for its route. Its fields are guarded by Router.mu, except n, which never changes. phase
// is the wait ent is in, due is when that wait runs out in unix ms, and row is the id of ent's stored row, 0 for none.
// silent is the Silent flag of that row. shown is whether ent's desk notice is showing on Pages. alertID is the id of
// the alert ent raises in the Inbox, kept in its row, and empty when no Inbox is set.
type entry struct {
	seq         uint64
	n           Notice
	at          int64
	phase       string
	due         int64
	row         int64
	silent      bool
	shown       bool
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
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.DiscardHandler)
	}
	router := &Router{
		cfg:          cfg,
		pending:      make(map[notice.Key]*entry),
		rowPuts:      make(map[int64]*entry),
		rowDeletes:   make(map[int64]notice.Key),
		beforeAttach: make(map[notice.Key]bool),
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
	if r.cfg.Inbox != nil {
		ent.alertID = incoming.AlertID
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
	if ent := r.pending[key]; ent != nil {
		r.endLocked(ent, None, reasonChanged)
	}
}

// Seen forwards seen to the phone, which clears the push of key's notice when it has one. It ends the pending notice
// for key when that notice was recorded at or before seen. When key has an unread history row, it marks read the rows
// of key's history at or before seen.
func (r *Router) Seen(ctx context.Context, key notice.Key, seen int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.cfg.Inbox != nil {
		r.cfg.Inbox.SeenKey(ctx, key, seen)
	} else {
		r.cfg.Phone.Seen(ctx, key, seen)
	}
	if ent := r.pending[key]; ent != nil && seen >= ent.at {
		r.endLocked(ent, None, reasonSeen)
	}
	if r.cfg.Inbox == nil {
		r.markHistoryLocked(ctx, key, seen)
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
	if r.rowRetry != nil {
		r.rowRetry()
		r.rowRetry = nil
	}
	r.retryLocked()
	for _, ent := range r.sortedPendingLocked() {
		if r.rowStoredLocked(ent) {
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

// judge asks ent's Judge under a context that JudgeTimeout cancels, and routes ent by the answer. A judge that
// fails or runs late routes ent as needed, and the reason says so.
func (r *Router) judge(ctx context.Context, ent *entry) {
	jctx, cancel := context.WithCancel(ctx)
	stop := r.cfg.After(JudgeTimeout, cancel)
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

// unneeded sends ent to the desk quietly and to the phone silently, at once. Nothing escalates it. A design notice whose
// desk notice failed to build ends with that failure and reaches no sink, as route leaves it.
func (r *Router) unneeded(ctx context.Context, ent *entry, why string) {
	dn, built := r.buildDesk(ctx, ent)
	dn.Quiet = true
	reason := reasonUnneeded + whyClause(why)
	if !built && isDesign(ent.n.Key) {
		r.endUnbuilt(ent, reason)
		return
	}
	if r.cfg.Inbox != nil {
		r.raise(ctx, ent, dn, built, true, reason)
		return
	}
	r.deliver(ctx, ent, dn, built, silent(ent.n.Push), true, reason)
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

// route sends ent to the desk when the desk is at hand, and away otherwise. clause is added to the reason of the
// line route writes. A design notice whose desk notice failed to build ends with that failure and reaches no sink.
func (r *Router) route(ctx context.Context, ent *entry, clause string) {
	if r.cfg.Inbox != nil {
		r.routeInbox(ctx, ent, clause)
		return
	}
	atDesk := r.cfg.Desk.Desk() >= r.cfg.Now().Add(-DeskWindow).Unix()
	dn, built := r.buildDesk(ctx, ent)
	if !built && isDesign(ent.n.Key) {
		reason := reasonAway + clause
		if atDesk {
			reason = reasonAtDesk + clause
		}
		r.endUnbuilt(ent, reason)
		return
	}
	if atDesk && built {
		r.atDesk(ctx, ent, dn, clause)
		return
	}
	r.deliver(ctx, ent, dn, built, ent.n.Push, false, reasonAway+clause)
}

// endUnbuilt ends ent, a design notice whose desk notice failed to build, with reason and the failure. Nothing is
// posted, shown or pushed.
func (r *Router) endUnbuilt(ent *entry, reason string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if ent.ended {
		return
	}
	r.endLocked(ent, None, reason+"; "+reasonDeskFailed)
}

// atDesk posts the desk notice, shows it on Pages, and arms the escalation that pushes the phone if ent stays unseen.
func (r *Router) atDesk(ctx context.Context, ent *entry, dn deskstream.Notice, clause string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if ent.ended {
		return
	}
	ent.phase, ent.due = phaseDesk, r.dueIn(Escalation)
	r.rowLocked(ent)
	r.cfg.Desk.Post(dn)
	r.recordHistoryLocked(ctx, ent, dn)
	if r.cfg.Pages != nil {
		r.cfg.Pages.Show(ent.n.Key, dn)
		ent.shown = true
	}
	r.lineLocked(ent.n.Key, ent.n.State, Desk, reasonAtDesk+clause)
	r.laterLocked(ent, Escalation, func() { r.escalate(ctx, ent) })
}

// routeInbox routes ent with Config.Inbox set: it raises ent's alert, and asks nothing of the desk's input. A design
// notice whose desk notice failed to build ends as route ends it, with the desk's state in its reason.
func (r *Router) routeInbox(ctx context.Context, ent *entry, clause string) {
	dn, built := r.buildDesk(ctx, ent)
	if !built && isDesign(ent.n.Key) {
		reason := reasonAway + clause
		if r.cfg.Desk.Desk() >= r.cfg.Now().Add(-DeskWindow).Unix() {
			reason = reasonAtDesk + clause
		}
		r.endUnbuilt(ent, reason)
		return
	}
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
	if built {
		r.cfg.Desk.Post(dn)
	}
	r.lineLocked(ent.n.Key, ent.n.State, Inbox, reason)
	a := alertOf(ent, dn)
	r.mu.Unlock()
	r.raiseAlert(ctx, ent, a)
}

// reraise raises the restored ent again, as reraiseLocked began, with the desk notice it rebuilds to. Nothing is posted
// and no line is written, since the notice's first raise did both. A design notice whose desk notice fails to build now
// ends with that failure, as route ends it.
func (r *Router) reraise(ctx context.Context, ent *entry) {
	dn, built := r.buildDesk(ctx, ent)
	r.mu.Lock()
	if ent.ended {
		r.mu.Unlock()
		return
	}
	if !built && isDesign(ent.n.Key) {
		r.endLocked(ent, None, reasonNotRestored+"; "+reasonDeskFailed)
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

// settleLocked deletes ent's raised row once the Inbox has settled its alert, so a restart does not raise it again. ent
// stays pending until it is seen or ends, and has no row after this. The caller holds r.mu.
func (r *Router) settleLocked(ent *entry) {
	if ent.ended || ent.row == 0 {
		return
	}
	r.deleteRowLocked(ent)
	ent.row = 0
}

// alertOf is the alert ent raises in the Inbox, with dn as its desk notice. It is quiet when ent's row is silent, and
// its push is silent then too. The caller holds r.mu.
func alertOf(ent *entry, dn deskstream.Notice) alertinbox.Alert {
	build := ent.n.Push
	if ent.silent {
		build = silent(build)
	}
	return alertinbox.Alert{
		ID:       ent.alertID,
		Key:      ent.n.Key,
		State:    dn.State,
		Title:    dn.Title,
		Body:     dn.Body,
		Block:    dn.Block,
		BlockRef: dn.BlockRef,
		Message:  dn.Message,
		Quiet:    ent.silent,
		Push:     build,
	}
}

// mintID gives ent an alert id when it has none, a new one from alertinbox.MintID. The caller holds r.mu.
func (ent *entry) mintID() {
	if ent.alertID == "" {
		ent.alertID = alertinbox.MintID()
	}
}

// deliver posts the desk notice when one was built and hands build to the phone when a subscription exists. quiet is
// whether build is the silent push. It ends ent with reason, plus a clause for each of those that does not happen.
func (r *Router) deliver(ctx context.Context, ent *entry, dn deskstream.Notice, built bool,
	build func(context.Context) (push.Notification, error), quiet bool, reason string) {
	subscribed := r.subscribed()
	r.mu.Lock()
	defer r.mu.Unlock()
	if ent.ended {
		return
	}
	onDesk := false
	if built {
		r.cfg.Desk.Post(dn)
		r.recordHistoryLocked(ctx, ent, dn)
		onDesk = true
	} else {
		reason += "; " + reasonDeskFailed
	}
	if !subscribed {
		r.endLocked(ent, routeOf(onDesk, false), reason+"; "+reasonNoSubscription)
		return
	}
	r.handOffLocked(ctx, ent, build, quiet, routeOf(onDesk, true), reason)
}

// escalate runs once ent has waited Escalation at the desk. If ent is still pending it goes to the phone and ends.
func (r *Router) escalate(ctx context.Context, ent *entry) {
	subscribed := r.subscribed()
	r.mu.Lock()
	defer r.mu.Unlock()
	if ent.ended {
		return
	}
	if !subscribed {
		r.endLocked(ent, None, reasonUnseen+"; "+reasonNoSubscription)
		return
	}
	r.handOffLocked(ctx, ent, ent.n.Push, false, Phone, reasonUnseen)
}

// handOffLocked hands build to the phone, then ends ent with routed and reason. When ent has a row, the row is first
// written as sending, with quiet as its Silent flag, and it stays until the phone's publish report deletes it by id.
// An entry without a row has nothing to keep. The caller holds r.mu.
func (r *Router) handOffLocked(ctx context.Context, ent *entry, build func(context.Context) (push.Notification, error),
	quiet bool, routed, reason string) {
	var sent func()
	if ent.row != 0 {
		ent.phase, ent.due, ent.silent = phaseSending, 0, quiet
		r.rowLocked(ent)
		sent = func() {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.deleteRowLocked(ent)
		}
	}
	r.cfg.Phone.Notify(ctx, ent.n.Key, build, sent)
	r.stopLocked(ent)
	r.lineLocked(ent.n.Key, ent.n.State, routed, reason)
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

// stopLocked stops ent's timer and stops treating ent as pending, without a line. When ent was shown on Pages, its
// notice there ends. The caller holds r.mu.
func (r *Router) stopLocked(ent *entry) {
	ent.ended = true
	if ent.stop != nil {
		ent.stop()
	}
	ent.stop = nil
	if r.pending[ent.n.Key] == ent {
		delete(r.pending, ent.n.Key)
	}
	if ent.shown {
		ent.shown = false
		r.cfg.Pages.End(ent.n.Key)
	}
}

// lineLocked writes one line for the notice at key and state. The caller holds r.mu.
func (r *Router) lineLocked(key notice.Key, state, routed, reason string) {
	line := Line{
		Time:    r.cfg.Now().Unix(),
		Host:    r.cfg.Host,
		Pane:    key.Pane,
		Session: key.Session,
		Epic:    key.Epic,
		State:   state,
		Route:   routed,
		Reason:  reason,
	}
	if err := r.cfg.Log.Write(line); err != nil {
		r.cfg.Logger.Error("write notice line", "error", err)
	}
}

// isDesign reports whether key is a design key, which names a design's epic, contract, question or step.
func isDesign(key notice.Key) bool {
	return key.Design != ""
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

// subscribed reports whether a push subscription exists. An error reads as subscribed, so the push is attempted.
func (r *Router) subscribed() bool {
	ok, err := r.cfg.Subscribed()
	if err != nil {
		r.cfg.Logger.Error("check push subscription", "error", err)
		return true
	}
	return ok
}

// routeOf names the sinks a notice reached.
func routeOf(onDesk, toPhone bool) string {
	switch {
	case onDesk && toPhone:
		return DeskPhone
	case onDesk:
		return Desk
	case toPhone:
		return Phone
	default:
		return None
	}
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
