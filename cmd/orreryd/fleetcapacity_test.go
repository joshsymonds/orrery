package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleet"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

const (
	spotKey    = "protected-test-slot"
	spotSecret = "invented-private-material"
	spotWork   = "request-one"
)

// The provider owns its own ledger. Neither an exit nor the controller's view
// changes which machines it bills. Its list can lag or disagree with facts.
type spotProvider struct {
	hostexec.Host
	t                                                   *testing.T
	st                                                  *store.Store
	h                                                   *sessionHost
	class                                               fleet.Class
	box                                                 fleet.CapacityIdentity
	guarded                                             *fleet.CapacityOperation
	exit                                                *hostexec.Exit
	foreign, hidden, stale, uncovered, shutdown, denied bool
	timeout                                             string
	calls                                               []string
	peak, purchases, retired                            int
}

type spotHeld struct{ hostexec.Held }

func (spotHeld) Detach() error { return nil }

func (p *spotProvider) occupancy() int {
	count := 0
	if p.foreign {
		count++
	}
	if p.box.Machine != nil {
		count++
	}
	p.peak = max(p.peak, count)
	return count
}

func (p *spotProvider) ReadInventory(_ context.Context, facts fleet.Facts) (fleet.Inventory, error) {
	inv := fleet.Inventory{
		Facts:   facts,
		Classes: []fleet.Class{p.class},
		Hosts:   []fleet.Authority{{Name: classesWiringHost}},
	}
	if p.box.Machine != nil {
		inv.Hosts = append(
			inv.Hosts,
			fleet.Authority{Name: p.box.Name, Worker: true, Machine: p.box.Machine, LaunchedClass: p.class.Name},
		)
	}
	return inv, nil
}

func (p *spotProvider) ObserveCapacity(
	_ context.Context,
	head fleet.CapacitySnapshot,
) (fleet.CapacityObservation, error) {
	now := p.h.fleetNow()
	obs := fleet.CapacityObservation{
		Slot:              spotKey,
		Presence:          fleet.CapacityAbsent,
		Target:            head.Target,
		Permission:        fleet.CapacityAuthorized,
		SerializedGuard:   true,
		OwnershipVerified: true,
		AuthorizedActions: []fleet.CapacityAction{
			fleet.CapacityLaunch,
			fleet.CapacityReuse,
			fleet.CapacityReplace,
			fleet.CapacityRetire,
		},
		ThroughRevision:  head.Revision,
		CoveredOperation: head.Target.LaunchID,
		SafetyShutdown:   p.shutdown,
		DenialReason:     spotSecret,
		Provider: fleet.Provider{Class: p.class.Name, Launcher: classesWiringHost, BudgetRemaining: proto.Float64(3),
			Freshness: fleet.Freshness{Authenticated: true, ObservedAt: now, ValidUntil: now.Add(time.Hour)}},
	}
	if head.Pending != nil {
		obs.CoveredOperation = head.Pending.OperationID
	}
	if p.denied {
		obs.Provider.BudgetRemaining = proto.Float64(0)
	}
	if p.stale {
		obs.Provider.Freshness.ValidUntil = now
	}
	if p.uncovered {
		obs.CoveredOperation = ""
	}
	if p.box.Machine != nil {
		obs.Target, obs.Presence = p.box, fleet.CapacityPresent
		obs.Provider.Instances = []fleet.Instance{{ID: p.box.Name, Machine: p.box.Machine, Spot: true}}
	}
	if p.foreign {
		obs.OwnershipVerified, obs.Presence = false, fleet.CapacityPresent
		obs.Provider.Instances = append(obs.Provider.Instances, fleet.Instance{ID: "foreign", Spot: true})
	}
	return obs, nil
}

