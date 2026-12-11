package grants

import (
	"context"
	"maps"
	"slices"
	"strings"
	"time"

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
// instances each class's list read, by class name.
type fleetState struct {
	classes    []hosts.Class
	classesErr string
	instances  map[string]classInstances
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
// the board shows what the last list read. It settles, so the waiting requests see the instances it records.
func (b *Broker) SetInstances(class string, instances []FleetInstance, listErr string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.fleet.instances == nil {
		b.fleet.instances = make(map[string]classInstances)
	}
	listed := make([]FleetInstance, len(instances))
	for i, inst := range instances {
		inst.Class = class
		listed[i] = inst
	}
	b.fleet.instances[class] = classInstances{instances: listed, listErr: listErr}
	// The store writes and member commands a settle starts run on a context that never ends, as CommandRecorded's do.
	b.settleLocked(context.Background())
}

// SetStoredInstances records the fleet hosts the store holds as the instances of their classes, so the board shows them
// from the start, before any list reads. Each class's instances replace those recorded for it before, as SetInstances
// does, and no list error is recorded, since no list has read them yet.
func (b *Broker) SetStoredInstances(stored []store.FleetHost) {
	byClass := make(map[string][]FleetInstance)
	for _, host := range stored {
		byClass[host.Class] = append(byClass[host.Class], FleetInstance{
			Name: host.Name, Class: host.Class, State: string(host.State), CPUs: host.CPUs,
			MemBytes: host.MemBytes, GPUs: host.GPUs, VRAMBytes: host.VRAMBytes,
		})
	}
	for _, class := range slices.Sorted(maps.Keys(byClass)) {
		b.SetInstances(class, byClass[class], "")
	}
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
			board.First = append(board.First, BoardWait{
				Request: entry.id, Epic: entry.req.Epic, Ref: entry.req.Ref, Project: entry.req.Project,
				Kind: entry.req.Kind, Command: entry.req.Command, Expected: entry.expected, Since: entry.queuedAt,
				Reason: entry.reason, Admit: entry.unreadAdmit,
			})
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
		if sample, ok := b.samples[name]; ok && sample.read {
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
// live instance, sized from its CPUs, memory, GPUs and video memory, so that the instance's ledger is its own.
func (b *Broker) judgedMachinesLocked() []MachineSize {
	machines := slices.Clone(b.machines)
	live := b.liveLocked()
	for _, name := range slices.Sorted(maps.Keys(live)) {
		inst := live[name]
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

// candidatesLocked returns the places a request may run, in the order its routes give them. The first is the requesting
// host. Then, for each route in order and each class it names whose reach holds the requesting host, come the class's
// members (see classCandidatesLocked), each with the route's runner. A request with no routes has none.
func (b *Broker) candidatesLocked(req Request) []Candidate {
	if len(req.Routes) == 0 {
		return nil
	}
	requesting := b.hostOr(req.Host)
	candidates := []Candidate{{Machine: requesting}}
	for _, route := range req.Routes {
		for _, name := range route.Classes {
			class, ok := b.classLocked(name)
			if !ok || !slices.Contains(class.Reach, requesting) {
				continue
			}
			for _, candidate := range b.classCandidatesLocked(class) {
				candidate.Runner = route.Runner
				candidates = append(candidates, candidate)
			}
		}
	}
	return candidates
}

// classCandidatesLocked returns the members of class as candidates, without their runner. A launched class gives each
// live instance its last list read, and none while that list failed. A fixed class gives each of its hosts the broker
// has heard, a host with a read sample, and no host it has not heard. Each candidate's address is the class's address
// with its name in place of {name}.
func (b *Broker) classCandidatesLocked(class hosts.Class) []Candidate {
	var candidates []Candidate
	if class.Launched() {
		for _, inst := range b.liveOfLocked(class.Name) {
			candidates = append(candidates, classCandidate(class, inst.Name, inst.Name))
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

// OnFleetWake sets the function called with each fleet wake of the Warden. It is a stub, not built yet: it changes
// nothing.
func (b *Broker) OnFleetWake(_ func(FleetWake)) {}

// LaunchEnded records that a launch of class ended, ok or not, with lastLines the last lines its output gave. It is a
// stub, not built yet: it changes nothing.
func (b *Broker) LaunchEnded(_ string, _ bool, _ string) {}

// MachineLost records that machine was lost with the runs named by runs on it. It is a stub, not built yet: it changes
// nothing.
func (b *Broker) MachineLost(_ string, _ []string) {}

// OnList sets the function called with the name of a class whose machines are to be listed. It is a stub, not built
// yet: it changes nothing.
func (b *Broker) OnList(_ func(class string)) {}
