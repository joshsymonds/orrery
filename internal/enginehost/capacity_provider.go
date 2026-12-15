package enginehost

import (
	"context"
	"errors"
	"math"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/hosts"
)

// CapacityGuard serializes Orrery effects against the durable slot intent.
// Invoke issue synchronously once or refuse. The reservation covers detached
// and disconnected effects until reconciliation. Manual callers do not take
// this guard. Check for foreign occupancy again on every observation.
type CapacityGuard func(ctx context.Context, operation fleet.CapacityOperation, issue func() error) error

// CapacityLauncher is assembled only from controller dependencies. Class is
// the existing private hosts.LoadClasses result; no argv comes from a ruling,
// observation, request or journal. Facts is independent of the names-only list.
type CapacityLauncher struct {
	// InterventionGuard is the private provider guard before ordinary idle-only checks.
	InterventionGuard CapacityGuard
	control           *CapacityController
	Authority         CapacityAuthority
	Class             hosts.Class
	Hosts             hostexec.Hosts
	LaunchDir         string
	Facts             CapacityObserver
	Guard             CapacityGuard
	BeforeIssue       func(context.Context, fleet.CapacityOperation) bool
	Now               func() time.Time
}

var (
	_ CapacityProvider = (*CapacityLauncher)(nil)
	_ CapacityObserver = (*CapacityLauncher)(nil)
)

// OperationLauncher recognizes the private class command protocol. Its
// shape prevents an unsafe downgrade, and never grants permission by itself.
func OperationLauncher(class hosts.Class) bool {
	return len(class.Launch) == 3 && class.Launch[0] != "" &&
		slices.Equal(class.Launch[1:], []string{"launch", class.Name}) &&
		slices.Equal(class.Retire, []string{class.Launch[0], "retire"}) &&
		slices.Equal(class.List, []string{class.Launch[0], "list", class.Name})
}

// CanBind checks private installation inputs only, not current permission.
// A saved identity can require a barrier without supplying any of these.
func (launcher *CapacityLauncher) CanBind() bool {
	pin := launcher.Authority
	class := pin.Class
	return launcher.bound(pin.Slot, class.Name, class.Launcher) && class.SpotOnly &&
		class.Most != nil && *class.Most == 1 && class.BudgetUSD != nil &&
		*class.BudgetUSD > 0 && !math.IsInf(*class.BudgetUSD, 0) && !missingFleetPort(pin.Inventory) &&
		!missingFleetPort(launcher.Facts) && launcher.Guard != nil && launcher.Now != nil
}

func (launcher *CapacityLauncher) bound(slot fleet.CapacitySlot, class, host string) bool {
	pin, cfg := launcher.Authority, launcher.Class
	return slot != "" && slot == pin.Slot && class == pin.Class.Name && host == pin.Class.Launcher &&
		class == cfg.Name && host == cfg.Launcher && host != "" && !missingFleetPort(launcher.Hosts) &&
		cfg.Most == 1 && cfg.Limit > 0 && slices.Equal(cfg.Reach, pin.Class.Reach) &&
		len(cfg.List) != 0 && len(cfg.Launch) != 0 && len(cfg.Retire) != 0 && launcher.LaunchDir != ""
}

// ObserveCapacity requires agreement, not a union that could turn an unrelated
// occupant into our own. Instance.ID is the private list name; ProviderID and
// the authenticated boot come from independent facts.
func (launcher *CapacityLauncher) ObserveCapacity(
	ctx context.Context,
	head fleet.CapacitySnapshot,
) (fleet.CapacityObservation, error) {
	if !launcher.bound(head.Slot, head.Class, head.Launcher) || missingFleetPort(launcher.Facts) {
		return fleet.CapacityObservation{}, fleet.ErrCapacityUnavailable
	}
	names, err := (LauncherLister{Hosts: launcher.Hosts}).List(ctx, launcher.Class)
	if err != nil {
		return fleet.CapacityObservation{}, fleet.ErrCapacityUnavailable
	}
	obs, err := launcher.Facts.ObserveCapacity(ctx, head)
	if err != nil {
		return fleet.CapacityObservation{}, fleet.ErrCapacityUnavailable
	}
	if len(names) != len(obs.Provider.Instances) {
		// A stale list cannot erase independently observed occupants. Keep
		// their coordinates charged but disallow every provider action.
		if len(obs.Occupants) != 0 {
			obs.Provider.ListFailed = true
			obs.SerializedGuard = false
			return obs, nil
		}
		return fleet.CapacityObservation{}, fleet.ErrCapacityUnavailable
	}
	for _, name := range names {
		if !slices.ContainsFunc(
			obs.Provider.Instances,
			func(instance fleet.Instance) bool { return instance.ID == name },
		) {
			return fleet.CapacityObservation{}, fleet.ErrCapacityUnavailable
		}
	}
	obs.SerializedGuard = obs.SerializedGuard && launcher.Guard != nil && launcher.Now != nil
	return obs, nil
}

