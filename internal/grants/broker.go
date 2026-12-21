package grants

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/clock"
	"github.com/joshsymonds/orrery/internal/fleet"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/pools"
	"github.com/joshsymonds/orrery/internal/startctx"
	"github.com/joshsymonds/orrery/internal/store"
)

// ErrRefused reports that a request names a pool this broker cannot grant: a pool on a host the request may not use, a
// pool defined differently from the pool of that host and name in use, or a pool with a member that another pool of its
// host in use holds.
var ErrRefused = errors.New("request refused")

// ErrNoFit reports a request that no machine it may run on could fit even when idle: some resource it requires exceeds
// what every such machine provides in total (see Plan). The request is refused at its grant. Its error wraps ErrRefused
// as well, and names what the request requires and what each machine provides.
var ErrNoFit = errors.New("no machine fits the request")

// ErrBadNeed reports a request with no needs, a need the request's pools cannot meet, or a need for a pool the request
// does not define.
var ErrBadNeed = errors.New("bad need")

// ErrNoGrant reports a request that names a grant to reclaim, which this broker does not hold.
var ErrNoGrant = errors.New("no such grant")

// ErrClosed reports that the broker closed before the call finished.
var ErrClosed = errors.New("broker closed")

// ErrNotHeld reports a Free of a member that no hold keeps.
var ErrNotHeld = errors.New("member not held")

// ErrBadMember reports a member name outside the member name pattern.
var ErrBadMember = errors.New("bad member name")

// ErrBadHost reports a hold on a member of a host whose pools this broker never grants: neither its own host nor one
// Config.Hosts names.
var ErrBadHost = errors.New("bad host")

// memberNamePattern is the form of a member name, the same pattern internal/pools checks in pool files.
var memberNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// HostProcesses is the processes of one host other than the broker's own: whether a process lives under the start time
// its grant recorded, and whether a holder directory lives there. A *fleethost.Host is one.
type HostProcesses interface {
	// ProcessAlive reports whether the process with pid lives under the start time start. A start of 0 is a start time
	// the broker could not read, and asks only whether pid lives.
	ProcessAlive(ctx context.Context, pid int, start int64) (bool, error)
	// HolderAlive reports whether the holder directory dir lives.
	HolderAlive(ctx context.Context, dir string) (bool, error)
}

// Config is what a Broker runs with. Host is the host a pool must name to be granted here. Store keeps the live grants.
// Environ is the environment each member command runs in, plus ORRERY_POOL and ORRERY_MEMBER. Now stamps grants, and
// nil means time.Now. Logger receives the broker's warnings, and nil discards them. Alive reports whether the process
// with a pid lives under the start time its grant recorded, for the clients of kept grants, and nil means processAlive.
// HolderAlive reports whether the holder directory dir lives, for the holders of kept grants, and nil means no holder
// lives. WatchClient watches the client of a detached grant or a requeued request, a process with pid that started at
// start: exited closes once that process is gone, and stop ends the watch. WatchHolder watches the holder directory dir
// the same way. A nil WatchClient or WatchHolder means the process or holder is watched through the OS. AfterFunc arms
// the retry of store writes the store refused and the status deadline of each member a request waits on, to run its
// function after the given delay, and nil means Clock's AfterFunc. Its stop ends an armed timer, as time.Timer.Stop does.
// Clock is the clock the broker reads its intervals from: the retry of each default exit watch, and the timers the
// broker arms through AfterFunc when AfterFunc is nil. nil means clock.System{}.
// Expect reports what the command argv of a request of kind from project, for task of epic, is expected to cost and
// the machine it is judged on, and nil means the broker asks for no expectation. The broker reads it as a request
// queues, again for each waiting request of a command when a run of that command is recorded (see CommandRecorded), and
// for a restored grant once its reclaim names its request. Sample reads the state of host, which the broker reads for
// each host a request with a Kind waits on or a settling run is on; nil means the broker reads no host state, and then
// it admits by the pool rules alone.
// Hosts holds the hosts other than Host whose pools and processes the broker follows, by host name: a request from one of
// them may use the pools that name it, and a grant of one of them follows its processes (see lastsOf). Wake
// is called with each warden wake, outside the broker's lock, and nil means there is no warden. Normal reads the normal
// run time of a NormalQuery: the median run time of its past runs and how many runs that median is read from. A nil
// Normal watches no run for exceeding its exceptional points. StallPoint is read with the project, argv and workspace of
// each request with a Kind: the largest longest stall among the newest passing runs of its command that recorded one, and
// how many runs that is (see Expectation.StallPointUsec). A nil StallPoint gives no point.
type Config struct {
	// MemberAdmission requires a Warden ruling for new requests from registered remote hosts.
	MemberAdmission bool
	Rulings         *RulingConfig // nil preserves the unselected broker
	Host            string
	Hosts           map[string]HostProcesses
	Store           *store.Store
	Environ         []string
	Now             func() time.Time
	Logger          *slog.Logger
	Alive           func(pid int, start int64) bool
	HolderAlive     func(dir string) bool
	WatchClient     func(pid int, start int64) (exited <-chan struct{}, stop func())
	WatchHolder     func(dir string) (exited <-chan struct{}, stop func())
	AfterFunc       func(d time.Duration, f func()) (stop func() bool)
	Clock           clock.Clock
	Expect          func(ctx context.Context, project, epic, task string, kind Kind, argv []string) (Expectation, error)
	Sample          func(ctx context.Context, host string) (HostState, error)
	Remote          RemoteSignals
	Wake            func(WardenWake)
	Normal          func(ctx context.Context, q NormalQuery) (median time.Duration, runs int, err error)

	StallPoint func(
		ctx context.Context, project string, argv []string, workspace string,
	) (point time.Duration, runs int, err error)
}

// storeRetry is how long the broker waits before it settles again after the store refused a write.
const storeRetry = 5 * time.Second

// statusDeadline is how long a member's state stands before the broker runs its status again, while a request waits on
// the member's pool.
const statusDeadline = 60 * time.Second

// sampleInterval is the interval between polls while a destination is in demand.
const sampleInterval = 5 * time.Second

// holdScopePrefix starts the unit name of the scope a holder's run lives in. holder.scopeUnit names it with the base name
// of the holder directory after the prefix.
const holdScopePrefix = "orrery-hold-"

// Request asks for members of pools for Project. Pools holds the pool definitions the client's merged files give,
// and every needed pool must be among them. A need names its pool by name alone: it is the pool of that name in Pools,
// on the host that definition names, and the broker sets each need's Host so. ClientPID is the process the grant lasts with. Holder is the absolute
// holder directory the grant also lasts with, stored with the grant, and empty when the grant names none. GrantID
// names a grant to reclaim. Command is the argv of the command the grant is for, stored with the grant. Host is the host
// the request's processes run on, stored with the grant, and empty or the broker's own host for a local request. A
// request from another host may use the pools that name that host, and its grant follows that host's processes.
// ClientHost is the orrery name of the host the client process runs on, empty for the broker's own host, and the grant
// states it as its place: a client on another host is asked of that host's processes, and one on the broker's own host
// is read on this machine, whatever Host names (see clientRemote). Kind is
// what the request runs for, and empty for a request orreryd did not launch. Epic is the epic the request runs for, and
// Ref is its unit: a capture id, a step id or a node check id. Epic and Ref are empty for a request orreryd did not
// launch. Task is the label T<n> of the task the request's epic gives the run, empty when none. Repository is the
// absolute path of the repository the run belongs to on its host, and Workspace is the directory the run runs in.
// Limit is the time limit the run was given, zero for none. Routes lists the places the request may run, in the order
// the request names them, and is empty for a request with no places to choose from. Starting is what the request needs
// free on a machine to start there: it sizes the request until a run of its command is measured (see startingOf).
type Request struct {
	Writer     store.CommandWriter `json:"-"`
	Related    [][]string          `json:"-"`
	RemoteOnly bool
	SignalID   string                   `json:"signalId,omitempty"`
	Prior      []*fleetv1.FleetFeedback `json:"prior,omitempty"`
	Submitted  *fleetv1.FleetDimensions `json:"submitted,omitempty"`
	Provenance *fleetv1.FleetProvenance `json:"provenance,omitempty"`
	Fleet      *Occurrence              `json:"-"`
	Project    string
	Pools      []pools.Pool
	Needs      []Need
	ClientPID  int
	Holder     string
	GrantID    string
	Command    []string
	Host       string
	ClientHost string
	Kind       Kind
	Epic       string
	Ref        string
	Task       string
	Repository string
	Workspace  string
	Limit      time.Duration
	Routes     []Route
	Starting   Requirement
}

// Grant holds Members until the Acquire that granted it returns. Expected is what the request's command was expected to
// cost when the request was granted, and it is unmeasured when there was no expectation. QueuedAt is the request's arrival
// in the queue and GrantedAt is the time of the grant, so a caller can tell how long the request waited. Placed is the
// candidate the grant runs on, zero when the request has no routes.
type Grant struct {
	releasedHost string
	Fleet        *Reservation `json:"-"`
	Provenance   *fleetv1.FleetProvenance
	ID           string
	Members      []Member
	Expected     Expectation
	QueuedAt     time.Time
	GrantedAt    time.Time
	Placed       Candidate
}

// Event is one message of an Acquire. Position is the request's place in the queue, counted from 1, and it is sent
// when the request queues. Grant is sent once the grant is stored and its members are held. Stop names the granted
// members a hold keeps, and is sent once to a grant that a hold stops. Ruled is the ruling that stops the grant, and is
// sent once to the call of a grant that a ruling stops.
type Event struct {
	Position int
	Grant    *Grant
	Stop     []Member
	Ruled    *RunStop
}

// Broker grants members of pools to requests. It owns the pools in use, the state of each member, the queue of waiting
// requests, and the grants. A pool is in use while a request queues for it, a grant holds one of its members, or a
// member command runs for it. Pools are kept per host: a pool is named by the host its definition names and its name,
// so the pools of two hosts are two pools, each with its own members, grants, holds, states and waiters, even when they
// share a name and member names.
type Broker struct {
	series          map[string]*commandSeries // One in-memory Warden ruling per active writer.
	memberAdmission bool
	memberOfferSeq  uint64 // order of outstanding Warden offers, independent of resource queue order
	rulings         *RulingConfig
	ruledReady      bool
	host            string
	hosts           map[string]HostProcesses
	store           *store.Store
	environ         []string
	now             func() time.Time
	logger          *slog.Logger
	alive           func(pid int, start int64) bool
	// holderAlive reports whether a grant's holder directory lives, and is never nil.
	holderAlive func(dir string) bool
	// watchClient and watchHolder start the exit watches of detached grants and requeued requests, and are never nil.
	watchClient func(pid int, start int64) (exited <-chan struct{}, stop func())
	watchHolder func(dir string) (exited <-chan struct{}, stop func())
	// afterFunc arms the retry of refused store writes and the status deadlines, and is never nil.
	afterFunc func(d time.Duration, f func()) (stop func() bool)
	// clock is the clock the broker reads its intervals from, and is never nil (see Config.Clock).
	clock clock.Clock
	// expect reads the expectation of a request, and nil means no request has one (see expectLocked).
	expect func(ctx context.Context, project, epic, task string, kind Kind, argv []string) (Expectation, error)
	// sampleHost reads the state of a host, and nil means the broker reads no host state (see admitKind).
	sampleHost func(ctx context.Context, host string) (HostState, error)
	// normal reads the normal run time of a run, and nil means no run is watched (see exceptional.go).
	normal func(ctx context.Context, q NormalQuery) (median time.Duration, runs int, err error)
	// stallPoint reads the stall point of a request's command, and nil means no request has one (see readExpectation).
	stallPoint func(
		ctx context.Context, project string, argv []string, workspace string,
	) (point time.Duration, runs int, err error)

	// commands counts the member commands, host samples and warden wakes in flight, which Close waits for.
	commands sync.WaitGroup
	// done is closed by Close.
	done chan struct{}

	mu sync.Mutex
	// closed is set by Close, after which the broker grants nothing.
	closed bool
	// seq numbers queued requests and member commands.
	seq uint64
	// pools holds the pools in use, by host and name.
	pools map[poolKey]*poolUse
	// waiting holds the queued requests in arrival order.
	waiting []*waiter
	// attached holds the grants a call holds, by grant id, so a hold can stop one and a reclaim can find one.
	attached map[string]*waiter
	// detached holds the grants Restore kept, by grant id. Each holds its members while it waits for its client to
	// reclaim it, and is in no queue.
	detached map[string]*waiter
	// ending holds the grants that have ended but whose rows the store has yet to remove, by grant id. Each keeps its
	// members granted until a settle removes its row (see endPendingLocked), so a member is free only once no grant row
	// names it.
	ending map[string]*Grant
	// holds holds the owner holds by host and member name, each with the time it was placed. A held member is never
	// reserved or granted, in whichever pool of its host in use it belongs to, and a hold on a member of no pool in use
	// applies once that pool comes into use. A hold leaves the member of its name on another host alone.
	holds map[memberKey]time.Time
	// retryArmed is set while the retry of refused store writes is armed, and retryStop stops that retry.
	retryArmed bool
	retryStop  func() bool
	// cancels holds the cancel of each member command in flight, by command id.
	cancels map[uint64]context.CancelFunc
	// samples holds the latest sample of each host, by host name, whether its state was read or not. sampling holds the
	// hosts a sample is in flight for.
	samples map[string]hostSample
	// Extra polls feed presentation only, not admission or wake decisions.
	telemetry map[string]hostSample
	remote    RemoteSignals
	stopReads map[string]context.CancelFunc
	sampling  map[string]uint64 // Start order distinguishes reads even at the same clock tick.
	sampleSeq uint64
	// sampleTimer is the armed sample of the host states, nil when none is armed.
	sampleTimer *sampleArm
	// machines holds the size of each machine the store's fleet_machines keeps, as Restore and CommandRecorded last read
	// them. Plan judges a sized request by them on a machine no node agent reads, such as a gate box.
	machines []MachineSize
	// ended, when set, runs under mu after each member command or host sample ends and the broker settles. Production
	// leaves it nil; the tests set it to wait for a command or a sample to end.
	ended func()
	// wake is called with each warden wake, outside mu, and nil means there is no warden (see wardenwake.go).
	wake func(WardenWake)
	// warden holds the facts the warden is woken for, and the timers armed for them (see wardenwake.go).
	warden wardenState
	// fleet holds the classes and the instances the fleet board shows (see fleet.go).
	fleet fleetState
	// fleetWake holds the function the fleet wakes are delivered to, and the state each fleet fact fires by (see
	// fleetwake.go).
	fleetWake fleetWakeState
	looks     fleetLooks
}

