package enginehost

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hosts"
	"github.com/joshsymonds/orrery/internal/store"
)

// MachineBroker is the grants broker's side of a lost machine. Status reads the classes the classes file names. MachineGone
// forgets a machine and returns the granted runs counted on it (see grants.Broker.MachineGone), MachineLost wakes the Warden
// for those runs (see grants.Broker.MachineLost), and StopRun ends a granted run (see grants.Broker.StopRun). A
// *grants.Broker is one.
type MachineBroker interface {
	Status() grants.Status
	MachineGone(machine string) []string
	MachineLost(machine string, runs []string)
	StopRun(ruling grants.RunStop) error
}

// Compile-time check that *grants.Broker is a MachineBroker.
var _ MachineBroker = (*grants.Broker)(nil)

// MachineLoss judges whether a machine a run was sent to is lost, and queues again each run a lost machine carried.
//
// An environment exit (store.EnvironmentExit) does not by itself say that a machine is lost. When a run orreryd sent to
// another machine ends with it, the machine is judged first: a machine of a launched class is lost when its class's list
// does not name it, and a fixed class's host is lost when its node is not heard. A list that cannot run, a class the classes
// file does not name, and a fixed host with no Heard function, leave the end judged as it is. A lost machine is gone (see
// MachineGone): every run granted on it is stopped through its holder, and each is queued again as a first run, with no
// triage, no environment-repeat handling and no failure recorded against its check.
//
// Lister lists the machines of a launched class. Heard reports whether the node of a fixed class's host is heard. Store
// holds the fleet hosts, Broker is the grants broker, and Logger receives the warnings of a list that cannot run, and nil
// discards them.
type MachineLoss struct {
	// Managed takes precedence over names-only loss, including a late
	// incident from an incarnation whose route has since been reused.
	Managed *CapacityIncidents
	Lister  MachineLister
	Heard   func(host string) bool
	Store   *store.Store
	Broker  MachineBroker
	Logger  *slog.Logger

	mu sync.Mutex
	// queued holds, by grant id, the runs a lost machine stopped. Each is queued again as a first run when its gate's stop
	// reaches it (see takeQueued).
	queued map[string]bool
}

// CapacityIncidents routes hints through the same controller as Warden.
// Wake also runs on a failed read; a hint never authorizes a retry.
type CapacityIncidents struct {
	Class   string
	Slot    fleet.CapacitySlot
	Manages func(string) bool
	Control CapacityControl
	Wake    func(context.Context, grants.FleetWake)
}

func (m *MachineLoss) incident(ctx context.Context, placed grants.Candidate, grant, reason string) bool {
	if m == nil || m.Managed == nil {
		return false
	}
	binding := m.Managed
	if placed.Class != binding.Class && !binding.Manages(placed.Machine) {
		return false
	}
	use := fleet.CapacityUse{Target: placed.CapacityTarget(), GrantID: grant, EffectUncertain: true}
	if _, err := binding.Control.View(
		ctx,
		CapacityCheck{Slot: binding.Slot, Incident: &use, Reason: reason},
	); err != nil {
		m.log().WarnContext(ctx, "capacity incident pending reconciliation")
	}
	binding.Wake(ctx, grants.FleetWake{Reasons: []grants.FleetWakeReason{grants.FleetWakeReason(reason)}})
	return true
}

// endedGone reports whether a run that ended with store.EnvironmentExit, on placed, the place its grant held, is on a gone
// machine. When it is, MachineGone is called for that machine, so the run and every other run on it are queued again. A run
// that was placed on no runner ran on this machine, and is judged as before.
func (m *MachineLoss) endedGone(ctx context.Context, placed grants.Candidate) bool {
	if placed.Runner == "" {
		return false
	}
	machine, why, gone := m.judge(ctx, placed)
	if !gone {
		return false
	}
	// The gone record and the stops land even when the run's own context has ended, since the machine is gone either way.
	if err := m.MachineGone(context.WithoutCancel(ctx), machine, why); err != nil {
		m.log().ErrorContext(ctx, "machine gone, its runs stopped with errors", "machine", machine, "err", err)
	}
	return true
}

