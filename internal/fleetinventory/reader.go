// Package fleetinventory derives the dormant private view from controller
// files and records. It never runs provider, pool or project commands.
package fleetinventory

import (
	"context"
	"errors"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"slices"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/hosts"
	"github.com/joshsymonds/orrery/internal/pools"
	"github.com/joshsymonds/orrery/internal/store"
)

// Reader accepts only controller-owned dependencies. In particular, neither
// the project nor a list result may supply the bindings in Trust.
type Reader struct {
	Getenv func(string) string
	Store  *store.Reader
	Trust  Trust
}

// Trust contains independent identity pins and policy from trusted adapters,
// not a second configuration file. It cannot add a class, reach or pool.
type Trust struct {
	Bindings   []fleet.Authority
	Routes     []fleet.Reach
	Known      fleet.Catalog
	Policy     *fleetv1.FleetComponent
	OutputCap  fleet.Outputs
	BudgetsUSD map[string]float64
}

// ReadInventory loads the three private files only. Private parser errors
// may quote credentials or commands; return only the source of the failure.
func (r Reader) ReadInventory(ctx context.Context, facts fleet.Facts) (fleet.Inventory, error) {
	getenv := r.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	file, err := hosts.Load(getenv)
	if err != nil {
		return fleet.Inventory{}, errors.New("cannot read private hosts.toml")
	}
	classes, err := hosts.LoadClasses(getenv, file)
	if err != nil {
		return fleet.Inventory{}, errors.New("cannot read private classes.toml")
	}
	return r.snapshot(ctx, getenv, file, classes, facts)
}

func (r Reader) snapshot(
	ctx context.Context,
	getenv func(string) string,
	file hosts.File,
	classes []hosts.Class,
	facts fleet.Facts,
) (fleet.Inventory, error) {
	machine, err := machinePools(getenv)
	if err != nil {
		return fleet.Inventory{}, err
	}
	inventory := fleet.Inventory{
		Facts: facts, Pools: machine, Hosts: r.Trust.hosts(file, classes),
		Routes: r.Trust.Routes, Known: r.Trust.Known, Policy: r.Trust.Policy, OutputCap: r.Trust.OutputCap,
	}
	for _, class := range classes {
		bound := fleet.Class{Name: class.Name, Hosts: class.Hosts, Reach: class.Reach, Launcher: class.Launcher}
		if class.Launched() {
			bound.Most, bound.SpotOnly = &class.Most, true
			if budget, ok := r.Trust.BudgetsUSD[class.Name]; ok {
				bound.BudgetUSD = &budget
			}
		}
		inventory.Classes = append(inventory.Classes, bound)
	}
	if readErr := r.recorded(ctx, &inventory); readErr != nil {
		return fleet.Inventory{}, readErr
	}
	return inventory, nil
}

func machinePools(getenv func(string) string) ([]fleet.Pool, error) {
	path, err := hosts.Path(getenv)
	if err != nil {
		return nil, errors.New("cannot locate private pools.toml")
	}
	path = filepath.Join(filepath.Dir(path), "pools.toml")
	data, err := os.ReadFile(filepath.Clean(path))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, errors.New("cannot read private pools.toml")
	}
	parsed, err := pools.Parse(path, data)
	if err != nil {
		return nil, errors.New("invalid private pools.toml")
	}
	merged, err := pools.Merge(parsed)
	if err != nil {
		return nil, errors.New("conflicting private pools.toml membership")
	}
	var result []fleet.Pool
	for _, pool := range merged {
		result = append(result, fleet.Pool{Name: pool.Name, Host: pool.Host, Members: pool.Members, Cap: pool.Cap})
	}
	return result, nil
}

func (trust Trust) hosts(file hosts.File, classes []hosts.Class) []fleet.Authority {
	var result []fleet.Authority
	if file.Name != "" {
		controller := trust.fixed(file.Name)
		controller.Controller, controller.Worker = true, false
		result = append(result, controller)
	}
	for _, host := range file.Hosts {
		result = append(result, trust.fixed(host.Name))
	}
	for _, binding := range trust.Bindings {
		if slices.ContainsFunc(classes, func(class hosts.Class) bool {
			return class.Launched() && class.Name == binding.LaunchedClass
		}) {
			binding.OriginPC = false
			result = append(result, binding)
		}
	}
	return result
}