var operationID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

func (launcher *CapacityLauncher) accepts(op fleet.CapacityOperation) bool {
	return launcher.bound(op.Slot, op.Class, op.Launcher) && operationID.MatchString(op.OperationID) &&
		op.Revision > 0 &&
		op.HolderID == "holder-"+op.OperationID &&
		op.SessionID == "capacity-"+op.OperationID
}

// Dispatch runs only for a newly inserted reservation. Re-list and re-check
// inside the provider guard: even a just-observed vacancy is not a lock.
func (launcher *CapacityLauncher) Dispatch(
	ctx context.Context,
	op fleet.CapacityOperation,
	before fleet.CapacityObservation,
) (*fleet.CapacityReceipt, error) {
	if !launcher.accepts(op) || launcher.Guard == nil || launcher.Now == nil ||
		!permitted(launcher.Authority.Class, before, op.Action) {
		return nil, fleet.ErrCapacityUnavailable
	}
	var receipt *fleet.CapacityReceipt
	called, issued := false, false
	err := launcher.Guard(ctx, op, func() error {
		if called {
			return fleet.ErrCapacityUnavailable
		}
		called = true
		if !launcher.current(ctx, op, before) || ctx.Err() != nil {
			return fleet.ErrCapacityUnavailable
		}
		issued = true
		var issueErr error
		receipt, issueErr = launcher.issue(ctx, op)
		return issueErr
	})
	if err != nil || !issued {
		return receipt, fleet.ErrCapacityUnavailable
	}
	return receipt, nil
}

func (launcher *CapacityLauncher) current(
	ctx context.Context,
	op fleet.CapacityOperation,
	before fleet.CapacityObservation,
) bool {
	head := fleet.CapacitySnapshot{
		Slot:        op.Slot,
		Class:       op.Class,
		Launcher:    op.Launcher,
		Revision:    op.Revision - 1,
		Observation: &before,
	}
	switch op.Action {
	case fleet.CapacityRetire:
		head.Target = op.Target
	case fleet.CapacityLaunch, fleet.CapacityReplace:
		if op.Target.LaunchID != op.OperationID || op.Target.Generation <= 0 {
			return false
		}
	default:
		return false
	}
	obs, fault := launcher.Authority.observe(ctx, launcher, head, launcher.Now)
	return fault == "" && permitted(launcher.Authority.Class, obs, op.Action) &&
		((op.Action == fleet.CapacityRetire && obs.Presence == fleet.CapacityPresent) ||
			(op.Action != fleet.CapacityRetire && obs.Presence == fleet.CapacityAbsent && sameCost(before, obs))) &&
		(launcher.BeforeIssue == nil || launcher.BeforeIssue(ctx, op)) && currentFacts(obs, head, launcher.Now())
}

func (launcher *CapacityLauncher) issue(
	ctx context.Context,
	op fleet.CapacityOperation,
) (*fleet.CapacityReceipt, error) {
	host, err := launcher.Hosts.Host(op.Launcher)
	if err != nil {
		return nil, fleet.ErrCapacityUnavailable
	}
	cfg := launcher.Class
	if op.Action == fleet.CapacityRetire {
		if op.Target.Region == "" || op.Target.ProviderID == "" {
			return nil, fleet.ErrCapacityUnavailable
		}
		argv := append(slices.Clone(cfg.Retire), op.Target.Name, op.OperationID, op.Target.Region, op.Target.ProviderID)
		_, commandErr := host.Command(ctx, hostexec.CommandCall{Argv: argv})
		if commandErr != nil {
			var exit *hostexec.CommandError
			if errors.As(commandErr, &exit) {
				return launcher.receipt(op, exit.ExitCode), fleet.ErrCapacityUnavailable
			}
			return nil, fleet.ErrCapacityUnavailable
		}
		return launcher.receipt(op, 0), nil
	}
	dir, err := host.SessionDir(filepath.Join(launcher.LaunchDir, fleetHoldersName), op.SessionID)
	if err != nil {
		return nil, fleet.ErrCapacityUnavailable
	}
	held, err := host.Launch(ctx, hostexec.Launch{
		StateDir: launcher.LaunchDir,
		Session:  op.SessionID,
		Path:     cfg.Launch[0],
		Args:     append(slices.Clone(cfg.Launch[1:]), op.OperationID),
		Limit:    cfg.Limit,
		Tail:     gateTailDefault,
	})
	if err != nil || held.Detach() != nil {
		return nil, fleet.ErrCapacityUnavailable
	}
	return launcher.exit(host, dir, op), nil
}