func (p *spotProvider) guard(ctx context.Context, op fleet.CapacityOperation, issue func() error) error {
	history, err := p.st.ReadCapacity(ctx, spotKey)
	owners, ownerErr := p.h.broker.CapacityOwners(spotKey)
	if err != nil || ownerErr != nil || !owners.Closed || len(history.Entries) == 0 {
		p.t.Errorf("unguarded command: %v %v", err, ownerErr)
		return fleet.ErrCapacityUnavailable
	}
	entry := history.Entries[len(history.Entries)-1]
	if entry.Intent == nil || entry.Intent.OperationID != op.OperationID || entry.After.Pending == nil ||
		entry.After.Revision != op.Revision || op.Slot != spotKey || !p.class.SpotOnly || p.shutdown || p.foreign ||
		(op.Action != fleet.CapacityRetire && (p.denied || p.occupancy() != 0)) {
		p.t.Error("dispatch without exclusive durable intent or permission")
		return fleet.ErrCapacityUnavailable
	}
	if op.Action == fleet.CapacityRetire {
		for _, use := range slices.Concat(owners.Occupancy.Uses, history.Occupancy.Uses) {
			if use.Target.ProviderID == p.box.ProviderID &&
				(!use.Released || !use.HolderResolved || use.Collection != fleet.CollectionComplete) {
				p.t.Error("provider reached during live work or before collection")
				return fleet.ErrCapacityUnavailable
			}
		}
	}
	p.peak = max(p.peak, 1) // The reservation itself occupies the slot.
	p.calls = append(p.calls, "intent:"+string(op.Action))
	p.guarded = &op
	defer func() { p.guarded = nil }()
	return issue()
}

func (p *spotProvider) Command(_ context.Context, call hostexec.CommandCall) ([]byte, error) {
	if slices.Equal(call.Argv, []string{"list-gates"}) {
		p.calls = append(p.calls, "list")
		p.occupancy()
		switch {
		case p.foreign:
			return []byte("foreign"), nil
		case p.hidden:
			return []byte{}, nil
		default:
			return []byte(p.box.Name), nil
		}
	}
	if p.guarded == nil || p.guarded.Action != fleet.CapacityRetire || p.box.Machine == nil || p.foreign ||
		p.guarded.Target.ProviderID != p.box.ProviderID || !proto.Equal(p.guarded.Target.Machine, p.box.Machine) ||
		!slices.Equal(
			call.Argv,
			[]string{"retire-gate", p.box.Name, p.guarded.OperationID, "us-west-2", p.box.ProviderID},
		) {
		p.t.Error("foreign or unguarded retirement")
		return nil, fleet.ErrCapacityUnavailable
	}
	p.retired++
	p.calls = append(p.calls, "retire:"+p.box.ProviderID)
	if p.timeout == "retire" {
		return nil, context.DeadlineExceeded
	}
	p.box = fleet.CapacityIdentity{}
	return []byte(spotSecret), nil
}

func (p *spotProvider) Launch(_ context.Context, cfg hostexec.Launch) (hostexec.Held, error) {
	if p.guarded == nil || cfg.Session != p.guarded.SessionID || cfg.Path != "launch-gate" ||
		!slices.Equal(
			cfg.Args,
			[]string{"--spot-only", p.guarded.OperationID},
		) || cfg.Limit != 900*time.Second || p.occupancy() != 0 {
		p.t.Error("overlap or wrong private launch")
		return nil, fleet.ErrCapacityUnavailable
	}
	if p.timeout == "before" {
		p.calls = append(p.calls, "timeout-before")
		p.uncovered = true
		return nil, context.DeadlineExceeded
	}
	p.purchases++
	p.box = p.guarded.Target
	p.box.Region = "us-west-2"
	p.box.Name, p.box.ProviderID = "route", fmt.Sprintf("spot-%d", p.purchases)
	p.box.Machine = &fleetv1.FleetMachine{MachineId: "worker", Incarnation: fmt.Sprintf("boot-%d", p.purchases)}
	p.occupancy()
	p.calls = append(p.calls, "spot-only:"+p.box.ProviderID)
	if p.timeout == "after" {
		p.hidden = true
		return nil, context.DeadlineExceeded
	}
	p.exit = &hostexec.Exit{Code: 0, Stdout: spotSecret}
	return spotHeld{}, nil
}

func (p *spotProvider) Reattach(context.Context, string, string) (hostexec.Held, error) {
	p.calls = append(p.calls, "reattach")
	return nil, hostexec.ErrGone
}

func (p *spotProvider) ExitRecord(string) (hostexec.Exit, bool) {
	if p.exit == nil {
		return hostexec.Exit{}, false
	}
	return *p.exit, true
}

func (p *spotProvider) Clear(ctx context.Context, dir string) error {
	history, err := p.st.ReadCapacity(ctx, spotKey)
	if err != nil {
		return err
	}
	entry := history.Entries[len(history.Entries)-1]
	if entry.Receipt == nil || entry.After.Pending == nil ||
		entry.Receipt.OperationID != entry.After.Pending.OperationID ||
		filepath.Base(dir) != entry.After.Pending.SessionID ||
		entry.Receipt.ExitStatus == nil ||
		*entry.Receipt.ExitStatus != int32(p.exit.Code) {
		p.t.Error("holder cleared without matching committed receipt")
		return fleet.ErrCapacityUnavailable
	}
	p.calls = append(p.calls, "receipt-before-clear")
	p.exit = nil
	return nil
}

