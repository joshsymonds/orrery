package grants

import (
	"context"
	"maps"
	"slices"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/store"
)

// CapacityBarrier serializes with both candidate selection and publication of
// assignments. CloseCapacity latches the slot shut and returns all existing
// owners, holds and unresolved use in the same critical section. It neither
// cancels them nor waits for them. CapacityOwners samples without changing it.
// Only OpenCapacity with a newer, verified reuse decision may lift the latch;
// never a list refresh, restore or late assignment. No provider, journal or
// wake callback runs under the barrier lock.
type CapacityBarrier interface {
	CloseCapacity(fleet.CapacitySnapshot) (fleet.CapacityBarrierState, error)
	CapacityOwners(fleet.CapacitySlot) (fleet.CapacityBarrierState, error)
	OpenCapacity(fleet.CapacitySnapshot) error
}

var _ CapacityBarrier = (*Broker)(nil)

// The controller registers a class with CloseCapacity before serving requests.
// Class and launcher come from private inventory, never from a route. The latch
// outlives every list, including an empty list, and every name it has protected.
type capacityLatch struct {
	slot     fleet.CapacitySlot
	class    string
	launcher string
	revision int64
	target   fleet.CapacityIdentity
	names    map[string]bool
	fenced   map[int64]fleet.CapacityIdentity
	permit   *capacityPermit
}

// A permit is immutable. Old candidates, admissions and grants retain their
// actual incarnation rather than resolving a name against a later list.
type capacityPermit struct {
	slot   fleet.CapacitySlot
	target fleet.CapacityIdentity
	until  time.Time
}

// CapacityTarget returns the identity carried by the assignment, never the
// current machine behind the same name. A legacy placement is only a hint.
func (c Candidate) CapacityTarget() fleet.CapacityIdentity {
	if c.permit == nil {
		return fleet.CapacityIdentity{Name: c.Machine}
	}
	return copyTarget(c.permit.target)
}

// ManagesMachine includes old route names even after replacement or loss.
func (b *Broker) ManagesMachine(name string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.managedNameLocked(name)
}

func copyTarget(id fleet.CapacityIdentity) fleet.CapacityIdentity {
	id.Machine = proto.CloneOf(id.Machine)
	return id
}

func sameTarget(a, b fleet.CapacityIdentity) bool {
	return a.Generation == b.Generation && a.Region == b.Region && a.ProviderID == b.ProviderID &&
		a.LaunchID == b.LaunchID &&
		a.Name == b.Name &&
		proto.Equal(a.Machine, b.Machine)
}

func (b *Broker) capacityClassLocked(class string) *capacityLatch {
	for _, latch := range b.fleet.capacity {
		if latch.class == class {
			return latch
		}
	}
	return nil
}

func (latch *capacityLatch) matches(head fleet.CapacitySnapshot) bool {
	return latch.class == head.Class && latch.launcher == head.Launcher && head.Revision >= latch.revision
}

func (latch *capacityLatch) close(head fleet.CapacitySnapshot) {
	latch.permit = nil
	latch.revision = head.Revision
	latch.target = copyTarget(head.Target)
	latch.names[head.Target.Name] = true
	for _, id := range head.Fenced {
		latch.names[id.Name] = true
		latch.fenced[id.Generation] = copyTarget(id)
	}
	// A covered retirement is terminal even if a later list repeats its name.
	if head.Action == fleet.CapacityRetire && head.Observation != nil &&
		head.Observation.Presence == fleet.CapacityAbsent && head.Target.Generation > 0 {
		latch.fenced[head.Target.Generation] = latch.target
	}
	delete(latch.names, "")
}

// CloseCapacity can also fence the current revision before a journal write.
// A failed write leaves that revision closed. No settle or callback here: an
// owner and a drain compete solely on mu, not on a provider or store round trip.
func (b *Broker) CloseCapacity(head fleet.CapacitySnapshot) (fleet.CapacityBarrierState, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed || head.Slot == "" || head.Class == "" || head.Launcher == "" || head.Revision < 0 {
		return fleet.CapacityBarrierState{}, fleet.ErrCapacityUnavailable
	}
	if b.fleet.capacity == nil {
		b.fleet.capacity = make(map[fleet.CapacitySlot]*capacityLatch)
	}
	latch := b.fleet.capacity[head.Slot]
	if latch == nil {
		if b.capacityClassLocked(head.Class) != nil {
			return fleet.CapacityBarrierState{}, fleet.ErrCapacityUnavailable
		}
		latch = &capacityLatch{slot: head.Slot, class: head.Class, launcher: head.Launcher,
			names: make(map[string]bool), fenced: make(map[int64]fleet.CapacityIdentity)}
		b.fleet.capacity[head.Slot] = latch
	} else if !latch.matches(head) || (head.Revision == latch.revision && !sameTarget(latch.target, head.Target)) {
		return fleet.CapacityBarrierState{}, fleet.ErrCapacityUnavailable
	}
	latch.close(head)
	for _, inst := range b.fleet.instances[latch.class].instances {
		if inst.Name != "" {
			latch.names[inst.Name] = true
		}
	}
	return b.capacityStateLocked(latch), nil
}