func (launcher *CapacityLauncher) exit(
	host hostexec.Host,
	dir string,
	op fleet.CapacityOperation,
) *fleet.CapacityReceipt {
	if exit, recorded := host.ExitRecord(dir); recorded {
		return launcher.receipt(op, exit.Code)
	}
	return nil
}

func (launcher *CapacityLauncher) receipt(op fleet.CapacityOperation, code int) *fleet.CapacityReceipt {
	receipt := &fleet.CapacityReceipt{
		ReceiptID: "receipt-" + op.OperationID, OperationID: op.OperationID, Target: op.Target,
		At: launcher.Now(), Summary: "launcher exited; provider confirmation required", EffectUncertain: true,
	}
	if code >= math.MinInt32 && code <= math.MaxInt32 {
		status := int32(code)
		receipt.ExitStatus = &status
	}
	return receipt
}

// Recover samples a held launch without waiting or starting a new child. A
// missing session is not an exit record; a still live one blocks resolution.
func (launcher *CapacityLauncher) Recover(
	ctx context.Context,
	op fleet.CapacityOperation,
) (*fleet.CapacityReceipt, error) {
	if !launcher.accepts(op) || launcher.Now == nil {
		return nil, fleet.ErrCapacityUnavailable
	}
	if op.Action == fleet.CapacityRetire {
		// Command has no durable exit record to reattach to.
		var receipt *fleet.CapacityReceipt
		return receipt, nil
	}
	host, err := launcher.Hosts.Host(op.Launcher)
	if err != nil {
		return nil, fleet.ErrCapacityUnavailable
	}
	dir, err := host.SessionDir(filepath.Join(launcher.LaunchDir, fleetHoldersName), op.SessionID)
	if err != nil {
		return nil, fleet.ErrCapacityUnavailable
	}
	held, err := host.Reattach(ctx, dir, "")
	if errors.Is(err, hostexec.ErrGone) {
		return launcher.exit(host, dir, op), nil
	}
	if err != nil || held.Detach() != nil {
		return nil, fleet.ErrCapacityUnavailable
	}
	if receipt := launcher.exit(host, dir, op); receipt != nil {
		return receipt, nil
	}
	return nil, fleet.ErrCapacityUnavailable
}

// Forget is idempotent across a crash after the durable receipt. Never stop a
// live child just because a reply was lost.
func (launcher *CapacityLauncher) Forget(
	ctx context.Context,
	op fleet.CapacityOperation,
	receipt fleet.CapacityReceipt,
) error {
	if !launcher.accepts(op) || receipt.OperationID != op.OperationID ||
		receipt.ReceiptID != "receipt-"+op.OperationID {
		return fleet.ErrCapacityUnavailable
	}
	if op.Action == fleet.CapacityRetire {
		return nil
	}
	host, err := launcher.Hosts.Host(op.Launcher)
	if err != nil {
		return fleet.ErrCapacityUnavailable
	}
	dir, err := host.SessionDir(filepath.Join(launcher.LaunchDir, fleetHoldersName), op.SessionID)
	if err != nil || host.Clear(ctx, dir) != nil {
		return fleet.ErrCapacityUnavailable
	}
	return nil
}

func sameCapacity(left, right fleet.CapacityIdentity) bool {
	return left.Generation == right.Generation && left.LaunchID == right.LaunchID &&
		left.Region == right.Region && left.ProviderID == right.ProviderID &&
		left.Name == right.Name &&
		left.Machine.GetMachineId() == right.Machine.GetMachineId() &&
		left.Machine.GetIncarnation() == right.Machine.GetIncarnation()
}

// Do not spend on a changed quote or balance without returning to Warden.
// Unknown is distinct from zero, and elapsed billing is not a quote.
func sameCost(before, after fleet.CapacityObservation) bool {
	a, b := before.Provider, after.Provider
	if a.BudgetRemaining == nil || b.BudgetRemaining == nil || *a.BudgetRemaining != *b.BudgetRemaining {
		return false
	}
	return slices.EqualFunc(a.Instances, b.Instances, func(x, y fleet.Instance) bool {
		return x.HourlyUSD == nil && y.HourlyUSD == nil ||
			x.HourlyUSD != nil && y.HourlyUSD != nil && *x.HourlyUSD == *y.HourlyUSD
	})
}

