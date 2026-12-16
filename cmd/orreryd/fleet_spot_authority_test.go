package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetinstall"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/hosts"
	"github.com/joshsymonds/orrery/internal/store"
)

type spotBoundary struct {
	*spotTest
	late                                               bool
	controlledPeak, totalPeak                          int
	records                                            map[string]spotRecord
	report                                             spotSample
	change, arrival, substitute, delay, fallback, busy bool
	launch                                             hostexec.Launch
}

func (b *spotBoundary) Command(_ context.Context, c hostexec.CommandCall) ([]byte, error) {
	switch {
	case slices.Equal(c.Argv, []string{"adapter", "list", "gates"}):
		b.calls = append(b.calls, "list")
		var names []string
		for _, box := range b.report.Boxes {
			if box.State == "running" || box.State == "pending" {
				names = append(names, box.Name)
			}
		}
		return []byte(strings.Join(names, "\n")), nil
	case slices.Equal(c.Argv, []string{"bash", "-c", describeSpot, "spot-observe", "gates"}):
		b.calls = append(b.calls, "describe")
		if b.guarded != nil && b.change {
			b.report.Spent = "3"
		}
		if b.guarded != nil && b.busy {
			b.h.broker.SetStoredInstances(
				[]store.FleetHost{{Class: b.class.Name, Name: "unresolved", State: store.FleetHostLaunching}},
			)
			b.calls = append(b.calls, "busy")
		}
		data, err := json.Marshal(b.report)
		if b.guarded != nil && b.arrival {
			b.arrival = false
			b.report.Boxes = append(
				b.report.Boxes,
				spotBox{Region: "us-west-2", Name: "manual", Instance: "foreign", State: "pending", Market: "spot"},
			)
			b.calls = append(b.calls, "manual")
		}
		return data, err
	case len(c.Argv) == 3 && slices.Equal(c.Argv[:2], []string{"adapter", "operation"}):
		b.calls = append(b.calls, "operation")
		r, ok := b.records[c.Argv[2]]
		if !ok {
			return nil, fleet.ErrCapacityUnavailable
		}
		if b.delay && b.timeout == "after" {
			r.Events = r.Events[:1]
		}
		return json.Marshal(r)
	}
	op := b.guarded
	if op == nil || op.Action != fleet.CapacityRetire ||
		!slices.Equal(c.Argv, []string{"adapter", "retire", "route", op.OperationID, b.box.Region, b.box.ProviderID}) {
		b.t.Fatalf("unexpected retirement %v", c.Argv)
	}
	if _, ok := b.records[op.OperationID]; ok {
		b.t.Fatal("duplicate retirement")
	}
	b.t.Logf("compare %v", c.Argv)
	b.calls = append(b.calls, "compare")
	box := &b.report.Boxes[len(b.report.Boxes)-1]
	if b.substitute {
		box.Instance = "other"
	}
	if box.Instance != c.Argv[5] || box.Region != c.Argv[4] {
		return nil, fleet.ErrCapacityUnavailable
	}
	b.retired++
	b.calls = append(b.calls, "retire")
	b.records[op.OperationID] = spotRecord{op.OperationID, "retire", []spotEvent{
		{"retiring", box.Region, box.Name, box.Instance, ""}, {"terminated", box.Region, box.Name, box.Instance, ""}}}
	if b.delay {
		box.State = "shutting-down"
		return nil, context.DeadlineExceeded
	}
	box.State = "terminated"
	return []byte{}, nil
}

