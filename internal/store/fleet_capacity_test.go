package store

import (
	"database/sql"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/joshsymonds/orrery/internal/fleet"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

func capacityEvent(t *testing.T, s *Store, id string) fleet.CapacityCommit {
	t.Helper()
	history, err := s.ReadCapacity(t.Context(), "shared")
	if err != nil {
		t.Fatal(err)
	}
	head := fleet.CapacitySnapshot{Slot: history.Slot, Class: "spot", Launcher: "private"}
	if len(history.Entries) > 0 {
		head = history.Entries[len(history.Entries)-1].After
	}
	barrier := &fleet.CapacityBarrierState{
		Slot:      head.Slot,
		Revision:  head.Revision,
		Target:    head.Target,
		Closed:    true,
		Occupancy: fleet.CapacityOccupancy{Complete: true},
	}
	head.Revision++
	return fleet.CapacityCommit{
		ExpectedRevision: barrier.Revision,
		Barrier:          barrier,
		Occupancy:        history.Occupancy,
		Entry: fleet.CapacityEntry{
			EntryID:  id,
			Recorded: time.Unix(100+head.Revision, 123456789).UTC(),
			After:    head,
		},
	}
}

func capacityFacts(c fleet.CapacityCommit, target fleet.CapacityIdentity) *fleet.CapacityObservation {
	head := c.Entry.After
	obs := &fleet.CapacityObservation{
		Slot:              head.Slot,
		Target:            target,
		ThroughRevision:   c.ExpectedRevision,
		Presence:          fleet.CapacityAbsent,
		Permission:        fleet.CapacityAuthorized,
		SerializedGuard:   true,
		AuthorizedActions: []fleet.CapacityAction{fleet.CapacityLaunch, fleet.CapacityRetire, fleet.CapacityReplace},
		Provider: fleet.Provider{
			Class:    head.Class,
			Launcher: head.Launcher,
			Freshness: fleet.Freshness{
				ObservedAt:    c.Entry.Recorded,
				ValidUntil:    time.Unix(500, 0).UTC(),
				Authenticated: true,
			},
		},
	}
	if head.Pending != nil {
		obs.CoveredOperation = head.Pending.OperationID
	}
	return obs
}

func capacityDecision(c *fleet.CapacityCommit, action fleet.CapacityAction) {
	head := &c.Entry.After
	head.BoardID = "board-" + c.Entry.EntryID
	head.BoardGeneration++
	head.Action = action
	head.RulingID = "rule-" + c.Entry.EntryID
	head.NextLook = &fleet.CapacityLook{
		LookID:   "look-" + c.Entry.EntryID,
		RulingID: head.RulingID,
		Due:      c.Entry.Recorded.Add(time.Minute),
		Reason:   "check evidence",
	}
	c.Entry.Ruling = &fleet.CapacityRuling{
		Board: fleet.CapacityBoard{
			Slot:       head.Slot,
			BoardID:    head.BoardID,
			Generation: head.BoardGeneration,
			Revision:   c.ExpectedRevision,
		},
		Action:   action,
		Target:   c.Barrier.Target,
		RulingID: head.RulingID,
		NextLook: head.NextLook,
		Reason:   "queue pressure",
	}
}

func capacityIntent(c *fleet.CapacityCommit, action fleet.CapacityAction) {
	capacityDecision(c, action)
	head := &c.Entry.After
	op := "op-" + c.Entry.EntryID
	if action != fleet.CapacityRetire {
		head.Observation = capacityFacts(*c, head.Target)
		head.Target = fleet.CapacityIdentity{Generation: head.Revision, LaunchID: op, Name: "loom"}
	}
	head.PlacementOpen = false
	head.Pending = &fleet.CapacityOperation{
		Slot:        head.Slot,
		Class:       head.Class,
		Launcher:    head.Launcher,
		OperationID: op,
		RulingID:    head.RulingID,
		HolderID:    "holder-" + op,
		SessionID:   "session-" + op,
		Revision:    head.Revision,
		Action:      action,
		Target:      head.Target,
	}
	c.Entry.Intent = head.Pending
}

func commitEvent(t *testing.T, s *Store, c fleet.CapacityCommit) {
	t.Helper()
	got, err := s.CommitCapacity(t.Context(), c)
	if err != nil || !got.Inserted || got.Snapshot.Revision != c.ExpectedRevision+1 {
		t.Fatalf("%s: inserted=%t revision=%d: %v", c.Entry.EntryID, got.Inserted, got.Snapshot.Revision, err)
	}
}

func rejectEvent(t *testing.T, s *Store, c fleet.CapacityCommit) {
	t.Helper()
	got, err := s.CommitCapacity(t.Context(), c)
	if err == nil || got.Inserted {
		t.Fatalf("accepted %s: %+v, %v", c.Entry.EntryID, got, err)
	}
	t.Logf("%s rejected: %v", c.Entry.EntryID, err)
}

func repeatEvent(t *testing.T, s *Store, c fleet.CapacityCommit) {
	t.Helper()
	got, err := s.CommitCapacity(t.Context(), c)
	if err != nil || got.Inserted || got.Snapshot.Revision != c.Entry.After.Revision ||
		!sameTarget(got.Snapshot.Target, c.Entry.After.Target) {
		t.Fatalf("redelivery: %+v %v", got, err)
	}
}

func TestFleetR8_IntentCAS(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "capacity.db")
	s := openJournal(t, path)
	if err := s.PutFleetHost(ctx, FleetHost{Name: "legacy", Class: "spot", State: FleetHostLaunching}); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = openJournal(t, path)
	legacy, err := s.ReclaimCapacity(ctx)
	if err != nil || len(legacy) != 1 || legacy[0].Slot != "" || len(legacy[0].Occupancy.Unresolved) != 1 ||
		legacy[0].Occupancy.Unresolved[0].State != "launching" || legacy[0].Occupancy.Unresolved[0].SessionID != "legacy" {
		t.Fatalf("unresolved legacy reservation: %+v %v", legacy, err)
	}
	blocked := capacityEvent(t, s, "legacy")
	capacityIntent(&blocked, fleet.CapacityLaunch)
	rejectEvent(t, s, blocked)
	if err = s.SetFleetHostState(ctx, "legacy", FleetHostGone, time.Time{}); err != nil {
		t.Fatal(err)
	}
	a, b := capacityEvent(t, s, "one"), capacityEvent(t, s, "two")
	capacityIntent(&a, fleet.CapacityLaunch)
	capacityIntent(&b, fleet.CapacityLaunch)
	bad := a
	bad.Barrier = nil
	rejectEvent(t, s, bad)
	type reply struct {
		commit fleet.CapacityCommit
		result fleet.CapacityCommitResult
		err    error
	}
	start := make(chan struct{})
	replies := make(chan reply, 2)
	for _, c := range []fleet.CapacityCommit{a, b} {
		go func() { <-start; result, writeErr := s.CommitCapacity(ctx, c); replies <- reply{c, result, writeErr} }()
	}
	close(start)
	winner, loser := <-replies, <-replies
	if loser.result.Inserted {
		winner, loser = loser, winner
	}
	if winner.err != nil || !winner.result.Inserted || winner.result.Snapshot.Revision != 1 || loser.err == nil ||
		loser.result.Inserted {
		t.Fatalf("competing writers: %+v / %+v", winner, loser)
	}
	launch := winner.commit
	op := launch.Entry.Intent
	t.Logf("two writers, one insertion revision=1 operation=%s holder=%s", op.OperationID, op.HolderID)
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	s = openJournal(t, path)
	repeatEvent(t, s, launch)
	second := capacityEvent(t, s, "overlap")
	capacityIntent(&second, fleet.CapacityLaunch)
	rejectEvent(t, s, second)
	receipt := capacityEvent(t, s, "receipt")
	receipt.Entry.Receipt = &fleet.CapacityReceipt{
		ReceiptID:       "reply",
		OperationID:     op.OperationID,
		At:              receipt.Entry.Recorded,
		Target:          op.Target,
		ExitStatus:      proto.Int32(75),
		EffectUncertain: true,
		Summary:         "connection lost",
	}
	receipt.Entry.After.EffectUncertain = true
	commitEvent(t, s, receipt)
	conflict := receipt
	other := *receipt.Entry.Receipt
	other.Summary = "different evidence"
	conflict.Entry.Receipt = &other
	rejectEvent(t, s, conflict)
	conflict.Entry.EntryID = "different-delivery"
	conflict.ExpectedRevision++
	conflict.Entry.After.Revision++
	batch := capacityWork(t, s, "rollback", &fleetv1.FleetMachine{MachineId: "fixed", Incarnation: "boot"})
	conflict.Requests = []fleet.Append{batch}
	rejectEvent(t, s, conflict)
	rolledBack, err := s.ReadFleetHistory(ctx, batch.RequestID)
	if err != nil || len(rolledBack.Records) != 0 {
		t.Fatalf("receipt conflict left %d request records: %v", len(rolledBack.Records), err)
	}
	t.Log("conflicting receipt rolled back all four request records")
	wait := capacityEvent(t, s, "wait")
	capacityDecision(&wait, fleet.CapacityWait)
	commitEvent(t, s, wait)
	external := capacityEvent(t, s, "stranger")
	obs := capacityFacts(external, op.Target)
	obs.Presence = fleet.CapacityUnknown
	billable := time.Minute
	obs.Provider.Instances = []fleet.Instance{
		{ID: "external-1", Spot: true, Billable: &billable, ActualUSD: proto.Float64(0)},
	}
	external.Entry.After.Observation = obs
	commitEvent(t, s, external)
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	s = openJournal(t, path)
	repeatEvent(t, s, receipt)
	repeatEvent(t, s, launch)
	histories, err := s.ReclaimCapacity(ctx)
	if err != nil || len(histories) != 1 || len(histories[0].Entries) != 4 {
		t.Fatalf("reclaim: %+v, %v", histories, err)
	}
	h := histories[0]
	head := h.Entries[3].After
	if head.Revision != 4 || !head.EffectUncertain || !sameOperation(head.Pending, op) ||
		*h.Entries[1].Receipt.ExitStatus != 75 ||
		!sameLook(head.NextLook, wait.Entry.Ruling.NextLook) ||
		len(h.Occupancy.Unresolved) != 1 ||
		h.Occupancy.Unresolved[0].Name != "external-1" {
		t.Fatalf("restart lost occupancy: %+v", h)
	}
	instance := head.Observation.Provider.Instances[0]
	if *instance.Billable != billable || *instance.ActualUSD != 0 || instance.HourlyUSD != nil {
		t.Fatalf("billing presence: %+v", instance)
	}
	for _, test := range []struct {
		due  time.Time
		want int
	}{{launch.Entry.After.NextLook.Due, 0}, {head.NextLook.Due.Add(-time.Microsecond), 0}, {head.NextLook.Due, 1}} {
		rows, dueErr := sqlcgen.New(s.read).
			ListFleetCapacityDue(ctx, sql.NullInt64{Int64: test.due.UnixMicro(), Valid: true})
		if dueErr != nil || len(rows) != test.want || (len(rows) == 1 && rows[0].Revision != 4) {
			t.Fatalf("due=%v rows=%v, %v", test.due, rows, dueErr)
		}
	}
	t.Logf(
		"reopened revisions 1..4: receipt=%s pending=%s external=%s billable=%s due=%s at %s",
		h.Entries[1].Receipt.ReceiptID,
		head.Pending.OperationID,
		instance.ID,
		*instance.Billable,
		head.NextLook.LookID,
		head.NextLook.Due,
	)
}

