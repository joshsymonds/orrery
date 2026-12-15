package store

import (
	"path/filepath"
	"testing"

	"github.com/joshsymonds/orrery/internal/fleet"
)

func TestFleetR8_DrainRefusal(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "drain.db")
	s := openJournal(t, path)
	target := openGeneration(t, s, fleet.CapacityLaunch, "boot-1")
	if err := s.AppendFleetRecords(ctx, capacityWork(t, s, "write", target.Machine)); err != nil {
		t.Fatal(err)
	}

	live := capacityEvent(t, s, "live")
	capacityDecision(&live, fleet.CapacityDrain)
	live.Entry.After.PlacementOpen = false
	reject := func(name string, c fleet.CapacityCommit) {
		t.Helper()
		rejectEvent(t, s, c)
		head := capacityEvent(t, s, "check")
		work, err := s.ReadFleetHistory(t.Context(), "write")
		if err != nil || len(work.Records) != 4 || head.ExpectedRevision != live.ExpectedRevision ||
			!head.Entry.After.PlacementOpen || !sameTarget(head.Barrier.Target, target) || len(head.Entry.After.Fenced) != 0 {
			t.Fatalf("%s changed slot or request: %+v records=%d err=%v", name, head, len(work.Records), err)
		}
		t.Logf("%s rollback: revision=%d, live placement open, no fence, result or wake", name, head.ExpectedRevision)
	}
	reject("undrained live", live)

	loss := lossEvent(t, s)
	capacityDecision(&loss, fleet.CapacityDrain)
	after := &loss.Entry.After
	after.Target = fleet.CapacityIdentity{}
	after.Reason = "drain refused: target lost"
	after.Wakes = append(after.Wakes, fleet.CapacityWake{
		WakeID: "loss-wake", At: loss.Entry.Recorded, OperationID: target.LaunchID, Reason: "generation fenced",
	})
	weak := loss
	obs := *after.Observation
	weak.Entry.After.Observation = &obs
	obs.ThroughRevision--
	reject("uncovered", weak)
	obs = *after.Observation
	obs.Provider.Freshness.ValidUntil = loss.Entry.Recorded
	reject("stale", weak)
	obs = *after.Observation
	obs.Provider.Instances = []fleet.Instance{{ID: target.ProviderID, Machine: target.Machine, Spot: true}}
	reject("contradictory", weak)
	unfenced := loss
	unfenced.Entry.After.Fenced = nil
	reject("unfenced", unfenced)
	open := loss
	open.Entry.After.PlacementOpen = true
	reject("open", open)
	residual := loss
	residual.Entry.After.Draining = true
	reject("residual drain", residual)

	commitEvent(t, s, loss)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = openJournal(t, path)
	repeatEvent(t, s, loss)
	history, err := s.ReadCapacity(ctx, "shared")
	if err != nil || int64(len(history.Entries)) != after.Revision {
		t.Fatalf("reopen: entries=%d err=%v", len(history.Entries), err)
	}
	entry := history.Entries[len(history.Entries)-1]
	got := entry.After
	if entry.Ruling == nil || entry.Ruling.Action != fleet.CapacityDrain || !sameTarget(entry.Ruling.Target, target) ||
		got.Reason != after.Reason || !sameLook(got.NextLook, after.NextLook) || got.Revision != live.ExpectedRevision+1 ||
		got.PlacementOpen || got.Draining || got.Target != (fleet.CapacityIdentity{}) || entry.Intent != nil ||
		len(got.Fenced) != 1 || !fenced(got, target) || len(entry.Accounts) != 1 || len(got.Wakes) != 2 {
		t.Fatalf("lost refused drain: %+v", entry)
	}
	work, err := s.ReadFleetHistory(ctx, "write")
	if err != nil || len(work.Records) != 6 || work.Records[4].RecordId != entry.Accounts[0].ResultID ||
		work.Records[5].RecordId != entry.Accounts[0].WakeID {
		t.Fatalf("reopened request: %v err=%v", work.Records, err)
	}
	t.Logf(
		"reopened loss revision %d: refused drain, closed placement, exact fence, one result and recovery wake",
		got.Revision,
	)
}

func TestFleetR12_ProofIntervention(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "proof.db")
	s := openJournal(t, path)
	id := openGeneration(t, s, fleet.CapacityLaunch, "one")
	if err := s.AppendFleetRecords(ctx, capacityWork(t, s, "work", id.Machine)); err != nil {
		t.Fatal(err)
	}
	c := capacityEvent(t, s, "proof-operation")
	c.Entry.After.Intervention = c.Entry.EntryID
	c.Entry.InterventionDigest = "exact"
	c.Entry.After.PlacementOpen = false
	c.Entry.After.Observation.ThroughRevision = c.ExpectedRevision
	c.Entry.After.Uses = c.Occupancy.Uses
	if err := s.WithInterventionFence(ctx, "shared", "work", "workgrant-id", c.Entry.EntryID, func() error {
		if result, err := s.CommitCapacity(ctx, c); err != nil || !result.Inserted {
			t.Fatal("intervention reservation", err)
		}
		if err := s.AppendFleetRecords(ctx, successBatch("work", id.Machine)); err == nil {
			t.Fatal("completion passed issue fence")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = openJournal(t, path)
	repeatEvent(t, s, c)
	attempt := capacityEvent(t, s, "reuse")
	if attempt.Entry.After.Intervention != c.Entry.EntryID {
		t.Fatal("lost reservation")
	}
	capacityDecision(&attempt, fleet.CapacityReuse)
	attempt.Entry.After.PlacementOpen = true
	rejectEvent(t, s, attempt)
	if err := s.AppendFleetRecords(ctx, capacityWork(t, s, "later", id.Machine)); err == nil {
		t.Fatal("new placement passed reservation")
	}
	if err := s.AppendFleetRecords(ctx, successBatch("work", id.Machine)); err != nil {
		t.Fatal(err)
	}
}
