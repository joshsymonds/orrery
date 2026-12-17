package grants

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/store"
)

// fleetWakeState is what the broker keeps for the fleet wakes: the function they are delivered to, the waiting requests
// woken for no room, the last run that ended on each launched instance, the idle wakes fired so far, and the granted
// runs lost and not yet requeued or ended. A nil wake means there is no Warden, and then no fleet wake fires.
type fleetWakeState struct {
	wake func(FleetWake)
	// noRoom holds the ids of the waiting requests the no-room wake has fired for, so each fires once.
	noRoom map[string]bool
	// lastEnd holds, by instance name, the grant id of the last run that ended on the instance. idleFired holds, by
	// instance name, the grant id whose end the idle wake has fired for.
	lastEnd   map[string]string
	idleFired map[string]string
	// lost holds, by grant id, the machine each granted run was lost on, until the run is requeued or ends.
	lost map[string]string
}

// requeueLoss is the loss a request requeued after its run was lost carries: the machine it was lost on, the reason it
// waited for before its grant, which is the point it waits again at when it is stuck, and whether the wake for it has
// fired.
type requeueLoss struct {
	machine string
	point   WaitReason
	fired   bool
}

// fleetFacts are the facts one fleet wake names: each reason once, and one line of Why for each fact.
type fleetFacts struct {
	reasons []FleetWakeReason
	lines   []string
}

// isAdmissionRefusal reports whether reason is one a request with routes waits for when no candidate fits it: a
// candidate lacks the room, is settling, or has a host whose state cannot be read. A request that waits for pool members
// or a pool's cap has no candidate judged yet, so its reason is not one, and neither is an unsized request's wait for a
// reading, which is no lack of room.
func isAdmissionRefusal(reason WaitReason) bool {
	switch reason {
	case WaitMemory, WaitCores, WaitGPU, WaitVRAM, WaitSettling, WaitHostUnread:
		return true
	case WaitWarden, WaitCap, WaitMembers, WaitListing, WaitCapacity, WaitFreshReading, WaitNoReading, "":
		return false
	}
	return false
}

// newFleetWakeState returns a fleet wake state with nothing fired, lost or ended.
func newFleetWakeState() fleetWakeState {
	return fleetWakeState{
		noRoom: make(map[string]bool), lastEnd: make(map[string]string), idleFired: make(map[string]string),
		lost: make(map[string]string),
	}
}

// add records a fact of reason, with its line of Why.
func (f *fleetFacts) add(reason FleetWakeReason, line string) {
	if !slices.Contains(f.reasons, reason) {
		f.reasons = append(f.reasons, reason)
	}
	f.lines = append(f.lines, line)
}

// OnFleetWake sets the function called with each fleet wake of the Warden, outside the broker's lock. A nil function
// means there is no Warden, and then no fleet wake fires.
func (b *Broker) OnFleetWake(wake func(FleetWake)) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.fleetWake.wake = wake
	if !b.closed {
		b.notifyMembersLocked()
	}
}

// LaunchEnded records that a launch of class ended, ok or not, with lastLines the last lines its output gave, and wakes
// the Warden with FleetWakeLaunchEnded, the lines in Why. Each launch end is a new one, so each call wakes the Warden.
// It does nothing after Close, or with no OnFleetWake function.
func (b *Broker) LaunchEnded(class string, ok bool, lastLines string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed || b.fleetWake.wake == nil {
		return
	}
	if lastLines == "" {
		lastLines = "none"
	}
	var facts fleetFacts
	facts.add(FleetWakeLaunchEnded,
		fmt.Sprintf("launch of class %s ended, ok %t; its last lines:\n%s", class, ok, lastLines))
	b.wakeFleetLocked(facts)
}

// signalFleet bridges broker events without an error return. Keep raw launch
// output and repository paths off the shared board. Call outside the broker lock.
func (b *Broker) signalFleet(ctx context.Context, reason fleet.Reason) {
	if err := b.Raise(ctx, reason); err != nil && !errors.Is(err, ErrClosed) {
		b.logger.ErrorContext(ctx, "record fleet event", "cause", reason.Cause, "err", err)
	}
}

func (b *Broker) holdChanged(ctx context.Context, host, member, cause string) {
	if b.Ruled() && cause != "" {
		b.signalFleet(ctx, fleet.Reason{Lane: fleet.Distress, Cause: cause, Explanation: host + "/" + member})
	}
}

