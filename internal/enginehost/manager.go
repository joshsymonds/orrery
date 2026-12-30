package enginehost

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/joshsymonds/vada/internal/engine/session"
	"github.com/joshsymonds/vada/internal/engine/transport"
	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
	"github.com/joshsymonds/vada/internal/holder"
	"github.com/joshsymonds/vada/internal/holderhost"
	"github.com/joshsymonds/vada/internal/hostexec"
	"github.com/joshsymonds/vada/internal/ledger"
	"github.com/joshsymonds/vada/internal/node"
	"github.com/joshsymonds/vada/internal/protocol"
	"github.com/joshsymonds/vada/internal/roles"
	"github.com/joshsymonds/vada/internal/store"
	"github.com/joshsymonds/vada/internal/telemetry"
)

// ErrNoSession reports an id with no engine row, or a Stop, Answer or Interrupt of a session that is not live.
var ErrNoSession = errors.New("no such session")

// ErrNotResumable reports a Resume of an engine row that is not interrupted or lost, or whose session has no Claude
// session to resume. The error's text says which.
var ErrNotResumable = errors.New("session cannot be resumed")

// ErrBadDir reports a Start whose directory is not an absolute path to an existing directory.
var ErrBadDir = errors.New("session directory must be an existing absolute directory")

// ErrEmptyPrompt reports a Start with an empty first prompt.
var ErrEmptyPrompt = errors.New("session prompt is empty")

// ErrBadModel reports a Start whose model is set but is not 1 to 64 bytes of letters, digits and . _ - [ ] : that does
// not start with -.
var ErrBadModel = errors.New("session model must be 1 to 64 letters, digits or . _ - [ ] : and not start with -")

// ErrBadID reports a Start whose id is set but is not 32 lowercase hex digits.
var ErrBadID = errors.New("session id must be 32 lowercase hex digits")

// ErrUnknownHost reports a Start whose host is neither empty, the controller's own name, nor a name in Config.Hosts. The
// start stores nothing.
var ErrUnknownHost = errors.New("session host is not one this controller runs sessions on")

// ErrHostUnreachable reports a command refused because its session's host reads unreachable now (see holderhost.Host.Reach).
// Start, Say and resume no longer refuse so: they queue their work for an unheard host and wait for it as for any other.
var ErrHostUnreachable = errors.New("session host is unreachable")

// ErrBadAnswer reports an Answer that fits neither the options of the open question nor allow or deny for the open
// permission request. The request stays open.
var ErrBadAnswer = errors.New("answer does not fit the open request")

// ErrUnknownPrompt reports a Withdraw of a prompt id that no owner prompt of the session carries: the id is unknown, or
// it names a prompt another sender sent. Withdraw sends nothing.
var ErrUnknownPrompt = errors.New("no owner prompt of the session has that prompt id")

// The roles the bytes of a prompt are observed under when the engine, not a builder, sends it: a conversation's
// prompt, a step's continuation, and a one-shot call (see telemetry.Daemon.PromptSent). A step's start takes its
// builder's role.
const (
	promptRoleConversation = "conversation"
	promptRoleContinue     = "continue"
	promptRoleOneshot      = "oneshot"
)

// errSessionEnded reports a delivery to a session whose process ended after the Say found it live. Say resumes the session
// and delivers once more.
var errSessionEnded = errors.New("session ended before the message was delivered")

// ErrSessionBusy reports a Deliver to a live session that has a request open. Deliver stores and sends nothing for it.
var ErrSessionBusy = errors.New("session is busy")

// ErrCallerStopped reports a Deliver to a session whose row is stopped, as the owner's Stop leaves it. Deliver resumes
// nothing and sends nothing to it.
var ErrCallerStopped = errors.New("session was stopped")

// ErrCallerQuiet reports a Deliver to a live session that the owner interrupted and has said nothing to since (see
// liveSession). Deliver stores and sends nothing for it.
var ErrCallerQuiet = errors.New("session was interrupted by its owner")

// ErrCallerFailed holds cron fires and explicit Daybreak caller events while a failed
// conversation waits for its owner's next message.
var ErrCallerFailed = errors.New("session failed and waits for its owner's next message")

// errManagerClosed reports a Start on a manager that Close has begun closing.
var errManagerClosed = errors.New("session manager is closed")

// denyMessage is the message a permission request denied through Answer gives the session.
const denyMessage = "The Vada host denied this request."

// stepDenyMessage is the message a step's request is denied with. A step has nobody to answer it, so the
// message tells the step to give its answer as the structured return.
const stepDenyMessage = "The Vada host does not answer questions in a step. Do not ask; give your answer as the structured return."

// ownerSpokeMessage is the denial each open request gets when the owner sends a message or an interrupt instead of
// answering it, so the session reads the message instead of waiting on the request.
const ownerSpokeMessage = "The owner did not answer this request; they sent a message or an interrupt instead. Read it and act on it."

// closeWait bounds how long Close waits for the sessions it stops to record their state.
const closeWait = 5 * time.Second

// defaultIdleAfter is how long a session must stay not busy, by the manager's clock, before RunIdle stops it.
const defaultIdleAfter = 10 * time.Minute

// interruptedReason is the reason a session whose turn was running when Close stopped the manager records.
const interruptedReason = "vadad stopped during the turn"

// NoticeSink receives the notices the owner is told about, the changes that end them, and the seen reports that clear
// them. *Notifier satisfies it.
type NoticeSink interface {
	Notify(ctx context.Context, n Notice)
	Changed(ctx context.Context, session string)
	Seen(ctx context.Context, session string, seen time.Time)
}

// Store reads the engine rows Reconcile settles, the ids of the sessions holding unfinished text that Reconcile clears, the
// ids of the quiet sessions that Reconcile holds (see readQuiet), the rows Say resumes, checks and Seen marks, the prompts
// a re-adopted holder has not written and how many prompts were written that no later turn end answers, the owner messages
// a launch of a session carries (OwedPrompts, which Withdraw also reads), the step rows Continue respawns from, the prompt
// Withdraw names, by its prompt id, for its write id and text, the prompts OwnerInterrupt reads for the texts of the write ids
// Claude cancelled, and the tool calls, requests and long calls a turn has stored since its newest turn end, which a
// re-adopted session's open calls are restored from (see restoreCallsLocked). *store.Store satisfies it.
type Store interface {
	EngineSessions(ctx context.Context) ([]store.EngineRow, error)
	EngineTextSessions(ctx context.Context) (map[string]bool, error)
	QuietSessions(ctx context.Context) ([]string, error)
	EngineSession(ctx context.Context, id string) (store.EngineRow, error)
	HolderPrompts(ctx context.Context, id string) ([]store.HolderPrompt, error)
	LaunchPrompts(ctx context.Context, id string) ([]store.HolderPrompt, error)
	HolderPromptsUnanswered(ctx context.Context, id string, written []string) (int, error)
	OwedPrompts(ctx context.Context, id string) ([]store.OwedPrompt, error)
	StoredBlocking(ctx context.Context, id string) (store.TurnBlocking, error)
	Step(ctx context.Context, id string) (store.StepRow, error)
	WakeReceipt(ctx context.Context, id, prompt string, after int64) (sent, started bool, err error)
	PromptWriteBy(ctx context.Context, id, promptID, sender string) (store.PromptWrite, bool, error)
	PromptsOfWrites(ctx context.Context, id string, writeIDs []string) ([]store.WritePrompt, error)
	NoticePrompts(ctx context.Context, id string) ([]store.NoticePrompt, error)
	DeferredReply(ctx context.Context, id string, turnSeq int64) (string, error)
	DeleteSessionCronJobs(ctx context.Context, session string) (int, error)
	RenameSession(ctx context.Context, id, title string) error
}

// Config configures a Manager. Environ is the environment sessions start with, Writer stores their ops, Now stamps them
// (nil is time.Now), Notifier receives the notices of their state changes (nil sends none), Store is the engine rows
// Reconcile, Say and Seen read and Logger reports pump errors (nil discards). HolderScope is the absolute path of
// systemd-run that runs each session's holder in its own user scope, or empty to run holders plainly; with it set, Close
// detaches the sessions instead of stopping them, so their holders keep running. Shell, Claude and StateDir are the login
// shell, the claude name and the state directory that the controller's host, Hosts[HostName], launches its sessions with
// and keeps its holders under; the Manager reads none of them (see holderhost.LocalConfig). A session on another host is
// detached by Close whatever HolderScope is. HolderVersion is the holder wire version this controller speaks when it re-adopts a
// holder, or zero for holder.WireVersion. Metrics counts each holder lost in re-adoption, or nil to count none.
//
// CronWake, when set, is called with a session id after the owner's Say to that session returns nil, after a held
// attach ends and after storing a turn end that leaves a conversation idle. It is called with "" whenever the
// process of a session that is not a step ends. Each call runs on its own goroutine, off the manager's locks (see
// wakeCron).
//
// EventWake, when set, is called with no argument when a caller event may now find its session free to take it: after
// the owner's Say to a session returns nil, when the owner's Say clears a session's quiet, when a session goes live,
// when the last request a session has open closes, and when a session's process ends. It must not block or call the
// manager: the manager calls it synchronously, including under its locks. Nil does nothing (see wakeEvent).
//
// PutOffs stores the owner's put-off marks, which NotNow and BringBack set and clear, and it refuses both as unavailable
// when nil. Panes reads the panes' questions and reports a pane seen to the notice router, which NotNow and BringBack of a
// pane need, so it refuses a pane call as unavailable when nil.
//
// LossJudge decides what happens to a session whose process was lost with its host or its holder (see LossJudge). Nil
// means a loss that needs a judgement tells the owner instead. HostLoad returns the latest load and memory of the host
// it names, which a LossJudge is shown for a lost session.
type Config struct {
	// ServiceSeen marks all current members of a Shipper conversation.
	ServiceSeen   func(context.Context, string) error
	Placement     HostPlacer
	Folders       PageFolders
	Files         hostexec.Hosts
	NativeUsage   *ledger.Ledger
	Shell         string
	Claude        string
	Environ       []string
	HolderScope   string
	StateDir      string
	HolderVersion int
	Writer        *Writer
	Now           func() time.Time
	Notifier      NoticeSink
	Store         Store
	Logger        *slog.Logger
	Metrics       *telemetry.Daemon
	CronWake      func(session string)
	EventWake     func()
	PutOffs       PutOffStore
	Panes         PaneQuestions

	// HostName names the controller. Existing rows without a host retain this locality.
	HostName string
	// Hosts holds the hosts sessions run on, by Vada name, the controller's own, HostName, among them. A session that
	// runs on one is launched through its holderhost.Host.
	Hosts map[string]holderhost.Host

	// AfterFunc arms a timer that calls the function once after the duration, and returns the function that stops the
	// timer, as time.AfterFunc does. A nil AfterFunc wraps time.AfterFunc. The idle deadline of each session is armed
	// through it.
	AfterFunc func(time.Duration, func()) (stop func() bool)

	LossJudge LossJudge
	HostLoad  func(ctx context.Context, host string) (node.Load, error)

	// ResumeHook, when not nil, is called with a session's id once its loss is due to be resumed, before the resume is made (see
	// resumeAfterPump). It is a seam for tests, which hold the resume; production leaves it nil.
	ResumeHook func(id string)
}

// liveSession is one running session: its directory, its process, the done channel closed when its pump has finished,
// and the cancel that frees a pump blocked on a write. exited is set by the pump when it records the process's exit, so
// Stop and Close do not record over the state that exit recorded. rec is the recorder the pump records with, which Stop
// and Close read for the background tasks still running once the pump has finished. turning is set while a turn runs,
// from the send of its prompt or a Started event until its TurnEnded or the process's Exited. interrupting is set by
// Interrupt while a turn runs, until that turn's end, which then sends no notice. ownerInterrupt is set by
// OwnerInterrupt while a turn runs, until that turn's end or the process's Exited, and marks that turn's end as caused
// by the owner (see noteTurnEndedLocked). closing is set by Close before it stops the session. The manager's lock
// guards turning, interrupting, ownerInterrupt, closing, sending, requests, background, awaited, agents, held, returned,
// idleSince, idleTimer and idleStopped, and the pump sets exited under it too. requests holds the ids of the requests the
// host has
// open, background is set while a background task runs, awaited while one of those tasks runs a model (see
// awaitsTask), idleSince is when the session last became not busy (zero while it is busy), idleTimer is the function
// that stops the timer armed for the session's idle deadline (nil while none is armed), and idleStopped is set when a
// check stops the session for being idle. step is set for a step session, which sends no notice. observer receives the hand-offs of a step, which the pump makes, and returned is set from
// a hand-off until Continue sends the step's next prompt, so the step stays busy meanwhile. schema is set for a step
// that runs with a schema, whose init event must list StructuredOutput (see observe). draining is set for a session
// re-adopted from a holder one version older than the controller's, which retireLocked takes out of the live set once
// no turn, request or background task runs and it owes no answer, and retired is set once it has. stopped is closed
// once the stop of a retired session returns, which is once its holder has ended and its directory is removed. sending
// counts the sends of a prompt that markSending or claimStep began and send has not ended, so a draining session is
// not retired between the start of a send and its end. held is set when a turn of a session that is not a step ends
// while a task that runs a model is listed (see agents and noteTurnEndedLocked): no turn runs, and the session stays
// working, not done, until the turn claude starts when the task ends. Anything that marks a turn running clears it, and
// so does an exit, the owner's interrupt and an idle stop; the manager's lock guards it.
type liveSession struct {
	hostName       string
	model          string
	effort         string
	id             string
	dir            string
	sess           *session.Attached
	host           holderhost.Host
	rec            *recorder
	done           chan struct{}
	stopped        chan struct{}
	cancel         context.CancelFunc
	step           bool
	agent          string
	schema         bool
	observer       StepObserver
	exited         bool
	turning        bool
	interrupting   bool
	ownerInterrupt bool
	closing        bool
	draining       bool
	retired        bool
	sending        int
	requests       map[string]struct{}
	background     bool
	awaited        bool
	// agents is set while a listed background task runs a model (see awaitsTask), which a turn's end of a session that
	// is not a step is held by (see held).
	agents bool
	// bashCalls holds the top-level Bash tool calls of the running turn, by tool use id, and commandTasks the background
	// tasks such a call started, by task id: a command run with run_in_background, which a step waits for (see awaitsCommand).
	// listed is the last report of the background tasks, which claude gives before it reports a command's task started.
	bashCalls    map[string]struct{}
	commandTasks map[string]struct{}
	listed       []session.BackgroundTask
	// calls tracks the main-conversation tool calls the session has open and its turn's blocking (see noteCallsLocked).
	// requestCalls maps each request the host has open that pauses a call to that call's tool use id, so the call
	// resumes once its requests close. Both are guarded by the manager's lock.
	calls        callTracker
	requestCalls map[string]string
	held         bool
	returned     bool
	idleSince    time.Time
	idleTimer    func() bool
	idleStopped  bool
	// longs holds the stuck clocks of the session's open calls, which notice each long call once (see callLongs).
	longs callLongs
	// order is held by the pump while it records a line, by Answer from its send until it has queued the working state, so
	// every op an answer causes is queued after that state, and by deliver while it decides and writes a message, so the
	// pump's turn ends and those decisions never interleave.
	order  sync.Mutex
	bridge bridgePrompts
	// followed is set for a session re-adopted over a remote host's follow (see readoption.followed). holderEnd is set once
	// the exit of such a session that ends it by draining was read, so the session is drained rather than recorded (see
	// drainEnded).
	followed  bool
	holderEnd *session.Exited
	// process is the re-adopted process of a followed session, whose exit record its holder's end is drained by (see
	// followedEnd). It is nil for a session that is not followed.
	process holderhost.Process
	// opened is set for a new conversation, whose first prompt is stored with it (see submitOpening).
	opened bool
}

// Manager starts, stops and tracks headless sessions. Each running session has a pump goroutine that records its
// events through the Writer. Close stops every session and waits for the pumps.
type Manager struct {
	serviceSeen                    func(context.Context, string) error
	files                          hostexec.Hosts
	moves                          *housekeepWake
	generations, moving, transfers sync.Map
	placementUnread                atomic.Bool
	actionCounts                   map[string]int
	nativeUsage                    *ledger.Ledger
	environ                        []string
	holderScope                    string
	// hostName and hosts are Config.HostName and Config.Hosts, which resolveHost names a start's host from. The controller's
	// own host is one of hosts, under hostName.
	placement HostPlacer
	folders   PageFolders
	hostName  string
	hosts     map[string]holderhost.Host
	// holderVersion is the holder wire version the controller speaks when it re-adopts a holder.
	holderVersion int
	// attachTimeout bounds a re-adoption's attach in place of holder.AttachTimeout when it is not zero. Tests set it.
	attachTimeout time.Duration
	// closeWait bounds Close's wait for the pumps in place of the closeWait constant when it is not zero. A test whose
	// store refuses every write by the close, as a crash leaves it, sets it: a pump blocked on a refused write ends only
	// when Close cancels it.
	closeWait time.Duration
	// promptWritten, when set, is called once a send has written its prompt, before the send ends. Tests set it to hold
	// a send open while the turn its prompt opened ends.
	promptWritten func(id string)
	// interruptWritten, when set, is called with the id of a session just before its interrupt is sent, after an owner's
	// interrupt has recorded its engine_interrupt. Tests set it to read the session while the interrupt is pending, or to
	// end the session so the send fails.
	interruptWritten func(id string)
	writer           *Writer
	now              func() time.Time
	notifier         NoticeSink
	goals            *Goals
	replyReads       sync.Map // session id to *replyRead while an owner notice awaits the store
	store            Store
	logger           *slog.Logger
	metrics          *telemetry.Daemon
	// cronWake is Config.CronWake, called on its own goroutine (see wakeCron).
	cronWake func(session string)
	// eventWake is Config.EventWake, called synchronously (see wakeEvent).
	eventWake func()
	// putOffs and panes are Config.PutOffs and Config.Panes, which NotNow and BringBack use.
	putOffs PutOffStore
	panes   PaneQuestions

	pumps sync.WaitGroup
	// calls counts the calls under way that can start or end work (see callsInFlight).
	calls callsInFlight

	mu sync.Mutex
	// sessions holds the running sessions whose pump has not finished.
	sessions map[string]*liveSession
	// stopping holds the retired sessions, and the sessions Release or an idle stop is stopping, by id, until their pump has
	// ended and their stop has returned (see stopRetired and beginStopLocked). A Say or Continue that finds no live session
	// waits for the one held here, so its old holder's directory is gone when it resumes (see awaitStopping).
	stopping map[string]*liveSession
	// stepObservers holds the observer each step was started with, kept after the step stops so a respawn hands its turns
	// to the same observer.
	stepObservers map[string]StepObserver
	// kept holds the drained steps, by id, from their retirement until Stop, Release or a respawn takes them (see
	// retireLocked). Each has no live session.
	kept map[string]*liveSession
	// unlisted holds the ids of the step sessions that Reconcile left for a host it could not list, so their holders
	// are not re-adopted yet (see holdUnlisted). Each is held live for its loop (see StepLive) until its host reads
	// reachable, when reconcileSessionOnReach settles it and releases it (see releaseUnlisted). It is guarded by mu.
	unlisted map[string]bool
	// attachWaits holds the re-adoptions whose process reports an attach wait, by session id: each holder holds its lock and
	// has not answered its attach, so its session is left as it is until the holder answers or its follow settles (see
	// readoptHolder). It is guarded by mu.
	attachWaits map[string]*adoption
	// quiet holds the ids of the sessions the owner's Interrupt left quiet, until the owner's next Say to each clears it.
	// While an id is in it, no caller event starts a turn in that session or resumes it (see claimFree and admitEvent),
	// and Reconcile does not resume it (see resumable). It is kept apart from the live session, so a session the idle
	// check stops stays quiet when it is resumed. A restart restores it from the store's engine_interrupt events that no
	// owner prompt follows, as Reconcile reads them (see readQuiet and Store.QuietSessions), so it stays quiet across a
	// restart until its owner speaks.
	quiet map[string]struct{}
	// quietUnread is set while Reconcile runs after its read of the quiet sessions failed. Which sessions are quiet is then
	// not known, so Reconcile resumes no row (see resumable).
	quietUnread bool
	closed      bool
	// idleDue receives from each idle deadline timer, so RunIdle runs a check. idleQuit is closed by Close, so a timer
	// that fires after Close does not wait for RunIdle (see idleDeadline).
	idleDue  chan struct{}
	idleQuit chan struct{}
	// idleChecks counts the idle checks checkIdle has run, under mu. Only tests read it, to show that no check runs between
	// two deadlines.
	idleChecks int

	// processLocks serializes lifecycle changes for one session across local
	// and remote calls. The map and reference counts are guarded by mu.
	processLocks map[string]*processLock
	// watching holds the cancel of each remote host's watcher, by name (see watchHostAdopting). Close cancels each, so
	// each watcher and the reconciles it runs end. It is guarded by mu.
	watching map[string]*hostWatch
	// watchers counts the goroutines that watch hosts. Close waits for each to end once it has cancelled them.
	watchers sync.WaitGroup
	// resumes counts the resumes that wait for the pump of their session to end (see resumeAfterPump), and the loss
	// judgements that do (see judgeAfterPump). Close waits for each.
	resumes sync.WaitGroup
	// lostResumed holds, by session id, each engine row the manager resumed after a loss (see settleLost). Its value is
	// whether the pump has recorded a turn's end for the row since that resume, which the row's next loss is judged by.
	// It is guarded by mu.
	lostResumed map[string]bool
	// lossWaits holds, by session id, the lost rows that wait for their host to have room, as a LossJudge's verdict of
	// resume_when_room says (see waitForRoom). An owner's Say or Resume ends a wait (see endLossWait). It is guarded by mu.
	lossWaits map[string]*lossWait
	// attemptMu guards attempts, the running keyed calls and any failures
	// retained by their recorded checks (see keyed).
	attemptMu sync.Mutex
	attempts  map[attemptKey]*attempt

	// afterFunc arms the idle deadline timer of each session (Config.AfterFunc).
	afterFunc func(time.Duration, func()) (stop func() bool)

	// lossJudge is Config.LossJudge, and hostLoad is Config.HostLoad (see settleLost and readLoad).
	lossJudge LossJudge
	hostLoad  func(ctx context.Context, host string) (node.Load, error)

	// resumeHook is Config.ResumeHook (see resumeAfterPump). clearHeld is a test seam, nil in production: when set, clearWait calls it
	// between its read of a waiting reason and its clear, and the function it returns runs once the clear has been stored (see
	// TestReadoptFreedLockSettleOrder).
	resumeHook func(id string)
	clearHeld  func(id string) (wrote func())
}

