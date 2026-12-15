package grants

import (
	"context"
	"maps"
	"slices"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/hosts"
	"github.com/joshsymonds/orrery/internal/store"
)

// Route is one place a request may run. Runner is the runner it is reached through, empty for the requesting host. Argv
// is the argv that runs the request there. MachineEnv is the environment variable that names the machine the route runs
// on, empty when the route names none. Classes lists the classes of machines the route may place the request on.
type Route struct {
	Runner     string
	Argv       []string
	MachineEnv string
	Classes    []string
}

// Requirement is an amount of each resource a request needs free on a machine: Cores of its CPUs, MemBytes of its
// memory, GPU of its GPUs and VRAMBytes of its video memory.
type Requirement struct {
	Cores     float64
	MemBytes  int64
	GPU       float64
	VRAMBytes int64
}

// IsZero reports whether r needs no amount of any resource.
func (r Requirement) IsZero() bool {
	return r.Cores == 0 && r.MemBytes == 0 && r.GPU == 0 && r.VRAMBytes == 0
}

// FleetInstance is one machine a class launched, as the class's list reports it: its Name, its Class, its State, and
// the CPUs, memory, GPUs and video memory it has. State is the state the fleet keeps the machine in, store.FleetHostLaunching
// or store.FleetHostLive, and a machine in any other state is counted as neither.
type FleetInstance struct {
	Name      string
	Class     string
	State     string
	CPUs      int
	MemBytes  int64
	GPUs      int
	VRAMBytes int64
}

// FleetWakeReason is a fact that wakes the Warden for the fleet: a request that waits for room no machine has, a
// launched machine that sits idle, a launch that ended, a machine that was lost, or a stuck request that was requeued.
type FleetWakeReason string

// The reasons a fleet wake names. FleetWakeNoRoom is a request that waits for room no machine of its classes has.
// FleetWakeIdle is a launched machine that runs nothing. FleetWakeLaunchEnded is a launch that ended.
// FleetWakeLost is a machine that was lost with the runs on it. FleetWakeRequeuedStuck is a request that was requeued
// after it stuck.
const (
	FleetWakeNoRoom        FleetWakeReason = "no room"
	FleetWakeIdle          FleetWakeReason = "idle"
	FleetWakeLaunchEnded   FleetWakeReason = "launch ended"
	FleetWakeLost          FleetWakeReason = "machine lost"
	FleetWakeRequeuedStuck FleetWakeReason = "requeued stuck"
)

// FleetWake is one wake of the Warden for the fleet, at At. Reasons holds the reasons that fired, and Why says what
// fired, naming what it concerns.
type FleetWake struct {
	Reasons []FleetWakeReason
	Why     string
	At      time.Time
}

// FleetBoard is the fleet at At: its machines, its launched classes and why the classes file was not read, when it was
// not. Waiting counts the queued requests by kind, and First holds the first fleetFirstWaits of them, in queue order.
type FleetBoard struct {
	At         time.Time
	Machines   []FleetBoardMachine
	Classes    []FleetBoardClass
	ClassesErr string
	Waiting    map[Kind]int
	First      []BoardWait
}

// fleetFirstWaits is how many waiting requests a FleetBoard lists in full.
const fleetFirstWaits = 5

// FleetBoardMachine is a machine of the fleet: a heard host, which is a host the broker holds a sample of, or an
// instance a class's list read. Name names it, and Class is its class, empty for a heard host that no class launched.
// CPUs is its CPU count, BusyCPUs the CPUs in use, and BusyRead reports whether its state was read, which is when
// BusyCPUs, GPUBusy and VRAMUsed are. Cores is the cores its granted runs are expected to keep busy, and MemBytes is its
// memory. GPUs, GPUBusy, VRAMBytes and VRAMUsed are its GPUs, the GPUs in use, its video memory and the video memory in
// use, in bytes. Runs is the number of granted runs on it, each counted on the machine it is judged on.
type FleetBoardMachine struct {
	Sample    *fleetv1.FleetSample `json:"sample,omitempty"`
	Name      string
	Class     string
	CPUs      int
	BusyCPUs  float64
	BusyRead  bool
	Cores     float64
	MemBytes  int64
	GPUs      int
	GPUBusy   float64
	VRAMBytes int64
	VRAMUsed  int64
	Runs      int
}

// FleetBoardClass is a launched class of the fleet: its Name, its Live machines, the Launching ones, and Most, the most
// machines it may have up at once. ListErr is the error its last list gave, empty when it read.
type FleetBoardClass struct {
	Name      string
	Live      int
	Launching int
	Most      int
	ListErr   string
}

