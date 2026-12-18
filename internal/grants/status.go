package grants

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/hosts"
)

// Status is a snapshot of the broker: the pools in use, every owner hold, the last sample of each host, and the classes
// the classes file names, in file order. ClassesErr is why the classes file did not load, empty when it loaded or is
// missing. ListErrs holds, by class name, why the last list of each launched class failed, for the classes whose last
// list failed; it is nil when none did.
type Status struct {
	Pools      []PoolStatus
	Holds      []HoldStatus
	Hosts      []HostSample
	Classes    []hosts.Class
	ClassesErr string
	ListErrs   map[string]string
}

// HostSample is a host's state as the broker last sampled it, at At. Read and Unread say whether State was read and,
// when it was not, why. UnreadSince is when the first of the failed samples that run up to this one was taken, so the
// host's state has not been read since then, and it is zero when State was read. GateSliceCPUPercent is the gate slice's share of the
// host's CPU over the interval between the host's last two samples, as a percent, and zero when those two samples give
// no share (see gateSliceCPUPercent).
type HostSample struct {
	Host                string
	At                  time.Time
	Read                bool
	Unread              string
	UnreadSince         time.Time
	State               HostState
	GateSliceCPUPercent float64
}

// PoolStatus is a pool in use: the host its definition names, its name, its cap, its members in declared order, and the
// requests waiting for it in queue order.
type PoolStatus struct {
	Host    string
	Name    string
	Cap     int
	Members []MemberStatus
	Waiters []WaiterStatus
}

// MemberStatus is a member of a pool in use as the broker records it. Holder is the grant holding the member, nil when
// no grant holds it, and HeldSince is when an owner hold was placed on it, zero when it is not held.
type MemberStatus struct {
	Name      string
	State     MemberState
	Holder    *Holder
	HeldSince time.Time
}

// Holder is the grant holding a member: its id, the project and client it belongs to, the command it runs, when it was
// stored, and whether a hold is stopping it.
type Holder struct {
	GrantID   string
	Project   string
	ClientPID int
	Command   []string
	Since     time.Time
	Stopping  bool
}

// WaiterStatus is a request waiting for a pool. Position counts from 1 over the whole queue, Count is the members the
// request needs from the pool, and Since is when the request queued. Reason is why the request waits, and Expected is
// what it is expected to cost.
type WaiterStatus struct {
	// CommandID joins a daemon command to its step watch, even when argv repeats.
	CommandID string `json:"-"`
	Position  int
	Project   string
	Command   []string
	Count     int
	Since     time.Time
	Reason    WaitReason
	Expected  Expectation

	// MemberRejection explains an unresolved answer without changing Reason.
	MemberRejection string `json:"memberRejection,omitempty"`
}

// ReasonText includes any retained correction for the caller.
func (w WaiterStatus) ReasonText() string {
	return cmp.Or(w.MemberRejection, string(w.Reason))
}

// HoldStatus is an owner hold on a member of a host, and when it was placed.
type HoldStatus struct {
	Host   string
	Member string
	Since  time.Time
}

// Status returns a snapshot of the pools in use, sorted by name then host, of every owner hold, sorted by member then
// host, and of the last sample of each host, sorted by host. It reads under the broker's lock and changes nothing.
func (b *Broker) Status() Status {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.statusLocked()
}

func (b *Broker) statusLocked() Status {
	var status Status
	pools := slices.SortedFunc(maps.Keys(b.pools), func(x, y poolKey) int {
		return cmp.Or(cmp.Compare(x.name, y.name), cmp.Compare(x.host, y.host))
	})
	for _, key := range pools {
		status.Pools = append(status.Pools, b.poolStatusLocked(b.pools[key]))
	}
	holds := slices.SortedFunc(maps.Keys(b.holds), func(x, y memberKey) int {
		return cmp.Or(cmp.Compare(x.name, y.name), cmp.Compare(x.host, y.host))
	})
	for _, key := range holds {
		status.Holds = append(status.Holds, HoldStatus{Host: key.host, Member: key.name, Since: b.holds[key]})
	}
	latest := maps.Clone(b.samples)
	maps.Copy(latest, b.telemetry)
	for _, host := range slices.Sorted(maps.Keys(latest)) {
		status.Hosts = append(status.Hosts, hostSampleStatus(host, latest[host]))
	}
	status.Classes = slices.Clone(b.fleet.classes)
	status.ClassesErr = b.fleet.classesErr
	status.ListErrs = b.listErrsLocked()
	return status
}