func (trust Trust) fixed(name string) fleet.Authority {
	result := fleet.Authority{Name: name}
	found := false
	for _, binding := range trust.Bindings {
		if binding.Name == name && binding.LaunchedClass == "" {
			if found {
				return fleet.Authority{Name: name}
			}
			result, found = binding, true
		}
	}
	return result
}

func (r Reader) recorded(ctx context.Context, inventory *fleet.Inventory) error {
	if r.Store == nil {
		inventory.StoreUnavailable = true
		return nil
	}
	snapshot, err := r.Store.FleetInventory(ctx)
	if errors.Is(err, store.ErrUnavailable) {
		inventory.StoreUnavailable = true
		return nil
	}
	if err != nil {
		return errors.New("cannot read controller fleet snapshot")
	}
	inventory.Facts.Providers = mergeListed(inventory.Facts.Providers, snapshot.Hosts)
	for _, report := range snapshot.Reports {
		var beat fleetv1.Heartbeat
		if err = proto.Unmarshal(report.Heartbeat, &beat); err != nil {
			return errors.New("invalid recorded heartbeat")
		}
		inventory.Recorded = append(inventory.Recorded, fleet.RecordedHost{
			Name: report.Host, Heard: report.Heard, Transport: beat.GetProtocol(), Features: beat.GetFleetFeatures(),
		})
	}
	for _, row := range snapshot.Health {
		var health fleetv1.Health
		if err = proto.Unmarshal(row.Health, &health); err != nil {
			return errors.New("invalid recorded health")
		}
		index := slices.IndexFunc(
			inventory.Recorded,
			func(host fleet.RecordedHost) bool { return host.Name == row.Host },
		)
		if index < 0 {
			index = len(inventory.Recorded)
			inventory.Recorded = append(inventory.Recorded, fleet.RecordedHost{Name: row.Host})
		}
		host := &inventory.Recorded[index]
		host.Received = row.Received
		host.Hardware, host.Free = readings(health.GetReadings())
	}
	return nil
}

// No historical aggregate GPU memory is a per-device total.
func readings(sample *fleetv1.HostReadings) (fleet.Dimensions, fleet.Dimensions) {
	var total, free fleet.Dimensions
	if cores := float64(sample.GetCpus()); cores > 0 {
		total.CPUCores = &cores
	}
	if count := sample.GetGpus(); count > 0 {
		total.GPUCount = &count
	}
	if size := sample.GetMemTotal(); size > 0 && size <= math.MaxInt64 {
		ram := int64(size)
		total.RAMBytes = &ram
		if available := sample.GetMemAvailable(); available <= size && available <= math.MaxInt64 {
			remaining := int64(available)
			free.RAMBytes = &remaining
		}
	}
	return total, free
}

// Retain unresolved occupancy even when an adapter omits it. The old list
// cannot establish identity, spot, budget, freshness or billable duration.
func mergeListed(supplied []fleet.Provider, rows []store.FleetHost) []fleet.Provider {
	providers := slices.Clone(supplied)
	for index := range providers {
		providers[index].Instances = slices.Clone(providers[index].Instances)
	}
	for _, row := range rows {
		if row.State == store.FleetHostGone {
			continue
		}
		index := slices.IndexFunc(providers, func(provider fleet.Provider) bool { return provider.Class == row.Class })
		if index < 0 {
			index = len(providers)
			providers = append(providers, fleet.Provider{Class: row.Class, Uncertain: true})
		}
		provider := &providers[index]
		match := slices.IndexFunc(
			provider.Instances,
			func(instance fleet.Instance) bool { return instance.ID == row.Name },
		)
		if match >= 0 {
			provider.Instances[match].Listed = row.Listed
			continue
		}
		provider.Instances = append(provider.Instances, fleet.Instance{
			ID: row.Name, Listed: row.Listed, Pending: row.State == store.FleetHostLaunching, Uncertain: true,
		})
	}
	return providers
}
