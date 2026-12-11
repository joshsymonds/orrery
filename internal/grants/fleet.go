package grants

import (
	"time"

	"github.com/joshsymonds/orrery/internal/hosts"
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
// the CPUs, memory, GPUs and video memory it has.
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

// FleetBoard is the fleet at the time of the call: its machines, its classes, the requests waiting per kind, and the
// first of the waiting requests, in queue order.
type FleetBoard struct {
	Machines []FleetBoardMachine
	Classes  []FleetBoardClass
	Waiting  map[Kind]int
	First    []BoardWait
}

// FleetBoardMachine is a machine of the fleet. Name and Class name it and its class. CPUs is its CPU count, BusyCPUs
// the CPUs in use, and BusyRead reports whether that was read. Cores is the cores its runs are expected to keep busy,
// and MemBytes is its memory. GPUs, GPUBusy, VRAMBytes and VRAMUsed are its GPUs, the GPUs in use, its video memory and
// the video memory in use, in bytes. Runs is the number of runs on it.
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

// FleetBoardClass is a class of the fleet: its Name, its Live machines, the Launching ones, and Most, the most machines
// it may have up at once.
type FleetBoardClass struct {
	Name      string
	Live      int
	Launching int
	Most      int
}

// SetClasses records the classes the hosts file's classes file names, as the reason says they were read. It is a stub,
// not built yet: it changes nothing.
func (b *Broker) SetClasses(_ []hosts.Class, _ string) {}

// SetInstances records the instances a class's list read, or the error the list gave in listErr. It is a stub, not
// built yet: it changes nothing.
func (b *Broker) SetInstances(_ string, _ []FleetInstance, _ string) {}

// FleetBoard returns the fleet's board at the time of the call. It is a stub, not built yet: it returns the zero board.
func (b *Broker) FleetBoard() FleetBoard {
	return FleetBoard{}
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
