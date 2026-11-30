// Package grants owns the grant broker of a host: the queue of requests waiting for members of pools, the grants that
// hold members, the state of each member, the owner holds, and the store that Restore reloads them from. A member's
// status runs while a request waits on its pool, RunCommand runs the member commands without a shell, and Status
// reports the pools in use and the holds. Plan decides which waiting requests are granted members of pools, and which
// members to wake for the requests that are not yet covered. Plan is a pure function: it reads the pools and the
// waiting requests and returns a Decision, with no I/O, goroutines, or clock.
package grants

import "slices"

// MemberState is the state of a pool member as the broker last recorded it.
type MemberState int

// Member states. Unknown and Unavailable members are never reserved.
const (
	Unknown MemberState = iota
	Asleep
	Awake
	Waking
	Admitting
	Admitted
	Unavailable
)

// Member names one member of one pool. Host is the host the pool's definition names: pools of two hosts are two pools,
// and their members two members, even when they share a name.
type Member struct {
	Host string
	Pool string
	Name string
}

// MemberView is a member as the broker records it. Grant and Project are empty when the member is free; otherwise
// Grant names the grant holding it and Project is the project that grant belongs to.
type MemberView struct {
	Name    string
	State   MemberState
	Grant   string
	Project string
}

// PoolView is a pool, named by its host and its name, with its cap on the members one project may hold from it at once,
// and its members in declared order.
type PoolView struct {
	Host    string
	Name    string
	Cap     int
	Members []MemberView
}

// Need asks for Count members of the pool named Pool on Host. A request names its pool by name alone, and the broker
// sets Host from the request's definition of that pool.
type Need struct {
	Host  string
	Pool  string
	Count int
}

// Waiting is a request for members from Project, made of Needs in order. Kind is what the request runs for, and Host is
// the host its processes run on, empty or the broker's own host for a local request. Expected is what it is expected to
// cost.
type Waiting struct {
	ID       string
	Project  string
	Needs    []Need
	Kind     Kind
	Host     string
	Expected Expectation
}

// Assignment grants Members to the request named Request.
type Assignment struct {
	Request string
	Members []Member
}

// Kind is what a request runs for. The empty Kind is a request orreryd did not launch, such as orrery run or orrery
// gate from a shell; admission leaves it to the pool rules alone.
type Kind string

// KindCapture is a request for a capture.
const KindCapture Kind = "capture"

// KindNodeCheck is a request for a node check.
const KindNodeCheck Kind = "node check"

// KindStepGate is a request for a step gate.
const KindStepGate Kind = "step gate"

// Expectation is what a request's command is expected to cost: its peak memory in bytes and its CPU time in
// microseconds. Measured reports whether PeakBytes and CPUUsec were measured.
type Expectation struct {
	PeakBytes int64
	CPUUsec   int64
	Measured  bool
}

// HostState is a host's state as its node agent samples it. PressureRead is false when the host has no
// /proc/pressure/memory. MemTotal and MemAvailable are in bytes. GateSliceCPUUsec and GateSliceMemory are the gate
// slice's cpu.stat usage_usec and memory.current, and Scopes holds each scope unit under the slice by name, with its
// memory.current.
type HostState struct {
	PressureSomeAvg10 float64           `json:"pressureSomeAvg10"`
	PressureRead      bool              `json:"pressureRead"`
	MemTotal          uint64            `json:"memTotal"`
	MemAvailable      uint64            `json:"memAvailable"`
	CPUs              int               `json:"cpus"`
	GateSliceCPUUsec  uint64            `json:"gateSliceCpuUsec"`
	GateSliceMemory   uint64            `json:"gateSliceMemory"`
	Scopes            map[string]uint64 `json:"scopes"`
}

// HostView is a host's state as the broker holds it. Read reports whether State was read, and Unread says why it was
// not.
type HostView struct {
	Host   string
	State  HostState
	Read   bool
	Unread string
}

// Settling is a grant whose memory is still settling on Host. Current is its memory now, Expected is what its command
// is expected to cost, and Seen reports whether Current has been read.
type Settling struct {
	Host     string
	Grant    string
	Expected Expectation
	Current  uint64
	Seen     bool
}

// WaitReason is why a waiting request is not granted yet.
type WaitReason string

// Reasons a request waits.
const (
	WaitMemory      WaitReason = "memory"
	WaitMemoryStall WaitReason = "memory stall"
	WaitCap         WaitReason = "cap"
	WaitSettling    WaitReason = "settling"
	WaitMembers     WaitReason = "members"
	WaitHostUnread  WaitReason = "host unread"
)

// Wait says why the request named Request waits.
type Wait struct {
	Request string
	Reason  WaitReason
}