// sampleArm is one armed sample of the host states. stop ends it, as the stop of the timer it was armed on does.
type sampleArm struct {
	stop func() bool
}

// hostSample is one sample of a host: when it was taken, when it began, and either the state it read, when read is
// true, or why the state could not be read. A sample that failed ends a run of failed samples of its host: unreadSince
// is when the first sample of that run was taken, which is its own time when the sample before it read or there was
// none, and unreadBefore is when the failed sample just before it was taken, zero when it is the first of its run (see
// unreadWaitsLocked).
// gateSliceCPUPercent is the gate slice's CPU share over the interval from the host's sample before this one (see
// gateSliceCPUPercent).
type hostSample struct {
	at                  time.Time
	began               time.Time
	read                bool
	state               HostState
	unread              string
	unreadSince         time.Time
	unreadBefore        time.Time
	gateSliceCPUPercent float64
}

// keyOf returns the key of the pool def defines: its host and its name.
func keyOf(def pools.Pool) poolKey {
	return poolKey{host: def.Host, name: def.Name}
}

// poolOf returns the key of the pool m belongs to.
func (m Member) poolOf() poolKey {
	return poolKey{host: m.Host, name: m.Pool}
}

// poolOf returns the key of the pool n asks members of.
func (n Need) poolOf() poolKey {
	return poolKey{host: n.Host, name: n.Pool}
}

// memberKey names a member of a host: the host of its pool, and its name. Owner holds are kept by it.
type memberKey struct {
	host string
	name string
}

// poolUse is a pool in use: its definition, its members by name, and how many member commands run for it.
type poolUse struct {
	def     pools.Pool
	members map[string]*memberRec
	running int
}

// held reports whether a grant holds a member of the pool.
func (u *poolUse) held() bool {
	for _, mr := range u.members {
		if mr.grant != "" {
			return true
		}
	}
	return false
}

// memberRec is a member as the broker records it: its state, the grant holding it (empty when free), whether a
// member command runs for it, and its armed status deadline, nil when none is armed.
type memberRec struct {
	name     string
	state    MemberState
	grant    string
	project  string
	busy     bool
	deadline *deadlineArm
}

// deadlineArm is one armed status deadline of a member. stop ends it, as the stop of the timer it was armed on does.
type deadlineArm struct {
	stop func() bool
}

// waiter is a request in the queue or a grant. decided is closed when the request is granted or fails; then grant or
// err is set, and it is read only after decided closes. seq is the arrival order, and id is seq as text.
//
// A grant that a hold stops has stopping set, and its call sends the members in stopMembers when stop closes. A grant
// that a ruling stops has stopping set and ruling set, and its call sends the ruling as Event.Ruled instead. Once that
// call ends, requeued closes, and a grant whose stop reruns it returns its request to the queue with unattached set and
// req.GrantID naming the grant it was granted under, until its client reclaims it.
type waiter struct {
	series       *commandSeries
	seriesSample uint64 // Earliest acceptable sample sequence, zero once read.
	review       memberReview
	stopClaim    *fleet.AttemptClaim // this stream won the durable process-stop fence
	withdrawn    <-chan struct{}     // ruled stream cancellation, including during probes
	id           string
	seq          uint64
	req          Request
	poolsJSON    string
	// expected is what the request's command is expected to cost and the machine it is judged on: read as it queues
	// (see expectLocked), read again while it waits each time a run of its command is recorded (see CommandRecorded),
	// and kept as it was at the grant from then on. A restored grant's is the one its row stored, unless the row stored
	// no kind (see kindUnstored).
	expected Expectation
	// kindUnstored is set on a restored grant whose row stored no kind, a grant granted before kinds were kept. Its
	// reclaim gives it the kind and the expectation its request names (see adoptLocked).
	kindUnstored bool
	// placed is the candidate the grant runs on, zero when the request was granted with no candidates. A granted run
	// counts on its machine (see countedOnLocked). The store keeps no place, so a grant Restore kept has none.
	placed Candidate
	// A restored grant has no authoritative placement, even after adoption.
	restored bool
	// A ruling cannot be carried across a drain or into a replacement.
	permits []*capacityPermit
	// reason is why the last Plan decision left the request waiting, empty when that decision granted it or gave it no
	// wait, and reasonOn is the machine that decision judged the reason on, empty for a reason no one machine holds
	// (see recordReasonsLocked and Wait).
	reason   WaitReason
	reasonOn string
	// waitedFor is the last reason the request waited for, kept once it is granted (see recordReasonsLocked).
	waitedFor WaitReason
	// afterLoss is the loss a request requeued after its run was lost carries, and nil for any other request (see
	// requeueLocked).
	afterLoss *requeueLoss
	decided   chan struct{}
	grant     *Grant
	err       error
	// queuedAt is when the request queued, and grantedAt is when its grant was stored, which a restored grant keeps from
	// the store. A requeued request keeps queuedAt, since it keeps its place.
	queuedAt  time.Time
	grantedAt time.Time
	// clientStart is the start time the grant stored for its client. A grant reads it to check its client's liveness,
	// and so does a requeued request.
	clientStart int64
	stopping    bool
	stop        chan struct{}
	stopMembers []Member
	ruling      *RunStop
	requeued    chan struct{}
	unattached  bool
	// watchStop ends the exit watch of a detached grant or a requeued request, and is nil when no watch runs.
	watchStop func()
	// clientGone and holderGone record that the exit watch of the client, or of the holder, found it gone, which a watch
	// reports only once it is gone. lastsOf reads them for a client or holder on another host (see awaitExit).
	clientGone bool
	holderGone bool
	// watch is the exceptional-run watch of the grant the request holds, started afresh at each grant (see exceptional.go).
	watch watchedRun
	// unreadWoken holds, by host, the unreadSince of the run of failed samples of that host that the request has woken
	// the warden for, so it wakes the warden once for each such run (see unreadWaitsLocked).
	unreadWoken map[string]time.Time
	// woken holds what the request has woken the warden for, by host, fact and the reason the request waited for then,
	// so a fact that is the request's own wakes the warden again only when its own wait changes (see wokenFor). The
	// value is the forecast the request was behind, for the behind-forecast fact, and zero for any other.
	woken map[wokenFor]time.Duration
	// admit is the ruling that admits the request on the machines it is judged on whatever room they have, the zero
	// AdmitRuling when none does (see Admit).
	admit AdmitRuling
}

// storedPool is a pool definition as a grant row records it. Its JSON names are the ones a restore reads back.
type storedPool struct {
	Name        string        `json:"name"`
	Host        string        `json:"host"`
	Cap         int           `json:"cap"`
	Members     []string      `json:"members"`
	Wake        []string      `json:"wake"`
	WakeLimit   time.Duration `json:"wakeLimit"`
	Status      []string      `json:"status"`
	StatusLimit time.Duration `json:"statusLimit"`
	Admit       []string      `json:"admit"`
	AdmitLimit  time.Duration `json:"admitLimit"`
}

// operation is the member command a member runs.
type operation int

// Member commands: status reports a member's state, wake brings an asleep member up, and admit readies an awake member
// for grants.
const (
	opStatus operation = iota
	opWake
	opAdmit
)

// command is one member command in flight: its id, the pool and member it runs for, and its operation.
type command struct {
	id     uint64
	use    *poolUse
	member *memberRec
	op     operation
}

// NewBroker returns a Broker for cfg. It starts no goroutine and runs no command until a request arrives, and a
// member's status runs only while a request waits on its pool.
func NewBroker(cfg Config) *Broker {
	broker := &Broker{
		host: cfg.Host, store: cfg.Store, environ: cfg.Environ, now: cfg.Now, logger: cfg.Logger, alive: cfg.Alive,
		holderAlive: cfg.HolderAlive, watchClient: cfg.WatchClient, watchHolder: cfg.WatchHolder,
		memberAdmission: cfg.MemberAdmission,
		rulings:         cfg.Rulings,
		afterFunc:       cfg.AfterFunc,
		clock:           cfg.Clock,
		expect:          cfg.Expect,
		normal:          cfg.Normal,
		stallPoint:      cfg.StallPoint,
		sampleHost:      cfg.Sample,
		hosts:           cfg.Hosts,
		done:            make(chan struct{}),
		pools:           make(map[poolKey]*poolUse),
		attached:        make(map[string]*waiter),
		detached:        make(map[string]*waiter),
		ending:          make(map[string]*Grant),
		holds:           make(map[memberKey]time.Time),
		cancels:         make(map[uint64]context.CancelFunc),
		samples:         make(map[string]hostSample),
		telemetry:       make(map[string]hostSample),
		remote:          cfg.Remote,
		stopReads:       make(map[string]context.CancelFunc),
		sampling:        make(map[string]uint64),
		wake:            cfg.Wake,
		warden:          newWardenState(),
		fleetWake:       newFleetWakeState(),
	}
	if broker.Ruled() && cfg.Clock != nil && cfg.Now == nil {
		broker.now = cfg.Clock.Now
	}
	if broker.now == nil {
		broker.now = time.Now
		if broker.Ruled() && cfg.Clock != nil {
			broker.now = cfg.Clock.Now
		}
	}
	if broker.logger == nil {
		broker.logger = slog.New(slog.DiscardHandler)
	}
	if broker.alive == nil {
		broker.alive = processAlive
	}
	if broker.holderAlive == nil {
		broker.holderAlive = func(string) bool { return false }
	}
	if broker.watchClient == nil {
		broker.watchClient = func(pid int, start int64) (<-chan struct{}, func()) {
			return clientExitWatchOn(broker.clock, broker.logger, pid, start)
		}
	}
	if broker.watchHolder == nil {
		broker.watchHolder = func(dir string) (<-chan struct{}, func()) {
			return holderExitWatch(broker.clock, broker.logger, dir)
		}
	}
	if broker.clock == nil {
		broker.clock = clock.System{}
	}
	if broker.afterFunc == nil {
		broker.afterFunc = broker.clock.AfterFunc
	}
	return broker
}

// lastsOf reports whether entry's grant lasts with its client and holder: its client is alive, or it names a holder
// that is alive. A grant ends only when neither is. The client is checked where its client host says it runs (see
// clientRemote): on this broker's host it is read through alive, and on another host it lives until the watch of that
// host has found it gone (entry.clientGone). The holder is checked on the grant's host, as remoteHost gives it: a grant
// of this broker's host reads it through holderAlive, and a grant of another host lives until its watch has found the
// holder gone (entry.holderGone). lastsOf asks no host, so the broker asks none under its lock.
func (b *Broker) lastsOf(entry *waiter) bool {
	req := entry.req
	if b.clientRemote(req.ClientHost) {
		if !entry.clientGone {
			return true
		}
	} else if b.alive(req.ClientPID, entry.clientStart) {
		return true
	}
	if req.Holder == "" {
		return false
	}
	if b.remoteHost(req.Host) {
		return !entry.holderGone
	}
	return b.holderAlive(req.Holder)
}

// deadOnController reports whether a stored grant ends at Restore: every fact it lasts by is read on this controller, and
// none keeps it alive. The client is read here when it runs on this broker's host (see clientRemote), and the holder when
// the grant's host is not followed (see remoteHost). A fact only a host can give keeps the grant, so Restore asks no host:
// the grant is kept, and its exit watch asks the host once it runs.
func (b *Broker) deadOnController(host, clientHost string, pid int, start int64, holder string) bool {
	if b.clientRemote(clientHost) || b.alive(pid, start) {
		return false
	}
	if holder == "" {
		return true
	}
	if b.remoteHost(host) {
		return false
	}
	return !b.holderAlive(holder)
}

// clientRemote reports whether a client that runs on clientHost runs on another host, whose processes the broker asks.
// The empty host is the broker's own host, and so is a clientHost that names it: a client there is read on this machine
// and never asked of any host, even when Config.Hosts follows the broker's own host.
func (b *Broker) clientRemote(clientHost string) bool {
	return b.hostOr(clientHost) != b.host
}

// remoteHost reports whether a grant of host follows that host's processes, which the broker asks through b.hosts. A grant
// of another host does. A grant of this broker's own host, or of no host, follows its processes too once Config.Hosts
// names that host, as a controller whose node runs on this machine does: its processes are then asked through its node,
// never read from this machine. Without such a name, the grant of the broker's own host is local.
//
// The broker asks a host only from the watch of one of its grants (see clientWatchOf and holderWatchOf), which holds no
// lock while it asks. No ask is made under the broker's lock and Restore makes none, so a host that is slow, away or not
// yet able to answer holds up nothing but the end of its own grants.
func (b *Broker) remoteHost(host string) bool {
	host = b.hostOr(host)
	if host != b.host {
		return true
	}
	_, followed := b.hosts[host]
	return followed
}

// storedClientHost returns the host row's client runs on. A row that states its place (ClientPlaced) names it, with the
// empty host as this broker's own. A row stored before the place was kept reads as it did then: a grant of another host
// that names a holder had its client on this broker's host, and any other grant had its client on its own host.
func (b *Broker) storedClientHost(row store.GrantRow) string {
	if row.ClientPlaced {
		return b.hostOr(row.ClientHost)
	}
	if b.hostOr(row.Host) != b.host && row.Holder != "" {
		return b.host
	}
	return b.hostOr(row.Host)
}

// reclaims reports whether req, a reclaim, names the grant that held is: it names the client pid the grant lasts with,
// or a non-empty holder the grant names too, whatever its pid.
func reclaims(req, held Request) bool {
	return req.ClientPID == held.ClientPID || (req.Holder != "" && req.Holder == held.Holder)
}

// processAlive reports whether the process with pid lives and started at start, the start time its grant recorded. A
// pid whose /proc entry cannot be read counts as gone, so a pid reused by another process is not the client.
func processAlive(pid int, start int64) bool {
	now, err := readStart(pid)
	return err == nil && now == start
}

// readStart returns the start time of the process with pid, which is field 22 of /proc/<pid>/stat: the clock ticks after
// boot when the process started.
func readStart(pid int) (int64, error) {
	stat, err := fs.ReadFile(os.DirFS("/proc"), strconv.Itoa(pid)+"/stat")
	if err != nil {
		return 0, fmt.Errorf("read stat of process %d: %w", pid, err)
	}
	start, err := parseStartTime(string(stat))
	if err != nil {
		return 0, fmt.Errorf("stat of process %d: %w", pid, err)
	}
	return start, nil
}

