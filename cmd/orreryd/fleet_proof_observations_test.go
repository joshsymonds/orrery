package main

import (
	"errors"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetproof"
	ft "github.com/joshsymonds/orrery/internal/fleettransport"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
)

func TestFleetR12_ProofWorkSources(t *testing.T) {
	ctx := t.Context()
	c, cursor := proofCursorFixture(t, t.TempDir())
	machine := &fv.FleetMachine{MachineId: "worker", Incarnation: "boot"}
	f := &wire.Fence{
		RequestId:       "req",
		BoardId:         "board",
		BoardGeneration: proto.Uint64(1),
		RulingId:        "rule",
		GrantId:         "grant",
		HolderId:        "holder",
		LeaseId:         "lease",
		AttemptId:       "attempt",
		Machine:         machine,
		ManifestSha256:  proofHash([]byte("manifest")),
	}
	attempt := &fv.FleetRecord{
		RecordId:  f.AttemptId,
		RequestId: f.RequestId,
		Body: &fv.FleetRecord_Attempt{
			Attempt: &fv.FleetAttempt{Machine: machine, GrantId: f.GrantId, HolderId: f.HolderId, LeaseId: f.LeaseId},
		},
	}
	manifest := &wire.Manifest{
		Argv:      []string{"check"},
		Gate:      &wire.Gate{Report: "reports/check.xml"},
		DeviceIds: []string{"gpu"},
	}
	emit := func(event ft.WorkEvent) {
		t.Helper()
		event.Plan = ft.Plan{Fence: f, Manifest: manifest}
		event.Attempt = attempt
		proofCheck(t, c.observeWork(event))
		proofNext(t, cursor)
	}
	fresh := fleet.Freshness{Authenticated: true, ObservedAt: c.Now(), ValidUntil: c.ValidUntil()}
	fork := proofHash([]byte("fork"))
	emit(
		ft.WorkEvent{
			Owner: &fleet.Observation{
				Machine:   machine,
				Freshness: fresh,
				Devices:   []fleet.Device{{ID: "gpu", Fork: fork, ICD: "vulkan", Freshness: fresh}},
			},
			Fork: fork,
		},
	)
	readings := &fv.FleetReadings{
		Machine:        machine,
		AttemptId:      f.AttemptId,
		ProcessScopeId: "scope",
		CpuUsec:        proto.Int64(8),
		ExecutionStart: timestamppb.New(c.Now().Add(-time.Second)),
		ExecutionEnd:   timestamppb.New(c.Now()),
		Progress:       &fv.FleetProgress{OutputBytes: proto.Int64(23)},
	}
	emit(ft.WorkEvent{Pulse: readings})
	data := []byte(
		`<testsuite name="suite"><testcase name="ok"/><testcase name="fail"><failure/></testcase><testcase name="skip"><skipped/></testcase></testsuite>`,
	)
	ref := &fv.FleetEvidence{ArtifactId: "report", SizeBytes: int64(len(data)), Sha256: proofHash(data)}
	result := &fv.FleetResult{
		AttemptId:  f.AttemptId,
		LeaseId:    f.LeaseId,
		Machine:    machine,
		Outcome:    fv.FleetOutcome_FLEET_OUTCOME_FAILED,
		ExitStatus: proto.Int32(1),
	}
	receipt := &wire.Receipt{
		Readings: readings,
		Result:   result,
		Base:     &fv.FleetRevision{Commit: "base"},
		Artifacts: []*wire.Artifact{
			{Output: &wire.Output{Path: manifest.Gate.Report, Delivery: wire.Delivery_DELIVERY_RETURN}, Evidence: ref},
		},
	}
	manifest.PortableInputs = []*wire.File{{Content: &wire.Blob{Sha256: proofHash([]byte("bytes")), SizeBytes: 5}}}
	emit(ft.WorkEvent{Uploaded: true})
	emit(ft.WorkEvent{Receipt: receipt})
	emit(ft.WorkEvent{Receipt: receipt, Verified: true, Report: data})
	reports, err := cursor.Sources.Tests(ctx, proofExercise)
	proofCheck(t, err)
	if len(reports) != 1 {
		t.Fatalf("reports %d", len(reports))
	}
	report := reports[0].GetWorkload()
	if report.GetPassed() != 1 || report.GetFailed() != 1 || report.GetSkipped() != 1 ||
		!proto.Equal(report.Report, ref) {
		t.Fatal("incorrect report", report)
	}
	dest, err := cursor.Sources.Destination(ctx, proofExercise)
	proofCheck(t, err)
	if len(dest) != 5 || !dest[0].GetDevice().GetForkVerified() || dest[1].GetProcess().GetProgressUnits() != 23 ||
		!proto.Equal(dest[3].GetDestination().GetMeasured(), readings) ||
		dest[3].GetDestination().BaseCommit != "base" ||
		dest[3].RecordId != reports[0].RecordId {
		t.Fatal("incomplete destination facts", dest)
	}
	collector, err := cursor.Sources.Collector(ctx, proofExercise)
	proofCheck(t, err)
	if len(collector) != 1 || !proto.Equal(collector[0].GetArtifact(), dest[4].GetArtifact()) ||
		collector[0].GetArtifact().Direction != "return" {
		t.Fatal("transfer mismatch")
	}
	emit(
		ft.WorkEvent{
			Result: &fv.FleetRecord{
				RecordId:  reports[0].RecordId,
				RequestId: f.RequestId,
				Body:      &fv.FleetRecord_Result{Result: result},
			},
		},
	)
	emit(ft.WorkEvent{LateDigest: proofHash([]byte("late"))})
	origin, err := cursor.Sources.Origin(ctx, proofExercise)
	proofCheck(t, err)
	if len(origin) != 3 || origin[0].GetArtifact().GetDirection() != "outbound" ||
		!proto.Equal(origin[0].GetArtifact(), dest[2].GetArtifact()) ||
		!origin[1].GetAcceptance().GetAccepted() ||
		!origin[2].GetAcceptance().GetLate() ||
		origin[2].GetAcceptance().GetAccepted() {
		t.Fatal("late acceptance", origin)
	}
	probe := fleet.History{
		Request: &fv.FleetRequest{
			RequestId:  "probe",
			OriginOnly: true,
			Pins:       &fv.FleetPins{Policy: &fv.FleetComponent{Sha256: fork}},
		},
		Records: []*fv.FleetRecord{
			{
				RequestId: "probe",
				RecordId:  "decline",
				Body: &fv.FleetRecord_Ruling{
					Ruling: &fv.FleetRuling{Decision: fv.FleetDecision_FLEET_DECISION_DECLINE},
				},
			},
		},
	}
	proofCheck(t, c.observeRefusal("probe", probe))
	proofNext(t, cursor)
	denied, err := cursor.Sources.Policy(ctx, proofExercise)
	proofCheck(t, err)
	if len(denied) != 1 || !denied[0].GetDenial().GetSiteBound() || !denied[0].GetDenial().GetDenied() ||
		denied[0].GetDenial().GetTransferred() {
		t.Fatal("denial lost")
	}
	for _, bad := range [][]byte{append([]byte("X"), data[1:]...), nil} {
		emit(ft.WorkEvent{Receipt: receipt, Verified: true, Report: bad})
		retained, readErr := cursor.Sources.Tests(ctx, proofExercise)
		if !errors.Is(readErr, fleetproof.ErrUnpublished) || len(retained) != 1 ||
			!proto.Equal(retained[0], reports[0]) {
			t.Fatal("bad evidence accepted or prior report lost")
		}
	}
	emit(ft.WorkEvent{Interrupted: true})
	pending, err := cursor.Sources.Collector(ctx, proofExercise)
	if !errors.Is(err, fleetproof.ErrUnpublished) || len(pending) != 2 ||
		!pending[1].GetCleanup().GetCollectionPending() {
		t.Fatal("lost pending collection", err)
	}
	t.Logf(
		"checked matching reports=%d passed=%d failed=%d skipped=%d hash=%s, changed and absent refused=2, site-bound refusals=%d, late rejection and interrupted collection retained",
		len(reports),
		report.GetPassed(),
		report.GetFailed(),
		report.GetSkipped(),
		ref.Sha256,
		len(denied),
	)
}
