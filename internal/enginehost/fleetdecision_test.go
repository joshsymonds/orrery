package enginehost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/fleet"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/store"
)

// No Acquire or work runner. A lookup of the current head after restart would
// see a different generation; only the pinned reader returns the old board.
type decisionPort struct {
	fleet.RulingQueue
	fleet.Incidents
	first, rest fleet.BoardPage
	head        fleet.SnapshotRef
	submitted   []fleet.Batch
	committed   []fleet.Batch
	raised      []fleet.Reason
	applyErr    error
	changed     []fleet.Diagnostic
}

func (port *decisionPort) Snapshot(context.Context, int) (fleet.BoardPage, error) {
	page := port.first
	page.Snapshot = port.head
	return page, nil
}

func (port *decisionPort) FleetPage(_ context.Context, req fleet.PageRequest) (fleet.BoardPage, error) {
	if req.Snapshot != port.first.Snapshot {
		return fleet.BoardPage{}, fleet.ErrStaleRuling
	}
	switch req.Cursor {
	case "":
		return port.first, nil
	case "rest":
		return port.rest, nil
	default:
		return fleet.BoardPage{}, errors.New("unknown cursor")
	}
}

func (port *decisionPort) Apply(_ context.Context, batch fleet.Batch) (fleet.Effects, error) {
	port.submitted = append(port.submitted, batch)
	if port.applyErr != nil || len(port.changed) != 0 {
		return fleet.Effects{Changed: port.changed}, port.applyErr
	}
	port.committed = append(port.committed, batch)
	return fleet.Effects{DecisionID: "committed"}, nil
}

func (port *decisionPort) Pending(context.Context) ([]fleet.Reason, error) {
	return port.raised, nil
}

func (port *decisionPort) Raise(_ context.Context, reason fleet.Reason) error {
	port.raised = append(port.raised, reason)
	return nil
}

func newDecisionPort() *decisionPort {
	now := wardenTestTime()
	ref := fleet.SnapshotRef{ID: "fleet-7", FactsVersion: "inventory-A", Generation: 7}
	worker := &fleetv1.FleetMachine{MachineId: "smaller", Incarnation: "boot-2"}
	port := &decisionPort{head: ref}
	port.first = fleet.BoardPage{
		Snapshot: ref,
		AsOf:     now,
		Next:     "rest",
		Totals:   fleet.BoardCounts{Waiting: 8, Reasons: 2},
		Reasons:  []fleet.Reason{{ID: "arrival", Due: now}, {ID: "later", Due: now.Add(time.Hour)}},
	}
	port.rest = fleet.BoardPage{Snapshot: ref, AsOf: now, Totals: port.first.Totals}
	for i := range 8 {
		project := "east"
		page := &port.first
		if i >= 5 {
			page, project = &port.rest, "west"
		}
		id := fmt.Sprintf("work-%d", i)
		placement := fleet.Placement{Destination: worker, HolderID: "hold-" + id, RouteID: "path-2",
			DeviceIDs: []string{"gpu"}, Members: []fleet.Member{{Host: "smaller", Pool: "build", Name: id}}}
		page.Waiting = append(page.Waiting, fleet.WaitingRequest{
			Project: project, Age: time.Duration(i+1) * time.Minute, Kind: "check",
			Version:  fleet.RequestVersion{RequestID: id, Revision: 2, Sequence: 8},
			Eligible: []fleet.EligiblePlacement{{Placement: placement}},
		})
	}
	return port
}

type decisionSteps struct {
	*Steps
	subscribed chan string
}

func (steps decisionSteps) Subscribe(ctx context.Context, ids []string) (*StepSubscription, error) {
	sub, err := steps.Steps.Subscribe(ctx, ids)
	steps.subscribed <- ids[0]
	return sub, err
}