// startTimeIndex is the index of field 22, the start time, among the stat fields after comm, which begin at field 3.
const startTimeIndex = 22 - 3

// parseStartTime returns the start time in a /proc/<pid>/stat line. Comm, the second field, is in parentheses and may
// hold spaces and parentheses itself, so the fields are counted from its last closing parenthesis.
func parseStartTime(stat string) (int64, error) {
	end := strings.LastIndexByte(stat, ')')
	if end < 0 {
		return 0, errors.New("no comm field")
	}
	fields := strings.Fields(stat[end+1:])
	if len(fields) <= startTimeIndex {
		return 0, fmt.Errorf("%d fields after comm, want at least %d", len(fields), startTimeIndex+1)
	}
	start, err := strconv.ParseInt(fields[startTimeIndex], 10, 64)
	if err != nil {
		return 0, fmt.Errorf("parse start time: %w", err)
	}
	return start, nil
}

// watchLocked starts the exit watch of entry, a detached grant or a requeued request, until unwatchLocked stops it. The
// client is watched where its client host says it runs (see clientWatchOf), and the holder where the grant's host says
// (see holderWatchOf). A signal from either makes awaitExit check entry. The watch runs on startctx.Leave of ctx, so the
// asks it makes of a host wait for that host as they do outside orreryd's start, and are not refused under the start
// context.
func (b *Broker) watchLocked(ctx context.Context, entry *waiter) {
	ctx = startctx.Leave(ctx)
	clientExited, stopClient := b.clientWatchOf(ctx, entry)
	var holderExited <-chan struct{}
	stopHolder := func() {}
	if entry.req.Holder != "" {
		holderExited, stopHolder = b.holderWatchOf(ctx, entry)
	}
	stopped := make(chan struct{})
	entry.watchStop = func() {
		close(stopped)
		stopClient()
		stopHolder()
	}
	go b.awaitExit(ctx, entry, clientExited, holderExited, stopped)
}

// clientWatchOf starts the exit watch of entry's client, and returns its exited channel and its stop. A client on this
// broker's host is watched through the OS. A client on another host polls that host's processes, and a host that
// Config.Hosts does not name is not watched.
func (b *Broker) clientWatchOf(ctx context.Context, entry *waiter) (<-chan struct{}, func()) {
	if !b.clientRemote(entry.req.ClientHost) {
		return b.watchClient(entry.req.ClientPID, entry.clientStart)
	}
	processes := b.hosts[b.hostOr(entry.req.ClientHost)]
	if processes == nil {
		return nil, func() {}
	}
	exited, stop, _ := remoteClientWatch(ctx, b.logger, b.afterFunc, processes, entry.req.ClientPID, entry.clientStart)
	return exited, stop
}

// holderWatchOf starts the exit watch of entry's holder, the same way clientWatchOf starts its client's. A holder of a
// grant of a host the broker follows polls that host's processes, and any other holder is watched through the OS.
func (b *Broker) holderWatchOf(ctx context.Context, entry *waiter) (<-chan struct{}, func()) {
	if !b.remoteHost(entry.req.Host) {
		return b.watchHolder(entry.req.Holder)
	}
	processes := b.hosts[b.hostOr(entry.req.Host)]
	if processes == nil {
		return nil, func() {}
	}
	exited, stop, _ := remoteHolderWatch(ctx, b.logger, b.afterFunc, processes, entry.req.Holder)
	return exited, stop
}

// unwatchLocked stops the exit watch of entry, if one runs.
func (b *Broker) unwatchLocked(entry *waiter) {
	if entry.watchStop != nil {
		entry.watchStop()
		entry.watchStop = nil
	}
}

// awaitExit checks entry each time its client's or its holder's watch signals, until entry ends or its watch is
// stopped. A signal records on entry that its watch found the client or the holder gone, and then entry ends once
// lastsOf finds neither lives. A signal from a watch that was stopped is harmless: a watch closes its exited only
// when its thing is gone.
func (b *Broker) awaitExit(
	ctx context.Context, entry *waiter, clientExited, holderExited <-chan struct{}, stopped <-chan struct{},
) {
	for {
		select {
		case <-stopped:
			return
		case <-clientExited:
			clientExited = nil
			b.mu.Lock()
			entry.clientGone = true
		case <-holderExited:
			holderExited = nil
			b.mu.Lock()
			entry.holderGone = true
		}
		ended := b.endIfDeadLocked(ctx, entry)
		b.mu.Unlock()
		if ended {
			return
		}
	}
}

// endIfDeadLocked ends entry, a detached grant or a requeued request, when neither its client nor its holder keeps it
// alive, then settles the broker. It reports whether it ended entry. An entry that waits in neither state is left alone,
// and so is one whose client or holder lives. It asks no host.
func (b *Broker) endIfDeadLocked(ctx context.Context, entry *waiter) bool {
	if !b.unclaimedLocked(entry) || b.lastsOf(entry) {
		return false
	}
	b.endUnclaimedLocked(ctx, entry)
	return true
}

// unclaimedLocked reports whether entry still waits for its client's reclaim in an open broker: as a detached grant, or
// as a requeued request in the queue, which holds no grant.
func (b *Broker) unclaimedLocked(entry *waiter) bool {
	if b.closed {
		return false
	}
	if entry.grant != nil {
		return b.detached[entry.grant.ID] == entry
	}
	return entry.unattached && slices.Contains(b.waiting, entry)
}

// endUnclaimedLocked ends entry, which unclaimedLocked reports, then settles the broker: a detached grant is released,
// and a requeued request leaves the queue.
func (b *Broker) endUnclaimedLocked(ctx context.Context, entry *waiter) {
	if entry.grant != nil {
		delete(b.detached, entry.grant.ID)
		b.unwatchLocked(entry)
		if err := b.releaseLocked(ctx, entry.grant); err != nil {
			b.logger.WarnContext(ctx, "end grant of dead client; members held until it is removed",
				"grant", entry.grant.ID, "err", err)
		}
	} else {
		b.dequeueLocked(ctx, entry)
	}
	b.settleLocked(ctx)
}

// Restore brings back the holds and the grants an earlier broker stored, before this broker serves. The holds come back
// first, before any grant. Restore asks no host. A stored grant whose every fact is read on this controller, a client on
// this broker's host and a holder this broker reads itself, and which neither keeps alive, ends in the store at once, and
// one whose removal the store refuses keeps its members, its pools in use, until a settle removes it. Each other grant,
// one whose remaining fact only a host can give (a client on another host, or a holder on a host that is followed), has
// its pools come back into use and its members held again, and waits detached until its client reclaims it by id and
// pid, or its holder by id and holder. A detached grant whose row stored a kind counts for admission from here, on the
// machine and at the size its row stored (see runningLocked). A grant with a held member is stopping, so its reclaim is
// sent the stop. A detached grant is watched until its client reclaims it or the grant ends: its watch asks the host of
// each fact only the host can give, and it ends once neither its client nor its holder keeps it alive. Restore starts no
// member command: a member's status runs once a request waits on its pool.
//
// Restore runs before orreryd serves anything, and a host answers through what orreryd serves, its relay among it, so an
// ask made here could only wait for an answer that cannot come yet. The grant a host must answer for is therefore kept,
// and its watch asks the host afterwards (see watchLocked).
//
// A hold stored before holds named a host held its member in every host's pool. Restore stores it as a hold on that
// member for this broker's host and for each host Config.Hosts names, so it keeps holding the member wherever this
// broker grants it (see nameUnhostedHolds). A broker with no host of its own reads such a hold as its own.
//
// Restore also reads the machine sizes the store keeps (see readMachines), which Plan judges sized requests by on a
// machine no node agent reads.
func (b *Broker) Restore(ctx context.Context) error {
	b.mu.Lock()
	b.fleet.restored = false
	for _, l := range b.fleet.capacity {
		l.permit = nil
	}
	b.mu.Unlock()
	if b.Ruled() {
		return b.restoreRuled(ctx)
	}
	holds, err := b.store.Holds(ctx)
	if err != nil {
		return fmt.Errorf("read stored holds: %w", err)
	}
	holds, err = b.nameUnhostedHolds(ctx, holds)
	if err != nil {
		return err
	}
	rows, err := b.store.Grants(ctx)
	if err != nil {
		return fmt.Errorf("read stored grants: %w", err)
	}
	machines, err := b.readMachines(ctx)
	if err != nil {
		return err
	}
	// Member commands run on a context that never ends, as Acquire's do.
	storeCtx := context.WithoutCancel(ctx)
	b.mu.Lock()
	defer b.mu.Unlock()
	defer b.armEndingRetryLocked()
	b.machines = machines
	for _, hold := range holds {
		b.holds[memberKey{host: hold.Host, name: hold.Member}] = hold.Since
	}
	for _, row := range rows {
		if b.deadOnController(row.Host, b.storedClientHost(row), row.ClientPID, row.ClientStart, row.Holder) {
			if deadErr := b.restoreDeadLocked(storeCtx, row); deadErr != nil {
				return deadErr
			}
			continue
		}
		err = b.restoreLocked(storeCtx, row)
		if err != nil {
			return err
		}
	}
	b.armSampleLocked(storeCtx)
	b.fleet.restored = true
	return nil
}

// readMachines returns the size of each machine the store's fleet_machines keeps, as Plan reads them: the CPUs and
// memory the latest run on each machine reported of it.
func (b *Broker) readMachines(ctx context.Context) ([]MachineSize, error) {
	rows, err := b.store.FleetMachines(ctx)
	if err != nil {
		return nil, fmt.Errorf("read fleet machines: %w", err)
	}
	machines := make([]MachineSize, 0, len(rows))
	for _, row := range rows {
		machines = append(machines, MachineSize{Machine: row.Machine, CPUs: row.CPUs, MemBytes: row.MemBytes})
	}
	return machines, nil
}

// nameUnhostedHolds returns holds, the stored holds, once each hold of no host among them holds its member on this
// broker's host and on each host Config.Hosts names, in the store too (store.Store.NameUnhostedHolds). It writes nothing
// when no hold lacks a host, or when this broker has no host of its own, which makes a hold of no host its own already.
func (b *Broker) nameUnhostedHolds(ctx context.Context, holds []store.HoldRow) ([]store.HoldRow, error) {
	unhosted := slices.ContainsFunc(holds, func(hold store.HoldRow) bool { return hold.Host == "" })
	if !unhosted || b.host == "" {
		return holds, nil
	}
	hosts := b.grantHosts()
	named, err := b.store.NameUnhostedHolds(ctx, hosts)
	if err != nil {
		return nil, fmt.Errorf("name stored holds of no host: %w", err)
	}
	b.logger.InfoContext(ctx, "holds of no host now hold their members on each host", "holds", named, "hosts", hosts)
	holds, err = b.store.Holds(ctx)
	if err != nil {
		return nil, fmt.Errorf("read stored holds: %w", err)
	}
	return holds, nil
}

// restoreDeadLocked ends a stored grant of this machine's processes whose client and holder are gone. A grant whose
// removal the store refuses keeps its members granted, with its pools in use, and is kept in ending for a settle to
// remove.
func (b *Broker) restoreDeadLocked(ctx context.Context, row store.GrantRow) error {
	endErr := b.store.EndGrant(ctx, row.ID)
	if endErr == nil {
		return nil
	}
	b.logger.WarnContext(ctx, "end grant of dead client; members held until it is removed", "grant", row.ID,
		"client", row.ClientPID, "err", endErr)
	kept, _, err := b.holdRowLocked(row)
	if err != nil {
		return err
	}
	b.ending[row.ID] = kept
	return nil
}

// restoreLocked keeps a stored grant that does not end at Restore: one whose client or holder is alive, or one a host must
// be asked of. It brings each pool the grant names into use, marks each of its members granted, and records the grant as
// detached. The kind and the expectation the row stored are the grant's, so it counts for admission as it was granted,
// and a row that stored no kind waits for its reclaim to name one (see adoptLocked).
func (b *Broker) restoreLocked(ctx context.Context, row store.GrantRow) error {
	expected, err := decodeExpectation(row.Expectation)
	if err != nil {
		return fmt.Errorf("grant %s: %w", row.ID, err)
	}
	kept, defs, err := b.holdRowLocked(row)
	if err != nil {
		return err
	}
	kept.Expected = expected
	b.seq++
	kept.QueuedAt, kept.GrantedAt = row.Granted, row.Granted
	restored := &waiter{
		id: strconv.FormatUint(b.seq, 10), seq: b.seq,
		req: Request{
			Project: row.Project, Pools: defs, Needs: needsOf(kept.Members), ClientPID: row.ClientPID,
			Holder: row.Holder, Command: row.Command, Host: row.Host, ClientHost: b.storedClientHost(row),
			Kind: Kind(row.Kind),
		},
		poolsJSON:    row.Pools,
		expected:     expected,
		kindUnstored: !row.KindStored,
		restored:     true,
		grant:        kept,
		queuedAt:     row.Granted,
		grantedAt:    row.Granted,
		clientStart:  row.ClientStart,
		stop:         make(chan struct{}),
		requeued:     make(chan struct{}),
	}
	b.detached[row.ID] = restored
	if !b.Ruled() {
		b.watchLocked(ctx, restored)
	}
	if !b.Ruled() && len(b.heldLocked(kept.Members)) > 0 {
		b.stopLocked(restored)
	}
	return nil
}

// holdRowLocked brings each pool a stored grant names into use and marks each of its members granted to it. It returns
// the grant and the pool definitions the row records. A member's pool is the one of its name among the row's
// definitions, which name one pool of each name, and the member's host is that pool's.
func (b *Broker) holdRowLocked(row store.GrantRow) (*Grant, []pools.Pool, error) {
	defs, err := decodePools(row.Pools)
	if err != nil {
		return nil, nil, fmt.Errorf("grant %s: %w", row.ID, err)
	}
	for _, def := range defs {
		b.useLocked(def)
	}
	kept := &Grant{ID: row.ID}
	for _, stored := range row.Members {
		i := slices.IndexFunc(defs, func(def pools.Pool) bool { return def.Name == stored.Pool })
		if i < 0 {
			return nil, nil, fmt.Errorf("grant %s holds a member of pool %q, which the grant does not name",
				row.ID, stored.Pool)
		}
		use := b.pools[keyOf(defs[i])]
		member, ok := use.members[stored.Member]
		if !ok {
			return nil, nil, fmt.Errorf("grant %s holds member %q, which pool %q of host %q does not define",
				row.ID, stored.Member, stored.Pool, use.def.Host)
		}
		member.grant = row.ID
		member.project = row.Project
		kept.Members = append(kept.Members, Member{Host: use.def.Host, Pool: stored.Pool, Name: stored.Member})
	}
	return kept, defs, nil
}

