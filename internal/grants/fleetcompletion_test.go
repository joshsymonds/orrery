package grants

import (
	"context"
	"errors"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleettransport"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

func (rig *rulingRig) completionState(t *testing.T) store.FleetRestore {
	t.Helper()
	s, err := rig.db.RestoreFleet(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func (rig *rulingRig) sealedExit(t *testing.T, owner fleet.AttemptFence, uncertain bool) fleettransport.Committed {
	t.Helper()
	h := historyFor(rig.completionState(t), owner.RequestID)
	grant := fleettransport.GrantAt(h, owner)
	f := &wire.Fence{
		RequestId:       owner.RequestID,
		GrantId:         owner.GrantID,
		LeaseId:         owner.LeaseID,
		AttemptId:       owner.AttemptID,
		Machine:         owner.Machine,
		HolderId:        owner.HolderID,
		BoardId:         grant.Board.RecordId,
		BoardGeneration: proto.Uint64(grant.Board.GetBoard().Generation),
		RulingId:        grant.Ruling.RecordId,
		ManifestSha256:  strings.Repeat("a", 64),
	}
	result := &fv.FleetResult{AttemptId: owner.AttemptID, LeaseId: owner.LeaseID, Machine: owner.Machine,
		Outcome: fv.FleetOutcome_FLEET_OUTCOME_FAILED, ExitStatus: proto.Int32(75), EffectUncertain: uncertain}
	sample := &fv.FleetReadings{AttemptId: owner.AttemptID, Machine: owner.Machine, CpuUsec: proto.Int64(0)}
	receipt := &wire.Receipt{Result: result, Readings: sample}
	digest, err := fleettransport.ReceiptSHA256(f, receipt)
	if err != nil {
		t.Fatal(err)
	}
	r, s := recordFor(owner.RequestID, rig.clock.Now()), recordFor(owner.RequestID, rig.clock.Now())
	r.RecordId, r.Body = "result-"+digest, &fv.FleetRecord_Result{Result: result}
	s.RecordId, s.Body = "readings-"+digest, &fv.FleetRecord_Readings{Readings: sample}
	return fleettransport.Committed{Fence: f, Result: r, Readings: s, Receipt: receipt}
}

func TestFleetR9_AttemptSettlement(t *testing.T) {
	t.Run("pre-cutover live lease without private intent is not a safe predecessor", checkPreCutoverOwner)
	t.Run("withdrawal before consumption proves no launch", checkUnstartedOwner)
	for _, uncertain := range []bool{false, true} {
		name := "single-result exit wins cancellation; restart during cleanup"
		if uncertain {
			name = "uncertain-effect stays charged after cleanup"
		}
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			rig := newRulingRig(t)
			if err := rig.broker.JoinFleet(); err != nil {
				t.Fatal(err)
			}
			stream, cancel := context.WithCancel(ctx)
			defer cancel()
			call := start(stream, rig.broker, rig.request("owned", 80))
			call.next(t)
			board := rig.board(t)
			rig.apply(t, board, choose(t, board, "owned", testHost))
			grant := call.next(t).Grant
			if err := grant.Fleet.BeforeStart(ctx); err != nil {
				t.Fatal(err)
			}
			owner := grant.Fleet.Use.Attempt
			pair := rig.sealedExit(t, owner, uncertain)
			if err := rig.broker.CheckWork(ctx, pair.Fence); err != nil {
				t.Fatal(err)
			}
			if err := rig.broker.CheckCancel(ctx, pair.Fence, nil); err != nil {
				t.Fatal(err)
			}
			if err := rig.broker.CheckWork(ctx, pair.Fence); !errors.Is(err, fleet.ErrStaleRuling) {
				t.Fatal("claim allowed a launch", err)
			}
			cancel()
			if err := call.finish(t); !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
			state := rig.completionState(t)
			if len(state.Claims) != 1 || len(state.Grants) != 1 || len(state.Finishes) != 0 {
				t.Fatal("disconnect resolved a claimed stop")
			}
			rig.broker.Close()
			rig.restart(t)
			if err := rig.broker.JoinFleet(); err != nil {
				t.Fatal(err)
			}
			claim := state.Claims[0]
			if err := rig.broker.ResolveFleetClaim(
				ctx,
				claim,
				fleet.StopOutcome{Result: pair.Result.GetResult()},
			); !errors.Is(
				err,
				fleet.ErrStaleRuling,
			) {
				t.Fatal("second writer", err)
			}
			report := fleettransport.Report{Fence: pair.Fence, Residue: true}
			seq := state.Queue[0].Version.Sequence
			if err := rig.broker.PublishFleet(ctx, report, pair, seq-1); !errors.Is(err, fleet.ErrStaleRuling) {
				t.Fatal("stale writer", err)
			}
			for range 2 {
				if err := rig.broker.PublishFleet(ctx, report, pair, seq); err != nil {
					t.Fatal(err)
				}
			}
			state = rig.completionState(t)
			records := state.Histories[0].Records
			if len(state.Grants) != 0 || len(state.Finishes) != 1 || state.Finishes[0].ClaimID != claim.ID ||
				int64(len(records)) != seq+4 ||
				!proto.Equal(records[seq], pair.Readings) || !proto.Equal(records[seq+1], pair.Result) ||
				!records[seq+3].GetLease().GetReleased() {
				t.Fatal("receipt and release not joined")
			}
			if err := rig.broker.CheckCancel(ctx, pair.Fence, nil); !errors.Is(err, fleet.ErrStaleRuling) {
				t.Fatal("cancel after exit", err)
			}
			rig.broker.Close()
			rig.restart(t)
			if len(rig.board(t).Leases) != 1 {
				t.Fatal("lost cleanup charge on restart")
			}
			report.Residue, report.Released, report.ResultID = false, true, pair.Result.RecordId
			if err := rig.broker.ClearResidue(ctx, owner, report); err == nil {
				t.Fatal("boolean disposal accepted")
			}
			report.Status = &wire.Status{Phase: wire.Phase_PHASE_CLEANED}
			report.Collection = &wire.CollectionAck{
				ReceiptSha256: strings.TrimPrefix(report.ResultID, "result-"),
				Disposition:   &wire.CollectionAck_CommittedResultId{CommittedResultId: report.ResultID},
			}
			report.Cleanup = &wire.CleanupReceipt{
				CleanupId:        "exact",
				ScopeEmpty:       true,
				WorkspaceRemoved: true,
				SpoolRemoved:     true,
				BusyReleased:     true,
				Collection:       report.Collection,
				Completed:        timestamppb.New(rig.clock.Now()),
			}
			if err := rig.broker.ClearResidue(ctx, owner, report); err != nil {
				t.Fatal(err)
			}
			if (len(rig.board(t).Leases) == 1) != uncertain {
				t.Fatal("wrong disposal charge")
			}
			if _, err := rig.broker.SafePredecessor(ctx, owner); err == nil {
				t.Fatal("failed exit offered again")
			}
			t.Logf(
				"stale writer refused; 1 exit=75, 1 measured zero, 1 release, no second stop, charged after cleanup=%t",
				uncertain,
			)
		})
	}
}

func checkPreCutoverOwner(t *testing.T) {
	ctx := t.Context()
	rig := newRulingRig(t)
	req := rig.request("pinned", 30)
	stream := rig.queue(t, req)
	page := rig.board(t)
	rig.apply(t, page, choose(t, page, "pinned", testHost))
	g := stream.next(t).Grant
	if err := g.Fleet.BeforeStart(ctx); err != nil {
		t.Fatal(err)
	}
	rig.broker.Close()
	if !errors.Is(stream.finish(t), ErrClosed) {
		t.Fatal("expected shutdown")
	}
	rig.restart(t)
	if err := rig.broker.JoinFleet(); err != nil {
		t.Fatal(err)
	}
	req.GrantID = g.ID
	observe, cancel := context.WithCancel(ctx)
	defer cancel()
	recovered := start(observe, rig.broker, req)
	if grant := recovered.next(
		t,
	).Grant; !grant.Fleet.Reattached ||
		!SameFleetAttempt(grant.Fleet.Use.Attempt, g.Fleet.Use.Attempt) {
		t.Fatal("lost exact holder")
	}
	cancel()
	if !errors.Is(recovered.finish(t), context.Canceled) {
		t.Fatal("observer still attached")
	}
	state := rig.completionState(t)
	if len(state.Grants) != 1 || len(state.Finishes) != 0 || len(rig.board(t).Leases) != 1 || rig.starts.Load() != 1 {
		t.Fatal("released a historical holder on disconnect")
	}
}

func checkUnstartedOwner(t *testing.T) {
	rig := newRulingRig(t)
	if err := rig.broker.JoinFleet(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	stream := start(ctx, rig.broker, rig.request("reserved", 10))
	stream.next(t)
	page := rig.board(t)
	rig.apply(t, page, choose(t, page, "reserved", testHost))
	grant := stream.next(t).Grant
	cancel()
	if !errors.Is(stream.finish(t), context.Canceled) {
		t.Fatal("withdrawal not observed")
	}
	prev, err := rig.broker.SafePredecessor(t.Context(), grant.Fleet.Use.Attempt)
	key := fleettransport.Key{RequestID: "reserved", AttemptID: prev.AttemptID}
	if err != nil || !rig.broker.Unstarted(t.Context(), key) || grant.Fleet.BeforeStart(t.Context()) == nil {
		t.Fatal("unconsumed reservation not fenced", err)
	}
}