// Start, Subscribe and the offered result are the normal step boundary. A
// timer arm synchronizes the test with the end of a ruling, never wall time.
type spotSteps struct {
	*fleetWiringSteps
	boards chan enginehost.StepStart
}

func (s *spotSteps) Start(ctx context.Context, start enginehost.StepStart) (string, error) {
	id, err := s.fleetWiringSteps.Start(ctx, start)
	s.boards <- start
	return id, err
}

type spotAlarm struct {
	delay time.Duration
	fire  chan time.Time
}

type spotClock struct {
	heldClock
	seconds atomic.Int64
	alarms  chan spotAlarm
}

func (c *spotClock) Now() time.Time { return time.Unix(c.seconds.Load(), 0).UTC() }
func (c *spotClock) After(d time.Duration) <-chan time.Time {
	alarm := spotAlarm{delay: d, fire: make(chan time.Time, 1)}
	c.alarms <- alarm
	return alarm.fire
}

type spotTest struct {
	*spotProvider
	clock        *spotClock
	steps        *spotSteps
	path, config string
	logger       *slog.Logger
	inputs       capacityInputs
	id           string
	board        enginehost.StepStart
}

func newSpotTest(t *testing.T) *spotTest {
	t.Helper()
	s := &spotTest{spotProvider: &spotProvider{Host: hostexec.NewLocal(), t: t},
		clock: &spotClock{alarms: make(chan spotAlarm, 8)}, logger: slog.New(slog.DiscardHandler),
		path: filepath.Join(t.TempDir(), "fleet.db"), config: t.TempDir(),
		steps: &spotSteps{boards: make(chan enginehost.StepStart, 8), fleetWiringSteps: &fleetWiringSteps{
			starts: make(chan string, 8), subs: map[string]*enginehost.StepSubscription{}}}}
	s.clock.seconds.Store(1800000000)
	s.st = openPaneStore(t, s.path)
	t.Cleanup(s.close)
	most := 1
	s.class = fleet.Class{
		Name:      "gates",
		Launcher:  classesWiringHost,
		Reach:     []string{classesWiringHost},
		SpotOnly:  true,
		Most:      &most,
		BudgetUSD: proto.Float64(5),
	}
	s.inputs = capacityInputs{
		authority: enginehost.CapacityAuthority{Class: s.class, Slot: spotKey, Inventory: s.spotProvider},
		facts:     s.spotProvider,
		guard:     s.guard,
	}
	classes := strings.Replace(classesWiringGates, "most = 2", "most = 1", 1)
	classes = strings.Replace(classes, `["launch-gate"]`, `["launch-gate", "--spot-only"]`, 1)
	writeRoutingFile(t, filepath.Join(s.config, "orrery", "hosts.toml"), classesWiringHosts)
	writeRoutingFile(t, filepath.Join(s.config, "orrery", "classes.toml"), classes)
	writeRoutingFile(t, filepath.Join(s.config, "orrery", "role-definitions.toml"), roleDefinitionsText("warden"))
	return s
}

func (s *spotTest) close() {
	if s.h != nil {
		s.h.fleetWarden.Close()
		s.h.broker.Close()
		s.h = nil
	}
}

func (s *spotTest) start() {
	s.t.Helper()
	if s.h != nil {
		s.close()
		s.st = reopenPaneStore(s.t, s.st, s.path)
	}
	getenv := func(key string) string {
		if key == "XDG_CONFIG_HOME" {
			return s.config
		}
		return ""
	}
	s.h = &sessionHost{controllerHosts: hostexec.Map{classesWiringHost: s.spotProvider}, intervals: s.clock}
	ctx := s.t.Context()
	dir := filepath.Dir(s.path)
	s.h.startFleet(ctx, classesWiringHost, s.st, dir, getenv, s.inputs, s.logger)
	if s.h.pools == nil || len(s.h.broker.Status().Classes) != 1 {
		s.t.Fatalf("start: %+v", s.h.broker.Status())
	}
	s.h.startFleetWarden(ctx, s.st, s.steps, wardenOwner{logger: s.logger}, classesWiringHost, dir,
		func(context.Context) (string, error) { return fleetWiringHome, nil }, getenv, s.clock.After, s.logger)
}

func (s *spotTest) wake() { s.h.fleetWake.Wake(s.t.Context(), fleetWiringWake(grants.FleetWakeNoRoom)) }