// judge reports whether the machine placed is on is lost, and why. A machine of a launched class is lost when its class's
// list does not name it, and a fixed class's host when its node is not heard. A list that cannot run leaves the machine
// judged as before, as does a class the broker's classes do not name, and a fixed host with no Heard function.
func (m *MachineLoss) judge(ctx context.Context, placed grants.Candidate) (string, string, bool) {
	class, ok := classNamed(m.Broker.Status().Classes, placed.Class)
	if !ok {
		return "", "", false
	}
	if !class.Launched() {
		if m.Heard == nil || m.Heard(placed.Machine) {
			return "", "", false
		}
		return placed.Machine, fmt.Sprintf("its host %s is not heard", placed.Machine), true
	}
	names, err := m.Lister.List(ctx, class)
	if err != nil {
		m.log().WarnContext(ctx, "list machines of class, judging its run as before",
			"class", class.Name, "machine", placed.Machine, "err", err)
		return "", "", false
	}
	if slices.Contains(names, placed.Machine) {
		return "", "", false
	}
	return placed.Machine, fmt.Sprintf("the list of class %s does not name it", class.Name), true
}

// MachineGone records that machine is gone for the reason why. It is the entry point the Warden's retire calls for an instance
// it retires as well, so a retired instance's runs are queued again as a lost machine's are. The machine's fleet host is marked
// gone in the store, the broker forgets the machine (see grants.Broker.MachineGone), the Warden is woken with the granted runs
// on it (see grants.Broker.MachineLost), and each of those runs is stopped through its holder, to be queued again as a first
// run (see gateCourse.rule). It returns the errors the store and the broker gave, and stops every run regardless.
func (m *MachineLoss) MachineGone(ctx context.Context, machine, why string) error {
	if m.incident(ctx, grants.Candidate{Machine: machine}, "", "capacity disappearance reported") {
		return nil
	}
	errs := []error{m.markGone(ctx, machine)}
	runs := m.Broker.MachineGone(machine)
	m.Broker.MachineLost(machine, runs)
	for _, id := range runs {
		if !m.remember(id) {
			// An earlier call already stops this run, and its gate queues it again once the stop reaches it.
			continue
		}
		err := m.Broker.StopRun(grants.RunStop{
			Grant: id, End: true, Reason: fmt.Sprintf("machine %s is gone: %s", machine, why),
		})
		if err != nil {
			m.forget(id)
			if !errors.Is(err, grants.ErrNotRunning) {
				errs = append(errs, fmt.Errorf("stop run %s on gone machine %s: %w", id, machine, err))
			}
		}
	}
	return errors.Join(errs...)
}

// markGone marks the fleet host of machine gone in the store, when the store holds one that is not gone yet. A fixed class's
// host has no fleet host, so none is marked.
func (m *MachineLoss) markGone(ctx context.Context, machine string) error {
	rows, err := m.Store.FleetHosts(ctx)
	if err != nil {
		return fmt.Errorf("read fleet hosts: %w", err)
	}
	i := slices.IndexFunc(rows, func(row store.FleetHost) bool { return row.Name == machine })
	if i < 0 || rows[i].State == store.FleetHostGone {
		return nil
	}
	if setErr := m.Store.SetFleetHostState(ctx, machine, store.FleetHostGone, rows[i].Listed); setErr != nil {
		return fmt.Errorf("mark machine %s gone: %w", machine, setErr)
	}
	return nil
}

// remember records that the run granted as grant is stopped by a gone machine, so its gate queues it again. It reports
// whether the run was not recorded before, and so is one this call must stop.
func (m *MachineLoss) remember(grant string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.queued == nil {
		m.queued = make(map[string]bool)
	}
	if m.queued[grant] {
		return false
	}
	m.queued[grant] = true
	return true
}

// forget drops the record that grant is stopped by a gone machine, when its stop was never made.
func (m *MachineLoss) forget(grant string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.queued, grant)
}

// takeQueued reports whether the run granted as grant was stopped by a gone machine, and forgets that it was. Its gate queues it
// again as a first run (see gateCourse.rule).
func (m *MachineLoss) takeQueued(grant string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	queued := m.queued[grant]
	delete(m.queued, grant)
	return queued
}

// log returns the logger the loss logs to, which discards when it has none.
func (m *MachineLoss) log() *slog.Logger {
	if m.Logger == nil {
		return slog.New(slog.DiscardHandler)
	}
	return m.Logger
}

// classNamed returns the class named name among classes, and false when none is.
func classNamed(classes []hosts.Class, name string) (hosts.Class, bool) {
	i := slices.IndexFunc(classes, func(class hosts.Class) bool { return class.Name == name })
	if i < 0 {
		return hosts.Class{}, false
	}
	return classes[i], true
}