// needsOf returns the needs that members meet: for each pool in the order members first name it, the count of its
// members. A restored grant's request asks for these when a hold stops it and it waits again.
func needsOf(members []Member) []Need {
	var needs []Need
	for _, m := range members {
		i := slices.IndexFunc(needs, func(n Need) bool { return n.poolOf() == m.poolOf() })
		if i < 0 {
			needs = append(needs, Need{Host: m.Host, Pool: m.Pool})
			i = len(needs) - 1
		}
		needs[i].Count++
	}
	return needs
}

// encodeExpectation returns the JSON that a grant row records for the expectation expected.
func encodeExpectation(expected Expectation) (string, error) {
	encoded, err := json.Marshal(expected)
	if err != nil {
		return "", fmt.Errorf("encode expectation: %w", err)
	}
	return string(encoded), nil
}

// decodeExpectation returns the expectation a grant row records, the inverse of encodeExpectation. A row that records
// none, one stored before kinds were kept, reads as unmeasured.
func decodeExpectation(encoded string) (Expectation, error) {
	if encoded == "" {
		return Expectation{}, nil
	}
	var expected Expectation
	if err := json.Unmarshal([]byte(encoded), &expected); err != nil {
		return Expectation{}, fmt.Errorf("decode expectation of grant: %w", err)
	}
	return expected, nil
}

// decodePools returns the pool definitions a grant row records, the inverse of encodePools.
func decodePools(encoded string) ([]pools.Pool, error) {
	var stored []storedPool
	if err := json.Unmarshal([]byte(encoded), &stored); err != nil {
		return nil, fmt.Errorf("decode pools of grant: %w", err)
	}
	defs := make([]pools.Pool, 0, len(stored))
	for _, s := range stored {
		defs = append(defs, pools.Pool{
			Name: s.Name, Host: s.Host, Cap: s.Cap, Members: s.Members, Wake: s.Wake, WakeLimit: s.WakeLimit,
			Status: s.Status, StatusLimit: s.StatusLimit, Admit: s.Admit, AdmitLimit: s.AdmitLimit,
		})
	}
	return defs, nil
}

// Acquire queues req and blocks until its grant ends. A request with a GrantID reclaims a grant: one Restore kept is
// granted at once, and a grant a hold stopped is reclaimed once its stream has ended, at the place its request was
// requeued to. Any other request queues. Send receives the request's queue position, counted from 1, and then the grant
// once the store holds it. A stopped grant's call receives the members a hold keeps, or the ruling that stopped it, once,
// after the grant. A request that cannot be granted returns ErrBadNeed, ErrRefused or ErrNoGrant before it queues,
// without calling send. The grant lasts until ctx ends: Acquire then ends the grant and returns ctx's error, and a
// stopped grant is requeued. Close returns ErrClosed to a call still blocked, and leaves its grant stored.
func (b *Broker) Acquire(ctx context.Context, req Request, send func(Event) error) error {
	if !fleet.ValidSubmission(req.Submitted) || !fleet.ValidSubmission(req.Provenance.GetSizing()) {
		return fmt.Errorf("%w: invalid requester estimate", ErrRefused)
	}
	req.Provenance = proto.CloneOf(req.Provenance)
	req.Submitted = proto.CloneOf(req.Submitted)
	if req.Writer.Step != "" {
		req.Command = slices.Clone(req.Command)
		req.Related = cloneCommands(req.Related)
	}
	if b.Ruled() {
		return b.acquireRuled(ctx, req, send)
	}
	if req.Fleet != nil {
		return fleet.ErrRulingsUnavailable
	}
	// The store writes and the member commands run on storeCtx, which never ends: a grant is ended after ctx has ended,
	// and the broker's own work must not be cut short by the caller leaving.
	storeCtx := context.WithoutCancel(ctx)
	if req.GrantID != "" {
		return b.reclaim(ctx, storeCtx, req, send)
	}
	if len(req.Related) != 0 && req.Kind == KindCommand && req.fromWriter() {
		b.prepareWriterProposal(ctx, &req)
	}
	queued, position, err := b.enqueue(storeCtx, req)
	if err != nil {
		return err
	}
	return b.await(ctx, storeCtx, queued, position, send)
}

// reclaim serves a call that reclaims the grant req names. A grant Restore kept is held by the call at once. A grant
// that is stopping is waited for, since its stream is still open, and once it is requeued the call waits in the queue
// for its request. A request that is queued for the grant is attached to the call. Any other grant, or a request that
// names neither the grant's client pid nor its holder, returns ErrNoGrant before the call queues.
func (b *Broker) reclaim(ctx, storeCtx context.Context, req Request, send func(Event) error) error {
	for {
		b.mu.Lock()
		if b.closed {
			b.mu.Unlock()
			return ErrClosed
		}
		if kept, ok := b.detached[req.GrantID]; ok && reclaims(req, kept.req) {
			delete(b.detached, req.GrantID)
			b.unwatchLocked(kept)
			b.adoptLocked(storeCtx, kept, req)
			b.attached[req.GrantID] = kept
			b.mu.Unlock()
			return b.hold(ctx, storeCtx, kept, send)
		}
		if old, ok := b.attached[req.GrantID]; ok && old.stopping && reclaims(req, old.req) {
			requeued := old.requeued
			b.mu.Unlock()
			select {
			case <-requeued:
				continue
			case <-ctx.Done():
				return fmt.Errorf("wait for grant %s to end: %w", req.GrantID, ctx.Err())
			case <-b.done:
				return ErrClosed
			}
		}
		if queued, position := b.requeuedLocked(req); queued != nil {
			queued.unattached = false
			b.unwatchLocked(queued)
			b.settleLocked(storeCtx)
			b.mu.Unlock()
			return b.await(ctx, storeCtx, queued, position, send)
		}
		b.mu.Unlock()
		return fmt.Errorf("grant %s: %w", req.GrantID, ErrNoGrant)
	}
}

// adoptLocked gives the restored grant held, which a reclaim req names, the labels req names: what it runs for, its unit,
// its task and repository, the directory it runs in and its limit. A store row keeps none of them, so a restored grant
// has none until a reclaim names them. A grant whose row kept no command takes the reclaim's. A grant whose row kept a
// kind keeps it and the expectation it was granted with, so it counts on the machine and at the size it was granted
// with. A grant whose row kept no kind takes the reclaim's kind, and reads its expectation, so the run counts on the
// machine it is judged on, at its size, as a grant granted with a Kind does. Either way it reads its normal run time
// too (see grantLocked), since its board and its exceptional points need it. The caller holds the lock.
func (b *Broker) adoptLocked(ctx context.Context, held *waiter, req Request) {
	if held.req.Provenance == nil {
		held.req.Submitted, held.req.Provenance, held.req.Prior = req.Submitted, req.Provenance, req.Prior
		held.req.Starting = req.Starting
	}
	held.req.SignalID = req.SignalID
	held.req.Epic = req.Epic
	held.req.Ref = req.Ref
	held.req.Task = req.Task
	held.req.Repository = req.Repository
	held.req.Workspace = req.Workspace
	held.req.Limit = req.Limit
	if len(held.req.Command) == 0 {
		held.req.Command = req.Command
	}
	if held.kindUnstored {
		held.kindUnstored = false
		held.req.Kind = req.Kind
		if held.req.Kind != "" {
			held.expected = b.expectLocked(ctx, held.req)
			held.grant.Expected = held.expected
		}
	}
	if b.normal != nil && held.req.Kind != "" {
		b.readNormalLocked(ctx, held)
	}
}

// requeuedLocked returns the queued request that req reclaims, a stopped grant's request that waits for its client or
// its holder, and its position counted from 1. It returns nil when no such request is queued for req.
func (b *Broker) requeuedLocked(req Request) (*waiter, int) {
	i := slices.IndexFunc(b.waiting, func(entry *waiter) bool {
		return entry.unattached && entry.req.GrantID == req.GrantID && reclaims(req, entry.req)
	})
	if i < 0 {
		return nil, 0
	}
	return b.waiting[i], i + 1
}

// await sends queued's position in the queue, then waits until queued is granted or fails, then holds the grant.
func (b *Broker) await(ctx, storeCtx context.Context, queued *waiter, position int, send func(Event) error) error {
	if err := send(Event{Position: position}); err != nil {
		return b.leave(storeCtx, queued, err)
	}
	select {
	case <-queued.decided:
	case <-ctx.Done():
		return b.leave(storeCtx, queued, ctx.Err())
	case <-b.done:
		return ErrClosed
	}
	if queued.err != nil {
		return queued.err
	}
	return b.hold(ctx, storeCtx, queued, send)
}

// hold sends the grant that granted holds, then holds it until ctx ends. Once the grant is stopped, hold sends its stop
// once, after the grant, since the client reads a stop only once it has its grant. Acquire ends the grant when ctx ends,
// or returns ErrClosed when the broker closes first.
func (b *Broker) hold(ctx, storeCtx context.Context, granted *waiter, send func(Event) error) error {
	if err := send(Event{Grant: granted.grant}); err != nil {
		return b.leave(storeCtx, granted, err)
	}
	stop := granted.stop
	for {
		select {
		case <-ctx.Done():
			return b.leave(storeCtx, granted, ctx.Err())
		case <-b.done:
			return ErrClosed
		case <-stop:
			stop = nil
			if err := send(granted.stopEvent()); err != nil {
				return b.leave(storeCtx, granted, err)
			}
		}
	}
}

// Hold places an owner hold on member of host, so the member is never reserved or granted in host's pools until Free. An
// empty host is this broker's own. The hold is stored, so it survives a restart. A hold on a granted member stops its
// grant. Hold of a member already held on host succeeds and keeps the first hold's time. The member of its name on
// another host is left alone. It returns ErrBadMember for a name outside the member name pattern, ErrBadHost for a host
// that is neither this broker's own nor one Config.Hosts names, and ErrClosed after Close.
func (b *Broker) Hold(ctx context.Context, host, member string) error {
	host = b.hostOr(host)
	if !memberNamePattern.MatchString(member) {
		return fmt.Errorf("hold member %q of host %q: %w", member, host, ErrBadMember)
	}
	if _, follows := b.hosts[host]; host != b.host && !follows {
		return fmt.Errorf("hold member %q of host %q, which is not one of %s: %w",
			member, host, strings.Join(b.grantHosts(), ", "), ErrBadHost)
	}
	storeCtx := context.WithoutCancel(ctx)
	var changed string
	b.mu.Lock()
	defer func() {
		b.mu.Unlock()
		b.holdChanged(storeCtx, host, member, changed)
	}()
	if b.closed {
		return ErrClosed
	}
	key := memberKey{host: host, name: member}
	if _, held := b.holds[key]; held {
		return nil
	}
	since := b.now()
	if err := b.store.AddHold(storeCtx, store.HoldRow{Host: host, Member: member, Since: since}); err != nil {
		return fmt.Errorf("hold member %q of host %q: %w", member, host, err)
	}
	b.holds[key] = since
	for _, series := range b.series {
		if series.writer.Host == host {
			b.revokeSeriesLocked(series)
		}
	}
	for _, latch := range b.fleet.capacity {
		if latch.names[key.host] || latch.names[key.name] {
			latch.permit = nil
		}
	}
	changed = "operator hold"
	err := b.stopHolderLocked(storeCtx, key)
	b.sampleLocked(storeCtx)
	return err
}

// hostOr returns host, or this broker's own host when host is empty.
func (b *Broker) hostOr(host string) string {
	if host == "" {
		return b.host
	}
	return host
}

// grantHosts returns the hosts whose pools this broker grants, sorted: its own and each host Config.Hosts names.
func (b *Broker) grantHosts() []string {
	hosts := slices.Collect(maps.Keys(b.hosts))
	if _, named := b.hosts[b.host]; !named {
		hosts = append(hosts, b.host)
	}
	slices.Sort(hosts)
	return hosts
}

// stopHolderLocked stops the grant that holds the member key names, if one does. Only the pools of the member's host
// hold it.
func (b *Broker) stopHolderLocked(ctx context.Context, key memberKey) error {
	for pool, use := range b.pools {
		if pool.host != key.host {
			continue
		}
		mr, ok := use.members[key.name]
		if !ok {
			continue
		}
		if mr.grant != "" {
			if w := b.holderLocked(mr.grant); w != nil {
				if err := b.claimStopLocked(ctx, w); err != nil {
					return err
				}
				b.stopLocked(w)
			}
		}
		return nil
	}
	return nil
}

// holderLocked returns the grant with id, whether a call holds it or Restore kept it, or nil.
func (b *Broker) holderLocked(id string) *waiter {
	if w, ok := b.attached[id]; ok {
		return w
	}
	return b.detached[id]
}

// stopLocked stops granted, the grant of a member an owner hold keeps, or a run a ruling stops. It records those members
// for the stop its call sends, and closes stop, which the call waits on. A grant that is stopping already is left alone.
func (b *Broker) stopLocked(granted *waiter) {
	if granted.stopping {
		return
	}
	b.revokeSeriesLocked(granted.series)
	granted.stopping = true
	granted.stopMembers = b.heldLocked(granted.grant.Members)
	close(granted.stop)
}

// stopEvent is the event the call of a stopped grant receives: the ruling that stopped it, or else the members a hold
// keeps.
func (w *waiter) stopEvent() Event {
	if w.ruling != nil {
		return Event{Ruled: w.ruling}
	}
	return Event{Stop: w.stopMembers}
}

// reruns reports whether the stop of the waiter's grant requeues its request for its client to reclaim. A hold's stop
// does, and so does a ruling that reruns the run on its own host. A ruling that moves the run or ends it does not.
func (w *waiter) reruns() bool {
	return w.ruling == nil || (w.ruling.Host == "" && !w.ruling.End)
}

// heldLocked returns the members, of those given, that an owner hold keeps.
func (b *Broker) heldLocked(members []Member) []Member {
	var held []Member
	for _, m := range members {
		if _, ok := b.holds[memberKey{host: m.Host, name: m.Name}]; ok {
			held = append(held, m)
		}
	}
	return held
}