func (s *spotTest) step(required ...string) {
	s.t.Helper()
	select {
	case s.id = <-s.steps.starts:
		s.board = <-s.steps.boards
	case timer := <-s.clock.alarms:
		s.t.Fatalf("delivery failed: timer %s calls=%v", timer.delay, s.calls)
	}
	for _, part := range required {
		if !strings.Contains(s.board.Prompt, part) {
			s.t.Fatalf("missing %q in %s", part, s.board.Prompt)
		}
	}
	if strings.Contains(s.board.Prompt+s.board.Schema, spotSecret) {
		s.t.Fatal("secret in step")
	}
}

func spotReturn(choice string) json.RawMessage {
	return json.RawMessage(fmt.Sprintf(`{"status":"done","choice":%q,"reason":"review demand","nextLook":17}`, choice))
}

func (s *spotTest) blocked(choices ...string) {
	s.t.Helper()
	for _, choice := range choices {
		if len(s.board.ReturnCheck(s.t.Context(), spotReturn(choice))) == 0 ||
			strings.Contains(s.board.Prompt, "- "+choice+":") {
			s.t.Fatalf("offered %s on %s", choice, s.board.Prompt)
		}
	}
}

func (s *spotTest) rule(choice string) spotAlarm {
	s.t.Helper()
	ret := spotReturn(choice)
	if issues := s.board.ReturnCheck(s.t.Context(), ret); len(issues) != 0 {
		s.t.Fatalf("%s: %v on %s", choice, issues, s.board.Prompt)
	}
	s.steps.end(s.id, string(ret))
	alarm := <-s.clock.alarms
	if alarm.delay != 17*time.Second {
		s.t.Fatalf("%s: unexpected retry timer %v at %s calls=%v", choice, alarm.delay, s.id, s.calls)
	}
	return alarm
}

func (s *spotTest) history() fleet.CapacityHistory {
	s.t.Helper()
	history, err := s.st.ReadCapacity(s.t.Context(), spotKey)
	if err != nil {
		s.t.Fatal(err)
	}
	return history
}

func (s *spotTest) head() fleet.CapacitySnapshot {
	h := s.history()
	return h.Entries[len(h.Entries)-1].After
}

// The R1 executor is off. Supply its durable inputs, not a second execution path.
func (s *spotTest) request(id string) {
	s.t.Helper()
	component := &fleetv1.FleetComponent{Version: "1", Sha256: "test"}
	rev := &fleetv1.FleetRevision{Commit: "commit", Blob: "manifest", Sha256: "test"}
	err := s.st.SaveFleetRequest(
		s.t.Context(),
		&fleetv1.FleetRequest{
			RequestId: id,
			Arrived:   timestamppb.New(s.clock.Now()),
			Keys: []*fleetv1.FleetWorkKey{
				{Repository: "paper", Kind: fleetv1.FleetWorkKind_FLEET_WORK_KIND_GATE, WorkId: id},
			},
			Pins: &fleetv1.FleetPins{
				CodeRevision:       rev,
				Declaration:        rev,
				DeclarationVersion: fleet.Version,
				Profile:            "test",
				Source:             fleetv1.FleetSource_FLEET_SOURCE_INSTALLED,
				DeclarationRef:     fleet.InstalledRef,
				Runner:             component,
				Policy:             component,
				Capabilities:       component,
			},
		},
	)
	if err != nil {
		s.t.Fatal(err)
	}
}

func (s *spotTest) records() []*fleetv1.FleetRecord {
	s.t.Helper()
	h, err := s.st.ReadFleetHistory(s.t.Context(), spotWork)
	if err != nil {
		s.t.Fatal(err)
	}
	return h.Records
}

