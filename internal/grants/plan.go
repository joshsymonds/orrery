// Package grants owns the grant broker of a host: the queue of requests waiting for members of pools, the grants that
// hold members, the state of each member, the owner holds, and the store that Restore reloads them from. A member's
// status runs while a request waits on its pool, RunCommand runs the member commands without a shell, and Status
// reports the pools in use and the holds. Plan decides which waiting requests are granted members of pools, and which
// members to wake for the requests that are not yet covered. Plan is a pure function: it reads the pools, the hosts,
// the settling runs, the granted runs, the machine sizes and the waiting requests and returns a Decision, with no I/O,
// goroutines, or clock.
package grants

import (
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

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
// cost. Admitted is set when a ruling admits the request on the machines it is judged on, whatever room they have (see
// Admit). Candidates lists the places the request may run, in the order its routes give them; it is empty when
// the request has no routes. A request with Candidates is judged on each candidate's machine, not on the machine its
// expectation names (see admit). Unlisted names the launched classes among Candidates whose machines are not listed
// since a run last went to one of their instances, so an idle instance of one waits for its list (see place).
// Unsampled lists the hosts the request is read on that no sample has read or failed on yet; the request is not
// refused while any is listed (see refusal).
type Waiting struct {
	needsReview bool
	RemoteOnly  bool
	ID          string
	Project     string
	Needs       []Need
	Kind        Kind
	Host        string
	Expected    Expectation
	Admitted    bool
	Candidates  []Candidate
	Unlisted    []string
	Unsampled   []string
	// A managed route awaiting Warden is neither a local fallback nor a no-fit refusal.
	capacityPending bool
}

// An empty set of eligible remote machines must wait for capacity. Treating
// it like an unrouted request here would grant it on the requesting host.
func (w Waiting) awaitingCapacity() bool {
	return w.capacityPending || (w.RemoteOnly && len(w.Candidates) == 0)
}

// Assignment grants Members to the request named Request. Placed is the candidate the grant runs on, zero when the
// request has no routes or no Kind (such a request is planned as it always was).
type Assignment struct {
	Request string
	Members []Member
	Placed  Candidate
}

// Candidate is a place a request may run. Machine is the machine it counts on, with no /cpus suffix. Runner is the
// runner the place is reached through, empty for the requesting host. Address is the address the place is reached at.
// Class is the class the machine belongs to, empty for the requesting host, and Instance is the instance of a launched
// class's machine, empty otherwise.
type Candidate struct {
	Machine  string
	Runner   string
	Address  string
	Class    string
	Instance string
	// permit pins a managed candidate through Plan and publication, even across name reuse.
	permit *capacityPermit
}

// Kind is what a request runs for. The empty Kind is a request orreryd did not launch, such as orrery run or orrery
// gate from a shell; admission leaves it to the pool rules alone.
type Kind string

// KindCapture is a request for a capture.
const KindCapture Kind = "capture"

// KindCommand is a request for a command run, which orreryd runs for orrery command run.
const KindCommand Kind = "command"

// KindNodeCheck is a request for a node check.
const KindNodeCheck Kind = "node check"

// KindStepGate is a request for a step gate.
const KindStepGate Kind = "step gate"

// Expectation is what a request's command is expected to cost: its peak memory in bytes, its CPU time in microseconds and
// its wall-clock run time in microseconds. Measured reports whether PeakBytes and CPUUsec were measured, or declared by a
// request's starting requirement (see startingOf). RunUsec is the measured wall-clock run time, and it is zero when the
// run time was not measured. WorkUsec is the command's own run
// time a box reported, and it is zero when none was reported. Machine is the name of the machine the request is judged
// on, with no /cpus suffix; empty means each host the request's needs name. GPU is the GPUs the command is expected to
// keep busy and VRAMBytes its video memory in bytes, both zero when not measured. Instance is the instance of a
// launched class's machine that the command's newest run reported, empty when none did. StallPointUsec is the largest
// longest stall, in microseconds, among the newest 10 passing runs of the command that recorded one, and StallPointRuns
// is how many runs that is; both are zero when none did.
type Expectation struct {
	PeakBytes      int64   `json:"peakBytes"`
	CPUUsec        int64   `json:"cpuUsec"`
	RunUsec        int64   `json:"runUsec"`
	WorkUsec       int64   `json:"workUsec"`
	Measured       bool    `json:"measured"`
	Machine        string  `json:"machine"`
	GPU            float64 `json:"gpu,omitempty"`
	VRAMBytes      int64   `json:"vramBytes,omitempty"`
	Instance       string  `json:"instance,omitempty"`
	StallPointUsec int64   `json:"stallPointUsec,omitempty"`
	StallPointRuns int     `json:"stallPointRuns,omitempty"`
}

// Cores is the number of cores the command was expected to keep busy: its CPU time over WorkUsec when WorkUsec is set,
// else over RunUsec when that is set, else zero.
func (e Expectation) Cores() float64 {
	switch {
	case e.WorkUsec > 0:
		return float64(e.CPUUsec) / float64(e.WorkUsec)
	case e.RunUsec > 0:
		return float64(e.CPUUsec) / float64(e.RunUsec)
	default:
		return 0
	}
}

// HostState is a host's state as its node agent samples it. PressureRead is false when the host has no
// /proc/pressure/memory. MemTotal and MemAvailable are in bytes. BusyCPUs is the number of the host's CPUs in use
// between its node agent's last two /proc/stat samples, and zero when none was read. GateSliceCPUUsec and
// GateSliceMemory are the gate slice's cpu.stat usage_usec and memory.current, and Scopes holds each scope unit under
// the slice by name, with its memory.current. GPUs is the host's GPU count, GPUBusy the GPUs in use, and VRAMBytes and
// VRAMUsed the GPUs' video memory and the part of it in use, in bytes; each is zero when the host has none.
type HostState struct {
	Sample            *fleetv1.FleetSample `json:"sample,omitempty"`
	PressureSomeAvg10 float64              `json:"pressureSomeAvg10"`
	PressureRead      bool                 `json:"pressureRead"`
	MemTotal          uint64               `json:"memTotal"`
	MemAvailable      uint64               `json:"memAvailable"`
	CPUs              int                  `json:"cpus"`
	BusyCPUs          float64              `json:"busyCpus"`
	GateSliceCPUUsec  uint64               `json:"gateSliceCpuUsec"`
	GateSliceMemory   uint64               `json:"gateSliceMemory"`
	Scopes            map[string]uint64    `json:"scopes"`
	GPUs              int                  `json:"gpus,omitempty"`
	GPUBusy           float64              `json:"gpuBusy,omitempty"`
	VRAMBytes         uint64               `json:"vramBytes,omitempty"`
	VRAMUsed          uint64               `json:"vramUsed,omitempty"`
}

// HostView is a host's state as the broker holds it. Read reports whether State was read, and Unread says why it was
// not. A host no sample has read or failed on yet has no view (see Waiting.Unsampled).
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

// Running is a granted run with a Kind, as judged at its grant. Machine is the machine the run counts on, from its
// grant on: the machine its expectation names, else the host its request names. Unseen is set while no reading of
// Machine has been taken since the run was granted, so the reading Plan judges by cannot show the run yet.
type Running struct {
	Grant    string
	Machine  string
	Expected Expectation
	Unseen   bool
}

// MachineSize is a machine's size as fleet_machines keeps it: its CPUs and its memory in bytes. Machine names it with
// no /cpus suffix. GPUs and VRAMBytes are the machine's GPU count and video memory in bytes, zero when it has none.
type MachineSize struct {
	Machine   string
	CPUs      int
	MemBytes  int64
	GPUs      int
	VRAMBytes int64
}

// WaitReason is why a waiting request is not granted yet.
type WaitReason string

// Reasons a request waits. WaitGPU and WaitVRAM are a request that waits for GPUs or video memory a machine has free,
// and WaitListing is a request that waits for a class's machines to be listed. WaitSettling is a request that waits for
// an instance with neither a reading nor a size to end the run on it. WaitFreshReading is an unsized request that waits
// for a reading of its machine taken after the last unsized run was granted there, and WaitNoReading is an unsized
// request on a machine with no reading to judge it by, which waits for a ruling to admit it (see
// hostLedger.fitsUnsized).
const (
	WaitMemory       WaitReason = "memory"
	WaitCores        WaitReason = "cores"
	WaitCap          WaitReason = "cap"
	WaitSettling     WaitReason = "settling"
	WaitMembers      WaitReason = "members"
	WaitHostUnread   WaitReason = "host unread"
	WaitGPU          WaitReason = "gpu"
	WaitVRAM         WaitReason = "vram"
	WaitListing      WaitReason = "listing"
	WaitCapacity     WaitReason = "awaiting Warden on managed capacity"
	WaitFreshReading WaitReason = "awaiting a fresh reading"
	WaitNoReading    WaitReason = "unsized with no reading"
)

// Wait says why the request named Request waits. Machine is the machine its Reason was judged on, for a reason admission
// judges on a machine: for a request with candidates, the candidate place gives the reason of (see place), and for any
// other, the first machine it is judged on that does not fit it (see admit). It is empty for cap, members and listing,
// which no one machine holds.
type Wait struct {
	Request string
	Reason  WaitReason
	Machine string
}

// Refusal is a request no machine it may run on could fit, even when idle: Request names it, and Reason says what it
// requires and what each machine that could be judged provides.
type Refusal struct {
	Request string
	Reason  string
}

// Decision is the outcome of Plan: the requests granted members, the members to wake for the rest, why requests
// wait, and the requests refused because nothing could fit them (see refusal).
type Decision struct {
	Grants  []Assignment
	Prepare []Member
	Waits   []Wait
	Refused []Refusal
}

// unlistedClasses returns the launched classes any of the waiting requests names in its Unlisted.
func unlistedClasses(waiting []Waiting) map[string]bool {
	unlisted := make(map[string]bool)
	for _, request := range waiting {
		for _, class := range request.Unlisted {
			unlisted[class] = true
		}
	}
	return unlisted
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

// Plan decides which waiting requests are granted members and which members to prepare, given the pools, the hosts,
// the settling runs, the granted runs with a Kind, the machine sizes and the waiting requests in arrival order. A
// request is taken in turn. If its project, counting the members it holds and the members reserved for it earlier in
// the call, would pass a pool's cap with the request's needs, the request reserves nothing. Otherwise each need reserves
// free members not reserved by an earlier request, in the order admitted, then waking or admitting, then awake, then
// asleep, declared order within each. A request whose every need is covered by admitted members is granted all its
// members at once, in need order, unless it is a request with a Kind that does not fit on the machines it may run on
// (see admit), in which case it reserves nothing. Any other request prepares its reserved awake and asleep members.
// Unknown and unavailable members are never reserved, and a pool absent from pools has no members and a cap of zero.
// Each request with a Kind that waits gets one Wait with its reason, in arrival order; a request with no Kind is planned
// as it always was, with no Wait. A request whose only fit is an idle instance of an unlisted class waits for listing.
// A request with a Kind that no machine it may run on could fit even when idle is refused, reserves nothing, and is
// named in Refused (see refusal).
func Plan(
	pools []PoolView,
	waiting []Waiting,
	hosts []HostView,
	settling []Settling,
	running []Running,
	machines []MachineSize,
) Decision {
	byKey := make(map[poolKey]PoolView, len(pools))
	for _, p := range pools {
		byKey[poolKey{host: p.Host, name: p.Name}] = p
	}
	ledgers := newAdmission(hosts, machines, settling, running)
	ledgers.awaitSamples(waiting)
	unlisted := unlistedClasses(waiting)
	reserved := make(map[Member]bool)
	reservedFor := make(map[poolProject]int)
	var decision Decision
	for _, request := range waiting {
		if reason := request.pendingReason(); reason != "" {
			decision.Waits = append(decision.Waits, Wait{Request: request.ID, Reason: reason})
			continue
		}
		if reason := ledgers.refusal(request); reason != "" {
			decision.Refused = append(decision.Refused, Refusal{Request: request.ID, Reason: reason})
			continue
		}
		if overCap(byKey, request, reservedFor) {
			decision.waitFor(request, WaitCap, "")
			continue
		}
		// The needs are picked on a copy, so a request that does not fit on its host reserves nothing.
		trial := maps.Clone(reserved)
		taken := planNeeds(byKey, request, trial)
		var placed Candidate
		if taken.granted && request.Kind != "" {
			var reason WaitReason
			var machine string
			placed, reason, machine = ledgers.admit(request, unlisted)
			if reason != "" {
				decision.waitFor(request, reason, machine)
				continue
			}
		}
		if !taken.granted {
			decision.waitFor(request, WaitMembers, "")
		}
		reserved = trial
		for key, n := range taken.counts {
			reservedFor[key] += n
		}
		if taken.granted {
			decision.Grants = append(decision.Grants, Assignment{
				Request: request.ID,
				Members: taken.members,
				Placed:  placed,
			})
			continue
		}
		decision.Prepare = append(decision.Prepare, taken.prepare...)
	}
	return decision
}

func (w Waiting) pendingReason() WaitReason {
	if w.awaitingCapacity() {
		return WaitCapacity
	}
	if w.needsReview {
		return WaitWarden
	}
	return ""
}

// waitFor records that request waits for reason, judged on machine, which is empty for a reason no one machine holds.
// Only a request with a Kind waits: a request with no Kind is planned as it always was, with no Wait.
func (d *Decision) waitFor(request Waiting, reason WaitReason, machine string) {
	if request.Kind != "" {
		d.Waits = append(d.Waits, Wait{Request: request.ID, Reason: reason, Machine: machine})
	}
}

// needsTaken is what the needs of one request take in a Plan call: its members in need order, the awake and asleep
// members to prepare, the members reserved per pool and project, and whether admitted members cover every need.
type needsTaken struct {
	members []Member
	prepare []Member
	counts  map[poolProject]int
	granted bool
}

// planNeeds picks, need by need in order, the members the request reserves from reserved, which it marks as it goes.
func planNeeds(byKey map[poolKey]PoolView, request Waiting, reserved map[Member]bool) needsTaken {
	taken := needsTaken{counts: make(map[poolProject]int, len(request.Needs)), granted: true}
	for _, needed := range request.Needs {
		pool := poolKey{host: needed.Host, name: needed.Pool}
		picked := pick(byKey[pool], size(needed), reserved)
		admitted := 0
		for _, mv := range picked {
			member := Member{Host: needed.Host, Pool: needed.Pool, Name: mv.Name}
			taken.members = append(taken.members, member)
			switch mv.State {
			case Admitted:
				admitted++
			case Awake, Asleep:
				taken.prepare = append(taken.prepare, member)
			case Unknown, Waking, Admitting, Unavailable:
				// Waking and admitting members are already on their way, so they are reserved but not prepared.
				// Unknown and unavailable members are never reserved.
			}
		}
		if admitted < size(needed) {
			taken.granted = false
		}
		taken.counts[poolProject{pool: pool, project: request.Project}] += len(picked)
	}
	return taken
}

// admission is the admission state of every machine a Plan call judges a request on, by machine name.
type admission map[string]*hostLedger

// hostLedger is one machine's admission state: its node agent's view and its size when it has them, the memory its
// settling runs still need, the runs in running on it and the requests granted on it during the call. awaited is set
// when the machine is a host whose first sample a waiting request still waits for. unseen counts the unsized runs on the
// machine that its reading cannot show yet (see countUnsized).
type hostLedger struct {
	view         HostView
	hasView      bool
	awaited      bool
	size         MachineSize
	hasSize      bool
	settlingRest int64
	running      load
	granted      load
	unseen       int
}

// load is what the runs on a machine hold: the peak memory of them in bytes, their cores, their GPUs, their video memory
// in bytes, and how many there are. An unsized run is one of the runs and holds none of the amounts.
type load struct {
	peak  int64
	cores float64
	gpu   float64
	vram  int64
	runs  int
}

// add adds a run with the expectation exp to the load: a sized run adds its peak, cores, GPUs and video memory, and an
// unsized one, of which nothing is known, adds none.
func (x *load) add(exp Expectation) {
	x.runs++
	if !exp.Measured {
		return
	}
	x.peak += exp.PeakBytes
	x.cores += exp.Cores()
	x.gpu += exp.GPU
	x.vram += exp.VRAMBytes
}

// room is what a machine has free for a sized request: its memory in bytes, its cores, its GPUs and its video memory in
// bytes.
type room struct {
	mem   int64
	cores float64
	gpu   float64
	vram  int64
}

// newAdmission returns the admission state of the hosts, the machine sizes, the settling runs and the granted runs. A
// machine with no view has none read, and a machine with no view and no size has nothing to judge a sized request by.
func newAdmission(hosts []HostView, machines []MachineSize, settling []Settling, running []Running) admission {
	ledgers := make(admission)
	for _, h := range hosts {
		l := ledgers.of(h.Host)
		l.view, l.hasView = h, true
	}
	for _, m := range machines {
		l := ledgers.of(m.Machine)
		l.size, l.hasSize = m, true
	}
	for _, s := range settling {
		ledgers.of(s.Host).settlingRest += restOf(s)
	}
	for _, run := range running {
		ledger := ledgers.of(run.Machine)
		ledger.running.add(run.Expected)
		if !run.Expected.Measured {
			ledger.countUnsized(run.Unseen)
		}
	}
	return ledgers
}

// awaitSamples marks each host a waiting request is read on that no sample has read or failed on yet (see
// Waiting.Unsampled), so a request judged on it waits for that first sample as it does for an unread host.
func (a admission) awaitSamples(waiting []Waiting) {
	for _, request := range waiting {
		for _, host := range request.Unsampled {
			a.of(host).awaited = true
		}
	}
}

// of returns the ledger of machine, making an empty one when the machine has none yet.
func (a admission) of(machine string) *hostLedger {
	l, ok := a[machine]
	if !ok {
		l = &hostLedger{}
		a[machine] = l
	}
	return l
}

// admit judges a request with a Kind on the machines it may run on. A request with candidates is placed (see place).
// Any other request is judged on the machines it is judged on (see judgedOn): it returns why the request does not fit,
// and the first of those machines that does not fit it, or the empty reason when it fits, and when it does it records
// the request's expectation on each of those machines. The candidate it returns is the one the request is placed on,
// and it is zero for a request without candidates. A request that does not fit holds no other request: a later request
// that fits is granted past it. unlisted is the set of classes whose list stands for no further run to an idle instance
// (see place).
func (a admission) admit(request Waiting, unlisted map[string]bool) (Candidate, WaitReason, string) {
	if len(request.Candidates) > 0 {
		return a.place(request, unlisted)
	}
	machines := judgedOn(request)
	for _, machine := range machines {
		if reason := a.of(machine).fits(request.Expected, request.Admitted, false); reason != "" {
			return Candidate{}, reason, machine
		}
	}
	for _, machine := range machines {
		a.of(machine).grant(request.Expected)
	}
	return Candidate{}, "", ""
}

// place judges a request with candidates on each candidate's machine, and grants it on the one with the most free cores
// among those where it fits, ties to the earliest candidate, recording its expectation there. It returns that candidate
// and the empty reason. An idle instance of a class in unlisted does not fit, since the class's machines must be listed
// before a run goes to one with nothing running on it: when such an instance would otherwise fit and no candidate does,
// the request waits for listing. Granting on an instance of a class takes its list, so unlisted gains the class for the
// requests judged after it in the call. When no candidate fits, it grants nothing and returns the reason of the
// candidate with the most free cores, ties to the earliest, and that candidate's machine. An admitted request fits every
// candidate but an idle instance of an unlisted class, so an admit places it on that same candidate unless that is
// such an instance. A request that waits for listing returns no machine.
func (a admission) place(request Waiting, unlisted map[string]bool) (Candidate, WaitReason, string) {
	chosen := -1
	var chosenCores, mostCores float64
	var mostReason WaitReason
	var mostMachine string
	listing := false
	for i, candidate := range request.Candidates {
		l := a.of(candidate.Machine)
		spare, _ := l.free()
		reason := l.fits(request.Expected, request.Admitted, candidate.Instance != "")
		if reason == "" && candidate.Instance != "" && !l.busy() && unlisted[candidate.Class] {
			reason, listing = WaitListing, true
		}
		if i == 0 || spare.cores > mostCores {
			mostCores, mostReason, mostMachine = spare.cores, reason, candidate.Machine
		}
		if reason == "" && (chosen < 0 || spare.cores > chosenCores) {
			chosen, chosenCores = i, spare.cores
		}
	}
	if chosen < 0 {
		if listing {
			return Candidate{}, WaitListing, ""
		}
		return Candidate{}, mostReason, mostMachine
	}
	placed := request.Candidates[chosen]
	a.of(placed.Machine).grant(request.Expected)
	if placed.Instance != "" {
		unlisted[placed.Class] = true
	}
	return placed, "", ""
}

// judgedOn returns the machines a request with a Kind is judged on when it has no candidates: the machine its
// expectation names, else each host its needs name, in need order.
func judgedOn(request Waiting) []string {
	if request.Expected.Machine != "" {
		return []string{request.Expected.Machine}
	}
	return hostsOf(request.Needs)
}

// fits reports why a request with the expectation exp does not fit on the machine, or the empty reason when it does.
// A request a ruling admits (admitted) fits whatever the machine holds: the ruling has judged it, so the machine's
// room, reading and size are not asked (see Admit). instance is set when the machine is an instance candidate. An
// instance candidate with neither a reading nor a size takes a request only while nothing runs on the machine, so that
// its first run sizes it, and it waits for settling otherwise. An unsized request is judged by fitsUnsized. A sized
// request on a machine whose node agent's view was not read waits for the host, and so does one on a machine with
// neither a reading nor a size. A sized request on any other machine fits when its room holds it (see room.lacks). The
// memory pressure of a host holds no request: it is shown on the board for the warden to weigh.
func (l *hostLedger) fits(exp Expectation, admitted, instance bool) WaitReason {
	if admitted {
		return ""
	}
	spare, known := l.free()
	if instance && !known {
		if l.busy() {
			return WaitSettling
		}
		return ""
	}
	if !exp.Measured {
		return l.fitsUnsized()
	}
	if (l.hasView && !l.view.Read) || !known {
		return WaitHostUnread
	}
	return spare.lacks(exp)
}

// fitsUnsized reports why an unsized request does not fit on the machine, or the empty reason when it does. This and
// countUnsized are the whole of how an unsized request is judged and counted at admission. An unsized request names no
// amount and counts as none, so only a reading can judge it: the reading's busy CPUs and available memory show each run
// once it has started.
//
//   - On a machine with a reading, it fits while the room that reading leaves is not overdrawn (see free), and
//     otherwise it waits for the memory or the cores the room lacks. It is paced by the readings: while an unsized run
//     is on the machine that the reading cannot show yet, granted since the reading was taken or earlier in this call,
//     it waits with WaitFreshReading, so two unsized runs never land on one stale reading. The next reading taken after
//     that grant lifts the wait, whether or not the run has ended.
//   - On a host whose state was not read, or whose first sample is not in yet, it waits for the host, as a sized
//     request does.
//   - On a machine with no reading at all, such as one known only by its size, nothing shows an unsized run and nothing
//     counts one, so the engine cannot judge it: it waits with WaitNoReading until a ruling admits it (see AdmitRuling).
func (l *hostLedger) fitsUnsized() WaitReason {
	switch {
	case l.hasView && l.view.Read:
		if l.unseen > 0 {
			return WaitFreshReading
		}
		spare, _ := l.free()
		return spare.lacks(Expectation{})
	case l.hasView || l.awaited:
		return WaitHostUnread
	default:
		return WaitNoReading
	}
}

// countUnsized counts an unsized run on the machine: one in running, with unseen set while no reading of the machine
// was taken since its grant, or one granted during the call, which the call's reading cannot show. It holds no memory
// and no cores, and fitsUnsized reads only the runs the reading cannot show yet.
func (l *hostLedger) countUnsized(unseen bool) {
	if unseen {
		l.unseen++
	}
}

// free is the room the machine has for a request: from its reading when it has one read, else from its size, and
// false when it has neither. A reading gives the free cores as its CPUs less the larger of its busy CPUs and the cores
// counted on the machine, the free GPUs as its GPUs less the larger of its GPUBusy and the GPUs counted, and the free
// video memory as its VRAMBytes less the larger of its VRAMUsed and the video memory counted. The counted amounts are
// those of the sized runs in running and of the requests granted this call. It takes the larger, not their sum, because
// a counted run is usually among the busy CPUs and GPUs already; the busy figures also show load the grants do not
// count. A size has no busy figures, so its room is its totals less what is counted.
func (l *hostLedger) free() (room, bool) {
	switch {
	case l.hasView && l.view.Read:
		s := l.view.State
		return room{
			mem:   bytesOf(s.MemAvailable) - l.settlingRest - l.granted.peak,
			cores: float64(s.CPUs) - math.Max(s.BusyCPUs, l.running.cores+l.granted.cores),
			gpu:   float64(s.GPUs) - math.Max(s.GPUBusy, l.running.gpu+l.granted.gpu),
			vram:  bytesOf(s.VRAMBytes) - max(bytesOf(s.VRAMUsed), l.running.vram+l.granted.vram),
		}, true
	case l.hasSize:
		m := l.size
		return room{
			mem:   m.MemBytes - l.running.peak - l.granted.peak,
			cores: float64(m.CPUs) - l.running.cores - l.granted.cores,
			gpu:   float64(m.GPUs) - l.running.gpu - l.granted.gpu,
			vram:  m.VRAMBytes - l.running.vram - l.granted.vram,
		}, true
	default:
		return room{}, false
	}
}

// readingRoom is the room the reading state shows, with nothing counted against it: its available memory, its CPUs less
// its busy CPUs, its GPUs less its busy GPUs, and its video memory less what is in use. It is what a machine with that
// reading and no counted run has free (see hostLedger.free).
func readingRoom(state HostState) room {
	ledger := hostLedger{view: HostView{State: state, Read: true}, hasView: true}
	spare, _ := ledger.free()
	return spare
}

// lacks reports why the room does not hold a request with the expectation exp: it checks memory, then cores, then
// GPUs, then video memory, and gives the empty reason when the room holds all four. GPUs and video memory are checked
// only when the request names some, so a machine that provides none refuses exactly the requests that name some. The
// zero expectation names no amount, so the room lacks for it only when its memory or its cores are overdrawn.
func (r room) lacks(exp Expectation) WaitReason {
	switch {
	case r.mem < exp.PeakBytes:
		return WaitMemory
	case r.cores < exp.Cores():
		return WaitCores
	case exp.GPU > 0 && r.gpu < exp.GPU:
		return WaitGPU
	case exp.VRAMBytes > 0 && r.vram < exp.VRAMBytes:
		return WaitVRAM
	default:
		return ""
	}
}

// total is what the machine provides in total, idle: its CPUs, its memory, its GPUs and its video memory, from its reading
// when it has one read, else from its size, and false when it has neither. Memory is the reading's total, not what is
// available, since a request is refused only when no machine could hold it even when nothing else runs on it.
func (l *hostLedger) total() (room, bool) {
	switch {
	case l.hasView && l.view.Read:
		s := l.view.State
		return room{
			mem:   bytesOf(s.MemTotal),
			cores: float64(s.CPUs),
			gpu:   float64(s.GPUs),
			vram:  bytesOf(s.VRAMBytes),
		}, true
	case l.hasSize:
		m := l.size
		return room{mem: m.MemBytes, cores: float64(m.CPUs), gpu: float64(m.GPUs), vram: m.VRAMBytes}, true
	default:
		return room{}, false
	}
}

// refusal returns why request is refused, or the empty string when it is not. A request with a Kind and a measured
// expectation is refused when every machine it may run on has a known total (see hostLedger.total) and none of them
// provides its cores, memory, GPUs and video memory even when idle. A machine with no known total, such as one not
// heard yet, may still hold the request once it is heard, so the request waits while any such machine is judged on. A
// host the request is read on that has not been sampled yet is not known either, so the request also waits while
// Unsampled lists one. The reason names what the request requires and what each machine it may run on provides.
func (a admission) refusal(request Waiting) string {
	if request.Kind == "" || !request.Expected.Measured || len(request.Unsampled) > 0 {
		return ""
	}
	var provides []string
	seen := make(map[string]bool)
	for _, machine := range judgedNames(request) {
		if seen[machine] {
			continue
		}
		seen[machine] = true
		total, known := a.of(machine).total()
		if !known || total.lacks(request.Expected) == "" {
			return ""
		}
		provides = append(provides, fmt.Sprintf("%s provides %s", machine, total.text()))
	}
	need := requiredRoom(request.Expected)
	return fmt.Sprintf("it requires %s, and no machine it may run on provides that in total: %s",
		need.text(), strings.Join(provides, "; "))
}

// judgedNames returns the machines request is judged on: each candidate's machine when it has candidates, else the
// machines judgedOn names. A machine may be named twice.
func judgedNames(request Waiting) []string {
	if len(request.Candidates) == 0 {
		return judgedOn(request)
	}
	names := make([]string, 0, len(request.Candidates))
	for _, candidate := range request.Candidates {
		names = append(names, candidate.Machine)
	}
	return names
}

// requiredRoom is what a sized request with the expectation exp requires of a machine: its cores, its peak memory, its
// GPUs and its video memory.
func requiredRoom(exp Expectation) room {
	return room{mem: exp.PeakBytes, cores: exp.Cores(), gpu: exp.GPU, vram: exp.VRAMBytes}
}

// Byte units a refusal names memory and video memory in: a byte count is written in the largest of these it reaches.
const (
	bytesPerMiB = 1 << 20
	bytesPerGiB = 1 << 30
)

// text names the room in the words a refusal gives it: its cores, its memory, its GPUs and its video memory.
func (r room) text() string {
	return fmt.Sprintf("cores %s, memory %s, GPUs %s and VRAM %s",
		formatAmount(r.cores), bytesText(r.mem), formatAmount(r.gpu), bytesText(r.vram))
}

// bytesText writes a byte count in the largest of GiB, MiB and bytes it reaches, to two decimals at most.
func bytesText(count int64) string {
	switch {
	case count >= bytesPerGiB:
		return formatAmount(float64(count)/bytesPerGiB) + " GiB"
	case count >= bytesPerMiB:
		return formatAmount(float64(count)/bytesPerMiB) + " MiB"
	default:
		return strconv.FormatInt(count, 10) + " bytes"
	}
}

// formatAmount formats an amount of a resource to two decimals at most, with no trailing zeros.
func formatAmount(amount float64) string {
	return strconv.FormatFloat(math.Round(amount*100)/100, 'f', -1, 64)
}

// busy reports whether a run is in running on the machine or was granted on it during the call, sized or not.
func (l *hostLedger) busy() bool {
	return l.running.runs > 0 || l.granted.runs > 0
}

// grant records a request with the expectation exp as granted on the machine for the rest of the call (see load.add).
// An unsized one is a run the call's reading cannot show.
func (l *hostLedger) grant(exp Expectation) {
	l.granted.add(exp)
	if !exp.Measured {
		l.countUnsized(true)
	}
}

// restOf is the memory a settling run still needs: its expected peak less its current memory, never below zero. A
// measured run whose memory has not been read yet needs its whole peak.
func restOf(s Settling) int64 {
	if s.Expected.Measured && !s.Seen {
		return s.Expected.PeakBytes
	}
	return max(s.Expected.PeakBytes-bytesOf(s.Current), 0)
}

// bytesOf is a byte count the host reported, as an int64, capped at the largest int64.
func bytesOf(n uint64) int64 {
	return int64(min(n, math.MaxInt64))
}

// hostsOf returns the hosts the needs name, each once, in need order. A request with no needs names no host, so it is
// judged on the empty host, which a view names only if the host state says so.
func hostsOf(needs []Need) []string {
	var hosts []string
	for _, n := range needs {
		if !slices.Contains(hosts, n.Host) {
			hosts = append(hosts, n.Host)
		}
	}
	if hosts == nil {
		return []string{""}
	}
	return hosts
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