func startDecision(t *testing.T, port *decisionPort) (*guidanceFixture, *FleetWarden, *stepRun, StepSession) {
	t.Helper()
	fixture := newGuidanceFixture(t)
	fixture.steps.sessions = fleetSchemaSessions{fixture.sessions}
	steps := decisionSteps{Steps: fixture.steps, subscribed: make(chan string, 1)}
	home := guidanceRepo(t, map[string]string{guidancePath: "Respect interactive work."}, true)
	west := guidanceRepo(t, map[string]string{guidancePath: "Give west a fair look."}, true)
	warden := NewFleetWarden(FleetWardenConfig{
		Broker:     guidanceFleetBroker{board: grants.FleetBoard{}},
		Steps:      steps,
		Store:      fixture.store,
		Owner:      &wardenFakeOwner{at: wardenTestTime()},
		Controller: wardenTestController,
		Home:       func(context.Context) (string, error) { return home, nil },
		Getenv:     wardenTestGetenv(t),
		Now:        wardenTestTime,
		After:      func(time.Duration) <-chan time.Time { return make(chan time.Time) },
		Rulings: &FleetRulingConfig{Queue: port, Incidents: port, CanShed: true,
			Guidance: func(project string) (GuidanceSource, bool) {
				repo := home
				if project == "west" {
					repo = west
				}
				return GuidanceSource{Repository: repo, Host: wardenTestController}, true
			}},
	})
	t.Cleanup(warden.Close)
	warden.Notify(t.Context(), fleet.Arrival)
	id := <-steps.subscribed
	started := fixture.started(t, id)
	run, ok := started.Observer.(*stepRun)
	if !ok || !started.ReadOnly {
		t.Fatal("missing read-only fleet step")
	}
	return fixture, warden, run, started
}

func decisionTurn(t *testing.T, run *stepRun, answer fleetProposal) {
	t.Helper()
	data, err := json.Marshal(answer)
	if err != nil {
		t.Fatal(err)
	}
	run.Return(session.TurnEnded{StructuredOutput: data})
}

func selectedAdmit(i int) fleetSelection {
	return fleetSelection{Kind: fleet.Admit, Target: new(i), Placement: new(0), Reason: "pack compatible work"}
}

func decisionAdmit(wait fleet.WaitingRequest) fleet.Action {
	return fleet.Action{
		Kind:      fleet.Admit,
		Reason:    "pack compatible work",
		Target:    &wait.Version,
		Placement: &wait.Eligible[0].Placement,
	}
}

func TestFleetR2_WardenBatch(t *testing.T) {
	port := newDecisionPort()
	fixture, warden, run, started := startDecision(t, port)
	for _, want := range []string{"waiting: 8 (5 omitted)", "oldest waiting[7] age 8m0s", "Respect interactive work.",
		"Give west a fair look.", "The work should always go to warden", "Keeping prompts and context sizes small"} {
		if !strings.Contains(started.Prompt, want) {
			t.Fatalf("missing bounded prompt fact %q", want)
		}
	}
	if strings.Contains(started.Prompt, "work-7") {
		t.Fatal("omitted request leaked into preview")
	}
	page, err := port.FleetPage(t.Context(), fleet.PageRequest{Snapshot: port.head, Cursor: "rest"})
	pending, pendingErr := port.Pending(t.Context())
	if err != nil || pendingErr != nil || len(pending) != 0 || len(page.Waiting) != 3 || len(port.submitted) != 0 {
		t.Fatalf("control reads while judge blocked: %v %v", err, pendingErr)
	}
	t.Logf(
		"blocked model: independent control reads snapshot=%s next page=%d pending=%d grants=0",
		page.Snapshot.ID,
		len(page.Waiting),
		len(pending),
	)
	warden.Close()
	port.head.Generation++
	restarted := NewFleetWarden(warden.cfg)
	t.Cleanup(restarted.Close)
	check, err := restarted.ReadoptCheck(t.Context(), fixture.row(t, started.ID))
	if err != nil || check == nil {
		t.Fatalf("restore pinned checker: %v", err)
	}
	if err = restarted.Resume(t.Context()); err != nil {
		t.Fatal(err)
	}
	steps, ok := restarted.cfg.Steps.(decisionSteps)
	if !ok {
		t.Fatal("lost control step subscription")
	}
	if id := <-steps.subscribed; id != started.ID {
		t.Fatal("resumed another step")
	}
	answer := fleetProposal{Status: "done", Detail: &fleetDetail{Section: "waiting", Index: 7}}
	value, err := json.Marshal(answer)
	if err != nil {
		t.Fatal(err)
	}
	if lines := check(t.Context(), value); len(lines) != 1 || !strings.Contains(lines[0], "hold-work-7") {
		t.Fatal("restored detail unavailable")
	}
	decisionTurn(t, run, answer)
	answer.Detail = nil
	answer.Ack = []int{0}
	answer.Actions = []fleetSelection{selectedAdmit(7), selectedAdmit(0)}
	wantBatch := fleet.Batch{Snapshot: page.Snapshot, Ack: []string{"arrival"},
		Actions: []fleet.Action{decisionAdmit(page.Waiting[2]), decisionAdmit(port.first.Waiting[0])}}
	answer.Status = "failed"
	decisionTurn(t, run, answer)
	answer.Status = "done"
	answer.Actions[0].Target = new(8)
	decisionTurn(t, run, answer)
	answer.Actions[0].Target = new(7)
	decisionTurn(t, run, answer)
	<-run.ended
	restarted.drives.Wait()
	row := fixture.row(t, started.ID)
	for i, want := range []string{"hold-work-7", "status", "unknown waiting"} {
		name := stepLoopReturnName
		if i == 1 {
			name = stepLoopSchemaName
		}
		refusal := stepDoneCheck(t, stepDoneRoundChecks(row.Checks, i+1), name)
		if refusal.OK || !strings.Contains(refusal.Detail, want) {
			t.Fatalf("round %d missing %q", i+1, want)
		}
	}
	if !reflect.DeepEqual(port.committed, []fleet.Batch{wantBatch}) || len(port.submitted) != 1 {
		t.Fatalf("wrong packed batch: %+v", port.submitted)
	}
	if len(port.raised) != 1 || !port.raised[0].Due.After(wardenTestTime()) ||
		!strings.Contains(port.raised[0].Explanation, "pending") {
		t.Fatal("no recovery for omissions")
	}
	batch := port.committed[0]
	t.Logf(
		"resumed snapshot=%+v omitted waiting[7] detail retrieved; status and index refusals before Apply; ack=%v",
		batch.Snapshot,
		batch.Ack,
	)
	for index, action := range batch.Actions {
		t.Logf("batch order %d: %s target=%+v packing=%+v", index, action.Kind, *action.Target, *action.Placement)
	}
	t.Logf("6 omitted, no decisions invented; pending recovery due=%s", port.raised[0].Due)
	checkDecisionFailures(t)
	t.Run("due without model", checkDueRuling)
}