func (s *spotTest) dispatch(id, tag, prior, wake string, sequence int64) error {
	machine := s.box.Machine
	generation := s.head().BoardGeneration
	return s.st.AppendFleetRecords(
		s.t.Context(),
		fleet.Append{RequestID: id, ExpectedSequence: sequence, Records: []*fleetv1.FleetRecord{
			{
				RequestId: id,
				RecordId:  tag + "board",
				Body: &fleetv1.FleetRecord_Board{
					Board: &fleetv1.FleetBoard{Generation: generation, RequestIds: []string{id}},
				},
			},
			{
				RequestId: id,
				RecordId:  tag + "rule",
				Body: &fleetv1.FleetRecord_Ruling{
					Ruling: &fleetv1.FleetRuling{
						BoardId:         tag + "board",
						BoardGeneration: generation,
						Decision:        fleetv1.FleetDecision_FLEET_DECISION_GRANT,
						WakeId:          wake,
					},
				},
			},
			{
				RequestId:          id,
				RecordId:           tag + "lease",
				SupersedesRecordId: prior,
				Body: &fleetv1.FleetRecord_Lease{
					Lease: &fleetv1.FleetLease{
						RulingId: tag + "rule",
						Machine:  machine,
						GrantId:  tag + "grant",
						HolderId: tag + "holder",
					},
				},
			},
			{
				RequestId: id,
				RecordId:  tag + "attempt",
				Body: &fleetv1.FleetRecord_Attempt{
					Attempt: &fleetv1.FleetAttempt{
						LeaseId:  tag + "lease",
						Machine:  machine,
						GrantId:  tag + "grant",
						HolderId: tag + "holder",
					},
				},
			},
		}},
	)
}

func spotSuccess(tag string, machine *fleetv1.FleetMachine) *fleetv1.FleetRecord {
	return &fleetv1.FleetRecord{
		RequestId: spotWork,
		RecordId:  tag + "success",
		Body: &fleetv1.FleetRecord_Result{
			Result: &fleetv1.FleetResult{
				AttemptId:  tag + "attempt",
				LeaseId:    tag + "lease",
				Machine:    machine,
				Outcome:    fleetv1.FleetOutcome_FLEET_OUTCOME_SUCCEEDED,
				ExitStatus: proto.Int32(0),
			},
		},
	}
}

func (s *spotTest) finishWork() {
	s.t.Helper()
	err := s.st.AppendFleetRecords(
		s.t.Context(),
		fleet.Append{RequestID: spotWork, ExpectedSequence: 10, Records: []*fleetv1.FleetRecord{
			spotSuccess("new", s.box.Machine),
			{
				RequestId: spotWork,
				RecordId:  "release-rule",
				Body: &fleetv1.FleetRecord_Ruling{
					Ruling: &fleetv1.FleetRuling{
						BoardId:         "newboard",
						BoardGeneration: s.records()[6].GetBoard().Generation,
						Decision:        fleetv1.FleetDecision_FLEET_DECISION_RELEASE,
					},
				},
			},
			{
				RequestId:          spotWork,
				RecordId:           "release",
				SupersedesRecordId: "newlease",
				Body: &fleetv1.FleetRecord_Lease{
					Lease: &fleetv1.FleetLease{
						RulingId: "release-rule",
						Machine:  s.box.Machine,
						GrantId:  "newgrant",
						HolderId: "newholder",
						Released: true,
					},
				},
			},
		}},
	)
	if err != nil {
		s.t.Fatal(err)
	}
}

func (s *spotTest) acknowledge(collected bool) {
	s.t.Helper()
	h := s.history()
	head := h.Entries[len(h.Entries)-1].After
	head.Uses = slices.Clone(h.Occupancy.Uses)
	use := &head.Uses[len(head.Uses)-1]
	if !use.Released || use.ResultID != "newsuccess" || use.Collection != fleet.CollectionPending {
		s.t.Fatalf("hold missing: %+v", use)
	}
	use.HolderResolved = true
	if collected {
		use.Collection = fleet.CollectionComplete
	}
	head.Revision++
	_, err := s.st.CommitCapacity(
		s.t.Context(),
		fleet.CapacityCommit{
			ExpectedRevision: head.Revision - 1,
			Occupancy:        h.Occupancy,
			Entry: fleet.CapacityEntry{
				EntryID:  fmt.Sprintf("collected-%t", collected),
				After:    head,
				Recorded: s.clock.Now(),
			},
		},
	)
	if err != nil {
		s.t.Fatal(err)
	}
}

func (s *spotTest) checkOrder(expected string) {
	s.t.Helper()
	data, err := json.Marshal(s.history())
	if err != nil || strings.Contains(string(data), spotSecret) {
		s.t.Fatalf("unsafe history: %v", err)
	}
	for i, call := range s.calls {
		if strings.HasPrefix(call, "intent:") &&
			(i == 0 || s.calls[i-1] != "list" || i+1 >= len(s.calls) || s.calls[i+1] != "list") {
			s.t.Fatalf("missing preflight or serialized recheck: %v", s.calls)
		}
	}
	effects := slices.DeleteFunc(slices.Clone(s.calls), func(v string) bool { return v == "list" })
	if strings.Join(effects, " ") != expected || s.peak != 1 || s.box.Machine != nil || s.foreign ||
		s.head().Pending != nil {
		s.t.Fatalf("unexpected provider ledger: %v, peak=%d remaining=%d", s.calls, s.peak, s.occupancy())
	}
	s.t.Logf(
		"checked provider order: %s; peak occupancy=%d spot-only purchases=%d retirements=%d foreign retirement=0 secret leakage=0 final owned chargeable=%d",
		strings.Join(s.calls, " -> "),
		s.peak,
		s.purchases,
		s.retired,
		s.occupancy(),
	)
}

