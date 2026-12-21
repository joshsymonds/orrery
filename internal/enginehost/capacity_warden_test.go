package enginehost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/fleet"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/grants"
)

// The control outlives the Warden. Only View mints boards and only Apply
// changes the durable ruling. Tests edit it between drives or while the model
// has the turn, before handing the return back through the step subscription.
type rulingControl struct {
	now       time.Time
	head      fleet.CapacitySnapshot
	offer     fleet.CapacityAction
	checks    []CapacityCheck
	applied   []fleet.CapacityRuling
	refused   []fleet.CapacityRuling
	failRead  bool
	ambiguous bool
	trace     []string
}

func newRulingControl() *rulingControl {
	budget, rate := 117.0, 0.62
	return &rulingControl{now: wardenTestTime(), head: fleet.CapacitySnapshot{
		Slot: "one", Revision: 31, Class: "spot", Launcher: "private",
		Target: fleet.CapacityIdentity{Generation: 7, LaunchID: "op-7", ProviderID: "box-1", Name: "gate-1",
			Machine: &fleetv1.FleetMachine{MachineId: "metal", Incarnation: "boot-7"}},
		Wakes: []fleet.CapacityWake{{WakeID: "wake-1", Reason: "interrupted after loss"}},
		Uses: []fleet.CapacityUse{{RequestID: "lost", AttemptID: "attempt-3", ResultID: "interrupted",
			Collection: fleet.CollectionPending, EffectUncertain: true}},
		Observation: &fleet.CapacityObservation{Presence: fleet.CapacityPresent, OwnershipVerified: true,
			Permission: fleet.CapacityAuthorized, DenialReason: "RAW-PROVIDER",
			Provider: fleet.Provider{BudgetRemaining: &budget,
				Instances: []fleet.Instance{{ID: "box-1", Spot: true, HourlyUSD: &rate}}}},
	}}
}

func (c *rulingControl) Resume(context.Context) ([]CapacityView, error) {
	if c.failRead {
		c.trace = append(c.trace, "restore-failed")
		return nil, errors.New("RAW-PROVIDER")
	}
	c.trace = append(c.trace, "resume")
	older := c.head
	older.Revision--
	older.NextLook = &fleet.CapacityLook{LookID: "obsolete", Due: c.now.Add(-time.Hour)}
	return []CapacityView{{Snapshot: c.head}, {Snapshot: older}}, nil
}

func (c *rulingControl) View(_ context.Context, check CapacityCheck) (CapacityView, error) {
	c.checks = append(c.checks, check)
	c.trace = append(c.trace, "sample:"+check.LookID)
	if c.failRead {
		return CapacityView{Fault: "journal offline"}, errors.New("RAW-PROVIDER")
	}
	c.head.BoardGeneration++
	c.head.BoardID = fmt.Sprintf("b%d", c.head.BoardGeneration)
	board := fleet.CapacityBoard{Slot: c.head.Slot, Revision: c.head.Revision,
		BoardID: c.head.BoardID, Generation: c.head.BoardGeneration}
	v := CapacityView{Board: board, Snapshot: c.head, Receipts: []string{"receipt-7"},
		Actions: []fleet.CapacityAction{fleet.CapacityWait, c.offer, "unknown-action"}}
	if c.ambiguous {
		v.Fault = "lost acknowledgement"
	}
	return v, nil
}

func (c *rulingControl) Apply(_ context.Context, r fleet.CapacityRuling) (CapacityView, error) {
	if r.Board.Slot != c.head.Slot || r.Board.BoardID != c.head.BoardID || r.Board.Revision != c.head.Revision ||
		r.Board.Generation != c.head.BoardGeneration || r.Target.Machine.GetIncarnation() != c.head.Target.Machine.GetIncarnation() {
		c.refused = append(c.refused, r)
		return CapacityView{Snapshot: c.head, Fault: "incarnation changed"}, errors.New("superseded")
	}
	c.applied = append(c.applied, r)
	c.head.Revision++
	c.head.Action, c.head.RulingID, c.head.NextLook, c.head.Reason = r.Action, r.RulingID, r.NextLook, r.Reason
	c.head.Wakes = nil
	c.trace = append(
		c.trace,
		fmt.Sprintf("%s:%s@%s", r.Action, r.NextLook.LookID, r.NextLook.Due.Format(time.TimeOnly)),
	)
	if c.ambiguous {
		return CapacityView{Snapshot: c.head, Fault: "still ambiguous"}, errors.New("RAW-PROVIDER")
	}
	return CapacityView{Snapshot: c.head}, nil
}