func openGeneration(t *testing.T, s *Store, action fleet.CapacityAction, boot string) fleet.CapacityIdentity {
	t.Helper()
	launch := capacityEvent(t, s, "start-"+boot)
	capacityIntent(&launch, action)
	commitEvent(t, s, launch)
	present := capacityEvent(t, s, "observed-"+boot)
	target := present.Entry.After.Target
	target.Machine = &fleetv1.FleetMachine{MachineId: "loom", Incarnation: boot}
	target.ProviderID = "instance-" + boot
	obs := capacityFacts(present, target)
	obs.Presence, obs.OwnershipVerified = fleet.CapacityPresent, true
	obs.Provider.Instances = []fleet.Instance{{ID: target.ProviderID, Machine: target.Machine, Spot: true}}
	present.Entry.After.Target, present.Entry.After.Pending, present.Entry.After.Observation = target, nil, obs
	commitEvent(t, s, present)
	reuse := capacityEvent(t, s, "reuse-"+boot)
	capacityDecision(&reuse, fleet.CapacityReuse)
	reuse.Entry.After.PlacementOpen, reuse.Entry.After.Draining = true, false
	commitEvent(t, s, reuse)
	return target
}

func capacityWork(t *testing.T, s *Store, id string, machine *fleetv1.FleetMachine) fleet.Append {
	t.Helper()
	history := activeJournal(id)
	history.Request.Keys[0].WorkId = id
	if err := s.SaveFleetRequest(t.Context(), history.Request); err != nil {
		t.Fatal(err)
	}
	for _, record := range history.Records {
		record.RequestId = id
		record.RecordId = id + record.RecordId
		record.Recorded = timestamppb.New(time.Unix(105, 0))
	}
	history.Records[1].GetRuling().BoardId = id + "board"
	lease := history.Records[2].GetLease()
	lease.RulingId, lease.Machine, lease.GrantId = id+"grant", machine, id+"grant-id"
	attempt := history.Records[3].GetAttempt()
	attempt.LeaseId, attempt.Machine, attempt.GrantId = id+"lease", machine, lease.GrantId
	return fleet.Append{RequestID: id, Records: history.Records}
}