func permitted(class fleet.Class, obs fleet.CapacityObservation, action fleet.CapacityAction) bool {
	if !obs.SerializedGuard || obs.SafetyShutdown || obs.Permission != fleet.CapacityAuthorized {
		return false
	}
	// An explicitly authorized cleanup does not buy more capacity.
	return slices.Contains(obs.AuthorizedActions, action) &&
		(action == fleet.CapacityRetire || class.WithinBudget(obs.Provider))
}

func (authority CapacityAuthority) observe(
	ctx context.Context,
	source CapacityObserver,
	head fleet.CapacitySnapshot,
	now func() time.Time,
) (fleet.CapacityObservation, string) {
	if missingFleetPort(source) || missingFleetPort(authority.Inventory) {
		return fleet.CapacityObservation{}, "private provider unavailable"
	}
	obs, err := source.ObserveCapacity(ctx, head)
	if err != nil || obs.Slot != authority.Slot || obs.Provider.Class != head.Class ||
		obs.Provider.Launcher != head.Launcher {
		return fleet.CapacityObservation{}, "private list unavailable or inconsistent"
	}
	obs.DenialReason = ""
	inventory, err := authority.Inventory.ReadInventory(
		ctx,
		fleet.Facts{AsOf: now(), Providers: []fleet.Provider{obs.Provider}},
	)
	if err != nil {
		return fleet.CapacityObservation{}, "private inventory unavailable"
	}
	provider, bound := inventory.CapacityBinding(authority.Class)
	if !bound || len(provider.Instances) != len(obs.Provider.Instances) {
		return fleet.CapacityObservation{}, "private binding or occupancy unresolved"
	}
	obs.Provider = provider
	if !currentFacts(obs, head, now()) {
		return obs, "provider facts stale, incomplete or not causally covered"
	}
	if !corroborated(obs, head, inventory) {
		if len(obs.Provider.Instances) > 1 || (len(obs.Provider.Instances) > 0 && !obs.OwnershipVerified) {
			return obs, "occupancy or incarnation unresolved: external or overlapping capacity"
		}
		return obs, "occupancy or incarnation unresolved"
	}
	return obs, ""
}

func currentFacts(obs fleet.CapacityObservation, head fleet.CapacitySnapshot, now time.Time) bool {
	fresh := obs.Provider.Freshness
	if !fresh.Authenticated || fresh.ObservedAt.IsZero() || now.Before(fresh.ObservedAt) ||
		!now.Before(fresh.ValidUntil) {
		return false
	}
	if obs.Provider.ListFailed || obs.Provider.Uncertain || obs.ThroughRevision != head.Revision {
		return false
	}
	if head.Observation != nil && fresh.ObservedAt.Before(head.Observation.Provider.Freshness.ObservedAt) {
		return false
	}
	if head.Pending != nil {
		return obs.CoveredOperation == head.Pending.OperationID
	}
	return obs.CoveredOperation == head.Target.LaunchID
}

func corroborated(obs fleet.CapacityObservation, head fleet.CapacitySnapshot, inventory fleet.Inventory) bool {
	target := obs.Target
	if obs.Presence == fleet.CapacityAbsent {
		return len(obs.Provider.Instances) == 0 && sameCapacity(target, head.Target) &&
			(target.Machine == nil || obs.OwnershipVerified)
	}
	if obs.Presence != fleet.CapacityPresent || !obs.OwnershipVerified || len(obs.Provider.Instances) != 1 ||
		!ownedTarget(head, target) || !inventory.CapacityWorker(head.Class, target.Name, target.Machine) {
		return false
	}
	instance := obs.Provider.Instances[0]
	return instance.ID == target.Name && instance.Spot && !instance.Pending && !instance.Uncertain &&
		instance.Machine.GetMachineId() == target.Machine.GetMachineId() &&
		instance.Machine.GetIncarnation() == target.Machine.GetIncarnation()
}

func ownedTarget(head fleet.CapacitySnapshot, target fleet.CapacityIdentity) bool {
	if target.Generation <= 0 || target.LaunchID == "" || target.ProviderID == "" || target.Name == "" ||
		strings.HasPrefix(target.Name, "-") || strings.ContainsAny(target.Name, " \t\r\n\x00") {
		return false
	}
	if head.Target.Machine != nil {
		return sameCapacity(head.Target, target)
	}
	if head.Pending == nil || head.Pending.Action == fleet.CapacityRetire ||
		target.LaunchID != head.Pending.OperationID ||
		target.Generation != head.Target.Generation {
		return false
	}
	return !slices.ContainsFunc(head.Fenced, func(fence fleet.CapacityIdentity) bool {
		return fence.ProviderID == target.ProviderID ||
			(fence.Machine.GetMachineId() == target.Machine.GetMachineId() &&
				fence.Machine.GetIncarnation() == target.Machine.GetIncarnation())
	})
}
