package delivery

import (
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"google.golang.org/protobuf/encoding/protojson"

	"github.com/joshsymonds/vada/internal/delivery/scheduling/fleet"
	"github.com/joshsymonds/vada/internal/delivery/scheduling/transport"
	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
)

// The controller operator supplies verified instance-to-command-route
// bindings independently of node reports. Never read this from a checkout,
// conversation, host heartbeat or scheduling request.
const machineInventory = "machine-inventory.json"

type machineOffer struct {
	Name         string   `json:"name"`
	Provider     string   `json:"provider"`
	Instance     string   `json:"instance"`
	Type         string   `json:"type,omitempty"`
	Root         string   `json:"root"`
	Boot         string   `json:"boot"`
	Platform     string   `json:"platform"`
	CPUs         int64    `json:"cpus"`
	MemoryMiB    int64    `json:"memoryMib"`
	StorageMiB   int64    `json:"storageMib,omitempty"`
	Capabilities []string `json:"capabilities,omitempty"`
	HourlyMicros int64    `json:"hourlyMicros"`
	Expires      int64    `json:"expires,omitempty"`
}

type machineRule struct {
	Name     string   `json:"name"`
	Type     bool     `json:"type,omitempty"`
	Provider string   `json:"provider"`
	Instance string   `json:"instance,omitempty"`
	Project  string   `json:"project"`
	Bindings bool     `json:"bindings,omitempty"`
	Hourly   int64    `json:"hourly"`
	Budget   int64    `json:"budget"`
	Excluded []string `json:"excluded,omitempty"`
	// A directly enrolled configured node keeps its approved root.
	Direct *machineOffer `json:"direct,omitempty"`
}

func (c *Controller) inventory() map[string]machineOffer {
	var entries []machineOffer
	if c.root == "" || readPrivate(filepath.Join(c.root, machineInventory), &entries) != nil {
		return nil
	}
	offers := make(map[string]machineOffer)
	seen := map[string]bool{}
	for _, o := range entries {
		key := o.Provider + "/" + o.Instance
		if offers[o.Name].Name != "" || seen[key] {
			return nil
		}
		seen[key] = true
		if !o.valid(c) {
			continue
		}
		offers[o.Name] = o
	}
	return offers
}

func (o machineOffer) spec(budget int64) *v1.FleetHost {
	return &v1.FleetHost{Name: o.Name, Cpus: o.CPUs, MemoryMib: o.MemoryMiB, StorageMib: o.StorageMiB,
		Capabilities: o.Capabilities, HourlyMicros: o.HourlyMicros, BudgetMicros: budget,
		Transient: o.Expires != 0, Expires: o.Expires}
}

func (r *machineRule) permits(o machineOffer) bool {
	if r.Provider != o.Provider || o.HourlyMicros > r.Hourly || slices.Contains(r.Excluded, o.Instance) {
		return false
	}
	if r.Type {
		return r.Name == o.Type
	}
	return r.Name == o.Name && r.Instance == o.Instance
}

func (r *machineRule) enrollment(o machineOffer) (enrolled, error) {
	data, err := protojson.Marshal(o.spec(r.Budget))
	if err != nil {
		return enrolled{}, fmt.Errorf("encode machine: %w", err)
	}
	target := transport.Target{Host: o.Name, Root: o.Root, Boot: o.Boot, Platform: o.Platform}
	if o.Expires != 0 {
		target.Expires = time.UnixMilli(o.Expires).UTC()
	}
	return enrolled{Instance: o.Instance, Target: target, Host: data, Rule: r.Name, Identity: digestOf(o)}, nil
}

func (r *roster) verified(m enrolled, offers map[string]machineOffer) bool {
	if m.Rule == "" {
		return true
	}
	rule, ok := r.Machines[m.Rule]
	if !ok {
		return false
	}
	o := offers[m.Target.Host]
	if rule.Direct != nil {
		o = *rule.Direct
	}
	return rule.permits(o) && digestOf(o) == m.Identity
}

func (c *Controller) machineCurrent(ctx context.Context, host string, target transport.Target) bool {
	r, _, err := c.roster(ctx)
	m, ok := r.Hosts[host]
	if err != nil || !ok || m.Target.Root != target.Root {
		return false
	}
	if m.Rule == "" {
		return true
	}
	return (r.Machines[m.Rule].Direct != nil || m.Target.Boot == target.Boot) && r.verified(m, c.inventory())
}

