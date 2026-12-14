package main

import (
	"slices"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetinstall"
)

// productionFleetInputs reads the private service contract. The legacy daemon
// has only the three class commands on vermissian. None implements a guard.
// Never combine partial installations or discover authority via command output.
func productionFleetInputs(services ...*fleetInstallation) capacityInputs {
	if len(services) != 1 || services[0] == nil {
		return capacityInputs{unavailable: "no unique private provider installation or external guard"}
	}
	inputs := services[0].capacity
	if installed := inputs.provider; installed != nil {
		if inputs.authority.Slot != "" || inputs.source != nil || inputs.guard != nil || inputs.facts != nil ||
			inputs.destruction != nil ||
			inputs.unavailable != "" {
			return capacityInputs{unavailable: "conflicting provider installations"}
		}
		inputs = capacityInputs{
			authority: enginehost.CapacityAuthority{
				Slot:      installed.Slot,
				Class:     installed.Bounds(),
				Inventory: installed.Inventory,
			},
			guard:  installed.Guard,
			source: &spotSource{Class: installed.Class, MaxAge: installed.MaxAge},
		}
	}
	return inputs.validateProvider()
}

func (inputs capacityInputs) validateProvider() capacityInputs {
	pin := inputs.authority
	class := pin.Class
	if pin.Slot == "" || class.Name == "" || class.Launcher == "" {
		return capacityInputs{unavailable: "private slot identity incomplete"}
	}
	// Restore the latch even when a port is unavailable. Do not publish a
	// subset of the installation as permission to use an occupied machine.
	closed := capacityInputs{authority: enginehost.CapacityAuthority{Slot: pin.Slot,
		Class: fleet.Class{Name: class.Name, Launcher: class.Launcher}}}
	switch {
	case inputs.guard == nil:
		closed.unavailable = "external provider guard unavailable"
	case fleetinstall.Missing(pin.Inventory):
		closed.unavailable = "private worker inventory unavailable"
	case inputs.source != nil:
		if !pinSpotSource(&inputs, class) {
			closed.unavailable = "invalid protected launcher installation"
		}
	case fleetinstall.Missing(inputs.facts):
		closed.unavailable = "private provider observations unavailable"
	case fleetinstall.Missing(inputs.destruction):
		closed.unavailable = "exact destruction verifier unavailable"
	}
	if closed.unavailable != "" {
		return closed
	}
	// Freeze supplied bounds at service read. CanBind checks their
	// values against the class before publication. Inventory continues
	// to read current policy, including inside the external guard.
	if class.Most != nil {
		class.Most = new(*class.Most)
	}
	if class.BudgetUSD != nil {
		class.BudgetUSD = new(*class.BudgetUSD)
	}
	class.Reach = slices.Clone(class.Reach)
	inputs.authority.Class = class
	return inputs
}

func pinSpotSource(inputs *capacityInputs, class fleet.Class) bool {
	source := *inputs.source
	cfg := source.Class
	if !fleetinstall.Missing(inputs.facts) || !fleetinstall.Missing(inputs.destruction) ||
		cfg.Name != class.Name || cfg.Launcher != class.Launcher || class.BudgetUSD == nil ||
		source.MaxAge <= 0 || !enginehost.OperationLauncher(cfg) {
		return false
	}
	source.Class.Launch = slices.Clone(cfg.Launch)
	source.Class.List = slices.Clone(cfg.List)
	source.Class.Retire = slices.Clone(cfg.Retire)
	source.Class.Reach = slices.Clone(cfg.Reach)
	inputs.source = &source
	return true
}
