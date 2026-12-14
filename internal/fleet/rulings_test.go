package fleet_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleet"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/store"
)

func TestFleetRulings_Contracts(t *testing.T) {
	ctx := t.Context()
	plain := grants.NewBroker(grants.Config{})
	t.Cleanup(plain.Close)
	journal := new(store.Store)
	broker := grants.NewBroker(grants.Config{Rulings: &grants.RulingConfig{Journal: journal}})
	t.Cleanup(broker.Close)
	if enginehost.FleetRuled(plain) || !enginehost.FleetRuled(broker) {
		t.Fatal("disabled and configured-but-unavailable broker were not distinguished")
	}
	unavailable := func(err error) {
		t.Helper()
		if !errors.Is(err, fleet.ErrRulingsUnavailable) {
			t.Fatalf("expected unavailable ruling port, got %v", err)
		}
	}
	when := time.Unix(100, 0).UTC()
	diagnostic := &fleet.DiagnosticIntake{RequestID: "broken", Arrived: when,
		Findings: []fleet.Diagnostic{{Code: "missing-profile"}}}
	for _, req := range []grants.Request{
		{}, {GrantID: "reattach"}, {Fleet: &grants.Occurrence{Diagnostic: diagnostic}},
		{Fleet: &grants.Occurrence{Binding: &fleet.Binding{RequestID: "bound", Arrived: when}}},
	} {
		unavailable(broker.Acquire(ctx, req, func(ev grants.Event) error {
			t.Fatalf("unavailable broker emitted event: %+v", ev)
			return nil
		}))
	}
	unavailable(broker.Restore(ctx))
	unavailable(journal.CommitFleet(ctx, store.FleetCommit{Intakes: []fleet.Intake{{Diagnostic: diagnostic}}}))
	_, err := journal.RestoreFleet(ctx)
	unavailable(err)
	_, err = journal.ReadFleetSnapshot(ctx, "board")
	unavailable(err)
	_, err = broker.Snapshot(ctx, 1)
	unavailable(err)
	_, err = broker.FleetPage(ctx, fleet.PageRequest{})
	unavailable(err)
	effects, err := broker.Apply(ctx, fleet.Batch{Actions: []fleet.Action{{Kind: fleet.Admit}}})
	unavailable(err)
	if len(effects.Uses) != 0 {
		t.Fatalf("uncommitted grants: %v", effects)
	}
	unavailable(broker.BeforeStart(ctx, fleet.Use{}))
	unavailable(broker.Cancel(ctx, fleet.RequestVersion{}, "stop"))
	unavailable(broker.Raise(ctx, fleet.Reason{}))
	unavailable(broker.Observe(ctx, fleet.Signal{}))
	_, err = broker.Pending(ctx)
	unavailable(err)
	var controls fleet.Watchdog = broker
	_, err = controls.CurrentAttempt(ctx, "g")
	unavailable(err)
	unavailable(controls.Handoff(ctx, fleet.Handoff{}))
	warden := enginehost.NewFleetWarden(enginehost.FleetWardenConfig{
		Rulings: &enginehost.FleetRulingConfig{Queue: broker, Incidents: broker},
	})
	t.Cleanup(warden.Close)
	batch, err := warden.JudgeFleet(ctx, fleet.BoardPage{})
	unavailable(err)
	if len(batch.Actions) != 0 {
		t.Fatal("missing judge returned actions")
	}
	t.Log(
		"fail-closed defaults: unselected distinct from unavailable, no events, actions, grants, starts or successful empty restore",
	)
	t.Run("snapshot and batch round trip", func(t *testing.T) { checkRulingRoundTrip(t, broker, when) })
	t.Run("exact pre-start check", checkRulingStart)
}