// NewManager returns a Manager for cfg.
func NewManager(cfg Config) *Manager {
	manager := &Manager{
		serviceSeen: cfg.ServiceSeen,
		files:       cfg.Files, moves: newHousekeepWake(nil),
		actionCounts:  map[string]int{},
		nativeUsage:   cfg.NativeUsage,
		processLocks:  make(map[string]*processLock),
		watching:      map[string]*hostWatch{},
		environ:       cfg.Environ,
		holderScope:   cfg.HolderScope,
		hostName:      cfg.HostName,
		placement:     cfg.Placement,
		folders:       cfg.Folders,
		hosts:         cfg.Hosts,
		holderVersion: cfg.HolderVersion,
		writer:        cfg.Writer,
		now:           cfg.Now,
		afterFunc:     cfg.AfterFunc,
		lossJudge:     cfg.LossJudge,
		hostLoad:      cfg.HostLoad,
		resumeHook:    cfg.ResumeHook,
		notifier:      cfg.Notifier,
		store:         cfg.Store,
		logger:        cfg.Logger,
		metrics:       cfg.Metrics,
		cronWake:      cfg.CronWake,
		eventWake:     cfg.EventWake,
		putOffs:       cfg.PutOffs,
		panes:         cfg.Panes,
		sessions:      map[string]*liveSession{},
		stopping:      map[string]*liveSession{},
		stepObservers: map[string]StepObserver{},
		kept:          map[string]*liveSession{},
		unlisted:      map[string]bool{},
		attachWaits:   map[string]*adoption{},
		quiet:         map[string]struct{}{},
		lostResumed:   map[string]bool{},
		lossWaits:     map[string]*lossWait{},
		attempts:      map[attemptKey]*attempt{},
		idleDue:       make(chan struct{}),
		idleQuit:      make(chan struct{}),
	}
	if manager.holderVersion == 0 {
		manager.holderVersion = holder.WireVersion
	}
	if manager.now == nil {
		manager.now = time.Now
	}
	if manager.afterFunc == nil {
		manager.afterFunc = func(d time.Duration, f func()) func() bool { return time.AfterFunc(d, f).Stop }
	}
	if manager.logger == nil {
		manager.logger = slog.New(slog.DiscardHandler)
	}
	if manager.writer != nil {
		manager.writer.setReport(manager.flushedConsumed)
	}
	return manager
}

// flushedConsumed is the Writer's report of the consumed offsets a flush stored. It hands each session's offset and replay-from
// to the session, which stores its cursor once the output it covers is stored (see session.Session.StoreConsumed). A session the
// Manager does not hold has no process to take them.
func (m *Manager) flushedConsumed(_ context.Context, stored []store.EngineConsumed) {
	for _, offset := range stored {
		sess := m.consumerOf(offset.ID)
		if sess == nil {
			continue
		}
		var replayFrom int64
		if offset.ReplayFrom != nil {
			replayFrom = *offset.ReplayFrom
		}
		sess.StoreConsumed(offset.Consumed, replayFrom)
	}
}

// consumerOf returns the session of id that holds a process to store a cursor on: a running session, one that is stopping, or a
// drained one that is kept. It returns nil when the Manager holds none of them.
func (m *Manager) consumerOf(id string) *session.Attached {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, held := range []map[string]*liveSession{m.sessions, m.stopping, m.kept} {
		if live := held[id]; live != nil && live.sess != nil {
			return live.sess
		}
	}
	return nil
}

type processLock struct {
	sync.Mutex
	refs int
}

// lockSession pins the lock before waiting. No network call or mutex wait
// holds m.mu. Stop may temporarily drop the lock while awaiting adoption.
func (m *Manager) lockSession(id string) *processLock {
	m.mu.Lock()
	lock := m.processLocks[id]
	if lock == nil {
		lock = &processLock{}
		m.processLocks[id] = lock
	}
	lock.refs++
	m.mu.Unlock()
	lock.Lock()
	return lock
}

func (m *Manager) unlockSession(id string, lock *processLock) {
	lock.Unlock()
	m.mu.Lock()
	lock.refs--
	if lock.refs == 0 {
		delete(m.processLocks, id)
	}
	m.mu.Unlock()
}

// hostReachable reports whether host reads reachable now. It only reads the host's reach, so nothing waits on the host.
func hostReachable(host holderhost.Host) bool {
	reachable, _ := host.Reach()
	return reachable
}

// SessionReach is the reach of a session: the Vada name of the host its row names, and whether that host reads reachable
// now (see holderhost.Host.Reach). A host that names no host this controller runs sessions on reads unreachable.
type SessionReach struct {
	Host      string
	Reachable bool
}

// Reach returns the reach of session id: the host its row names, and whether that host reads reachable now. It reads the
// row and the host's reach, and stores nothing, so the row is left as it is. It returns an error wrapping ErrNoSession
// when no engine row has id.
func (m *Manager) Reach(ctx context.Context, id string) (SessionReach, error) {
	row, err := m.engineRow(ctx, id)
	if err != nil {
		return SessionReach{}, fmt.Errorf("reach of session %s: %w", id, err)
	}
	if place, hostErr := m.hostOf(row); hostErr == nil {
		return SessionReach{Host: row.Host, Reachable: hostReachable(place.host)}, nil
	}
	return SessionReach{Host: row.Host}, nil
}

// StartRequest is what Start needs: the directory the session runs in, its first prompt, and the model alias it runs.
// An empty Harness and Model select the controller's conversation default. An empty ID mints a session id.
// Client is the X-Vada-Client of the request, stored with the first prompt; empty when none was sent. Host is the Vada
// name of the host the session runs on. Empty selects the configured default or the controller.
//
// Title titles the session, and Effort replaces the effort that the harness and model select, when they are set. With is
// stored in the write that creates the session, so either both are stored or neither is. An op of With must not fail on
// what the store holds: the Writer would send the write again and hold up every session.
type StartRequest struct {
	project         projectGuard
	ExactModel      bool
	PlacementReason string
	PageDefault     bool
	PageFolder      bool
	Goal            *v1.GoalSpec
	OwnerVerified   bool
	Harness         string
	Dir             string
	Prompt          string
	Model           string
	ID              string
	Client          string
	Host            string
	Title           string
	Effort          string
	With            []store.EngineOp
}

// Start starts a session as req describes and returns its id. An empty req.ID mints one. A non-empty req.ID must be 32
// lowercase hex digits, or Start returns an error matching ErrBadID before it stores anything. A req.Host that names no
// host this controller runs sessions on returns an error matching ErrUnknownHost before it stores anything. A non-empty
// req.ID runs as one attempt: while an attempt for it runs, a Start with that id waits for the attempt and returns its
// result, and starts nothing. After folder admission, recording finishes even if ctx ends. A Start whose ctx ends returns ctx's
// error. With no attempt running, a req.ID that already has an engine row returns that id and does nothing else. An
// attempt that fails after it stores the row keeps its error, and a later Start with that id returns the error and does
// nothing else.
// An attempt that fails before it stores the row frees the id. Client-chosen starts return once the
// working row, launch and opener are durable. A caller that asks us to mint an id waits for launch.
// A spawn or prompt failure is recorded on the session with its reason.
func (m *Manager) Start(ctx context.Context, req StartRequest) (string, error) {
	defer m.calls.enter()()
	if req.ID == "" {
		id, err := newSessionID()
		if err != nil {
			return "", err
		}
		return m.start(ctx, id, req)
	}
	if err := checkID(req.ID); err != nil {
		return "", err
	}
	return m.keyed(ctx, attemptKey{session: req.ID},
		func(attemptCtx context.Context) (string, error) {
			_, err := m.engineRow(attemptCtx, req.ID)
			switch {
			case err == nil:
				return req.ID, nil
			case !errors.Is(err, ErrNoSession):
				return "", err
			case protocol.ServiceThread(req.ID):
				// Reserve new IDs only. Older sessions can already have this prefix.
				return "", ErrBadID
			}
			return m.start(ctx, req.ID, req)
		},
		func(ctx context.Context) bool {
			_, err := m.engineRow(ctx, req.ID)
			return !errors.Is(err, ErrNoSession)
		},
	)
}

// attemptKey names a Start (session only) or one sender's prompt within
// a session. An owner can choose the same prompt ID as an event or cron fire.
type attemptKey struct {
	session string
	sender  string
	prompt  string
}

// attempt is a keyed call that is running or has ended. done closes once id and err hold the call's result.
type attempt struct {
	done chan struct{}
	id   string
	err  error
}

// keyed runs the keyed call key as one attempt, unless an attempt with key is running or has kept its error, which it
// waits for or returns instead. run receives a context that ctx's cancellation does not reach, so the attempt finishes
// its store, spawn or resume, and send even when ctx ends. A caller whose ctx ends first returns ctx's error and leaves
// the attempt running. recorded decides whether to retain a failed attempt's
// error for later callers (see execute).
func (m *Manager) keyed(
	ctx context.Context,
	key attemptKey,
	run func(context.Context) (string, error),
	recorded func(context.Context) bool,
) (string, error) {
	m.attemptMu.Lock()
	running, ok := m.attempts[key]
	if !ok {
		running = &attempt{done: make(chan struct{})}
		m.attempts[key] = running
		go m.execute(context.WithoutCancel(ctx), key, running, run, recorded)
	}
	m.attemptMu.Unlock()
	select {
	case <-running.done:
		return running.id, running.err
	case <-ctx.Done():
		return "", fmt.Errorf("wait for keyed call: %w", ctx.Err())
	}
}

// execute runs the attempt, frees its key unless recorded retains the
// failure, and wakes all callers waiting on it.
func (m *Manager) execute(
	ctx context.Context,
	key attemptKey,
	at *attempt,
	run func(context.Context) (string, error),
	recorded func(context.Context) bool,
) {
	at.id, at.err = run(ctx)
	if at.err == nil || !recorded(ctx) {
		m.attemptMu.Lock()
		delete(m.attempts, key)
		m.attemptMu.Unlock()
	}
	close(at.done)
}

// with returns the ops that the request adds to the write that creates session id.
func (req StartRequest) with(id string) []store.EngineOp {
	if req.Title == "" {
		return req.With
	}
	return append([]store.EngineOp{store.EngineTitle{ID: id, Title: req.Title}}, req.With...)
}

// recordUnlaunched records that the stored session id in dir failed to launch on host with cause. A launch that Close ended
// has not failed: the row stays as it is stored, and the next vadad goes on from it.
func (m *Manager) recordUnlaunched(ctx context.Context, id, dir string, host holderhost.Host, cause error) error {
	if open := m.checkOpen() == nil; open || !m.leavesRunning(host) {
		return m.recordFailed(ctx, id, dir, cause, store.EngineUnstartedDiscard{ID: id})
	}
	return nil
}

// start records the session, launch and queued opener together before starting the host process.
// checkStart checks the absolute path without accessing another host's filesystem. A launch
// for an unreachable host waits in its inbox until the host answers.
func (m *Manager) start(ctx context.Context, id string, req StartRequest) (string, error) {
	if err := checkStart(req); err != nil {
		return "", err
	}
	// A stalled folder check must leave with the initiating RPC. Once
	// admitted, a keyed write and launch survive a lost reply.
	place, err := m.placeStart(ctx, &req)
	if failure := ctx.Err(); failure != nil {
		return "", fmt.Errorf("admit session: %w", failure)
	}
	if err != nil {
		return "", err
	}
	if req.ID != "" {
		ctx = context.WithoutCancel(ctx)
	}
	return m.recordStart(ctx, id, req, place)
}

func (m *Manager) recordStart(ctx context.Context, id string, req StartRequest, place placedHost) (string, error) {
	if failure := m.checkOpen(); failure != nil {
		return "", failure
	}
	from := m.now()
	sp, err := m.startSelection(req)
	m.interval(ctx, id, "context", from, sp, err)
	if err != nil {
		return "", err
	}
	sp.host, sp.hostName = place.host, place.name
	sp.effort = cmp.Or(req.Effort, sp.effort)
	writeID, err := newWriteID()
	if err != nil {
		return "", err
	}
	opening, err := openingGoal(id, goalOwner, req.Goal, m.now())
	if err != nil {
		return "", err
	}
	// Record the launch boundary before its first prompt in the same transaction.
	// Re-adoption can then send the original write if the holder missed it.
	lock := m.lockSession(id)
	add := store.EngineAdd{
		ManagedGoals:    true,
		PlacementReason: req.PlacementReason,
		ID:              id,
		Dir:             req.Dir,
		State:           string(protocol.StateWorking),
		Host:            place.name,
		Harness:         sp.harness,
		Model:           sp.model,
		Effort:          sp.effort,
	}
	launch := store.EngineLaunch{ID: id, Model: sp.model, Effort: sp.effort}
	prompt := store.EnginePrompt{
		ID:            id,
		Text:          req.Prompt,
		WriteID:       writeID,
		Client:        req.Client,
		OwnerVerified: req.OwnerVerified,
	}
	queued := store.EnginePromptState{ID: id, WriteID: writeID, State: store.PromptQueued}
	ops := append([]store.EngineOp{add, launch, prompt, queued}, req.with(id)...)
	if req.Goal != nil {
		ops = append(ops, opening)
	}
	if err = m.writer.Commit(ctx, id, ops...); err != nil {
		m.unlockSession(id, lock)
		return "", fmt.Errorf("record session %s: %w", id, err)
	}
	sp.opening = &store.HolderPrompt{WriteID: writeID, Text: req.Prompt}
	if req.Goal != nil {
		sp.opening.Text += "\n\nVada Goal: " + req.Goal.Objective + ". Read goal_get for bounds and guidance. Report progress or completion with evidence via goal_update."
		m.wakeCron(id)
	}
	// Keep the per-session lock through registration. Stop, resume and host
	// reconciliation must not get ahead of the launch that owns this row.
	finish := func() error {
		defer m.unlockSession(id, lock)
		if _, spawnErr := m.launchLive(ctx, id, req.Dir, sp); spawnErr != nil {
			return m.recordUnlaunched(ctx, id, req.Dir, sp.host, spawnErr)
		}
		return nil
	}
	if req.ID == "" {
		return id, finish()
	}
	// keyed already detached this attempt from the request's cancellation.
	leave := m.calls.enter()
	go func() {
		defer leave()
		if finishErr := finish(); finishErr != nil {
			m.logger.ErrorContext(ctx, "record session start failure", "session", id, "err", finishErr)
		}
	}()
	return id, nil
}

// Stop stops the live session id and records it stopped once its pump has stored its last ops. A drained step with no live
// session is recorded stopped the same way, and leaves the drained set (see stopDrained). It returns ErrNoSession when id
// is neither. Unless id is a step, which keeps its own cron, Stop first deletes the cron jobs of id, so none fires into
// the stopped session, whether id is live or idle-stopped. A deletion error is joined into the error Stop returns, and
// the stop goes on. The session lock is held (see lockSession), as resumeSession holds it, and as Release holds the session lock for
// a step, so a respawn cannot take the drained step between the lookup and the stop. A session whose re-adoption waits for its holder's
// answer is stopped too: its holder is killed and the session is recorded stopped (see stopWaiting).
func (m *Manager) Stop(ctx context.Context, id string) error {
	defer m.calls.enter()()
	lock := m.lockSession(id)
	defer m.unlockSession(id, lock)
	m.mu.Lock()
	live := m.sessions[id]
	drained := m.kept[id]
	waiting := m.attachWaits[id]
	m.mu.Unlock()
	var cronErr error
	if drained == nil && (live == nil || !live.step) {
		if _, err := m.store.DeleteSessionCronJobs(ctx, id); err != nil {
			cronErr = fmt.Errorf("delete cron jobs of session %s: %w", id, err)
		}
	}
	switch {
	case live != nil:
		return errors.Join(cronErr, m.stopLive(ctx, live))
	case drained != nil:
		return m.stopDrained(ctx, drained)
	case waiting != nil:
		return errors.Join(cronErr, m.stopWaiting(ctx, id, waiting, &lock.Mutex))
	}
	return errors.Join(cronErr, fmt.Errorf("stop session %s: %w", id, ErrNoSession))
}

// stopLive stops live, the running session, and records it stopped once its pump has stored its last ops. It returns the error of the
// stop, of the clear or of the record, wrapped with the session's id, or nil.
func (m *Manager) stopLive(ctx context.Context, live *liveSession) error {
	m.mu.Lock()
	disarmAllCallLongsLocked(live)
	m.mu.Unlock()
	stopErr := live.sess.Stop()
	if stopErr == nil {
		m.clearStopped(ctx, live)
	}
	recordErr := m.recordStopped(ctx, live, store.EngineOwedDiscard{ID: live.id})
	if stopErr == nil && recordErr == nil {
		return nil
	}
	return fmt.Errorf("stop session %s: %w", live.id, errors.Join(stopErr, recordErr))
}

// stopDrained records the drained step stopped once its pump has ended, then drops it from the drained set. The caller
// holds the session lock. It is dropped even when the record fails, since the step is stopped either way.
func (m *Manager) stopDrained(ctx context.Context, drained *liveSession) error {
	recordErr := m.recordStopped(ctx, drained)
	m.mu.Lock()
	m.dropKeptLocked(drained.id)
	m.mu.Unlock()
	if recordErr != nil {
		return fmt.Errorf("stop session %s: %w", drained.id, recordErr)
	}
	return nil
}

// dropKeptLocked drops the drained step id from the drained set, if it is there (see retireLocked). The caller holds the
// lock.
func (m *Manager) dropKeptLocked(id string) {
	delete(m.kept, id)
}

// Seen marks the engine row id as seen now, and once that is stored reports the seen time to the notifier, which clears
// the session's notice. It returns an error wrapping ErrNoSession when no engine row has that id.
func (m *Manager) Seen(ctx context.Context, id string) error {
	defer m.calls.enter()()
	_, lookupErr := m.engineRow(ctx, id)
	if errors.Is(lookupErr, ErrNoSession) && protocol.ServiceThread(id) {
		if m.serviceSeen != nil && id != protocol.ServiceID("scheduler") {
			return m.serviceSeen(ctx, id)
		}
		// An empty service conversation has no session or holder yet.
		seen := strconv.FormatInt(m.now().Unix(), 10)
		return m.writer.Commit(ctx, id, store.ServiceSeen{ID: id, Seen: seen})
	}
	if lookupErr != nil {
		return fmt.Errorf("mark session %s seen: %w", id, lookupErr)
	}
	now := m.now()
	seen := strconv.FormatInt(now.Unix(), 10)
	if err := m.writer.Commit(ctx, id, store.EngineSet{ID: id, Changes: store.EngineChanges{Seen: &seen}}); err != nil {
		return err
	}
	if m.notifier != nil {
		m.finishReply(ctx, id, false)
		m.notifier.Seen(ctx, id, now)
	}
	return nil
}

// SayRequest is what Say needs: the session ID, the text of the prompt, and the client-chosen PromptID. An empty
// PromptID is replaced by a minted one, so the message is stored under a prompt id like every other. Client is the
// X-Vada-Client of the request, stored with the prompt; empty when none was sent.
type SayRequest struct {
	OwnerVerified bool
	ID            string
	Text          string
	PromptID      string
	Client        string
}

// Say sends req.Text to the session req.ID as its next prompt. A session that is not live is resumed first, from its
// engine row (see resumeSession). The message is written at once, whatever the session is doing: while a turn runs,
// whoever started it, with a background task listed, or idle. Nothing is held and no turn is interrupted (see deliver).
// The prompt it records has the owner as its sender. It records the prompt and the working state before it sends, so the
// stored conversation has the prompt ahead of its reply. An empty req.PromptID is minted first (see newWriteID). The
// attempt for a prompt id runs once per session: while an attempt for it runs, a Say with that id waits for the attempt
// and returns its result, and sends nothing. Once begun, the attempt finishes even if ctx ends, and a Say whose ctx ends
// returns ctx's error. With no attempt running, a req.PromptID that an owner prompt of the session already carries
// makes Say return nil and do nothing else. An attempt that fails after it stores the prompt keeps its error, and a later
// Say with that prompt id returns the error and does nothing else. Once the prompt is recorded, Say succeeds: a send of it
// that then fails is recorded as the session's failed state with its notice, and the message stays queued, so the next
// launch of the session writes it, and Say returns nil (see saySend). A step's failed send still returns its error. A
// record that fails stores nothing and returns its error. It returns ErrEmptyPrompt for empty text, an error wrapping
// ErrNoSession when no engine row has the id, and the errors of resumeSession when a live session cannot be started.
//
// The owner's Say ends the wait of a lost row for its host to have room (see waitForRoom), whether or not the Say is
// then refused, so the owner's call is the one that acts on the row.
func (m *Manager) Say(ctx context.Context, req SayRequest) error {
	return m.sayAs(ctx, req, store.PromptSenderOwner)
}

// sayAs is Say with sender as the sender the prompt is recorded with. A resume sends its prompt through it as the
// engine, so the prompt is not the owner's (see Resume, resumeInterrupted).
func (m *Manager) sayAs(ctx context.Context, req SayRequest, sender string) error {
	defer m.calls.enter()()
	m.endLossWait(req.ID)
	if err := m.sayPrompt(ctx, req, sender); err != nil {
		return err
	}
	m.wakeCron(req.ID)
	m.wakeEvent()
	return nil
}

// sayPrompt sends req as Say does, recorded with sender as its sender, without the call of the cron hook that Say makes
// once it returns nil.
func (m *Manager) sayPrompt(ctx context.Context, req SayRequest, sender string) error {
	if req.Text == "" {
		return ErrEmptyPrompt
	}
	if req.PromptID == "" {
		promptID, err := newWriteID()
		if err != nil {
			return fmt.Errorf("prompt id of session %s: %w", req.ID, err)
		}
		req.PromptID = promptID
	}
	key := attemptKey{session: req.ID, sender: sender, prompt: req.PromptID}
	_, err := m.keyed(
		ctx, key,
		func(ctx context.Context) (string, error) {
			recorded, err := m.promptRecorded(ctx, key, 0)
			if err != nil {
				return "", err
			}
			if recorded {
				return "", nil
			}
			return "", m.say(ctx, req, sender)
		},
		func(ctx context.Context) bool {
			recorded, err := m.promptRecorded(ctx, key, 0)
			return recorded || err != nil
		},
	)
	return err
}

// promptRecorded checks this sender's writes only. A discarded event is owed
// again, while an owner or cron prompt always retains its idempotency key.
func (m *Manager) promptRecorded(ctx context.Context, key attemptKey, after int64) (bool, error) {
	var sent bool
	var err error
	if key.sender == store.PromptSenderEvent {
		sent, _, err = m.store.WakeReceipt(ctx, key.session, key.prompt, after)
		if err != nil {
			err = errors.Join(errReceiptRead, err)
		}
	} else {
		_, sent, err = m.store.PromptWriteBy(ctx, key.session, key.prompt, key.sender)
	}
	if err != nil {
		return false, fmt.Errorf("check prompt %s of session %s: %w", key.prompt, key.session, err)
	}
	return sent, nil
}