func (b *spotBoundary) Launch(_ context.Context, c hostexec.Launch) (hostexec.Held, error) {
	if c.Path != "adapter" || len(c.Args) != 3 || !slices.Equal(c.Args[:2], []string{"launch", "gates"}) {
		b.t.Errorf("unexpected launch %+v", c)
		return nil, fleet.ErrCapacityUnavailable
	}
	id := c.Args[2]
	if _, ok := b.records[id]; ok {
		b.calls = append(b.calls, "replay-refused")
		return nil, fleet.ErrCapacityUnavailable
	}
	if b.guarded == nil || b.guarded.OperationID != id || c.Session != "capacity-"+id || c.Limit != 900*time.Second ||
		!spotID.MatchString(id) {
		b.t.Error("uncorrelated launch")
		return nil, fleet.ErrCapacityUnavailable
	}
	b.t.Logf("issue %s %v", c.Path, c.Args)
	b.launch = c
	if b.late {
		b.late = false
		b.report.Boxes = append(
			b.report.Boxes,
			spotBox{"us-west-2", "manual", "foreign", "external", "running", "spot", "1"},
		)
		b.calls = append(b.calls, "manual-after-list")
	}
	b.calls = append(b.calls, "claim")
	r := spotRecord{Operation: id, Action: "launch"}
	region := "us-west-2"
	if b.fallback {
		r.Events = []spotEvent{
			{"issuing", region, "first", "", "one"},
			{"launched", region, "first", "i-first", "one"},
			{"retiring", region, "first", "i-first", "one"},
			{"terminated", region, "first", "i-first", "one"},
		}
		b.purchase()
		b.calls = append(b.calls, "purchase-west", "terminate-west", "confirmed-west")
		b.report.Boxes = append(b.report.Boxes, spotBox{region, "first", "i-first", "one", "terminated", "spot", ""})
		region = "eu-west-1"
	}
	b.purchase()
	b.calls = append(b.calls, "purchase")
	b.box = b.guarded.Target
	b.box.Name, b.box.Region, b.box.ProviderID = "route", region, "i-owned"
	b.box.Machine = &fleetv1.FleetMachine{MachineId: "worker", Incarnation: region + "/i-owned"}
	b.report.Boxes = append(b.report.Boxes, spotBox{region, "route", "i-owned", "two", "running", "spot", "1.5"})
	r.Events = append(
		r.Events,
		spotEvent{"issuing", region, "route", "", "two"},
		spotEvent{"launched", region, "route", "i-owned", "two"},
		spotEvent{"ready", region, "route", "i-owned", ""},
	)
	b.records[id] = r
	if b.timeout == "after" {
		return nil, context.DeadlineExceeded
	}
	b.exit = &hostexec.Exit{}
	return spotHeld{}, nil
}

func (b *spotBoundary) purchase() {
	b.purchases++
	controlled, total := 1, 1
	for _, box := range b.report.Boxes {
		if box.State != "terminated" {
			total++
			if box.Instance != "foreign" {
				controlled++
			}
		}
	}
	b.controlledPeak = max(b.controlledPeak, controlled)
	b.totalPeak = max(b.totalPeak, total)
}

func newSpotBoundary(t *testing.T) *spotBoundary {
	t.Helper()
	s := newSpotTest(t)
	b := &spotBoundary{
		spotTest: s,
		records:  map[string]spotRecord{},
		report:   spotSample{Limit: "5", Spent: "2", Boxes: []spotBox{}},
	}
	path := filepath.Join(s.config, "orrery", "classes.toml")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	writeRoutingFile(
		t,
		path,
		strings.NewReplacer(`"launch-gate", "--spot-only"`, `"adapter", "launch", "gates"`, `"retire-gate"`, `"adapter", "retire"`, `"list-gates"`, `"adapter", "list", "gates"`).
			Replace(string(data)),
	)
	get := providerInstallation(s).Getenv
	file, err := hosts.Load(get)
	if err != nil {
		t.Fatal(err)
	}
	classes, err := hosts.LoadClasses(get, file)
	if err != nil {
		t.Fatal(err)
	}
	s.inputs = productionFleetInputs(&fleetInstallation{capacity: capacityInputs{provider: &fleetinstall.Provider{
		Slot: spotKey, Class: classes[0], MaxAge: time.Minute, BudgetUSD: 5, Inventory: s.spotProvider,
	}}})
	guard := s.inputs.guard
	if guard == nil {
		t.Fatal(s.inputs.unavailable)
	}
	s.inputs.guard = func(ctx context.Context, op fleet.CapacityOperation, issue func() error) error {
		return guard(ctx, op, func() error { return s.guard(ctx, op, issue) })
	}
	t.Cleanup(func() {
		t.Logf(
			"purchases=%d retirements=%d controlled peak=%d total peak=%d operation reads=%d",
			b.purchases,
			b.retired,
			b.controlledPeak,
			b.totalPeak,
			b.reads(),
		)
	})
	return b
}