func successBatch(id string, machine *fleetv1.FleetMachine) fleet.Append {
	return fleet.Append{
		RequestID:        id,
		ExpectedSequence: 4,
		Records: []*fleetv1.FleetRecord{
			{
				RequestId: id,
				RecordId:  id + "success",
				Body: &fleetv1.FleetRecord_Result{
					Result: &fleetv1.FleetResult{
						Machine:    machine,
						LeaseId:    id + "lease",
						AttemptId:  id + "running",
						Outcome:    fleetv1.FleetOutcome_FLEET_OUTCOME_SUCCEEDED,
						ExitStatus: proto.Int32(0),
					},
				},
			},
		},
	}
}

func lossEvent(t *testing.T, s *Store) fleet.CapacityCommit {
	t.Helper()
	c := capacityEvent(t, s, "loss")
	head := &c.Entry.After
	head.Observation = capacityFacts(c, head.Target)
	head.Fenced = append(head.Fenced, head.Target)
	head.PlacementOpen = false
	head.Uses = slices.Clone(c.Occupancy.Uses)
	for n, use := range head.Uses {
		if use.AttemptID == "" || use.ResultID != "" {
			continue
		}
		id := use.RequestID
		use.ResultID, use.WakeID, use.Collection, use.EffectUncertain = id+"interrupted", id+"wake", fleet.CollectionPending, id == "write"
		head.Uses[n] = use
		c.Entry.Accounts = append(c.Entry.Accounts, use)
		head.Wakes = append(
			head.Wakes,
			fleet.CapacityWake{WakeID: use.WakeID, At: c.Entry.Recorded, Reason: "review interruption"},
		)
		result := &fleetv1.FleetResult{
			Outcome:         fleetv1.FleetOutcome_FLEET_OUTCOME_INTERRUPTED,
			Machine:         use.Target.Machine,
			AttemptId:       use.AttemptID,
			LeaseId:         use.LeaseID,
			EffectUncertain: use.EffectUncertain,
			Explanation:     "provider confirmed loss",
		}
		c.Requests = append(
			c.Requests,
			fleet.Append{RequestID: id, ExpectedSequence: 4, Records: []*fleetv1.FleetRecord{
				{
					RequestId: id,
					RecordId:  use.ResultID,
					Body:      &fleetv1.FleetRecord_Result{Result: result},
					Evidence:  []*fleetv1.FleetEvidence{{ArtifactId: id + "trace", Sha256: "digest", SizeBytes: 12}},
				},
				{
					RequestId: id,
					RecordId:  use.WakeID,
					Body:      &fleetv1.FleetRecord_Wake{Wake: &fleetv1.FleetWake{Explanation: "review interruption"}},
				},
			}},
		)
	}
	return c
}

