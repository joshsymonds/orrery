package enginehost

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/fleet"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
)

const privateCanary = "PRIVATE-launcher-canary"

// The independent provider ledger (box, external) changes at Command/Launch,
// not when the controller commits or the list catches up.
type capacityScript struct {
	hostexec.Host
	t                                                       *testing.T
	control                                                 *CapacityController
	adapter                                                 *CapacityLauncher
	pin                                                     CapacityAuthority
	now                                                     time.Time
	history                                                 fleet.CapacityHistory
	owners                                                  fleet.CapacityBarrierState
	box                                                     fleet.CapacityIdentity
	external, hide, failList, running, timeout, delayRetire bool
	lostCAS, failReceipt, failClear, atGuard, inGuard       bool
	change                                                  func(*fleet.CapacityObservation)
	inventoryChange                                         func(*fleet.Inventory)
	exit                                                    *hostexec.Exit
	calls                                                   []string
	launches, retires, busy, peak, accounts, opened         int
	woken                                                   []string
}

func newCapacityScript(t *testing.T) *capacityScript {
	t.Helper()
	cfg := fleetTestClass()
	cfg.Most, cfg.Launch = 1, []string{"launch-gate", "--spot-only", privateCanary}
	budget := 10.0
	script := &capacityScript{t: t, now: time.Unix(800, 0).UTC()}
	script.pin = CapacityAuthority{Slot: "protected", Inventory: script, Class: fleet.Class{
		Name: cfg.Name, Launcher: cfg.Launcher, Reach: cfg.Reach, SpotOnly: true, Most: &cfg.Most, BudgetUSD: &budget,
	}}
	script.history = fleet.CapacityHistory{Slot: script.pin.Slot, Occupancy: fleet.CapacityOccupancy{Complete: true}}
	script.owners = fleet.CapacityBarrierState{
		Slot:      script.pin.Slot,
		Closed:    true,
		Occupancy: fleet.CapacityOccupancy{Complete: true},
	}
	script.adapter = &CapacityLauncher{
		Authority: script.pin,
		Class:     cfg,
		LaunchDir: fleetTestLaunchDir,
		Hosts: hostexec.Map{
			cfg.Launcher: script,
		},
		Facts: script,
		Guard: script.guard,
		Now:   func() time.Time { return script.now },
	}
	script.restart()
	return script
}

func (s *capacityScript) restart() {
	s.control = &CapacityController{
		Authority: s.pin,
		Journal:   s,
		Barrier:   s,
		Observer:  s.adapter,
		Provider:  s.adapter,
		Signals: CapacitySignals{
			Now: s.adapter.Now,
			Wake: func(_ context.Context, _ fleet.CapacitySlot, wake fleet.CapacityWake) error {
				s.woken = append(s.woken, wake.WakeID)
				return nil
			},
		},
	}
}

func (s *capacityScript) ReadCapacity(context.Context, fleet.CapacitySlot) (fleet.CapacityHistory, error) {
	return s.history, nil
}

func (s *capacityScript) ReclaimCapacity(context.Context) ([]fleet.CapacityHistory, error) {
	s.calls = append(s.calls, "reclaim")
	return []fleet.CapacityHistory{s.history}, nil
}

func (s *capacityScript) ReadFleetHistory(_ context.Context, request string) (fleet.History, error) {
	if request != "request" {
		return fleet.History{}, errors.New("wrong request")
	}
	return fleet.History{
		Records: []*fleetv1.FleetRecord{
			{RecordId: "attempt", Evidence: []*fleetv1.FleetEvidence{{ArtifactId: "proof"}}},
		},
	}, nil
}

func (s *capacityScript) head() fleet.CapacitySnapshot {
	return s.history.Entries[len(s.history.Entries)-1].After
}