// Free ends the owner hold on member of host, so the member can be reserved and granted again, and the requests waiting
// for it are reconsidered. An empty host is this broker's own. It returns ErrNotHeld for a member no hold keeps on host,
// ErrBadMember for a name outside the member name pattern, and ErrClosed after Close.
func (b *Broker) Free(ctx context.Context, host, member string) error {
	host = b.hostOr(host)
	if !memberNamePattern.MatchString(member) {
		return fmt.Errorf("free member %q of host %q: %w", member, host, ErrBadMember)
	}
	storeCtx := context.WithoutCancel(ctx)
	var changed string
	b.mu.Lock()
	defer func() {
		b.mu.Unlock()
		b.holdChanged(storeCtx, host, member, changed)
	}()
	if b.closed {
		return ErrClosed
	}
	key := memberKey{host: host, name: member}
	if _, held := b.holds[key]; !held {
		return fmt.Errorf("free member %q of host %q: %w", member, host, ErrNotHeld)
	}
	if err := b.store.EndHold(storeCtx, host, member); err != nil {
		return fmt.Errorf("free member %q of host %q: %w", member, host, err)
	}
	delete(b.holds, key)
	changed = "operator hold lifted"
	b.settleLocked(storeCtx)
	return nil
}

// StopRun carries out ruling on the granted run it names, as an owner hold stops a grant: the grant is marked stopping,
// and the call that holds it, or the call that reclaims it, is sent the ruling as Event.Ruled. An empty ruling.Host and
// no ruling.End reruns the run on its own host: once the call ends, the request is requeued at its place for its client
// to reclaim. A ruling with a Host moves the run there, and one with End ends it: the request is not requeued, and the
// members are freed when the call ends. A grant that is stopping already is left as it is. It returns ErrNotRunning,
// wrapped with the grant id, when no granted run has the grant id, and ErrClosed after Close.
func (b *Broker) StopRun(ruling RunStop) error {
	return b.StopRunContext(context.Background(), ruling)
}

// StopRunContext lets a competing controller cancel before it owns the stop.
func (b *Broker) StopRunContext(ctx context.Context, ruling RunStop) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return ErrClosed
	}
	granted := b.holderLocked(ruling.Grant)
	if granted == nil {
		return fmt.Errorf("grant %s: %w", ruling.Grant, ErrNotRunning)
	}
	if granted.stopping {
		return nil
	}
	if err := b.claimStopLocked(ctx, granted); err != nil {
		return err
	}
	granted.ruling = &ruling
	b.stopLocked(granted)
	return nil
}

// LookAgain arms a wake of the warden for the granted run grant after the delay after, whatever its mark, so the run is
// looked at again then. It returns ErrNotRunning, wrapped with the grant id, when no granted run has the grant id, and
// ErrClosed after Close.
func (b *Broker) LookAgain(grant string, after time.Duration) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return ErrClosed
	}
	run := b.holderLocked(grant)
	if run == nil {
		return fmt.Errorf("grant %s: %w", grant, ErrNotRunning)
	}
	now := b.now()
	run.watch.lookAt = now.Add(after)
	b.armExceptionalLocked(b.exceptionalDueLocked(), now)
	return nil
}

// Running reports whether grant is still running: a call holds it, or Restore kept it for its client to reclaim. It is
// false for a grant the broker does not hold, a grant whose call has ended, and every grant after Close.
func (b *Broker) Running(grant string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return !b.closed && b.holderLocked(grant) != nil
}

// ReportMachine records machine as the machine the granted run grant says it runs on, so that the run's BoardRun names
// that machine from then on. A run with a Kind has its normal run time read again for that machine, and its points are
// judged afresh once that read ends. It does nothing for a grant that is not granted, or after Close.
func (b *Broker) ReportMachine(grant, machine string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	run := b.holderLocked(grant)
	if b.closed || run == nil {
		return
	}
	run.watch.machine = machine
	b.sampleLocked(context.Background())
	for _, latch := range b.fleet.capacity {
		if _, possible := latch.legacyOwner(run); possible && run.placed.permit == nil {
			latch.permit = nil
		}
	}
	if b.normal != nil && run.req.Kind != "" {
		b.readNormalLocked(context.Background(), run)
	}
}

// Close stops the broker: calls still blocked return ErrClosed, stored grants stay for the next broker, the exit
// watches of detached grants and requeued requests stop, an armed store retry, every armed status deadline and the armed
// sample and the armed warden timers stop, and Close waits for the member commands, host samples, normal reads and warden
// wakes in flight to end.
func (b *Broker) Close() {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	b.closed = true
	for _, series := range b.series {
		b.revokeSeriesLocked(series)
	}
	close(b.done)
	if b.retryArmed {
		b.retryStop()
		b.retryArmed = false
	}
	b.stopSampleLocked()
	for _, cancel := range b.stopReads {
		cancel()
	}
	b.stopWardenLocked()
	for _, use := range b.pools {
		for _, member := range use.members {
			stopDeadlineLocked(member)
		}
	}
	for _, cancel := range b.cancels {
		cancel()
	}
	for _, held := range b.detached {
		b.unwatchLocked(held)
	}
	for _, entry := range b.waiting {
		entry.review.clear()
		b.unwatchLocked(entry)
	}
	b.mu.Unlock()
	b.looks.close()
	b.commands.Wait()
}

// enqueue refuses req, or queues it and grants whatever the queue now allows. It returns the queued request and its
// position, counted from 1.
func (b *Broker) enqueue(ctx context.Context, req Request) (*waiter, int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return nil, 0, ErrClosed
	}
	needed, needs, err := b.checkLocked(req)
	if err != nil {
		return nil, 0, err
	}
	req.Needs = needs
	poolsJSON, err := encodePools(needed)
	if err != nil {
		return nil, 0, err
	}
	expected := b.expectLocked(ctx, req)
	for _, def := range needed {
		b.useLocked(def)
	}
	b.seq++
	queued := &waiter{
		id: strconv.FormatUint(b.seq, 10), seq: b.seq, req: req, poolsJSON: poolsJSON, expected: expected,
		decided: make(chan struct{}),
	}
	queued.queuedAt = b.arrivalLocked(ctx, req)
	b.insertWaitingLocked(queued)
	b.claimSeriesLocked(queued)
	position := slices.Index(b.waiting, queued) + 1
	b.settleLocked(ctx)
	return queued, position, nil
}

// arrivalLocked returns when req arrived in the queue: the arrival its fleet wait keeps when one exists, and otherwise
// now. A request with a Kind writes its fleet wait as it queues, so the request that queues again for the same run
// after a restart keeps its place. A write the store refuses is logged, and the request queues at its own time.
func (b *Broker) arrivalLocked(ctx context.Context, req Request) time.Time {
	now := b.now()
	if req.Kind == "" {
		return now
	}
	arrival, err := b.store.AddFleetWait(ctx, fleetWaitKey(req), now)
	if err != nil {
		b.logger.WarnContext(ctx, "fleet wait not written; request queues at its own time", "project", req.Project,
			"kind", req.Kind, "err", err)
		return now
	}
	// The store reads its arrival in the local zone; it is rendered in the broker clock's zone, as every other time the
	// broker keeps is.
	return arrival.In(now.Location())
}

// fleetWaitKey returns the key the fleet wait of req is stored under: what req runs for and the argv it runs, so the
// request that queues again for the same run keeps its place. Each field is quoted, so two runs never share a key.
func fleetWaitKey(req Request) string {
	fields := append([]string{req.Project, string(req.Kind), req.Epic, req.Task, req.Ref}, req.Command...)
	quoted := make([]string, len(fields))
	for i, field := range fields {
		quoted[i] = strconv.Quote(field)
	}
	return strings.Join(quoted, " ")
}

// expectLocked returns what req's command is expected to cost and the machine it is judged on, as req queues or as a
// reclaim names the request of a restored grant. A request with no Kind is unmeasured, and so is one whose expectation
// cannot be read: its error is logged, and the request queues anyway. An unmeasured expectation is sized by the request's
// starting requirement (see startingOf).
func (b *Broker) expectLocked(ctx context.Context, req Request) Expectation {
	expected, err := b.readExpectation(ctx, req)
	if err != nil {
		b.logger.WarnContext(ctx, "expected cost unread; request queues unmeasured", "project", req.Project,
			"kind", req.Kind, "err", err)
		expected = Expectation{}
	}
	return requestSize(req, expected)
}

// startingWorkUsec is the work, in microseconds, a starting requirement's cores are read over: one second of work, so the
// CPU time a sized expectation carries is its cores in microseconds per second.
const startingWorkUsec = 1_000_000

// startingOf returns the expectation a request is judged by: expected when it is measured, else the size its starting
// requirement declares, as a measured expectation, so the request is judged as a sized one. The declared size keeps the
// machine and instance expected names, and it is what a request is judged by until a run of its command is measured,
// which then replaces it. Memory is the declared peak, cores the CPU time of one second of work, and the GPUs and video
// memory are as declared. The stall point is a fact of the command's past runs, so it is kept whatever the size.
// A zero requirement declares no size, and expected is returned as it is.
func startingOf(starting Requirement, expected Expectation) Expectation {
	if expected.Measured || starting.IsZero() {
		return expected
	}
	return Expectation{
		PeakBytes:      starting.MemBytes,
		CPUUsec:        int64(math.Round(starting.Cores * startingWorkUsec)),
		WorkUsec:       startingWorkUsec,
		Measured:       true,
		Machine:        expected.Machine,
		GPU:            starting.GPU,
		VRAMBytes:      starting.VRAMBytes,
		Instance:       expected.Instance,
		StallPointUsec: expected.StallPointUsec,
		StallPointRuns: expected.StallPointRuns,
	}
}

// readExpectation reads, through Config.Expect, what req's command is expected to cost for its task of its epic, and,
// through Config.StallPoint, the stall point of its command. A request with no Kind is unmeasured and has no stall
// point, and every request of a broker with no Expect is unmeasured. A stall point that cannot be read is logged, and
// the request keeps its size with no stall point.
func (b *Broker) readExpectation(ctx context.Context, req Request) (Expectation, error) {
	if req.Kind == "" {
		return Expectation{}, nil
	}
	var expected Expectation
	if b.expect != nil {
		var err error
		expected, err = b.expect(ctx, req.Project, req.Epic, req.Task, req.Kind, req.Command)
		if err != nil {
			return expected, err
		}
	}
	if b.stallPoint != nil {
		point, runs, err := b.stallPoint(ctx, req.Project, req.Command, req.Workspace)
		if err != nil {
			b.logger.WarnContext(ctx, "stall point unread; request keeps its size with no stall point",
				"project", req.Project, "epic", req.Epic, "task", req.Task, "kind", req.Kind, "command", req.Command,
				"workspace", req.Workspace, "err", err)
			expected.StallPointUsec, expected.StallPointRuns = 0, 0
		} else {
			expected.StallPointUsec, expected.StallPointRuns = point.Microseconds(), runs
		}
	}
	return expected, nil
}

// CommandRecorded tells the broker that a run of the command argv of project was recorded in the store. The broker
// reads again, through Config.Expect, the expectation of each waiting request with a Kind of that project whose command
// is argv, so a request that queued before its command was measured is sized by the new run, and one whose command grew
// or shrank is sized afresh. It reads the machine sizes again too, since a run that reports its machine's size is
// recorded with it, and then it settles, so a request that now fits is granted. A request whose expectation cannot be
// read again keeps the one it has, and machine sizes that cannot be read again stay as they were; both are logged. A
// granted run keeps the expectation it was granted with. It does nothing after Close.
func (b *Broker) CommandRecorded(project string, argv []string) {
	// The store writes and the member commands a settle starts run on a context that never ends, as Acquire's do.
	ctx := context.Background()
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return
	}
	for _, entry := range b.waiting {
		if entry.req.Kind == "" || entry.req.Project != project || !slices.Equal(entry.req.Command, argv) {
			continue
		}
		expected, err := b.readExpectation(ctx, entry.req)
		if err != nil {
			b.logger.WarnContext(ctx, "expected cost unread; waiting request keeps its size", "project", project,
				"kind", entry.req.Kind, "err", err)
			continue
		}
		entry.expected = requestSize(entry.req, expected)
	}
	machines, err := b.readMachines(ctx)
	if err != nil {
		b.logger.WarnContext(ctx, "machine sizes unread; the sizes read before stand", "err", err)
	} else {
		b.machines = machines
	}
	b.settleLocked(ctx)
}

// encodePools returns the JSON that a grant row records for the pool definitions defs.
func encodePools(defs []pools.Pool) (string, error) {
	stored := make([]storedPool, 0, len(defs))
	for _, def := range defs {
		stored = append(stored, storedPool{
			Name: def.Name, Host: def.Host, Cap: def.Cap, Members: def.Members, Wake: def.Wake,
			WakeLimit: def.WakeLimit, Status: def.Status, StatusLimit: def.StatusLimit, Admit: def.Admit,
			AdmitLimit: def.AdmitLimit,
		})
	}
	encoded, err := json.Marshal(stored)
	if err != nil {
		return "", fmt.Errorf("encode pools of request: %w", err)
	}
	return string(encoded), nil
}

// checkLocked refuses a request that cannot be queued: one with no needs, a need its pool cannot meet, or a pool this
// broker cannot grant. It returns the definitions of the pools req needs, in need order, and req's needs, each naming
// the host of the request's definition of its pool. A request names its pool by name alone, and its definitions name
// one pool of each name: the pool of the host its definition names.
func (b *Broker) checkLocked(req Request) ([]pools.Pool, []Need, error) {
	if len(req.Needs) == 0 {
		return nil, nil, fmt.Errorf("request has no needs: %w", ErrBadNeed)
	}
	defs := make(map[string]pools.Pool, len(req.Pools))
	for _, def := range req.Pools {
		defs[def.Name] = def
	}
	needed := make([]pools.Pool, 0, len(req.Needs))
	needs := make([]Need, 0, len(req.Needs))
	for _, need := range req.Needs {
		def, ok := defs[need.Pool]
		if !ok {
			return nil, nil, fmt.Errorf("need of pool %q, which the request does not define: %w", need.Pool, ErrBadNeed)
		}
		if need.Count < 1 || need.Count > def.Cap || need.Count > len(def.Members) {
			return nil, nil, fmt.Errorf("need of %d from pool %q is outside 1 to %d: %w",
				need.Count, need.Pool, min(def.Cap, len(def.Members)), ErrBadNeed)
		}
		if !slices.ContainsFunc(needed, func(p pools.Pool) bool { return p.Name == def.Name }) {
			needed = append(needed, def)
		}
		needs = append(needs, Need{Host: def.Host, Pool: need.Pool, Count: need.Count})
	}
	for _, def := range needed {
		if err := b.refuseLocked(def, req.Host); err != nil {
			return nil, nil, err
		}
	}
	return needed, needs, nil
}