// say delivers the message of req as Say does, without the check of its prompt id. A session that is not live is resumed
// first, unless its re-adoption waits for its holder's answer: the message is then stored, and sent once the holder answers (see
// resumeOrQueue). A live one whose host reads unreachable is delivered to all the same: the delivery's host work waits in the host's
// inbox until the host answers. A session that ends between the lookup and the delivery is resumed once more, then the
// delivery fails.
func (m *Manager) say(ctx context.Context, req SayRequest, sender string) error {
	if queued, err := m.queueMove(ctx, req, sender); queued {
		return err
	}
	live, err := m.live(req.ID)
	if errors.Is(err, ErrNoSession) {
		message := store.EnginePrompt{
			ID:            req.ID,
			Text:          req.Text,
			PromptID:      req.PromptID,
			Sender:        sender,
			Client:        req.Client,
			OwnerVerified: req.OwnerVerified,
		}
		var queued bool
		live, queued, err = m.resumeOrQueue(ctx, req.ID, &message, nil)
		if queued {
			if err != nil {
				return fmt.Errorf("say to session %s: %w", req.ID, err)
			}
			return nil
		}
	}
	if err != nil {
		return fmt.Errorf("say to session %s: %w", req.ID, err)
	}
	err = m.deliver(ctx, live, req, sender)
	if errors.Is(err, errSessionEnded) {
		if live, _, err = m.resumeOrQueue(ctx, req.ID, nil, nil); err == nil {
			err = m.deliver(ctx, live, req, sender)
		}
	}
	if err != nil {
		return fmt.Errorf("say to session %s: %w", req.ID, err)
	}
	return nil
}

// deliver writes the message of req to live, recorded with sender (see decide), and sends it.
func (m *Manager) deliver(ctx context.Context, live *liveSession, req SayRequest, sender string) error {
	if live.step {
		if err := m.checkStepOpen(ctx, live.id); err != nil {
			return err
		}
		if !continues(ctx, live.observer) {
			return ErrDeliveryRefused
		}
	}
	sendNow, err := m.decide(ctx, live, req, sender)
	if err != nil {
		return err
	}
	return sendNow()
}

// decide makes the delivery decision for req on live under live's order lock, so it is made against the session's turn
// as the pump leaves it. A request the session has open is declined first (see declineLocked). The message clears the
// quiet that his Interrupt set, whether the owner's Say or a resume sends it, so caller events are delivered again (see
// claimFree). Every message is then written at once as the session's next prompt, recorded with sender, whatever the
// session is doing: a turn running, whoever started it, a background task listed, or the session idle. A bridge
// without targeted interrupts takes the recorded message after the current turn (see liveSession.prompt).
// No turn is interrupted. decide returns the send to make once the lock is released, since a send waits on the
// holder and the pump needs the lock to record the turn end the send follows. It returns errSessionEnded when live is
// no longer the session the manager runs.
func (m *Manager) decide(ctx context.Context, live *liveSession, req SayRequest, sender string) (func() error, error) {
	live.order.Lock()
	defer live.order.Unlock()
	if !m.isLive(live) {
		return nil, errSessionEnded
	}
	message := store.EnginePrompt{
		ID:            live.id,
		Text:          req.Text,
		PromptID:      req.PromptID,
		Sender:        sender,
		Client:        req.Client,
		OwnerVerified: req.OwnerVerified,
	}
	if err := m.declineLocked(ctx, live); err != nil {
		return nil, err
	}
	if live.step {
		m.markSending(live)
		return func() error { return m.send(ctx, live, message) }, nil
	}
	m.mu.Lock()
	if _, quiet := m.quiet[live.id]; quiet {
		delete(m.quiet, live.id)
		m.wakeEvent()
	}
	m.mu.Unlock()
	wasTurning := m.markSending(live)
	return func() error { return m.saySend(ctx, live, message, wasTurning) }, nil
}

// isLive reports whether live is the session the manager runs under its id, whose pump has not ended.
func (m *Manager) isLive(live *liveSession) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.sessions[live.id] == live
}

// declineOpen denies every request live has open with ownerSpokeMessage, so a session waiting on a question or a
// permission reads the owner's message or interrupt instead of holding it behind the request. It is declineLocked under
// live's order lock.
func (m *Manager) declineOpen(ctx context.Context, live *liveSession) error {
	live.order.Lock()
	defer live.order.Unlock()
	return m.declineLocked(ctx, live)
}

// declineLocked denies every request live has open, as declineOpen does. A request the session already answered or
// withdrew is skipped. When it denies any, it records the session working with no question. The caller holds live's order
// lock.
func (m *Manager) declineLocked(ctx context.Context, live *liveSession) error {
	m.mu.Lock()
	open := slices.Collect(maps.Keys(live.requests))
	m.mu.Unlock()
	declined := false
	for _, requestID := range open {
		err := live.sess.Deny(requestID, ownerSpokeMessage)
		if errors.Is(err, session.ErrNoPendingRequest) {
			m.closeRequest(live, requestID)
			continue
		}
		if err != nil {
			return fmt.Errorf("decline request %s: %w", requestID, err)
		}
		m.closeRequest(live, requestID)
		declined = true
	}
	if !declined {
		return nil
	}
	working := string(protocol.StateWorking)
	question := ""
	if err := m.writer.Put(ctx, live.id, observedOp{
		store.EngineSet{
			ID: live.id,
			Changes: store.EngineChanges{
				State:    &working,
				Question: &question,
			},
		},
		ledger.Execution{Action: observedAnswer, Ref: "", Outcome: "declined"},
	}); err != nil {
		return fmt.Errorf("record session %s working: %w", live.id, err)
	}
	if !live.step {
		m.changed(ctx, live.id)
	}
	return nil
}

// Resume sends resumePrompt to the session id as its next prompt, through Say's path, so that its interrupted or lost
// turn continues on its Claude session. The prompt is recorded with the engine as its sender, not the owner's. It
// returns an error wrapping ErrNoSession when no engine row has id, and an error wrapping ErrNotResumable, saying which
// condition failed, when the row is neither interrupted nor lost, or has no saved thread. A refused Resume sends
// nothing.
func (m *Manager) Resume(ctx context.Context, id string) error {
	defer m.calls.enter()()
	row, err := m.engineRow(ctx, id)
	if err != nil {
		return fmt.Errorf("resume session %s: %w", id, err)
	}
	if row.State != stateInterrupted && row.State != stateLost {
		return fmt.Errorf(
			"resume session %s: %w: its state is %s, not %s or %s", id, ErrNotResumable, row.State, stateInterrupted,
			stateLost,
		)
	}
	if savedThread(row) == "" {
		if roles.Bridged(row.Harness) {
			return fmt.Errorf("resume session %s: %w: it has no %s thread", id, ErrNotResumable, row.Harness)
		}
		if row.Harness == roles.HarnessCodex {
			return fmt.Errorf("resume session %s: %w: it has no Codex thread", id, ErrNotResumable)
		}
		return fmt.Errorf("resume session %s: %w: it has no Claude session", id, ErrNotResumable)
	}
	return m.sayAs(ctx, SayRequest{ID: id, Text: resumePrompt}, store.PromptSenderEngine)
}

// DeliverRequest is what Deliver needs: the session ID, the text of the event's prompt, and the PromptID that the
// prompt is deduplicated by. An empty PromptID is not deduplicated. After is
// the event cursor before the first delivery attempt, zero for all history.
type DeliverRequest struct {
	After    int64
	ID       string
	Text     string
	PromptID string
}

// Deliver sends req.Text to the headless session req.ID as its next prompt at once, stored with the sender event and
// req.PromptID. Whatever the session is doing takes it: a turn running, whoever started it, a background task listed,
// or an idle session. A session whose re-adoption waits for its holder's answer stores the text, which is sent once the holder answers,
// and starts no process (see resumeOrQueue). Unlike Say, it never answers, denies or declines a request the session has open. A live session
// that has a request open returns ErrSessionBusy and stores and sends nothing, so the caller delivers the text once the
// request is answered. A live session that the owner interrupted and has said nothing to since returns ErrCallerQuiet
// and stores and sends nothing, so the caller delivers the text once the owner has spoken. A session that is not live is
// resumed from its row, as Say resumes one, unless its row is stopped, which returns ErrCallerStopped, or the owner
// interrupted it and has said nothing to it since, as when the idle check stopped it after his Interrupt, which returns
// ErrCallerQuiet and resumes nothing. A step session returns an error naming it. A non-empty req.PromptID that an
// event prompt of this session carries after req.After makes Deliver return nil, including after restart. It
// returns ErrEmptyPrompt for empty text. A non-empty req.PromptID runs as one attempt per session and prompt id, as
// Say's does (see keyed).
func (m *Manager) Deliver(ctx context.Context, req DeliverRequest) error {
	defer m.calls.enter()()
	return m.deliverKeyed(ctx, req, store.PromptSenderEvent, m.deliverEvent)
}

// DeliverCron sends req.Text to the headless session req.ID as its next prompt, stored with the sender cron and
// req.PromptID, for a cron fire the session's jobs owe. It shares Deliver's handling of empty text, its keyed attempt
// and its prompt-id check, and like Deliver it never answers, denies or declines a request the session has open. A live
// session is claimed only when no turn runs, no request is open and it has no hand-off, so a running background task
// does not hold it: a session that is busy returns ErrSessionBusy and stores and sends nothing. A live session that the
// owner interrupted and has said nothing to since returns ErrCallerQuiet. A session that is not live is resumed from its
// row, unless its row is stopped, which returns ErrCallerStopped, failed, which returns ErrCallerFailed, or the owner
// interrupted it and has said nothing to it since, which returns ErrCallerQuiet; each of those starts no process. A session whose
// re-adoption waits for its holder's answer stores the text, which is sent once the holder answers, and starts no process. A step
// session returns an error naming it.
func (m *Manager) DeliverCron(ctx context.Context, req DeliverRequest) error {
	defer m.calls.enter()()
	return m.deliverKeyed(ctx, req, store.PromptSenderCron, m.deliverCron)
}

// deliverKeyed shares concurrent attempts by sender and prompt. For events,
// recheck the durable receipt on every retry. A temporary refusal or read
// failure cannot settle delivery, and even a queued write may be discarded.
func (m *Manager) deliverKeyed(
	ctx context.Context, req DeliverRequest, sender string, deliver func(context.Context, DeliverRequest) error,
) error {
	if req.Text == "" {
		return ErrEmptyPrompt
	}
	if req.PromptID == "" {
		return deliver(ctx, req)
	}
	key := attemptKey{session: req.ID, sender: sender, prompt: req.PromptID}
	_, err := m.keyed(
		ctx, key,
		func(ctx context.Context) (string, error) {
			sent, err := m.promptRecorded(ctx, key, req.After)
			if err != nil || sent {
				return "", err
			}
			return "", deliver(ctx, req)
		},
		func(ctx context.Context) bool {
			if sender == store.PromptSenderEvent {
				return false
			}
			sent, err := m.promptRecorded(ctx, key, req.After)
			return err == nil && sent
		},
	)
	return err
}

// deliverEvent sends req as Deliver does, without the check of its prompt id, as a caller event's prompt. The event is
// claimed and written at once (see claimFree), so only a session with a request open or quiet from the owner's interrupt
// is left as it is.
func (m *Manager) deliverEvent(ctx context.Context, req DeliverRequest) error {
	return m.deliverTo(ctx, req, store.PromptSenderEvent, m.claimFree, m.admitEvent)
}

// deliverCron sends req as DeliverCron does, without the check of its prompt id, as a cron fire's prompt. The session
// is claimed only when no turn runs, no request is open and it has no hand-off (see claimCron).
func (m *Manager) deliverCron(ctx context.Context, req DeliverRequest) error {
	return m.deliverTo(ctx, req, store.PromptSenderCron, m.claimCron, m.admitCron)
}

// deliverTo sends req as a prompt stored with sender, through the send that claim returns for the session. A session
// that is not live is resumed from its row first, and admit sees that row before the process starts (see
// resumeSession), so a stopped or quiet session is left as it is, and so is a session that claim refuses.
func (m *Manager) deliverTo(
	ctx context.Context,
	req DeliverRequest,
	sender string,
	claim func(ctx context.Context, id string, message store.EnginePrompt) (func() error, error),
	admit func(store.EngineRow) error,
) error {
	if m.isMoving(req.ID) {
		return errMoving
	}
	message := store.EnginePrompt{ID: req.ID, Text: req.Text, PromptID: req.PromptID, Sender: sender}
	send, err := claim(ctx, req.ID, message)
	if errors.Is(err, ErrNoSession) {
		var queued bool
		_, queued, err = m.resumeOrQueue(ctx, req.ID, &message, admit)
		if queued {
			if err != nil {
				return fmt.Errorf("deliver to session %s: %w", req.ID, err)
			}
			return nil
		}
		if err == nil {
			send, err = claim(ctx, req.ID, message)
		}
	}
	if err != nil {
		return fmt.Errorf("deliver to session %s: %w", req.ID, err)
	}
	return send()
}

// errAwaitingAttach is the refusal of a resume of a session whose re-adoption waits for its holder's answer. The re-adoption is the
// session's only process, so resumeSession starts none (see resumeOrQueue).
var errAwaitingAttach = errors.New("session waits for its holder's answer")

// errStoppedWait is the refusal of a re-adoption that Stop has begun ending, whose prompts are then not sent (see sealPrompts).
var errStoppedWait = errors.New("session is being stopped")

// attachWaitOf returns the re-adoption of session id that is held for its holder's answer, or nil when none is. A held re-adoption that
// settles its session is still returned, until it ends (see leaveAttachWait).
func (m *Manager) attachWaitOf(id string) *adoption {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.attachWaits[id]
}

// waitingAttach reports whether the re-adoption of session id waits for its holder's answer: it is held, and has not begun to settle its
// session. A resume of such a session starts no process, since the re-adoption's holder is its process.
func (m *Manager) waitingAttach(id string) bool {
	ado := m.attachWaitOf(id)
	return ado != nil && !ado.isSettling()
}

// resumeOrQueue returns the live session id, as resumeSession does, unless its re-adoption waits for its holder's answer. Then no process
// starts: a non-nil message is stored to be sent once the holder answers, in the order it is stored (see queueWaiting), and queued reports
// that. A message that cannot be stored, since the session's prompts are already sent or Stop has begun, waits for the re-adoption to end,
// and the session is then resumed or found live as usual. admit, when not nil, refuses the prompt as it refuses a resume.
func (m *Manager) resumeOrQueue(
	ctx context.Context, id string, message *store.EnginePrompt, admit func(store.EngineRow) error,
) (live *liveSession, queued bool, err error) {
	for {
		ado := m.attachWaitOf(id)
		// A re-adoption that settles its session is not waited for: its settle may resume the session, and waits on nothing of it.
		if ado == nil || ado.isSettling() {
			live, err = m.resumeSession(ctx, id, admit)
			if errors.Is(err, errAwaitingAttach) {
				continue
			}
			return live, false, err
		}
		if message != nil {
			if stored, storeErr := m.queueWaiting(ctx, ado, *message, admit); stored {
				return nil, true, storeErr
			}
		}
		if waitErr := awaitEnded(ctx, ado); waitErr != nil {
			return nil, false, waitErr
		}
	}
}

// queueWaiting stores message, a prompt for the session of ado, which waits for its holder's answer, so that the holder is sent it once it
// answers, in the order of its queueing (see sealPrompts). It stores the prompt queued in the write that records it, as record does for a
// session that is not a step. It applies admit to the session's row first, as a resume would. It reports whether
// it stored the prompt: it stores nothing once ado has sealed its prompts or Stop has begun on it, and the caller then waits for ado to end.
// A session that is a step takes no prompt this way, and is refused as resumeSession refuses it.
func (m *Manager) queueWaiting(
	ctx context.Context, ado *adoption, message store.EnginePrompt, admit func(store.EngineRow) error,
) (bool, error) {
	row, err := m.engineRow(ctx, ado.id)
	if err != nil {
		return true, err
	}
	if row.Kind == store.KindStep {
		return true, fmt.Errorf("%w: %s is a step session", ErrNoSession, ado.id)
	}
	if admit != nil {
		if admitErr := admit(row); admitErr != nil {
			return true, admitErr
		}
	}
	writeID, err := newWriteID()
	if err != nil {
		return true, fmt.Errorf("queue prompt of session %s: %w", ado.id, err)
	}
	message.WriteID = writeID
	ops := []store.EngineOp{message, store.EnginePromptState{ID: ado.id, WriteID: writeID, State: store.PromptQueued}}
	ado.handoff.Lock()
	if ado.sealed || ado.stopped || ado.settling {
		ado.handoff.Unlock()
		return false, nil
	}
	err = m.writer.Commit(ctx, ado.id, ops...)
	ado.handoff.Unlock()
	if err != nil {
		return true, fmt.Errorf("queue prompt of session %s: %w", ado.id, err)
	}
	m.promptChanged(ctx, message)
	return true, nil
}

// awaitEnded waits until ado has ended its wait for its holder's answer (see leaveAttachWait), so that its session is settled, live or
// held by no re-adoption. It returns an error wrapping ctx's error when ctx ends first.
func awaitEnded(ctx context.Context, ado *adoption) error {
	select {
	case <-ado.left:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("wait for session %s to answer its holder: %w", ado.id, ctx.Err())
	}
}

// A failed Daybreak handshake must wait for the owner even if the event
// that prompted the resume has not yet reached the holder.
func (m *Manager) admitEvent(row store.EngineRow) error {
	if solDaybreak(row.Harness, row.Model) {
		return m.admitCron(row)
	}
	if row.State == stateStopped {
		return ErrCallerStopped
	}
	return m.admitQuiet(row.ID)
}

// admitCron returns ErrCallerStopped for a row the owner's Stop recorded stopped, ErrCallerFailed for a failed row, and
// whatever admitQuiet returns otherwise, so a cron fire resumes nothing for any of them.
func (m *Manager) admitCron(row store.EngineRow) error {
	switch row.State {
	case stateStopped:
		return ErrCallerStopped
	case stateFailed:
		return ErrCallerFailed
	}
	return m.admitQuiet(row.ID)
}

// admitQuiet returns ErrCallerQuiet for a session the owner's Interrupt left quiet (see Manager.quiet), and nil for any
// other session.
func (m *Manager) admitQuiet(id string) error {
	m.mu.Lock()
	_, quiet := m.quiet[id]
	m.mu.Unlock()
	if quiet {
		return ErrCallerQuiet
	}
	return nil
}

// claimFree returns the send that writes message, a caller event, to the live session id at once as its next prompt. The
// check is made under the session's order lock, as decide makes a Say's, so it is made against the turn as the pump leaves
// it. A turn running, whoever started it, and a background task listed do not refuse. The send is begun by markSending
// and ends in sendSay, which restores whether a turn ran when its record fails. It returns ErrNoSession when no session
// with that id is live, or when it is closing or its exit is recorded, ErrSessionBusy when a request is open,
// ErrCallerQuiet when the owner's Interrupt left it quiet, and an error naming it when it is a step.
func (m *Manager) claimFree(ctx context.Context, id string, message store.EnginePrompt) (func() error, error) {
	m.mu.Lock()
	live, ok := m.sessions[id]
	m.mu.Unlock()
	if !ok {
		return nil, ErrNoSession
	}
	live.order.Lock()
	defer live.order.Unlock()
	if err := m.eventRefusal(live); err != nil {
		return nil, err
	}
	wasTurning := m.markSending(live)
	return func() error { return m.sendSay(ctx, live, message, wasTurning) }, nil
}

// eventRefusal returns the error that refuses live a caller event, or nil when it takes one: ErrNoSession when live is no
// longer the session the manager runs, or is closing or exited, an error naming it when it is a step, ErrSessionBusy when a
// request is open, and ErrCallerQuiet when the owner's Interrupt left it quiet.
func (m *Manager) eventRefusal(live *liveSession) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.sessions[live.id] != live || live.closing || live.exited {
		return ErrNoSession
	}
	if live.step {
		return fmt.Errorf("session %s is a step session, which takes no event", live.id)
	}
	if len(live.requests) > 0 {
		return ErrSessionBusy
	}
	if _, quiet := m.quiet[live.id]; quiet {
		return ErrCallerQuiet
	}
	return nil
}

// claimCron returns the send that writes message, a cron fire, to the live session id as its next prompt, with its turn
// marked running and a send begun, as markSending does, but only while it holds no turn, request or hand-off, so a
// running background task does not hold it (see busyForCron), and the owner's Interrupt has not left it quiet. The check
// and the claim are one step under the lock, so a delivery that claims the session leaves every other cron fire to find
// it busy. The send ends in send. It returns ErrNoSession when no session with that id is live, or when it is closing or
// its exit is recorded, ErrSessionBusy when it holds a turn, request or hand-off, ErrCallerQuiet when the owner's
// Interrupt left it quiet, and an error naming it when it is a step.
func (m *Manager) claimCron(ctx context.Context, id string, message store.EnginePrompt) (func() error, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	live, ok := m.sessions[id]
	if !ok || live.closing || live.exited {
		return nil, ErrNoSession
	}
	if live.step {
		return nil, fmt.Errorf("session %s is a step session, which takes no cron fire", id)
	}
	if live.busyForCron() {
		return nil, ErrSessionBusy
	}
	if _, quiet := m.quiet[id]; quiet {
		return nil, ErrCallerQuiet
	}
	live.turning = true
	live.held = false
	live.sending++
	m.updateIdleLocked(live)
	return func() error { return m.send(ctx, live, message) }, nil
}

// send records prompt as the next prompt of live, with the working state and the ops with it, in one write, and then sends
// its text (see record, transmit and failSend). live must have its turn marked running and a send begun, as markSending,
// claimStep or claimFree leaves it, and the send ends when send returns (see endSend). A failed record leaves the turn not
// running.
func (m *Manager) send(
	ctx context.Context,
	live *liveSession,
	prompt store.EnginePrompt,
	with ...store.EngineOp,
) error {
	defer m.endSend(live)
	writeID, err := m.record(ctx, live, prompt, with...)
	if err != nil {
		m.setTurning(live, false)
		return err
	}
	m.metrics.PromptSent(ctx, promptRoleContinue, "", int64(len(prompt.Text)))
	if err = m.transmit(live, prompt.Text, writeID); err != nil {
		// A detached holder can have accepted the prompt before its receipt
		// reached the controller. Retain the write ID for re-adoption.
		if strings.HasPrefix(prompt.PromptID, "goal:") && m.detaching(live) {
			return err
		}
		return m.failSend(ctx, live, err)
	}
	return nil
}