func TestFleetR8_AttemptFences(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "fences.db")
	s := openJournal(t, path)
	target := openGeneration(t, s, fleet.CapacityLaunch, "boot-3")
	drain := capacityEvent(t, s, "drain")
	capacityDecision(&drain, fleet.CapacityDrain)
	drain.Entry.After.Draining, drain.Entry.After.PlacementOpen = true, false
	for _, id := range []string{"write", "read", "done", "survivor"} {
		batch := capacityWork(t, s, id, target.Machine)
		if id == "survivor" {
			batch.Records = batch.Records[:3]
		}
		if err := s.AppendFleetRecords(ctx, batch); err != nil {
			t.Fatal(err)
		}
	}
	rejectEvent(t, s, drain)
	drain.Occupancy = capacityEvent(t, s, "refresh").Occupancy
	commitEvent(t, s, drain)
	late := capacityWork(t, s, "late", target.Machine)
	if err := s.AppendFleetRecords(ctx, late); err == nil {
		t.Fatal("ordinary grant crossed drain")
	}
	attempt := proto.CloneOf(late.Records[3])
	attempt.RequestId, attempt.RecordId = "survivor", "surviving-attempt"
	attempt.GetAttempt().GrantId, attempt.GetAttempt().LeaseId = "survivorgrant-id", "survivorlease"
	if err := s.AppendFleetRecords(
		ctx,
		fleet.Append{RequestID: "survivor", ExpectedSequence: 3, Records: []*fleetv1.FleetRecord{attempt}},
	); err == nil {
		t.Fatal("new attempt crossed drain")
	}
	stale := lossEvent(t, s)
	if err := s.AppendFleetRecords(ctx, successBatch("done", target.Machine)); err != nil {
		t.Fatal(err)
	}
	rejectEvent(t, s, stale)
	busy := capacityEvent(t, s, "retire")
	capacityIntent(&busy, fleet.CapacityRetire)
	rejectEvent(t, s, busy)
	loss := lossEvent(t, s)
	if len(loss.Entry.Accounts) != 2 {
		t.Fatalf("outstanding: %+v", loss.Entry.Accounts)
	}
	weak := loss
	observation := *loss.Entry.After.Observation
	observation.ThroughRevision--
	weak.Entry.After.Observation = &observation
	rejectEvent(t, s, weak)
	wrong := loss
	wrong.Entry.Accounts = slices.Clone(loss.Entry.Accounts)
	wrong.Entry.Accounts[0].EffectUncertain = !wrong.Entry.Accounts[0].EffectUncertain
	rejectEvent(t, s, wrong)
	partial := loss
	partial.Entry.Accounts = partial.Entry.Accounts[:1]
	rejectEvent(t, s, partial)
	rollback := loss
	rollback.Requests = slices.Clone(loss.Requests)
	rollback.Requests[1].ExpectedSequence++
	rejectEvent(t, s, rollback)
	first, err := s.ReadFleetHistory(ctx, loss.Requests[0].RequestID)
	if err != nil || len(first.Records) != 4 || capacityEvent(t, s, "check").ExpectedRevision != 4 {
		t.Fatalf("partial transaction: %+v %v", first, err)
	}
	commitEvent(t, s, loss)
	repeatEvent(t, s, loss)
	lateSuccess := successBatch("write", target.Machine)
	lateSuccess.ExpectedSequence = 6
	if err = s.AppendFleetRecords(ctx, lateSuccess); err == nil {
		t.Fatal("late success after loss")
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	s = openJournal(t, path)
	replacement := openGeneration(t, s, fleet.CapacityReplace, "boot-4")
	repeatEvent(t, s, loss)
	if err = s.AppendFleetRecords(ctx, lateSuccess); err == nil {
		t.Fatal("late success after name reuse")
	}
	if err = s.AppendFleetRecords(ctx, late); err == nil {
		t.Fatal("fenced lease after name reuse")
	}
	if err = s.AppendFleetRecords(ctx, capacityWork(t, s, "fresh", replacement.Machine)); err != nil {
		t.Fatal(err)
	}
	if err = s.AppendFleetRecords(
		ctx,
		capacityWork(t, s, "fixed", &fleetv1.FleetMachine{MachineId: "fixed", Incarnation: "other"}),
	); err != nil {
		t.Fatal(err)
	}
	checkLossHistory(t, s, target, replacement)
	drop := capacityEvent(t, s, "dropped-wake")
	drop.Entry.After.Wakes = nil
	rejectEvent(t, s, drop)
	checkCollectionFence(t, s, replacement)
}