func checkDueRuling(t *testing.T) {
	port := newDecisionPort()
	now := wardenTestTime()
	cfg := FleetWardenConfig{
		Now:     func() time.Time { return now },
		Rulings: &FleetRulingConfig{Queue: port, Incidents: port},
	}
	offline := NewFleetWarden(cfg)
	offline.Notify(t.Context(), fleet.Arrival)
	offline.drives.Wait()
	offline.Close()
	if len(port.raised) != 1 || !port.raised[0].Due.After(now) ||
		!strings.Contains(port.raised[0].Explanation, "unavailable") {
		t.Fatal("uninstalled step port did not leave a due recovery")
	}
	now = port.raised[0].Due
	reopened := NewFleetWarden(cfg)
	t.Cleanup(reopened.Close)
	if err := reopened.Resume(t.Context()); err != nil {
		t.Fatal(err)
	}
	reopened.drives.Wait()
	if len(port.submitted) != 0 || len(port.raised) != 2 || !port.raised[1].Due.After(now) {
		t.Fatal("due recovery on reopen lost or granted work")
	}
	t.Logf(
		"no model installed: recovery delivered on restart at %s; still unavailable, next due=%s grants=0",
		now,
		port.raised[1].Due,
	)
}

func checkDecisionFailures(t *testing.T) {
	t.Helper()
	for _, tc := range []struct {
		name, why   string
		submissions int
	}{
		{"unavailable", "unavailable", 0}, {"missing", "invalid batch", 0}, {"stale", "stale", 0},
		{"refused", "refused", 1}, {"changed", "changed", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			port := newDecisionPort()
			judge := func(_ context.Context, page fleet.BoardPage, _ fleet.PageReader) (fleet.Batch, error) {
				batch := fleet.Batch{Snapshot: page.Snapshot, Actions: []fleet.Action{decisionAdmit(page.Waiting[0])}}
				switch tc.name {
				case "unavailable":
					return batch, errors.New("offline")
				case "missing":
					batch.Actions = nil
				case "stale":
					batch.Snapshot.FactsVersion = "other"
				case "refused":
					port.applyErr = fleet.ErrStaleRuling
				case "changed":
					port.changed = []fleet.Diagnostic{{Code: "missing total"}}
				}
				return batch, nil
			}
			warden := NewFleetWarden(
				FleetWardenConfig{
					Now:     wardenTestTime,
					Rulings: &FleetRulingConfig{Queue: port, Incidents: port, Judge: judge},
				},
			)
			warden.Notify(t.Context(), fleet.Arrival)
			warden.drives.Wait()
			warden.Close()
			if len(port.committed) != 0 || len(port.submitted) != tc.submissions || len(port.raised) != 1 {
				t.Fatalf(
					"submissions=%d grants=%d reasons=%d",
					len(port.submitted),
					len(port.committed),
					len(port.raised),
				)
			}
			reason := port.raised[0]
			if reason.ID == "" || !reason.Due.After(wardenTestTime()) || !strings.Contains(reason.Explanation, tc.why) {
				t.Fatalf("bad recovery: %+v", reason)
			}
			t.Logf(
				"%s judge/response: grants=0 submissions=%d recovery %s due=%s",
				tc.name,
				len(port.submitted),
				reason.Explanation,
				reason.Due,
			)
		})
	}
}