func (b *spotBoundary) startReader() (enginehost.FleetProvider, enginehost.CapacityView) {
	b.t.Helper()
	ctx := b.t.Context()
	install := providerInstallation(b.spotTest)
	install.Hosts = hostexec.Map{classesWiringHost: b}
	inputs := productionFleetInputs(&fleetInstallation{capacity: b.inputs})
	provider, err := inputs.Provider(ctx, install)
	if err != nil || provider.Launcher == nil {
		b.t.Fatalf("prepare %v %s", err, inputs.unavailable)
	}
	broker := grants.NewBroker(
		grants.Config{
			Host:    install.Controller,
			Clock:   b.clock,
			Store:   b.st,
			Rulings: &grants.RulingConfig{Journal: b.st},
		},
	)
	b.t.Cleanup(func() { broker.Close(); b.h = nil })
	if err := broker.Restore(ctx); err != nil {
		b.t.Fatal(err)
	}
	if err := provider.Protect(ctx, broker); err != nil {
		b.t.Fatal(err)
	}
	l := provider.Launcher
	b.h = &sessionHost{
		broker:    broker,
		intervals: b.clock,
		capacity: &enginehost.CapacityController{
			Authority: l.Authority,
			Observer:  l,
			Provider:  l,
			Journal:   b.st,
			Barrier:   broker,
			Signals:   provider.Signals,
		},
	}
	views, err := b.h.capacity.Resume(ctx)
	if err != nil || len(views) != 1 {
		b.t.Fatalf("resume %v", err)
	}
	return provider, views[0]
}

func (b *spotBoundary) view() enginehost.CapacityView {
	v, err := b.h.capacity.View(b.t.Context(), enginehost.CapacityCheck{Slot: spotKey})
	if err != nil {
		b.t.Fatal(err)
	}
	return v
}

// reads counts the provider operation reads in the complete call history.
func (b *spotBoundary) reads() int {
	n := 0
	for _, call := range b.calls {
		if call == "operation" {
			n++
		}
	}
	return n
}

func (b *spotBoundary) check(purchases, retired int, sequence string) {
	b.t.Helper()
	if b.purchases != purchases || b.retired != retired || b.controlledPeak != min(1, purchases) ||
		!strings.Contains(strings.Join(b.calls, " "), sequence) {
		b.t.Fatalf("expected %d/%d %q, got %v", purchases, retired, sequence, b.calls)
	}
	b.t.Logf("checked %d/%d in order %q", purchases, retired, sequence)
}