// fleetState is the fleet the broker holds: the classes the classes file names, the error that read gave, and the
// instances each class's list read, by class name. listed holds the classes whose last list read stands for the next run
// that goes to an idle instance of the class: a class is in it once a list reads it, and leaves it when a run goes to one
// of its instances. asked holds the classes OnList was called for whose list has not answered, and onList is the function
// OnList set, nil when none is set.
type fleetState struct {
	restored   bool
	capacity   map[fleet.CapacitySlot]*capacityLatch
	classes    []hosts.Class
	classesErr string
	instances  map[string]classInstances
	listed     map[string]bool
	asked      map[string]bool
	onList     func(class string)
}

// classInstances is what one class's list read: its instances, and the error the list gave, empty when it read.
type classInstances struct {
	instances []FleetInstance
	listErr   string
}

// SetClasses records the classes the classes file names, and readErr, the error that read gave, empty when the file was
// read. It replaces the classes recorded before. The board lists the launched ones among them. It settles, so the
// waiting requests are placed on the classes it names.
func (b *Broker) SetClasses(classes []hosts.Class, readErr string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.fleet.classes = slices.Clone(classes)
	b.fleet.classesErr = readErr
	// The store writes and member commands a settle starts run on a context that never ends, as CommandRecorded's do.
	b.settleLocked(context.Background())
}

// SetInstances records the instances class's list read, and listErr, the error the list gave, empty when it read. Each
// instance is recorded as of class, whatever its Class says. It replaces the instances recorded for class before, so
// the board shows what the last list read. A list that read answers the call for it (see OnList), and its instances
// stand for the next run that goes to an idle instance of class; a list that failed leaves none of them candidates. It
// settles, so the waiting requests see the instances it records.
func (b *Broker) SetInstances(class string, instances []FleetInstance, listErr string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.recordInstancesLocked(class, instances, listErr)
	if b.fleet.listed == nil {
		b.fleet.listed = make(map[string]bool)
	}
	b.fleet.listed[class] = listErr == ""
	delete(b.fleet.asked, class)
	// The store writes and member commands a settle starts run on a context that never ends, as CommandRecorded's do.
	b.settleLocked(context.Background())
}

// recordInstancesLocked replaces the instances recorded for class with instances, each recorded as of class, and records
// listErr for class.
func (b *Broker) recordInstancesLocked(class string, instances []FleetInstance, listErr string) {
	if b.fleet.instances == nil {
		b.fleet.instances = make(map[string]classInstances)
	}
	listed := make([]FleetInstance, len(instances))
	for i, inst := range instances {
		inst.Class = class
		listed[i] = inst
	}
	b.fleet.instances[class] = classInstances{instances: listed, listErr: listErr}
	if latch := b.capacityClassLocked(class); latch != nil {
		for _, inst := range listed {
			if inst.Name != "" {
				latch.names[inst.Name] = true
			}
		}
		// Names cannot confer authority. A conflicting observation can only take it away.
		if listErr != "" || len(listed) != 1 || listed[0].Name != latch.target.Name ||
			listed[0].State != string(store.FleetHostLive) {
			latch.permit = nil
		}
	}
}