// A write racing detach is reconciled from the holder's applied IDs.
func (m *Manager) detaching(live *liveSession) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return live.closing && m.detaches(live)
}

// saySend is the send of an owner's Say to the live session that is not a step (see decide). A transmit that fails after the
// record stored the message does not fail the Say: the message is owed to the session and the next launch writes it, and
// failSend has recorded the session failed with its notice. The error is logged, as the owner is told of the failure
// through the notice. A record that fails returns its error.
func (m *Manager) saySend(ctx context.Context, live *liveSession, message store.EnginePrompt, wasTurning bool) error {
	recorded, err := m.sendRecorded(ctx, live, message, wasTurning)
	if recorded && err != nil {
		m.logger.WarnContext(ctx, "transmit of recorded say failed", "session", live.id, "err", err)
		return nil
	}
	return err
}

// sendSay writes message, an owner's message to the live session that is not a step, as its next prompt at once, then
// sends its text (see record and transmit). wasTurning is whether a turn ran before the message, which a failed record
// leaves as it was: a turn that runs still runs, and an idle session stays idle. The send ends when sendSay returns (see
// endSend). It returns the error of a record that fails, and of a transmit that fails (see failSend), as a caller event
// reads them.
func (m *Manager) sendSay(ctx context.Context, live *liveSession, message store.EnginePrompt, wasTurning bool) error {
	_, err := m.sendRecorded(ctx, live, message, wasTurning)
	return err
}

// sendRecorded is sendSay, and also reports whether record stored message, so a caller can tell a transmit that failed after
// the record from a record that failed. The send ends when sendRecorded returns (see endSend).
func (m *Manager) sendRecorded(
	ctx context.Context, live *liveSession, message store.EnginePrompt, wasTurning bool,
) (bool, error) {
	defer m.endSend(live)
	writeID, err := m.record(ctx, live, message)
	if err != nil {
		m.setTurning(live, wasTurning)
		return false, err
	}
	m.metrics.PromptSent(ctx, promptRoleConversation, "", int64(len(message.Text)))
	if err = m.transmit(live, message.Text, writeID); err != nil {
		return true, m.failSend(ctx, live, err)
	}
	return true, nil
}

// record stores prompt as the next prompt of live, with the working state and the ops with it, in one write, and returns the
// write id the prompt is sent under. The prompt counts as sent from before the write (see session.Session.ExpectPrompt). A
// prompt to a session that is not a step is stored queued in that write, whatever its sender, since claude has not yet taken
// it in (see store.EnginePromptState). A write that fails stores nothing, and the caller settles the turn. A step sends no
// notice. An owner-facing prompt tells the owner the session changed.
func (m *Manager) record(
	ctx context.Context,
	live *liveSession,
	prompt store.EnginePrompt,
	with ...store.EngineOp,
) (string, error) {
	id := live.id
	working := string(protocol.StateWorking)
	writeID, err := newWriteID()
	if err != nil {
		return "", fmt.Errorf("record prompt of session %s: %w", id, err)
	}
	prompt.WriteID = writeID
	live.sess.ExpectPrompt(writeID)
	ops := []store.EngineOp{prompt, store.EngineSet{ID: id, Changes: store.EngineChanges{State: &working}}}
	if !live.step {
		ops = append(ops, store.EnginePromptState{ID: id, WriteID: writeID, State: store.PromptQueued})
	}
	ops = append(ops, with...)
	if err = m.writer.Commit(ctx, id, ops...); err != nil {
		live.sess.DropPrompt(writeID)
		return "", fmt.Errorf("record prompt of session %s: %w", id, err)
	}
	if !live.step {
		m.promptChanged(ctx, prompt)
	}
	return writeID, nil
}

// transmit sends text as one user message under writeID, which record stored for it. promptWritten, when set, runs once the
// send returns.
func (m *Manager) transmit(live *liveSession, text, writeID string) error {
	if m.promptWritten != nil {
		defer m.promptWritten(live.id)
	}
	if err := live.prompt(store.HolderPrompt{WriteID: writeID, Text: text}); err != nil {
		return fmt.Errorf("write prompt %s: %w", writeID, err)
	}
	return nil
}

// failSend records the session failed with err, the error of a transmit, and returns the error to report. The same write
// discards each prompt the process had not started (see store.EngineUnstartedDiscard), so an owner message stays owed and a
// caller event is owed to its caller again. A step sends no notice, so its failed send is recorded without one. The failure
// stores no marker for its prompt, so a Say with that prompt id is not refused by it.
func (m *Manager) failSend(ctx context.Context, live *liveSession, err error) error {
	m.setTurning(live, false)
	discard := store.EngineUnstartedDiscard{ID: live.id}
	var recordErr error
	if live.step {
		recordErr = m.writeFailed(ctx, live.id, err, discard)
	} else {
		recordErr = m.recordFailed(ctx, live.id, live.dir, err, discard)
	}
	return fmt.Errorf("send prompt to session %s: %w", live.id, errors.Join(err, recordErr))
}

// Continue sends prompt to the step id as its next prompt, which ends the step's hand-off: the step is busy again until
// this turn ends. A non-empty prompt.PromptID already sent by this sender to the step makes Continue return nil
// and do nothing else, as Say does. A step that is not live, as after an idle stop or a drain at its hand-off, is
// respawned first from its rows (see respawnStep). The prompt is recorded with its PromptID, sender and round, and a failed
// send records the step failed without a notice. It returns an error wrapping ErrNoSession when id is not a step row, and
// ErrEmptyPrompt for empty text. A respawn reads the current role unless the step defines its agent inline.
func (m *Manager) Continue(ctx context.Context, id string, prompt StepPrompt) error {
	return m.continueWithFiles(ctx, id, prompt, nil)
}

// continueWithFiles checks the directory of a respawned step through files, or locally if nil.
func (m *Manager) continueWithFiles(ctx context.Context, id string, prompt StepPrompt, files hostexec.Files) error {
	defer m.calls.enter()()
	if prompt.Text == "" {
		return ErrEmptyPrompt
	}
	if prompt.PromptID != "" {
		key := attemptKey{session: id, sender: prompt.Sender, prompt: prompt.PromptID}
		sent, err := m.promptRecorded(ctx, key, prompt.After)
		if err != nil {
			return fmt.Errorf("check prompt %s of step %s: %w", prompt.PromptID, id, err)
		}
		if sent {
			return nil
		}
	}
	live, err := m.claimStep(id)
	if errors.Is(err, ErrNoSession) {
		live, err = m.respawnStep(ctx, id, files)
	}
	if err != nil {
		return fmt.Errorf("continue step %s: %w", id, err)
	}
	var loop []store.EngineOp
	if prompt.Loop != nil {
		loop = append(loop, *prompt.Loop)
	}
	return m.send(ctx, live, store.EnginePrompt{
		ID: id, Text: prompt.Text, PromptID: prompt.PromptID, Sender: prompt.Sender, Round: prompt.Round,
	}, loop...)
}

// respawnStep starts the step id that is not live again, from its engine row and its steps row: it resumes the row's
// claude session with the step's agent, inline agents and schema, registered as a step with the observer it was started
// with. It first waits for a drained holder of id to end (see awaitStopping), so the new process never starts over the
// old holder's record or directory. Then it takes id out of the drained set, refusing when the manager is closed (see
// claimRespawn), before it reads the rows. A directory that is gone, a role that no longer exists or a failed spawn records the step
// failed without a notice and returns the error. It returns the step claimed with its turn running, as claimStep does.
// The directory is checked on the step's host (see continueWithFiles). The session lock makes concurrent
// calls for one id start a single process. It returns an error wrapping ErrNoSession when id is not a step row.
func (m *Manager) respawnStep(ctx context.Context, id string, files hostexec.Files) (*liveSession, error) {
	lock := m.lockSession(id)
	defer m.unlockSession(id, lock)
	if live, err := m.claimStep(id); err == nil {
		return live, nil
	}
	if err := m.awaitStopping(ctx, id); err != nil {
		return nil, err
	}
	if err := m.claimRespawn(id); err != nil {
		return nil, err
	}
	row, step, err := m.stepLaunch(ctx, id)
	if err != nil {
		return nil, err
	}
	place, err := m.hostOf(row)
	if err != nil {
		return nil, err
	}
	if err = checkDirOn(ctx, files, row.Dir); err != nil {
		return nil, errors.Join(err, m.writeFailed(ctx, id, err))
	}
	sp, err := m.stepSpawn(
		StepSession{
			ID: id, Agent: step.Agent, Agents: step.Agents, Schema: step.Schema, ReadOnly: step.ReadOnlyFilesystem(),
		},
	)
	if err != nil {
		return nil, errors.Join(err, m.writeFailed(ctx, id, err))
	}
	if original := savedHarness(row); sp.harness != original {
		err = fmt.Errorf(
			"cannot resume %s step with %s: restore role %q or start a new step",
			original,
			sp.harness,
			step.Agent,
		)
		return nil, errors.Join(err, m.writeFailed(ctx, id, err))
	}
	m.mu.Lock()
	sp.observer = m.stepObservers[id]
	m.mu.Unlock()
	sp.threadID, sp.host, sp.hostName = savedThread(row), place.host, place.name
	live, err := m.spawnLive(ctx, id, row.Dir, sp)
	if err != nil {
		return nil, errors.Join(err, m.writeFailed(ctx, id, err))
	}
	m.markSending(live)
	return live, nil
}

// stepLaunch returns the engine row and the steps row of the step id that a respawn starts from. It returns an error
// wrapping ErrNoSession when id is not a step row.
func (m *Manager) stepLaunch(ctx context.Context, id string) (store.EngineRow, store.StepRow, error) {
	row, err := m.engineRow(ctx, id)
	if err != nil {
		return store.EngineRow{}, store.StepRow{}, err
	}
	if row.Kind != store.KindStep {
		return store.EngineRow{}, store.StepRow{}, fmt.Errorf("%w: %s is not a step session", ErrNoSession, id)
	}
	step, err := m.store.Step(ctx, id)
	if err != nil {
		return store.EngineRow{}, store.StepRow{}, fmt.Errorf("read step %s: %w", id, err)
	}
	return row, step, nil
}

// Answer answers the open request requestID of the live session id. A question takes one of its option labels. A
// permission request takes allow, which approves it with its own input, or deny, which refuses it with a fixed
// message. Any other answer returns an error matching ErrBadAnswer and leaves the request open. On success Answer
// records the session working with no question. It returns an error wrapping ErrNoSession when id is not live.
func (m *Manager) Answer(ctx context.Context, id, requestID, answer string) error {
	defer m.calls.enter()()
	live, err := m.live(id)
	if err != nil {
		return fmt.Errorf("answer session %s: %w", id, err)
	}
	// Holding order until the working state is queued keeps the pump from queuing the answer's reply, or the turn's
	// end, ahead of it.
	live.order.Lock()
	defer live.order.Unlock()
	err = live.sess.AnswerQuestion(requestID, answer)
	switch {
	case err == nil:
	case errors.Is(err, session.ErrUnverifiedAnswer):
		return fmt.Errorf("answer session %s: %w: %w", id, ErrBadAnswer, err)
	case errors.Is(err, session.ErrNotQuestion):
		if err = answerPermission(live.sess, requestID, answer); err != nil {
			return fmt.Errorf("answer session %s: %w", id, err)
		}
	default:
		return fmt.Errorf("answer session %s: %w", id, err)
	}
	m.closeRequest(live, requestID)
	working := string(protocol.StateWorking)
	question := ""
	if err = m.writer.Put(ctx, id, observedOp{
		store.EngineSet{
			ID: id,
			Changes: store.EngineChanges{
				State:    &working,
				Question: &question,
			},
		},
		ledger.Execution{Action: observedAnswer, Ref: requestID, Outcome: "answered"},
	}); err != nil {
		return fmt.Errorf("record answer of session %s: %w", id, err)
	}
	if !live.step {
		m.changed(ctx, id)
	}
	return nil
}

// answerPermission allows or denies the open permission request requestID for answer, which must be allow or deny.
// It returns ErrBadAnswer, without claiming the request, for any other answer.
func answerPermission(sess *session.Attached, requestID, answer string) error {
	switch answer {
	case "allow":
		if err := sess.Allow(requestID, nil); err != nil {
			return fmt.Errorf("allow request %s: %w", requestID, err)
		}
		return nil
	case "deny":
		if err := sess.Deny(requestID, denyMessage); err != nil {
			return fmt.Errorf("deny request %s: %w", requestID, err)
		}
		return nil
	default:
		return fmt.Errorf("%w: %q is neither allow nor deny", ErrBadAnswer, answer)
	}
}

// Interrupt asks the live session id to end the turn in progress, first denying any request it has open (see
// declineOpen), since a session waiting on a request does not read an interrupt. The turn's end is recorded when the session reports
// it, and that end sends no notice. The session is left quiet, with or without a turn running, so no caller event starts
// a turn in it or resumes it once it stops until the owner's next Say (see Manager.quiet, claimFree, admitEvent and
// decide). The quiet is set before anything is sent and stays set when the interrupt fails, since the owner asked for
// the session to stop. It returns an error wrapping ErrNoSession when id is not live. The step loop calls it and
// records nothing; the owner's interrupt is OwnerInterrupt.
func (m *Manager) Interrupt(ctx context.Context, id string) error {
	defer m.calls.enter()()
	live, err := m.live(id)
	if err != nil {
		return fmt.Errorf("interrupt session %s: %w", id, err)
	}
	m.mu.Lock()
	m.quiet[id] = struct{}{}
	m.mu.Unlock()
	return m.interruptLive(ctx, live, live.sess.Interrupt)
}

// OwnerInterrupt is the owner's Interrupt of the live session id (see Interrupt), which also records it, and cancels the
// owner's messages Claude has queued. The quiet is set, and the interrupt is recorded as an engine_interrupt that says
// whether a turn runs (see recordOwnerInterrupt). A turn that runs is then marked as the owner's, so its end is recorded as
// ownerInterrupted. A session that a task that runs a model held working with no turn running is recorded done once the
// interrupt is sent (see releaseHeld). The interrupt asks Claude to cancel its queue as well (cancel_queued) and waits for Claude's reply,
// which lists the write ids it cancelled. It returns the texts of the owner's prompts among them, in send order, so the
// owner can take them back. A caller event's text is never among them. Claude's cancelled lifecycle lines make
// each cancelled prompt answered. Locally queued bridge prompts are cancelled with the interrupt record. When the interrupt fails, it is
// recorded as not turning, the quiet stays, and the error is returned. A failed read of the cancelled prompts returns its
// error, though the interrupt was sent. It returns an error wrapping ErrNoSession when id is not live. The caller holds no
// lock, since the reply reaches the wait through the session's reader.
func (m *Manager) OwnerInterrupt(ctx context.Context, id string) ([]string, error) {
	defer m.calls.enter()()
	live, err := m.live(id)
	if err != nil {
		return nil, fmt.Errorf("interrupt session %s: %w", id, err)
	}
	m.mu.Lock()
	m.quiet[id] = struct{}{}
	m.mu.Unlock()
	local, err := m.recordOwnerInterrupt(ctx, live)
	if err != nil {
		return nil, fmt.Errorf("interrupt session %s: %w", id, err)
	}
	var remote []string
	err = m.interruptLive(ctx, live, func() error {
		var sendErr error
		remote, sendErr = live.sess.InterruptCancelQueued(ctx)
		if sendErr != nil {
			return fmt.Errorf("send interrupt: %w", sendErr)
		}
		return nil
	})
	if err != nil {
		m.recordFailedInterrupt(ctx, live)
		return nil, err
	}
	if err = m.releaseHeld(ctx, live); err != nil {
		return nil, fmt.Errorf("interrupt session %s: %w", id, err)
	}
	return m.ownerTexts(ctx, id, slices.Concat(remote, local))
}

// releaseHeld records live done when a task that runs a model held it working and no turn runs: the owner's interrupt between
// turns stops the session's background agents and workflows, and claude starts no turn after it, so no turn's end would
// end the hold. It tells the owner the session changed, and sends no notice, as an interrupted turn's end sends none. A
// session that is not held is left as it is. It writes under the session's order lock, as recordOwnerInterrupt does.
func (m *Manager) releaseHeld(ctx context.Context, live *liveSession) error {
	live.order.Lock()
	defer live.order.Unlock()
	m.mu.Lock()
	held := live.held && !live.turning
	live.held = false
	m.mu.Unlock()
	if !held {
		return nil
	}
	done := string(protocol.StateDone)
	if err := m.writer.Commit(
		ctx,
		live.id,
		store.EngineSet{ID: live.id, Changes: store.EngineChanges{State: &done}},
	); err != nil {
		return fmt.Errorf("record held session done: %w", err)
	}
	m.changed(ctx, live.id)
	return nil
}

// Decline is the owner's decline of the open question or permission request requestID of the live session id. It
// returns an error wrapping ErrNoSession when id is not live. It returns an error wrapping ErrQuestionNotOpen, naming
// requestID, when requestID is empty or is not an open request of the session, and then sends and records nothing.
// Otherwise it is OwnerInterrupt, which denies every open request, ends the turn and leaves the session quiet. Once
// OwnerInterrupt returns with no error, the session is reported seen through the notifier at the manager's time, which
// ends its pending notice, and Decline returns OwnerInterrupt's texts. A failed OwnerInterrupt reports nothing.
func (m *Manager) Decline(ctx context.Context, id, requestID string) ([]string, error) {
	defer m.calls.enter()()
	live, err := m.live(id)
	if err != nil {
		return nil, fmt.Errorf("decline session %s: %w", id, err)
	}
	m.mu.Lock()
	_, open := live.requests[requestID]
	m.mu.Unlock()
	if requestID == "" || !open {
		return nil, fmt.Errorf("decline request %q of session %s: %w", requestID, id, ErrQuestionNotOpen)
	}
	texts, err := m.OwnerInterrupt(ctx, id)
	if err != nil {
		return nil, err
	}
	if m.notifier != nil {
		m.finishReply(ctx, id, false)
		m.notifier.Seen(ctx, id, m.now())
	}
	return texts, nil
}

// ownerTexts returns the texts of the owner's prompts of session id among the write ids cancelled, in the order they were
// sent. A caller event's prompt is left out. It returns no texts when no write id is one of those prompts.
func (m *Manager) ownerTexts(ctx context.Context, id string, cancelled []string) ([]string, error) {
	prompts, err := m.store.PromptsOfWrites(ctx, id, cancelled)
	if err != nil {
		return nil, fmt.Errorf("read the cancelled prompts of session %s: %w", id, err)
	}
	var texts []string
	for _, prompt := range prompts {
		if prompt.Sender == store.PromptSenderOwner {
			texts = append(texts, prompt.Text)
		}
	}
	return texts, nil
}

// recordOwnerInterrupt stores the owner's interrupt of live as engine_interrupt, whose turning is whether a turn runs.
// It writes under the session's order lock, so the record and a turn's end never interleave. A turn that runs is marked
// as the owner's interrupt, which its end then reports (see noteTurnEndedLocked). A failed record is returned, and
// nothing is sent. The caller holds no lock.
func (m *Manager) recordOwnerInterrupt(ctx context.Context, live *liveSession) ([]string, error) {
	live.order.Lock()
	defer live.order.Unlock()
	m.mu.Lock()
	turning := live.turning
	m.mu.Unlock()
	cancelled, err := m.cancelBridgePrompts(ctx, live, "", store.EngineInterrupt{ID: live.id, Turning: turning})
	if err != nil {
		return nil, fmt.Errorf("record interrupt: %w", err)
	}
	if turning {
		m.mu.Lock()
		live.ownerInterrupt = true
		m.mu.Unlock()
	} else {
		// An active turn wakes the scheduler when its end is stored. Only an
		// idle interruption needs a separate wake to pause a waiting Goal.
		m.wakeCron(live.id)
	}
	return cancelled, nil
}

// recordFailedInterrupt clears the owner's interrupt of live, whose interrupt failed, and stores it as engine_interrupt
// that is not turning. It writes under the session's order lock, as recordOwnerInterrupt does. A failed write is logged,
// since the owner's error is the one the caller returns. The caller holds no lock.
func (m *Manager) recordFailedInterrupt(ctx context.Context, live *liveSession) {
	live.order.Lock()
	defer live.order.Unlock()
	m.mu.Lock()
	live.ownerInterrupt = false
	m.mu.Unlock()
	if err := m.writer.Commit(ctx, live.id, store.EngineInterrupt{ID: live.id, Turning: false}); err != nil {
		m.logger.WarnContext(ctx, "record failed interrupt", "session", live.id, "err", err)
	}
}

// interruptLive denies each request live has open, marks its running turn interrupted and sends the interrupt through send.
// Interrupt sends a plain interrupt and OwnerInterrupt one that cancels the queue; both share this. The caller holds no
// lock, since send may wait for Claude's reply.
func (m *Manager) interruptLive(ctx context.Context, live *liveSession, send func() error) error {
	if err := m.declineOpen(context.WithoutCancel(ctx), live); err != nil {
		return fmt.Errorf("interrupt session %s: %w", live.id, err)
	}
	m.setInterrupting(live, true)
	if m.interruptWritten != nil {
		m.interruptWritten(live.id)
	}
	if err := send(); err != nil {
		m.setInterrupting(live, false)
		return fmt.Errorf("interrupt session %s: %w", live.id, err)
	}
	return nil
}