// refuseLocked refuses a pool this broker cannot grant for a request from host: one this broker does not admit for host
// (see admitsLocked), one defined differently from the pool of its host and name in use, or one with a member that
// another pool of its host in use holds. The pools of two hosts are two pools: a pool of another host never refuses it,
// whatever its definition and its members.
func (b *Broker) refuseLocked(def pools.Pool, host string) error {
	if !b.admitsLocked(def.Host, host) {
		return fmt.Errorf("pool %q is on host %q, which a request from %q cannot use: %w",
			def.Name, def.Host, host, ErrRefused)
	}
	if use, ok := b.pools[keyOf(def)]; ok && !use.def.Equal(def) {
		return fmt.Errorf("pool %q of host %q is defined differently from the one in use: %w",
			def.Name, def.Host, ErrRefused)
	}
	for key, use := range b.pools {
		if key.host != def.Host || key.name == def.Name {
			continue
		}
		for _, member := range def.Members {
			if slices.Contains(use.def.Members, member) {
				return fmt.Errorf("member %q of pool %q of host %q is in pool %q, which is in use: %w",
					member, def.Name, def.Host, key.name, ErrRefused)
			}
		}
	}
	return nil
}

// admitsLocked reports whether a request from host may use a pool on poolHost: the pool is on this broker's host, or it
// is on host, and Config.Hosts names host.
func (b *Broker) admitsLocked(poolHost, host string) bool {
	if poolHost == b.host {
		return true
	}
	_, named := b.hosts[host]
	return poolHost == host && named
}

// useLocked brings def's pool into use if it is not already. Its members start Unknown, and no command runs for them
// until a request waits on the pool (see startStatusesLocked).
func (b *Broker) useLocked(def pools.Pool) {
	if _, ok := b.pools[keyOf(def)]; ok {
		return
	}
	use := &poolUse{def: def, members: make(map[string]*memberRec, len(def.Members))}
	b.pools[keyOf(def)] = use
	for _, name := range def.Members {
		use.members[name] = &memberRec{name: name}
	}
}

// settleLocked runs after every change to the broker: it removes the ended grants the store still holds, starts the
// statuses that waiting requests need, then grants the requests Plan grants, prepares the members Plan reserves, asks for
// the lists that requests waiting for listing need (see askListsLocked), wakes the fleet's warden for the facts that hold
// (see fleetWakeLocked), sets the status deadlines the waiting requests need, and forgets the pools nothing uses. Plan
// judges the requests on the host samples, the settling runs, the granted runs and the machine sizes. It arms a retry
// when a grant is left ending, then wakes the warden for the facts that hold (see wardenLocked), judges the granted runs
// at their exceptional points (see judgeExceptionalLocked), and then samples the hosts (see sampleLocked). It does
// nothing once the broker is closed.
func (b *Broker) settleLocked(ctx context.Context) {
	if b.closed || b.Ruled() {
		return
	}
	b.endPendingLocked(ctx)
	b.startStatusesLocked(ctx)
	waiting := b.waitingViewsLocked()
	decision := Plan(
		b.poolViewsLocked(), waiting, b.hostViewsLocked(), b.settlingLocked(), b.runningLocked(),
		b.judgedMachinesLocked(),
	)
	b.recordReasonsLocked(decision.Waits)
	b.notifyMembersLocked()
	for _, refusal := range decision.Refused {
		b.failLocked(ctx, b.queuedLocked(refusal.Request),
			fmt.Errorf("%w: %w: %s", ErrRefused, ErrNoFit, refusal.Reason))
	}
	for _, assignment := range decision.Grants {
		b.grantLocked(ctx, assignment)
	}
	for _, reserved := range decision.Prepare {
		b.prepareLocked(ctx, reserved)
	}
	b.askListsLocked(waiting, decision.Waits)
	b.fleetWakeLocked()
	b.deadlinesLocked(ctx)
	b.forgetLocked()
	b.armEndingRetryLocked()
	b.wardenLocked()
	b.judgeExceptionalLocked(b.now())
	b.sampleLocked(ctx)
}

// startStatusesLocked starts the status of each member of each pool a queued request needs, when the member is free,
// no command runs for it, and its state is still Unknown. Plan never reserves an Unknown member, so a request that
// queues on a pool learns its members' states this way. A status ends in a settle, which sets the member's state, so
// no settle starts a second status of a member whose state is known.
func (b *Broker) startStatusesLocked(ctx context.Context) {
	for key, use := range b.pools {
		if !b.queuedNeedLocked(key) {
			continue
		}
		for _, memberName := range use.def.Members {
			member := use.members[memberName]
			if member.busy || member.grant != "" || member.state != Unknown {
				continue
			}
			b.startLocked(ctx, use, member, opStatus, use.def.Status, use.def.StatusLimit)
		}
	}
}

// armEndingRetryLocked arms the retry when a grant is left ending, that is, when the store refused to remove its row.
func (b *Broker) armEndingRetryLocked() {
	if len(b.ending) > 0 {
		b.armRetryLocked()
	}
}

// armRetryLocked arms the one retry of refused store writes, after storeRetry, unless one is armed or the broker is
// closed. The retry settles the broker again: see retryStore.
func (b *Broker) armRetryLocked() {
	if b.retryArmed || b.closed {
		return
	}
	b.retryArmed = true
	b.retryStop = b.afterFunc(storeRetry, b.retryStore)
}

// retryStore runs when the armed retry fires. It clears the armed flag and settles the broker, which removes the rows the
// store takes now and grants the requests it takes now. It does nothing once the broker is closed.
func (b *Broker) retryStore() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.retryArmed = false
	if b.closed {
		return
	}
	b.settleLocked(context.Background())
}

// deadlinesLocked sets the status deadlines of the members of the pools in use. A member a queued request needs, that
// is free, runs no command, and has a state other than Unknown, has a deadline armed unless one is. A member that is
// granted or runs a command, or whose pool no queued request needs, has its deadline stopped. Unknown members keep the
// immediate status startStatusesLocked gives them.
func (b *Broker) deadlinesLocked(ctx context.Context) {
	for key, use := range b.pools {
		needed := b.queuedNeedLocked(key)
		for _, memberName := range use.def.Members {
			member := use.members[memberName]
			switch {
			case !needed || member.grant != "" || member.busy:
				stopDeadlineLocked(member)
			case member.state != Unknown && member.deadline == nil:
				b.armDeadlineLocked(ctx, use, member)
			}
		}
	}
}

// armDeadlineLocked arms the status deadline of member, of use, after statusDeadline. The deadline runs its status on
// ctx, the context of the settle that arms it.
func (b *Broker) armDeadlineLocked(ctx context.Context, use *poolUse, member *memberRec) {
	arm := &deadlineArm{}
	arm.stop = b.afterFunc(statusDeadline, func() { b.fireDeadline(ctx, use, member, arm) })
	member.deadline = arm
}

// stopDeadlineLocked stops the status deadline of member, if one is armed.
func stopDeadlineLocked(member *memberRec) {
	if member.deadline != nil {
		member.deadline.stop()
		member.deadline = nil
	}
}

// fireDeadline runs when the status deadline arm of member, of use, fires. It clears the deadline if arm is still the
// member's, then starts the member's status when the broker is open, the pool is still in use, no grant holds the
// member, no command runs for it, and a queued request still needs its pool. Any other case starts nothing. The status
// runs on ctx and ends in a settle, which arms the deadline again while the request still waits.
func (b *Broker) fireDeadline(ctx context.Context, use *poolUse, member *memberRec, arm *deadlineArm) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if member.deadline != arm {
		return
	}
	member.deadline = nil
	if b.closed || b.pools[keyOf(use.def)] != use || member.grant != "" || member.busy ||
		!b.queuedNeedLocked(keyOf(use.def)) {
		return
	}
	b.startLocked(ctx, use, member, opStatus, use.def.Status, use.def.StatusLimit)
}

// admitKind returns the Kind that admission judges req by. A broker with no Sample reads no host state, so it judges no
// request by admission and admits by the pool rules alone, as it did before admission: the request has no Kind for it.
func (b *Broker) admitKind(req Request) Kind {
	if b.sampleHost == nil {
		return ""
	}
	return req.Kind
}

// Observe consumes injected destination samples independently of waiter-driven
// Sample. A ruled observation can wake the fleet even on an empty broker. It
// never calls settleLocked or changes a process watchdog's deadlines.
func (b *Broker) Observe(ctx context.Context, signal fleet.Signal) error {
	b.looks.mu.Lock()
	lanes, err := b.observeLocked(ctx, signal)
	b.looks.mu.Unlock()
	b.notifyLooks(ctx, lanes)
	return err
}

// sampleLocked starts first reads without waiting for the next tick. Only
// admission reads are allowed to satisfy an admission wait.
func (b *Broker) sampleLocked(ctx context.Context) {
	var first []string
	for _, host := range b.sampledHostsLocked() {
		_, seen := b.samples[host]
		_, extra := b.telemetry[host]
		if !seen && (!extra || b.admissionReadLocked(host)) {
			first = append(first, host)
		}
	}
	// A collection is reviewed once, but each individual admission needs
	// a reading begun after this request, even with a warm host cache.
	for _, entry := range b.waiting {
		if entry.series != nil && entry.seriesSample != 0 {
			first = append(first, entry.req.Host)
		}
	}
	b.startSamplesLocked(ctx, first)
	b.armSampleLocked(ctx)
}

// readHostsLocked returns the hosts whose state the broker reads for the waiting request entry: each host its needs
// name, and the machine it is judged on when that machine is this broker's own host or one Config.Hosts names. Only such
// a machine has a node agent to read, and a sized request judged on it waits until its state is read. A machine with no
// agent, such as a gate box, is never sampled for admission: it is judged by its stored
// size (see Plan). A request with routes also reads its candidate hosts (see routedHostsLocked), so a fixed host is
// heard before it is a candidate.
func (b *Broker) readHostsLocked(entry *waiter) []string {
	hosts := hostsOf(entry.req.Needs)
	if b.memberRequest(entry) && !slices.Contains(hosts, b.hostOr(entry.req.Host)) {
		hosts = append(hosts, b.hostOr(entry.req.Host))
	}
	machine := entry.expected.Machine
	if machine != "" && !slices.Contains(hosts, machine) {
		if _, followed := b.hosts[machine]; followed || machine == b.host {
			hosts = append(hosts, machine)
		}
	}
	return append(hosts, b.routedHostsLocked(entry.req)...)
}

// unsampledOfLocked returns the hosts entry is read on (see readHostsLocked) that no sample has read or failed on yet, in
// the order readHostsLocked gives them. A host whose sample failed has been sampled, and Plan judges it unread.
func (b *Broker) unsampledOfLocked(entry *waiter) []string {
	var hosts []string
	for _, host := range b.readHostsLocked(entry) {
		if _, ok := b.samples[host]; !ok && !slices.Contains(hosts, host) {
			hosts = append(hosts, host)
		}
	}
	return hosts
}

// admissionReadLocked is intentionally narrower than telemetry demand. A
// settled grant or owner hold is not a reason to rerun Plan or wake a judge.
func (b *Broker) admissionReadLocked(host string) bool {
	for _, entry := range b.waiting {
		if (b.admitKind(entry.req) != "" || b.memberRequest(entry)) && slices.Contains(b.readHostsLocked(entry), host) {
			return true
		}
	}
	for _, run := range b.settlingLocked() {
		if run.Host == host {
			return true
		}
	}
	return false
}

func (b *Broker) sampledHostsLocked() []string {
	var hosts []string
	for _, entry := range b.waiting {
		if b.sampleHost != nil {
			hosts = append(hosts, b.readHostsLocked(entry)...)
		}
		if b.remote.enabled(entry.expected.Machine) {
			hosts = append(hosts, entry.expected.Machine)
		}
	}
	live := b.liveLocked()
	for _, run := range b.countedLocked() {
		machine := b.countedOnLocked(run, live)
		if run.watch.machine != "" {
			machine, _, _ = strings.Cut(run.watch.machine, "/")
		}
		_, followed := b.hosts[machine]
		if b.remote.enabled(machine) || (b.sampleHost != nil && (machine == b.host || followed)) {
			hosts = append(hosts, machine)
		}
	}
	if b.sampleHost != nil {
		for _, run := range b.settlingLocked() {
			hosts = append(hosts, run.Host)
		}
		for key := range b.holds {
			hosts = append(hosts, b.hostOr(key.host))
		}
	}
	slices.Sort(hosts)
	return slices.Compact(hosts)
}

// armSampleLocked leaves exactly one timer while any destination is in demand.
func (b *Broker) armSampleLocked(ctx context.Context) {
	hosts := b.sampledHostsLocked()
	for name, cancel := range b.stopReads {
		if !slices.Contains(hosts, name) {
			cancel()
		}
	}
	if len(hosts) == 0 {
		b.stopSampleLocked()
		return
	}
	if b.sampleTimer != nil {
		return
	}
	arm := &sampleArm{}
	arm.stop = b.afterFunc(sampleInterval, func() { b.fireSample(ctx, arm) })
	b.sampleTimer = arm
}

// stopSampleLocked stops the armed sample, if one is armed.
func (b *Broker) stopSampleLocked() {
	if b.sampleTimer != nil {
		b.sampleTimer.stop()
		b.sampleTimer = nil
	}
}

// fireSample runs when the armed sample arm fires. It clears the arm if arm is still the broker's, starts a sample of each
// sampled host, and arms the next sample. Each sample ends in finishSample.
func (b *Broker) fireSample(ctx context.Context, arm *sampleArm) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.sampleTimer != arm {
		return
	}
	b.sampleTimer = nil
	if b.closed {
		return
	}
	b.startSamplesLocked(ctx, b.sampledHostsLocked())
	b.armSampleLocked(ctx)
}

// startSamplesLocked starts a sample of each host in hosts that no sample is in flight for. Each sample runs on its own
// goroutine, outside the broker's lock, and ends in finishSample.
func (b *Broker) startSamplesLocked(ctx context.Context, hosts []string) {
	for _, host := range hosts {
		if b.sampling[host] != 0 {
			continue
		}
		b.sampleSeq++
		b.sampling[host] = b.sampleSeq
		began := b.now()
		sampleCtx, cancel := context.WithCancel(ctx)
		b.stopReads[host] = cancel
		admission := b.admissionReadLocked(host)
		previous := b.lastSampleLocked(host).state.Sample
		b.commands.Go(func() {
			defer cancel()
			state, err := b.readDestination(sampleCtx, host, previous)
			b.finishSample(ctx, sampleCtx, host, began, state, err, admission)
		})
	}
}