func capacityFixture(t *testing.T, c *rulingControl) *fleetWardenTest {
	t.Helper()
	f := newFleetWardenTest(t, "")
	board := fleetPromptBoard()
	board.First[0].Repository = "/repo"
	board.First[0].Command = []string{"SECRET-COMMAND"}
	board.Classes[0].ListErr = "RAW-PROVIDER"
	board.First[0].Admit = grants.AdmitRuling{Maker: "owner", Reason: "priority investigation"}
	cfg := &f.warden.cfg
	cfg.Capacity, cfg.CapacitySlot = c, c.head.Slot
	cfg.Broker = guidanceFleetBroker{board: board}
	cfg.Now = func() time.Time { return c.now }
	return f
}

func managedReturn(choice string, delay int, fields string) string {
	return fmt.Sprintf(
		`{"status":"done","choice":%q,"reason":"review pressure","nextLook":%d%s}`,
		choice,
		delay,
		fields,
	)
}

func checkCapacityEnvelope(t *testing.T, start StepStart) {
	t.Helper()
	if err := checkStepSchema(start.Schema); err != nil {
		t.Fatal(err)
	}
	if !start.ReadOnly || !start.Unjudged || start.Role != fleetWardenStepRole || start.Guidance == nil ||
		len(start.Guidance.Repositories) != 1 || start.Guidance.Repositories[0].Repository != "/repo" {
		t.Fatalf("lost step envelope or guidance: %+v", start)
	}
	wantPromptHolds(t, start.Prompt,
		"2026-12-12): “The work should always go to warden: warden should rule whether something is in or out.”",
		"owner responsiveness", "priority investigation", "r9", "1m30s", "pending: "+string(grants.WaitCores),
		"runs 1", "board b1 generation 1 revision 31", "boot-7", "op-7", "box-1", "receipt-7",
		"attempt-3", "interrupted after loss", "effect uncertain=true", "collection=\"pending\"",
		"budget remaining USD 117", "hourly USD 0.62", "actual USD unknown", "- reuse:", "- report:")
	for _, forbidden := range []string{"SECRET-COMMAND", "RAW-PROVIDER", "unknown-action", "- launch:", "most room"} {
		if strings.Contains(start.Prompt, forbidden) || strings.Contains(start.Schema, forbidden) {
			t.Fatalf("unexpected %q in managed envelope", forbidden)
		}
	}
	for _, invalid := range []string{
		managedReturn("launch", 17, ""), managedReturn("retire", 17, ""), managedReturn("unknown-action", 17, ""),
		managedReturn("reuse", 0, ""), managedReturn("reuse", 1, `,"instance":"other"`),
		managedReturn("tell", 17, ""), managedReturn("report", 17, `,"cause":"missing words"`),
		managedReturn("reuse", 1, `,"tell":"ignored"`), managedReturn("reuse", 1, `,"tell":""`),
		managedReturn("tell", 1, `,"cause":"quota","tell":"blocked","cleared":true`),
		strings.Replace(managedReturn("wait", 17, ""), "done", "blocked", 1),
		strings.Replace(managedReturn("reuse", 17, ""), "review pressure", " ", 1),
	} {
		if len(start.ReturnCheck(t.Context(), json.RawMessage(invalid))) == 0 {
			t.Fatalf("accepted invalid ruling: %s", invalid)
		}
	}
}