func (s *capacityScript) CommitCapacity(
	_ context.Context,
	commit fleet.CapacityCommit,
) (fleet.CapacityCommitResult, error) {
	entry := commit.Entry
	if commit.ExpectedRevision != int64(len(s.history.Entries)) || entry.After.Revision != commit.ExpectedRevision+1 {
		s.t.Fatal("missing head comparison")
	}
	if entry.Intent != nil {
		if commit.Barrier == nil || !commit.Barrier.Closed || commit.Barrier.Revision != commit.ExpectedRevision ||
			!commit.Occupancy.Complete || !entry.After.EffectUncertain || entry.Intent.SessionID == "" || entry.Intent.HolderID == "" {
			s.t.Fatal("intent without barrier, usage or stable holder")
		}
		s.calls = append(s.calls, "reserve-"+string(entry.Intent.Action))
	}
	if entry.Receipt != nil {
		if s.failReceipt {
			s.calls = append(s.calls, "rollback")
			return fleet.CapacityCommitResult{}, errors.New(privateCanary)
		}
		s.calls = append(s.calls, "receipt")
	}
	if len(entry.Accounts) != 0 {
		s.checkLoss(commit)
	}
	s.history.Entries = append(s.history.Entries, entry)
	s.charge()
	return fleet.CapacityCommitResult{Snapshot: entry.After, Inserted: entry.Intent == nil || !s.lostCAS}, nil
}

func (s *capacityScript) checkLoss(commit fleet.CapacityCommit) {
	entry := commit.Entry
	use := entry.Accounts[0]
	batch := commit.Requests[0]
	result := batch.Records[0]
	if len(entry.Accounts) != 1 || len(entry.After.Fenced) != 1 || !sameCapacity(entry.After.Fenced[0], use.Target) ||
		commit.Barrier == nil || !commit.Barrier.Closed || batch.ExpectedSequence != 1 || len(batch.Records) != 2 ||
		batch.RequestID != use.RequestID || result.RecordId != use.ResultID || result.GetResult().AttemptId != "attempt" ||
		result.GetResult().Outcome != fleetv1.FleetOutcome_FLEET_OUTCOME_INTERRUPTED || !result.GetResult().EffectUncertain ||
		result.Evidence[0].ArtifactId != "proof" || batch.Records[1].GetWake() == nil || batch.Records[1].RecordId != use.WakeID {
		s.t.Fatal("loss not accounted atomically with actual evidence and wake")
	}
	s.accounts++
	s.calls = append(s.calls, "fence+result+wake")
}

func (s *capacityScript) CloseCapacity(head fleet.CapacitySnapshot) (fleet.CapacityBarrierState, error) {
	s.owners.Target, s.owners.Revision, s.owners.Closed = head.Target, head.Revision, true
	return s.owners, nil
}

func (s *capacityScript) CapacityOwners(fleet.CapacitySlot) (fleet.CapacityBarrierState, error) {
	return s.owners, nil
}

func (s *capacityScript) OpenCapacity(next fleet.CapacitySnapshot) error {
	if !next.PlacementOpen || next.Action != fleet.CapacityReuse || !sameCapacity(next.Target, s.box) ||
		!s.owners.Closed {
		s.t.Fatal("opened without current owned reuse")
	}
	s.opened++
	s.owners.Closed = false
	s.owners.Revision = next.Revision
	return nil
}

func (s *capacityScript) ReadInventory(_ context.Context, facts fleet.Facts) (fleet.Inventory, error) {
	inv := fleet.Inventory{
		Classes: []fleet.Class{s.pin.Class},
		Facts:   facts,
		Hosts:   []fleet.Authority{{Name: fleetTestLauncher}},
	}
	if s.box.Machine != nil {
		inv.Hosts = append(
			inv.Hosts,
			fleet.Authority{Name: s.box.Name, Machine: s.box.Machine, Worker: true, LaunchedClass: s.pin.Class.Name},
		)
	}
	if s.inventoryChange != nil {
		s.inventoryChange(&inv)
	}
	return inv, nil
}