// Withdraw takes back the owner prompt of session id that carries prompt id promptID, and returns its text. An empty
// promptID returns no texts and sends nothing. A promptID that no owner prompt of the session carries returns an error
// wrapping ErrUnknownPrompt and sends nothing. It returns an error wrapping ErrNoSession when no engine row has id.
//
// A live session's Claude cancels the prompt only while it is still queued, so the reply says whether it did: a
// cancelled prompt's text is returned, and a prompt Claude already took in returns no texts and no error. On this path
// Withdraw stores nothing for a provider cancellation. A locally queued bridge prompt is cancelled in the store
// before it can be sent. The cancelled state Claude reports for the prompt is what makes the prompt answered, live and
// in a re-adopted session. It holds no lock while it waits for the reply, which reaches it through the session's reader,
// since the pump takes the session's order lock.
//
// A session that is not live has no Claude to cancel the prompt. When the prompt is owed (its write id is among the
// owner messages the session is owed, see Store.OwedPrompts), Withdraw records it canceled, so the next launch does not
// carry it, and returns its text. Otherwise it returns no texts and no error. The check and the record run under the
// session lock (see lockSession), which a launch also holds, so a launch that carries the prompt either carries
// it first, and Withdraw then takes the live path, or never sees it owed. A session whose re-adoption waits for its
// holder's answer has its holder as its process, which may still write the prompt, so it returns no texts too.
func (m *Manager) Withdraw(ctx context.Context, id, promptID string) ([]string, error) {
	defer m.calls.enter()()
	if _, err := m.engineRow(ctx, id); err != nil {
		return nil, fmt.Errorf("withdraw from session %s: %w", id, err)
	}
	if promptID == "" {
		return nil, nil
	}
	prompt, found, err := m.store.PromptWriteBy(ctx, id, promptID, store.PromptSenderOwner)
	if err != nil {
		return nil, fmt.Errorf("withdraw from session %s: %w", id, err)
	}
	if !found || prompt.Sender != store.PromptSenderOwner {
		return nil, fmt.Errorf("withdraw prompt %s from session %s: %w", promptID, id, ErrUnknownPrompt)
	}
	live, err := m.live(id)
	if errors.Is(err, ErrNoSession) {
		var texts []string
		texts, live, err = m.withdrawOwed(ctx, id, prompt)
		if err == nil && live == nil {
			return texts, nil
		}
	}
	if err != nil {
		return nil, fmt.Errorf("withdraw prompt %s from session %s: %w", promptID, id, err)
	}
	if roles.Bridged(live.sess.Harness) {
		live.order.Lock()
		local, cancelErr := m.cancelBridgePrompts(ctx, live, prompt.WriteID)
		live.order.Unlock()
		if cancelErr != nil {
			return nil, cancelErr
		}
		if len(local) != 0 {
			return []string{prompt.Text}, nil
		}
	}
	cancelled, err := live.sess.CancelQueued(ctx, prompt.WriteID)
	if err != nil {
		return nil, fmt.Errorf("withdraw prompt %s from session %s: %w", promptID, id, err)
	}
	if !cancelled {
		return nil, nil
	}
	return []string{prompt.Text}, nil
}

// withdrawOwed is Withdraw's path for an owner prompt of session id that is not live. It holds the session lock, as
// resumeSession does, while it checks that no process runs the session and records the cancel. A launch holds that lock
// too, so the launch either carries the prompt before this check, and the session is then live, or never sees it owed.
// When the session is live by the time the lock is held, it returns that session, and the caller cancels the prompt on
// the live path, after the lock is released. A session whose re-adoption waits for its holder's answer has its holder as
// its process, so it returns no texts. Otherwise, when prompt is owed (see Store.OwedPrompts), it records the prompt
// canceled and returns its text. A prompt that is not owed returns no texts. The caller holds no lock.
func (m *Manager) withdrawOwed(
	ctx context.Context, id string, prompt store.PromptWrite,
) ([]string, *liveSession, error) {
	lock := m.lockSession(id)
	defer m.unlockSession(id, lock)
	if live, err := m.live(id); err == nil {
		return nil, live, nil
	}
	if m.attachWaitOf(id) != nil {
		return nil, nil, nil
	}
	owed, err := m.store.OwedPrompts(ctx, id)
	if err != nil {
		return nil, nil, fmt.Errorf("read owed prompts of session %s: %w", id, err)
	}
	if !slices.ContainsFunc(owed, func(message store.OwedPrompt) bool { return message.WriteID == prompt.WriteID }) {
		return nil, nil, nil
	}
	canceled := store.EnginePromptState{ID: id, WriteID: prompt.WriteID, State: store.PromptCancelled}
	if err = m.writer.Commit(ctx, id, canceled); err != nil {
		return nil, nil, fmt.Errorf("record prompt %s of session %s canceled: %w", prompt.WriteID, id, err)
	}
	return []string{prompt.Text}, nil, nil
}

// live returns the live session id, or an error wrapping ErrNoSession when no session with that id is live.
func (m *Manager) live(id string) (*liveSession, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	live, ok := m.sessions[id]
	if !ok {
		return nil, ErrNoSession
	}
	return live, nil
}

// Live returns the ids of the live sessions. It is safe to call from any goroutine.
func (m *Manager) Live() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	ids := make([]string, 0, len(m.sessions))
	for id := range m.sessions {
		ids = append(ids, id)
	}
	return ids
}

// resumeSession returns the live session id, starting it from its engine row when it is not live. The process starts in
// the row's directory and resumes the row's claude session, when it has one. It waits for a retired session with id to
// end (see awaitStopping), then checks that the manager is open before it reads the directory, so a closed manager refuses
// the resume before anything is recorded. A session whose re-adoption waits for its holder's answer is refused with errAwaitingAttach,
// since its holder is its process. A directory that is missing or not a directory records the session failed and
// returns an error wrapping ErrBadDir. The session lock (see lockSession) makes concurrent calls for one id start a single
// process: each call after the first finds the session live. Other sessions can proceed during remote I/O. A non-nil admit sees the row under the lock before the process starts, and an error it
// returns refuses the resume.
func (m *Manager) resumeSession(
	ctx context.Context, id string, admit func(store.EngineRow) error,
) (*liveSession, error) {
	lock := m.lockSession(id)
	defer m.unlockSession(id, lock)
	if m.placementUnread.Load() || m.isMoving(id) {
		return nil, errMoving
	}
	if live, err := m.live(id); err == nil {
		return live, nil
	}
	// A session whose re-adoption waits for its holder's answer has a process: its holder. Starting another would be a second holder.
	if m.waitingAttach(id) {
		return nil, errAwaitingAttach
	}
	if err := m.awaitStopping(ctx, id); err != nil {
		return nil, err
	}
	row, err := m.engineRow(ctx, id)
	if err != nil {
		return nil, err
	}
	if row.Kind == store.KindStep {
		return nil, fmt.Errorf("%w: %s is a step session", ErrNoSession, id)
	}
	if admit != nil {
		err = admit(row)
		if err != nil {
			return nil, err
		}
	}
	if m.adoptBeforeResume(ctx, row) {
		return nil, errAwaitingAttach
	}
	return m.resume(ctx, row)
}

// awaitStopping waits until the retired session with id, if one is stopping, has ended, so it records nothing more and
// its holder's directory is gone for a new holder to take: it waits until stopRetired has seen both the session's pump
// end and its stop return, which is once the holder has ended and its directory is removed, since the stream can end
// before that. A drained step stays in the drained set when it ends (see retireLocked). It returns an error wrapping ctx's
// error when ctx ends first.
func (m *Manager) awaitStopping(ctx context.Context, id string) error {
	m.mu.Lock()
	old := m.stopping[id]
	m.mu.Unlock()
	if old == nil {
		return nil
	}
	select {
	case <-old.stopped:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("wait for session %s to stop: %w", id, ctx.Err())
	}
}

// placedHost is a host a process runs on: the Vada name a row stores for it, and the host itself.
type placedHost struct {
	name string
	host holderhost.Host
}

// spoolHost is a host that keeps its holders' spools on this machine: OpenGone opens a gone holder's child and its spool
// here, as holderhost.Local does. The Manager reads such a host's gone holders itself (see drain), and follows every
// other host's holders, which it settles from their listing and follow (see drain and readopt).
type spoolHost interface {
	holderhost.Host
	OpenGone(ctx context.Context, id string, from int64) (holderhost.Gone, error)
}

// readsSpools reports whether host keeps its holders' spools on this machine (see spoolHost).
func readsSpools(host holderhost.Host) bool {
	_, ok := host.(spoolHost)
	return ok
}

// resolveHost returns the host that name runs a session on. An empty name is the controller's own HostName, which resolves
// through Config.Hosts like any other name, so an empty name runs on Hosts[HostName]. A name in Config.Hosts is that host.
// Any other name returns an error matching ErrUnknownHost.
func (m *Manager) resolveHost(name string) (placedHost, error) {
	if name == "" {
		name = m.hostName
	}
	if host, ok := m.hosts[name]; ok {
		return placedHost{name: name, host: host}, nil
	}
	return placedHost{}, fmt.Errorf("%w: %s", ErrUnknownHost, name)
}

// hostOf returns the host that row's session runs on, as resolveHost names it from row's host. Every holder use of the
// session goes through that host. It fails when row's host names no host this controller runs sessions on, and that
// session is then never resumed or spawned anywhere else.
func (m *Manager) hostOf(row store.EngineRow) (placedHost, error) {
	return m.resolveHost(row.Host)
}

// resume starts the process of row, an engine row that is not live, on the host row names, and registers it live. It
// checks that the manager is open first, then checks the row's host and directory. The directory is checked only to be an
// absolute path, since no host's directory is stat'ed on this machine. A row whose host this controller does not run
// sessions on is refused before anything starts, and so is left as it is. A host that reads unreachable does not refuse
// the resume: its spawn's host work waits in the host's inbox until the host answers. A failed directory check or spawn
// records the row failed.
//
// The owner messages the session is owed are read before the launch is recorded, and the launch carries them (see
// store.EngineLaunch). Once the process is registered live, each is written to it in order (see sendUnwritten), so they
// come before the prompt the caller sends once resume returns. A carry write that fails ends the process and records the
// row failed, as a failed spawn does; the messages stay owed.
func (m *Manager) resume(ctx context.Context, row store.EngineRow) (*liveSession, error) {
	if err := m.checkOpen(); err != nil {
		return nil, err
	}
	place, hostErr := m.resolveHost(row.Host)
	if hostErr != nil {
		return nil, hostErr
	}
	if err := checkAbsDir(row.Dir); err != nil {
		return nil, errors.Join(err, m.recordFailed(ctx, row.ID, row.Dir, err))
	}
	// A failed clear still settles the interrupted turn. Do not let a fresh
	// launch look like a redelivery to the old holder and handshake twice.
	if row.Tracked && row.State == stateInterrupted {
		ids, err := place.host.Sessions(ctx)
		if err != nil {
			return nil, fmt.Errorf("check previous holder of session %s: %w", row.ID, err)
		}
		if slices.Contains(ids, row.ID) {
			return nil, fmt.Errorf("cannot resume session %s until its previous holder is cleared", row.ID)
		}
	}
	owed, err := m.store.OwedPrompts(ctx, row.ID)
	if err != nil {
		return nil, fmt.Errorf("read owed prompts of session %s: %w", row.ID, err)
	}
	sp := savedSelection(row)
	if err = roles.CheckHarness(sp.harness); err != nil {
		return nil, fmt.Errorf("resume session %s: %w", row.ID, err)
	}
	sp.appendSystemPrompt = activityHint
	if handoffErr := m.handoff(ctx, row, &sp); handoffErr != nil {
		return nil, handoffErr
	}
	sp.host, sp.hostName = place.host, place.name
	sp.carried = carriedPrompts(owed)
	live, err := m.spawnLive(ctx, row.ID, row.Dir, sp)
	if err != nil {
		return nil, errors.Join(err, m.recordFailed(ctx, row.ID, row.Dir, err))
	}
	if err = m.sendUnwritten(ctx, live, sp.carried); err != nil {
		return nil, errors.Join(err, m.abandon(ctx, live, err))
	}
	return live, nil
}

// untilClose returns a context that ends with ctx, once Close begins, or once its cancel is called. A start waits under it for
// another machine to launch its holder, since that machine may stop answering before Close begins.
func (m *Manager) untilClose(ctx context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(ctx)
	go func() {
		select {
		case <-m.idleQuit:
			cancel()
		case <-ctx.Done():
		}
	}()
	return ctx, cancel
}

// carriedPrompts returns owed, the owner messages a session is owed, as the prompts a launch carries: their write ids and
// texts, in their order.
func carriedPrompts(owed []store.OwedPrompt) []store.HolderPrompt {
	prompts := make([]store.HolderPrompt, 0, len(owed))
	for _, message := range owed {
		prompts = append(prompts, store.HolderPrompt{WriteID: message.WriteID, Text: message.Text})
	}
	return prompts
}

// engineRow returns the engine row with id. It returns an error wrapping ErrNoSession when no engine row has that id.
func (m *Manager) engineRow(ctx context.Context, id string) (store.EngineRow, error) {
	row, err := m.store.EngineSession(ctx, id)
	switch {
	case errors.Is(err, store.ErrNoEngineSession):
		return store.EngineRow{}, fmt.Errorf("%w: %w", ErrNoSession, err)
	case err != nil:
		return store.EngineRow{}, fmt.Errorf("read engine row %s: %w", id, err)
	}
	return row, nil
}

// spawnLive starts the process for id in dir as sp describes, and registers it as live under a pump that records its
// events. An error that returns here leaves nothing registered.
func (m *Manager) spawnLive(ctx context.Context, id, dir string, sp spawnSpec) (*liveSession, error) {
	if err := m.recordLaunch(ctx, id, sp); err != nil {
		return nil, err
	}
	return m.launchLive(ctx, id, dir, sp)
}

// launchLive starts a recorded launch and registers its process.
func (m *Manager) launchLive(ctx context.Context, id, dir string, sp spawnSpec) (*liveSession, error) {
	from := m.now()
	launchCtx, launched := ctx, func() {}
	if sp.opening != nil && !readsSpools(sp.host) {
		launchCtx, launched = m.untilClose(ctx)
	}
	sess, err := sp.host.Launch(launchCtx, sp.launchSpec(id, dir))
	launched()
	m.interval(ctx, id, "launch", from, sp, err)
	if err != nil {
		return nil, fmt.Errorf("spawn session %s: %w", id, err)
	}
	rec := newRecorder(id)
	rec.harness, rec.threadID, rec.model = sp.harness, sp.threadID, sp.model
	return m.register(ctx, sess, id, dir, sp, rec, nil)
}

// readoption is what register primes a re-adopted session with before its pump starts: the row the session's state is
// taken from, the lines its replay read, the write ids its holder has applied to its stdin, and whether its holder is one
// version older than the controller's, so the session is draining (see retireLocked). followed is set when the holder is
// one a remote host's follow carries, whose end the follow settles with (see drainEnded). process is the re-adopted process,
// whose exit record the end of a followed session is drained by.
type readoption struct {
	row      store.EngineRow
	lines    []session.Line
	written  []string
	draining bool
	followed bool
	process  holderhost.Process
	// ado is the re-adoption that registers the session, whose prompts are sealed as it primes the session (see sealPrompts).
	ado *adoption
}

// errStepRunning is the refusal of a re-adopted holder of a step whose live process is already registered. The live process
// is the step's current one, so the holder is not registered over it, and the caller leaves the holder as it is.
var errStepRunning = errors.New("step already runs a live process")

// stepRunning reports whether a live session of the step id is registered. It takes m.mu.
func (m *Manager) stepRunning(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.sessions[id] != nil
}

// checkStepOpen refuses a step that has ended or waits on a usage limit. A direct message or a delayed holder attach can
// arrive after either, so the stored row is read again before prompts are sent or replayed.
func (m *Manager) checkStepOpen(ctx context.Context, id string) error {
	row, err := m.store.Step(ctx, id)
	if err != nil {
		return fmt.Errorf("read step %s: %w", id, err)
	}
	if row.End != "" || row.LoopLimited {
		return ErrStepNotRunning
	}
	return nil
}

// checkReadoption refuses to re-adopt the step id while a live process of it runs or once it is no longer open.
func (m *Manager) checkReadoption(ctx context.Context, id string) error {
	if m.stepRunning(id) {
		return errStepRunning
	}
	return m.checkStepOpen(ctx, id)
}

// register registers sess, a started session of id in dir, as live under a pump that records its events with rec. The
// live session takes the step and observer of sp. A re-adopted session, re non-nil, is primed from its replay before its
// pump starts, and its pump starts from the reply prime returns. A draining session with no turn running is retired at
// once. A process that starts after the manager closed is ended (see endClosed), and the error reports the close. An error that returns
// here leaves nothing registered; a re-adopted session whose prime fails is left running, for the caller to end.
func (m *Manager) register(
	ctx context.Context, sess *session.Attached, id, dir string, sp spawnSpec, rec *recorder, re *readoption,
) (*liveSession, error) {
	pumpCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	live := &liveSession{
		id:       id,
		dir:      dir,
		sess:     sess,
		host:     sp.host,
		hostName: sp.hostName,
		rec:      rec,
		done:     make(chan struct{}),
		model:    sp.model,
		effort:   sp.effort,
		cancel:   cancel,
		step:     sp.step,
		agent:    sp.agent,
		schema:   sp.schema != "",
		observer: sp.observer,
		requests: map[string]struct{}{},
		draining: re != nil && re.draining,
		followed: re != nil && re.followed,
	}
	// A re-adopted holder of a step that already runs a live process is not registered over it: the live process is the
	// step's current one, and the holder is the one it replaced (see errStepRunning).
	if re != nil && sp.step {
		if err := m.checkReadoption(ctx, id); err != nil {
			cancel()
			return nil, err
		}
	}
	m.observeBinding(ctx, id, sp, re != nil)
	if err := m.submitOpening(ctx, live, sp.opening); err != nil {
		cancel()
		return nil, errors.Join(err, m.endOpening(live))
	}
	reply := ""
	if re != nil {
		live.process = re.process
		var err error
		if reply, err = m.prime(ctx, live, rec, re); err != nil {
			cancel()
			return nil, err
		}
	}
	m.mu.Lock()
	closed := m.closed
	if !closed && re != nil && sp.step && m.sessions[id] != nil {
		// A live process of the step was registered while the holder was primed.
		m.mu.Unlock()
		cancel()
		return nil, errStepRunning
	}
	if !closed {
		m.sessions[id] = live
		m.pumps.Add(1)
		m.updateIdleLocked(live)
		m.retireLocked(live)
	}
	m.mu.Unlock()
	if closed {
		cancel()
		return nil, errors.Join(errManagerClosed, m.endClosed(live, re != nil, sess))
	}
	go m.pump(pumpCtx, live, rec, reply)
	m.wakeEvent()
	return live, nil
}

// submitOpening sends the opener before publishing the session, so that a Say from
// the newly opened conversation follows it even during a slow handshake. Close does not yet know the session, so a Close
// that leaves its holder running ends the send here.
func (m *Manager) submitOpening(ctx context.Context, live *liveSession, opening *store.HolderPrompt) error {
	if opening == nil {
		return nil
	}
	live.opened = true
	if err := m.checkOpen(); err != nil {
		return err
	}
	if m.detaches(live) {
		sent := make(chan struct{})
		defer close(sent)
		go func() {
			select {
			case <-sent:
			case <-m.idleQuit:
				if err := live.sess.Detach(); err != nil {
					m.logger.WarnContext(ctx, "detach starting session", "session", live.id, "err", err)
				}
			}
		}()
	}
	return m.sendUnwritten(ctx, live, []store.HolderPrompt{*opening})
}

// endOpening ends the session of live, whose opening prompt was not sent. A session that Close detaches from is left running,
// for the next vadad to send it the prompt.
func (m *Manager) endOpening(live *liveSession) error {
	if m.checkOpen() != nil {
		return m.endClosed(live, false, live.sess)
	}
	if err := live.sess.Stop(); err != nil {
		return fmt.Errorf("stop session %s: %w", live.id, err)
	}
	return nil
}

// endClosed ends the process of live, a session that started after the manager closed, and returns the error of ending it. The next
// vadad takes over a holder that is re-adopted or has its opening prompt stored, so such a holder that Close detaches from is
// detached, as Close does. Any other process is stopped.
func (m *Manager) endClosed(live *liveSession, readopted bool, sess *session.Attached) error {
	var err error
	if (readopted || live.opened) && m.detaches(live) {
		err = sess.Detach()
	} else {
		err = sess.Stop()
	}
	if err != nil {
		return fmt.Errorf("end session %s started after close: %w", live.id, err)
	}
	return nil
}

// prime builds the state of live, a re-adopted session not yet registered, from re. Its turn runs when its row is
// waiting, or working and not held, and its held, background and awaited flags are the row's. Its agents flag is the
// row's awaited flag too, the one record the store keeps of its listed tasks, until a replayed or later background-task
// report sets it. Each replayed line goes through noteEvent and the recorder with the ops discarded, so the requests it
// leaves open, its unfinished text and its reply are those the
// replay gives. A waiting row with no request open goes working with no question. Each prompt the holder has not
// written is sent in order, marking the turn running, unless live is a delivery execution that may not continue: a turn
// the holder already has goes on without them, and with none prime returns ErrDeliveryRefused, so the step is not
// re-adopted. It returns the reply the pump starts from.
func (m *Manager) prime(ctx context.Context, live *liveSession, rec *recorder, re *readoption) (string, error) {
	row := re.row
	m.mu.Lock()
	live.turning = (row.State == string(protocol.StateWorking) && !row.Held) ||
		row.State == string(protocol.StateWaiting)
	live.held = row.Held
	live.background = row.Background
	live.awaited = row.Awaited
	live.agents = row.Awaited
	m.updateIdleLocked(live)
	m.mu.Unlock()
	reply, err := m.replayCalls(ctx, live, rec, row.ID, re.lines)
	if err != nil {
		return "", err
	}
	err = m.markWorking(ctx, live, row)
	if err != nil {
		return "", err
	}
	prompts, err := m.sealPrompts(ctx, re)
	if err != nil {
		return "", err
	}
	prompts, err = sendable(ctx, live, prompts)
	if err != nil {
		return "", err
	}
	legacy, err := m.legacyGoalIDs(ctx, live, prompts)
	if err != nil {
		return "", err
	}
	if sendErr := m.sendPending(ctx, live, prompts, re, legacy); sendErr != nil {
		return "", sendErr
	}
	return reply, nil
}

// sealPrompts returns the prompts the store holds for the session of re that its holder has not written, in order, and seals the
// re-adoption, so that no prompt is queued for the session from now on (see queueWaiting). A prompt queued before the seal is in the
// prompts returned, and one queued after it waits for the session to go live. A re-adoption that Stop has begun seals nothing, and
// returns an error, since its holder is being ended.
func (m *Manager) sealPrompts(ctx context.Context, re *readoption) ([]store.HolderPrompt, error) {
	id := re.row.ID
	if re.ado == nil {
		prompts, err := m.store.HolderPrompts(ctx, id)
		if err != nil {
			return nil, fmt.Errorf("read prompts of session %s: %w", id, err)
		}
		return unwrittenPrompts(prompts, re.written), nil
	}
	re.ado.handoff.Lock()
	defer re.ado.handoff.Unlock()
	if re.ado.stopped {
		return nil, fmt.Errorf("session %s was stopped while its holder answered: %w", id, errStoppedWait)
	}
	re.ado.sealed = true
	prompts, err := m.store.HolderPrompts(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("read prompts of session %s: %w", id, err)
	}
	return unwrittenPrompts(prompts, re.written), nil
}