// CapacityOwners returns a detached inventory. A grant row has no placement;
// Restore cannot establish that such a grant ran elsewhere, even on reclaim.
func (b *Broker) CapacityOwners(slot fleet.CapacitySlot) (fleet.CapacityBarrierState, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	latch := b.fleet.capacity[slot]
	if b.closed || latch == nil {
		return fleet.CapacityBarrierState{}, fleet.ErrCapacityUnavailable
	}
	return b.capacityStateLocked(latch), nil
}

func (b *Broker) capacityStateLocked(latch *capacityLatch) fleet.CapacityBarrierState {
	state := fleet.CapacityBarrierState{Slot: latch.slot, Revision: latch.revision, Target: copyTarget(latch.target),
		Closed: !latch.open(b.now()), Occupancy: fleet.CapacityOccupancy{Complete: b.fleet.restored}}
	occ := &state.Occupancy
	runs := b.countedLocked()
	for _, id := range slices.Sorted(maps.Keys(runs)) {
		run := runs[id]
		use := fleet.CapacityUse{GrantID: id, HolderID: run.req.Holder}
		if p := run.placed.permit; p != nil && p.slot == latch.slot {
			use.Target = copyTarget(p.target)
		} else if name, possible := latch.legacyOwner(run); possible {
			use.Target.Name = name
			use.EffectUncertain = true
		} else {
			continue
		}
		occ.Uses = append(occ.Uses, use)
	}
	for _, id := range slices.Sorted(maps.Keys(b.ending)) {
		grant := b.ending[id]
		use := fleet.CapacityUse{GrantID: id, EffectUncertain: true}
		if p := grant.Placed.permit; p != nil && p.slot == latch.slot {
			use.Target = copyTarget(p.target)
		} else if grant.Placed.Machine != "" && !latch.names[grant.Placed.Machine] && grant.Placed.Class != latch.class {
			continue
		}
		occ.Uses = append(occ.Uses, use)
	}
	occ.Unresolved = b.reservationsLocked(latch)
	return state
}

func (latch *capacityLatch) legacyOwner(run *waiter) (string, bool) {
	reported, _, _ := strings.Cut(run.watch.machine, "/")
	if latch.names[reported] {
		return reported, true
	}
	if run.placed.Machine != "" {
		return run.placed.Machine, run.placed.Class == latch.class || latch.names[run.placed.Machine]
	}
	for _, name := range []string{run.expected.Instance, run.expected.Machine, run.req.Host} {
		if latch.names[name] {
			return name, true
		}
	}
	return "", run.restored
}

func (b *Broker) reservationsLocked(latch *capacityLatch) []fleet.CapacityReservation {
	var held []fleet.CapacityReservation
	for key := range b.holds {
		if latch.names[key.host] || latch.names[key.name] {
			held = append(
				held,
				fleet.CapacityReservation{Class: latch.class, Name: key.name, State: "held", HolderID: key.host},
			)
		}
	}
	for _, inst := range b.fleet.instances[latch.class].instances {
		if inst.State == string(store.FleetHostGone) ||
			(inst.State == string(store.FleetHostLive) && inst.Name == latch.target.Name && latch.target.ProviderID != "") {
			continue
		}
		held = append(held, fleet.CapacityReservation{Class: latch.class, Name: inst.Name, State: inst.State})
	}
	slices.SortFunc(held, func(a, b fleet.CapacityReservation) int {
		if a.Name != b.Name {
			return strings.Compare(a.Name, b.Name)
		}
		return strings.Compare(a.HolderID, b.HolderID)
	})
	return held
}

func (latch *capacityLatch) open(now time.Time) bool {
	return latch.permit != nil && now.Before(latch.permit.until)
}