func TestFleetR6_WardenActions(t *testing.T) {
	port := newDecisionPort()
	first := port.first.Waiting
	victim := fleet.AttemptFence{
		RequestID: "busy",
		AttemptID: "try-1",
		GrantID:   "g",
		LeaseID:   "lease",
		HolderID:  "holder",
		Machine:   first[0].Eligible[0].Placement.Destination,
	}
	other := first[0].Eligible[0].Placement
	other.Destination = &fleetv1.FleetMachine{MachineId: "larger", Incarnation: "boot-4"}
	other.HolderID, other.Members = "other-holder", []fleet.Member{}
	first[0].Eligible = append(first[0].Eligible, fleet.EligiblePlacement{Placement: other})
	busy := fleet.RequestVersion{RequestID: victim.RequestID, Revision: 3, Sequence: 9}
	port.first.Running = []fleet.RunningAttempt{{Restartable: true, Use: fleet.Use{Attempt: victim, Version: busy}}}
	port.first.Reasons = append(port.first.Reasons,
		fleet.Reason{ID: "distress", Request: &busy, Due: wardenTestTime()},
		fleet.Reason{ID: "omitted", Request: &first[4].Version, Due: wardenTestTime()})
	port.first.Totals.Reasons = len(port.first.Reasons)
	port.first.Holds = []fleet.WardenHold{{ID: "prior", Scope: fleet.HoldScope{Fleet: true}}}
	port.first.Totals.Holds, port.first.Totals.Running = 1, 1
	fixture, warden, run, started := startDecision(t, port)
	due := wardenTestTime().Add(time.Minute)
	actions := []fleet.Action{
		{
			Kind:     fleet.Hold,
			HoldID:   "hold/fleet-7/0",
			Reason:   "relieve host",
			Scope:    &fleet.HoldScope{Machine: victim.Machine},
			NextLook: &due,
		},
		{Kind: fleet.Shed, HoldID: "hold/fleet-7/0", Reason: "verified restartable", Victim: &victim},
		{Kind: fleet.Exception, HoldID: "hold/fleet-7/0", Reason: "small", Target: &first[0].Version},
		decisionAdmit(first[0]),
		{Kind: fleet.Defer, Target: &first[1].Version, Reason: "crowded", NextLook: &due},
		{Kind: fleet.Decline, Target: &first[2].Version, Reason: "no route", Remedy: "restore reach"},
		{Kind: fleet.Lift, HoldID: "prior", Reason: "cleared"},
		{Kind: fleet.Look, Reason: "observe relief", NextLook: &due},
	}
	answer := fleetProposal{
		Status: "done",
		Ack:    []int{0},
		Capacity: json.RawMessage(
			`{"choice":"tell","cause":"spending","tell":"Budget decision","reason":"owner call","nextLook":60}`,
		),
		Actions: []fleetSelection{
			{Kind: fleet.Hold, Reason: "relieve host", Scope: &fleetScopeSelection{Refs: []int{1}}, NextLook: &due},
			{Kind: fleet.Shed, Hold: new(1), Reason: "verified restartable", Victim: new(0)},
			{Kind: fleet.Exception, Hold: new(1), Reason: "small", Target: new(0)},
			selectedAdmit(0),
			{Kind: fleet.Defer, Target: new(1), Reason: "crowded", NextLook: &due},
			{Kind: fleet.Decline, Target: new(2), Reason: "no route", Remedy: new("restore reach")},
			{Kind: fleet.Lift, Hold: new(0), Reason: "cleared"},
			{Kind: fleet.Look, Reason: "observe relief", NextLook: &due},
		},
	}
	now := wardenTestTime()
	type refusal struct {
		index  int
		why    string
		change func(*fleetSelection)
	}
	refusals := []refusal{
		{0, "scope", func(a *fleetSelection) { a.Scope = &fleetScopeSelection{} }},
		{1, "restartable", func(a *fleetSelection) { a.Victim = new(1) }},
		{2, "active", func(a *fleetSelection) { a.Hold = new(2) }},
		{3, "exact", func(a *fleetSelection) { a.Placement = new(2) }},
		{4, "already decided", func(a *fleetSelection) { a.Target = new(0) }},
		{5, "remedy", func(a *fleetSelection) { a.Remedy = new("") }},
		{6, ErrFleetEmptyReason.Error(), func(a *fleetSelection) { a.Reason = "" }},
		{7, ErrFleetNextLook.Error(), func(a *fleetSelection) { a.NextLook = &now }},
	}
	restored, err := warden.ReadoptCheck(t.Context(), fixture.row(t, started.ID))
	if err != nil {
		t.Fatal(err)
	}
	checkRestored := func(invalid fleetProposal, why string) {
		t.Helper()
		lines := restored(t.Context(), json.RawMessage(fleetJSON(invalid)))
		if len(lines) != 1 || !strings.Contains(lines[0], why) {
			t.Fatalf("expected restored refusal %q, got %v", why, lines)
		}
		t.Logf("refused on readoption: %s", lines[0])
	}
	for _, tc := range []refusal{
		{3, "exception scope", func(a *fleetSelection) { a.Placement = new(1) }},
		{0, "victim outside", func(a *fleetSelection) { a.Scope = &fleetScopeSelection{Refs: []int{4}} }},
		{3, "conflicts", func(a *fleetSelection) { a.Kind, a.Placement, a.Remedy = fleet.Decline, nil, new("change class") }},
	} {
		invalid := answer
		invalid.Actions = append([]fleetSelection(nil), answer.Actions...)
		tc.change(&invalid.Actions[tc.index])
		checkRestored(invalid, tc.why)
	}
	for _, tc := range refusals {
		invalid := answer
		invalid.Actions = append([]fleetSelection(nil), answer.Actions...)
		tc.change(&invalid.Actions[tc.index])
		decisionTurn(t, run, invalid)
	}
	answer.Ack = []int{1}
	decisionTurn(t, run, answer)
	answer.Ack = []int{3}
	checkRestored(answer, "unaddressed request")
	answer.Ack = []int{0, 2}
	decisionTurn(t, run, answer)
	<-run.ended
	warden.drives.Wait()
	row := fixture.row(t, started.ID)
	for i, tc := range refusals {
		check := stepDoneCheck(t, stepDoneRoundChecks(row.Checks, i+1), stepLoopReturnName)
		if check.OK || !strings.Contains(check.Detail, tc.why) {
			t.Fatalf("expected %q, got %s", tc.why, check.Detail)
		}
		t.Logf("refused %s: %s", actions[tc.index].Kind, check.Detail)
	}
	check := stepDoneCheck(t, stepDoneRoundChecks(row.Checks, len(refusals)+1), stepLoopReturnName)
	if check.OK || !strings.Contains(check.Detail, "not due") {
		t.Fatalf("expected future reason refusal, got %s", check.Detail)
	}
	t.Logf("refused ack: %s", check.Detail)
	want := fleet.Batch{Snapshot: port.head, Ack: []string{"arrival", "distress"}, Actions: actions}
	want.Actions = append(want.Actions, fleet.Action{Kind: fleet.Look, Reason: "owner call", NextLook: &due})
	if fleetJSON(port.committed) != fleetJSON([]fleet.Batch{want}) || len(port.submitted) != 1 ||
		len(port.raised) != 0 {
		t.Fatalf("wrong effects: %+v recovery=%+v", port.submitted, port.raised)
	}
	for index, action := range port.committed[0].Actions {
		t.Logf("applied order %d: %s", index, fleetJSON(action))
	}
	told, ok := warden.cfg.Owner.Told(t.Context(), warden.name())
	if !ok || told.Cause != "spending" {
		t.Fatal("authorized standing notice not delivered")
	}
	t.Logf("standing notice cause=%s; covered ack=%v; no side effects of invalid returns", told.Cause, want.Ack)
	t.Run("capacity boundaries", checkCapacityBoundary)
}

