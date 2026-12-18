package store

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/fleet"
)

func TestFleetR2_AtomicJournal(t *testing.T) {
	path := filepath.Join(t.TempDir(), "atomic.db")
	seedMigrated(t, path)
	history := activeJournal("gate")
	request := history.Request
	for _, record := range history.Records {
		record.RequestId = request.RequestId
	}
	now := request.Arrived.AsTime()
	version := fleet.RequestVersion{RequestID: request.RequestId, Revision: 1}
	t.Run("competing heads", func(t *testing.T) {
		ctx := t.Context()
		journal := openJournal(t, path)
		head := int64(0)
		reason := fleet.Reason{ID: "arrival", IncidentID: "gate", Lane: fleet.Arrival, Raised: now, Due: now}
		if err := journal.CommitFleet(
			ctx,
			FleetCommit{
				ExpectedGeneration: &head,
				Intakes:            []fleet.Intake{{Request: request}},
				Reasons:            []fleet.Reason{reason},
			},
		); err != nil {
			t.Fatal(err)
		}
		head++
		page := fleet.BoardPage{
			Snapshot: fleet.SnapshotRef{ID: "first", Generation: head},
			AsOf:     now,
			Waiting:  []fleet.WaitingRequest{{Version: version}},
			Reasons:  []fleet.Reason{reason},
		}
		if err := journal.CommitFleet(ctx, FleetCommit{Snapshot: &page}); err != nil {
			t.Fatal(err)
		}
		member := GrantMember{Host: "loom", Member: "cpu1", Pool: "build"}
		place := fleet.Placement{
			Destination: request.Origin,
			HolderID:    "worker",
			RouteID:     "local",
			DeviceIDs:   []string{"gpu-a"},
			Members:     []fleet.Member{{Host: "loom", Name: "cpu1", Pool: "build"}},
		}
		decision := FleetDecision{
			ID:      "decision",
			Decided: now.Add(time.Minute),
			Batch: fleet.Batch{
				Snapshot: page.Snapshot,
				Ack:      []string{reason.ID},
				Actions: []fleet.Action{
					{Kind: fleet.Admit, Target: &version, Placement: &place, Reason: "authorized"},
				},
			},
			Targets:     []FleetTarget{{Version: version, RulingID: "grant", Latency: time.Minute}},
			Allocations: map[string]fleet.Allocation{"lease": {CPU: 1.5}},
		}
		change := FleetCommit{
			ExpectedGeneration: &head,
			Decision:           &decision,
			Changes:            []FleetChange{{Expected: version, State: FleetReserved}},
			Appends:            []fleet.Append{{RequestID: request.RequestId, Records: history.Records}},
			Reserve:            []GrantRow{{ID: "g1", Granted: now, Members: []GrantMember{member, member}}},
		}
		if err := journal.CommitFleet(ctx, change); !errors.Is(err, fleet.ErrStaleRuling) {
			t.Fatalf("unselected extra member: %v", err)
		}
		place.Members = append(place.Members, place.Members[0])
		if err := journal.CommitFleet(ctx, change); !errors.Is(err, ErrMemberGranted) {
			t.Fatalf("late conflict %v", err)
		}
		state, err := journal.RestoreFleet(ctx)
		if err != nil || state.Generation != head || state.Queue[0].Version != version || len(state.Pending) != 1 ||
			len(state.Grants)+len(state.Decisions)+len(state.Histories[0].Records) != 0 {
			t.Fatalf("partial effect %+v %v", state, err)
		}
		t.Logf(
			"late member conflict rollback: grants=%d records=%d decisions=%d unacked=%d head=%d",
			len(state.Grants),
			len(state.Histories[0].Records),
			len(state.Decisions),
			len(state.Pending),
			state.Generation,
		)
		place.Members = place.Members[:1]
		change.Reserve[0].Members = []GrantMember{member}

		change.Changes[0].Expected.Sequence++
		if err = journal.CommitFleet(ctx, change); !errors.Is(err, fleet.ErrStaleRuling) {
			t.Fatalf("sequence: %v", err)
		}
		change.Changes[0].Expected = version
		checkOperatorFence(t, journal, change, page, member)
		results := make(chan error, 2)
		for range 2 {
			go func() { results <- journal.CommitFleet(ctx, change) }()
		}
		winners, stale := 0, 0
		for range 2 {
			switch err = <-results; {
			case err == nil:
				winners++
			case errors.Is(err, fleet.ErrStaleRuling):
				stale++
			default:
				t.Fatal(err)
			}
		}
		if winners != 1 || stale != 1 {
			t.Fatal(winners, stale)
		}
		t.Logf("competing heads: committed=%d stale=%d", winners, stale)
	})
	journal := openJournal(t, path)
	state, err := journal.RestoreFleet(t.Context())
	if err != nil || len(state.Histories) != 1 || len(state.Decisions) != 1 || len(state.Grants) != 1 ||
		len(state.Grants[0].Members) != 1 ||
		len(state.Pending) != 0 ||
		state.Decisions[0].Targets[0].Latency != time.Minute {
		t.Fatalf("restart: %+v %v", state, err)
	}
	checkJournalHistory(t, state.Histories[0], history)
	owner, lease := FleetOwner(state.Histories[0])
	if lease == nil || owner.GrantID != state.Grants[0].ID || owner.AttemptID != "running" {
		t.Fatal(owner)
	}
	t.Logf(
		"SQLite restart: requests=%d reservations=%d members=%d lease=%s attempts=%d latency=%v",
		len(state.Queue),
		len(state.Grants),
		len(state.Grants[0].Members),
		owner.LeaseID,
		len(state.Decisions[0].Allocations),
		state.Decisions[0].Targets[0].Latency,
	)
}

// Even a current generation and exact decision cannot grant an operator-held member.
func checkOperatorFence(t *testing.T, journal *Store, change FleetCommit, page fleet.BoardPage, member GrantMember) {
	t.Helper()
	ctx := t.Context()
	publish := func(id string, held int) {
		t.Helper()
		state, err := journal.RestoreFleet(ctx)
		if err != nil || state.Generation != *change.ExpectedGeneration+1 || len(state.OperatorHolds) != held {
			t.Fatal(state, err)
		}
		*change.ExpectedGeneration = state.Generation
		page.Snapshot.ID = id
		page.Snapshot.Generation = state.Generation
		page.OperatorHolds = nil
		for _, hold := range state.OperatorHolds {
			page.OperatorHolds = append(page.OperatorHolds, fleet.PoolHold{Host: hold.Host, Member: hold.Member})
		}
		if err = journal.CommitFleet(ctx, FleetCommit{Snapshot: &page}); err != nil {
			t.Fatal(err)
		}
		change.Decision.Batch.Snapshot = page.Snapshot
	}
	if err := journal.AddHold(ctx, HoldRow{Host: member.Host, Member: member.Member, Since: page.AsOf}); err != nil {
		t.Fatal(err)
	}
	publish("held", 1)
	if err := journal.CommitFleet(ctx, change); !errors.Is(err, fleet.ErrStaleRuling) {
		t.Fatalf("held member granted: %v", err)
	}
	if err := journal.EndHold(ctx, member.Host, member.Member); err != nil {
		t.Fatal(err)
	}
	publish("free", 0)
	t.Logf("operator hold blocked current ruling; free advanced generation to %d", *change.ExpectedGeneration)
}