func TestFleetR9_SpotAuthority(t *testing.T) {
	t.Run("protected-issue", func(t *testing.T) {
		b := newSpotBoundary(t)
		provider, v := b.startReader()
		for _, id := range []string{"../bad", strings.Repeat("a", 129), "with space"} {
			op := fleet.CapacityOperation{Slot: spotKey, Class: b.class.Name, Launcher: b.class.Launcher, Revision: 1,
				OperationID: id, SessionID: "capacity-" + id, HolderID: "holder-" + id, Action: fleet.CapacityRetire}
			if _, err := provider.Launcher.Recover(t.Context(), op); err == nil {
				t.Fatalf("invalid operation ID accepted %q", id)
			}
		}
		start := make(chan struct{})
		results := make(chan error, 2)
		for range 2 {
			go func() {
				<-start
				_, err := b.h.capacity.Apply(t.Context(), bindingRuling(v, fleet.CapacityLaunch))
				results <- err
			}()
		}
		close(start)
		e1, e2 := <-results, <-results
		if (e1 == nil) == (e2 == nil) || b.head().Target.ProviderID != "i-owned" || b.head().Pending != nil {
			t.Fatalf("competing rulings %v %v %+v", e1, e2, b.head())
		}
		if _, err := b.Launch(t.Context(), b.launch); err == nil {
			t.Fatal("replay accepted")
		}
		b.check(
			1,
			0,
			"intent:launch list describe list claim purchase receipt-before-clear list operation describe replay-refused",
		)
		t.Log("competing callers, single winning dispatch, exact operation argv and replay refusal")
		b.busy = true
		v = applyBinding(b.spotTest, b.view(), fleet.CapacityRetire)
		if !v.Snapshot.Draining || v.Snapshot.Pending == nil || len(v.Owners.Occupancy.Unresolved) != 1 {
			t.Fatal("owner arriving during final observation released the slot")
		}
		b.check(1, 0, "intent:retire list operation describe busy")
		t.Log("late unresolved owner blocked retirement")
	})
	t.Run("external-use", func(t *testing.T) {
		b := newSpotBoundary(t)
		_, v := b.startReader()
		b.arrival = true
		// Arrive after the last provider sample but before the issue-time list.
		v = applyBinding(b.spotTest, v, fleet.CapacityLaunch)
		if v.Snapshot.Pending == nil || v.Fault == "" || !v.Owners.Closed {
			t.Fatal("manual capacity admitted")
		}
		b.check(0, 0, "intent:launch list describe manual list")
		t.Log("external arrival after provider observation vetoed at issue, independent manual callers outside guard")
	})
	t.Run("manual-after-list", testManualAfterList)
	t.Run("changed-budget", func(t *testing.T) {
		b := newSpotBoundary(t)
		_, v := b.startReader()
		b.change = true
		v = applyBinding(b.spotTest, v, fleet.CapacityLaunch)
		if v.Snapshot.Pending == nil || v.Fault == "" {
			t.Fatal("lost unissued intent")
		}
		b.check(0, 0, "intent:launch list describe reattach list operation")
		t.Log("changed spend from 2 to 3 under guard, positive remaining balance did not authorize purchase")
	})
	t.Run("changed-incarnation", func(t *testing.T) {
		b := newSpotBoundary(t)
		_, v := b.startReader()
		v = applyBinding(b.spotTest, v, fleet.CapacityLaunch)
		b.substitute = true
		v = applyBinding(b.spotTest, v, fleet.CapacityRetire)
		if !v.Snapshot.Draining || v.Snapshot.Pending == nil {
			t.Fatal("substitution released slot")
		}
		b.check(1, 0, "intent:retire list operation describe compare")
		t.Log("same-name substitution between observation and termination refused")
	})
	t.Run("restart-uncertain", func(t *testing.T) {
		b := newSpotBoundary(t)
		_, v := b.startReader()
		b.timeout = "after"
		b.delay = true
		v = applyBinding(b.spotTest, v, fleet.CapacityLaunch)
		if v.Snapshot.Pending == nil {
			t.Fatal("partial evidence resolved")
		}
		b.h.broker.Close()
		b.st = reopenPaneStore(t, b.st, b.path)
		_, v = b.startReader()
		if v.Snapshot.Pending == nil || slices.Contains(v.Actions, fleet.CapacityLaunch) {
			t.Fatal("replayed timeout")
		}
		b.delay = false
		id := v.Snapshot.Pending.OperationID
		record := b.records[id]
		boxes := b.report.Boxes
		b.report.Boxes = []spotBox{}
		if b.view().Snapshot.Pending == nil {
			t.Fatal("empty list released an uncertain launch")
		}
		b.report.Boxes = boxes
		for _, bad := range []spotRecord{
			{Operation: "different", Action: "launch", Events: record.Events},
			{Operation: id, Action: "retire", Events: record.Events},
			{Operation: id, Action: "launch", Events: []spotEvent{record.Events[0], record.Events[2]}},
		} {
			b.records[id] = bad
			if b.view().Snapshot.Pending == nil {
				t.Fatal("mismatched launcher evidence resolved the operation")
			}
		}
		b.records[id] = record
		b.report.Boxes[0].Token = "other"
		if b.view().Snapshot.Pending == nil {
			t.Fatal("foreign token authorized recovery")
		}
		b.report.Boxes[0].Token = "two"
		v = b.view()
		if v.Snapshot.Pending != nil || v.Snapshot.Target.ProviderID != "i-owned" {
			t.Fatal("failed to recover matching operation")
		}
		b.check(1, 0, "purchase reattach list operation")
		t.Log(
			"disconnected launch recovered once across store reopen, empty list and contradictory action, operation, phase and token refused",
		)
	})
	t.Run("destruction", func(t *testing.T) {
		b := newSpotBoundary(t)
		provider, v := b.startReader()
		b.fallback = true
		v = applyBinding(b.spotTest, v, fleet.CapacityLaunch)
		machine := v.Snapshot.Target.Machine
		b.report.Boxes[0].Token = "other"
		if bad := b.view(); bad.Fault == "" || !bad.Owners.Closed ||
			slices.Contains(bad.Actions, fleet.CapacityRetire) {
			t.Fatal("ignored first regional token")
		}
		b.report.Boxes[0].Token = "one"
		if recovered := b.view(); recovered.Fault != "" || !recovered.Snapshot.Observation.OwnershipVerified {
			t.Fatal("matching regional evidence did not restore ownership")
		}
		v = b.view()
		b.delay = true
		v = applyBinding(b.spotTest, v, fleet.CapacityRetire)
		if v.Snapshot.Pending == nil || !v.Snapshot.Draining || !v.Snapshot.Observation.Provider.ListFailed {
			t.Fatal("launcher receipt released draining instance")
		}
		b.report.Boxes[1].State = "terminated"
		v = b.view()
		if v.Snapshot.Pending != nil || len(v.Snapshot.Fenced) != 1 {
			t.Fatal("exact destruction failed to release")
		}
		if _, err := provider.Destruction.VerifyDestroyed(t.Context(), machine); err != nil {
			t.Fatal(err)
		}
		b.report.Boxes = []spotBox{}
		if _, err := provider.Destruction.VerifyDestroyed(t.Context(), machine); err == nil {
			t.Fatal("absence certified destruction")
		}
		b.check(2, 1, "purchase-west terminate-west confirmed-west purchase")
		t.Log("regional fallback after confirmed destruction, independent termination and exact retirement")
	})
	t.Run("absent-guard", func(t *testing.T) {
		b := newSpotBoundary(t)
		b.inputs.guard = nil
		dir := filepath.Join(b.config, "orrery")
		writeRoutingFile(t, filepath.Join(dir, "hosts.toml"), classesWiringHosts+`
[[hosts]]
name="fixed"
address="fixed.example.test:7443"
`)
		path := filepath.Join(dir, "classes.toml")
		cfg, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		writeRoutingFile(t, path, string(cfg)+`
[[classes]]
name="workstations"
address="{name}.example.test:7443"
hosts=["fixed"]
reach=["ultraviolet"]
`)
		provider, v := b.startReader()
		if provider.Launcher.CanBind() || !v.Owners.Closed || len(b.calls) != 0 {
			t.Fatal("unguarded service")
		}
		status := b.h.broker.Status()
		if status.ClassesErr != "" || len(status.Classes) != 2 ||
			!slices.Equal(status.Classes[1].Hosts, []string{"fixed"}) {
			t.Fatal("lost independent fixed route")
		}
		b.check(0, 0, "")
		t.Log("fixed route remains available with zero provider calls")
	})
}