// replayCalls runs the replay of a re-adopted session id through live and rec (see replay), then restores the calls the replay
// leaves open from the stored blocking state of the session's turn (see restoreCallsLocked). It returns the reply the replay
// leaves, and an error when the stored state cannot be read, in which case no line is replayed.
func (m *Manager) replayCalls(
	ctx context.Context, live *liveSession, rec *recorder, id string, lines []session.Line,
) (string, error) {
	stored, err := m.store.StoredBlocking(ctx, id)
	if err != nil {
		return "", fmt.Errorf("read blocking of session %s: %w", id, err)
	}
	reply, retired := m.replay(live, rec, lines)
	// Older controllers could leave an abandoned item in engine_text. Reconcile
	// just those rows, without replaying any event or touching current streams.
	if len(retired) > 0 {
		if err = m.writer.Commit(ctx, id, retired...); err != nil {
			return "", fmt.Errorf("retire abandoned text of session %s: %w", id, err)
		}
	}
	m.mu.Lock()
	m.restoreCallsLocked(live, stored, m.now())
	m.mu.Unlock()
	return reply, nil
}

// restoreCallsLocked sets the open calls of live, a re-adopted session, to the calls its replay leaves open, placed by the
// stored blocking state of its turn (see callSeeds and restoredTracker). A call the replay closed is not kept: no stored event
// gives the time it ended, so the turn's blocking counts the calls still open. The stuck clocks of the calls are settled
// too (see restoreCallLongsLocked). The caller holds the lock.
func (m *Manager) restoreCallsLocked(live *liveSession, stored store.TurnBlocking, now time.Time) {
	seeds := callSeeds(live.calls.open(), storedStarts(stored), storedPauses(stored, live.requestCalls), now)
	live.calls = restoredTracker(seeds, now)
	m.restoreCallLongsLocked(live, stored.Long, now)
}

// callSeed is one moment a re-adopted call is placed at: its start, or the pause of its request, at the reading at.
type callSeed struct {
	at    time.Time
	call  openCall
	pause bool
}

// storedStarts returns, by tool use id, the time of each call's stored tool_call block, the earliest when a call has several.
func storedStarts(stored store.TurnBlocking) map[string]time.Time {
	starts := make(map[string]time.Time, len(stored.Calls))
	for _, call := range stored.Calls {
		if _, seen := starts[call.ToolUseID]; !seen {
			starts[call.ToolUseID] = call.At
		}
	}
	return starts
}

// storedPauses returns, by tool use id, the earliest stored time of the requests in requestCalls, which map each open request
// to the call it waits on.
func storedPauses(stored store.TurnBlocking, requestCalls map[string]string) map[string]time.Time {
	pauses := map[string]time.Time{}
	for _, request := range stored.Requests {
		toolUseID, open := requestCalls[request.RequestID]
		if !open {
			continue
		}
		if at, seen := pauses[toolUseID]; !seen || request.At.Before(at) {
			pauses[toolUseID] = request.At
		}
	}
	return pauses
}

// callSeeds returns the start of each of calls, and the pause of each paused one, placed at its stored time or at now when it
// has none, a start no later than now, and a pause no earlier than its start. The seeds are in time order, a start before a
// pause at the same reading.
func callSeeds(calls []openCall, starts, pauses map[string]time.Time, now time.Time) []callSeed {
	var seeds []callSeed
	for _, call := range calls {
		start, ok := starts[call.id]
		if !ok || start.After(now) {
			start = now
		}
		seeds = append(seeds, callSeed{at: start, call: call})
		if !call.paused {
			continue
		}
		at, ok := pauses[call.id]
		if !ok || at.After(now) {
			at = now
		}
		if at.Before(start) {
			at = start
		}
		seeds = append(seeds, callSeed{at: at, call: call, pause: true})
	}
	slices.SortStableFunc(seeds, compareSeeds)
	return seeds
}

// compareSeeds orders two seeds by their readings, a start before a pause at the same reading.
func compareSeeds(first, second callSeed) int {
	if c := first.at.Compare(second.at); c != 0 {
		return c
	}
	switch {
	case first.pause == second.pause:
		return 0
	case second.pause:
		return -1
	default:
		return 1
	}
}

// restoredTracker returns the tracker of the seeds, which it passes through in order, each start and pause at its reading, and
// then advances to now. Its blocked time is credited from the earliest seed, so no time before it is.
func restoredTracker(seeds []callSeed, now time.Time) callTracker {
	tracker := newCallTracker(now)
	if len(seeds) > 0 {
		tracker = newCallTracker(seeds[0].at)
	}
	for _, seed := range seeds {
		if seed.pause {
			tracker.pause(seed.at, seed.call.id)
			continue
		}
		tracker.startAt(seed.at, seed.at, session.ToolCallStarted{
			ToolUseID: seed.call.id, Name: seed.call.name, Action: seed.call.action,
		})
		tracker.input(seed.at, seed.call.id, "", seed.call.input)
	}
	tracker.advance(now)
	return tracker
}

// replay rebuilds state without writing history. It returns the last finished
// main-conversation text since turn end and any abandoned item deletions.
func (m *Manager) replay(live *liveSession, rec *recorder, lines []session.Line) (string, []store.EngineOp) {
	reply := ""
	var retired []store.EngineOp
	for _, line := range lines {
		for _, event := range line.Events {
			if !m.noteEvent(live, event, false).record {
				continue
			}
			ops := rec.ops(event)
			if _, abandoned := event.(session.TextAbandoned); abandoned {
				retired = append(retired, ops...)
			}
			if text, ok := mainText(event); ok {
				reply = text
			}
			if _, ended := event.(session.TurnEnded); ended {
				reply = ""
			}
		}
	}
	return reply, retired
}

// markWorking records a waiting row working with no question when the replay left no request open, since the holder's
// claude has none to answer, and tells the notifier the session changed, as Answer does. Any other row is left as it is.
func (m *Manager) markWorking(ctx context.Context, live *liveSession, row store.EngineRow) error {
	m.mu.Lock()
	open := len(live.requests)
	m.mu.Unlock()
	if row.State != string(protocol.StateWaiting) || open > 0 {
		return nil
	}
	working := string(protocol.StateWorking)
	question := ""
	if err := m.writer.Put(ctx, live.id, observedOp{
		store.EngineSet{
			ID: live.id,
			Changes: store.EngineChanges{
				State:    &working,
				Question: &question,
			},
		},
		ledger.Execution{Action: observedAnswer, Ref: "", Outcome: "abandoned"},
	}); err != nil {
		return fmt.Errorf("record session %s working: %w", live.id, err)
	}
	if !live.step {
		m.changed(ctx, live.id)
	}
	return nil
}

// sendUnwritten sends the opening prompt or owner messages a launch carries (see resume).
func (m *Manager) sendUnwritten(ctx context.Context, live *liveSession, prompts []store.HolderPrompt) error {
	return m.sendPending(ctx, live, prompts, nil, nil)
}

// sendPending sends stored prompts in order. A prompt the holder applied is never
// sent again, since the holder forgets a write once settled. On re-adoption the
// last discarded prompt may also release a provisional working state.
func (m *Manager) sendPending(
	ctx context.Context,
	live *liveSession,
	prompts []store.HolderPrompt,
	re *readoption,
	legacy map[string]string,
) error {
	role := promptRoleConversation
	if live.step {
		role = promptRoleContinue
	}
	onlyDiscards := true
	for i, prompt := range prompts {
		// Native history can prove acceptance by a previous holder. Retire the carried
		// write before its proof is trimmed, without marking a new turn in progress.
		if live.sess.Applied(prompt.WriteID) {
			onlyDiscards = false
			op := store.EngineReconcilePrompt{ID: live.id, WriteID: prompt.WriteID}
			if err := m.writer.Commit(ctx, live.id, op); err != nil {
				return fmt.Errorf("reconcile carried prompt of session %s: %w", live.id, err)
			}
			continue
		}
		allowed, err := m.allowQueuedWake(ctx, live.id, prompt, legacy[prompt.WriteID])
		if err != nil {
			return err
		}
		if !allowed {
			idle := onlyDiscards && i == len(prompts)-1 && re != nil && re.idleWithoutPrompts(live)
			if discardErr := m.discardQueuedWake(ctx, live, prompt.WriteID, idle); discardErr != nil {
				return discardErr
			}
			continue
		}
		onlyDiscards = false
		live.sess.ExpectPrompt(prompt.WriteID)
		m.setTurning(live, true)
		m.metrics.PromptSent(ctx, role, "", int64(len(prompt.Text)))
		if err = live.prompt(prompt); err != nil {
			return fmt.Errorf("send prompt of session %s: %w", live.id, err)
		}
	}
	return nil
}

// unwrittenPrompts returns the prompts whose write ids are not in written, the write ids the holder has applied, in their
// order.
func unwrittenPrompts(prompts []store.HolderPrompt, written []string) []store.HolderPrompt {
	var unwritten []store.HolderPrompt
	for _, prompt := range prompts {
		if !slices.Contains(written, prompt.WriteID) {
			unwritten = append(unwritten, prompt)
		}
	}
	return unwritten
}

// Close stops every live session and waits up to 5 s for each to record its state. With a holder scope, or for a
// session on another host, Close detaches each session instead, so its holder and child keep running, and it records
// nothing for the session: the row keeps the state and unfinished text its events gave it, for a later vadad to
// re-adopt where its stored offsets say. Without a holder scope, a session on a host that keeps its holders' spools
// here (see spoolHost) whose turn was running is recorded interrupted, and every such session loses its unfinished
// text. It then cancels any write a pump still has blocked and waits for the pumps to return, and for the stops of the
// sessions retired before the close, whose holder directories are gone once those stops return. A re-adoption waiting for
// its holder's answer ends with nothing recorded, and its holder keeps running. Start refuses from the moment Close begins,
// and later calls to Close return at once.
func (m *Manager) Close() {
	defer m.calls.enter()()
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	m.closed = true
	close(m.idleQuit)
	for _, watch := range m.watching {
		watch.cancel()
	}
	running := make([]*liveSession, 0, len(m.sessions))
	for _, live := range m.sessions {
		live.closing = true
		disarmAllCallLongsLocked(live)
		running = append(running, live)
	}
	// A re-adoption waiting for its holder's answer is cancelled, so it ends with nothing recorded and its holder running (see
	// adopt). Close waits for each such re-adoption to end below.
	waiting := m.attachWaitsLocked()
	m.mu.Unlock()
	for _, a := range waiting {
		a.cancel()
	}

	for _, live := range running {
		var err error
		if m.detaches(live) {
			err = live.sess.Detach()
		} else {
			err = live.sess.Stop()
		}
		if err != nil {
			m.logger.Warn("session stop failed on close", "session", live.id, "err", err)
		}
	}
	wait := closeWait
	if m.closeWait != 0 {
		wait = m.closeWait
	}
	ctx, cancel := context.WithTimeout(context.Background(), wait)
	defer cancel()
	for _, live := range running {
		if err := m.recordClosed(ctx, live); err != nil {
			m.logger.Warn("record session closed", "session", live.id, "err", err)
		}
	}
	for _, live := range running {
		live.cancel()
	}
	m.pumps.Wait()
	m.finishReplies(ctx)
	// Each host watcher ends at once, since Close cancelled it (see watchHostAdopting), and none starts after the close.
	m.watchers.Wait()
	// Each waiting re-adoption ends once its cancel has ended its readopt, since the close is already begun (see adopt).
	for _, a := range waiting {
		<-a.doneCh
	}
	// Each resume that waits for a pump ends with the pump, or with the close (see resumeAfterPump).
	m.resumes.Wait()
	// A session retired before the close, or released or idle-stopped (see beginStopLocked), is still being stopped, and its
	// holder's directory is removed only once that stop returns. Close waits for those stops too, so no stop of this
	// manager still touches a holder directory once Close returns.
	m.mu.Lock()
	retired := make([]*liveSession, 0, len(m.stopping))
	for _, live := range m.stopping {
		retired = append(retired, live)
	}
	m.mu.Unlock()
	for _, live := range retired {
		<-live.stopped
	}
}

// detaches reports whether Close detaches live's session rather than stopping it. Close always detaches a session on a
// host that does not keep its holders' spools here (see spoolHost), since Close never stops a holder on another machine,
// and under a holder scope it detaches every session.
func (m *Manager) detaches(live *liveSession) bool {
	return m.leavesRunning(live.host)
}

// leavesRunning reports whether Close leaves the holders on host running (see detaches).
func (m *Manager) leavesRunning(host holderhost.Host) bool {
	return m.holderScope != "" || !readsSpools(host)
}

// RunIdle stops the sessions that are idle for the idle timeout, until ctx ends. Each session's idle timer hands its
// deadline here (see armIdleLocked), and each deadline runs a check (see checkIdle), so no check runs between deadlines.
func (m *Manager) RunIdle(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-m.idleDue:
			m.checkIdle(ctx)
		}
	}
}

// idleDeadline is the function each session's idle timer calls at its deadline. It hands the deadline to RunIdle, and
// returns without waiting once Close has begun, so a timer that fires then blocks on nothing.
func (m *Manager) idleDeadline() {
	select {
	case m.idleDue <- struct{}{}:
	case <-m.idleQuit:
	}
}

// checkIdle stops each live session that has been not busy for the idle timeout by the clock, and waits for its pump to
// end. A session is busy while a turn runs, a request is open, or a background task runs. The stop records
// nothing, so the session's row and events stay as they were, except for a session still held working, which is
// recorded done (see settleIdleHeld). The session is taken out of the live set under the lock before it is stopped, and
// the session lock is held through the stop (see stopIdle), so a Say that finds no live session waits, then resumes
// it from its row. A session whose deadline timer fires before it is due, or fires after it turned busy, is not stopped,
// and neither is a session whose holder waits for its answer (see keepWaiting).
func (m *Manager) checkIdle(ctx context.Context) {
	defer m.calls.enter()()
	now := m.now()
	m.mu.Lock()
	m.idleChecks++
	var due []string
	for id, live := range m.sessions {
		if !live.closing && !live.busy() && now.Sub(live.idleSince) >= defaultIdleAfter {
			due = append(due, id)
		}
	}
	m.mu.Unlock()
	for _, id := range due {
		m.stopIdle(ctx, id, now)
	}
}

// stopIdle stops session id if it is still due at now, as checkIdle found it. The session lock is held through the
// stop (see lockSession), so a Say that finds no live session waits for it, then resumes the session from its row. The session is
// taken out of the live set under the lock before it is stopped, and the stop records nothing, except that a session still
// held working is recorded done (see settleIdleHeld). A session whose holder waits for its answer is not stopped (see
// keepWaiting).
func (m *Manager) stopIdle(ctx context.Context, id string, now time.Time) {
	lock := m.lockSession(id)
	defer m.unlockSession(id, lock)
	m.mu.Lock()
	live := m.sessions[id]
	if !m.idleDueLocked(live, now) {
		m.mu.Unlock()
		return
	}
	process := live.process
	m.mu.Unlock()
	if waiting, _ := processWait(process); waiting.Waiting {
		m.keepWaiting(live, now)
		return
	}
	m.mu.Lock()
	if !m.idleDueLocked(live, now) {
		m.mu.Unlock()
		return
	}
	live.idleStopped = true
	held := live.held
	live.held = false
	delete(m.sessions, id)
	m.disarmIdleLocked(live)
	m.beginStopLocked(live)
	m.mu.Unlock()
	if err := live.sess.Stop(); err != nil {
		m.logger.WarnContext(ctx, "stop idle session", "session", live.id, "err", err)
	} else {
		m.clearStopped(ctx, live)
	}
	if err := m.waitPump(ctx, live); err != nil {
		m.logger.WarnContext(ctx, "wait for idle session", "session", live.id, "err", err)
	} else {
		m.untrackStopped(ctx, live)
	}
	m.endStop(live)
	if held {
		m.settleIdleHeld(ctx, live)
	}
}

// idleDueLocked reports whether live is still the live session of its id, not closing, not busy, and idle for the idle
// timeout at now, so an idle stop may take it. The caller holds m.mu.
func (m *Manager) idleDueLocked(live *liveSession, now time.Time) bool {
	if live == nil || m.sessions[live.id] != live {
		return false
	}
	return !live.closing && !live.busy() && now.Sub(live.idleSince) >= defaultIdleAfter
}

// keepWaiting leaves live in the live set while its holder waits for its answer. A waiting session gets no Stop, Kill or
// Clear while it waits, and a Stop to a holder that does not answer hangs on its node, so the idle check neither stops
// it, takes it out of the live set nor clears it. Its idle stamp is reset to now, so the idle check finds it again one
// idle timeout later. The caller holds no lock of m, since keepWaiting takes m.mu itself.
func (m *Manager) keepWaiting(live *liveSession, now time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.sessions[live.id] != live || live.closing || live.busy() {
		return
	}
	live.idleSince = now
	m.disarmIdleLocked(live)
	m.armIdleLocked(live)
}

// settleIdleHeld records live done, a session the idle check stopped while it was still held working: the task that held
// it ended with no turn after it, so nothing runs and no turn's end will end the hold. The owner gets the done notice that
// turn's end would have sent, with no body. A failed write is logged and sends nothing.
func (m *Manager) settleIdleHeld(ctx context.Context, live *liveSession) {
	done := string(protocol.StateDone)
	if err := m.writer.Commit(
		ctx,
		live.id,
		store.EngineSet{ID: live.id, Changes: store.EngineChanges{State: &done}},
	); err != nil {
		m.logger.WarnContext(ctx, "record idle held session done", "session", live.id, "err", err)
		return
	}
	m.notifyDone(ctx, live, "")
}

// busy reports whether live has a turn running, an open request, a background task, or a hand-off the next prompt has
// not yet answered. The caller holds the lock.
func (live *liveSession) busy() bool {
	return live.turning || live.background || live.returned || len(live.requests) > 0
}

// busyForCron reports whether live has a turn running, an open request or a hand-off the next prompt has not yet
// answered. Unlike busy, a background task does not count, so a cron fire goes to a session that is only waiting on its
// tasks. The caller holds the lock.
func (live *liveSession) busyForCron() bool {
	return live.turning || live.returned || len(live.requests) > 0
}

// updateIdleLocked clears the idle stamp of live while it is busy, and stamps the time it became not busy. It disarms
// live's idle timer while it is busy. A registered session that is not busy has its idle timer armed for its deadline
// (see armIdleLocked). The caller holds the lock.
func (m *Manager) updateIdleLocked(live *liveSession) {
	if live.busy() {
		live.idleSince = time.Time{}
		m.disarmIdleLocked(live)
		return
	}
	if live.idleSince.IsZero() {
		live.idleSince = m.now()
	}
	if live.idleTimer == nil && m.sessions[live.id] == live {
		m.armIdleLocked(live)
	}
}

// armIdleLocked arms live's idle timer for its deadline, idleSince plus defaultIdleAfter, by the manager's clock. The
// timer calls idleDeadline when it fires. A deadline that has passed arms a timer that fires at once. The caller holds the
// lock.
func (m *Manager) armIdleLocked(live *liveSession) {
	live.idleTimer = m.afterFunc(live.idleSince.Add(defaultIdleAfter).Sub(m.now()), m.idleDeadline)
}

// disarmIdleLocked stops live's idle timer, if one is armed. A timer that has already fired cannot be stopped, so its
// deadline reaches RunIdle, and checkIdle then stops nothing for a session that is busy, not due or gone. The caller holds
// the lock.
func (m *Manager) disarmIdleLocked(live *liveSession) {
	if live.idleTimer != nil {
		live.idleTimer()
		live.idleTimer = nil
	}
}

// claimStep returns the live step id with its turn marked running, its hand-off ended and a send begun, under the lock, so
// a check cannot stop the step between the lookup and the prompt. The send ends in send. It returns ErrNoSession when no
// live step has that id.
func (m *Manager) claimStep(id string) (*liveSession, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	live, ok := m.sessions[id]
	if !ok || !live.step {
		return nil, ErrNoSession
	}
	live.turning = true
	live.returned = false
	live.sending++
	m.updateIdleLocked(live)
	return live, nil
}

// markSending marks the turn of live running and a send begun, under one lock hold, and returns whether a turn ran before.
// A send whose record fails restores that (see sendSay). The send ends in send or sendSay.
func (m *Manager) markSending(live *liveSession) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	wasTurning := live.turning
	live.turning = true
	live.held = false
	live.sending++
	m.updateIdleLocked(live)
	return wasTurning
}

// endSend ends the send that markSending or claimStep began for live, and retires live when the send leaves it
// drained (see retireLocked). A prompt the send sent stays unanswered until its turn ends, so that turn retires the
// session; a send that failed sent nothing to answer, so this retires it.
func (m *Manager) endSend(live *liveSession) {
	m.mu.Lock()
	defer m.mu.Unlock()
	live.sending--
	m.retireLocked(live)
}

// closeRequest removes the open request requestID from live once the session has accepted its answer.
func (m *Manager) closeRequest(live *liveSession, requestID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, open := live.requests[requestID]
	delete(live.requests, requestID)
	now := m.now()
	m.resumeRequestCallLocked(live, requestID, now)
	m.syncCallLongsLocked(live, now)
	m.updateIdleLocked(live)
	m.wakeIfNoneOpen(live, open)
}

// checkStart reports whether a start's directory, prompt and model are usable, before anything is stored. The directory
// must be an absolute path. No host's directory is stat'ed here: a host's launch fails when the directory is missing there.
func checkStart(req StartRequest) error {
	if err := checkAbsDir(req.Dir); err != nil {
		return err
	}
	if req.Prompt == "" {
		return ErrEmptyPrompt
	}
	if req.Harness != "" {
		if err := roles.CheckHarness(req.Harness); err != nil {
			return fmt.Errorf("start: %w", err)
		}
	}
	if solDaybreak(req.Harness, req.Model) {
		return nil
	}
	return checkModel(req.Model)
}

// checkID reports whether id is 32 lowercase hex digits, the form newSessionID mints. It returns ErrBadID otherwise.
func checkID(id string) error {
	if len(id) != 32 {
		return ErrBadID
	}
	for i := range len(id) {
		if !isHexByte(id[i]) {
			return ErrBadID
		}
	}
	return nil
}

// isHexByte reports whether c is a lowercase hex digit.
func isHexByte(c byte) bool {
	return ('0' <= c && c <= '9') || ('a' <= c && c <= 'f')
}

// maxModelBytes is the longest model alias a start may name.
const maxModelBytes = 64

