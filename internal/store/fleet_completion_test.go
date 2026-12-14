package store

import (
	"errors"
	"path/filepath"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

func TestFleetR9_AtomicFinish(t *testing.T) {
	path := filepath.Join(t.TempDir(), "finish.db")
	t.Run("interruption at claim finish rolls back observations result release and queue", func(t *testing.T) {
		ctx := t.Context()
		db := openJournal(t, path)
		h := activeJournal("joined")
		id := h.Request.RequestId
		for _, record := range h.Records {
			record.RequestId = id
		}
		seedFinishOwner(t, db, h)
		owner, lease := FleetOwner(h)
		now := h.Request.Arrived.AsTime()
		state, err := db.RestoreFleet(ctx)
		if err != nil {
			t.Fatal(err)
		}
		claim := fleet.AttemptClaim{ID: "stop", Cause: "stop", Claimed: now, Attempt: owner}
		if err = db.CommitFleet(
			ctx,
			FleetCommit{ExpectedGeneration: &state.Generation, Claims: []fleet.AttemptClaim{claim}},
		); err != nil {
			t.Fatal(err)
		}
		state, err = db.RestoreFleet(ctx)
		if err != nil {
			t.Fatal(err)
		}
		released := proto.CloneOf(lease)
		released.RecordId, released.SupersedesRecordId = "released", owner.LeaseID
		released.GetLease().Released, released.GetLease().RulingId = true, "release"
		batch := fleet.Append{
			RequestID:        id,
			ExpectedSequence: state.Queue[0].Version.Sequence,
			Records: []*fv.FleetRecord{
				{
					RequestId: id,
					RecordId:  "sample",
					Body: &fv.FleetRecord_Readings{
						Readings: &fv.FleetReadings{AttemptId: owner.AttemptID, Machine: owner.Machine},
					},
				},
				{
					RequestId: id,
					RecordId:  "exit",
					Body: &fv.FleetRecord_Result{
						Result: &fv.FleetResult{
							AttemptId: owner.AttemptID,
							LeaseId:   owner.LeaseID,
							Machine:   owner.Machine,
							Outcome:   fv.FleetOutcome_FLEET_OUTCOME_INTERRUPTED,
						},
					},
				},
				{
					RequestId: id,
					RecordId:  "release",
					Body: &fv.FleetRecord_Ruling{
						Ruling: &fv.FleetRuling{
							BoardId:         "board",
							BoardGeneration: 4,
							Decision:        fv.FleetDecision_FLEET_DECISION_RELEASE,
						},
					},
				},
				released,
			},
		}
		if err = db.AppendFleetRecords(ctx, batch); !errors.Is(err, fleet.ErrStaleRuling) {
			t.Fatal("standalone release bypassed claim", err)
		}
		tx := FleetCommit{
			ExpectedGeneration: &state.Generation,
			Appends:            []fleet.Append{batch},
			Release:            []fleet.AttemptFence{owner},
			Changes: []FleetChange{
				{Expected: state.Queue[0].Version, State: FleetCleaning, PreviousAttemptID: owner.AttemptID},
			},
			Finishes: []FleetFinish{{AttemptID: owner.AttemptID, ClaimID: "loser", ResultID: "exit"}},
		}
		if err = db.CommitFleet(ctx, tx); !errors.Is(err, fleet.ErrStaleRuling) {
			t.Fatal("wrong claim finished", err)
		}
		after, err := db.RestoreFleet(ctx)
		if err != nil || after.Generation != state.Generation || len(after.Grants) != 1 || len(after.Finishes) != 0 ||
			after.Queue[0].Version != state.Queue[0].Version {
			t.Fatal("partial commit", err)
		}
		tx.Finishes[0].ClaimID = claim.ID
		partial := tx
		partial.Changes = nil
		if err = db.CommitFleet(ctx, partial); !errors.Is(err, fleet.ErrStaleRuling) {
			t.Fatal("missing queue transition accepted", err)
		}
		if err = db.CommitFleet(ctx, tx); err != nil {
			t.Fatal(err)
		}
		if err = db.CommitFleet(ctx, tx); !errors.Is(err, fleet.ErrStaleRuling) {
			t.Fatal("late writer", err)
		}
	})
	s, err := openJournal(t, path).RestoreFleet(t.Context())
	if err != nil || len(s.Finishes) != 1 || len(s.Grants) != 0 || s.Queue[0].State != FleetCleaning ||
		s.Queue[0].Version.Sequence != 8 ||
		s.Finishes[0].ClaimID != "stop" {
		t.Fatal("reopened partial finish", err)
	}
	t.Log(
		"SQLite restart: stale-writer and independent lease release refused; one joined finish, grant removed, cleanup pending",
	)
}

func seedFinishOwner(t *testing.T, db *Store, h fleet.History) {
	t.Helper()
	ctx := t.Context()
	gen := int64(0)
	if err := db.CommitFleet(
		ctx,
		FleetCommit{ExpectedGeneration: &gen, Intakes: []fleet.Intake{{Request: h.Request}}},
	); err != nil {
		t.Fatal(err)
	}
	gen++
	now := h.Request.Arrived.AsTime()
	owner, lease := FleetOwner(h)
	version := fleet.RequestVersion{RequestID: owner.RequestID, Revision: 1}
	page := fleet.BoardPage{
		Snapshot: fleet.SnapshotRef{ID: "cold", Generation: gen},
		AsOf:     now,
		Waiting:  []fleet.WaitingRequest{{Version: version}},
	}
	if err := db.CommitFleet(ctx, FleetCommit{Snapshot: &page}); err != nil {
		t.Fatal(err)
	}
	place := fleet.Placement{
		Destination: owner.Machine,
		HolderID:    owner.HolderID,
		DeviceIDs:   lease.GetLease().DeviceIds,
	}
	action := fleet.Action{Kind: fleet.Admit, Target: &version, Placement: &place, Reason: "fits"}
	decision := FleetDecision{
		ID:      "admission",
		Decided: now,
		Batch:   fleet.Batch{Snapshot: page.Snapshot, Actions: []fleet.Action{action}},
		Targets: []FleetTarget{
			{Version: version, RulingID: lease.GetLease().RulingId},
		},
		Allocations: map[string]fleet.Allocation{owner.LeaseID: {CPU: 1.5}},
	}
	if err := db.CommitFleet(ctx, FleetCommit{
		ExpectedGeneration: &gen,
		Decision:           &decision,
		Appends: []fleet.Append{
			{RequestID: owner.RequestID, Records: h.Records},
		},
		Reserve: []GrantRow{{ID: owner.GrantID, Granted: now}},
		Changes: []FleetChange{{Expected: version, State: FleetReserved}},
	}); err != nil {
		t.Fatal(err)
	}
}