func manualOverlap(t *testing.T) *spotBoundary {
	t.Helper()
	b := newSpotBoundary(t)
	_, v := b.startReader()
	b.late = true
	v = applyBinding(b.spotTest, v, fleet.CapacityLaunch)
	b.check(1, 0, "list describe list manual-after-list claim purchase")
	if b.h.broker.Status().ListErrs[b.class.Name] != v.Fault || b.totalPeak != 2 ||
		!strings.Contains(v.Fault, "external or overlapping") || !v.Owners.Closed ||
		v.Snapshot.PlacementOpen ||
		v.Snapshot.Pending == nil ||
		!slices.Equal(v.Actions, []fleet.CapacityAction{fleet.CapacityWait, fleet.CapacityReconcile}) ||
		!slices.Equal(b.head().Observation.Occupants, []string{"us-west-2/foreign", "us-west-2/i-owned"}) {
		t.Fatalf("overlap escaped Warden: %+v", v)
	}
	t.Logf(
		"Warden fault %q, occupants %v placement fenced, choices %v",
		v.Fault,
		v.Snapshot.Observation.Occupants,
		v.Actions,
	)
	b.h.broker.Close()
	b.st = reopenPaneStore(t, b.st, b.path)
	return b
}

func testManualAfterList(t *testing.T) {
	b := manualOverlap(t)
	_, v := b.startReader()
	if !v.Owners.Closed || v.Snapshot.Pending == nil || !strings.Contains(v.Fault, "external or overlapping") {
		t.Fatal("lost conflict after restart")
	}
	for _, action := range []fleet.CapacityAction{fleet.CapacityLaunch, fleet.CapacityReuse, fleet.CapacityRetire} {
		var err error
		v, err = b.h.capacity.Apply(t.Context(), bindingRuling(v, action))
		if err != nil || v.Snapshot.Pending == nil || v.Snapshot.PlacementOpen ||
			slices.Contains(v.Actions, action) || !v.Owners.Closed || v.Snapshot.Target.Machine != nil {
			t.Fatal("foreign use or further effect offered")
		}
	}
	b.check(1, 0, "purchase receipt-before-clear")
	b.report.Boxes[0].State = "terminated"
	v = b.view()
	if v.Snapshot.Target.ProviderID != "i-owned" || v.Snapshot.Pending != nil {
		t.Fatal("owned launch lost")
	}
	v = b.view() // Re-read durable occupancy after resolving the prior external reservations.
	v = applyBinding(b.spotTest, v, fleet.CapacityRetire)
	if len(v.Snapshot.Fenced) != 1 || v.Snapshot.Fenced[0].ProviderID != "i-owned" || v.Snapshot.Pending != nil {
		t.Fatal("owned chargeable capacity unresolved")
	}
	b.check(1, 1, "compare retire")
	t.Log(
		"restart fenced further purchase and foreign use or retirement, independent manual termination then owned retirement only",
	)
}