// SetStoredInstances records the fleet hosts the store holds as the instances of their classes, so the board shows them
// from the start, before any list reads. Each class's instances replace those recorded for it before, as SetInstances
// does, and no list error is recorded, since no list has read them yet. Their classes are unlisted until a list reads
// them, so a run that is to go to one of them waits for that list.
func (b *Broker) SetStoredInstances(stored []store.FleetHost) {
	byClass := make(map[string][]FleetInstance)
	for _, host := range stored {
		byClass[host.Class] = append(byClass[host.Class], FleetInstance{
			Name: host.Name, Class: host.Class, State: string(host.State), CPUs: host.CPUs,
			MemBytes: host.MemBytes, GPUs: host.GPUs, VRAMBytes: host.VRAMBytes,
		})
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, class := range slices.Sorted(maps.Keys(byClass)) {
		if latch := b.capacityClassLocked(class); latch != nil {
			latch.permit = nil
		}
		b.recordInstancesLocked(class, byClass[class], "")
		delete(b.fleet.listed, class)
	}
	// The store writes and member commands a settle starts run on a context that never ends, as CommandRecorded's do.
	b.settleLocked(context.Background())
}

// FleetBoard returns the fleet's board at the time of the call. Its machines are each heard host and each listed
// instance, once by name, sorted by name. A machine's sizes are those its read state reports when the state was read,
// else those its instance was listed with, else those fleet_machines keeps for it. Its busy readings are those its state
// reports. Its cores are those its granted runs expect to keep busy, and its runs are the granted runs on it. Its classes
// are the launched classes in the order the classes file names them, each with the live and launching instances its
// last list read, and its most. Its waiting requests are counted by kind, and its first five are listed in queue order.
// It reads under the broker's lock and changes nothing.
func (b *Broker) FleetBoard() FleetBoard {
	b.mu.Lock()
	defer b.mu.Unlock()
	board := FleetBoard{At: b.now(), ClassesErr: b.fleet.classesErr, Waiting: make(map[Kind]int)}
	board.Machines = b.fleetMachinesLocked()
	board.Classes = b.fleetClassesLocked()
	for _, entry := range b.waiting {
		board.Waiting[entry.req.Kind]++
		if len(board.First) < fleetFirstWaits {
			board.First = append(board.First, b.boardWaitLocked(entry))
		}
	}
	return board
}

// fleetMachinesLocked returns the machines of the board, sorted by name: each host the broker holds a sample of, and
// each instance a class's list read, with the sizes, busy readings, cores and runs described on FleetBoard.
func (b *Broker) fleetMachinesLocked() []FleetBoardMachine {
	listed := b.listedInstancesLocked()
	names := make(map[string]bool, len(b.samples)+len(listed))
	for host := range b.samples {
		names[host] = true
	}
	for name := range b.telemetry {
		names[name] = true
	}
	for name := range listed {
		names[name] = true
	}
	cores, runs := b.grantedOnLocked()
	machines := make([]FleetBoardMachine, 0, len(names))
	for _, name := range slices.Sorted(maps.Keys(names)) {
		machine := FleetBoardMachine{Name: name, Cores: cores[name], Runs: runs[name]}
		if inst, ok := listed[name]; ok {
			machine.Class, machine.CPUs, machine.MemBytes = inst.Class, inst.CPUs, inst.MemBytes
			machine.GPUs, machine.VRAMBytes = inst.GPUs, inst.VRAMBytes
		} else if size, known := b.machineSizeLocked(name); known {
			machine.CPUs, machine.MemBytes = size.CPUs, size.MemBytes
			machine.GPUs, machine.VRAMBytes = size.GPUs, size.VRAMBytes
		}
		sample := b.lastSampleLocked(name)
		machine.Sample = proto.CloneOf(sample.state.Sample)
		if sample.read && !b.remote.enabled(name) {
			state := sample.state
			machine.BusyRead = true
			machine.CPUs, machine.BusyCPUs = state.CPUs, state.BusyCPUs
			machine.MemBytes = bytesOf(state.MemTotal)
			machine.GPUs, machine.GPUBusy = state.GPUs, state.GPUBusy
			machine.VRAMBytes, machine.VRAMUsed = bytesOf(state.VRAMBytes), bytesOf(state.VRAMUsed)
		}
		machines = append(machines, machine)
	}
	return machines
}

// fleetClassesLocked returns the launched classes of the board, in the order the classes file names them, each with the
// instances its last list read.
func (b *Broker) fleetClassesLocked() []FleetBoardClass {
	var classes []FleetBoardClass
	for _, class := range b.fleet.classes {
		if !class.Launched() {
			continue
		}
		list := b.fleet.instances[class.Name]
		launched := FleetBoardClass{Name: class.Name, Most: class.Most, ListErr: list.listErr}
		for _, inst := range list.instances {
			switch inst.State {
			case string(store.FleetHostLive):
				launched.Live++
			case string(store.FleetHostLaunching):
				launched.Launching++
			}
		}
		classes = append(classes, launched)
	}
	return classes
}

// listedInstancesLocked returns the instances each class's last list read, by name. Two classes that list one name
// give the later class by name.
func (b *Broker) listedInstancesLocked() map[string]FleetInstance {
	listed := make(map[string]FleetInstance)
	for _, class := range slices.Sorted(maps.Keys(b.fleet.instances)) {
		for _, inst := range b.fleet.instances[class].instances {
			listed[inst.Name] = inst
		}
	}
	return listed
}

// machineSizeLocked returns the size fleet_machines keeps for machine, as Restore and CommandRecorded last read it.
func (b *Broker) machineSizeLocked(machine string) (MachineSize, bool) {
	i := slices.IndexFunc(b.machines, func(m MachineSize) bool { return m.Machine == machine })
	if i < 0 {
		return MachineSize{}, false
	}
	return b.machines[i], true
}

// grantedOnLocked returns the cores the granted runs expect to keep busy on each machine, and how many granted runs
// count on it. A run counts on the machine countedOnLocked names, as Plan judges it.
func (b *Broker) grantedOnLocked() (map[string]float64, map[string]int) {
	cores := make(map[string]float64)
	runs := make(map[string]int)
	counted := b.countedLocked()
	live := b.liveLocked()
	for _, id := range slices.Sorted(maps.Keys(counted)) {
		run := counted[id]
		if b.replacedLocked(run) {
			continue
		}
		machine := b.countedOnLocked(run, live)
		cores[machine] += run.expected.Cores()
		runs[machine]++
	}
	return cores, runs
}

// countedOnLocked returns the machine a granted run counts on from its grant on, as Plan's ledgers count it. A run
// placed on a candidate counts on the candidate's machine. A run no route sent counts on the instance its expectation
// names when that instance is live in live, else on the machine its expectation names, else on the host its request
// names.
func (b *Broker) countedOnLocked(run *waiter, live map[string]FleetInstance) string {
	_, instanceLive := live[run.expected.Instance]
	switch {
	case run.placed.Machine != "":
		return run.placed.Machine
	case len(run.req.Routes) == 0 && instanceLive:
		return run.expected.Instance
	case run.expected.Machine != "":
		return run.expected.Machine
	default:
		return b.hostOr(run.req.Host)
	}
}

// GrantedRun is a granted run as the fleet counts it: Grant is the grant it holds and Machine the machine it counts on
// (see countedOnLocked). Host is the host that requested it, Epic, Task, Project and Kind say what it runs for, Argv is
// the command it runs, and GrantedAt is when it was granted.
type GrantedRun struct {
	Grant     string
	Machine   string
	Host      string
	Epic      string
	Task      string
	Project   string
	Kind      Kind
	Argv      []string
	GrantedAt time.Time
}

// GrantedRuns returns each granted run in grant id order, each with the machine it counts on, as grantedOnLocked counts
// them. It reads under the broker's lock and changes nothing.
func (b *Broker) GrantedRuns() []GrantedRun {
	b.mu.Lock()
	defer b.mu.Unlock()
	counted := b.countedLocked()
	live := b.liveLocked()
	runs := make([]GrantedRun, 0, len(counted))
	for _, id := range slices.Sorted(maps.Keys(counted)) {
		run := counted[id]
		runs = append(runs, GrantedRun{
			Grant: id, Machine: b.countedOnLocked(run, live), Host: b.hostOr(run.req.Host), Epic: run.req.Epic,
			Task: run.req.Task, Project: run.req.Project, Kind: run.req.Kind, Argv: slices.Clone(run.req.Command),
			GrantedAt: run.grantedAt,
		})
	}
	return runs
}

// liveLocked returns the live instances the classes' last lists read, by name. A class whose last list failed has none.
// Two classes that list one name give the later class by name.
func (b *Broker) liveLocked() map[string]FleetInstance {
	live := make(map[string]FleetInstance)
	for _, class := range slices.Sorted(maps.Keys(b.fleet.instances)) {
		for _, inst := range b.liveOfLocked(class) {
			live[inst.Name] = inst
		}
	}
	return live
}

// liveOfLocked returns the live instances class's last list read, or none when that list failed.
func (b *Broker) liveOfLocked(class string) []FleetInstance {
	list := b.fleet.instances[class]
	if list.listErr != "" {
		return nil
	}
	var live []FleetInstance
	for _, inst := range list.instances {
		if inst.State == string(store.FleetHostLive) {
			live = append(live, inst)
		}
	}
	return live
}

// judgedMachinesLocked returns the machine sizes Plan judges by: the sizes fleet_machines keeps, then the size of each
// live instance that reports its CPUs and memory, sized from its CPUs, memory, GPUs and video memory, so that the
// instance's ledger is its own. A live instance with no CPUs or no memory reported, as a new instance lists until a run
// reports its size, has no size: Plan judges a request on it with neither a reading nor a size, so the first run that
// goes to it sizes it (see hostLedger.fits).
func (b *Broker) judgedMachinesLocked() []MachineSize {
	machines := slices.Clone(b.machines)
	live := b.liveLocked()
	for _, name := range slices.Sorted(maps.Keys(live)) {
		inst := live[name]
		if inst.CPUs == 0 || inst.MemBytes == 0 {
			continue
		}
		machines = append(machines, MachineSize{
			Machine: inst.Name, CPUs: inst.CPUs, MemBytes: inst.MemBytes, GPUs: inst.GPUs, VRAMBytes: inst.VRAMBytes,
		})
	}
	return machines
}

// classLocked returns the class the classes file names name, and false when no class has that name.
func (b *Broker) classLocked(name string) (hosts.Class, bool) {
	i := slices.IndexFunc(b.fleet.classes, func(class hosts.Class) bool { return class.Name == name })
	if i < 0 {
		return hosts.Class{}, false
	}
	return b.fleet.classes[i], true
}

// routedHostsLocked returns the hosts a request with routes is judged on besides its own ledger's reads: its requesting
// host, and each fixed host of a class one of its routes names whose reach holds the requesting host, heard or not. A
// request with no routes names none, as it is judged on its needs alone.
func (b *Broker) routedHostsLocked(req Request) []string {
	if len(req.Routes) == 0 {
		return nil
	}
	requesting := b.hostOr(req.Host)
	names := []string{requesting}
	for _, route := range req.Routes {
		for _, name := range route.Classes {
			class, ok := b.classLocked(name)
			if ok && !class.Launched() && slices.Contains(class.Reach, requesting) {
				names = append(names, class.Hosts...)
			}
		}
	}
	return names
}

// candidatesLocked returns the places a request may run, in route order. Unless RemoteOnly, first is the requesting
// host. Then, for each route in order and each class it names whose reach holds the requesting host, come the class's
// members (see classCandidatesLocked), each with the route's runner. A remote-only request keeps only the members that
// are remote from the requesting host on a route that can launch there (see remoteFrom). A request with no routes has none.
func (b *Broker) candidatesLocked(req Request) []Candidate {
	if len(req.Routes) == 0 {
		return nil
	}
	requesting := b.hostOr(req.Host)
	var candidates []Candidate
	if !req.RemoteOnly {
		candidates = append(candidates, Candidate{Machine: requesting})
	}
	for _, route := range req.Routes {
		for _, name := range route.Classes {
			class, ok := b.classLocked(name)
			if !ok || !slices.Contains(class.Reach, requesting) {
				continue
			}
			for _, candidate := range b.classCandidatesLocked(class) {
				if req.RemoteOnly && !candidate.remoteFrom(requesting, req, route) {
					continue
				}
				candidate.Runner = route.Runner
				candidates = append(candidates, candidate)
			}
		}
	}
	return candidates
}

// remoteFrom reports whether c is a machine other than origin that route can launch. A managed request (req.Fleet set)
// launches through the route's private adapter, named by its runner alone, and needs no public address, which is never
// fabricated for it. A legacy request needs c's address, and a route whose launch names a machine environment and prefix.
func (c Candidate) remoteFrom(origin string, req Request, route Route) bool {
	if c.Machine == "" || c.Machine == origin || route.Runner == "" {
		return false
	}
	if req.Fleet != nil {
		return len(route.Argv) == 0 && route.MachineEnv == ""
	}
	return c.Address != "" && route.MachineEnv != "" && len(route.Argv) > 0
}

// classCandidatesLocked returns the members of class as candidates, without their runner. A launched class gives each
// live instance its last list read, and none while that list failed. A fixed class gives each of its hosts the broker
// has heard, a host with a read sample, and no host it has not heard. Each candidate's address is the class's address
// with its name in place of {name}.
func (b *Broker) classCandidatesLocked(class hosts.Class) []Candidate {
	var candidates []Candidate
	if class.Launched() {
		latch := b.capacityClassLocked(class.Name)
		for _, inst := range b.liveOfLocked(class.Name) {
			candidate := classCandidate(class, inst.Name, inst.Name)
			if latch != nil {
				if !latch.open(b.now()) || latch.launcher != class.Launcher || inst.Name != latch.target.Name {
					continue
				}
				candidate.permit = latch.permit
			} else if b.managedNameLocked(inst.Name) {
				continue
			}
			candidates = append(candidates, candidate)
		}
		return candidates
	}
	for _, host := range class.Hosts {
		if sample, ok := b.samples[host]; ok && sample.read {
			candidates = append(candidates, classCandidate(class, host, ""))
		}
	}
	return candidates
}

// classCandidate returns the candidate of class on machine, which is instance when class launches its machines.
func classCandidate(class hosts.Class, machine, instance string) Candidate {
	return Candidate{
		Machine: machine, Address: strings.ReplaceAll(class.Address, "{name}", machine), Class: class.Name,
		Instance: instance,
	}
}

// OnList sets the function called with the name of a launched class whose machines are to be listed. The broker calls it,
// outside its lock, when a request waits for the listing of a class before a run goes to one of its idle instances (see
// askListsLocked). The list answers the call through SetInstances. A nil function, the default, asks for no list.
func (b *Broker) OnList(list func(class string)) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.fleet.onList = list
}

