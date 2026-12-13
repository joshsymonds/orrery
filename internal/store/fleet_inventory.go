package store

import (
	"context"
	"fmt"
	"slices"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// FleetInventory is one controller snapshot, before any interpretation of the
// reported names, protobufs or timestamps. It includes gone rows.
type FleetInventory struct {
	Hosts   []FleetHost
	Reports []HostReport
	Health  []HostHealth
}

// FleetInventory reads all three inventories in one read-only transaction.
// Missing or busy stores return ErrUnavailable, not an empty fleet.
func (r *Reader) FleetInventory(ctx context.Context) (FleetInventory, error) {
	var snapshot FleetInventory
	err := r.readEngine(ctx, func(queries *sqlcgen.Queries) error {
		hosts, err := queries.ListFleetHosts(ctx)
		if err != nil {
			return fmt.Errorf("list fleet hosts: %w", err)
		}
		reports, err := queries.ListHostReports(ctx)
		if err != nil {
			return fmt.Errorf("list host reports: %w", err)
		}
		health, err := queries.ListNewestHostHealth(ctx)
		if err != nil {
			return fmt.Errorf("list newest host health: %w", err)
		}
		for _, row := range hosts {
			snapshot.Hosts = append(snapshot.Hosts, FleetHost{
				Name: row.Name, Class: row.Class, State: FleetHostState(row.State),
				CPUs: int(sizeOf(row.Cpus)), MemBytes: sizeOf(row.MemBytes),
				GPUs: int(sizeOf(row.Gpus)), VRAMBytes: sizeOf(row.VramBytes), Listed: timeOfMilli(row.Listed),
			})
		}
		for _, row := range reports {
			snapshot.Reports = append(snapshot.Reports, hostReportOf(row))
		}
		for _, row := range health {
			snapshot.Health = append(snapshot.Health, hostHealthOf(row))
		}
		return nil
	})
	return snapshot, err
}

func sameTarget(a, b fleet.CapacityIdentity) bool {
	return a.Generation == b.Generation && a.LaunchID == b.LaunchID && a.ProviderID == b.ProviderID &&
		proto.Equal(a.Machine, b.Machine)
}

func sameUse(a, b fleet.CapacityUse) bool {
	if !sameTarget(a.Target, b.Target) {
		return false
	}
	a.Target, b.Target = fleet.CapacityIdentity{}, fleet.CapacityIdentity{}
	return a == b
}

func sameOccupancy(a, b fleet.CapacityOccupancy) bool {
	return a.Complete && b.Complete && slices.Equal(a.Unresolved, b.Unresolved) &&
		slices.EqualFunc(a.Uses, b.Uses, sameUse)
}

func managedMachine(head fleet.CapacitySnapshot, machine *fleetv1.FleetMachine) bool {
	id := machine.GetMachineId()
	if id == "" {
		return false
	}
	matches := func(t fleet.CapacityIdentity) bool {
		return id == t.Machine.GetMachineId() || id == t.Name || id == t.ProviderID
	}
	if matches(head.Target) || slices.ContainsFunc(head.Fenced, matches) {
		return true
	}
	if head.Observation != nil {
		return slices.ContainsFunc(head.Observation.Provider.Instances, func(i fleet.Instance) bool {
			return i.ID == id || i.Machine.GetMachineId() == id
		})
	}
	return false
}

func (s capacityState) legacyReservations(head fleet.CapacitySnapshot) []fleet.CapacityReservation {
	var reservations []fleet.CapacityReservation
	for _, host := range s.hosts {
		if host.State == string(FleetHostGone) || (head.Class != "" && head.Class != host.Class) {
			continue
		}
		if head.Slot == "" &&
			slices.ContainsFunc(s.heads, func(h fleet.CapacitySnapshot) bool { return h.Class == host.Class }) {
			continue
		}
		reservation := fleet.CapacityReservation{Class: host.Class, Name: host.Name, State: host.State}
		if host.State == string(FleetHostLaunching) {
			// The legacy launch placeholder is named for its reattachment session.
			reservation.SessionID = host.Name
		}
		reservations = append(reservations, reservation)
	}
	return reservations
}

func (s capacityState) occupancy(head fleet.CapacitySnapshot) fleet.CapacityOccupancy {
	out := fleet.CapacityOccupancy{Complete: true, Unresolved: s.legacyReservations(head)}
	if obs := head.Observation; obs != nil {
		for _, instance := range obs.Provider.Instances {
			if obs.OwnershipVerified && instance.ID != "" && instance.ID == head.Target.ProviderID &&
				proto.Equal(head.Target.Machine, instance.Machine) {
				continue
			}
			out.Unresolved = append(
				out.Unresolved,
				fleet.CapacityReservation{Class: obs.Provider.Class, Name: instance.ID, State: "external"},
			)
		}
	}
	// The slot journal owns collection and holder acknowledgements, R1 owns
	// lease release and completion. Neither is a substitute for the other.
	out.Uses = slices.Clone(head.Uses)
	for _, history := range s.requests {
		for _, use := range requestUses(history, head) {
			out.Uses = mergeUse(out.Uses, use)
		}
	}
	return out
}

func machineTarget(head fleet.CapacitySnapshot, machine *fleetv1.FleetMachine) fleet.CapacityIdentity {
	target := fleet.CapacityIdentity{Machine: machine}
	if proto.Equal(head.Target.Machine, machine) {
		target = head.Target
	}
	for _, fence := range head.Fenced {
		if proto.Equal(fence.Machine, machine) {
			target = fence
		}
	}
	return target
}

func requestUses(history fleet.History, head fleet.CapacitySnapshot) []fleet.CapacityUse {
	var uses []fleet.CapacityUse
	var owner fleet.CapacityUse
	for _, record := range history.Records {
		switch {
		case record.GetLease() != nil:
			for n := range uses {
				uses[n].Released = true
			}
			lease := record.GetLease()
			owner = fleet.CapacityUse{}
			if lease.Released || !managedMachine(head, lease.Machine) {
				continue
			}
			target := machineTarget(head, lease.Machine)
			owner = fleet.CapacityUse{
				RequestID: record.RequestId,
				LeaseID:   record.RecordId,
				GrantID:   lease.GrantId,
				HolderID:  lease.HolderId,
				Target:    target,
			}
			uses = append(uses, owner)
		case record.GetAttempt() != nil && owner.LeaseID != "":
			if owner.AttemptID != "" {
				uses = append(uses, owner)
			}
			owner.AttemptID = record.RecordId
			uses[len(uses)-1] = owner
		case record.GetResult() != nil && owner.AttemptID != "":
			last := &uses[len(uses)-1]
			last.ResultID = record.RecordId
			last.EffectUncertain = record.GetResult().EffectUncertain
			last.Collection = fleet.CollectionPending
		}
	}
	return uses
}

func mergeUse(uses []fleet.CapacityUse, use fleet.CapacityUse) []fleet.CapacityUse {
	for n, saved := range uses {
		if saved.LeaseID != use.LeaseID || (saved.AttemptID != "" && saved.AttemptID != use.AttemptID) {
			continue
		}
		use.HolderResolved = saved.HolderResolved
		use.SessionID = saved.SessionID
		use.WakeID = saved.WakeID
		if saved.ResultID == use.ResultID && saved.Collection == fleet.CollectionComplete {
			use.Collection = saved.Collection
		}
		uses[n] = use
		return uses
	}
	return append(uses, use)
}
