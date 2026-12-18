package store

import (
	"database/sql"
	"io/fs"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/pressly/goose/v3"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/joshsymonds/orrery/internal/fleet"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/store/pgtest"
)

func seedBeforeJournal(t *testing.T, path string) {
	t.Helper()
	ctx := t.Context()
	sqliteSnapshot(t, path)
	db := sql.OpenDB(newConnector(path + "?_synchronous=OFF&_foreign_keys=on"))
	defer func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	}()
	migrations, err := fs.Sub(migrationFS, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	provider, err := goose.NewProvider(goose.DialectSQLite3, db, migrations)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.DownTo(ctx, 238); err != nil {
		t.Fatal(err)
	}
	const beforeJournal = `
 INSERT INTO grants(id, project, client_pid, client_start, pools, granted, command, holder, host,
		                   client_host, kind, expectation) VALUES
		('g1','paper',23,45,'{}',90,'["test"]','worker','loom','desk','gate','{"Measured":true}'),
		('g2','cotton',34,56,'{}',91,'[]','','',NULL,NULL,NULL);
		INSERT INTO grant_members(host, member, grant_id, pool, position) VALUES ('loom','cpu1','g1','build',0);
		INSERT INTO fleet_waits(request, arrival) VALUES ('queue-7', 88123);
		INSERT INTO fleet_hosts(name, class, state, cpus, listed) VALUES ('loom','small','live',8,77001);
 `
	if _, err := db.ExecContext(ctx, beforeJournal); err != nil {
		t.Fatal(err)
	}
	if _, err := provider.Up(ctx); err != nil {
		t.Fatal(err)
	}
	pgtest.Populate(t, path, beforeJournal)
}

func checkBeforeJournal(t *testing.T, s *Store) {
	t.Helper()
	ctx := t.Context()
	grants, err := s.Grants(ctx)
	want := []GrantRow{
		{ID: "g1", Project: "paper", ClientPID: 23, ClientStart: 45, Pools: "{}", Granted: time.Unix(90, 0),
			Command: []string{"test"}, Holder: "worker", Host: "loom", ClientHost: "desk", ClientPlaced: true,
			KindStored: true, Kind: "gate", Expectation: `{"Measured":true}`,
			Members: []GrantMember{{Host: "loom", Member: "cpu1", Pool: "build"}}},
		{ID: "g2", Project: "cotton", ClientPID: 34, ClientStart: 56, Pools: "{}", Granted: time.Unix(91, 0),
			Command: []string{}},
	}
	if err != nil || !reflect.DeepEqual(grants, want) {
		t.Fatalf("legacy grants: %+v, %v", grants, err)
	}
	waits, err := s.FleetWaits(ctx)
	if err != nil || len(waits) != 1 || waits[0] != (FleetWait{Request: "queue-7", Arrival: time.UnixMilli(88123)}) {
		t.Fatalf("legacy waits: %+v, %v", waits, err)
	}
	hosts, err := s.FleetHosts(ctx)
	host := FleetHost{Name: "loom", Class: "small", State: FleetHostLive, CPUs: 8, Listed: time.UnixMilli(77001)}
	if err != nil || len(hosts) != 1 || hosts[0] != host {
		t.Fatalf("legacy hosts: %+v, %v", hosts, err)
	}
	t.Logf(
		"legacy grants=%s/%s member=%s wait=%s arrival=%d host=%s unknown GPUs=%d",
		grants[0].ID,
		grants[1].ID,
		grants[0].Members[0].Member,
		waits[0].Request,
		waits[0].Arrival.UnixMilli(),
		hosts[0].Name,
		hosts[0].GPUs,
	)
}