func TestFleetR8_DaemonLifecycle(t *testing.T) {
	s := newSpotTest(t)
	s.foreign = true
	s.start()
	s.step("occupancy or incarnation unresolved")
	s.blocked("launch", "retire", "reuse")
	s.rule("wait")
	s.foreign, s.denied = false, true
	s.wake()
	s.step("budget unavailable or exhausted")
	s.blocked("launch")
	s.rule("reconcile")
	s.denied = false
	s.wake()
	s.step("- launch:")
	// Launch pressure arrives concurrently while the first board is out.
	var sends sync.WaitGroup
	sends.Go(s.wake)
	sends.Go(s.wake)
	sends.Wait()
	s.rule("launch")
	s.step("owned launch found", "receipt-", "spot-1", "boot-1")
	s.blocked("launch", "replace")
	s.rule("reuse")
	first := s.box
	s.checkPlacement(false)
	s.wake()
	s.step("- retire:")
	// A real request wins the race with retirement after Warden read idle.
	s.request(spotWork)
	if err := s.dispatch(spotWork, "old", "", "", 0); err != nil {
		t.Fatal(err)
	}
	s.rule("retire")
	if s.retired != 0 || s.head().Pending != nil {
		t.Fatal("retired under work")
	}
	s.hidden = true
	if err := s.h.lost.MachineGone(t.Context(), first.Name, "link failure"); err != nil {
		t.Fatal(err)
	}
	s.step("private list unavailable or inconsistent", "capacity incident; review provider evidence")
	s.blocked("replace", "retire")
	s.rule("wait")
	if len(s.records()) != 4 || len(s.head().Fenced) != 0 {
		t.Fatal("contradictory list interrupted work")
	}
	s.hidden = false
	s.wake()
	s.step("boot-1")
	s.blocked("retire")
	alarm := s.rule("reuse")
	look := s.head().NextLook
	if look == nil || look.LookID != "look-"+s.id || !look.Due.Equal(s.clock.Now().Add(alarm.delay)) {
		t.Fatalf("wrong look %+v", look)
	}
	// No transport incident: provider safety shutdown occurs between looks.
	s.box, s.shutdown = fleet.CapacityIdentity{}, true
	s.clock.seconds.Store(look.Due.Unix())
	alarm.fire <- s.clock.Now()
	s.step("interrupted work requires a fresh ruling", look.LookID, "independent provider safety shutdown")
	s.blocked("replace", "retire", "launch")
	s.rule("wait")
	s.checkPlacement(true)
	records := s.records()
	if len(records) != 6 || records[4].GetResult().GetOutcome() != fleetv1.FleetOutcome_FLEET_OUTCOME_INTERRUPTED ||
		!records[4].GetResult().EffectUncertain || records[5].GetWake() == nil || !proto.Equal(records[4].GetResult().Machine, first.Machine) {
		t.Fatalf("bad interruption: %v", records)
	}
	s.shutdown = false
	s.wake()
	s.step("- replace:")
	s.rule("replace")
	s.step("spot-2", "boot-2")
	s.rule("reuse")
	s.checkPlacement(false)
	uses := s.history().Occupancy.Uses
	if len(uses) != 1 || uses[0].Released || uses[0].HolderResolved || uses[0].HolderID != "oldholder" ||
		uses[0].Target.ProviderID != first.ProviderID ||
		s.box.Name != first.Name ||
		s.box.Generation <= first.Generation ||
		len(s.records()) != 6 {
		t.Fatalf("old lease not isolated: %+v", uses)
	}
	if err := s.st.AppendFleetRecords(
		t.Context(),
		fleet.Append{
			RequestID:        spotWork,
			ExpectedSequence: 6,
			Records:          []*fleetv1.FleetRecord{spotSuccess("old", first.Machine)},
		},
	); err == nil {
		t.Fatal("late success accepted")
	}
	if err := s.dispatch(spotWork, "new", "oldlease", records[5].RecordId, 6); err != nil {
		t.Fatal(err)
	}
	s.drainAndCollect()
	s.checkOrder(
		"intent:launch spot-only:spot-1 receipt-before-clear intent:replace spot-only:spot-2 receipt-before-clear intent:retire retire:spot-2",
	)
	var successes, interrupted, attempts int
	for _, r := range s.records() {
		if r.GetAttempt() != nil {
			attempts++
		}
		if r.GetResult().GetOutcome() == fleetv1.FleetOutcome_FLEET_OUTCOME_INTERRUPTED {
			interrupted++
		}
		if r.GetResult().GetOutcome() == fleetv1.FleetOutcome_FLEET_OUTCOME_SUCCEEDED {
			successes++
		}
	}
	if successes != 1 || interrupted != 1 || attempts != 2 || len(s.head().Fenced) != 2 {
		t.Fatalf("unexpected results %v", s.records())
	}
	t.Logf(
		"external occupancy and budget denied; false loss preserved; due %s -> boot-1 interrupted=%d once, no automatic replay; old lease survived boot-2; late success rejected; accepted successes=%d after fresh ruling",
		look.LookID,
		interrupted,
		successes,
	)
}

