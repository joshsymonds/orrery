package enginehost

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/hosts"
	"github.com/joshsymonds/orrery/internal/store"
)

// LauncherLister lists the machines of a launched class on the class's launcher. It runs the class's list argv on the host
// that Hosts resolves the launcher to, with no shell, and reads the instance names its stdout gives, one a line. A list that
// fails to run, or exits non-zero, is an error, so a failing list is never read as an empty one.
type LauncherLister struct {
	Hosts hostexec.Hosts
}

// Compile-time check that LauncherLister lists machines.
var _ MachineLister = LauncherLister{}

// List returns the names of class's machines that its list prints. It fails when the launcher cannot be resolved, when the
// list cannot run or exits non-zero, and when its output is not one name a line (see instanceNames).
func (l LauncherLister) List(ctx context.Context, class hosts.Class) ([]string, error) {
	if !class.Launched() {
		return nil, fmt.Errorf("class %s launches no machines", class.Name)
	}
	launcher, err := l.Hosts.Host(class.Launcher)
	if err != nil {
		return nil, fmt.Errorf("launcher %s: %w", class.Launcher, err)
	}
	out, err := launcher.Command(ctx, hostexec.CommandCall{Argv: class.List})
	if err != nil {
		return nil, fmt.Errorf("launcher %s: %w", class.Launcher, err)
	}
	names, err := instanceNames(out)
	if err != nil {
		return nil, fmt.Errorf("launcher %s: %w", class.Launcher, err)
	}
	return names, nil
}

// instanceNames returns the instance names out gives, one a line, in order. Blank lines are skipped, and each name is
// trimmed. A line that is more than one word, or a name an earlier line gave, is an error, so that output which is not a
// list of names fails the list rather than being read as part of one.
func instanceNames(out []byte) ([]string, error) {
	var names []string
	seen := make(map[string]bool)
	for line := range strings.SplitSeq(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		if len(fields) > 1 {
			return nil, fmt.Errorf("line %q is not one instance name", strings.TrimSpace(line))
		}
		if seen[fields[0]] {
			return nil, fmt.Errorf("instance %s is listed twice", fields[0])
		}
		seen[fields[0]] = true
		names = append(names, fields[0])
	}
	return names, nil
}

// InstanceRecorder is the grants broker's record of the instances a class's list read. SetInstances replaces the instances
// recorded for class with instances, and records listErr, the error the list gave, empty when it read. A *grants.Broker is
// one.
type InstanceRecorder interface {
	SetInstances(class string, instances []grants.FleetInstance, listErr string)
}

// Reconciler reconciles the fleet hosts of a launched class with the class's list. Lister lists the class's machines, Store
// holds the fleet hosts, Broker is given what each list read, and Now is the time a machine is listed at.
type Reconciler struct {
	Lister MachineLister
	Store  *store.Store
	Broker InstanceRecorder
	Now    func() time.Time
}

// Reconcile lists class's machines and writes the list to the store and to the broker. A machine the list names is live:
// a launching or live machine of the class is set live, and a machine the store does not hold is taken in as live of the
// class, with no size until a run reports one. A live machine of the class the list does not name is gone. A launching one
// the list does not name stays launching, since its launch may not show in the list yet, and it ends with its launch (see
// grants.Broker.LaunchEnded). The broker is given each machine the list names, live, and each launching machine it does
// not, so the class counts its launches. When the list fails, or a write to the store fails, the broker is given the error
// as the reason its class's list failed, so none of the class's instances is a candidate until a list reads. Reconcile
// returns that error, and nil when the list and the writes stood.
func (r Reconciler) Reconcile(ctx context.Context, class hosts.Class) error {
	instances, err := r.reconcile(ctx, class)
	if err != nil {
		r.Broker.SetInstances(class.Name, nil, err.Error())
		return err
	}
	r.Broker.SetInstances(class.Name, instances, "")
	return nil
}

// reconcile lists class's machines, writes the list to the store, and returns the machines the broker is given.
func (r Reconciler) reconcile(ctx context.Context, class hosts.Class) ([]grants.FleetInstance, error) {
	names, err := r.Lister.List(ctx, class)
	if err != nil {
		return nil, fmt.Errorf("list machines of class %s: %w", class.Name, err)
	}
	rows, err := r.Store.FleetHosts(ctx)
	if err != nil {
		return nil, fmt.Errorf("read fleet hosts of class %s: %w", class.Name, err)
	}
	listed, err := r.writeListed(ctx, class, names, rows)
	if err != nil {
		return nil, err
	}
	launching, err := r.writeUnlisted(ctx, class, names, rows)
	if err != nil {
		return nil, err
	}
	return append(listed, launching...), nil
}

// writeListed writes each machine names to the store as live of class: a fleet host the store holds is set live, and one it
// does not hold is taken in. It returns each as the broker records it, live.
func (r Reconciler) writeListed(
	ctx context.Context, class hosts.Class, names []string, rows []store.FleetHost,
) ([]grants.FleetInstance, error) {
	now := r.Now()
	known := make(map[string]store.FleetHost)
	for _, row := range rows {
		if row.Class == class.Name {
			known[row.Name] = row
		}
	}
	instances := make([]grants.FleetInstance, 0, len(names))
	for _, name := range names {
		row, ok := known[name]
		var err error
		if ok {
			err = r.Store.SetFleetHostState(ctx, name, store.FleetHostLive, now)
		} else {
			row = store.FleetHost{Name: name, Class: class.Name, State: store.FleetHostLive, Listed: now}
			err = r.Store.PutFleetHost(ctx, row)
		}
		if err != nil {
			return nil, fmt.Errorf("record listed machine %s of class %s: %w", name, class.Name, err)
		}
		instances = append(instances, fleetInstanceOf(row, store.FleetHostLive))
	}
	return instances, nil
}

// writeUnlisted keeps the machines of class that names does not list as the store holds them: a live one becomes gone, and
// a launching one stays launching. It returns the launching machines as the broker records them.
func (r Reconciler) writeUnlisted(
	ctx context.Context, class hosts.Class, names []string, rows []store.FleetHost,
) ([]grants.FleetInstance, error) {
	listed := make(map[string]bool, len(names))
	for _, name := range names {
		listed[name] = true
	}
	var launching []grants.FleetInstance
	for _, row := range rows {
		if row.Class != class.Name || listed[row.Name] {
			continue
		}
		switch row.State {
		case store.FleetHostLive:
			if err := r.Store.SetFleetHostState(ctx, row.Name, store.FleetHostGone, row.Listed); err != nil {
				return nil, fmt.Errorf("mark unlisted machine %s of class %s gone: %w", row.Name, class.Name, err)
			}
		case store.FleetHostLaunching:
			launching = append(launching, fleetInstanceOf(row, store.FleetHostLaunching))
		case store.FleetHostGone:
			// A gone machine is no machine of the fleet, so the broker is not given it.
		}
	}
	return launching, nil
}

// fleetInstanceOf returns the broker's record of row in state: its name, state, and the size the store holds for it.
func fleetInstanceOf(row store.FleetHost, state store.FleetHostState) grants.FleetInstance {
	return grants.FleetInstance{
		Name: row.Name, State: string(state), CPUs: row.CPUs, MemBytes: row.MemBytes, GPUs: row.GPUs,
		VRAMBytes: row.VRAMBytes,
	}
}