func TestFleetR8_WardenChoices(t *testing.T) {
	c := newRulingControl()
	f := capacityFixture(t, c)
	choices := []string{"reuse", "drain", "reconcile", "replace", "retire", "launch", "wait", "tell", "report"}
	actions := make([]string, 0, len(choices))
	for i, choice := range choices {
		c.offer = fleet.CapacityAction(choice)
		fields := ""
		if choice == "tell" || choice == "report" {
			c.offer = fleet.CapacityWait
			fields = `,"cause":"quota","tell":"limit unchanged"`
			if choice == "report" {
				fields += `,"cleared":true`
			}
		}
		f.warden.Wake(
			t.Context(),
			grants.FleetWake{Reasons: []grants.FleetWakeReason{grants.FleetWakeNoRoom}, Why: "RAW-PROVIDER"},
		)
		id := <-f.steps.starts
		start := f.steps.stepStarts()[i]
		if i == 0 {
			checkCapacityEnvelope(t, start)
		}
		value := managedReturn(choice, 17, fields)
		if err := validateReturn(start.Schema, json.RawMessage(value)); err != nil ||
			len(
				start.ReturnCheck(t.Context(), json.RawMessage(value)),
			) != 0 || !strings.Contains(start.Prompt, "- "+choice+":") {
			t.Fatalf("unusable %s: %v %s", value, err, start.Prompt)
		}
		f.steps.end(id, fleetHomeRow(value))
		f.warden.drives.Wait()
		if len(c.applied) != i+1 {
			t.Fatalf("%s not dispatched to capacity control: %v", choice, c.trace)
		}
		r := c.applied[i]
		if r.Action != c.offer || r.RulingID != id || r.Target.ProviderID != "box-1" || r.Target.LaunchID != "op-7" ||
			r.Target.Generation != 7 || r.NextLook.RulingID != id || r.NextLook.Reason != "review pressure" ||
			!r.NextLook.Due.Equal(
				c.now.Add(17*time.Second),
			) || !slices.Equal(r.RequestIDs, []string{"r9", "r10", "lost"}) {
			t.Fatalf("wrong ruling for %s: %+v", choice, r)
		}
		if (i == 0 && !slices.Equal(r.WakeIDs, []string{"wake-1"})) || (i > 0 && len(r.WakeIDs) != 0) {
			t.Fatalf("wrong pending wake set: %v", r.WakeIDs)
		}
		actions = append(actions, choice+"->"+string(r.Action))
	}
	if told := f.owner.told(); len(told) != 2 || !told[1].cleared || strings.Contains(told[0].text, "SECRET-COMMAND") ||
		len(f.fleetLedgerItems()) != 1 || len(f.launcher.eventLog()) != 0 {
		t.Fatalf("managed dispatch leaked or lost notices: %+v, launcher %v", told, f.launcher.eventLog())
	}
	// Change even the backing machine object after the step observes it.
	c.offer = fleet.CapacityRetire
	f.wake(grants.FleetWakeIdle)
	stale := <-f.steps.starts
	f.wake(grants.FleetWakeNoRoom)
	f.wake(grants.FleetWakeLost)
	c.head.Revision++
	c.head.Target.Machine.Incarnation = "boot-8"
	f.steps.end(stale, fleetHomeRow(managedReturn("retire", 3, `,"cleared":true`)))
	<-f.steps.starts
	if len(c.applied) != len(actions) || len(c.refused) != 1 ||
		c.refused[0].Target.Machine.GetIncarnation() != "boot-7" ||
		len(f.steps.stepStarts()) != len(actions)+2 ||
		len(c.checks) != len(actions)+2 {
		t.Fatalf("stale decision or coalescing failed: %+v %v", c.refused, c.trace)
	}
	wantPromptHolds(
		t,
		f.prompt(len(actions)+1),
		"superseded",
		"incarnation changed",
		"boot-8",
		"by no room, machine lost",
	)
	t.Logf(
		"checked schema, invalid returns, guidance, demand, loss, cost and dispatch: %v; stale %s refused, coalesced no room + loss",
		actions,
		stale,
	)
}

func capacityTimer(t *testing.T, f *fleetWardenTest, want time.Duration) chan time.Time {
	t.Helper()
	if got := <-f.timers.delays; got != want {
		t.Fatalf("timer delay %v want %v", got, want)
	}
	return <-f.timers.fires
}