func checkCollectionFence(t *testing.T, s *Store, target fleet.CapacityIdentity) {
	t.Helper()
	ctx := t.Context()
	drain := capacityEvent(t, s, "finish")
	capacityDecision(&drain, fleet.CapacityDrain)
	drain.Entry.Ruling.WakeIDs = []string{"writewake", "readwake"}
	drain.Entry.After.Wakes = nil
	drain.Entry.After.Draining, drain.Entry.After.PlacementOpen = true, false
	commitEvent(t, s, drain)
	batch := successBatch("fresh", target.Machine)
	batch.Records = append(
		batch.Records,
		&fleetv1.FleetRecord{
			RequestId: "fresh",
			RecordId:  "release-rule",
			Body: &fleetv1.FleetRecord_Ruling{
				Ruling: &fleetv1.FleetRuling{
					BoardGeneration: 4,
					BoardId:         "freshboard",
					Decision:        fleetv1.FleetDecision_FLEET_DECISION_RELEASE,
				},
			},
		},
		&fleetv1.FleetRecord{
			RequestId:          "fresh",
			RecordId:           "release",
			SupersedesRecordId: "freshlease",
			Body: &fleetv1.FleetRecord_Lease{
				Lease: &fleetv1.FleetLease{
					RulingId: "release-rule",
					GrantId:  "freshgrant-id",
					Machine:  target.Machine,
					HolderId: "worker",
					Released: true,
				},
			},
		},
	)
	if err := s.AppendFleetRecords(ctx, batch); err != nil {
		t.Fatal(err)
	}
	resolved := capacityEvent(t, s, "holder-ended")
	resolved.Entry.After.Uses = slices.Clone(resolved.Occupancy.Uses)
	last := len(resolved.Entry.After.Uses) - 1
	use := &resolved.Entry.After.Uses[last]
	if use.ResultID != "freshsuccess" || !use.Released || use.Collection != fleet.CollectionPending {
		t.Fatalf("released use=%+v", use)
	}
	use.HolderResolved = true
	commitEvent(t, s, resolved)
	retire := capacityEvent(t, s, "retire-fresh")
	capacityIntent(&retire, fleet.CapacityRetire)
	rejectEvent(t, s, retire)
	collect := capacityEvent(t, s, "collected")
	collect.Entry.After.Uses[last].Collection = fleet.CollectionComplete
	commitEvent(t, s, collect)
	retire = capacityEvent(t, s, "retire-fresh")
	capacityIntent(&retire, fleet.CapacityRetire)
	retire.Barrier.Occupancy.Uses = []fleet.CapacityUse{{Target: target, GrantID: "unresolved"}}
	rejectEvent(t, s, retire)
	retire.Barrier.Occupancy.Uses = nil
	commitEvent(t, s, retire)
	repeatEvent(t, s, retire)
	head := capacityEvent(t, s, "check-retire").Entry.After
	if !sameOperation(head.Pending, retire.Entry.Intent) || head.PlacementOpen ||
		len(head.Wakes) != 0 || head.Uses[last].Collection != fleet.CollectionComplete {
		t.Fatalf("lost collection or reservation: %+v", head)
	}
	t.Logf(
		"retire %s revision=%d only after result collection, release and holder resolution",
		head.Pending.OperationID,
		head.Pending.Revision,
	)
}

