package fleetinstall

import (
	"context"
	"slices"
	"time"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/hosts"
)

// Provider pins the single controller custody domain for a spot installation.
// Slot is the private journal key, independent of a route name or boot. The
// inventory rechecks these bounds and supplies independent worker identities.
type Provider struct {
	Slot      fleet.CapacitySlot
	Class     hosts.Class
	Inventory fleet.InventoryReader
	BudgetUSD float64
	MaxAge    time.Duration
}

// Bounds copies the installation policy, including the configured reach.
func (p Provider) Bounds() fleet.Class {
	return fleet.Class{Name: p.Class.Name, Launcher: p.Class.Launcher, Reach: slices.Clone(p.Class.Reach),
		Most: &p.Class.Most, BudgetUSD: &p.BudgetUSD, SpotOnly: true}
}

// Guard admits only the current reservation. The caller rechecks the exact
// intent, both sets of owners and live observations in issue. The controller's
// winning insertion and the launcher's atomic operation claim provide single
// dispatch even if two processes see the same revision.
func (p Provider) Guard(ctx context.Context, op fleet.CapacityOperation, issue func() error) error {
	if ctx.Err() != nil || op.Slot != p.Slot || op.Class != p.Class.Name || op.Launcher != p.Class.Launcher ||
		p.Class.Most != 1 || issue == nil {
		return fleet.ErrCapacityUnavailable
	}
	switch op.Action {
	case fleet.CapacityLaunch, fleet.CapacityReplace:
		if op.Target.Generation != op.Revision || op.Target.LaunchID != op.OperationID {
			return fleet.ErrCapacityUnavailable
		}
	case fleet.CapacityRetire:
		if op.Target.Region == "" || op.Target.ProviderID == "" ||
			op.Target.Machine.GetIncarnation() != op.Target.Region+"/"+op.Target.ProviderID {
			return fleet.ErrCapacityUnavailable
		}
	default:
		return fleet.ErrCapacityUnavailable
	}
	return issue()
}
