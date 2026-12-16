// Package fleetctl is the controller's side of the fleet protocol: it keeps each host's last report and its inbox, and
// answers the Fleet and Hosts RPCs that enginehost serves for them.
package fleetctl

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/node"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
)

// ProtocolVersion is the version of the fleet protocol this build speaks. A host reports it in its Heartbeat, and the
// controller reports it in each HostRecord. It is protocol.FleetProtocolVersion.
const ProtocolVersion = protocol.FleetProtocolVersion

// HeartbeatInterval is how often a host reports its heartbeat to the controller.
const HeartbeatInterval = 10 * time.Second

// OfflineAfter is how long a host may go unheard before the controller counts it as offline.
const OfflineAfter = 60 * time.Second

// WaitingAfter is how long a host may hold an untaken inbox item before it is shown as waiting on its inbox.
const WaitingAfter = 60 * time.Second

// Online reports whether a host heard at heard is online at now: it has been heard, and not longer than OfflineAfter
// before now.
func Online(heard, now time.Time) bool {
	return !heard.IsZero() && now.Sub(heard) <= OfflineAfter
}

// Config is what a Keeper works with. Store holds the host reports and inboxes. Hosts names the remote hosts that
// hosts.toml lists, so Hosts answers each of them even when it has never heard from it. Now is the clock, and
// Transitions receives each pane event a host reports a transition in, keyed by the host. Undelivered receives each
// send whose landing failed after its caller was answered queued: the host, the Work and the Result the host gave it.
// A nil Undelivered calls nothing. Owned receives each Result that settles a Work a drive owns, when no caller in this
// process waits on the Work: the host, the Owner the Work was queued under, and the Work and the Result the host gave
// it. A nil Owned calls nothing. PaneResult receives each Result that settles a pane message's Work, which SendMessage
// queued: the host, the item's id and the Result the host gave it, whether the controller that queued it is still running
// or has restarted since. A nil PaneResult calls nothing. StartAwait receives each await the Keeper refuses under the
// start context (see internal/startctx): the host and the kind of the Work it would have waited on, once per refusal. A
// nil StartAwait calls nothing. After is the timer of CallTimeout, and a nil After is time.After. Logger receives what
// the Keeper logs.
type Config struct {
	Store       *store.Store
	Hosts       []string
	Now         func() time.Time
	Transitions func(host string, event node.PaneEvent)
	Undelivered func(host string, work *fleetv1.Work, result *fleetv1.Result)
	Owned       func(host string, owner Owner, work *fleetv1.Work, result *fleetv1.Result)
	PaneResult  func(host string, id int64, result *fleetv1.Result)
	StartAwait  func(host, kind string)
	After       func(time.Duration) <-chan time.Time
	Logger      *slog.Logger
}

// Keeper is the controller's record of its hosts: each host's last report, and each host's inbox of work the controller
// queued for it. Its methods answer the Fleet RPCs a host calls and the Hosts RPCs the controller's clients call.
type Keeper struct {
	cfg Config
	// mu guards takes, the open Take of each host, and waiters, the caller waiting on each item of an inbox by the item's store
	// id, for host work and pane work alike. It is held across the store writes that queue, settle, claim and cancel items, so
	// an item's waiter is in place before any Take can send the item, and a Take's decision to send an item and a cancel of
	// it cannot both happen. It also guards the behind state of each open Take, and readies, the channel that Ready returns
	// for each host until that channel closes. A cursor write is not made under mu (see cursorMu).
	mu sync.Mutex
	// OpenTake reads takes under takesMu alone. Writers hold mu and take takesMu only for the map change,
	// so checking membership never waits for inbox I/O. Only mu guards the contents of a take.
	takesMu sync.RWMutex
	takes   map[string]*take
	waiters map[int64]*waiter
	readies map[string]chan struct{}
	// feedsMu guards feeds and waits. It is taken after mu when both are held, and push takes it alone, so an Output push never
	// waits on mu or on a store write. A feed in feeds has not been finished or closed, since each of those removes it under
	// feedsMu first.
	feedsMu sync.Mutex
	// feeds is the feed that Feed registered for each follow, by host and follow id. A push of a follow with no feed is held.
	feeds map[feedKey]*followFeed
	// waits is the attach wait that each follow's node reported, by host and follow id, whether or not a feed is registered
	// for the follow (see followWait). It is guarded by feedsMu, as feeds is, so a push that records a report waits on no mu.
	waits map[feedKey]*followWait
	// cursorMu orders the cursor writes: each Cursor holds it across its store write, so the cursors reach the store in the order
	// their Cursor calls took it, as they did when mu served them. It is not held with mu, so a cursor write waits for no Take
	// pass, claim or settle, and no push waits for it.
	cursorMu sync.Mutex
	// queueMu serializes QueueUpdate's check for an unsettled update with its queueing, so two calls for one target
	// cannot both queue it.
	queueMu sync.Mutex
	// settleMu guards settleQueue, the Results waiting to be settled in arrival order, and settling, which is set while a
	// write of them runs or is handed on to the next. See settleQueued.
	settleMu    sync.Mutex
	settleQueue []*settleReq
	settling    bool
	// reports serializes the reports a host sends, so a pane report that reads a host's stored heartbeat is not
	// overwritten by a heartbeat stored meanwhile.
	reports sync.Mutex
	// Only full heartbeats refresh feature claims. Guarded by reports.
	featureReceipts map[string]time.Time
	// reachMu guards watches, the reach of each host: when it was last heard, the channel of its next change, and its
	// offline timer.
	reachMu sync.Mutex
	watches map[string]*reachWatch
	// readyMu guards readyHooks, the hooks OnReady adds in registration order. OnReady replaces the slice rather than writing
	// into its elements, so a caller that took it under readyMu calls the hooks it took.
	readyMu    sync.Mutex
	readyHooks []func(host string)
	// queuedHook is the hook OnQueued sets, nil when none is set.
	queuedHook atomic.Pointer[func(host string, id int64)]
}

