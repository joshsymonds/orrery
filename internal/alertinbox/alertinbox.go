package alertinbox

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/joshsymonds/vada/internal/clientinbox"
	"github.com/joshsymonds/vada/internal/notice"
	"github.com/joshsymonds/vada/internal/push"
	"github.com/joshsymonds/vada/internal/store"
)

// AckWait is how long a push waits for a foreground device's delivered ack.
const AckWait = 10 * time.Second

// RetryFirst is how long a publish the relay did not accept waits before its first retry. Each later retry waits twice
// as long as the one before, up to RetryMax.
const RetryFirst = 5 * time.Second

// RetryMax is the longest a publish the relay did not accept waits between two retries. There is no limit on the tries.
const RetryMax = 5 * time.Minute

// MintID returns a new alert id: 'n-' and 32 lowercase hex digits from crypto/rand.
func MintID() string {
	var b [16]byte
	// crypto/rand.Read never returns an error: it crashes the program rather than fail.
	_, _ = rand.Read(b[:])
	return "n-" + hex.EncodeToString(b[:])
}

// SeenTarget restricts a pane report to the Vada session that made the notice.
// An unguarded report matches every alert of Key, including legacy alerts.
type SeenTarget struct {
	Key     notice.Key
	paneTag string
}

// PaneTarget keeps the session out of the public alert ID. The tag stays with
// both the pending row and the open alert after the router drops that row.
func PaneTarget(key notice.Key, session string) SeenTarget {
	target := SeenTarget{Key: key}
	if session != "" {
		sum := sha256.Sum256([]byte(session))
		target.paneTag = "pane-" + hex.EncodeToString(sum[:])
	}
	return target
}

// LivePaneTarget binds a notice to one live occupant and one activity.
// Keep its namespace disjoint from durable sessions, even for identical IDs.
func LivePaneTarget(key notice.Key, session string, changed int64) SeenTarget {
	sum := sha256.Sum256([]byte(session + "\x00" + strconv.FormatInt(changed, 10)))
	return SeenTarget{Key: key, paneTag: "pane-live-" + hex.EncodeToString(sum[:])}
}

// Covers compares a matched notice with its read. Live targets already match
// the exact node activity, which can predate the controller's recording time.
func (t SeenTarget) Covers(seen, recorded int64) bool {
	return seen >= recorded || strings.HasPrefix(t.paneTag, "pane-live-")
}

// MintID binds a new alert to this target.
func (t SeenTarget) MintID() string {
	if t.paneTag == "" {
		return MintID()
	}
	return t.paneTag + "." + MintID()
}

// AlertTarget recovers the guard of a stored pane alert. Other IDs have no guard.
func AlertTarget(key notice.Key, id string) SeenTarget {
	target := SeenTarget{Key: key}
	if tag, _, ok := strings.Cut(id, "."); ok && key.Pane != "" && strings.HasPrefix(tag, "pane-") {
		target.paneTag = tag
	}
	return target
}

// Matches checks the alert ID after the caller has matched the notice key.
func (t SeenTarget) Matches(id string) bool {
	return t.paneTag == "" || t == AlertTarget(t.Key, id)
}

const eventPrefix = "event-"

// MintEventID gives a session event its own identity across pending rows and settled alerts.
func MintEventID() string {
	return eventPrefix + MintID()
}

// SupersessionKey groups notices that replace each other. A session event survives
// later state changes and replies. Keep its session key for viewing, pushes and Seen.
func SupersessionKey(key notice.Key, id string) notice.Key {
	if key.Session != "" && strings.HasPrefix(id, eventPrefix) {
		return notice.Key{Alert: id}
	}
	return key
}

// Alert is one alert of the owner's inbox, made from a notice the router sends. ID is the alert's id and Key the
// notice's key. State, Title, Body and Quiet are the notice's content. Push builds the push that tells the phone of the
// alert. Told is set when the owner already heard of it by another route: it is recorded and shown, and never pushed.
type Alert struct {
	ID    string
	Key   notice.Key
	State string
	Title string
	Body  string
	Quiet bool
	Told  bool
	Push  func(context.Context) (push.Notification, error)
}