func TestFleetR8_NextLookRestart(t *testing.T) {
	c := newRulingControl()
	f := capacityFixture(t, c)
	f.wake(grants.FleetWakeNoRoom)
	first := <-f.steps.starts
	f.steps.end(first, fleetHomeRow(managedReturn("wait", 17, "")))
	f.warden.drives.Wait()
	capacityTimer(t, f, 17*time.Second)
	initial := c.head.NextLook
	if initial == nil || initial.RulingID != first || initial.Reason != "review pressure" {
		t.Fatalf("missing durable reason/identity: %+v", initial)
	}
	f.warden.Close()
	c.now = c.now.Add(5 * time.Second)
	f.warden = NewFleetWarden(f.warden.cfg)
	t.Cleanup(f.warden.Close)
	if err := f.warden.Resume(t.Context()); err != nil {
		t.Fatal(err)
	}
	old := capacityTimer(t, f, 12*time.Second)
	// Another controller committed a later head. Firing the local look must
	// resample but not start a judgment or acknowledge the successor.
	c.now = initial.Due
	c.head.Revision++
	c.head.NextLook = &fleet.CapacityLook{
		LookID:   "other",
		RulingID: "remote",
		Reason:   "check again",
		Due:      c.now.Add(13 * time.Second),
	}
	old <- c.now
	capacityTimer(t, f, 13*time.Second)
	f.warden.drives.Wait()
	if len(f.steps.stepStarts()) != 1 || len(c.checks) != 2 || c.checks[1].LookID != initial.LookID {
		t.Fatalf("superseded timer judged: %v", c.trace)
	}
	f.warden.Close()
	c.now = c.head.NextLook.Due.Add(time.Second)
	c.head.Pending = &fleet.CapacityOperation{OperationID: "op-uncertain", Action: fleet.CapacityLaunch}
	c.head.EffectUncertain = true
	c.head.Observation = nil
	c.head.Wakes = []fleet.CapacityWake{{WakeID: "lost-reply", Reason: "dispatch unknown"}}
	c.ambiguous, c.offer = true, fleet.CapacityReconcile
	f.warden = NewFleetWarden(f.warden.cfg)
	t.Cleanup(f.warden.Close)
	if err := f.warden.Resume(t.Context()); err != nil {
		t.Fatal(err)
	}
	second := <-f.steps.starts
	wantPromptHolds(
		t,
		f.prompt(1),
		"op-uncertain",
		"dispatch unknown",
		"budget and costs unknown",
		"check again",
		"next look",
	)
	if len(c.checks) != 3 || c.checks[2].LookID != "other" {
		t.Fatalf("missed due not reconciled before judgment: %v", c.trace)
	}
	f.steps.end(second, fleetHomeRow(managedReturn("reconcile", 9, "")))
	f.warden.drives.Wait()
	recheck := capacityTimer(t, f, 9*time.Second)
	if len(c.applied) != 2 || !slices.Equal(c.applied[1].WakeIDs, []string{"lost-reply"}) ||
		c.head.NextLook.RulingID != second || !c.head.NextLook.Due.Equal(c.now.Add(9*time.Second)) {
		t.Fatalf("ambiguous ruling lost look or wake: %v", c.trace)
	}
	c.now, c.failRead = c.head.NextLook.Due, true
	c.head.Wakes = []fleet.CapacityWake{{WakeID: "still-pending", Reason: "receipt not confirmed"}}
	recheck <- c.now
	redelivery := capacityTimer(t, f, evidenceSubscribeRetry)
	f.warden.drives.Wait()
	if len(f.steps.stepStarts()) != 2 || len(c.applied) != 2 {
		t.Fatalf("judged or replayed on failed observation: %v", c.trace)
	}
	c.failRead = false
	c.now = c.now.Add(evidenceSubscribeRetry)
	redelivery <- c.now
	third := <-f.steps.starts
	wantPromptHolds(t, f.prompt(2), "still ambiguous", "journal offline", "receipt not confirmed")
	if strings.Contains(f.prompt(2), "RAW-PROVIDER") {
		t.Fatal("raw control error reached step")
	}
	f.steps.end(third, fleetHomeRow(managedReturn("wait", 23, "")))
	f.warden.drives.Wait()
	capacityTimer(t, f, 23*time.Second)
	if len(c.checks) != 5 || c.checks[3].LookID != c.applied[1].NextLook.LookID ||
		c.checks[4].LookID != c.checks[3].LookID ||
		len(c.applied) != 3 ||
		c.applied[2].Action != fleet.CapacityWait ||
		!slices.Equal(c.applied[2].WakeIDs, []string{"still-pending"}) {
		t.Fatalf("failed delivery lost wake or replayed: %v", c.trace)
	}
	f.warden.Close()
	c.now, c.failRead = c.head.NextLook.Due, true
	c.head.Wakes = []fleet.CapacityWake{{WakeID: "restore-wake", Reason: "unsettled collection"}}
	f.warden = NewFleetWarden(f.warden.cfg)
	t.Cleanup(f.warden.Close)
	if err := f.warden.Resume(t.Context()); !errors.Is(err, fleet.ErrCapacityUnavailable) {
		t.Fatalf("failed restore not visible: %v", err)
	}
	restore := capacityTimer(t, f, evidenceSubscribeRetry)
	c.failRead = false
	f.steps.refused[fleetTestController] = errors.New("step unavailable")
	c.now = c.now.Add(evidenceSubscribeRetry)
	restore <- c.now
	startAgain := capacityTimer(t, f, evidenceSubscribeRetry)
	f.warden.drives.Wait()
	if len(c.applied) != 3 || len(c.head.Wakes) != 1 || len(f.steps.stepStarts()) != 3 {
		t.Fatalf("restore or step failure consumed wake: %v", c.trace)
	}
	delete(f.steps.refused, fleetTestController)
	c.now = c.now.Add(evidenceSubscribeRetry)
	startAgain <- c.now
	<-f.steps.starts
	wantPromptHolds(t, f.prompt(3), "step unavailable", "unsettled collection", "next look")
	want := []string{"restore-failed", "resume", "sample:look-" + third, "sample:look-" + third}
	if !slices.Equal(c.trace[len(c.trace)-len(want):], want) {
		t.Fatalf("missing restore or repeated delivery: %v", c.trace)
	}
	t.Logf("checked due/wake order (restart +5s, superseded, missed, ambiguous, failed delivery, retry): %v", c.trace)
}