func (s *capacityScript) ObserveCapacity(
	_ context.Context,
	head fleet.CapacitySnapshot,
) (fleet.CapacityObservation, error) {
	remaining := 4.0
	obs := fleet.CapacityObservation{
		Slot:              s.pin.Slot,
		Target:            head.Target,
		Presence:          fleet.CapacityAbsent,
		ThroughRevision:   head.Revision,
		CoveredOperation:  head.Target.LaunchID,
		OwnershipVerified: true,
		Permission:        fleet.CapacityAuthorized,
		SerializedGuard:   true,
		DenialReason:      privateCanary,
		AuthorizedActions: []fleet.CapacityAction{
			fleet.CapacityLaunch,
			fleet.CapacityReplace,
			fleet.CapacityReuse,
			fleet.CapacityRetire,
		},
		Provider: fleet.Provider{Class: s.pin.Class.Name, Launcher: s.pin.Class.Launcher, BudgetRemaining: &remaining,
			Freshness: fleet.Freshness{Authenticated: true, ObservedAt: s.now, ValidUntil: s.now.Add(time.Minute)}},
	}
	if head.Pending != nil {
		obs.CoveredOperation = head.Pending.OperationID
	}
	if s.box.Machine != nil {
		obs.Target, obs.Presence = s.box, fleet.CapacityPresent
		obs.Provider.Instances = []fleet.Instance{{ID: s.box.Name, Machine: s.box.Machine, Spot: true}}
	}
	if s.external {
		obs.Presence, obs.OwnershipVerified = fleet.CapacityPresent, false
		obs.Provider.Instances = append(obs.Provider.Instances, fleet.Instance{ID: "foreign", Pending: true})
	}
	if s.change != nil {
		s.change(&obs)
	}
	return obs, nil
}

func (s *capacityScript) guard(_ context.Context, op fleet.CapacityOperation, issue func() error) error {
	s.calls = append(s.calls, "guard")
	if s.head().Pending.OperationID != op.OperationID || !s.owners.Closed || !s.pin.Class.SpotOnly {
		s.t.Fatal("effect before durable ownership")
	}
	if s.atGuard {
		s.external = true
		s.charge()
	}
	s.inGuard = true
	defer func() { s.inGuard = false }()
	return issue()
}

func (s *capacityScript) charge() {
	occupied := 0
	if s.box.Machine != nil {
		occupied++
	}
	if s.external {
		occupied++
	}
	// The reservation claims the one slot even before the provider sees a
	// machine. Do not double count the same launch as both intent and box.
	if s.head().Pending != nil && occupied == 0 {
		occupied++
	}
	s.peak = max(s.peak, occupied)
	if occupied > 1 {
		s.t.Fatal("overlapping chargeable occupants")
	}
}

func (s *capacityScript) Command(_ context.Context, call hostexec.CommandCall) ([]byte, error) {
	if slices.Equal(call.Argv, s.adapter.Class.List) {
		s.calls = append(s.calls, "list")
		switch {
		case s.failList:
			return nil, errors.New(privateCanary)
		case s.external:
			return []byte("foreign"), nil
		case s.hide:
			return []byte{}, nil
		default:
			return []byte(s.box.Name), nil
		}
	}
	if !s.inGuard || !sameCapacity(s.head().Pending.Target, s.box) || s.box.Machine == nil ||
		!slices.Equal(
			call.Argv,
			[]string{"retire-gate", "--now", s.box.Name, s.head().Pending.OperationID, "us-west-2", s.box.ProviderID},
		) {
		s.t.Fatal("unguarded, foreign or wrong retire command")
	}
	if !s.owners.Closed || len(s.owners.Occupancy.Uses) != 0 ||
		slices.ContainsFunc(
			s.history.Occupancy.Uses,
			func(use fleet.CapacityUse) bool { return sameCapacity(use.Target, s.box) },
		) {
		s.busy++
	}
	s.retires++
	s.calls = append(s.calls, "retire")
	if !s.delayRetire {
		s.box = fleet.CapacityIdentity{}
	}
	if s.timeout {
		return nil, context.DeadlineExceeded
	}
	return []byte(privateCanary), nil
}

func (s *capacityScript) SessionDir(root, session string) (string, error) {
	if root != filepath.Join(fleetTestLaunchDir, fleetHoldersName) || session != s.head().Pending.SessionID {
		s.t.Fatal("wrong holder")
	}
	return filepath.Join(root, session), nil
}