// Store keeps the alerts, their acks by device, their pushes and the notice history. *store.Store satisfies it.
type Store interface {
	// RecordAlert records the alert as new and reports whether it did.
	RecordAlert(ctx context.Context, row store.AlertRow) (recorded bool, err error)
	// Alert returns the alert with id, and store.ErrNoAlert when none has that id.
	Alert(ctx context.Context, id string) (store.AlertRow, error)
	// OpenAlerts returns the alerts not yet cleared.
	OpenAlerts(ctx context.Context) ([]store.AlertRow, error)
	// ClearAlert clears the alert with id at at for reason, and reports whether it changed an open alert.
	ClearAlert(ctx context.Context, id string, at int64, reason string) (cleared bool, err error)
	// AckAlert records a device's ack of an alert and reports whether it changed the stored ack.
	AckAlert(ctx context.Context, row store.AlertAckRow) (changed bool, err error)
	// AlertAcks returns the acks of the alert with id, one per device.
	AlertAcks(ctx context.Context, alert string) ([]store.AlertAckRow, error)
	// RecordAlertPush records a push of an alert to an endpoint and reports whether it recorded a new push.
	RecordAlertPush(ctx context.Context, row store.AlertPushRow) (recorded bool, err error)
	// AcceptAlertPush records that the endpoint accepted the push of alert to device at at.
	AcceptAlertPush(ctx context.Context, alert, device, endpoint string, at int64) error
	// AlertPushes returns the pushes of the alert with id.
	AlertPushes(ctx context.Context, alert string) ([]store.AlertPushRow, error)
	// UnacceptedAlertPushes returns the pushes no endpoint has accepted yet.
	UnacceptedAlertPushes(ctx context.Context) ([]store.AlertPushRow, error)
}

// Relay sends pushes and clears to the push endpoints of the owner's subscriptions.
type Relay interface {
	// Subscriptions returns the push subscriptions of the owner's devices.
	Subscriptions() ([]push.Subscription, error)
	// PublishTo sends note to sub's endpoint.
	PublishTo(ctx context.Context, sub push.Subscription, note push.Notification) error
	// PublishClearTo sends the clear c to sub's endpoint.
	PublishClearTo(ctx context.Context, sub push.Subscription, c push.Clear) error
}

// Config is what an Inbox is built from. Host is the controller's host name, used for push keys without a host.
// Registry, Queue and Users are the client inbox's devices, queue and users. Store and Relay are where the alerts are
// kept and the pushes are sent. Now and After are the clock and the timers, and Logger logs what the inbox does.
type Config struct {
	Host     string
	Registry clientinbox.Registry
	Queue    clientinbox.Queue
	Users    clientinbox.Users
	Store    Store
	Relay    Relay
	Now      func() time.Time
	After    func(d time.Duration, f func()) (stop func() bool)
	Logger   *slog.Logger
}

// Inbox is the owner's alert inbox. It is the client inbox's Items, and its List and AckAlerts parts.
type Inbox struct {
	cfg          Config
	stopAcks     func()
	stopRegistry func()

	// mu guards what follows. loops holds each push's retry loop, with the stop of its armed try, or nil while an
	// attempt runs. holds holds each alert whose push waits for foreground acks. inflight counts the attempts running,
	// and idle is signaled when none is left. closed is set by Close.
	mu       sync.Mutex
	idle     *sync.Cond
	loops    map[pushKey]func() bool
	holds    map[string]*hold
	inflight int
	closed   bool
}

var (
	_ Store                 = (*store.Store)(nil)
	_ clientinbox.Items     = (*Inbox)(nil)
	_ clientinbox.ListPart  = (*Inbox)(nil).List
	_ clientinbox.AckAlerts = (*Inbox)(nil).AckAlerts
)

// New returns an Inbox built from cfg. It listens for nothing until Start.
func New(cfg Config) *Inbox {
	in := &Inbox{cfg: cfg, loops: map[pushKey]func() bool{}, holds: map[string]*hold{}}
	in.idle = sync.NewCond(&in.mu)
	return in
}

// Start listens for acks and registry changes, and resumes the pushes and clears left unfinished by an earlier run. A
// cancelled ctx does not fail it: the resume reads are not cancelled, as the store work of serve's other start steps
// is not.
func (in *Inbox) Start(ctx context.Context) error {
	in.stopAcks = in.listenAcks(ctx)
	in.stopRegistry = in.listenRegistry(ctx)
	return in.resume(ctx)
}

// Close stops the listeners and the timers, and ends every push loop: none publishes again. A push not yet accepted is
// left unaccepted, so a later Start retries it.
func (in *Inbox) Close() {
	if in.stopAcks != nil {
		in.stopAcks()
	}
	if in.stopRegistry != nil {
		in.stopRegistry()
	}
	in.mu.Lock()
	defer in.mu.Unlock()
	in.closed = true
	for key, stop := range in.loops {
		if stop != nil {
			stop()
		}
		delete(in.loops, key)
	}
	for id, h := range in.holds {
		if h.stop != nil {
			h.stop()
		}
		delete(in.holds, id)
	}
}

// Wait returns once the publish attempts in flight have finished. Its retries are not waited for: a retry armed after a
// refusal runs when its time comes. It is a test seam.
func (in *Inbox) Wait() {
	in.mu.Lock()
	defer in.mu.Unlock()
	for in.inflight > 0 {
		in.idle.Wait()
	}
}