func TestFleetR8_ExternalArrivalRestart(t *testing.T) {
	b := manualOverlap(t)
	b.report.Boxes = b.report.Boxes[1:]
	_, v := b.startReader()
	if !v.Owners.Closed || v.Snapshot.Pending == nil || !v.Snapshot.Observation.Provider.Uncertain ||
		!slices.Contains(v.Snapshot.Observation.Occupants, "us-west-2/foreign") {
		t.Fatal("delayed external observation lost across restart")
	}
	b.check(1, 0, "list operation describe")
}

// measuredSpot stubs only the remote reads: the launcher's operation and
// describe commands, the journal head, and the pinned equipment probe.
type measuredSpot struct {
	hostexec.Host
	fleet.CapacityJournal
	revision  int64
	head      fleet.CapacitySnapshot
	box       spotBox
	operation spotRecord
	readings  []coldOrigin
	onProbe   func(*measuredSpot)
	probes    []fleetinstall.PremeasureIdentity
	workers   []fleet.Authority
}

func (m *measuredSpot) Command(_ context.Context, c hostexec.CommandCall) ([]byte, error) {
	switch {
	case len(c.Argv) == 3 && c.Argv[1] == "operation" && c.Argv[2] == m.operation.Operation:
		return json.Marshal(m.operation)
	case len(c.Argv) > 0 && c.Argv[0] == "bash":
		return json.Marshal(spotSample{Limit: "10", Spent: "1", Boxes: []spotBox{m.box}})
	}
	return nil, fleet.ErrCapacityUnavailable
}