// checkModel reports whether model is usable. An empty model leaves the choice to the role or harness. Any other model must be 1 to
// maxModelBytes bytes of letters, digits and . _ - [ ] :, not starting with -. It returns ErrBadModel otherwise. The
// model reaches claude's argv, so only these bytes may pass.
func checkModel(model string) error {
	if model == "" {
		return nil
	}
	if len(model) > maxModelBytes || model[0] == '-' {
		return ErrBadModel
	}
	for i := range len(model) {
		if !isModelByte(model[i]) {
			return ErrBadModel
		}
	}
	return nil
}

// isModelByte reports whether c may appear in a model alias.
func isModelByte(c byte) bool {
	switch {
	case 'a' <= c && c <= 'z', 'A' <= c && c <= 'Z', '0' <= c && c <= '9':
		return true
	case c == '.', c == '_', c == '-', c == '[', c == ']', c == ':':
		return true
	}
	return false
}

// checkDir reports whether dir is an absolute path to an existing directory. It returns an error wrapping ErrBadDir
// when it is not.
func checkDir(dir string) error {
	if err := checkAbsDir(dir); err != nil {
		return err
	}
	info, err := os.Stat(dir)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrBadDir, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("%w: %s is not a directory", ErrBadDir, dir)
	}
	return nil
}

// checkDirOn reports, as checkDir does, whether dir is an absolute path to an existing directory, stat'ed through files,
// the file system of the host dir is on. A nil files is this machine's, which checkDir stats.
func checkDirOn(ctx context.Context, files hostexec.Files, dir string) error {
	if files == nil {
		return checkDir(dir)
	}
	if err := checkAbsDir(dir); err != nil {
		return err
	}
	info, err := files.Stat(ctx, dir)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrBadDir, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("%w: %s is not a directory", ErrBadDir, dir)
	}
	return nil
}

// checkAbsDir reports whether dir is an absolute path. It returns an error wrapping ErrBadDir when it is not.
func checkAbsDir(dir string) error {
	if !filepath.IsAbs(dir) {
		return fmt.Errorf("%w: %q is not absolute", ErrBadDir, dir)
	}
	return nil
}

// checkOpen refuses a start or resume once the manager is closed.
func (m *Manager) checkOpen() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return errManagerClosed
	}
	return nil
}

// newSessionID returns a random hex ID outside the reserved service range.
func newSessionID() (string, error) {
	var raw [16]byte
	for {
		if _, err := rand.Read(raw[:]); err != nil {
			return "", fmt.Errorf("session id: %w", err)
		}
		if id := hex.EncodeToString(raw[:]); !protocol.ServiceThread(id) {
			return id, nil
		}
	}
}

// newWriteID returns the write id of a prompt about to be sent: a random version-4 UUID, which the prompt is also sent
// under as its user-message uuid.
func newWriteID() (string, error) {
	id, err := transport.RandomUUID()
	if err != nil {
		return "", fmt.Errorf("write id: %w", err)
	}
	return id, nil
}

// spawnSpec describes the process a spawn starts: the provider thread it resumes, the model it runs, and for a step the
// agent, the JSON object of inline agents and the schema it runs with, and the observer of its hand-offs. step marks a
// step session. The step's role supplies its effort, prompt and tool flags. host starts the process.
// carried holds owner messages still owed, recorded by write id on this launch (see resume).
type spawnSpec struct {
	generation                       int64
	requestedModel, requestedHarness string
	hostName                         string
	harness                          string
	readOnly                         bool
	threadID                         string
	model                            string
	agent                            string
	agents                           string
	schema                           string
	step                             bool
	observer                         StepObserver
	effort                           string
	appendSystemPrompt               string
	tools                            []string
	disallowedTools                  []string
	host                             holderhost.Host
	opening                          *store.HolderPrompt
	carried                          []store.HolderPrompt
}

// activityHint makes the intent available in the ordinary progress text, even on clients
// without activity folds. Both harnesses keep their original message and tool events.
const activityHint = "When you already give a progress update before a group of tool calls, end it with a " +
	"separate Markdown paragraph like **Activity · Checking keyboard focus**. Give the short intent in the " +
	"conversation's language. Omit this from final answers. Never send an extra message solely to label activity."

// sessionSpawn selects the harness and model of a new session through the user's provider routing. A bridged harness, or
// a named harness with no model, keeps its own default.
func (m *Manager) sessionSpawn(harness, model string) (spawnSpec, error) {
	return sessionSpawnBy(harness, model, m.routing)
}

// An explicit native pair must survive registry edits between listing and
// admission. Reuse the same validation and launch defaults with no aliases.
func (m *Manager) startSelection(req StartRequest) (spawnSpec, error) {
	if !req.ExactModel {
		// Older Field drafts could submit a native ID with the default
		// harness. Routing it as an Inbox alias can silently change it.
		if req.project.expected != "" && req.Model != "" {
			return spawnSpec{}, fmt.Errorf("%w: choose a harness and reselect the model", errStartPlacement)
		}
		return m.sessionSpawn(req.Harness, req.Model)
	}
	if req.Harness == "" || req.Model == "" {
		return spawnSpec{}, fmt.Errorf("%w: choose a harness and model", errStartPlacement)
	}
	return sessionSpawnBy(req.Harness, req.Model, func() (roles.Routing, error) { return roles.Routing{}, nil })
}

// routing reads the controller's current provider routing.
func (m *Manager) routing() (roles.Routing, error) {
	routing, err := roles.LoadRouting(m.getenv)
	if err != nil {
		return routing, fmt.Errorf("read routing: %w", err)
	}
	return routing, nil
}

// sessionSpawnBy is sessionSpawn through the routing that load returns. It calls load only when the routing matters.
func sessionSpawnBy(harness, model string, load func() (roles.Routing, error)) (spawnSpec, error) {
	var routing roles.Routing
	if !roles.Bridged(harness) && (harness == "" || model != "") {
		var err error
		routing, err = load()
		if err != nil {
			return spawnSpec{}, fmt.Errorf("session routing: %w", err)
		}
	}
	// A program choice belongs to this request. Never resolve it from a default or registry alias.
	if solDaybreak(harness, model) {
		return spawnSpec{
			requestedModel: model, requestedHarness: harness, harness: harness, model: model,
			appendSystemPrompt: activityHint,
		}, nil
	}
	var effort string
	if c := routing.Conversation; harness == "" && model == "" && c != nil {
		if err := roles.CheckHarness(c.Harness); err != nil {
			return spawnSpec{}, fmt.Errorf("routing.toml conversation: %w", err)
		}
		harness, model, effort = c.Harness, c.Model, c.Effort
	}
	requestedHarness, requestedModel := harness, model
	harness, model, routeErr := routing.Route(harness, model)
	if routeErr != nil {
		return spawnSpec{}, fmt.Errorf("session routing: %w", routeErr)
	}
	if err := checkModel(model); err != nil {
		return spawnSpec{}, fmt.Errorf("session routing: %w", err)
	}
	harness = cmp.Or(harness, roles.HarnessClaude)
	if err := roles.CheckHarness(harness); err != nil {
		return spawnSpec{}, fmt.Errorf("session: %w", err)
	}
	return spawnSpec{
		requestedModel:     requestedModel,
		requestedHarness:   requestedHarness,
		harness:            harness,
		model:              model,
		effort:             effort,
		appendSystemPrompt: activityHint,
	}, nil
}

// getenv returns the value of name in the environment sessions start with (see Config.Environ), or "" when it has none.
func (m *Manager) getenv(name string) string {
	value, _ := holderhost.EnvironValue(m.environ, name)
	return value
}

// recordLaunch starts tracking a new process for an existing session.
func (m *Manager) recordLaunch(ctx context.Context, id string, sp spawnSpec) error {
	carried := make([]string, 0, len(sp.carried))
	for _, prompt := range sp.carried {
		carried = append(carried, prompt.WriteID)
	}
	if err := m.writer.Commit(
		ctx,
		id,
		store.EngineLaunch{ID: id, Carried: carried, Model: sp.model, Effort: sp.effort},
	); err != nil {
		return fmt.Errorf("launch session %s: %w", id, err)
	}
	return nil
}

func (sp spawnSpec) launchSpec(id, dir string) holderhost.Spec {
	model := sp.model
	if sp.step && sp.harness == roles.HarnessClaude {
		// A Claude step's inline agent already names its model.
		model = ""
	}
	return holderhost.Spec{
		Generation:       sp.generation,
		ReconcileHistory: len(sp.carried) != 0,
		Harness:          sp.harness, ReadOnly: sp.readOnly,
		Session:            id,
		Dir:                dir,
		Resume:             sp.threadID,
		Model:              model,
		Effort:             sp.effort,
		AppendSystemPrompt: sp.appendSystemPrompt,
		Tools:              sp.tools,
		DisallowedTools:    sp.disallowedTools,
		Agent:              sp.agent,
		Agents:             sp.agents,
		Schema:             sp.schema,
		Step:               sp.step,
	}
}

// pump records the events of one running session, line by line and in order, until its lines close, and tells the owner
// of each event once it is recorded. reply is the reply text of the turn the session's earlier lines left, so the pump
// continues that turn. It is the only reader of the session's lines and the only user of its recorder. When it ends it
// removes the session's live entry, only while that entry is its own, and wakes the caller events and, for a session that
// is not a step, the cron hook. A retired step stays in the drained set, and a retired session leaves m.stopping when its
// stop has returned (see stopRetired). A retired session's row is untracked once its lines close (see untrackStopped).
func (m *Manager) pump(ctx context.Context, live *liveSession, rec *recorder, reply string) {
	defer m.pumps.Done()
	for line := range live.sess.Lines() {
		reply = m.recordLine(ctx, live, rec, line, reply)
	}
	m.mu.Lock()
	if m.sessions[live.id] == live {
		delete(m.sessions, live.id)
	}
	m.disarmIdleLocked(live)
	disarmAllCallLongsLocked(live)
	// An exit moves the session to stopping in noteEvent. Keep that claim until any final drain settles the row.
	exiting := !live.step && live.exited && m.stopping[live.id] == live
	if !live.step || !live.retired {
		m.wakeEvent()
	}
	retired := live.retired
	m.mu.Unlock()
	if retired {
		// The retired session's holder is being stopped, and its pump has stored the last line's offset, so the row is
		// untracked now (see untrackStopped).
		m.untrackStopped(ctx, live)
	}
	if live.holderEnd != nil {
		m.drainEnded(ctx, live.id, followedEndOf(*live.holderEnd, live.process))
	}
	if exiting {
		m.endStop(live)
	}
	close(live.done)
	live.cancel()
	if !live.step {
		m.wakeCron("")
	}
}

// eventOps returns the store ops that record event, as rec gives them. A turn's end that another turn follows leaves
// the session working (see recorder.followedTurnEnd), and so does one a task that runs a model holds (see
// recorder.heldTurnEnd);
// one the owner's interrupt caused is recorded as such. An exit that is a loss records the loss's state instead (see
// lostExit).
func eventOps(rec *recorder, event session.Event, note noted, lost *lostExit) []store.EngineOp {
	ended, ok := event.(session.TurnEnded)
	switch {
	case lost != nil:
		return rec.exitedOps(lost.changes())
	case !ok:
		return rec.ops(event)
	case note.followed:
		return rec.followedTurnEnd(ended, note.ownerInterrupted, note.turn)
	case note.held:
		return rec.heldTurnEnd(ended, note.turn)
	default:
		return rec.turnEnd(ended, protocol.StateDone, note.ownerInterrupted, note.turn)
	}
}

// lostEvent returns the lost exit that event, of the running session live, is recorded as: an exit with no exit record or with
// the host's word on its holder (see noExitRecord), classified from the session's row as the exit found it. It returns nil for
// any other event. It reports false when that row cannot be read, so the event is not recorded. An unattachable holder is
// stopped here, before its loss is told, so no resume starts another holder beside it (see settleLoss).
func (m *Manager) lostEvent(ctx context.Context, live *liveSession, event session.Event) (*lostExit, bool) {
	exit, ok := event.(session.Exited)
	if !ok || !noExitRecord(exit) {
		return nil, true
	}
	row, err := m.engineRow(ctx, live.id)
	if err != nil {
		m.logger.WarnContext(ctx, "read session before its exit", "session", live.id, "err", err)
		return nil, false
	}
	lost := &lostExit{row: row, class: lossOf(row, exit), ended: endedOf(exit)}
	if holderWord(exit) {
		m.metrics.HolderLost(ctx)
	}
	if errors.Is(exit.ExitErr, holder.ErrUnattachable) {
		lost.unstopped = !m.stopUnattached(ctx, row, exit.ExitErr)
	}
	return lost, true
}

// recordedEvent is an event of a line the pump has recorded, with what its owner notice and observer call need: the
// reply as of that event, the interrupted, handed, followed, held, opened and idle results of noteEvent for it, and for
// an exit with no exit record, the lostExit it was recorded as.
type recordedEvent struct {
	event       session.Event
	reply       string
	interrupted bool
	handed      bool
	followed    bool
	held        bool
	opened      bool
	idle        bool
	lost        *lostExit
}

// recordLine records one line of the running session in one write: the ops of all its events, then the line's consumed
// offset, so a crash stores the line wholly or not at all. A line that holds a turn's end waits until the store has
// it, and the session's replay-from is then set to the line's end. Once the write succeeds, the owner of each recorded
// event is told, in order, each with the reply as of that event. A failed write is logged and tells no owner. The
// observer is given every recorded event either way, as before. The line is recorded under the session's order lock, so
// the turn's state does not change under it. It returns the reply text of the main conversation so far. Once the write
// succeeds, a turn's end that leaves a session which is not a step with no turn running calls the cron hook for it.
func (m *Manager) recordLine(
	ctx context.Context, live *liveSession, rec *recorder, line session.Line, reply string,
) string {
	live.order.Lock()
	m.observeLine(ctx, live, line)
	ops, recorded, reply := m.lineOps(ctx, live, rec, line, reply)
	written := m.storeLine(ctx, live, line, ops)
	if !live.step && live.sess != nil && roles.Bridged(live.sess.Harness) &&
		slices.ContainsFunc(line.Events, advancesBridge) {
		m.advanceBridge(ctx, live)
	}
	live.order.Unlock()
	m.tellRecorded(ctx, live, recorded, written)
	// A turn's end that leaves the session idle wakes the cron hook once the end is stored, so a refused cron
	// fire is retried after the turn, not before it.
	if written && slices.ContainsFunc(recorded, func(r recordedEvent) bool { return r.idle }) {
		m.wakeCron(live.id)
	}
	return reply
}

// lineOps returns the store ops that record the events of line in order, the events the owner is told of, and the reply as
// of the line's end.
func (m *Manager) lineOps(
	ctx context.Context, live *liveSession, rec *recorder, line session.Line, reply string,
) ([]store.EngineOp, []recordedEvent, string) {
	var ops []store.EngineOp
	var recorded []recordedEvent
	for _, event := range line.Events {
		if request, ok := event.(session.Request); ok && live.step && !request.Refused && !request.Answered {
			m.answerStepRequest(ctx, live, request)
			continue
		}
		m.recordNativeUsage(ctx, live, event)
		note := m.noteEvent(live, event, true)
		if !note.record {
			continue
		}
		if _, ended := event.(session.TurnEnded); ended {
			// Marked before the turn's end is written, so the mark is in place once the store holds the end.
			m.noteTurnEnded(live.id)
		}
		if exit, isExit := event.(session.Exited); isExit && live.followed && drainsOnExit(exit) {
			// The exit is not recorded here, since it would record the session stopped. The session is drained once its lines are
			// read (see drainEnded).
			live.holderEnd = &exit
			continue
		}
		lost, read := m.lostEvent(ctx, live, event)
		if !read {
			continue
		}
		if note.opened {
			ops = append(ops, rec.turnOpened()...)
		}
		ops = append(ops, eventOps(rec, event, note, lost)...)
		if text, ok := mainText(event); ok {
			reply = text
		}
		recorded = append(recorded, recordedEvent{
			event: event, reply: reply, interrupted: note.interrupted, handed: note.handed, followed: note.followed,
			held: note.held, opened: note.opened, idle: note.idle, lost: lost,
		})
		if _, ended := event.(session.TurnEnded); ended {
			reply = ""
		}
	}
	return ops, recorded, reply
}

// storeLine stores the ops of one line of live in one write, with the line's consumed offset when it holds one, and reports
// whether the write succeeded. A line that lists the background tasks, or reports one started, stores whether live awaits
// one as noteEvent judged it, which knows the commands a Bash call started (see awaitsCommand). A line that holds a turn's end waits until the
// store has the ops, and the session's replay-from is then set to the line's end. The line that holds the session's exit
// waits for the store too: the pump ends after it, and a session with no pump is settled from its stored row (see
// Reconcile), so the row holds what the exit recorded before the pump leaves the stopping set.
func (m *Manager) storeLine(ctx context.Context, live *liveSession, line session.Line, ops []store.EngineOp) bool {
	ended := false
	if !holdsExit(line) {
		var consumed store.EngineConsumed
		consumed, ended = consumedOf(live.id, line)
		if consumed.Awaited != nil {
			m.mu.Lock()
			awaited := live.awaited
			m.mu.Unlock()
			consumed.Awaited = &awaited
		}
		ops = appendConsumed(ops, consumed, line)
	}
	if ended && !live.step {
		m.finishReply(ctx, live.id, true)
	}
	written := true
	if err := m.writeLine(ctx, live, ops, ended || holdsExit(line)); err != nil {
		m.logger.WarnContext(ctx, "record session event", "session", live.id, "err", err)
		written = false
	}
	if written && ended {
		live.sess.SetReplayFrom(line.End)
	}
	return written
}

// tellRecorded tells the owner of live of each recorded event when the line's write succeeded, and gives the observer
// every one either way. A followed or held turn end leaves the session working, so it tells the owner nothing: the turn
// after it does. An event that opened a turn claude started by itself first tells the owner the session changed, since
// it left done for working.
func (m *Manager) tellRecorded(ctx context.Context, live *liveSession, recorded []recordedEvent, written bool) {
	for _, rec := range recorded {
		if written && rec.opened && !live.step {
			m.openedTurnChanged(ctx, live.id)
		}
		if written && !rec.followed && !rec.held {
			m.tellOwner(ctx, live, rec)
		}
		observe(live, rec.event, rec.handed, rec.lost)
	}
}

// writeLine queues the ops of one line of the session of live in one write. A line that holds a turn's end or the session's
// exit, stored, waits until the store has the ops. The caller holds live's order lock, so every op an answer causes is
// queued after the line's.
func (m *Manager) writeLine(ctx context.Context, live *liveSession, ops []store.EngineOp, stored bool) error {
	if stored {
		return m.writer.Commit(ctx, live.id, ops...)
	}
	return m.writer.Put(ctx, live.id, ops...)
}

// answerStepRequest denies request, a request of the step live that the session did not refuse, with stepDenyMessage, so
// the request never opens and the step never waits on it. Only questions and permission requests reach here: the session
// refuses every other kind itself. A failed answer is logged; the session then stays blocked on the request until its
// process exits, which the pump records.
func (m *Manager) answerStepRequest(ctx context.Context, live *liveSession, request session.Request) {
	if err := live.sess.DenyEvent(request, stepDenyMessage); err != nil {
		m.logger.WarnContext(ctx, "answer step request", "session", live.id, "request", request.RequestID, "err", err)
	}
}

// structuredOutputTool is the tool claude returns a --json-schema result through. A step with a schema whose init event
// does not list it cannot return a value.
const structuredOutputTool = "StructuredOutput"

// observe gives the observer of the step live the event the pump has just recorded: the event itself, then the turn end
// of a hand-off, or an exit with its loss or failure reason (see exitReason), since a step ends either way. A step
// whose init event does not run its agent ends with an exit reason naming the agent, and its observer stops it. A step
// with a schema whose init event lists no StructuredOutput tool ends the same way, before any turn end, since its agent
// cannot return the schema's value. A session without an observer gets nothing.
func observe(live *liveSession, event session.Event, handed bool, lost *lostExit) {
	if live.observer == nil {
		return
	}
	live.observer.Event(event)
	switch ev := event.(type) {
	case session.Started:
		if live.sess != nil && roles.Native(live.sess.Harness) {
			return
		}
		switch {
		case live.step && !initNamesAgent(ev.Agents, live.agent):
			live.observer.Exited(fmt.Sprintf("claude's init event does not run the step's agent %q", live.agent))
		case live.step && live.schema && !slices.Contains(ev.Tools, structuredOutputTool):
			live.observer.Exited(fmt.Sprintf(
				"claude's init event gives the step's agent %q no %s tool", live.agent, structuredOutputTool,
			))
		}
	case session.TurnEnded:
		if handed {
			live.observer.Return(ev)
		}
	case session.Exited:
		live.observer.Exited(exitReason(ev, lost))
	}
}

// exitReason is the reason a step's observer gets for the exit ev: the reason of its loss when the exit was one (see
// lostExit), the reason of a failed exit, and stepExitedReason for a clean one.
func exitReason(ev session.Exited, lost *lostExit) string {
	if lost != nil {
		return lost.class.reason
	}
	if reason, failed := exitFailure(ev); failed {
		return reason
	}
	return stepExitedReason
}

// stepExitedReason is the reason a step's observer gets when the step's process exits cleanly on its own.
const stepExitedReason = "the step's process exited"

// initNamesAgent reports whether the agents list of a session's init event runs agent. The list names agent, or holds
// a scoped entry ending in ":"+agent, which is how claude resolves a bare name. web-fetch never runs as a step's agent,
// listed or not.
func initNamesAgent(agents []string, agent string) bool {
	if agent == "web-fetch" {
		return false
	}
	for _, name := range agents {
		if name == agent || strings.HasSuffix(name, ":"+agent) {
			return true
		}
	}
	return false
}

// setTurning sets whether live has a turn running. A running turn clears held.
func (m *Manager) setTurning(live *liveSession, turning bool) {
	m.mu.Lock()
	live.turning = turning
	if turning {
		live.held = false
	}
	m.updateIdleLocked(live)
	m.mu.Unlock()
}

// setInterrupting marks the turn running on live as interrupted, so its end sends no notice. A mark needs a turn that
// is running, so an interrupt sent between turns marks nothing.
func (m *Manager) setInterrupting(live *liveSession, interrupting bool) {
	m.mu.Lock()
	live.interrupting = interrupting && live.turning
	m.mu.Unlock()
}

// noted is what noteEvent reports of an event: whether the pump records it; for a turn's end, whether that turn was
// interrupted through Interrupt, whether the owner's OwnerInterrupt caused it, whether it is handed to the step's
// observer, whether another turn follows it, and whether a task that runs a model holds the session working (see
// noteTurnEndedLocked); whether the event opens a turn that claude started by itself; and whether a turn's end leaves a
// session that is not a step with no turn running, for which the cron hook is called once the end is stored (see
// recordLine).
type noted struct {
	record, interrupted, ownerInterrupted, handed, followed, held, opened, idle bool
	// turn is the blocking of a turn's end: the turn's calls as noteCallsLocked ended them, nil when the turn had no
	// main-conversation call.
	turn *callTurn
}

