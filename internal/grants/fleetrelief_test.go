package grants

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/fleet"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

type reliefJournal struct {
	store.RulingJournal
	state   store.FleetRestore
	failure error
	commits []store.FleetCommit
}

func (j *reliefJournal) RestoreFleet(context.Context) (store.FleetRestore, error) {
	return j.state, nil
}

func (j *reliefJournal) CommitFleet(_ context.Context, tx store.FleetCommit) error {
	if j.failure != nil {
		return j.failure
	}
	if tx.ExpectedGeneration == nil || *tx.ExpectedGeneration != j.state.Generation {
		return fleet.ErrStaleRuling
	}
	j.commits = append(j.commits, tx)
	j.state.Generation++
	j.state.Holds = append(j.state.Holds, tx.Holds...)
	j.state.Pending = append(j.state.Pending, tx.Reasons...)
	j.state.Holds = slices.DeleteFunc(j.state.Holds, func(hold fleet.WardenHold) bool {
		return slices.Contains(tx.LiftIDs, hold.ID)
	})
	return nil
}

func TestFleetR6_HoldLifecycle(t *testing.T) {
	ctx := t.Context()
	now := time.Unix(120, 0).UTC()
	look := now.Add(time.Minute)
	machine := &fleetv1.FleetMachine{MachineId: "worker", Incarnation: "one"}
	member := fleet.Member{Host: "worker", Pool: "gpu", Name: "a"}
	target := fleet.RequestVersion{RequestID: "check", Revision: 2, Sequence: 3}
	operator := store.HoldRow{Host: member.Host, Member: member.Name, Since: now}
	journal := &reliefJournal{state: store.FleetRestore{
		OperatorHolds: []store.HoldRow{operator}, Queue: []store.FleetQueueEntry{{Version: target}},
		Holds: []fleet.WardenHold{{ID: "other", Scope: fleet.HoldScope{Project: "unrelated"}}},
	}}
	stops, wakes := 0, 0
	cfg := Config{Now: func() time.Time { return now }, Rulings: &RulingConfig{Journal: journal,
		Stop: func(context.Context, fleet.AttemptClaim) (fleet.StopOutcome, error) {
			stops++
			return fleet.StopOutcome{}, errors.New("hold dispatched a stop")
		},
		Notify: func(_ context.Context, lane fleet.Lane) {
			if lane != fleet.Distress || len(journal.commits) != wakes+1 {
				t.Fatalf("notification %s before durable commit %d", lane, wakes+1)
			}
			wakes++
		},
	}}
	broker := NewBroker(cfg)
	apply := func(id string, action fleet.Action) error {
		return broker.CommitFleetRelief(ctx, store.FleetCommit{Decision: &store.FleetDecision{
			ID:      id,
			Decided: now,
			Batch: fleet.Batch{Snapshot: fleet.SnapshotRef{ID: id, Generation: journal.state.Generation},
				Actions: []fleet.Action{action}},
		}}, nil)
	}
	hold := fleet.Action{Kind: fleet.Hold, HoldID: "pressure", Reason: "GPU crowding", NextLook: &look,
		Scope: &fleet.HoldScope{Machine: machine, DeviceID: "gpu-1", Resource: "renderer"}}
	journal.failure = errors.New("write rejected")
	if err := apply("failed", hold); !errors.Is(err, journal.failure) || wakes != 0 || len(journal.state.Holds) != 1 {
		t.Fatalf("failed hold leaked: err=%v wakes=%d holds=%v", err, wakes, journal.state.Holds)
	}
	journal.failure = nil
	bad := hold
	bad.NextLook = &now
	if err := apply("bad", bad); !errors.Is(err, fleet.ErrStaleRuling) {
		t.Fatalf("past look accepted: %v", err)
	}
	if err := apply("place", hold); err != nil {
		t.Fatal(err)
	}
	broker.Close()
	broker = NewBroker(cfg)
	defer broker.Close()
	restored, err := journal.RestoreFleet(ctx)
	if err != nil || len(restored.Pending) != 1 || len(restored.Holds) != 2 || stops != 0 || wakes != 1 {
		t.Fatalf("restore: %v %+v stops=%d wakes=%d", err, restored, stops, wakes)
	}
	placed := restored.Holds[1]
	if placed.Reason != hold.Reason || placed.DecisionID != "place" || placed.LookID != restored.Pending[0].ID ||
		!look.Equal(restored.Pending[0].Due) {
		t.Fatalf("lost hold explanation or look: %+v %+v", placed, restored.Pending)
	}
	t.Logf(
		"persistence failure: 0 wakes, 0 effects; restored scoped hold=%s reason=%q next look=%s stops=%d",
		placed.ID,
		placed.Reason,
		look,
		stops,
	)
	selection := FleetSelection{
		Target:    target,
		Project:   "game",
		Hard:      fleet.Check{Satisfied: true},
		Resources: []string{"renderer"},
		Placement: fleet.Placement{Destination: machine, DeviceIDs: []string{"gpu-1"}},
	}
	checkReliefException(t, restored, selection, member)
	lift := fleet.Action{Kind: fleet.Lift, HoldID: member.Name, Reason: "pressure eased"}
	if err := apply("operator", lift); !errors.Is(err, fleet.ErrStaleRuling) {
		t.Fatalf("lift accepted operator hold: %v", err)
	}
	lift.HoldID = placed.ID
	if err := apply("lift", lift); err != nil {
		t.Fatal(err)
	}
	state := journal.state
	if len(state.Holds) != 1 || state.Holds[0].ID != "other" ||
		!slices.Equal(state.OperatorHolds, []store.HoldRow{operator}) ||
		selection.CheckHolds(state, nil) != nil || len(state.Pending) != 2 ||
		!state.Pending[1].Due.Equal(now) ||
		wakes != 2 ||
		stops != 0 {
		t.Fatalf("incorrect lift state=%+v wakes=%d stops=%d", state, wakes, stops)
	}
	for _, commit := range journal.commits {
		if len(commit.Reserve)+len(commit.Release)+len(commit.Claims) != 0 {
			t.Fatalf("hold/lift changed running work: %+v", commit)
		}
	}
	t.Logf(
		"lift=%s reconsideration due=%s auto-grants=0 stops=%d operator=%s and other Warden hold=%s retained",
		lift.HoldID,
		state.Pending[1].Due,
		stops,
		state.OperatorHolds[0].Member,
		state.Holds[0].ID,
	)
}