func checkLossHistory(t *testing.T, s *Store, target, replacement fleet.CapacityIdentity) {
	t.Helper()
	ctx := t.Context()
	h, err := s.ReadCapacity(ctx, "shared")
	if err != nil {
		t.Fatal(err)
	}
	head := h.Entries[len(h.Entries)-1].After
	if head.Revision != 8 || !sameTarget(head.Target, replacement) || len(head.Wakes) != 2 || len(head.Fenced) != 1 ||
		!sameTarget(head.Fenced[0], target) ||
		len(h.Occupancy.Uses) != 5 {
		t.Fatalf("reclaim: %+v %+v", head, h.Occupancy)
	}
	for _, id := range []string{"write", "read"} {
		history, readErr := s.ReadFleetHistory(ctx, id)
		if readErr != nil || len(history.Records) != 6 {
			t.Fatalf("%s history=%v %v", id, history, readErr)
		}
		result := history.Records[4]
		if result.GetResult().Outcome != fleetv1.FleetOutcome_FLEET_OUTCOME_INTERRUPTED ||
			result.GetResult().EffectUncertain != (id == "write") ||
			result.Evidence[0].ArtifactId != id+"trace" ||
			history.Records[5].GetWake() == nil {
			t.Fatalf("wrong outcome: %v", history.Records)
		}
		account, accountErr := sqlcgen.New(s.read).GetFleetCapacityAccount(ctx, id+"running")
		if accountErr != nil || account.ResultID != result.RecordId || account.WakeID != history.Records[5].RecordId ||
			!slices.ContainsFunc(head.Wakes, func(w fleet.CapacityWake) bool { return w.WakeID == account.WakeID }) {
			t.Fatalf("account %+v %v", account, accountErr)
		}
		t.Logf(
			"attempt=%s one interruption, uncertain=%t evidence=%s wake=%s",
			account.AttemptID,
			result.GetResult().EffectUncertain,
			result.Evidence[0].ArtifactId,
			account.WakeID,
		)
	}
	done, err := s.ReadFleetHistory(ctx, "done")
	if err != nil || len(done.Records) != 5 ||
		done.Records[4].GetResult().Outcome != fleetv1.FleetOutcome_FLEET_OUTCOME_SUCCEEDED {
		t.Fatalf("prior success replaced: %v %v", done, err)
	}
	for _, id := range []string{"done", "survivor"} {
		if !slices.ContainsFunc(h.Occupancy.Uses, func(use fleet.CapacityUse) bool {
			return use.RequestID == id && sameTarget(use.Target, target) && !use.Released &&
				(id == "survivor" && use.AttemptID == "" || id == "done" && use.Collection == fleet.CollectionPending)
		}) {
			t.Fatalf("lost ownership %s: %+v", id, h.Occupancy)
		}
	}
	t.Logf(
		"revision=%d %s fenced, replacement %s; 2 interruptions, 1 preserved success; 2 pending wakes, lease and collection retained",
		head.Revision,
		target.Machine,
		replacement.Machine,
	)
}