// unlistedLocked returns the classes among candidates whose list does not stand for a run to an idle instance, in
// candidate order, each once. Only an instance candidate of a launched class names such a class.
func (b *Broker) unlistedLocked(candidates []Candidate) []string {
	var unlisted []string
	for _, candidate := range candidates {
		if candidate.Instance != "" && !b.fleet.listed[candidate.Class] && !slices.Contains(unlisted, candidate.Class) {
			unlisted = append(unlisted, candidate.Class)
		}
	}
	return unlisted
}

// listTakenLocked records that a run went to placed. When placed is an instance of a launched class, the class's list no
// longer stands for the next run to an idle instance of the class, so that run waits for a list.
func (b *Broker) listTakenLocked(placed Candidate) {
	if placed.Instance != "" {
		delete(b.fleet.listed, placed.Class)
	}
}

// askListsLocked calls the function OnList set for each class that a request waiting for listing needs: each class of its
// instance candidates whose list does not stand and that has not been asked yet. It runs after the settle's grants, so a
// class whose list a grant of this settle took is asked. The call runs as a command, outside the lock, and the list it
// leads to answers through SetInstances. It does nothing when no function is set.
func (b *Broker) askListsLocked(waiting []Waiting, waits []Wait) {
	if b.fleet.onList == nil {
		return
	}
	listing := make(map[string]bool)
	for _, wait := range waits {
		if wait.Reason == WaitListing {
			listing[wait.Request] = true
		}
	}
	for _, view := range waiting {
		if !listing[view.ID] {
			continue
		}
		for _, candidate := range view.Candidates {
			if candidate.Instance == "" || b.fleet.listed[candidate.Class] || b.fleet.asked[candidate.Class] {
				continue
			}
			if b.fleet.asked == nil {
				b.fleet.asked = make(map[string]bool)
			}
			b.fleet.asked[candidate.Class] = true
			list, class := b.fleet.onList, candidate.Class
			b.commands.Go(func() { list(class) })
		}
	}
}

