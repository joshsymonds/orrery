package fleet

import (
	"context"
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
}

// Inventory keeps private authority separate from discoveries. Names in
// Routes refer to configured hosts; they are not authenticators.
type Inventory struct {
	Facts     Facts
	Hosts     []Authority
	Classes   []Class
	Pools     []Pool
	Routes    []Reach
	Known     Catalog
	Policy    *fleetv1.FleetComponent
	OutputCap Outputs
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
	Name       string
	Machine    *fleetv1.FleetMachine
	DeviceIDs  []string
	OriginPC   bool
	Worker     bool
	Controller bool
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
	Pending   bool
	Uncertain bool
	Spot      bool
	Billable  *time.Duration
	HourlyUSD *float64
	ActualUSD *float64
}
