package fleet

import (
	"testing"

	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

func TestFleetR9_ClientLimits(t *testing.T) {
	candidate := privateCandidate()
	inv := &candidate.Inventory
	host := &inv.Hosts[1]
	host.Worker, host.OriginPC = false, true
	host.Mapping, host.BootID = "binding", "boot"
	host.Resources = nil
	inv.Classes[0].Reach = []string{host.Name}
	inv.Routes[0].Origin = host.Machine
	inv.Pools = []Pool{{Host: host.Name, Name: "local", Members: []string{"kit"}, Cap: 1}}
	candidate.Origin = host.Machine
	candidate.Profile.Locality = LocalityOrigin
	candidate.DeviceIDs = nil
	candidate.Profile.Exclusive.Device = false
	candidate.Profile.Capabilities = Capabilities{Platform: "linux", Tools: []string{"paper4"}}
	candidate.Profile.Minimum.GPUCount = nil
	candidate.Profile.Minimum.VRAMBytes = nil
	inv.Facts.Origin = inv.Facts.Machines[0]
	obs := &inv.Facts.Origin
	obs.Mapping, obs.BootID = host.Mapping, host.BootID
	inv.Facts.Machines[0] = *obs
	admission := ClientAdmission{
		Connection: "session",
		Assertion:  "single",
		Lease: ClientLease{
			Work:      "body",
			Directory: "/repo",
			Process: ClientProcess{
				Host:        host.Name,
				MachineID:   host.Machine.MachineId,
				Incarnation: host.Machine.Incarnation,
				BootID:      host.BootID,
				PID:         1,
				Start:       1,
			},
		},
	}
	constraints := Constraints{}
	check, charge := constraints.PackClient(admission, candidate, nil)
	if !check.Satisfied || charge.RAM != 600 || charge.CPU != 1.5 {
		t.Fatalf("local packing: %+v %+v", check, charge)
	}
	if constraints.Check(candidate).Satisfied || host.Worker {
		t.Fatal("promoted client")
	}
	refuse := func(reason string, active ...Allocation) {
		t.Helper()
		if check, _ := constraints.PackClient(admission, candidate, active); check.Satisfied {
			t.Fatalf("accepted %s", reason)
		}
	}
	refuse(
		"shared heap already charged to physical RAM",
		Allocation{RAM: 1401, Heaps: map[string]int64{"shared": 1401}},
	)
	inv.Pools[0].Host = "elsewhere"
	refuse("incompatible pool")
	inv.Pools[0].Host = host.Name
	inv.Facts.PoolHolds = []PoolHold{{Host: host.Name, Member: "kit"}}
	refuse("held member")
	inv.Facts.PoolHolds = nil
	obs.Hardware.RAMBytes = nil
	refuse("unknown total")
	obs.Hardware.RAMBytes = new(int64(599))
	refuse("insufficient total")
	obs.Hardware.RAMBytes = new(int64(2000))
	lease := &fv.FleetLease{Machine: host.Machine, ExclusiveHost: true}
	inv.Facts.Leases = []*fv.FleetRecord{{Body: &fv.FleetRecord_Lease{Lease: lease}}}
	refuse("exclusive lease")
	inv.Facts.Leases = nil
	obs.Toolchains = nil
	refuse("unavailable locked toolchain")
}