// finishSample ends the sample of host, which began at began and read state or failed with err. A sample that read is
// kept with its time and with when it began, which is the earliest its reading can be from (see unseenLocked), and one
// that failed is kept with why, and with the run of failed samples it ends: a failed sample after a failed one
// keeps that one's unreadSince and names its time as unreadBefore. Then the broker settles, so Plan runs on the new state
// and the warden is woken for the requests that wait on an unread host (see unreadWaitsLocked), and the ended hook runs.
func (b *Broker) finishSample(
	ctx, sampleCtx context.Context,
	host string,
	began time.Time,
	state HostState,
	err error,
	admission bool,
) {
	b.mu.Lock()
	defer b.mu.Unlock()
	seq := b.sampling[host]
	delete(b.sampling, host)
	delete(b.stopReads, host)
	if b.ended != nil {
		defer b.ended()
	}
	if b.closed {
		return
	}
	if sampleCtx.Err() != nil {
		b.sampleLocked(ctx)
		return
	}
	admission = admission || b.admissionReadLocked(host)
	prev := b.lastSampleLocked(host)
	if admission {
		// Display-only polls must not contribute failed reads to an unread wake.
		prev = b.samples[host]
	}
	sampled := !prev.at.IsZero()
	sample := hostSample{at: b.now(), began: began, state: HostState{Sample: state.Sample}}
	if err != nil {
		sample.unread = err.Error()
		sample.unreadSince = sample.at
		if sampled && !prev.read {
			sample.unreadSince, sample.unreadBefore = prev.unreadSince, prev.at
		}
		b.logger.WarnContext(ctx, "host state unread; requests that need it wait", "host", host,
			"since", sample.unreadSince, "err", err)
	} else {
		sample.read, sample.state = true, state
		sample.gateSliceCPUPercent = gateSliceCPUPercent(prev, sample)
	}
	if !admission {
		b.telemetry[host] = sample
		return
	}
	if sampled && !prev.read && sample.read {
		b.memberRoomLocked(host)
	}
	delete(b.telemetry, host)
	b.samples[host] = sample
	b.sampledSeriesLocked(host, seq)
	b.settleLocked(ctx)
}

// gateSliceCPUPercent returns the gate slice's share of the host's CPU over the interval from the sample prev to the
// sample cur, as a percent: the usage the slice gained, over the host's CPUs times the interval. It is zero unless both
// samples read the host, the interval is positive, the host has CPUs, and the slice's usage did not fall, since a slice
// that was recreated counts again from zero.
func gateSliceCPUPercent(prev, cur hostSample) float64 {
	if !prev.read || !cur.read {
		return 0
	}
	// Only two legacy reports use broker time. Never splice a destination
	// counter interval onto a legacy baseline, or vice versa.
	elapsed := cur.at.Sub(prev.at)
	current, old := cur.state.Sample, prev.state.Sample
	if !legacyGateReport(current) || !legacyGateReport(old) {
		if !sameCounters(current, old) {
			return 0
		}
		elapsed = current.Observed.AsTime().Sub(old.Observed.AsTime())
	}
	if elapsed.Microseconds() <= 0 || cur.state.CPUs <= 0 || cur.state.GateSliceCPUUsec < prev.state.GateSliceCPUUsec {
		return 0
	}
	used := cur.state.GateSliceCPUUsec - prev.state.GateSliceCPUUsec
	return 100 * float64(used) / (float64(cur.state.CPUs) * float64(elapsed.Microseconds()))
}

// hostViewsLocked returns the latest sample of each host as Plan reads it, sorted by host name. A host whose state was not
// read is read as unread, with the reason.
func (b *Broker) hostViewsLocked() []HostView {
	views := make([]HostView, 0, len(b.samples))
	for _, host := range slices.Sorted(maps.Keys(b.samples)) {
		sample := b.samples[host]
		views = append(views, HostView{Host: host, State: sample.state, Read: sample.read, Unread: sample.unread})
	}
	return views
}

// settlingLocked returns the granted runs with a Kind that are settling, as Plan reads them, in grant id order. A run
// with no Kind for admission is not judged. A measured run settles until its scope's memory reaches its expected peak,
// and an unmeasured run until it ends, so each unmeasured run with a Kind is settling while it is granted. A run that
// was judged on another machine than its host, or that reported it runs on one, such as a gate box, does not settle on
// the host: its expected peak is that machine's to hold, from its grant on, and what it uses on the host is its scope's
// memory, which the host's available memory already counts. A run Restore kept settles the same way (see countedLocked).
func (b *Broker) settlingLocked() []Settling {
	var settling []Settling
	counted := b.countedLocked()
	live := b.liveLocked()
	for _, id := range slices.Sorted(maps.Keys(counted)) {
		run := counted[id]
		if b.admitKind(run.req) == "" {
			continue
		}
		host := b.hostOr(run.req.Host)
		if runsElsewhere(b.countedOnLocked(run, live), host) || runsElsewhere(run.watch.machine, host) {
			continue
		}
		current, seen := b.scopeMemoryLocked(host, run.req.Holder)
		if run.expected.Measured && seen && bytesOf(current) >= run.expected.PeakBytes {
			continue
		}
		settling = append(settling, Settling{
			Host: host, Grant: id, Expected: run.expected, Current: current, Seen: seen,
		})
	}
	return settling
}

// runningLocked returns the granted runs with a Kind for admission, as Plan reads them, in grant id order. Each counts
// on the machine countedOnLocked names, from its grant on: a run that later reports another machine still counts where
// it was granted. A run Restore kept counts from Restore, before its client reclaims it, as a run granted now does (see
// countedLocked). Each says whether the reading of its machine can show it yet (see unseenLocked).
func (b *Broker) runningLocked() []Running {
	var running []Running
	counted := b.countedLocked()
	live := b.liveLocked()
	for _, id := range slices.Sorted(maps.Keys(counted)) {
		run := counted[id]
		if b.admitKind(run.req) == "" || b.replacedLocked(run) {
			continue
		}
		machine := b.countedOnLocked(run, live)
		running = append(running, Running{
			Grant: id, Machine: machine, Expected: run.expected, Unseen: b.unseenLocked(machine, run),
		})
	}
	return running
}

// unseenLocked reports whether the reading of machine cannot show the granted run yet: machine has no sample read, or
// the one it has began no later than the run was granted. A sample reads its host after it begins, so one that began
// after the grant was taken after it, and one in flight at the grant may have read the host before it.
func (b *Broker) unseenLocked(machine string, run *waiter) bool {
	sample, ok := b.samples[machine]
	return !ok || !sample.read || !sample.began.After(run.grantedAt)
}

// countedLocked returns the granted runs admission counts, by grant id: the grants a call holds, and the grants Restore
// kept and their clients have yet to reclaim. A kept grant is judged as an attached one is, from its restore on, so a
// kept grant whose row stored no kind has none to count by until its reclaim names one (see adoptLocked).
func (b *Broker) countedLocked() map[string]*waiter {
	counted := maps.Clone(b.attached)
	maps.Copy(counted, b.detached)
	return counted
}

// runsElsewhere reports whether machine names another machine than host. machine is the machine a run reported as
// name/cpus (see gate-remote.sh's run info), or the name of the machine a run was judged on. A run that reported no
// machine, or was judged on none, runs on its host.
func runsElsewhere(machine, host string) bool {
	if machine == "" {
		return false
	}
	name, _, _ := strings.Cut(machine, "/")
	return name != host
}

// scopeMemoryLocked returns the memory.current of the scope of the run whose holder directory is holder, on host, as the
// host's latest sample read it, and whether that scope was seen. A run with no holder, and a host whose latest sample was
// not read, has no scope seen. The scope is the one whose unit name starts with the prefix holdScopePrefix, then the base
// name of holder and a dash.
func (b *Broker) scopeMemoryLocked(host, holder string) (uint64, bool) {
	sample, ok := b.samples[host]
	if !ok || !sample.read || holder == "" {
		return 0, false
	}
	prefix := holdScopePrefix + filepath.Base(holder) + "-"
	for _, unit := range slices.Sorted(maps.Keys(sample.state.Scopes)) {
		if strings.HasPrefix(unit, prefix) {
			return sample.state.Scopes[unit], true
		}
	}
	return 0, false
}

// poolViewsLocked returns the pools in use as Plan reads them, each with its members in declared order. A held member
// is read as unavailable, so Plan never reserves it.
func (b *Broker) poolViewsLocked() []PoolView {
	views := make([]PoolView, 0, len(b.pools))
	for _, use := range b.pools {
		view := PoolView{
			Host: use.def.Host, Name: use.def.Name, Cap: use.def.Cap,
			Members: make([]MemberView, 0, len(use.def.Members)),
		}
		for _, name := range use.def.Members {
			mr := use.members[name]
			state := mr.state
			if _, held := b.holds[memberKey{host: use.def.Host, name: name}]; held {
				state = Unavailable
			}
			view.Members = append(view.Members, MemberView{
				Name: name, State: state, Grant: mr.grant, Project: mr.project,
			})
		}
		views = append(views, view)
	}
	return views
}

// waitingViewsLocked returns the queued requests as Plan reads them, in arrival order. A requeued request waits for its
// client to reclaim it, and Plan sees no request behind it until then, so none of them is granted ahead of it.
func (b *Broker) waitingViewsLocked() []Waiting {
	views := make([]Waiting, 0, len(b.waiting))
	for _, entry := range b.waiting {
		if entry.unattached {
			break
		}
		kind := b.admitKind(entry.req)
		var candidates []Candidate
		var unlisted []string
		if kind != "" {
			candidates = b.candidatesLocked(entry.req)
			unlisted = b.unlistedLocked(candidates)
		}
		var unsampled []string
		if kind != "" {
			unsampled = b.unsampledOfLocked(entry)
		}
		candidates, pending := b.capacityDemandLocked(entry, candidates)
		views = append(views, Waiting{
			capacityPending: pending, RemoteOnly: entry.req.RemoteOnly,
			ID: entry.id, Project: entry.req.Project, Needs: entry.req.Needs, Kind: kind,
			Expected: entry.expected, Admitted: entry.admit.Request != "", Candidates: candidates,
			Unlisted: unlisted, Unsampled: unsampled,
		})
		b.memberViewLocked(&views[len(views)-1], entry)
	}
	return views
}

// recordReasonsLocked records on each queued request the reason the last Plan decision gave it and the machine it was
// judged on (see Wait). The reason is empty for a request the decision did not wait, granted or left unjudged. It runs
// after each Plan, so a request keeps the reason of the latest decision only.
func (b *Broker) recordReasonsLocked(waits []Wait) {
	reasons := make(map[string]Wait, len(waits))
	for _, wait := range waits {
		reasons[wait.Request] = wait
	}
	for _, entry := range b.waiting {
		wait := reasons[entry.id]
		entry.reason, entry.reasonOn = wait.Reason, wait.Machine
		if entry.reason != "" {
			entry.waitedFor = entry.reason
		}
	}
}

// prepareLocked starts the command that moves a member Plan reserved toward admitted. An asleep member is woken, and
// the settle that follows the wake admits it if a request still needs it. An awake member is admitted now. A member
// whose status runs is left alone, since Plan may reserve it while its state is still awake or asleep: that status ends
// in a settle, which prepares the member then.
func (b *Broker) prepareLocked(ctx context.Context, reserved Member) {
	use := b.pools[reserved.poolOf()]
	member := use.members[reserved.Name]
	if member.busy {
		return
	}
	if member.state == Asleep {
		member.state = Waking
		b.startLocked(ctx, use, member, opWake, use.def.Wake, use.def.WakeLimit)
		return
	}
	member.state = Admitting
	b.startLocked(ctx, use, member, opAdmit, use.def.Admit, use.def.AdmitLimit)
}

// grantLocked grants the members of assignment to the queued request it names. The grant is stored before the request
// is granted. A store that refuses the grant as busy leaves the request queued and its members free, and arms the retry
// that grants it again, and any other store error fails the request and leaves its members free.
func (b *Broker) grantLocked(ctx context.Context, assignment Assignment) {
	queued := b.queuedLocked(assignment.Request)
	// Revalidate before the first durable change, still under the placement lock.
	if queued == nil || b.closed {
		return
	}
	if !b.capacityAssignmentLocked(queued, assignment.Placed) {
		queued.reason = WaitCapacity
		return
	}
	id := rand.Text()
	stored := make([]store.GrantMember, 0, len(assignment.Members))
	for _, m := range assignment.Members {
		stored = append(stored, store.GrantMember{Host: m.Host, Pool: m.Pool, Member: m.Name})
	}
	clientStart := b.clientStartOf(ctx, queued.req)
	granted := b.now()
	expectation, encodeErr := encodeExpectation(queued.expected)
	if encodeErr != nil {
		b.failLocked(ctx, queued, fmt.Errorf("encode expectation of grant %s: %w", id, encodeErr))
		return
	}
	row := store.GrantRow{
		ID: id, Project: queued.req.Project, Holder: queued.req.Holder, Host: queued.req.Host,
		ClientHost: b.hostOr(queued.req.ClientHost),
		ClientPID:  queued.req.ClientPID, ClientStart: clientStart, Pools: queued.poolsJSON,
		Command: queued.req.Command, Members: stored, Granted: granted,
		Kind: string(queued.req.Kind), Expectation: expectation,
	}
	if err := b.storeMemberGrantLocked(ctx, queued, row); err != nil {
		if errors.Is(err, store.ErrWriterChanged) {
			b.logger.InfoContext(
				ctx,
				"Warden command series invalidated at grant",
				"request",
				queued.req.SignalID,
				"err",
				err,
			)
			b.revokeSeriesLocked(queued.series)
			queued.series = nil
			queued.req.Related = nil
			queued.reason = WaitWarden
			b.notifyMembersLocked()
			return
		}
		if store.Busy(err) {
			b.logger.WarnContext(ctx, "store grant refused busy; request kept queued", "grant", id,
				"project", queued.req.Project, "err", err)
			b.armRetryLocked()
			return
		}
		b.failLocked(ctx, queued, err)
		return
	}
	for _, m := range assignment.Members {
		member := b.pools[m.poolOf()].members[m.Name]
		member.grant = id
		member.project = queued.req.Project
	}
	queued.grant = &Grant{
		Provenance: proto.CloneOf(queued.req.Provenance),
		ID:         id,
		Members:    assignment.Members,
		Expected:   queued.expected,
		QueuedAt:   queued.queuedAt,
		GrantedAt:  granted,
		Placed:     assignment.Placed,
	}
	queued.placed = assignment.Placed
	queued.grant.releasedHost = b.countedOnLocked(queued, b.liveLocked())
	queued.grantedAt = granted
	queued.clientStart = clientStart
	queued.watch = watchedRun{}
	queued.stop = make(chan struct{})
	queued.requeued = make(chan struct{})
	b.attached[id] = queued
	b.listTakenLocked(assignment.Placed)
	b.dequeueLocked(ctx, queued)
	if b.normal != nil && queued.req.Kind != "" {
		b.readNormalLocked(ctx, queued)
	}
	close(queued.decided)
}

