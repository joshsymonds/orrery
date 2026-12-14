package fleet

import (
	"context"
	"math"
	"slices"
	"time"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// InventoryReader derives a private snapshot without launching, probing or
// creating anything. Recorded facts can be supplied separately from settings.
type InventoryReader interface {
	ReadInventory(context.Context, Facts) (Inventory, error)
}

// Facts supplies time, authenticated observations and outstanding reservations for offline checks.
type Facts struct {
	AsOf      time.Time
	Origin    Observation
	Machines  []Observation
	Providers []Provider
	Leases    []*fleetv1.FleetRecord // outstanding lease records, including their ownership IDs
	PoolHolds []PoolHold
}

// PoolHold includes pending and unresolved holds. OtherProject excludes a
// known unrelated holder only from the project cap, not member exclusion.
type PoolHold struct {
	Host, Member string
	OtherProject bool
}

// RecordedHost is historical context only: the existing reports have no
// authenticated incarnation. Never substitute these readings for Observation.
type RecordedHost struct {
	Name            string
	Heard, Received time.Time
	Transport       uint32
	Features        *fleetv1.FleetFeatures
	Hardware, Free  Dimensions
}

// Inventory keeps private authority separate from discoveries. Names in
// Routes refer to configured hosts; they are not authenticators.
type Inventory struct {
	Recorded         []RecordedHost
	StoreUnavailable bool
	Facts            Facts
	Hosts            []Authority
	Classes          []Class
	Pools            []Pool
	Routes           []Reach
	Known            Catalog
	Policy           *fleetv1.FleetComponent
	OutputCap        Outputs
}

// Catalog distinguishes an unsupported requirement from a known capability
// for which no fresh observation is available.
type Catalog struct {
	Platforms []string
	Tools     []string
	GPUs      []string
	ICDs      []string
	Forks     []string
	Entries   []string
}

// Authority binds a configured host and allowed devices to their trusted identity.
type Authority struct {
	Name          string
	Machine       *fleetv1.FleetMachine
	BootID        string   // independently pinned kernel boot, distinct from provider incarnation
	Mapping       string   // controller revision of the authenticated binding and trust policy
	DeviceIDs     []string // immutable device incarnation IDs, not ordinals or model names
	Resources     []string // named scopes outside machine pools
	LaunchedClass string   // empty for fixed hosts
	OriginPC      bool
	Worker        bool
	Controller    bool
}

// Snapshot keeps an in-flight read independent of mutable private bindings.
func (a Authority) Snapshot() Authority {
	if a.Machine != nil {
		a.Machine = &fleetv1.FleetMachine{MachineId: a.Machine.GetMachineId(), Incarnation: a.Machine.GetIncarnation()}
	}
	a.DeviceIDs = slices.Clone(a.DeviceIDs)
	a.Resources = slices.Clone(a.Resources)
	return a
}

// Class retains the private membership, reach and launcher bounds without command arguments.
type Class struct {
	Name      string
	Hosts     []string
	Reach     []string
	Launcher  string
	Most      *int
	SpotOnly  bool
	BudgetUSD *float64
}

// Pool projects machine pool membership and its per-project cap.
type Pool struct {
	Name    string
	Host    string
	Members []string
	Cap     int
}

// Reach binds a permitted route to exact endpoints rather than host aliases.
type Reach struct {
	Route       Route
	Origin      *fleetv1.FleetMachine
	Destination *fleetv1.FleetMachine
}

// Freshness is evaluated against the injected AsOf, never a new clock read.
// Unknown, unauthenticated or stale facts don't establish eligibility.
type Freshness struct {
	ObservedAt    time.Time
	ValidUntil    time.Time
	Authenticated bool
}

// Observation separates hardware totals, enforced ceilings and advisory free space.
type Observation struct {
	Host       string
	Machine    *fleetv1.FleetMachine
	BootID     string
	Mapping    string
	Freshness  Freshness
	Platform   string
	Tools      []string
	Toolchains []Toolchain
	Resources  []string
	Hardware   Dimensions
	Limits     Dimensions
	Free       Dimensions
	Devices    []Device
	Heaps      []Heap
}

// Device identity is scoped to an authenticated machine incarnation. Shared
// heaps can be referenced by many devices; they do not add to physical RAM.
type Device struct {
	ID        string
	Freshness Freshness
	GPU       string
	ICD       string
	Fork      string
	HeapIDs   []string
}

// Heap represents one physical allocation domain, identified within a machine incarnation.
type Heap struct {
	ID         string
	Kind       HeapKind
	TotalBytes *int64
	LimitBytes *int64
	FreeBytes  *int64
}

// Provider preserves list uncertainty independently of billing uncertainty.
// Elapsed is supplied billable time, never derived from a list timestamp.
type Provider struct {
	Class           string
	Launcher        string
	Freshness       Freshness
	ListFailed      bool
	Uncertain       bool
	BudgetRemaining *float64 // USD; not spending authority
	Instances       []Instance
}

// Instance includes pending and unresolved occupancy. A nil price means unknown, not free.
type Instance struct {
	ID        string
	Machine   *fleetv1.FleetMachine
	Listed    time.Time // historical list time, not billing start
	Pending   bool
	Uncertain bool
	Spot      bool
	Billable  *time.Duration
	HourlyUSD *float64
	ActualUSD *float64
}

func sameMachine(left, right *fleetv1.FleetMachine) bool {
	return left.GetMachineId() != "" && left.GetIncarnation() != "" &&
		left.GetMachineId() == right.GetMachineId() && left.GetIncarnation() == right.GetIncarnation()
}

// single refuses ambiguity rather than giving slice order authority.
func single[T any](items []T, match func(T) bool) (T, bool) {
	index := slices.IndexFunc(items, match)
	if index < 0 || slices.ContainsFunc(items[index+1:], match) {
		var zero T
		return zero, false
	}
	return items[index], true
}

func (e *evaluation) fresh(fact Freshness, field string) bool {
	instant := e.Inventory.Facts.AsOf
	switch {
	case !fact.Authenticated:
		e.deny("unauthenticated", field, "authenticated observation required")
	case instant.IsZero(), fact.ObservedAt.IsZero(), instant.Before(fact.ObservedAt), !instant.Before(fact.ValidUntil):
		e.deny("stale", field, "observation outside validity interval")
	default:
		return true
	}
	return false
}

func (e *evaluation) authority(machine *fleetv1.FleetMachine, field string) Authority {
	host, found := single(e.Inventory.Hosts, func(item Authority) bool {
		return item.Machine.GetMachineId() == machine.GetMachineId()
	})
	if !found || host.Name == "" || !sameMachine(machine, host.Machine) {
		e.deny("identity", field, "missing, ambiguous or changed machine identity")
		return Authority{}
	}
	if _, unique := single(e.Inventory.Hosts, func(item Authority) bool { return item.Name == host.Name }); !unique {
		e.deny("identity", field, "ambiguous host name")
	}
	return host
}

// ProbeRoute checks the private route before any contact. It grants neither
// execution nor a new connection. Live observations still need Check.
func (Constraints) ProbeRoute(candidate Candidate) (Authority, Authority, []Diagnostic) {
	eval := evaluation{Candidate: candidate}
	origin := eval.authority(candidate.Origin, "origin")
	worker := eval.authority(candidate.Destination, "destination")
	eval.roles(origin, worker)
	eval.reach(origin, worker)
	eval.inputs()
	if origin.Controller {
		eval.deny("origin", "origin", "controller probe forbidden")
	}
	for _, id := range candidate.DeviceIDs {
		if id == "" || !slices.Contains(worker.DeviceIDs, id) {
			eval.deny("identity", "devices", "unauthorized device incarnation")
		}
	}
	return origin.Snapshot(), worker.Snapshot(), eval.result.Findings
}

func (e *evaluation) roles(origin, worker Authority) {
	if !origin.OriginPC || origin.LaunchedClass != "" {
		e.deny("origin", "origin", "authorized originating PC required")
	}
	if !worker.Worker || worker.Controller {
		e.deny("worker", "destination", "destination is not an authorized worker")
	}
}

func (e *evaluation) observations(origin, worker Authority) Observation {
	facts := e.Inventory.Facts
	e.roles(origin, worker)
	e.observe(facts.Origin, origin, "origin")
	sample, found := single(facts.Machines, func(item Observation) bool {
		return item.Host == worker.Name || item.Machine.GetMachineId() == worker.Machine.GetMachineId()
	})
	if !found {
		e.deny("observation", "destination", "missing or ambiguous worker observation")
		return Observation{}
	}
	return e.observe(sample, worker, "destination")
}

func (e *evaluation) observe(sample Observation, host Authority, field string) Observation {
	switch {
	case sample.Host == "" || sample.Machine == nil:
		e.deny("observation", field, "observation required")
	case sample.Host != host.Name || !sameMachine(sample.Machine, host.Machine):
		e.deny("identity", field, "observed machine or incarnation changed")
	case sample.Mapping != host.Mapping || sample.BootID != host.BootID:
		e.deny("identity", field, "stale mapping or changed boot")
	case host.Mapping != "" && !sample.matchesDevices(host.DeviceIDs):
		e.deny("identity", field, "device binding changed")
	case e.fresh(sample.Freshness, field):
		return sample
	}
	return Observation{}
}

func (o Observation) matchesDevices(ids []string) bool {
	if len(ids) != len(o.Devices) {
		return false
	}
	for _, id := range ids {
		if _, found := single(o.Devices, func(d Device) bool { return d.ID == id }); !found {
			return false
		}
	}
	return true
}

func (e *evaluation) reach(origin, worker Authority) {
	if !slices.Contains(e.Profile.Routes, e.Route) || e.Route.Name == "" {
		e.deny("route", "routes", "route not declared")
	}
	class, found := single(e.Inventory.Classes, func(item Class) bool { return item.Name == e.Route.Class })
	if !found || class.Name == "" {
		e.deny("class", "routes.class", "missing or ambiguous private class")
		return
	}
	allowed := slices.ContainsFunc(e.Inventory.Routes, func(reach Reach) bool {
		return reach.Route == e.Route && sameMachine(reach.Origin, e.Origin) &&
			sameMachine(reach.Destination, e.Destination)
	})
	if !allowed || !slices.Contains(class.Reach, origin.Name) {
		e.deny("unreachable", "routes.name", "route unreachable from originating PC")
	}
	if class.Launcher != "" {
		e.provider(class, worker)
	} else if worker.LaunchedClass != "" || !slices.Contains(class.Hosts, worker.Name) {
		e.deny("membership", "routes.class", "worker not in fixed class")
	}
}

// Consider only an existing identified spot instance. At most, reusing a
// listed instance does not consume another slot. Never infer a launch.
func (e *evaluation) provider(class Class, worker Authority) {
	provider, found := single(e.Inventory.Facts.Providers, func(item Provider) bool { return item.Class == class.Name })
	if !found || provider.ListFailed || provider.Uncertain {
		e.deny("list", "provider", "missing, failed or uncertain provider list")
	}
	e.fresh(provider.Freshness, "provider")
	_, configured := single(e.Inventory.Hosts, func(host Authority) bool {
		return host.Name == class.Launcher && host.LaunchedClass == ""
	})
	if !configured || provider.Launcher != class.Launcher || !class.SpotOnly {
		e.deny("launcher", "provider", "private spot launcher required")
	}
	if !withinBudget(class.BudgetUSD, provider) {
		e.deny("budget", "provider.budget", "private budget unavailable or exhausted")
	}
	e.instance(class, worker, provider)
}

func (e *evaluation) instance(class Class, worker Authority, provider Provider) {
	instance, listed := single(provider.Instances, func(item Instance) bool {
		return item.ID == worker.Name || item.Machine.GetMachineId() == worker.Machine.GetMachineId()
	})
	occupied := len(provider.Instances)
	if !listed {
		occupied++
	}
	if class.Most == nil || occupied > *class.Most {
		e.deny("cap", "provider.most", "class cap exceeded including pending and uncertain occupancy")
	}
	if worker.LaunchedClass != class.Name || instance.ID != worker.Name ||
		!sameMachine(instance.Machine, worker.Machine) {
		e.deny("membership", "routes.class", "no matching private instance identity")
	}
	if !instance.Spot || instance.Pending || instance.Uncertain {
		e.deny("instance", "provider", "confirmed live spot instance required")
	}
}

// WithinBudget checks private spending bounds independently of permission or price.
func (class Class) WithinBudget(provider Provider) bool {
	return withinBudget(class.BudgetUSD, provider)
}

// CapacityBinding checks a controller-pinned single slot against the current
// private files. Return the inventory's provider, including any unresolved
// occupants merged from controller records, not just the supplied facts.
func (inventory Inventory) CapacityBinding(pin Class) (Provider, bool) {
	class, configured := single(inventory.Classes, func(item Class) bool { return item.Name == pin.Name })
	launcher, fixed := single(inventory.Hosts, func(host Authority) bool { return host.Name == pin.Launcher })
	provider, found := single(inventory.Facts.Providers, func(item Provider) bool { return item.Class == pin.Name })
	if inventory.StoreUnavailable || !configured || !fixed || !found || launcher.LaunchedClass != "" ||
		pin.Name == "" || pin.Launcher == "" || class.Launcher != pin.Launcher || provider.Launcher != pin.Launcher {
		return Provider{}, false
	}
	return provider, sameSpotBounds(pin, class)
}

func sameSpotBounds(pin, class Class) bool {
	if !pin.SpotOnly || !class.SpotOnly || pin.Most == nil || *pin.Most != 1 || class.Most == nil || *class.Most != 1 {
		return false
	}
	return pin.BudgetUSD != nil && class.BudgetUSD != nil && *class.BudgetUSD == *pin.BudgetUSD &&
		*pin.BudgetUSD > 0 && !math.IsInf(*pin.BudgetUSD, 0) && slices.Equal(pin.Reach, class.Reach)
}

// CapacityWorker requires an independent, unambiguous private boot binding.
func (inventory Inventory) CapacityWorker(class, name string, machine *fleetv1.FleetMachine) bool {
	host, found := single(inventory.Hosts, func(item Authority) bool {
		return item.Name == name || item.Machine.GetMachineId() == machine.GetMachineId()
	})
	return found && host.Name == name && host.Worker && !host.Controller && host.LaunchedClass == class &&
		sameMachine(machine, host.Machine)
}

func withinBudget(budget *float64, provider Provider) bool {
	remaining := provider.BudgetRemaining
	if budget == nil || remaining == nil || math.IsInf(*budget, 0) || !(*remaining > 0 && *remaining <= *budget) {
		return false
	}
	var spent float64
	for _, instance := range provider.Instances {
		if instance.ActualUSD != nil {
			if *instance.ActualUSD < 0 {
				return false
			}
			spent += *instance.ActualUSD
		}
	}
	return spent < *budget
}