// hostSampleStatus returns the last sample of host as Status reports it.
func hostSampleStatus(host string, sample hostSample) HostSample {
	sample.state.Sample = proto.CloneOf(sample.state.Sample)
	sample.state.Scopes = maps.Clone(sample.state.Scopes)
	at := sample.at
	if received := sample.state.Sample.GetReceived(); received.IsValid() {
		at = received.AsTime()
	}
	return HostSample{
		Host: host, At: at, Read: sample.read, Unread: sample.unread, UnreadSince: sample.unreadSince,
		State: sample.state, GateSliceCPUPercent: sample.gateSliceCPUPercent,
	}
}

// poolStatusLocked returns the status of a pool in use: its members in declared order, each with the state the broker
// records, its holder and its hold, and the queued requests that need the pool, in queue order.
func (b *Broker) poolStatusLocked(use *poolUse) PoolStatus {
	ps := PoolStatus{
		Host: use.def.Host, Name: use.def.Name, Cap: use.def.Cap,
		Members: make([]MemberStatus, 0, len(use.def.Members)),
	}
	for _, name := range use.def.Members {
		mr := use.members[name]
		member := MemberStatus{Name: name, State: mr.state}
		if mr.grant != "" {
			member.Holder = b.holderStatusLocked(mr.grant)
		}
		member.HeldSince = b.holds[memberKey{host: use.def.Host, name: name}]
		ps.Members = append(ps.Members, member)
	}
	for i, entry := range b.waiting {
		count := countFor(entry.req.Needs, keyOf(use.def))
		if count == 0 {
			continue
		}
		var commandID string
		if entry.req.Kind == KindCommand {
			commandID = entry.req.Ref
		}
		ps.Waiters = append(ps.Waiters, WaiterStatus{
			MemberRejection: entry.memberRejection(),
			CommandID:       commandID,
			Position:        i + 1, Project: entry.req.Project, Command: slices.Clone(entry.req.Command),
			Count: count, Since: entry.queuedAt, Reason: entry.reason, Expected: entry.expected,
		})
	}
	return ps
}

// holderStatusLocked returns the holder of the grant with id. A member names a grant the broker holds, or an ended grant
// whose row the store has yet to remove, which no call holds. A lookup that finds no holder, for an ended grant or a
// failure of the broker's bookkeeping, is reported by id alone rather than dereferenced.
func (b *Broker) holderStatusLocked(id string) *Holder {
	owner := b.holderLocked(id)
	if owner == nil {
		return &Holder{GrantID: id}
	}
	return &Holder{
		GrantID:   id,
		Project:   owner.req.Project,
		ClientPID: owner.req.ClientPID,
		Command:   slices.Clone(owner.req.Command),
		Since:     owner.grantedAt,
		Stopping:  owner.stopping,
	}
}

// countFor returns how many members the needs ask from the pool key names, which is zero when they ask for none.
func countFor(needs []Need, key poolKey) int {
	count := 0
	for _, need := range needs {
		if need.poolOf() == key {
			count += need.Count
		}
	}
	return count
}

// String returns the name of the state as the API reports it.
func (s MemberState) String() string {
	switch s {
	case Unknown:
		return "unknown"
	case Asleep:
		return "asleep"
	case Awake:
		return "awake"
	case Waking:
		return "waking"
	case Admitting:
		return "admitting"
	case Admitted:
		return "admitted"
	case Unavailable:
		return "unavailable"
	default:
		return fmt.Sprintf("MemberState(%d)", int(s))
	}
}