func (s *capacityScript) Launch(_ context.Context, cfg hostexec.Launch) (hostexec.Held, error) {
	op := s.head().Pending
	if !s.inGuard || s.external || s.box.Machine != nil || cfg.Path != "launch-gate" || cfg.Session != op.SessionID ||
		cfg.StateDir != fleetTestLaunchDir || !slices.Equal(cfg.Args, []string{"--spot-only", privateCanary, op.OperationID}) || cfg.Limit != s.adapter.Class.Limit {
		s.t.Fatal("wrong launch argv, limit, authority or session")
	}
	s.launches++
	s.calls = append(s.calls, "launch-spot")
	s.box = op.Target
	s.box.Name, s.box.Region = "box", "us-west-2"
	s.box.ProviderID = fmt.Sprintf("spot-%d", s.launches)
	s.box.Machine = &fleetv1.FleetMachine{MachineId: "worker", Incarnation: fmt.Sprintf("boot-%d", s.launches)}
	s.charge()
	if s.timeout {
		return nil, context.DeadlineExceeded
	}
	s.exit = &hostexec.Exit{Code: 0, Stdout: privateCanary, Stderr: privateCanary}
	return &fleetHeld{}, nil
}

func (s *capacityScript) Reattach(context.Context, string, string) (hostexec.Held, error) {
	s.calls = append(s.calls, "reattach")
	if s.running {
		return &fleetHeld{}, nil
	}
	return nil, hostexec.ErrGone
}

func (s *capacityScript) ExitRecord(string) (hostexec.Exit, bool) {
	if s.exit == nil {
		return hostexec.Exit{}, false
	}
	return *s.exit, true
}

func (s *capacityScript) Clear(_ context.Context, dir string) error {
	last := s.history.Entries[len(s.history.Entries)-1]
	if last.Receipt == nil || last.Receipt.OperationID != s.head().Pending.OperationID ||
		filepath.Base(dir) != s.head().Pending.SessionID {
		s.t.Fatal("cleanup before matching durable receipt")
	}
	if s.failClear {
		s.calls = append(s.calls, "clear-failed")
		return errors.New(privateCanary)
	}
	s.calls = append(s.calls, "clear")
	s.exit = nil
	return nil
}

func (s *capacityScript) view() CapacityView {
	s.t.Helper()
	view, err := s.control.View(s.t.Context(), CapacityCheck{Slot: s.pin.Slot})
	if err != nil {
		s.t.Fatal(err)
	}
	return view
}

func (s *capacityScript) resume() CapacityView {
	s.t.Helper()
	s.restart()
	views, err := s.control.Resume(s.t.Context())
	if err != nil || len(views) != 1 {
		s.t.Fatal("resume failed", err)
	}
	return views[0]
}

func (s *capacityScript) rule(view CapacityView, action fleet.CapacityAction) fleet.CapacityRuling {
	ruling := fleet.CapacityRuling{
		Board:    view.Board,
		Target:   view.Snapshot.Target,
		Action:   action,
		Reason:   "Warden decision",
		RulingID: fmt.Sprintf("r-%d", view.Board.Revision),
	}
	for _, wake := range view.Snapshot.Wakes {
		ruling.WakeIDs = append(ruling.WakeIDs, wake.WakeID)
	}
	ruling.NextLook = &fleet.CapacityLook{
		LookID:   "look-" + ruling.RulingID,
		RulingID: ruling.RulingID,
		Due:      s.now.Add(time.Hour),
	}
	return ruling
}

func (s *capacityScript) apply(view CapacityView, action fleet.CapacityAction) CapacityView {
	s.t.Helper()
	got, err := s.control.Apply(s.t.Context(), s.rule(view, action))
	if err != nil {
		s.t.Fatal(err)
	}
	return got
}

func (s *capacityScript) trace(expected string, pending bool) {
	s.t.Helper()
	got := strings.Join(s.calls, " ")
	if expected != got || (s.head().Pending != nil) != pending || s.busy != 0 || s.peak > 1 {
		s.t.Fatalf(
			"trace %s (want %s), pending=%t busy=%d peak=%d",
			got,
			expected,
			s.head().Pending != nil,
			s.busy,
			s.peak,
		)
	}
	for _, entry := range s.history.Entries {
		if strings.Contains(
			fmt.Sprint(entry.After.Observation, entry.Receipt, entry.After.Reason, entry.Ruling),
			privateCanary,
		) {
			s.t.Fatal("private material escaped")
		}
	}
	s.t.Logf(
		"checked: %s; outstanding intent=%t identity=%s/%s generation=%d spot-only=%t peak-chargeable=%d busy-retire=%d",
		got,
		pending,
		s.box.ProviderID,
		s.box.Machine.GetIncarnation(),
		s.box.Generation,
		s.pin.Class.SpotOnly,
		s.peak,
		s.busy,
	)
	s.calls = nil
}