func waitingJournal(r *fleetv1.FleetRequest, prefix string) fleet.History {
	return fleet.History{Request: r, Records: []*fleetv1.FleetRecord{
		{RecordId: prefix + "queue", Body: &fleetv1.FleetRecord_Board{Board: &fleetv1.FleetBoard{
			Generation: 3, RequestIds: []string{r.RequestId},
		}}},
		{RecordId: prefix + "wait", Body: &fleetv1.FleetRecord_Ruling{Ruling: &fleetv1.FleetRuling{
			BoardId:         prefix + "queue",
			BoardGeneration: 3,
			Explanation:     "occupied",
			Decision:        fleetv1.FleetDecision_FLEET_DECISION_HOLD,
		}}},
		{RecordId: prefix + "look", Body: &fleetv1.FleetRecord_NextLook{NextLook: &fleetv1.FleetNextLook{
			RulingId: prefix + "wait", Due: &timestamppb.Timestamp{Seconds: 140}, Explanation: "review pressure",
		}}},
		{RecordId: prefix + "hold", Body: &fleetv1.FleetRecord_Hold{Hold: &fleetv1.FleetHold{
			RulingId: prefix + "wait", NextLookId: prefix + "look", Explanation: "retain place",
		}}},
	}}
}

func activeJournal(id string) fleet.History {
	r := journalRequest(id, fleetv1.FleetWorkKind_FLEET_WORK_KIND_GATE)
	return fleet.History{Request: r, Records: []*fleetv1.FleetRecord{
		{RecordId: "board", Body: &fleetv1.FleetRecord_Board{Board: &fleetv1.FleetBoard{
			Generation: 4, RequestIds: []string{"pending", r.RequestId},
		}}},
		{RecordId: "grant", Body: &fleetv1.FleetRecord_Ruling{Ruling: &fleetv1.FleetRuling{
			BoardId:         "board",
			BoardGeneration: 4,
			Decision:        fleetv1.FleetDecision_FLEET_DECISION_GRANT,
			Explanation:     "fits",
		}}},
		{RecordId: "lease", Body: &fleetv1.FleetRecord_Lease{Lease: &fleetv1.FleetLease{
			RulingId: "grant", HolderId: "worker", GrantId: "g1", Machine: r.Origin, Resources: []string{"cpu1"},
			DeviceIds: []string{"gpu-a"}, ExclusiveHost: true, Expires: &timestamppb.Timestamp{Seconds: 180},
		}}},
		{RecordId: "running", Body: &fleetv1.FleetRecord_Attempt{Attempt: &fleetv1.FleetAttempt{
			LeaseId: "lease", GrantId: "g1", Machine: r.Origin, HolderId: "worker",
		}}},
	}}
}