func (m *measuredSpot) ReadCapacity(context.Context, fleet.CapacitySlot) (fleet.CapacityHistory, error) {
	head := m.head
	head.Revision = m.revision
	return fleet.CapacityHistory{Entries: []fleet.CapacityEntry{{After: head}}}, nil
}

func (m *measuredSpot) measure(_ context.Context, id fleetinstall.PremeasureIdentity) (coldOrigin, error) {
	m.probes = append(m.probes, id)
	if len(m.probes) > len(m.readings) {
		return coldOrigin{}, fleet.ErrCapacityUnavailable
	}
	reading := m.readings[len(m.probes)-1]
	if m.onProbe != nil {
		m.onProbe(m)
	}
	return reading, nil
}

// spotWorkerInventory supplies exactly the worker it was given.
type spotWorkerInventory struct{ worker *fleet.Authority }

func (r spotWorkerInventory) ReadInventory(_ context.Context, facts fleet.Facts) (fleet.Inventory, error) {
	inv := fleet.Inventory{Facts: facts}
	if r.worker != nil {
		inv.Hosts = []fleet.Authority{*r.worker}
	}
	return inv, nil
}

func (m *measuredSpot) worker(w fleet.Authority) fleet.InventoryReader {
	m.workers = append(m.workers, w)
	return spotWorkerInventory{&w}
}

func pendingGuest(readings ...coldOrigin) *measuredSpot {
	return &measuredSpot{
		revision: 7,
		head: fleet.CapacitySnapshot{
			Slot:     "slot",
			Revision: 7,
			Class:    "gates",
			Launcher: "launcher",
			Target:   fleet.CapacityIdentity{Generation: 1, LaunchID: "op1", Name: "route"},
			Pending: &fleet.CapacityOperation{
				Slot:        "slot",
				Class:       "gates",
				Launcher:    "launcher",
				OperationID: "op1",
				Action:      fleet.CapacityLaunch,
			},
		},
		box: spotBox{
			Region:   "us-west-2",
			Name:     "route",
			Instance: "i-1",
			Token:    "tok",
			State:    "running",
			Market:   "spot",
			Price:    "1.5",
		},
		operation: spotRecord{Operation: "op1", Action: "launch", Events: []spotEvent{
			{phaseIssuing, "us-west-2", "route", "", "tok"},
			{phaseLaunched, "us-west-2", "route", "i-1", "tok"},
			{phaseReady, "us-west-2", "route", "i-1", ""},
		}},
		readings: readings,
	}
}

func (m *measuredSpot) authority(now time.Time) spotAuthority {
	return spotAuthority{
		Host:    m,
		Now:     func() time.Time { return now },
		Journal: m,
		spotSource: spotSource{
			Class:  hosts.Class{Name: "gates", Launcher: "launcher", Launch: []string{"adapter"}},
			MaxAge: time.Minute,
		},
		slot:      "slot",
		budget:    10,
		inventory: spotWorkerInventory{},
		measure:   m.measure,
		workers:   m.worker,
	}
}