func (latch *capacityLatch) fencedTarget(id fleet.CapacityIdentity) bool {
	for generation, old := range latch.fenced {
		if id.Generation <= generation || old.LaunchID == id.LaunchID || old.ProviderID == id.ProviderID ||
			proto.Equal(old.Machine, id.Machine) {
			return true
		}
	}
	return false
}

func verifiedReuse(head fleet.CapacitySnapshot, now time.Time) bool {
	id, obs := head.Target, head.Observation
	if head.Intervention != "" || head.Action != fleet.CapacityReuse || head.RulingID == "" ||
		!head.PlacementOpen || head.Pending != nil || head.Draining || head.EffectUncertain || obs == nil {
		return false
	}
	return verifiedIdentity(head.Slot, id, obs) && verifiedProvider(head, obs.Provider, now)
}

func verifiedIdentity(slot fleet.CapacitySlot, id fleet.CapacityIdentity, obs *fleet.CapacityObservation) bool {
	return id.Generation > 0 && id.LaunchID != "" && id.ProviderID != "" && id.Name != "" &&
		id.Machine.GetMachineId() != "" && id.Machine.GetIncarnation() != "" && sameTarget(obs.Target, id) &&
		obs.Slot == slot && obs.OwnershipVerified && obs.Presence == fleet.CapacityPresent &&
		obs.Permission == fleet.CapacityAuthorized && !obs.SafetyShutdown &&
		slices.Contains(obs.AuthorizedActions, fleet.CapacityReuse)
}

func verifiedProvider(head fleet.CapacitySnapshot, provider fleet.Provider, now time.Time) bool {
	f := provider.Freshness
	if provider.Class != head.Class || provider.Launcher != head.Launcher ||
		provider.ListFailed || provider.Uncertain || len(provider.Instances) != 1 ||
		!f.Authenticated || f.ObservedAt.IsZero() || now.Before(f.ObservedAt) || !now.Before(f.ValidUntil) {
		return false
	}
	inst := provider.Instances[0]
	return inst.Spot && !inst.Pending && !inst.Uncertain && inst.ID == head.Target.ProviderID &&
		proto.Equal(inst.Machine, head.Target.Machine)
}

// OpenCapacity accepts only a newer head from the registered controller. It
// changes eligibility, never admission: even a subsequent settle needs a fresh
// request ruling for this permit. No callbacks or provider reads under mu.
func (b *Broker) OpenCapacity(head fleet.CapacitySnapshot) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	latch := b.fleet.capacity[head.Slot]
	if b.closed || !b.fleet.restored || latch == nil || !latch.matches(head) || head.Revision == latch.revision {
		return fleet.ErrCapacityUnavailable
	}
	previous := latch.target
	latch.close(head)
	if !verifiedReuse(head, b.now()) || latch.fencedTarget(head.Target) || !latch.successor(previous, head.Target) {
		latch.target = previous
		return fleet.ErrCapacityUnavailable
	}
	occ := b.capacityStateLocked(latch).Occupancy
	if len(occ.Unresolved) != 0 || slices.ContainsFunc(occ.Uses, func(use fleet.CapacityUse) bool {
		return use.EffectUncertain
	}) {
		return fleet.ErrCapacityUnavailable
	}
	latch.permit = &capacityPermit{
		slot:   latch.slot,
		target: latch.target,
		until:  head.Observation.Provider.Freshness.ValidUntil,
	}
	return nil
}

// A surviving grant is still an owner, but it is not a run on the new
// machine. In particular it cannot waive the replacement's idle list check.
func (b *Broker) replacedLocked(run *waiter) bool {
	permit := run.placed.permit
	if permit == nil {
		return false
	}
	current := b.fleet.capacity[permit.slot].target
	return current.Name == permit.target.Name && current.Generation != permit.target.Generation
}

func (b *Broker) managedNameLocked(name string) bool {
	for _, latch := range b.fleet.capacity {
		if latch.names[name] {
			return true
		}
	}
	return false
}

func (b *Broker) managedRouteLocked(req Request) bool {
	for _, name := range routedClasses(req) {
		if b.capacityClassLocked(name) != nil {
			return true
		}
		class, ok := b.classLocked(name)
		if !ok || !class.Launched() || !slices.Contains(class.Reach, b.hostOr(req.Host)) {
			continue
		}
		for _, inst := range b.fleet.instances[name].instances {
			if b.managedNameLocked(inst.Name) {
				return true
			}
		}
	}
	return false
}