func (s *capacityScript) final(launches, retires int) {
	s.t.Helper()
	if s.box.Machine != nil || s.head().Pending != nil || s.launches != launches || s.retires != retires ||
		s.peak != 1 ||
		s.busy != 0 {
		s.t.Fatalf("unexpected ledger: launched=%d retired=%d peak=%d", s.launches, s.retires, s.peak)
	}
	s.t.Logf("final owned billable=0 launches=%d retires=%d", s.launches, s.retires)
}

func TestFleetR8_LaunchReconciliation(t *testing.T) {
	s := newCapacityScript(t)
	view := s.view()
	s.lostCAS = true
	if _, err := s.control.Apply(
		t.Context(),
		s.rule(view, fleet.CapacityLaunch),
	); !errors.Is(
		err,
		fleet.ErrCapacityUnavailable,
	) {
		t.Fatal("redelivery dispatched")
	}
	first := s.head().Pending.OperationID
	s.lostCAS = false
	s.change = func(obs *fleet.CapacityObservation) { obs.CoveredOperation = "" }
	view = s.resume()
	if view.Fault == "" || slices.Contains(view.Actions, fleet.CapacityLaunch) {
		t.Fatal("missing holder freed slot")
	}
	s.trace("list list reserve-launch reclaim reattach list", true)
	s.change = nil
	view = s.view()
	s.timeout, s.hide = true, true
	view = s.apply(view, fleet.CapacityLaunch)
	if view.Snapshot.Pending.OperationID == first || !view.Snapshot.EffectUncertain {
		t.Fatal("lost acknowledgement reused identity")
	}
	s.trace("reattach list list reserve-launch guard list launch-spot reattach list", true)
	s.running = true
	s.hide = false
	view = s.resume()
	if view.Fault == "" {
		t.Fatal("live holder ignored")
	}
	s.running = false
	s.exit = &hostexec.Exit{Code: 75, Stderr: privateCanary}
	s.failReceipt = true
	if _, err := s.control.Resume(t.Context()); !errors.Is(err, fleet.ErrCapacityUnavailable) || s.exit == nil {
		t.Fatal("receipt rollback cleared holder")
	}
	s.failReceipt, s.failClear = false, true
	if _, err := s.control.Resume(t.Context()); !errors.Is(err, fleet.ErrCapacityUnavailable) {
		t.Fatal("cleanup failure hidden")
	}
	s.trace("reclaim reattach list reclaim reattach rollback reclaim reattach receipt clear-failed", true)
	s.failClear = false
	s.change = func(obs *fleet.CapacityObservation) { obs.ThroughRevision-- }
	view = s.resume()
	if len(view.Receipts) != 1 || *s.history.Entries[len(s.history.Entries)-2].Receipt.ExitStatus != 75 {
		t.Fatal("lost exit evidence")
	}
	s.failList = true
	s.view()
	s.trace("reclaim clear list list", true)
	s.failList = false
	s.change = func(obs *fleet.CapacityObservation) { obs.OwnershipVerified = false }
	view = s.view()
	if slices.Contains(view.Actions, fleet.CapacityRetire) {
		t.Fatal("name-only adoption")
	}
	s.change = nil
	view = s.resume()
	if !sameCapacity(view.Snapshot.Target, s.box) || !slices.Contains(view.Actions, fleet.CapacityReuse) ||
		s.opened != 0 ||
		len(s.woken) == 0 {
		t.Fatal("owned orphan not returned to Warden")
	}
	s.trace("list reclaim list", false)
	lost := s.box
	s.history.Occupancy.Uses = []fleet.CapacityUse{
		{Target: lost, RequestID: "request", AttemptID: "attempt", LeaseID: "lease", EffectUncertain: true},
	}
	s.box = fleet.CapacityIdentity{}
	s.change = func(obs *fleet.CapacityObservation) { obs.SafetyShutdown = true }
	view = s.view()
	if s.accounts != 1 || len(view.Snapshot.Fenced) != 1 || slices.Contains(view.Actions, fleet.CapacityReplace) ||
		!slices.Contains(s.woken, s.head().Uses[0].WakeID) {
		t.Fatal("shutdown did not account loss and fence replacement")
	}
	s.change = nil
	s.timeout = false
	view = s.apply(s.view(), fleet.CapacityReplace)
	if !sameCapacity(view.Snapshot.Target, s.box) || lost.Generation >= s.box.Generation ||
		lost.LaunchID == s.box.LaunchID ||
		s.accounts != 1 ||
		s.opened != 0 {
		t.Fatal("replacement inherited identity, replayed or opened")
	}
	s.trace("list fence+result+wake list list reserve-replace guard list launch-spot receipt clear list", false)
	s.apply(view, fleet.CapacityRetire)
	s.trace("list reserve-retire guard list retire receipt list", false)
	s.final(2, 1)
}