func checkCapacityBoundary(t *testing.T) {
	port := newDecisionPort()
	admit := decisionAdmit(port.first.Waiting[0])
	instance := admit.Placement.Destination.GetMachineId()
	board := grants.FleetBoard{
		Classes:  []grants.FleetBoardClass{{Name: "worker", Live: 1, Most: 1}},
		Machines: []grants.FleetBoardMachine{{Name: instance, Class: "worker"}},
	}
	fixture := newFleetWardenTest(t, "")
	cfg := fixture.warden.cfg
	cfg.Rulings = &FleetRulingConfig{Queue: port, Incidents: port, Capacity: true}
	cfg.Broker = guidanceFleetBroker{board: board}
	warden := NewFleetWarden(cfg)
	t.Cleanup(warden.Close)
	pin, capacity := warden.choicePin(board)
	pin.Ref = port.head
	view := &fleetView{BoardPage: port.first, pin: pin, capacity: capacity}
	answer := fleetProposal{Status: "done", Actions: []fleetSelection{selectedAdmit(0)},
		Capacity: json.RawMessage(`{"choice":"launch","class":0,"reason":"more room","nextLook":30}`)}
	if err := validateReturn(pin.schema(), json.RawMessage(fleetJSON(answer))); err == nil {
		t.Fatal("offered launch at class limit")
	}
	answer.Capacity = json.RawMessage(`{"choice":"retire","instance":0,"reason":"extra","nextLook":30}`)
	if _, err := warden.decodeDecision(
		view,
		json.RawMessage(fleetJSON(answer)),
	); err == nil ||
		!strings.Contains(err.Error(), "being retired") {
		t.Fatalf("expected retire/admit conflict: %v", err)
	}
	t.Logf("launch unavailable at class limit, refused retirement of admission target %s", instance)
}