// clientStartOf returns the start time stored for the client of req's grant. A client this machine runs has the start
// time its /proc gives. A client whose /proc entry is unreadable is already gone: it is stored with start time 0, which no
// process has here, so the next restore ends its grant.
//
// A client on another host, whose start time this machine cannot read, is stored with start time 0, which asks that
// host whether the client's pid lives, whatever its start time (see fleethost.Host.ProcessAlive). A gate's client is
// this orreryd, which names no host, so its start time is read here.
func (b *Broker) clientStartOf(ctx context.Context, req Request) int64 {
	if b.clientRemote(req.ClientHost) {
		return 0
	}
	start, err := readStart(req.ClientPID)
	if err != nil {
		b.logger.WarnContext(ctx, "client start time unreadable", "client", req.ClientPID, "err", err)
		return 0
	}
	return start
}

// queuedLocked returns the queued request Plan named, or nil if it has already left.
func (b *Broker) queuedLocked(id string) *waiter {
	for _, entry := range b.waiting {
		if entry.id == id {
			return entry
		}
	}
	return nil
}

// failLocked ends the queued request queued with err, which its Acquire returns.
func (b *Broker) failLocked(ctx context.Context, queued *waiter, err error) {
	queued.err = err
	b.dequeueLocked(ctx, queued)
	close(queued.decided)
}

// dequeueLocked removes queued from the queue, if it is queued, and stops its exit watch. A request with a Kind that
// was queued also loses its fleet wait, since it is granted or leaves the queue for good. A removal the store refuses
// is logged, and the wait it leaves stays until a later removal of its key.
func (b *Broker) dequeueLocked(ctx context.Context, queued *waiter) {
	if queued.grant == nil {
		b.revokeSeriesLocked(queued.series)
	}
	queued.review.clear()
	queuedNow := slices.Contains(b.waiting, queued)
	b.waiting = slices.DeleteFunc(b.waiting, func(entry *waiter) bool { return entry == queued })
	b.unwatchLocked(queued)
	if b.Ruled() || !queuedNow || queued.req.Kind == "" {
		return
	}
	if err := b.store.RemoveFleetWait(ctx, fleetWaitKey(queued.req)); err != nil {
		b.logger.WarnContext(ctx, "fleet wait not removed", "project", queued.req.Project, "kind", queued.req.Kind,
			"err", err)
	}
}

// leave ends a call that is returning cause. A granted request ends its grant. A stopping one wakes the reclaims waiting
// on its stream, and is requeued at its place for its client to reclaim when its stop reruns it. A request still queued
// leaves the queue, unless it is a requeued one, which stays queued unattached for its client's next reclaim. The queue
// is then reconsidered. After Close it changes nothing and returns ErrClosed, so stored grants stay for the next broker.
func (b *Broker) leave(ctx context.Context, queued *waiter, cause error) error {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return ErrClosed
	}
	// End the stream under the protocol that owns it. A reattached grant
	// carries its reservation even when its original request predates rulings.
	if queued.req.Fleet != nil || (queued.grant != nil && queued.grant.Fleet != nil) {
		reasons, err := b.endStreamLocked(ctx, queued)
		b.mu.Unlock()
		if err == nil {
			b.notify(ctx, reasons)
		}
		return errors.Join(cause, err)
	}
	defer b.mu.Unlock()
	var endErr error
	switch {
	case queued.grant != nil:
		grant := queued.grant.ID
		endErr = b.releaseLocked(ctx, queued.grant)
		if series := queued.series; series != nil {
			if endErr != nil || len(series.remaining) == 0 {
				b.revokeSeriesLocked(series)
			}
			series.busy = false
			queued.series = nil
		}
		b.runEndedLocked(queued, grant)
		if queued.stopping {
			close(queued.requeued)
			if queued.reruns() {
				b.requeueLocked(ctx, queued)
			}
		}
		// A requeue took the loss of a run it requeues, so this forgets only the loss of a run that ends for good.
		delete(b.fleetWake.lost, grant)
	case queued.req.GrantID != "":
		queued.review.clear()
		queued.unattached = true
		b.watchLocked(ctx, queued)
	default:
		b.dequeueLocked(ctx, queued)
	}
	b.settleLocked(ctx)
	if endErr != nil {
		return errors.Join(cause, endErr)
	}
	return cause
}

// releaseLocked ends grant: it removes the grant from the store, then frees its members. When the store refuses the
// removal, a busy store among the causes, the grant is kept in ending and its members stay granted to it until a
// settle removes it (see endPendingLocked). Freeing them first would leave the store's row naming them, so every grant
// of one of them would fail at the store with ErrMemberGranted until the row was removed by hand.
func (b *Broker) releaseLocked(ctx context.Context, grant *Grant) error {
	delete(b.attached, grant.ID)
	if err := b.store.EndGrant(ctx, grant.ID); err != nil {
		b.ending[grant.ID] = grant
		return fmt.Errorf("end grant %s: %w", grant.ID, err)
	}
	b.freeLocked(grant)
	return nil
}

// freeLocked frees the members of grant, whose row the store no longer holds.
func (b *Broker) freeLocked(grant *Grant) {
	b.memberReleasedLocked(grant)
	for _, m := range grant.Members {
		member := b.pools[m.poolOf()].members[m.Name]
		member.grant = ""
		member.project = ""
	}
}

// endPendingLocked removes again, in id order, the row of each grant in ending, and frees the members of each grant the
// store no longer holds. It stops at the first removal the store refuses: the store still refuses writes, so the rest
// wait for the next settle.
func (b *Broker) endPendingLocked(ctx context.Context) {
	for _, id := range slices.Sorted(maps.Keys(b.ending)) {
		if err := b.store.EndGrant(ctx, id); err != nil {
			return
		}
		b.freeLocked(b.ending[id])
		delete(b.ending, id)
		b.logger.InfoContext(ctx, "ended grant removed after a retry", "grant", id)
	}
}

// requeueLocked puts the request of the stopped grant queued back in the queue at its arrival place, unattached and
// keyed by the grant's id, for its client's reclaim. The request is watched until its client reclaims it.
func (b *Broker) requeueLocked(ctx context.Context, queued *waiter) {
	queued.afterLoss = b.takeLossLocked(queued.grant.ID, queued.waitedFor)
	queued.req.GrantID = queued.grant.ID
	queued.grant = nil
	queued.restored = false
	queued.review.clear()
	queued.permits = nil
	queued.stopping = false
	queued.stopMembers = nil
	queued.ruling = nil
	queued.unattached = true
	queued.decided = make(chan struct{})
	b.insertWaitingLocked(queued)
	b.watchLocked(ctx, queued)
}

// insertWaitingLocked queues waiting in arrival order, before the first queued request that arrived after it, or at the
// same time and has a later seq.
func (b *Broker) insertWaitingLocked(waiting *waiter) {
	i := slices.IndexFunc(b.waiting, func(entry *waiter) bool {
		if c := entry.queuedAt.Compare(waiting.queuedAt); c != 0 {
			return c > 0
		}
		return entry.seq > waiting.seq
	})
	if i < 0 {
		b.waiting = append(b.waiting, waiting)
		return
	}
	b.waiting = slices.Insert(b.waiting, i, waiting)
}

// forgetLocked drops each pool that no queued request needs, no grant holds, and no member command runs for, and stops
// the status deadlines of its members.
func (b *Broker) forgetLocked() {
	for key, use := range b.pools {
		if use.running == 0 && !use.held() && !b.queuedNeedLocked(key) {
			for _, member := range use.members {
				stopDeadlineLocked(member)
			}
			delete(b.pools, key)
		}
	}
}

// queuedNeedLocked reports whether a queued request needs the pool key names.
func (b *Broker) queuedNeedLocked(key poolKey) bool {
	return slices.ContainsFunc(b.waiting, func(entry *waiter) bool {
		return slices.ContainsFunc(entry.req.Needs, func(n Need) bool { return n.poolOf() == key })
	})
}

// startLocked runs argv under limit as op's command for member of use, in its own goroutine. The caller has already set
// member to the state the command is in progress from, if it has one; a status keeps the state it finds. finish applies
// the outcome when the command ends.
func (b *Broker) startLocked(
	ctx context.Context, use *poolUse, member *memberRec, op operation, argv []string, limit time.Duration,
) {
	cmdCtx, cancel := context.WithCancel(ctx)
	b.seq++
	cmd := command{id: b.seq, use: use, member: member, op: op}
	b.cancels[cmd.id] = cancel
	use.running++
	member.busy = true
	env := append(slices.Clone(b.environ), "ORRERY_POOL="+use.def.Name, "ORRERY_MEMBER="+member.name)
	b.commands.Go(func() {
		outcome, err := RunCommand(cmdCtx, argv, limit, env)
		b.finish(ctx, cmd, outcome, err)
	})
}

// finish ends member command cmd with its outcome: it releases the command's context, sets the member to the state the
// outcome leaves it in, and settles the broker.
func (b *Broker) finish(ctx context.Context, cmd command, outcome Outcome, err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.cancels[cmd.id]()
	delete(b.cancels, cmd.id)
	cmd.use.running--
	cmd.member.busy = false
	cmd.member.state = settledState(cmd.op, cmd.member.state, outcome)
	if cmd.member.state == Unavailable {
		b.logger.WarnContext(ctx, "member unavailable",
			"host", cmd.use.def.Host, "pool", cmd.use.def.Name, "member", cmd.member.name, "err", err)
	}
	b.settleLocked(ctx)
	if b.ended != nil {
		b.ended()
	}
}

// settledState is the state a member command leaves its member in. prior is the member's state before the command
// ended. A status that exits 0 leaves an admitted member admitted and any other member awake. A status that exits
// nonzero leaves its member asleep, unless the member was unavailable, which only a status that exits 0 changes. A wake
// that exits 0 leaves its member awake, and an admit that exits 0 leaves it admitted. Any command that fails to start,
// passes its limit, or exits nonzero when it should not leaves its member unavailable.
func settledState(op operation, prior MemberState, outcome Outcome) MemberState {
	switch {
	case outcome == Succeeded && op == opAdmit:
		return Admitted
	case op == opStatus && outcome == Succeeded && prior == Admitted:
		return Admitted
	case outcome == Succeeded:
		return Awake
	case op == opStatus && outcome == Exited && prior != Unavailable:
		return Asleep
	default:
		return Unavailable
	}
}

// requestSize keeps measured costs and machine placement, and fills only missing dimensions.
// A utilization measurement is not a count of physical devices.
func requestSize(req Request, expected Expectation) Expectation {
	provenance := req.Provenance
	if provenance == nil && req.Submitted == nil {
		return startingOf(req.Starting, expected)
	}
	if provenance == nil {
		provenance = new(fleetv1.FleetProvenance)
	}
	if provenance.Sizing == nil {
		fleet.Size(&fleetv1.FleetRequest{Provenance: provenance, Submitted: req.Submitted, Prior: req.Prior})
	}
	dimensions := provenance.Sizing
	applyHistoryAndFloors(provenance, expected, req.Starting)
	expected.PeakBytes = dimensions.GetRamBytes()
	expected.VRAMBytes = dimensions.GetVramBytes()
	expected.GPU = max(expected.GPU, req.Starting.GPU, float64(dimensions.GetGpuCount()))
	if dimensions.CpuCores != nil && (!expected.Measured || expected.Cores() != dimensions.GetCpuCores()) {
		expected.CPUUsec = int64(math.Round(dimensions.GetCpuCores() * startingWorkUsec))
		expected.WorkUsec = startingWorkUsec
	}
	expected.Measured = expected.Measured || !req.Starting.IsZero() || proto.Size(dimensions) > 0
	return expected
}

func applyHistoryAndFloors(provenance *fleetv1.FleetProvenance, expected Expectation, floor Requirement) {
	const cpuKey, ramKey, vramKey = "cpu_cores", "ram_bytes", "vram_bytes"
	const history, minimum, processHistory = "history", "minimum", "process_history"
	dimensions := provenance.Sizing
	if provenance.SizingSources == nil {
		provenance.SizingSources = map[string]string{}
	}
	if expected.Measured {
		// The older process ledger is not an execution sample from the same
		// environment. Keep its admission sizing where no comparable figure
		// or pinned floor is available; never present it as a prior pair.
		canFill := func(name string) bool {
			source := provenance.SizingSources[name]
			return source != history && source != minimum
		}
		if canFill(cpuKey) {
			dimensions.CpuCores = proto.Float64(expected.Cores())
			provenance.SizingSources[cpuKey] = processHistory
		}
		if canFill(ramKey) {
			dimensions.RamBytes = proto.Int64(expected.PeakBytes)
			provenance.SizingSources[ramKey] = processHistory
		}
		if expected.VRAMBytes > 0 && canFill(vramKey) {
			dimensions.VramBytes = proto.Int64(expected.VRAMBytes)
			provenance.SizingSources[vramKey] = processHistory
		}
	}

	if floor.Cores > dimensions.GetCpuCores() {
		dimensions.CpuCores = &floor.Cores
		provenance.SizingSources[cpuKey] = minimum
	}
	if floor.MemBytes > dimensions.GetRamBytes() {
		dimensions.RamBytes = &floor.MemBytes
		provenance.SizingSources[ramKey] = minimum
	}
	if floor.VRAMBytes > dimensions.GetVramBytes() {
		dimensions.VramBytes = &floor.VRAMBytes
		provenance.SizingSources[vramKey] = minimum
	}
}

// comparisonText is a bounded projection for the host and fleet judges, with no raw telemetry.
func (req Request) comparisonText() string {
	if req.Provenance == nil {
		return ""
	}
	text := fmt.Sprintf("Submitted %s; sizing sources %v.", req.Submitted, req.Provenance.SizingSources)
	if len(req.Prior) > 0 {
		text += " Prior " + fleet.PairText(req.Prior[0])
	}
	return text + "\n"
}