// listErrsLocked returns the error each launched class's last list gave, by class name, for each class whose last list
// failed. It is nil when no list failed.
func (b *Broker) listErrsLocked() map[string]string {
	var errs map[string]string
	for _, class := range slices.Sorted(maps.Keys(b.fleet.instances)) {
		listErr := b.fleet.instances[class].listErr
		if listErr == "" {
			continue
		}
		if errs == nil {
			errs = make(map[string]string)
		}
		errs[class] = listErr
	}
	return errs
}

// MachineGone records that machine is gone, so that no request is placed on it again. Its instance is dropped from the
// instances its class's last list read, and its host sample is dropped, so a fixed class's host is no candidate until a
// sample reads it again. It returns the ids of the granted runs counted on machine, in grant id order, which the caller
// stops and reports lost (see MachineLost). It settles, so the waiting requests see the change, and it returns nil after
// Close, when it changes nothing.
func (b *Broker) MachineGone(machine string) []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return nil
	}
	counted := b.countedLocked()
	live := b.liveLocked()
	var runs []string
	for _, id := range slices.Sorted(maps.Keys(counted)) {
		// A name-only loss must not stop or requeue a managed owner.
		if counted[id].placed.permit == nil && b.countedOnLocked(counted[id], live) == machine {
			runs = append(runs, id)
		}
	}
	for _, latch := range b.fleet.capacity {
		if latch.target.Name == machine {
			latch.permit = nil
		}
	}
	for class, list := range b.fleet.instances {
		list.instances = slices.DeleteFunc(slices.Clone(list.instances), func(inst FleetInstance) bool {
			return inst.Name == machine
		})
		b.fleet.instances[class] = list
	}
	delete(b.samples, machine)
	delete(b.telemetry, machine)
	if cancel := b.stopReads[machine]; cancel != nil {
		cancel()
	}
	// The store writes and member commands a settle starts run on a context that never ends, as CommandRecorded's do.
	b.settleLocked(context.Background())
	return runs
}