// MachineLost in ruled mode reports even an idle loss without changing a grant.
// Otherwise it records that machine was lost with the runs named by runs on it, and wakes the Warden with
// FleetWakeLost for each of them that is granted and not yet recorded as lost. A granted run that was requeued after a
// loss and is lost again also wakes the Warden with FleetWakeRequeuedStuck. A call that names no granted run that is
// new wakes no one. It changes no grant, and it does nothing after Close, or with no OnFleetWake function.
func (b *Broker) MachineLost(machine string, runs []string) {
	if b.Ruled() {
		reason := fleet.Reason{Lane: fleet.Distress, Cause: string(FleetWakeLost),
			Explanation: fmt.Sprintf("lost %s; grants %q", machine, runs)}
		if len(runs) != 0 {
			reason.ID = fmt.Sprintf("loss:%q:%q", machine, runs)
		}
		b.signalFleet(context.Background(), reason)
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed || b.fleetWake.wake == nil {
		return
	}
	var facts fleetFacts
	for _, id := range runs {
		run := b.holderLocked(id)
		if run == nil {
			continue
		}
		if _, known := b.fleetWake.lost[id]; known {
			continue
		}
		b.fleetWake.lost[id] = machine
		facts.add(FleetWakeLost,
			fmt.Sprintf("machine %s was lost with grant %s, %s", machine, id, describeRequest(run)))
		if run.afterLoss != nil {
			facts.add(FleetWakeRequeuedStuck, fmt.Sprintf(
				"grant %s, requeued after a loss, is lost again on machine %s, %s", id, machine, describeRequest(run)))
		}
	}
	b.wakeFleetLocked(facts)
}

// fleetWakeLocked runs after each settle, once the grants of the settle are made. It wakes the Warden for each fleet
// fact that holds and has not fired since its state last changed: a request that fits no candidate while a launched
// class it may be placed on is below its most (see noRoomLocked), a requeued run that waits again at the point it was
// lost at (see requeueStuckLocked), and a live instance that has run nothing since its last run ended (see idleLocked).
// Since the grants are made first, an instance a request was just granted is not idle. It does nothing with no
// OnFleetWake function.
func (b *Broker) fleetWakeLocked() {
	if b.fleetWake.wake == nil {
		return
	}
	var facts fleetFacts
	b.noRoomLocked(&facts)
	b.requeueStuckLocked(&facts)
	b.idleLocked(&facts)
	b.forgetInstancesLocked()
	b.wakeFleetLocked(facts)
}

// noRoomLocked adds the no-room fact for each waiting request that fits no candidate while a launched class it may be
// placed on is below its most (see noRoomWhyLocked). A request is woken for once, and it keeps its mark while it waits;
// the marks of requests that have left the queue are dropped.
func (b *Broker) noRoomLocked(facts *fleetFacts) {
	woken := make(map[string]bool, len(b.waiting))
	for _, entry := range b.waiting {
		if b.fleetWake.noRoom[entry.id] {
			woken[entry.id] = true
			continue
		}
		if why, ok := b.noRoomWhyLocked(entry); ok {
			woken[entry.id] = true
			facts.add(FleetWakeNoRoom, why)
		}
	}
	b.fleetWake.noRoom = woken
}

// noRoomWhyLocked returns the no-room line for entry, a waiting request, and true when the request has routes, waits
// for admission (see admissionRefusals), and a launched class one of its routes names is below its most. The class
// must reach the request's requesting host, since only such a class has a candidate for it. Live and launching
// machines both count toward most.
func (b *Broker) noRoomWhyLocked(entry *waiter) (string, bool) {
	// Draining machines still count toward Most, but Warden needs the new demand.
	if entry.reason == WaitCapacity {
		return fmt.Sprintf("%s: %s", WaitCapacity, describeRequest(entry)), true
	}
	if len(entry.req.Routes) == 0 || !isAdmissionRefusal(entry.reason) {
		return "", false
	}
	requesting := b.hostOr(entry.req.Host)
	var below []string
	for _, name := range routedClasses(entry.req) {
		class, ok := b.classLocked(name)
		if !ok || !class.Launched() || !slices.Contains(class.Reach, requesting) {
			continue
		}
		if up := b.machinesUpLocked(name); up < class.Most {
			below = append(below, fmt.Sprintf("class %s has %d of its most %d machines up or launching",
				name, up, class.Most))
		}
	}
	if len(below) == 0 {
		return "", false
	}
	return fmt.Sprintf("no room for %s: it fits no candidate, and %s", describeRequest(entry),
		strings.Join(below, "; ")), true
}

// routedClasses returns the names of the classes req's routes name, each once, in route order.
func routedClasses(req Request) []string {
	var names []string
	for _, route := range req.Routes {
		for _, name := range route.Classes {
			if !slices.Contains(names, name) {
				names = append(names, name)
			}
		}
	}
	return names
}

// machinesUpLocked returns how many machines class has up or launching, by the instances its last list read.
func (b *Broker) machinesUpLocked(class string) int {
	up := 0
	for _, inst := range b.fleet.instances[class].instances {
		if inst.State == string(store.FleetHostLive) || inst.State == string(store.FleetHostLaunching) {
			up++
		}
	}
	return up
}

// requeueStuckLocked adds the requeued-stuck fact for each waiting request requeued after a loss that waits again at
// the point it waited for before its grant. It fires once per requeue after a loss.
func (b *Broker) requeueStuckLocked(facts *fleetFacts) {
	for _, entry := range b.waiting {
		loss := entry.afterLoss
		if loss == nil || loss.fired || entry.reason == "" || entry.reason != loss.point {
			continue
		}
		loss.fired = true
		facts.add(FleetWakeRequeuedStuck, fmt.Sprintf(
			"requeued after machine %s was lost, %s waits again at the point it waited for before its grant",
			loss.machine, describeRequest(entry)))
	}
}

// idleLocked adds the idle fact for each live instance that has run nothing since its last run ended, once per run
// end. A new run that ends on the instance is a new end, so the instance is woken for again only then. An instance no
// run has ended on is not idle.
func (b *Broker) idleLocked(facts *fleetFacts) {
	live := b.liveLocked()
	_, runs := b.grantedOnLocked()
	for _, name := range slices.Sorted(maps.Keys(live)) {
		end, ended := b.fleetWake.lastEnd[name]
		if !ended || runs[name] > 0 || b.fleetWake.idleFired[name] == end {
			continue
		}
		b.fleetWake.idleFired[name] = end
		facts.add(FleetWakeIdle, fmt.Sprintf("instance %s of class %s is idle: it has run nothing since run %s ended",
			name, live[name].Class, end))
	}
}

// forgetInstancesLocked drops the last run end and the idle mark of each instance that no class's list lists any
// longer. It drops them only once every class's last list read, since a failed list leaves its instances unknown,
// not gone.
func (b *Broker) forgetInstancesLocked() {
	for _, list := range b.fleet.instances {
		if list.listErr != "" {
			return
		}
	}
	listed := b.listedInstancesLocked()
	for name := range b.fleetWake.lastEnd {
		if _, ok := listed[name]; !ok {
			delete(b.fleetWake.lastEnd, name)
		}
	}
	for name := range b.fleetWake.idleFired {
		if _, ok := listed[name]; !ok {
			delete(b.fleetWake.idleFired, name)
		}
	}
}

// runEndedLocked records that the granted run under grant ended, as the last run to end on the instance it counted on,
// when that is a live instance. It does nothing with no OnFleetWake function. The caller holds the lock.
func (b *Broker) runEndedLocked(run *waiter, grant string) {
	if b.fleetWake.wake == nil || b.replacedLocked(run) {
		return
	}
	live := b.liveLocked()
	machine := b.countedOnLocked(run, live)
	if _, isInstance := live[machine]; isInstance {
		b.fleetWake.lastEnd[machine] = grant
	}
}

// takeLossLocked returns the loss of the granted run under grant, which a requeue records with the point its request
// waited for before its grant, and forgets it. It returns nil when no loss of grant is recorded.
func (b *Broker) takeLossLocked(grant string, waited WaitReason) *requeueLoss {
	machine, ok := b.fleetWake.lost[grant]
	if !ok {
		return nil
	}
	delete(b.fleetWake.lost, grant)
	return &requeueLoss{machine: machine, point: waited}
}

// wakeFleetLocked delivers facts as one fleet wake, on a goroutine of its own that Close waits for, so the call runs
// outside the broker's lock. It does nothing when facts names no reason. The caller holds the lock, and the broker is
// open.
func (b *Broker) wakeFleetLocked(facts fleetFacts) {
	wake := b.fleetWake.wake
	if len(facts.reasons) == 0 || wake == nil {
		return
	}
	w := FleetWake{Reasons: facts.reasons, Why: strings.Join(facts.lines, "\n"), At: b.now()}
	b.commands.Go(func() { wake(w) })
}