func (s *spotTest) checkPlacement(closed bool) {
	s.t.Helper()
	state, err := s.h.broker.CapacityOwners(spotKey)
	if err != nil || state.Closed != closed || !state.Occupancy.Complete || s.head().PlacementOpen == closed {
		s.t.Fatalf("placement closed=%t: %+v %v", closed, state, err)
	}
	if !closed && (state.Target.ProviderID != s.box.ProviderID || s.h.broker.FleetBoard().Classes[0].Live != 1) {
		s.t.Fatal("verified boot not published")
	}
}

func (s *spotTest) drainAndCollect() {
	s.t.Helper()
	s.wake()
	s.step("newattempt")
	s.blocked("retire")
	s.rule("drain")
	s.checkPlacement(true)
	s.request("later")
	if err := s.dispatch("later", "late", "", "", 0); err == nil || !strings.Contains(err.Error(), "placement closed") {
		s.t.Fatalf("new work during drain: %v", err)
	}
	s.finishWork()
	s.acknowledge(false)
	s.start()
	alarm := <-s.clock.alarms
	if alarm.delay != 17*time.Second {
		s.t.Fatalf("resume timer = %s", alarm.delay)
	}
	s.wake()
	s.step("draining=true", `collection="pending"`, "newsuccess")
	s.blocked("retire")
	s.rule("wait")
	if s.retired != 0 {
		s.t.Fatal("retired before collection")
	}
	s.acknowledge(true)
	s.wake()
	s.step("- retire:")
	s.rule("retire")
	s.step("confirmed provider absence")
	s.blocked("retire")
	s.rule("wait")
	s.t.Log(
		"busy retirements=0; blocked busy retires: late active attempt, live replacement, uncollected result across restart; new demand held during drain; idle cleanup once",
	)
}