func interruptedJournal() fleet.History {
	h := waitingJournal(journalRequest("interrupted", fleetv1.FleetWorkKind_FLEET_WORK_KIND_EVIDENCE_RUN), "i-")
	h.Request.Arrived.Seconds++
	machine := h.Request.Origin
	h.Records = append(h.Records, []*fleetv1.FleetRecord{
		{RecordId: "wake", Body: &fleetv1.FleetRecord_Wake{Wake: &fleetv1.FleetWake{
			NextLookId: "i-look", Explanation: "review due",
		}}},
		{
			RecordId:           "allow",
			SupersedesRecordId: "i-wait",
			Body: &fleetv1.FleetRecord_Ruling{Ruling: &fleetv1.FleetRuling{
				BoardId:         "i-queue",
				BoardGeneration: 3,
				WakeId:          "wake",
				Decision:        fleetv1.FleetDecision_FLEET_DECISION_GRANT,
				Explanation:     "pressure eased",
			}},
		},
		{RecordId: "permit", Body: &fleetv1.FleetRecord_Lease{Lease: &fleetv1.FleetLease{
			RulingId: "allow", GrantId: "g3", Machine: machine, HolderId: "test",
		}}},
		{RecordId: "first", Body: &fleetv1.FleetRecord_Attempt{Attempt: &fleetv1.FleetAttempt{
			LeaseId: "permit", GrantId: "g3", Machine: machine, HolderId: "test",
		}}},
		{RecordId: "low", Body: &fleetv1.FleetRecord_Readings{Readings: &fleetv1.FleetReadings{
			AttemptId: "first", Machine: machine, Actual: &fleetv1.FleetDimensions{RamBytes: proto.Int64(0)},
		}}},
		{RecordId: "failed", Body: &fleetv1.FleetRecord_Result{Result: &fleetv1.FleetResult{
			AttemptId: "first", Machine: machine, LeaseId: "permit", Outcome: fleetv1.FleetOutcome_FLEET_OUTCOME_FAILED,
			ExitStatus: proto.Int32(2), Explanation: "test failed",
		}}},
		{
			RecordId:           "second",
			SupersedesRecordId: "first",
			Body: &fleetv1.FleetRecord_Attempt{Attempt: &fleetv1.FleetAttempt{
				LeaseId: "permit", GrantId: "g3", Machine: machine, HolderId: "test",
			}},
		},
		{RecordId: "peak", Body: &fleetv1.FleetRecord_Readings{Readings: &fleetv1.FleetReadings{
			AttemptId:      "second",
			Machine:        machine,
			WallUsec:       proto.Int64(25),
			CpuUsec:        proto.Int64(0),
			GpuUtilization: proto.Float64(0.75),
			DeviceIds:      []string{"gpu-a"},
			Actual: &fleetv1.FleetDimensions{
				CpuCores:  proto.Float64(0),
				GpuCount:  proto.Int64(1),
				VramBytes: proto.Int64(500),
			},
		}}},
		{RecordId: "pulse", Body: &fleetv1.FleetRecord_Pulse{Pulse: &fleetv1.FleetPulse{
			AttemptId: "second", ReadingsId: "peak", Observation: "no output",
		}}},
		{RecordId: "lost", Evidence: []*fleetv1.FleetEvidence{{ArtifactId: "report", Sha256: "hash", SizeBytes: 23}},
			Body: &fleetv1.FleetRecord_Result{Result: &fleetv1.FleetResult{
				AttemptId:       "second",
				LeaseId:         "permit",
				Machine:         machine,
				Outcome:         fleetv1.FleetOutcome_FLEET_OUTCOME_INTERRUPTED,
				EffectUncertain: true,
				Explanation:     "disconnected during write",
			}}},
		{RecordId: "correction", Body: &fleetv1.FleetRecord_Feedback{Feedback: &fleetv1.FleetFeedback{
			AttemptId: "second", ReadingsId: "peak", ResultId: "lost", Explanation: "partial sample",
			Estimate: &fleetv1.FleetDimensions{VramBytes: proto.Int64(600)},
		}}},
	}...)
	return h
}

func TestFleetR1_MigrationReclaim(t *testing.T) {
	pending := journalRequest("pending", fleetv1.FleetWorkKind_FLEET_WORK_KIND_COMMAND)
	pending.Arrived.Nanos-- // Earlier than active, even though the microsecond index ties.
	want := []fleet.History{waitingJournal(pending, ""), activeJournal("active"), interruptedJournal()}
	for _, h := range want {
		for n, r := range h.Records {
			r.RequestId = h.Request.RequestId
			r.Recorded = &timestamppb.Timestamp{Seconds: 103 + int64(n)}
		}
	}
	for _, mode := range []string{"fresh", "migrated"} {
		t.Run(mode, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "journal.db")
			seedMigrated(t, path)
			if mode == "migrated" {
				seedBeforeJournal(t, path)
			}
			t.Run("save", func(t *testing.T) {
				s := openJournal(t, path)
				ctx := t.Context()
				if mode == "migrated" {
					checkBeforeJournal(t, s)
				}
				for n := len(want) - 1; n >= 0; n-- {
					h := want[n]
					if err := s.SaveFleetRequest(ctx, h.Request); err != nil {
						t.Fatal(err)
					}
					if err := s.AppendFleetRecords(
						ctx,
						fleet.Append{RequestID: h.Request.RequestId, Records: h.Records},
					); err != nil {
						t.Fatal(err)
					}
				}
			})
			s := openJournal(t, path)
			got := reclaimJournal(t, s, want)
			if mode == "migrated" {
				logReclaimedJournal(t, got)
				checkJournalFences(t, s, got)
				checkBeforeJournal(t, s)
			}
			reclaimJournal(t, s, want)
		})
	}
}