func TestFleetDecisionReferences(t *testing.T) {
	port := newDecisionPort()
	f := NewFleetWarden(FleetWardenConfig{Now: wardenTestTime, Rulings: &FleetRulingConfig{Queue: port}})
	t.Cleanup(f.Close)
	view, err := f.fleetView(t.Context(), port.first)
	if err != nil {
		t.Fatal(err)
	}
	var start StepStart
	if err = f.rulingPrompt(&start, FleetWardenPromptInput{}, view); err != nil {
		t.Fatal(err)
	}
	const good = `{"status":"done","ack":[0],"actions":[{"kind":"admit","reason":"pack compatible work","target":7,"placement":0}]}`
	ret, err := f.decodeDecision(view, []byte(good))
	if err != nil {
		t.Fatal(err)
	}
	want := fleet.Batch{
		Snapshot: port.head,
		Ack:      []string{"arrival"},
		Actions:  []fleet.Action{decisionAdmit(port.rest.Waiting[2])},
	}
	if !reflect.DeepEqual(ret.Batch, want) {
		t.Fatalf("got %+v want %+v", ret.Batch, want)
	}
	for _, bad := range []string{
		strings.Replace(good, "7", "-1", 1),
		strings.Replace(good, "7", "8", 1),
		strings.Replace(good, "7", "7.0", 1),
		strings.Replace(good, ":[0]", ":[1]", 1),
		strings.Replace(good, ":[0]", ":[0,0]", 1),
		strings.Replace(good, `"placement":0`, `"placement":1`, 1),
		strings.Replace(good, `,"placement":0`, "", 1),
		strings.Replace(good, `"target":7`, `"target":7,"remedy":""`, 1),
		strings.Replace(good, `"target":7`, `"target":7,"victim":0`, 1),
		strings.Replace(good, `"target":7`, `"target":7,"target":0`, 1),
		fleetJSON(fleetAnswer{Status: "done", Batch: want}),
	} {
		if lines := start.ReturnCheck(t.Context(), []byte(bad)); len(lines) == 0 {
			t.Errorf("accepted %s", bad)
		}
	}
	view.pin.Ref.Generation++
	if _, err = f.decodeDecision(view, []byte(good)); !errors.Is(err, fleet.ErrStaleRuling) {
		t.Fatalf("replacement board: %v", err)
	}
	t.Logf("admit response bytes %d -> %d", len(fleetJSON(fleetAnswer{Status: "done", Batch: want})), len(good))
}