func TestFleetR8_ProviderGuard(t *testing.T) {
	s := newCapacityScript(t)
	for _, change := range []func(*fleet.CapacityObservation){
		func(obs *fleet.CapacityObservation) { obs.Permission = fleet.CapacityDenied },
		func(obs *fleet.CapacityObservation) { obs.SafetyShutdown = true },
		func(obs *fleet.CapacityObservation) { obs.Provider.BudgetRemaining = nil },
		func(obs *fleet.CapacityObservation) { *obs.Provider.BudgetRemaining = 0 },
		func(obs *fleet.CapacityObservation) { obs.Provider.Freshness.Authenticated = false },
		func(obs *fleet.CapacityObservation) { obs.Provider.Freshness.ValidUntil = s.now },
		func(obs *fleet.CapacityObservation) { obs.Provider.ListFailed = true },
		func(obs *fleet.CapacityObservation) { obs.Provider.Uncertain = true },
		func(obs *fleet.CapacityObservation) { obs.Provider.Launcher = "stranger" },
		func(obs *fleet.CapacityObservation) { obs.Presence = fleet.CapacityUnknown },
	} {
		s.change = change
		view := s.view()
		if view.Fault == "" || strings.Contains(view.Fault, privateCanary) ||
			slices.Contains(view.Actions, fleet.CapacityLaunch) {
			t.Fatal("unsafe provider offered launch")
		}
	}
	s.change = nil
	s.inventoryChange = func(inv *fleet.Inventory) { inv.Classes[0].SpotOnly = false }
	if s.view().Fault == "" {
		t.Fatal("private bounds ignored")
	}
	s.inventoryChange = nil
	s.adapter.Guard = nil
	if s.view().Fault == "" {
		t.Fatal("provider mutex optional")
	}
	s.adapter.Guard = s.guard
	s.history.Occupancy.Unresolved = []fleet.CapacityReservation{{Class: s.pin.Class.Name, State: "launching"}}
	if slices.Contains(s.view().Actions, fleet.CapacityLaunch) {
		t.Fatal("legacy reservation ignored")
	}
	s.history.Occupancy.Unresolved = nil
	s.trace(strings.TrimSpace(strings.Repeat("list ", 13)), false)
	view := s.view()
	s.change = func(obs *fleet.CapacityObservation) { obs.Permission = fleet.CapacityDenied }
	refusal := s.apply(view, fleet.CapacityLaunch)
	if refusal.Snapshot.NextLook == nil || refusal.Fault == "" || refusal.Snapshot.Reason != refusal.Fault {
		t.Fatal("current refusal lost ruling or look")
	}
	s.change = nil
	if newlyAllowed := s.apply(refusal, fleet.CapacityLaunch); newlyAllowed.Fault == "" || s.launches != 0 {
		t.Fatal("later permission upgraded an unauthorized decision")
	}
	s.trace("list list list", false)
	s.change = func(obs *fleet.CapacityObservation) {
		if s.inGuard {
			obs.SafetyShutdown = true
		}
	}
	if blocked := s.apply(s.view(), fleet.CapacityLaunch); blocked.Fault == "" || s.launches != 0 {
		t.Fatal("independent shutdown at dispatch ignored")
	}
	s.trace("list list reserve-launch guard list reattach list", false)
	s.change = nil
	s.atGuard = true
	view = s.apply(s.view(), fleet.CapacityLaunch)
	if view.Fault == "" || slices.Contains(view.Actions, fleet.CapacityRetire) || s.launches != 0 {
		t.Fatal("external arrival did not fence dispatch")
	}
	s.trace("list list reserve-launch guard list reattach list", true)
	s.external = false
	s.view()
	s.trace("reattach list", false)
	s.final(0, 0)
}