func checkReliefException(t *testing.T, state store.FleetRestore, selection FleetSelection, member fleet.Member) {
	t.Helper()
	target := selection.Target
	exception := []fleet.Action{{Kind: fleet.Exception, HoldID: "pressure", Reason: "allow check", Target: &target}}
	if selection.CheckHolds(state, nil) == nil || selection.CheckHolds(state, exception) != nil {
		t.Fatal("restored hold must block except for named request")
	}
	other := selection
	other.Target.Revision++
	if other.CheckHolds(state, exception) == nil {
		t.Fatal("exception leaked to another revision")
	}
	other.Target.RequestID = "build"
	other.Target.Revision = target.Revision
	if other.CheckHolds(state, exception) == nil {
		t.Fatal("exception leaked to another request")
	}
	other.Placement.DeviceIDs = []string{"gpu-2"}
	if err := other.CheckHolds(state, nil); err != nil {
		t.Fatalf("unrelated device held: %v", err)
	}
	journal := &reliefJournal{state: state}
	broker := NewBroker(Config{Rulings: &RulingConfig{Journal: journal}})
	defer broker.Close()
	admit := fleet.Action{Kind: fleet.Admit, Target: &target, Placement: &selection.Placement, Reason: "fits"}
	tx := store.FleetCommit{Reserve: []store.GrantRow{{ID: "explicit"}}, Decision: &store.FleetDecision{
		ID: "admit", Decided: time.Unix(121, 0), Batch: fleet.Batch{
			Snapshot: fleet.SnapshotRef{
				ID:         "held",
				Generation: state.Generation,
			},
			Actions: []fleet.Action{exception[0], admit},
		},
	}}
	selection.Hard.Satisfied = false
	if err := broker.CommitFleetRelief(t.Context(), tx, nil, selection); !errors.Is(err, fleet.ErrStaleRuling) {
		t.Fatalf("exception waived hard check: %v", err)
	}
	selection.Hard.Satisfied = true
	selection.Placement.Members = []fleet.Member{member}
	if err := broker.CommitFleetRelief(t.Context(), tx, nil, selection); !errors.Is(err, fleet.ErrStaleRuling) {
		t.Fatalf("exception waived operator hold: %v", err)
	}
	selection.Placement.Members = nil
	if err := broker.CommitFleetRelief(t.Context(), tx, nil, selection); err != nil || len(journal.commits) != 1 ||
		len(journal.commits[0].Reserve) != 1 || len(journal.state.Holds) != 2 {
		t.Fatalf("exception did not commit only the named reservation: %v %+v", err, journal.commits)
	}
	t.Logf(
		"exception=%s/%s allowed, wrong revision/request refused, hard conflict refused, operator conflict refused, unrelated device clear",
		exception[0].HoldID,
		target.RequestID,
	)
}