// opensTurn reports whether event is one only a running turn gives: its init, its streamed or finished text or thinking,
// a tool call, an assistant error or a request of the host. A tool result can arrive after its turn ends, as when a
// Codex background command finishes. A report of background tasks, a rate limit, a notice or an exit can
// come between turns, so it opens none. Content or a tool call of a subagent, one with a ParentToolUseID, opens none
// either: a subagent launched in the background streams after the turn that launched it has ended, and the turn claude
// starts when its task ends opens on that turn's own main-conversation events.
func opensTurn(event session.Event) bool {
	switch ev := event.(type) {
	case session.TextDelta:
		return ev.ParentToolUseID == ""
	case session.ThinkingDelta:
		return ev.ParentToolUseID == ""
	case session.ToolCallStarted:
		return ev.ParentToolUseID == ""
	case session.Block:
		return ev.ParentToolUseID == "" && ev.Kind != session.BlockToolResult
	case session.Started, session.AssistantError, session.Request:
		return true
	}
	return false
}

// noteEvent tracks the turn of live through event, one the pump reads when pumping is true and one replayed otherwise.
// It reports whether the pump records event, and for a turn's end, whether that turn was interrupted through Interrupt,
// which clears the mark for the next turn, and whether the turn is handed to the step's observer: a step's turn that
// ends with no background task live that runs a model (see awaitsTask), or whose structured return is the step's done
// value while one is live (see StepObserver.Done). A shell task, a Monitor's watch among them, holds no turn end back:
// the step's loop takes the return, and the step's stop ends what the session left running. The hand-off makes the step
// busy in the same lock hold. A pumped turn's end is followed by another turn when a prompt the session counts as sent
// is still unanswered after it, as its reader counted at that end or as the session counts now: claude runs a prompt
// sent during a turn as the turn after it. A prompt counts from before its record is stored (see
// session.Session.ExpectPrompt), so the send under way of the prompt this very turn answers follows nothing, and a send
// whose prompt the turn does not answer is still counted. A followed turn end keeps the turn running, hands nothing to
// the observer and retires nothing. A pumped event that opens a turn (see opensTurn) while no turn runs opens one
// claude started by itself, as a background task's end starts: the turn is marked running, and noteEvent reports it
// opened. A draining session whose turn ends is retired in the same lock hold (see retireLocked). The exit of a session
// that Close or a retirement is stopping is not recorded here: recordClosed records a closed session's state from its
// turn instead, and under a holder scope records nothing, and a retired session records nothing. It feeds the calls of live
// first (see noteCallsLocked), and a turn's end carries the blocking of the turn it ends (see noted.turn).
func (m *Manager) noteEvent(live *liveSession, event session.Event, pumping bool) noted {
	m.mu.Lock()
	defer m.mu.Unlock()
	defer m.updateIdleLocked(live)
	turn := m.noteCallsLocked(live, event)
	opened := false
	if pumping && opensTurn(event) && !live.turning {
		live.turning = true
		live.held = false
		opened = true
	}
	if live.noteTaskEvent(event) {
		return noted{record: true, opened: opened}
	}
	switch ev := event.(type) {
	case session.Started:
		live.turning = true
		live.held = false
	case session.Request:
		if !ev.Refused && !ev.Answered {
			live.requests[ev.RequestID] = struct{}{}
		}
	case session.RequestCancelled:
		_, open := live.requests[ev.RequestID]
		delete(live.requests, ev.RequestID)
		m.wakeIfNoneOpen(live, open)
	case session.TurnEnded:
		clear(live.bashCalls)
		note := m.noteTurnEndedLocked(live, ev, pumping)
		note.turn = turn
		return note
	case session.Exited:
		return m.noteExitLocked(live, pumping)
	}
	return noted{record: true, opened: opened}
}

// Stop accepting prompts before the exit becomes visible in the store. The pump
// retains the row for reconciliation, and a new launch waits for its final write.
func (m *Manager) noteExitLocked(live *liveSession, pumping bool) noted {
	live.turning = false
	live.held = false
	live.ownerInterrupt = false
	clear(live.requests)
	clear(live.bashCalls)
	clear(live.commandTasks)
	live.listed = nil
	live.background = false
	live.awaited = false
	live.agents = false
	if live.closing || live.idleStopped || live.retired {
		return noted{}
	}
	live.exited = true
	// A step stays claimed through its observer's Exited callback: Continue must record
	// a failed send there, rather than wait for that same callback to allow a respawn.
	if pumping && !live.step && m.sessions[live.id] == live {
		delete(m.sessions, live.id)
		m.beginStopLocked(live)
	}
	return noted{record: true}
}

// noteCallsLocked feeds the main-conversation tool calls of live the event gives, at the manager's clock reading: a call
// starts, takes its input and ends, and a request the host has open pauses its call until the request closes (see
// resumeRequestCallLocked). A turn's end ends the calls the turn still has open, interrupted, and returns the turn's
// blocking, or nil when the turn had no main-conversation call. An exit ends them with nothing recorded. Each feed then
// brings the stuck clocks of live in line with its open calls (see syncCallLongsLocked). The caller holds the lock.
func (m *Manager) noteCallsLocked(live *liveSession, event session.Event) *callTurn {
	at := m.now()
	defer m.syncCallLongsLocked(live, at)
	switch ev := event.(type) {
	case session.ToolCallStarted:
		live.calls.start(at, ev)
	case session.Block:
		if ev.Kind == session.BlockToolCall {
			live.calls.input(at, ev.ToolUseID, ev.ParentToolUseID, string(ev.Input))
		}
		if ev.Kind == session.BlockToolResult {
			live.calls.finish(at, ev.ToolUseID, ev.ParentToolUseID, ev.IsError)
		}
	case session.Request:
		// A step's requests are denied as they arrive (see answerStepRequest), so a step's call never waits on one, even a
		// request its replay shows open.
		if ev.ToolUseID != "" && !ev.Refused && !ev.Answered && !live.step {
			if live.requestCalls == nil {
				live.requestCalls = map[string]string{}
			}
			live.requestCalls[ev.RequestID] = ev.ToolUseID
			live.calls.pause(at, ev.ToolUseID)
		}
	case session.RequestCancelled:
		m.resumeRequestCallLocked(live, ev.RequestID, at)
	case session.TurnEnded:
		turn, had := live.calls.endTurn(at)
		clear(live.requestCalls)
		if had {
			return &turn
		}
	case session.Exited:
		live.calls.endTurn(at)
		clear(live.requestCalls)
	}
	return nil
}

// resumeRequestCallLocked closes the request requestID of live at the reading at. Its call resumes once no other request the
// host has open waits on it (see noteCallsLocked). A request that is not open is left alone. The caller holds the lock.
func (m *Manager) resumeRequestCallLocked(live *liveSession, requestID string, at time.Time) {
	toolUseID, open := live.requestCalls[requestID]
	if !open {
		return
	}
	delete(live.requestCalls, requestID)
	if slices.Contains(slices.Collect(maps.Values(live.requestCalls)), toolUseID) {
		return
	}
	live.calls.resume(at, toolUseID)
}

// noteTurnEndedLocked tracks the end of a turn of live, as noteEvent gives it. A turn's end that a prompt the session counts
// as sent still follows is followed: the turn stays running, since claude runs that prompt next. Any other turn's end ends
// the turn, hands a step's turn to its observer and retires a draining session. The end of a turn of a session that is
// not a step, while a task that runs a model is listed (see awaitsTask), is held unless an Interrupt caused it: the
// session is left working with no turn running, since the task's end starts a turn of claude's own, and that turn's end is the one that
// tells the owner. The caller holds the lock.
func (m *Manager) noteTurnEndedLocked(live *liveSession, ended session.TurnEnded, pumping bool) noted {
	hadOpen := len(live.requests) > 0
	clear(live.requests)
	m.wakeIfNoneOpen(live, hadOpen)
	interrupted := live.interrupting
	live.interrupting = false
	ownerInterrupted := live.ownerInterrupt
	live.ownerInterrupt = false
	if pumping && (ended.Unanswered > 0 || live.sess.UnansweredPrompts() > 0) {
		return noted{record: true, interrupted: interrupted, ownerInterrupted: ownerInterrupted, followed: true}
	}
	live.turning = false
	live.held = !live.step && live.agents && !interrupted
	handed := false
	if live.observer != nil && (!live.awaited || live.observer.Done(ended)) {
		live.returned = true
		handed = true
	}
	m.retireLocked(live)
	return noted{
		record: true, interrupted: interrupted, ownerInterrupted: ownerInterrupted, handed: handed, held: live.held,
		idle: !live.step,
	}
}

// retireLocked takes live out of the live set and stops its process, when live is draining and not busy: no turn runs, no
// request is open and no background task runs, so the stop ends nothing the session is still doing. It also needs no send
// pending, and every prompt the session sent answered, so the stop leaves no prompt unanswered: a prompt claude runs as a
// following turn, or folds into the running turn, is answered on this holder before it stops. A background task still
// running at a turn's end keeps the session until a later turn ends with none, or until the idle stop takes it. A step's
// hand-off does not hold a draining step: its next Continue respawns it, so the step is retired at its hand-off. A retired
// step enters the drained set, m.kept, which its pump's end does not leave. Each step that can leave a draining session
// drained calls it under the lock: register, noteEvent at a turn's end, and endSend. The session leaves m.sessions and
// enters m.stopping in that lock hold, so no prompt reaches it afterwards. Its stop runs on its own goroutine, so the pump
// that calls this goes on recording the line it is on. The stop records nothing. awaitStopping waits for the pump's end and
// the stop, so a new holder never starts over this one's directory. The
// caller holds the lock.
func (m *Manager) retireLocked(live *liveSession) {
	if !live.draining || live.exited || live.retired || live.sending > 0 || live.sess.UnansweredPrompts() > 0 {
		return
	}
	if live.turning || live.background || len(live.requests) > 0 {
		return
	}
	live.retired = true
	live.stopped = make(chan struct{})
	if m.sessions[live.id] == live {
		delete(m.sessions, live.id)
	}
	m.disarmIdleLocked(live)
	m.stopping[live.id] = live
	if live.step {
		m.kept[live.id] = live
	}
	go m.stopRetired(live)
}

// stopRetired stops the process of live, a session retireLocked retired, waits for its pump to end, then takes it out of
// m.stopping and closes live.stopped. The pump ends once the stream does, which can be before the stop returns, since
// the holder's directory is removed after its stream ends; the stop returns once that directory is gone. The pump untracks
// the row as it ends (see pump). A failed stop is logged.
func (m *Manager) stopRetired(live *liveSession) {
	if err := live.sess.Stop(); err != nil {
		m.logger.Warn("stop drained session", "session", live.id, "err", err)
	}
	<-live.done
	m.endStop(live)
}

// untrackStopped untracks the row of live, whose holder this manager has stopped on purpose and whose pump has recorded its
// last line, so a restart does not re-adopt a holder that is gone (see store.EngineUntrack). It runs once the pump's lines
// have closed, since the pump records the consumed offset of each line up to the stream's end, which would track the row
// again. A move waits for the untrack as its store barrier. Other stops queue it without waiting. An untrack
// the store never takes leaves the row for a restart, which finds the holder gone and settles the row quietly (see
// goneClass). The session's next launch tracks the row again. A failed queue is logged.
func (m *Manager) untrackStopped(ctx context.Context, live *liveSession) {
	write := m.writer.Put
	if m.isMoving(live.id) {
		write = m.writer.Commit
	}
	if err := write(ctx, live.id, store.EngineUntrack{ID: live.id}); err != nil {
		m.logger.WarnContext(ctx, "untrack stopped session", "session", live.id, "err", err)
	}
}

// beginStopLocked registers live, which Release, stopIdle or an exit just took out of the live set, as stopping until
// endStop runs after the stop or final drain. Until then Close waits for live.stopped, and awaitStopping waits for the holder's
// directory, so no stop of this manager is left touching a holder directory that a new holder takes. The caller holds the
// lock. Its stuck clocks are disarmed, since no call of a session being stopped is noticed.
func (m *Manager) beginStopLocked(live *liveSession) {
	disarmAllCallLongsLocked(live)
	live.stopped = make(chan struct{})
	m.stopping[live.id] = live
}

// endStop takes live out of m.stopping and closes live.stopped, once live's stop has returned, so the holder's directory is
// gone. It serves a retired session (see stopRetired) and a session begun with beginStopLocked.
func (m *Manager) endStop(live *liveSession) {
	m.mu.Lock()
	if m.stopping[live.id] == live {
		delete(m.stopping, live.id)
	}
	m.mu.Unlock()
	close(live.stopped)
	if m.isMoving(live.id) {
		m.moves.Wake(live.id)
	}
}

// notify sends the owner a notice of session id in dir, in state with body. It sends nothing without a notifier.
func (m *Manager) notify(ctx context.Context, id, dir, state, body string) {
	m.notifyNotice(ctx, Notice{Session: id, Dir: dir, State: state, Body: body})
}

// notifyNotice sends the owner the notice n. It sends nothing without a notifier.
func (m *Manager) notifyNotice(ctx context.Context, n Notice) {
	if m.notifier == nil {
		return
	}
	m.finishReply(ctx, n.Session, false)
	m.notifier.Notify(ctx, n)
}

// tellOwner tells the owner of recorded event rec of live: a notice when the event calls for one, and otherwise that
// the session changed when the event ends its pending notice. A loss tells the owner its state and reason (see
// settleLoss). A step tells the owner nothing. A notice of an open request carries the request's options and id.
func (m *Manager) tellOwner(ctx context.Context, live *liveSession, rec recordedEvent) {
	if live.step {
		return
	}
	if rec.lost != nil {
		m.settleLoss(ctx, live, *rec.lost)
		return
	}
	if state, body, notify := eventNotice(rec.event, rec.reply, rec.interrupted); notify {
		if state == string(protocol.StateDone) {
			m.notifyDone(ctx, live, body)
			return
		}
		options, request := requestChoices(rec.event)
		m.notifyNotice(ctx, Notice{
			Session: live.id, Dir: live.dir, State: state, Body: body, Options: options, Request: request,
		})
	} else if endsNotice(rec.event) {
		m.changed(ctx, live.id)
	}
}

// changed tells the notifier that session id left the state its pending notice was about. It sends nothing without a
// notifier.
func (m *Manager) changed(ctx context.Context, id string) {
	if m.notifier == nil {
		return
	}
	m.finishReply(ctx, id, false)
	m.notifier.Changed(ctx, id)
}

// wakeCron calls the cron hook (see Config.CronWake) with session id, or with "" for an ended process. It runs the hook on
// its own goroutine, so the caller holds no lock while the hook runs and never waits on it. It does nothing without a
// hook.
func (m *Manager) wakeCron(id string) {
	if m.cronWake != nil {
		go m.cronWake(id)
	}
}

// wakeEvent calls the event hook (see Config.EventWake). The hook does not block, so the caller calls it where the
// change is made, under the locks the change holds. It does nothing without a hook.
func (m *Manager) wakeEvent() {
	if m.eventWake != nil {
		m.eventWake()
	}
}

// wakeIfNoneOpen calls the event hook when live has no request open after a request of it closed, which hadOpen says it
// had open before the change. The caller holds the lock.
func (m *Manager) wakeIfNoneOpen(live *liveSession, hadOpen bool) {
	if hadOpen && len(live.requests) == 0 {
		m.wakeEvent()
	}
}

// noExitRecord reports whether ev ended with no exit record (see holder.ErrNoExitRecord), or with the host's word on its
// holder (see holderWord). Such an exit is a loss, not a failure: the holder wrote no record of how its child ended, or
// the host has no holder to ask.
func noExitRecord(ev session.Exited) bool {
	return errors.Is(ev.ExitErr, holder.ErrNoExitRecord) || holderWord(ev)
}

// holderWord reports whether ev ended with the host's word on its holder, which a remote session's follow settles with (see
// fleethost.Host): the host reports no holder (holder.ErrGone), or reports that the holder cannot be attached
// (holder.ErrUnattachable).
func holderWord(ev session.Exited) bool {
	return errors.Is(ev.ExitErr, holder.ErrGone) || errors.Is(ev.ExitErr, holder.ErrUnattachable)
}

// drainsOnExit reports whether the exit ev of a session re-adopted over a remote follow ends the session by draining it (see
// drainEnded): the holder ended with its exit record, or the host reports the holder cannot be attached. A host's word that
// the holder is gone is a loss instead (see lostEvent).
func drainsOnExit(ev session.Exited) bool {
	return !noExitRecord(ev) || errors.Is(ev.ExitErr, holder.ErrUnattachable)
}

// lossOf returns how the exit ev of a session whose row was row before the exit is recorded. A host that reports no
// holder loses the session, with a reason that says so (see goneClass). A holder that cannot be attached is recorded as
// unattachableClass. Otherwise the holder ended with no exit record, which is a loss of the holder as its host reports
// it, whatever the host's reach: the session is lost.
func lossOf(row store.EngineRow, ev session.Exited) lossClass {
	switch {
	case errors.Is(ev.ExitErr, holder.ErrGone):
		return goneClass(row)
	case errors.Is(ev.ExitErr, holder.ErrUnattachable):
		return unattachableClass(row)
	}
	return lossClass{state: stateLost, reason: fmt.Sprintf("its holder ended with no exit record on %s", row.Host)}
}

// endsNotice reports whether a recorded event records a session working or stopped, which ends its pending notice as
// a pane's transition does. A failed exit records failed, which notifies instead, and a loss notifies its own state.
func endsNotice(event session.Event) bool {
	switch ev := event.(type) {
	case session.RequestCancelled:
		return true
	case session.Exited:
		if noExitRecord(ev) {
			return false
		}
		_, failed := exitFailure(ev)
		return !failed
	}
	return false
}

// waitPump waits until the pump of live has finished, or until ctx ends.
func (m *Manager) waitPump(ctx context.Context, live *liveSession) error {
	select {
	case <-live.done:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("wait for session %s pump: %w", live.id, ctx.Err())
	}
}

// recordStopped waits for the pump of live to finish, then records live stopped, with its unfinished text removed, each
// background task still running recorded stopped, and each prompt claude had not started recorded discarded, unless its
// exit already recorded them. Each extra op is recorded in the same write, after those discards. A stopped session's turn
// has ended, and a stopped process delivers no exit of its own. The stop tells the owner the session changed. It returns
// the error of the wait or of the write.
func (m *Manager) recordStopped(ctx context.Context, live *liveSession, extra ...store.EngineOp) error {
	if err := m.waitPump(ctx, live); err != nil {
		return err
	}
	if live.exited {
		return nil
	}
	stopped := stateStopped
	ops := append(live.rec.stoppedTasks(), store.EngineTextClear{ID: live.id}, store.EnginePromptsDiscard{ID: live.id})
	ops = append(ops, extra...)
	ops = append(ops, store.EngineSet{ID: live.id, Changes: store.EngineChanges{State: &stopped}},
		store.EngineUntrack{ID: live.id})
	err := m.writer.Commit(ctx, live.id, ops...)
	if err != nil {
		return fmt.Errorf("record session %s stopped: %w", live.id, err)
	}
	if !live.step {
		m.changed(ctx, live.id)
	}
	return nil
}

// recordClosed waits for the pump of live to finish, then records live as Close leaves it: interrupted with the reason
// when its turn was running or a task that runs a model held it working, since the stop ends that task, and otherwise
// in the state its turn gave it. Either way its unfinished text is removed, each background task still running is
// recorded stopped, and each prompt claude had not started is recorded discarded, except an owner message of a session
// that is not a step, which stays owed (see store.EngineUnstartedDiscard). An interruption notifies the owner. A
// session whose exit already recorded its state is left alone. Where Close only detaches the session (see detaches),
// nothing is recorded for it. It returns the error of the wait or of the write.
func (m *Manager) recordClosed(ctx context.Context, live *liveSession) error {
	if err := m.waitPump(ctx, live); err != nil {
		return err
	}
	if live.exited || m.detaches(live) {
		return nil
	}
	m.mu.Lock()
	turning := live.turning || live.held
	m.mu.Unlock()
	ops := append(
		live.rec.stoppedTasks(),
		store.EngineTextClear{ID: live.id},
		store.EngineUnstartedDiscard{ID: live.id},
	)
	if turning {
		interrupted := stateInterrupted
		reason := interruptedReason
		ops = append(ops, store.EngineSet{ID: live.id,
			Changes: store.EngineChanges{State: &interrupted, Reason: &reason}})
	}
	// Close stopped the holder, so the row is untracked as a stopped holder's is (see untrackStopped).
	ops = append(ops, store.EngineUntrack{ID: live.id})
	if err := m.writer.Commit(ctx, live.id, ops...); err != nil {
		return fmt.Errorf("record session %s closed: %w", live.id, err)
	}
	if turning && !live.step {
		m.notify(ctx, live.id, live.dir, stateInterrupted, interruptedReason)
	}
	return nil
}

// abandon stops a session whose first prompt could not be sent, and records it failed with the reason. It returns
// only an error that recording the failure hit.
func (m *Manager) abandon(ctx context.Context, live *liveSession, cause error) error {
	stopErr := live.sess.Stop()
	if err := m.waitPump(ctx, live); err != nil {
		return errors.Join(cause, stopErr, err)
	}
	if live.exited {
		return nil
	}
	return m.recordFailed(ctx, live.id, live.dir, errors.Join(cause, stopErr))
}

// recordFailed writes the failed state of session id in dir with the reason err, and ops in the same write, then notifies
// the owner of it. It returns only an error that the write hit, and then notifies nothing.
func (m *Manager) recordFailed(ctx context.Context, id, dir string, err error, ops ...store.EngineOp) error {
	if writeErr := m.writeFailed(ctx, id, err, ops...); writeErr != nil {
		return writeErr
	}
	m.notify(ctx, id, dir, stateFailed, err.Error())
	return nil
}

// writeFailed writes the failed state of session id with the reason err, after ops in the same write. It sends no notice. It
// returns only an error that the write hit.
func (m *Manager) writeFailed(ctx context.Context, id string, err error, ops ...store.EngineOp) error {
	failed := stateFailed
	reason := err.Error()
	set := store.EngineSet{ID: id, Changes: store.EngineChanges{State: &failed, Reason: &reason}}
	if writeErr := m.writer.Commit(ctx, id, append(ops, set)...); writeErr != nil {
		return fmt.Errorf("record session %s failed: %w", id, writeErr)
	}
	return nil
}