func TestFleetWarden_PendingGuestMeasuredBeforeBinding(t *testing.T) {
	const machine = "0123456789abcdef0123456789abcdef"
	const boot = "11111111-2222-3333-4444-555555555555"
	good := coldOrigin{Machine: machine, KernelBoot: boot, Incarnation: "us-west-2/i-1"}
	now := time.Unix(1_800_000_000, 0)

	t.Run("measured-owned", func(t *testing.T) {
		m := pendingGuest(good, good)
		obs, err := m.authority(now).ObserveCapacity(t.Context(), m.head)
		if err != nil || !obs.OwnershipVerified || obs.Provider.Uncertain || obs.ThroughRevision != 7 ||
			obs.Target.Region != "us-west-2" || obs.Target.ProviderID != "i-1" || obs.Target.Name != "route" ||
			obs.Target.Machine.GetMachineId() != machine || obs.Target.Machine.GetIncarnation() != "us-west-2/i-1" {
			t.Fatalf("pending guest not owned after measurement: %v %+v", err, obs)
		}
		if len(m.probes) != 2 || m.probes[0] != m.probes[1] || m.probes[0].JournalRevision != 7 ||
			m.probes[0].LaunchOperation != "op1" || m.probes[0].Instance != "i-1" || m.probes[0].Name != "route" ||
			m.probes[0].Region != "us-west-2" {
			t.Fatalf("probe identity %+v", m.probes)
		}
		if len(m.workers) != 1 || m.workers[0].Name != "route" || m.workers[0].LaunchedClass != "gates" ||
			m.workers[0].Machine.GetMachineId() != machine {
			t.Fatalf("inventory not supplied with the measured machine: %+v", m.workers)
		}
		t.Log("pending launch named from the correlated box, measured twice, then bound to its measured machine")
	})

	refused := map[string]struct {
		readings []coldOrigin
		onProbe  func(*measuredSpot)
		head     func(*measuredSpot)
		probes   int
	}{
		"measurement-refused": {readings: nil, probes: 1},
		"boot-changed": {
			readings: []coldOrigin{good, {Machine: machine, KernelBoot: "99999999-2222-3333-4444-555555555555",
				Incarnation: "us-west-2/i-1"}},
			probes: 2,
		},
		"incarnation-mismatch": {readings: []coldOrigin{{Machine: machine, KernelBoot: boot,
			Incarnation: "us-west-2/other"}}, probes: 1},
		"journal-moved": {readings: []coldOrigin{good, good},
			onProbe: func(m *measuredSpot) {
				if len(m.probes) == 2 {
					m.revision++
				}
			}, probes: 2},
		"box-changed": {readings: []coldOrigin{good, good},
			onProbe: func(m *measuredSpot) {
				if len(m.probes) == 2 {
					m.box.State = "shutting-down"
				}
			}, probes: 2},
	}
	for name, tc := range refused {
		t.Run(name, func(t *testing.T) {
			m := pendingGuest(tc.readings...)
			m.onProbe = tc.onProbe
			obs, err := m.authority(now).ObserveCapacity(t.Context(), m.head)
			if err != nil || obs.OwnershipVerified || obs.Target.ProviderID == "" {
				// The occupant stays visible and named, but ownership is not claimed.
				if err != nil {
					t.Fatalf("observation failed: %v", err)
				}
				t.Fatalf("unverified guest claimed ownership: %+v", obs)
			}
			if len(m.probes) != tc.probes || len(m.workers) != 0 || !obs.Provider.Uncertain {
				t.Fatalf("expected %d probes, held uncertain, no inventory: probes=%d workers=%d obs=%+v",
					tc.probes, len(m.probes), len(m.workers), obs)
			}
		})
	}

	t.Run("no-pending-no-probe", func(t *testing.T) {
		m := pendingGuest(good, good)
		m.head.Pending = nil
		obs, err := m.authority(now).ObserveCapacity(t.Context(), m.head)
		if err != nil || obs.OwnershipVerified || len(m.probes) != 0 || obs.Target.ProviderID != "" {
			t.Fatalf("unpending guest probed or named: %v %+v probes=%d", err, obs, len(m.probes))
		}
	})
}