func TestFleetChoiceScope(t *testing.T) {
	check := fleetReturnCheck(grants.FleetBoard{})
	for _, extra := range []string{`"instance":""`, `"cause":"ignored"`, `"class":"worker"`, `"tell":""`} {
		if len(
			check(t.Context(), []byte(`{"status":"done","choice":"wait","reason":"quiet","nextLook":30,`+extra+`}`)),
		) == 0 {
			t.Error("fleet accepted", extra)
		}
	}
}

func TestFleetStoredDecision(t *testing.T) {
	port := newDecisionPort()
	f := NewFleetWarden(FleetWardenConfig{Now: wardenTestTime, Rulings: &FleetRulingConfig{Queue: port}})
	t.Cleanup(f.Close)
	// A prior step offered the snapshot and whole actions. Its own stored
	// schema, never a new offer, decides the shape.
	row := store.StepRow{
		Task:   fleetWardenTask,
		Role:   fleetWardenStepRole,
		Prompt: fleetHeader + fleetJSON(fleetPin{Ref: port.head}),
		Schema: `{"type":"object","required":["snapshot","actions","ack","status"],"additionalProperties":false,"properties":{"snapshot":{"type":"object"},"actions":{"type":"array","items":{"type":"object"}},"ack":{"type":"array","items":{"type":"string"}},"status":{"type":"string","enum":["done"]}}}`,
	}
	check, err := f.ReadoptCheck(t.Context(), row)
	if err != nil {
		t.Fatal(err)
	}
	answer := fleetAnswer{
		Status: "done",
		Batch: fleet.Batch{
			Snapshot: port.head,
			Actions:  []fleet.Action{decisionAdmit(port.first.Waiting[0])},
			Ack:      []string{"arrival"},
		},
	}
	if faults := check(t.Context(), []byte(fleetJSON(answer))); len(faults) != 0 {
		t.Fatal(faults)
	}
	answer.Snapshot.Generation++
	if len(check(t.Context(), []byte(fleetJSON(answer)))) == 0 {
		t.Fatal("accepted replacement snapshot")
	}
	answer.Snapshot = port.head
	route := *answer.Actions[0].Placement
	route.RouteID = "replacement"
	answer.Actions[0].Placement = &route
	if len(check(t.Context(), []byte(fleetJSON(answer)))) == 0 {
		t.Fatal("accepted replacement route")
	}
}

func TestFleetScopedFences(t *testing.T) {
	port := newDecisionPort()
	v := &fleetView{BoardPage: port.first}
	v.indexScopes()
	scope, err := v.resolveScope(fleetScopeSelection{Refs: []int{0, 2, 3}})
	place := v.Waiting[0].Eligible[0].Placement
	if err != nil || scope.RequestID != "work-0" || scope.Machine != place.Destination || scope.DeviceID != "gpu" ||
		scope.Member == nil ||
		*scope.Member != place.Members[0] {
		t.Fatalf("lost restriction %+v %v", scope, err)
	}
	for _, refs := range [][]int{{1, 2}, {3, 3}, {0, 0}, {-1}} {
		if _, err = v.resolveScope(fleetScopeSelection{Refs: refs}); err == nil {
			t.Errorf("accepted ambiguous scope %v", refs)
		}
	}
	victim := fleet.AttemptFence{
		RequestID: "busy",
		GrantID:   "g",
		AttemptID: "a",
		HolderID:  "h",
		Machine:   place.Destination,
		LeaseID:   "l",
	}
	v.Running = []fleet.RunningAttempt{{Restartable: true, Use: fleet.Use{Attempt: victim}}}
	if v.restartable(&victim) == nil {
		t.Fatal("missing attempt")
	}
	v.Running[0].EffectUncertain = true
	if v.restartable(&victim) != nil {
		t.Fatal("uncertain attempt")
	}
	v.Running[0].EffectUncertain = false
	victim.LeaseID = "replacement"
	if v.restartable(&victim) != nil {
		t.Fatal("stale lease")
	}
}