// Reconcile desired membership without asking the model. Absence fences
// dispatch but cannot prove a boot was lost. Preserve reservations, drains,
// policy and accounts. Only explicit removal forgets a member.
func (c *Controller) reconcileMachines(ctx context.Context) error {
	c.owning.Lock()
	defer c.owning.Unlock()
	r, _, err := c.recoverRoster(ctx)
	if err != nil {
		return err
	}
	if len(r.Machines) == 0 {
		return nil
	}
	wanted, err := r.desiredMachines(c.inventory())
	if err != nil {
		return err
	}
	for name, m := range r.Hosts {
		if m.Rule == "" {
			continue
		}
		if _, ok := wanted[name]; ok {
			continue
		}
		if failure := c.amendHost(
			ctx,
			name,
			func(h *fleet.Host) bool { h.Unavailable = true; return true },
		); failure != nil {
			return failure
		}
	}
	for name, m := range wanted {
		rule := r.Machines[m.Rule]
		if failure := c.syncMachine(ctx, r.Hosts[name], m, rule); failure != nil {
			return failure
		}
	}
	return nil
}

func (c *Controller) syncMachine(ctx context.Context, old, m enrolled, rule machineRule) error {
	name := m.Target.Host
	st, err := c.hostStatus(ctx, name)
	if err != nil {
		return err
	}
	if old.Identity == m.Identity && st != nil && !st.Host.Unavailable {
		return nil
	}
	if old.Identity != m.Identity {
		// Do not redirect an old reservation to a replacement instance.
		if st != nil {
			if busy, failure := c.fenceMachine(ctx, name); busy || failure != nil {
				return failure
			}
		}
		if failure := c.writeOwner(ctx, func(r *roster) error {
			r.Hosts[name] = m
			r.FleetRevision++
			delete(r.Realized, name)
			return nil
		}); failure != nil {
			return failure
		}
	}
	h := new(v1.FleetHost)
	if err = protojson.Unmarshal(m.Host, h); err != nil {
		return fmt.Errorf("decode inventory: %w", err)
	}
	host := (&fleetChange{Enroll: &m}).host(h)
	host.ForProject, host.SourceOnly = rule.Project, !rule.Bindings
	if rule.Type {
		host.Pool = rule.Provider + "/" + rule.Name
	}
	return c.setHost(ctx, host)
}

func localCapacity() (int64, int64) {
	total, _, err := memoryCapacity(os.DirFS("/"))
	if err != nil {
		return 0, 0
	}
	return int64(runtime.NumCPU()), total / mebibyte
}

func (c *Controller) inventoryFacts() string {
	offers := c.inventory()
	var out strings.Builder
	if cpus, mem := localCapacity(); cpus > 0 && c.host != "" && offers[c.host].Name == "" {
		fmt.Fprintf(
			&out,
			"\nController %s (%s/%s), detected %d CPU, %d MiB",
			c.host,
			runtime.GOOS,
			runtime.GOARCH,
			cpus,
			mem,
		)
	}
	for _, name := range slices.Sorted(maps.Keys(offers)) {
		o := offers[name]
		fmt.Fprintf(
			&out,
			"\nAvailable %s (%s %s, %s), %d CPU, %d MiB, capabilities %s, %d micros/hour",
			name,
			o.Provider,
			o.Type,
			o.Platform,
			o.CPUs,
			o.MemoryMiB,
			strings.Join(o.Capabilities, ", "),
			o.HourlyMicros,
		)
		if o.Expires > 0 {
			fmt.Fprintf(&out, ", until %s", time.UnixMilli(o.Expires).UTC().Format(time.RFC3339))
		}
	}
	return out.String()
}

func (o machineOffer) valid(c *Controller) bool {
	if !validID(o.Name) || !validID(o.Provider) || !validID(o.Instance) || o.Type != "" && !validID(o.Type) {
		return false
	}
	if o.Root == "" || o.Boot == "" || o.Platform == "" || o.HourlyMicros < 0 {
		return false
	}
	if (o.Type != "" || o.HourlyMicros > 0) && o.Expires == 0 {
		return false
	}
	if o.Expires > 0 && o.Expires <= c.now().UnixMilli() {
		return false
	}
	return c.checkHost(o.spec(0)) == nil
}

func (r *roster) desiredMachines(offers map[string]machineOffer) (map[string]enrolled, error) {
	wanted := map[string]enrolled{}
	for _, id := range slices.Sorted(maps.Keys(r.Machines)) {
		rule := r.Machines[id]
		candidates := offers
		if rule.Direct != nil {
			candidates = map[string]machineOffer{id: *rule.Direct}
		}
		for name, o := range candidates {
			if !rule.permits(o) {
				continue
			}
			if old, ok := r.Hosts[name]; ok && old.Rule != id {
				continue
			}
			m, failure := rule.enrollment(o)
			if failure != nil {
				return nil, failure
			}
			wanted[name] = m
		}
	}
	return wanted, nil
}

func (c *Controller) fenceMachine(ctx context.Context, name string) (bool, error) {
	if err := c.amendHost(ctx, name, func(h *fleet.Host) bool { h.Unavailable = true; return true }); err != nil {
		return false, err
	}
	snap, err := c.ledger.Active(ctx)
	if err != nil {
		return false, fmt.Errorf("inspect prior machine: %w", err)
	}
	return slices.ContainsFunc(snap.Live, func(r fleet.Reservation) bool { return r.Host == name }), nil
}