func checkRulingRoundTrip(t *testing.T, broker *grants.Broker, when time.Time) {
	t.Helper()
	machine := &fleetv1.FleetMachine{MachineId: "worker", Incarnation: "boot"}
	version := fleet.RequestVersion{RequestID: "q", Revision: 3, Sequence: 7}
	ref := fleet.SnapshotRef{ID: "board", Generation: 9, FactsVersion: "policy-A"}
	placement := fleet.Placement{Destination: machine, HolderID: "holder", RouteID: "path",
		DeviceIDs: []string{"gpu"}, Members: []fleet.Member{{Host: "worker", Pool: "build", Name: "one"}}}
	attempt := fleet.AttemptFence{RequestID: "other", AttemptID: "try", GrantID: "g", LeaseID: "l",
		HolderID: "prior", Machine: machine}
	later := when.Add(time.Minute)
	zero := int64(0)
	board := fleet.BoardPage{
		Snapshot: ref,
		AsOf:     when,
		Next:     "page-2",
		Totals:   fleet.BoardCounts{Waiting: 2, Running: 1},
		Waiting: []fleet.WaitingRequest{{Version: version, Age: time.Minute, DecisionLatency: time.Second,
			Minimum: fleet.Dimensions{GPUCount: &zero}, Eligible: []fleet.EligiblePlacement{{Placement: placement}}}},
		Running: []fleet.RunningAttempt{{Use: fleet.Use{Attempt: attempt}}},
		Reasons: []fleet.Reason{{ID: "wake", Lane: fleet.Distress, Due: later, Handoff: &fleet.Handoff{
			RulingID: "watch", NextLook: later, Process: fleet.ProcessEvidence{Attempt: attempt, Progress: "advancing"},
		}}},
		Signals: []fleet.Signal{{Destination: machine, BootID: "boot", Observed: when, Missing: []string{"io"},
			Successful: []fleet.PassingWindow{{Runs: 2, Confidence: "sparse"}}}},
	}
	proposal := fleet.Batch{Snapshot: ref, Ack: []string{"wake"}, Actions: []fleet.Action{
		{Kind: fleet.Hold, Scope: &fleet.HoldScope{Machine: machine}, HoldID: "h", Reason: "crowded", NextLook: &later},
		{Kind: fleet.Shed, HoldID: "h", Victim: &attempt, Reason: "relief"},
		{Kind: fleet.Exception, Target: &version, HoldID: "h", Reason: "small"},
		{Kind: fleet.Admit, Target: &version, Placement: &placement, Reason: "fits"},
	}}
	var read fleet.BoardPage
	data, err := json.Marshal(board)
	if err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(data, &read); err != nil || !reflect.DeepEqual(read, board) {
		t.Fatalf("snapshot round trip lost identity or presence: %v %s", err, data)
	}
	var reply fleet.Batch
	data, err = json.Marshal(proposal)
	if err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(data, &reply); err != nil || !reflect.DeepEqual(reply, proposal) {
		t.Fatalf("ordered return lost target, scope or placement: %v %s", err, data)
	}
	var judgeErr error
	judge := func(_ context.Context, got fleet.BoardPage, pages fleet.PageReader) (fleet.Batch, error) {
		if !reflect.DeepEqual(got, board) || pages != broker {
			t.Fatal("judge did not receive the bound board and its detail reader")
		}
		return reply, judgeErr
	}
	warden := enginehost.NewFleetWarden(enginehost.FleetWardenConfig{
		Rulings: &enginehost.FleetRulingConfig{Queue: broker, Incidents: broker, Judge: judge},
	})
	t.Cleanup(warden.Close)
	got, err := warden.JudgeFleet(t.Context(), read)
	if err != nil || !reflect.DeepEqual(got, proposal) {
		t.Fatalf("recording judge: %+v %v", got, err)
	}
	reply.Snapshot.Generation++
	got, err = warden.JudgeFleet(t.Context(), read)
	if !errors.Is(err, fleet.ErrStaleRuling) || len(got.Actions) != 0 {
		t.Fatalf("accepted stale generation: %+v %v", got, err)
	}
	reply = proposal
	judgeErr = errors.New("judge offline")
	got, err = warden.JudgeFleet(t.Context(), read)
	if !errors.Is(err, judgeErr) || len(got.Actions) != 0 {
		t.Fatalf("accepted partial judge return: %+v %v", got, err)
	}
	t.Log(
		"snapshot and ordered batch round trip: measured zero distinct from missing, stale and failed proposals discarded",
	)
}

func checkRulingStart(t *testing.T) {
	ctx := t.Context()
	var r grants.Reservation
	if !errors.Is(r.BeforeStart(ctx), fleet.ErrRulingsUnavailable) {
		t.Fatal("missing pre-start check authorized use")
	}
	r.Use = fleet.Use{DecisionID: "d", Attempt: fleet.AttemptFence{AttemptID: "a"},
		Placement: fleet.Placement{RouteID: "chosen", DeviceIDs: []string{"one"}}}
	calls := 0
	r.Check = func(_ context.Context, use fleet.Use) error {
		calls++
		if !reflect.DeepEqual(use, r.Use) {
			t.Fatalf("pre-start received a different reservation: %+v", use)
		}
		return fleet.ErrStaleRuling
	}
	if !errors.Is(r.BeforeStart(ctx), fleet.ErrStaleRuling) {
		t.Fatal("changed facts were ignored")
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if !errors.Is(r.BeforeStart(cancelled), context.Canceled) {
		t.Fatal("cancelled start reached check")
	}
	r.Reattached = true
	if !errors.Is(r.BeforeStart(ctx), fleet.ErrRulingsUnavailable) || calls != 1 {
		t.Fatalf("reclaim attempted a new start; checks=%d", calls)
	}
}