func TestFleetR8_RetireReconciliation(t *testing.T) {
	s := newCapacityScript(t)
	view := s.apply(s.view(), fleet.CapacityLaunch)
	if view.Snapshot.Observation.Provider.Instances[0].HourlyUSD != nil ||
		!slices.Contains(view.Actions, fleet.CapacityReuse) {
		t.Fatal("unknown price treated as permission or denial")
	}
	view = s.apply(view, fleet.CapacityReuse)
	if !view.Snapshot.PlacementOpen || s.opened != 1 || s.owners.Closed || len(s.history.Occupancy.Uses) != 0 {
		t.Fatal("reuse must open eligibility only")
	}
	s.trace("list list reserve-launch guard list launch-spot receipt clear list list", false)
	s.history.Occupancy.Complete = false
	if _, err := s.control.View(
		t.Context(),
		CapacityCheck{Slot: s.pin.Slot},
	); !errors.Is(err, fleet.ErrCapacityUnavailable) ||
		!s.owners.Closed {
		t.Fatal("incomplete journal left eligibility open")
	}
	s.history.Occupancy.Complete = true
	view = s.view()
	if view.Snapshot.PlacementOpen || !s.owners.Closed {
		t.Fatal("refresh reopened without Warden")
	}
	view = s.apply(view, fleet.CapacityReuse)
	s.trace("list list", false)
	s.owners.Occupancy.Uses = []fleet.CapacityUse{{Target: s.box, GrantID: "existing"}}
	view = s.apply(view, fleet.CapacityRetire)
	if view.Fault == "" || !s.owners.Closed {
		t.Fatal("racing grant ignored")
	}
	view = s.apply(view, fleet.CapacityDrain)
	if !view.Snapshot.Draining || !s.owners.Closed || len(s.owners.Occupancy.Uses) != 1 {
		t.Fatal("drain canceled work or left placement open")
	}
	s.owners.Occupancy.Uses = nil
	for _, use := range []fleet.CapacityUse{
		{Target: s.box, Released: true, HolderResolved: true, AttemptID: "live", Collection: fleet.CollectionComplete},
		{Target: s.box, Released: true, HolderID: "held", Collection: fleet.CollectionComplete},
		{Target: s.box, Released: true, HolderResolved: true, ResultID: "uncollected", Collection: fleet.CollectionPending},
	} {
		s.history.Occupancy.Uses = []fleet.CapacityUse{use}
		view = s.apply(view, fleet.CapacityRetire)
		if view.Fault == "" || slices.Contains(view.Actions, fleet.CapacityRetire) {
			t.Fatal("busy retire accepted")
		}
	}
	s.history.Occupancy.Uses = nil
	s.change = func(obs *fleet.CapacityObservation) { obs.Target.ProviderID = "changed" }
	if slices.Contains(s.view().Actions, fleet.CapacityRetire) {
		t.Fatal("retire by reused name")
	}
	s.change = nil
	s.trace("list list list list list list", false)
	view = s.view()
	retire := s.rule(view, fleet.CapacityRetire)
	s.delayRetire, s.timeout = true, true
	view = s.apply(view, fleet.CapacityRetire)
	if !view.Snapshot.Draining || !view.Snapshot.EffectUncertain {
		t.Fatal("timeout freed retire")
	}
	if _, err := s.control.Apply(t.Context(), retire); !errors.Is(err, fleet.ErrCapacityUnavailable) {
		t.Fatal("stale retire accepted")
	}
	s.hide = true
	view = s.resume()
	if slices.Contains(view.Actions, fleet.CapacityReplace) {
		t.Fatal("contradictory list freed retire")
	}
	s.trace("list list reserve-retire guard list retire list reclaim list", true)
	s.box = fleet.CapacityIdentity{}
	s.change = func(obs *fleet.CapacityObservation) { obs.CoveredOperation = obs.Target.LaunchID }
	s.view()
	s.trace("list", true)
	s.change = nil
	view = s.resume()
	if len(view.Snapshot.Fenced) != 1 || !sameCapacity(view.Snapshot.Fenced[0], retire.Target) ||
		view.Snapshot.Draining {
		t.Fatal("retired identity not fenced")
	}
	s.trace("reclaim list", false)
	s.final(1, 1)
}