func reclaimJournal(t *testing.T, s *Store, want []fleet.History) []fleet.History {
	t.Helper()
	got, err := s.ReclaimFleet(t.Context())
	if err != nil || len(got) != len(want) {
		t.Fatalf("reclaim: %d requests, %v", len(got), err)
	}
	for n, h := range got {
		checkJournalHistory(t, h, want[n])
		pins, err := s.ReadFleetPins(t.Context(), h.Request.Keys[0])
		if err != nil || !proto.Equal(pins, want[n].Request.Pins) {
			t.Fatalf("reclaimed pins: %s, %v", pins, err)
		}
	}
	return got
}

func logReclaimedJournal(t *testing.T, got []fleet.History) {
	t.Helper()
	for _, h := range got {
		ids := make([]string, 0, len(h.Records))
		for _, r := range h.Records {
			ids = append(ids, r.RecordId)
			if sample := r.GetReadings(); sample != nil {
				logFleetPresence(t, sample.AttemptId+" actual", sample.Actual)
			}
			if result := r.GetResult(); result.GetEffectUncertain() {
				t.Logf("preserved uncertain effect: %s", result)
			}
		}
		t.Logf("reclaimed request=%s arrived=%s profile=%s records=%v", h.Request.RequestId, h.Request.Arrived,
			h.Request.Pins.Profile, ids)
	}
	t.Logf("retained active lease: %s; next look: %s", got[1].Records[2], got[0].Records[2])
}

func checkJournalFences(t *testing.T, s *Store, got []fleet.History) {
	t.Helper()
	ctx := t.Context()
	active, ended := got[1], got[2]
	reject := func(label string, h fleet.History, seq int64, records ...*fleetv1.FleetRecord) {
		t.Helper()
		err := s.AppendFleetRecords(
			ctx,
			fleet.Append{RequestID: h.Request.RequestId, ExpectedSequence: seq, Records: records},
		)
		if err == nil {
			t.Fatalf("accepted %s", label)
		}
		t.Logf("%s refused: %v", label, err)
	}
	rejectFleetDuplicate(t, "reclaimed request", s.SaveFleetRequest(ctx, active.Request))
	seq := int64(len(active.Records))
	lease := proto.CloneOf(active.Records[2])
	lease.RecordId = "duplicate"
	reject("duplicate reservation", active, seq, lease)
	late := &fleetv1.FleetRecord{RecordId: "late", RequestId: active.Request.RequestId,
		Body: &fleetv1.FleetRecord_Result{Result: &fleetv1.FleetResult{
			AttemptId: "running", LeaseId: "lease", Machine: active.Request.Origin,
			Outcome: fleetv1.FleetOutcome_FLEET_OUTCOME_SUCCEEDED, ExitStatus: proto.Int32(0),
		}}}
	reject("stale write", active, seq-1, late)
	ruling := proto.CloneOf(active.Records[1])
	ruling.RecordId = "stale-ruling"
	ruling.GetRuling().BoardGeneration--
	reject("stale board generation", active, seq, ruling)
	wake := &fleetv1.FleetRecord{RequestId: active.Request.RequestId, RecordId: "foreign",
		Body: &fleetv1.FleetRecord_Wake{Wake: &fleetv1.FleetWake{NextLookId: "look"}}}
	reject("cross-request wake", active, seq, wake)
	attempt := proto.CloneOf(active.Records[3])
	attempt.RecordId, attempt.SupersedesRecordId = "replacement", "running"
	reject("superseded attempt result", active, seq, attempt, late)
	attempt.GetAttempt().HolderId = "stranger"
	reject("wrong holder", active, seq, attempt)
	late.GetResult().Machine = &fleetv1.FleetMachine{MachineId: "loom", Incarnation: "different"}
	reject("wrong incarnation", active, seq, late)
	end := proto.CloneOf(ended.Records[len(ended.Records)-2])
	end.RecordId = "rewrite"
	end.GetResult().EffectUncertain = false
	end.GetResult().Outcome = fleetv1.FleetOutcome_FLEET_OUTCOME_SUCCEEDED
	reject("duplicate result after interruption", ended, int64(len(ended.Records)), end)
	feedback := proto.CloneOf(ended.Records[len(ended.Records)-1])
	feedback.RecordId, feedback.GetFeedback().ReadingsId = "mixed", "low"
	reject("cross-attempt readings", ended, int64(len(ended.Records)), feedback)
}