// Keep a managed-only request for Warden, including when only the implicit
// requesting host remains. Explicit alternatives retain normal placement.
// A name-only request cannot supply an incarnation-bound admission.
func (b *Broker) capacityDemandLocked(entry *waiter, candidates []Candidate) ([]Candidate, bool) {
	if len(b.fleet.capacity) == 0 {
		return candidates, false
	}
	if len(entry.req.Routes) == 0 {
		return candidates, b.managedNameLocked(entry.expected.Instance) ||
			b.managedNameLocked(entry.expected.Machine) ||
			b.managedNameLocked(entry.req.Host)
	}
	if !b.managedRouteLocked(entry.req) {
		return candidates, false
	}
	eligible := make([]Candidate, 0, len(candidates))
	for _, c := range candidates {
		if c.Class != "" && (c.permit == nil || slices.Contains(entry.permits, c.permit)) {
			eligible = append(eligible, c)
		}
	}
	if len(eligible) == 0 {
		return candidates, true
	}
	return eligible, false
}

func (b *Broker) admissionPermitsLocked(entry *waiter) ([]*capacityPermit, error) {
	candidates := b.candidatesLocked(entry.req)
	var current []*capacityPermit
	for _, candidate := range candidates {
		if candidate.permit != nil {
			current = append(current, candidate.permit)
		}
	}
	if _, pending := b.capacityDemandLocked(entry, candidates); pending && len(current) == 0 {
		return nil, fleet.ErrCapacityUnavailable
	}
	return current, nil
}

func (b *Broker) capacityAssignmentLocked(entry *waiter, placed Candidate) bool {
	if len(b.fleet.capacity) == 0 {
		return true
	}
	candidates, pending := b.capacityDemandLocked(entry, b.candidatesLocked(entry.req))
	if pending {
		return false
	}
	if placed == (Candidate{}) {
		return b.admitKind(entry.req) == "" || len(entry.req.Routes) == 0
	}
	return slices.Contains(candidates, placed)
}

// A reservation may acquire the facts it lacked, not change existing ones.
func (latch *capacityLatch) successor(old, id fleet.CapacityIdentity) bool {
	if old.Generation != id.Generation {
		_, fenced := latch.fenced[old.Generation]
		return old.Generation == 0 || (old.Generation < id.Generation && fenced)
	}
	return (old.LaunchID == "" || old.LaunchID == id.LaunchID) &&
		(old.Region == "" || old.Region == id.Region) &&
		(old.ProviderID == "" || old.ProviderID == id.ProviderID) &&
		(old.Machine == nil || proto.Equal(old.Machine, id.Machine))
}

// SoleCapacityAttempt checks a ruled reservation by its immutable placement.
// Ruled grants don't carry a legacy candidate permit and the client holder
// path isn't the Warden's holder ID. Never resolve either from a route alone.
func (b *Broker) SoleCapacityAttempt(ctx context.Context, head fleet.CapacitySnapshot, owner fleet.AttemptFence) bool {
	state, err := b.readFleet(ctx)
	if err != nil || !store.SameAttempt(ownerOf(state, owner.GrantID), owner) ||
		entryFor(state, owner.RequestID).State != store.FleetStarted {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	run := b.attached[owner.GrantID]
	latch := b.fleet.capacity[head.Slot]
	if b.closed || latch == nil || latch.permit != nil || latch.revision != head.Revision ||
		!sameTarget(latch.target, head.Target) {
		return false
	}
	return run.ownsCapacityAttempt(head, owner, b.capacityStateLocked(latch).Occupancy)
}

func (run *waiter) ownsCapacityAttempt(
	head fleet.CapacitySnapshot,
	owner fleet.AttemptFence,
	occ fleet.CapacityOccupancy,
) bool {
	if withdrawn(run) || run.stopping || run.grant == nil || run.grant.Fleet == nil {
		return false
	}
	use := run.grant.Fleet.Use

	return store.SameAttempt(use.Attempt, owner) && proto.Equal(use.Placement.Destination, head.Target.Machine) &&
		use.Placement.HolderID == owner.HolderID && occ.Complete && len(occ.Unresolved) == 0 &&
		len(occ.Uses) == 1 && occ.Uses[0].GrantID == owner.GrantID && occ.Uses[0].Target.Name == head.Target.Name
}