func TestFleetR8_DaemonRestart(t *testing.T) {
	t.Run("no authority", func(t *testing.T) {
		s := newSpotTest(t)
		s.inputs = capacityInputs{}
		s.start()
		s.wake()
		s.step("Observation only", "not confirmed")
		s.blocked("launch", "retire", "replace", "reuse", "drain", "reconcile")
		// Even a row bypassing the model return checker cannot spend.
		s.steps.end(s.id, `{"status":"done","choice":"launch","class":"gates","reason":"demand","nextLook":17}`)
		if timer := <-s.clock.alarms; timer.delay != 17*time.Second || len(s.calls) != 0 || s.h.capacity != nil {
			t.Fatalf("unguarded command: %v", s.calls)
		}
		t.Log("no private authority: only wait/tell/report; forged launch refused")
	})
	t.Run("legacy holder", func(t *testing.T) {
		s := newSpotTest(t)
		if err := s.st.PutFleetHost(
			t.Context(),
			store.FleetHost{
				Class:  s.class.Name,
				Name:   "legacy-session",
				State:  store.FleetHostLaunching,
				Listed: s.clock.Now(),
			},
		); err != nil {
			t.Fatal(err)
		}
		s.start()
		s.step("launch ended", "unresolved reservations=1")
		s.blocked("launch", "retire", "reuse")
		s.rule("wait")
		if s.calls[0] != "reattach" || s.head().Pending != nil || s.h.broker.FleetBoard().Classes[0].Launching != 1 {
			t.Fatalf("legacy reservation lost: %v", s.calls)
		}
		t.Log("legacy session reattached before sampling; missing holder retained as occupied")
	})
	t.Run("competing launches and lost private binding", func(t *testing.T) {
		s := newSpotTest(t)
		s.start()
		// Two deliveries against the same durable board, not just two wakes.
		head := s.head()
		board := fleet.CapacityBoard{
			Slot:       spotKey,
			Revision:   head.Revision,
			BoardID:    head.BoardID,
			Generation: head.BoardGeneration,
		}
		start := make(chan struct{})
		results := make(chan error, 2)
		for _, id := range []string{"one", "two"} {
			go func() {
				<-start
				_, err := s.h.capacity.Apply(
					t.Context(),
					fleet.CapacityRuling{
						Board:    board,
						RulingID: id,
						Reason:   "test demand",
						Action:   fleet.CapacityLaunch,
						NextLook: &fleet.CapacityLook{
							LookID:   "look-" + id,
							RulingID: id,
							Due:      s.clock.Now().Add(time.Second),
						},
					},
				)
				results <- err
			}()
		}
		close(start)
		first, second := <-results, <-results
		if (first == nil) == (second == nil) || !errors.Is(errors.Join(first, second), fleet.ErrCapacityUnavailable) ||
			s.purchases != 1 {
			t.Fatalf("competing launches: %v %v %v", first, second, s.calls)
		}
		pin := s.inputs
		s.inputs = capacityInputs{}
		s.clock.seconds.Add(2)
		s.start()
		s.step("private provider unavailable", "capacity look due", "spot-1")
		s.blocked("reuse", "launch", "retire", "replace")
		s.rule("wait")
		s.checkPlacement(true)
		s.inputs = pin
		s.clock.seconds.Add(18)
		s.start()
		s.step("- retire:")
		s.rule("retire")
		s.step("confirmed provider absence")
		s.rule("wait")
		s.checkOrder("intent:launch spot-only:spot-1 receipt-before-clear intent:retire retire:spot-1")
		t.Log(
			"concurrent launch returns: one winner; restart without private authority retained the slot and due look, no new effects",
		)
	})
	t.Run("before and after effect", func(t *testing.T) {
		s := newSpotTest(t)
		s.start()
		s.timeout = "before"
		s.wake()
		s.step("- launch:")
		s.rule("launch")
		pending := s.head().Pending
		if pending == nil || s.purchases != 0 {
			t.Fatal("lost pre-effect intent")
		}
		s.clock.seconds.Add(18)
		s.start()
		s.step(pending.OperationID, "capacity look due")
		s.blocked("launch", "replace")
		s.rule("wait")
		s.uncovered = false
		s.wake()
		s.step("launch resolved absent")
		s.timeout = "after"
		s.rule("launch")
		orphan := s.head().Pending
		if orphan == nil || orphan.OperationID == pending.OperationID || s.purchases != 1 {
			t.Fatal("lost post-effect intent")
		}
		s.hidden, s.stale = false, true
		s.exit = &hostexec.Exit{Code: 75, Stderr: spotSecret}
		s.clock.seconds.Add(18)
		s.start()
		s.step("receipt-"+orphan.OperationID, "stale, incomplete", orphan.OperationID)
		s.blocked("launch", "replace", "retire", "reuse")
		s.rule("reconcile")
		s.stale = false
		s.h.listCapacity(t.Context(), s.logger)
		s.step("owned launch found", "boot-1", "capacity list changed")
		rows, err := s.st.FleetHosts(t.Context())
		if err != nil || len(rows) != 0 {
			t.Fatalf("managed list wrote legacy inventory: %v %v", rows, err)
		}
		if s.head().Target.LaunchID != orphan.OperationID {
			t.Fatal("adopted the wrong launch")
		}
		s.timeout = "retire"
		s.rule("retire")
		if s.head().Pending == nil || s.retired != 1 {
			t.Fatal("lost pending retirement")
		}
		s.clock.seconds.Add(18)
		s.start()
		s.step("Pending retire")
		s.blocked("retire", "launch", "replace")
		s.rule("wait")
		s.box = fleet.CapacityIdentity{}
		s.wake()
		s.step("confirmed provider absence")
		s.rule("wait")
		s.checkOrder(
			"intent:launch timeout-before reattach reattach reattach reattach reattach intent:launch spot-only:spot-1 reattach reattach receipt-before-clear intent:retire retire:spot-1",
		)
		t.Logf(
			"before %s -> covered absence; after %s -> receipt exit 75 -> owned orphan; repeated retirement blocked after restart",
			pending.OperationID,
			orphan.OperationID,
		)
	})
}