// Decision is the outcome of Plan: the requests granted members, the members to wake for the rest, and why requests
// wait.
type Decision struct {
	Grants  []Assignment
	Prepare []Member
	Waits   []Wait
}

// poolProject keys the members one project has reserved from one pool during a Plan call.
type poolProject struct {
	pool    poolKey
	project string
}

// poolKey names a pool: the host its definition names, and its name. Pools of two hosts are two pools, each with its own
// members, even when they share a name.
type poolKey struct {
	host string
	name string
}

// Plan decides which waiting requests are granted members and which members to prepare, given the pools and the
// waiting requests in arrival order. A request is taken in turn. If its project, counting the members it holds and
// the members reserved for it earlier in the call, would pass a pool's cap with the request's needs, the request
// reserves nothing. Otherwise each need reserves free members not reserved by an earlier request, in the order
// admitted, then waking or admitting, then awake, then asleep, declared order within each. A request whose every need
// is covered by admitted members is granted all its members at once, in need order. Any other request prepares its
// reserved awake and asleep members. Unknown and unavailable members are never reserved, and a pool absent from pools
// has no members and a cap of zero. Plan does not read hosts or settling yet, and returns no Waits.
func Plan(pools []PoolView, waiting []Waiting, hosts []HostView, settling []Settling) Decision {
	byKey := make(map[poolKey]PoolView, len(pools))
	for _, p := range pools {
		byKey[poolKey{host: p.Host, name: p.Name}] = p
	}
	reserved := make(map[Member]bool)
	reservedFor := make(map[poolProject]int)
	var decision Decision
	for _, request := range waiting {
		if overCap(byKey, request, reservedFor) {
			continue
		}
		var members, prepare []Member
		granted := true
		for _, needed := range request.Needs {
			pool := poolKey{host: needed.Host, name: needed.Pool}
			picked := pick(byKey[pool], size(needed), reserved)
			admitted := 0
			for _, mv := range picked {
				member := Member{Host: needed.Host, Pool: needed.Pool, Name: mv.Name}
				members = append(members, member)
				switch mv.State {
				case Admitted:
					admitted++
				case Awake, Asleep:
					prepare = append(prepare, member)
				case Unknown, Waking, Admitting, Unavailable:
					// Waking and admitting members are already on their way, so they are reserved but not prepared.
					// Unknown and unavailable members are never reserved.
				}
			}
			if admitted < size(needed) {
				granted = false
			}
			key := poolProject{pool: pool, project: request.Project}
			reservedFor[key] += len(picked)
		}
		if granted {
			decision.Grants = append(decision.Grants, Assignment{Request: request.ID, Members: members})
			continue
		}
		decision.Prepare = append(decision.Prepare, prepare...)
	}
	return decision
}

// overCap reports whether the project of request, counting the members it holds from each pool and the members
// reserved for it earlier in the call, would pass a pool's cap with the counts of request's needs.
func overCap(pools map[poolKey]PoolView, request Waiting, reservedFor map[poolProject]int) bool {
	demand := make(map[poolKey]int, len(request.Needs))
	for _, needed := range request.Needs {
		demand[poolKey{host: needed.Host, name: needed.Pool}] += size(needed)
	}
	for pool, want := range demand {
		view := pools[pool]
		key := poolProject{pool: pool, project: request.Project}
		total := heldBy(view, request.Project) + reservedFor[key] + want
		if total > view.Cap {
			return true
		}
	}
	return false
}

// heldBy counts the members of p that a grant holds for project.
func heldBy(p PoolView, project string) int {
	count := 0
	for _, mv := range p.Members {
		if mv.Grant != "" && mv.Project == project {
			count++
		}
	}
	return count
}

// size is the number of members a need asks for. A negative count asks for none, so it cannot offset another need.
func size(n Need) int {
	return max(n.Count, 0)
}

// pick reserves up to n members of view that are free and not already reserved, in the order admitted, then waking or
// admitting, then awake, then asleep. Members keep their declared order within each state. It marks each member it
// picks in reserved and returns the picks in order.
func pick(view PoolView, n int, reserved map[Member]bool) []MemberView {
	var picked []MemberView
	for _, states := range [][]MemberState{{Admitted}, {Waking, Admitting}, {Awake}, {Asleep}} {
		for _, mv := range view.Members {
			if len(picked) == n {
				return picked
			}
			member := Member{Host: view.Host, Pool: view.Name, Name: mv.Name}
			if !slices.Contains(states, mv.State) || mv.Grant != "" || reserved[member] {
				continue
			}
			reserved[member] = true
			picked = append(picked, mv)
		}
	}
	return picked
}
