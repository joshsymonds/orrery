package store

import (
	"database/sql"
	"errors"
	"path/filepath"
	"testing"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/joshsymonds/orrery/internal/fleet"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

func journalRequest(id string, kind fleetv1.FleetWorkKind) *fleetv1.FleetRequest {
	return &fleetv1.FleetRequest{
		RequestId: id, Arrived: &timestamppb.Timestamp{Seconds: 100, Nanos: 123456789},
		Keys: []*fleetv1.FleetWorkKey{{Repository: "paper", Kind: kind, WorkId: "42"}},
		Argv: []string{"make", "test"}, Origin: &fleetv1.FleetMachine{MachineId: "loom", Incarnation: "boot-3"},
		Minimum:  &fleetv1.FleetDimensions{CpuCores: proto.Float64(1.5), GpuCount: proto.Int64(0)},
		Estimate: &fleetv1.FleetDimensions{RamBytes: proto.Int64(2048), VramBytes: proto.Int64(0)},
		Pins: &fleetv1.FleetPins{
			Source:             fleetv1.FleetSource_FLEET_SOURCE_INSTALLED,
			DeclarationRef:     fleet.InstalledRef,
			DeclarationVersion: fleet.Version,
			Profile:            "verify-" + id,
			CodeRevision:       &fleetv1.FleetRevision{Commit: "code-" + id, Tree: "tree", Sha256: "source-" + id},
			Declaration: &fleetv1.FleetRevision{
				Commit: "config",
				Tree:   "data",
				Blob:   "manifest",
				Sha256: "decl-" + id,
			},
			LockPath:     "tool.lock",
			LockSha256:   "lock-" + id,
			ToolEntry:    "check",
			Runner:       &fleetv1.FleetComponent{Version: "v2", Sha256: "runner-" + id},
			Capabilities: &fleetv1.FleetComponent{Version: "v3", Sha256: "cap-" + id},
			Policy:       &fleetv1.FleetComponent{Version: "v4", Sha256: "policy-" + id},
		},
	}
}

func openJournal(t *testing.T, path string) *Store {
	t.Helper()
	seedMigrated(t, path)
	s, err := Open(t.Context(), path, noSync())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	return s
}

func checkJournalHistory(t *testing.T, got, want fleet.History) {
	t.Helper()
	if !proto.Equal(got.Request, want.Request) || len(got.Records) != len(want.Records) {
		t.Fatalf("got request %v (%d entries), want %v (%d entries)", got.Request, len(got.Records),
			want.Request, len(want.Records))
	}
	for n, r := range got.Records {
		if !proto.Equal(r, want.Records[n]) {
			t.Fatalf("entry %d: got %v, want %v", n+1, r, want.Records[n])
		}
	}
}

func TestFleetR1_DurablePins(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pins.db")
	seedMigrated(t, path)
	history := activeJournal("gate")
	gate := history.Request
	capture := journalRequest("evidence", fleetv1.FleetWorkKind_FLEET_WORK_KIND_CAPTURE)
	run := &fleetv1.FleetWorkKey{
		Repository: "paper",
		WorkId:     "42",
		Kind:       fleetv1.FleetWorkKind_FLEET_WORK_KIND_EVIDENCE_RUN,
	}
	capture.Keys = append(capture.Keys, run)
	repro := journalRequest("reproduction", fleetv1.FleetWorkKind_FLEET_WORK_KIND_REPRODUCTION)
	repro.Reproduces = run
	other := journalRequest("other", fleetv1.FleetWorkKind_FLEET_WORK_KIND_GATE)
	other.Keys[0].Repository = "cotton"
	gateRecords := history.Records
	gateRecords[0].GetBoard().RequestIds = []string{gate.RequestId}
	for n, record := range gateRecords {
		record.RequestId = gate.RequestId
		record.Recorded = &timestamppb.Timestamp{Seconds: 101 + int64(n)}
	}
	newLease := proto.CloneOf(gateRecords[2])
	newLease.RecordId, newLease.SupersedesRecordId = "renewed", "lease"
	newLease.Recorded.Seconds = 105
	requests := []*fleetv1.FleetRequest{gate, capture, repro, other}
	t.Run("bind", func(t *testing.T) {
		s := openJournal(t, path)
		for _, request := range requests {
			if err := s.SaveFleetRequest(t.Context(), request); err != nil {
				t.Fatal(err)
			}
		}
		if err := s.AppendFleetRecords(
			t.Context(),
			fleet.Append{RequestID: gate.RequestId, Records: gateRecords},
		); err != nil {
			t.Fatal(err)
		}
		if err := s.AppendFleetRecords(t.Context(), fleet.Append{
			RequestID:        gate.RequestId,
			ExpectedSequence: int64(len(gateRecords)),
			Records:          []*fleetv1.FleetRecord{newLease},
		}); err != nil {
			t.Fatal(err)
		}
	})
	s := openJournal(t, path)
	ctx := t.Context()
	gateRecords = append(gateRecords, newLease)
	stale := &fleetv1.FleetRecord{
		RequestId: gate.RequestId,
		RecordId:  "late",
		Recorded:  &timestamppb.Timestamp{Seconds: 106},
		Body: &fleetv1.FleetRecord_Result{Result: &fleetv1.FleetResult{
			AttemptId: "running",
			LeaseId:   "lease",
			Machine:   gate.Origin,
			Outcome:   fleetv1.FleetOutcome_FLEET_OUTCOME_SUCCEEDED,
		}},
	}
	if err := s.AppendFleetRecords(ctx, fleet.Append{
		RequestID: gate.RequestId, ExpectedSequence: int64(len(gateRecords)), Records: []*fleetv1.FleetRecord{stale},
	}); err == nil {
		t.Fatal("accepted a result from a superseded lease after reopening")
	} else {
		t.Logf("superseded gate result refused after reopen: %v", err)
	}
	changed := proto.CloneOf(gate)
	changed.Pins.Policy.Sha256 = "changed"
	changed.Arrived.Seconds++
	rejectFleetDuplicate(t, "gate pin rewrite", s.SaveFleetRequest(ctx, changed))
	conflict := journalRequest("replacement", fleetv1.FleetWorkKind_FLEET_WORK_KIND_CAPTURE)
	conflict.Keys[0].WorkId = "43"
	conflict.Keys = append(conflict.Keys, run)
	rejectFleetDuplicate(t, "superseded evidence binding", s.SaveFleetRequest(ctx, conflict))
	if _, err := s.ReadFleetPins(ctx, conflict.Keys[0]); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("part of conflicting key set survived: %v", err)
	}
	if _, err := s.ReadFleetHistory(ctx, conflict.RequestId); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("conflicting request survived: %v", err)
	}
	for _, request := range requests {
		got, err := s.ReadFleetHistory(ctx, request.RequestId)
		if err != nil {
			t.Fatal(err)
		}
		want := fleet.History{Request: request}
		if request == gate {
			want.Records = gateRecords
		}
		checkJournalHistory(t, got, want)
		for _, key := range request.Keys {
			pins, err := s.ReadFleetPins(ctx, key)
			if err != nil || !proto.Equal(pins, request.Pins) {
				t.Fatalf("%v: pins=%v, err=%v", key, pins, err)
			}
			if request == gate || key == run {
				t.Logf("saved %s pins for %s: %s", got.Request.RequestId, key, pins)
			} else {
				t.Logf("saved %s work=%s profile=%s", got.Request.RequestId, key, pins.Profile)
			}
		}
		if request == gate {
			logFleetPresence(t, "minimum", got.Request.Minimum)
			logFleetPresence(t, "estimate", got.Request.Estimate)
		}
	}
}

func logFleetPresence(t *testing.T, label string, d *fleetv1.FleetDimensions) {
	t.Helper()
	t.Logf("%s values=(%s) presence cpu=%t ram=%t gpu=%t vram=%t", label, d,
		d.CpuCores != nil, d.RamBytes != nil, d.GpuCount != nil, d.VramBytes != nil)
}