// OnReady adds fn as a hook that the Keeper calls with a host when the host becomes ready to take work: each time a Take
// of the host opens while the host is not behind, once the Take is registered, and each time a heartbeat moves the protocol
// of a host with an open Take to match ProtocolVersion. A caller goes back to the work it left for a host that could take
// none. Each hook is called in the order it was added. A nil fn clears every hook. It is safe to call while Takes run.
func (k *Keeper) OnReady(fn func(host string)) {
	k.readyMu.Lock()
	defer k.readyMu.Unlock()
	if fn == nil {
		k.readyHooks = nil
		return
	}
	k.readyHooks = append(slices.Clip(k.readyHooks), fn)
}

// callReady calls each hook OnReady added, in order, with host. The caller holds no lock.
func (k *Keeper) callReady(host string) {
	k.readyMu.Lock()
	hooks := k.readyHooks
	k.readyMu.Unlock()
	for _, fn := range hooks {
		fn(host)
	}
}

// OnQueued sets fn as the hook that the Keeper calls with the host and the store id of each item it queues in a host's inbox:
// once for each item, after the store write that queues the item has returned without error. Some queue paths hold the
// Keeper's lock across their store write, so fn must return at once and must not call the Keeper. A nil fn clears the hook.
// It is safe to call while the Keeper runs.
func (k *Keeper) OnQueued(fn func(host string, id int64)) {
	if fn == nil {
		k.queuedHook.Store(nil)
		return
	}
	k.queuedHook.Store(&fn)
}

// callQueued calls the hook OnQueued sets, if any, with host and the id of the item it queued. The caller may hold the
// Keeper's lock, which the hook does not take.
func (k *Keeper) callQueued(host string, id int64) {
	if fn := k.queuedHook.Load(); fn != nil {
		(*fn)(host, id)
	}
}

// New returns a Keeper that works over cfg. A nil cfg.Logger discards what the Keeper logs, and a nil cfg.After is
// time.After. The hosts that cfg.Store holds a heartbeat of start as heard at the time of that heartbeat.
func New(cfg Config) *Keeper {
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.DiscardHandler)
	}
	if cfg.After == nil {
		cfg.After = time.After
	}
	keeper := &Keeper{
		cfg:             cfg,
		takes:           make(map[string]*take),
		waiters:         make(map[int64]*waiter),
		readies:         make(map[string]chan struct{}),
		feeds:           make(map[feedKey]*followFeed),
		waits:           make(map[feedKey]*followWait),
		watches:         make(map[string]*reachWatch),
		featureReceipts: make(map[string]time.Time),
	}
	keeper.seedHeard()
	return keeper
}

// Hosts returns a record for each of Config.Hosts, heard or not, and for each other host with a stored report or an
// unsettled inbox item, in host order. Each record carries the state the host last reported and its unsettled
// UpdateOrrery items. A host that has never reported has heard 0 and no build or protocol.
func (k *Keeper) Hosts(ctx context.Context) ([]*fleetv1.HostRecord, error) {
	states, err := k.cfg.Store.HostStates(ctx)
	if err != nil {
		return nil, fmt.Errorf("list hosts: %w", err)
	}
	byName := make(map[string]store.HostState, len(states))
	names := slices.Clone(k.cfg.Hosts)
	for _, state := range states {
		byName[state.Host] = state
		names = append(names, state.Host)
	}
	slices.Sort(names)
	names = slices.Compact(names)
	records := make([]*fleetv1.HostRecord, 0, len(names))
	for _, name := range names {
		state, ok := byName[name]
		if !ok {
			state = store.HostState{Host: name}
		}
		record, recordErr := hostRecordOf(state)
		if recordErr != nil {
			return nil, recordErr
		}
		records = append(records, record)
	}
	return records, nil
}
