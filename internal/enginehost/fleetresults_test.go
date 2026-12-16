package enginehost

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/joshsymonds/orrery/internal/fleet"

	ft "github.com/joshsymonds/orrery/internal/fleettransport"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/testreport"
)

func returnBlob(text string) *wire.Blob {
	return &wire.Blob{SizeBytes: int64(len(text)), Sha256: fmt.Sprintf("%x", sha256.Sum256([]byte(text)))}
}
func (x *dispatchFixture) seal(t *testing.T) {
	t.Helper()
	f := x.work.Reservation.Use.Attempt
	fence := &wire.Fence{
		RequestId:       f.RequestID,
		AttemptId:       f.AttemptID,
		LeaseId:         f.LeaseID,
		GrantId:         f.GrantID,
		HolderId:        f.HolderID,
		Machine:         f.Machine,
		BoardGeneration: proto.Uint64(7),
		BoardId:         "board",
		RulingId:        "ruling",
		ManifestSha256:  returnBlob("manifest").Sha256,
	}
	result := &fv.FleetResult{
		AttemptId:  f.AttemptID,
		Machine:    f.Machine,
		LeaseId:    f.LeaseID,
		ExitStatus: proto.Int32(75),
		Outcome:    fv.FleetOutcome_FLEET_OUTCOME_FAILED,
	}
	sample := &fv.FleetReadings{
		AttemptId: f.AttemptID,
		Machine:   f.Machine,
		CpuUsec:   proto.Int64(77),
		WallUsec:  proto.Int64(45),
		Actual:    &fv.FleetDimensions{RamBytes: proto.Int64(2048)},
	}
	receipt := &wire.Receipt{
		Result:     result,
		Readings:   sample,
		Stdout:     returnBlob("prefix-output"),
		Stderr:     returnBlob("errors"),
		Diagnostic: returnBlob(""),
	}
	x.files = map[string]string{"tests": reportGoTestJSON, "dump": "redacted dump"}
	evidence := make([]*fv.FleetEvidence, 0, 2)
	for _, id := range []string{"tests", "dump"} {
		blob := returnBlob(x.files[id])
		ref := &fv.FleetEvidence{ArtifactId: id, Sha256: blob.Sha256, SizeBytes: blob.SizeBytes}
		evidence = append(evidence, ref)
		output := &wire.Output{Delivery: wire.Delivery_DELIVERY_RETURN, Path: reportPath}
		if id == "dump" {
			output.Dump = true
			output.Path = "core.dump"
		}
		receipt.Artifacts = append(receipt.Artifacts, &wire.Artifact{Output: output, Evidence: ref})
	}
	digest, err := ft.ReceiptSHA256(fence, receipt)
	if err != nil {
		t.Fatal(err)
	}
	x.committed = ft.Committed{
		Fence:   fence,
		Receipt: receipt,
		Result: &fv.FleetRecord{
			RequestId: f.RequestID,
			RecordId:  "result-" + digest,
			Body:      &fv.FleetRecord_Result{Result: result},
			Evidence:  evidence,
		},
		Readings: &fv.FleetRecord{
			RequestId: f.RequestID,
			RecordId:  "readings-" + digest,
			Body:      &fv.FleetRecord_Readings{Readings: sample},
		},
	}
}
func (x *dispatchFixture) ReplayResult(ctx context.Context, _ ft.Key, o ft.Observer) error {
	for _, chunk := range []struct {
		channel wire.Channel
		text    string
	}{{wire.Channel_CHANNEL_STDOUT, "prefix-output"}, {wire.Channel_CHANNEL_STDERR, "errors"}} {
		channel, text := chunk.channel, chunk.text
		if err := o.Progress(
			ctx,
			x.committed.Fence,
			&wire.Progress{Channel: channel, Redacted: []byte(text)},
		); err != nil {
			return err
		}
	}
	return nil
}
func (x *dispatchFixture) OpenResult(_ context.Context, _ ft.Key, id string) (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader(x.files[id])), nil
}
func (x *dispatchFixture) read(t *testing.T) (gateResult, error) {
	t.Helper()
	return x.readBound(t, nil)
}

// readBound imports the committed return through the production path. A non-nil bind is the reviewed binding that runs before
// any evidence is accepted.
func (x *dispatchFixture) readBound(
	t *testing.T,
	bind func(context.Context, ReviewedImported) error,
) (gateResult, error) {
	t.Helper()
	f := x.work.Reservation.Use.Attempt
	o := observeFleet(gateRun{}, f, 4)
	o.bind = bind
	return o.importResult(
		t.Context(),
		x.dispatch,
		x.committed,
		grants.Grant{ID: f.GrantID},
		gatePlan{
			started: commandTestTime(),
			report:  testreport.Declaration{Path: reportPath, Format: testreport.FormatGoTestJSON},
		},
	)
}
func TestFleetR9_VerifiedReturn(t *testing.T) {
	t.Run("report-parsing-dump-and-offsets", func(t *testing.T) {
		x := newDispatchFixture(t)
		result, err := x.read(t)
		if err != nil {
			t.Fatal(err)
		}
		end := commandEndOf(result, nil, true, nil)
		if result.Exit != 75 || string(end.Stdout) != "tput" || end.StdoutFrom != 9 || end.StderrFrom != 2 ||
			result.Cost == nil ||
			result.Cost.CPUUsec != 77 ||
			result.Cost.PeakBytes != 2048 ||
			len(result.execution.Dumps) != 1 ||
			result.execution.Dumps[0].Sha256 != returnBlob("redacted dump").Sha256 {
			t.Fatalf("wrong execution result: %+v", result)
		}
		db, _ := openStore(t)
		history := x.state.Histories[0]
		request := history.Request
		request.Arrived = timestamppb.New(commandTestTime())
		request.Keys = []*fv.FleetWorkKey{
			{Repository: "repo", Kind: fv.FleetWorkKind_FLEET_WORK_KIND_GATE, WorkId: "work"},
		}
		request.Pins = &fv.FleetPins{
			Profile:            "selected",
			CodeRevision:       &fv.FleetRevision{Commit: "code", Sha256: "digest"},
			Declaration:        &fv.FleetRevision{Commit: "code", Sha256: "digest", Blob: "blob"},
			Source:             fv.FleetSource_FLEET_SOURCE_PROJECT,
			DeclarationVersion: 1,
			Runner:             paperComponent("runner"),
			Capabilities:       paperComponent("tool"),
			Policy:             paperComponent("policy"),
		}
		if err = db.SaveFleetRequest(t.Context(), request); err != nil {
			t.Fatal(err)
		}
		records := append(slices.Clone(history.Records), x.committed.Readings, x.committed.Result)
		if err = db.AppendFleetRecords(
			t.Context(),
			fleet.Append{RequestID: request.RequestId, Records: records},
		); err != nil {
			t.Fatal(err)
		}
		dir := t.TempDir()
		reportWriteFile(t, filepath.Join(dir, reportPath), "stale local report")
		run := gateRun{
			Host:   gateTestHost(),
			Gate:   reportGateName,
			Dir:    dir,
			Ledger: gateLedger{ledger: db, now: commandTestTime},
		}
		course := gateCourse{run: run, req: costLedgerRequest(grants.KindStepGate, x.work.Binding.Argv)}
		course.req.Repository = "repo"
		saved, err := course.end(t.Context(), result, nil)
		if err != nil {
			t.Fatal(err)
		}
		requireReportRun(t, db, saved, reportTests())
		stored, err := db.ReadFleetHistory(t.Context(), request.RequestId)
		if err != nil || len(stored.Records) != len(records) {
			t.Fatalf("duplicate execution records: %d %v", len(stored.Records), err)
		}
	})
	t.Run("capture-artifact-digests", func(t *testing.T) {
		x := newDispatchFixture(t)
		result, err := x.read(t)
		if err != nil {
			t.Fatal(err)
		}
		capture := evidenceCapture{blobs: evidenceBlobs{dir: t.TempDir()}}
		artifacts, err := capture.keepFleetFiles([]string{reportPath, "not-returned"}, result.fleetFiles)
		if err != nil || len(artifacts) != 2 || artifacts[0].Hash != returnBlob(reportGoTestJSON).Sha256 ||
			artifacts[0].State != artifactKept ||
			artifacts[1].State != artifactMissing {
			t.Fatalf("capture artifacts: %+v %v", artifacts, err)
		}
	})
	t.Run("wrong-hash", func(t *testing.T) {
		x := newDispatchFixture(t)
		x.files["tests"] = "X" + reportGoTestJSON[1:]
		if got, err := x.read(t); err == nil || got.fleetFiles != nil {
			t.Fatal("corrupt report accepted")
		}
		x.seal(t)
		x.committed.Receipt.Stdout.Sha256 = returnBlob("wrong").Sha256
		if _, err := x.read(t); err == nil {
			t.Fatal("changed receipt accepted")
		}
	})
	t.Run("withheld-dump", func(t *testing.T) {
		x := newDispatchFixture(t)
		x.committed.Receipt.Artifacts[1].Output.Delivery = wire.Delivery_DELIVERY_LOCAL
		if _, err := verifiedFiles(t.Context(), x.dispatch, x.committed); err == nil {
			t.Fatal("local dump escaped")
		}
	})
	t.Run("limit-and-cancellation", func(t *testing.T) {
		x := newDispatchFixture(t)
		r := x.committed.Receipt
		r.Result.ExitStatus = nil
		r.Result.Outcome = fv.FleetOutcome_FLEET_OUTCOME_INTERRUPTED
		r.TimedOut = true
		o := observeFleet(gateRun{}, x.work.Reservation.Use.Attempt, 32)
		first, err := o.gateResult(r, grants.Grant{}, gatePlan{}, map[string][]byte{})
		if err != nil || commandEndOf(first, nil, true, nil).State != commandLimit {
			t.Fatal("limit lost")
		}
		r.TimedOut = false
		r.Result.Outcome = fv.FleetOutcome_FLEET_OUTCOME_CANCELLED
		second, err := o.gateResult(r, grants.Grant{}, gatePlan{}, map[string][]byte{})
		if err != nil || commandEndOf(second, nil, true, nil).State != commandStopped {
			t.Fatal("cancel lost")
		}
	})
}

// TestFleetR9_VerifiedReturnBindsBeforeEvidence checks the production import of a reviewed return: the binding sees the exact
// verified bytes and digest before any evidence is accepted, and a refused binding returns no evidence at all.
func TestFleetR9_VerifiedReturnBindsBeforeEvidence(t *testing.T) {
	t.Run("refused-binding-accepts-no-evidence", func(t *testing.T) {
		x := newDispatchFixture(t)
		refused := errors.New("binding refused")
		calls := 0
		got, err := x.readBound(t, func(context.Context, ReviewedImported) error {
			calls++
			return refused
		})
		if !errors.Is(err, refused) || calls != 1 || got.fleetFiles != nil || got.committedResult != "" {
			t.Fatalf(
				"refused binding: err=%v calls=%d files=%v result=%q",
				err,
				calls,
				got.fleetFiles,
				got.committedResult,
			)
		}
	})
	t.Run("accepted-binding-sees-verified-return", func(t *testing.T) {
		x := newDispatchFixture(t)
		var seen ReviewedImported
		calls := 0
		got, err := x.readBound(t, func(_ context.Context, imported ReviewedImported) error {
			calls++
			seen = imported
			return nil
		})
		if err != nil || calls != 1 {
			t.Fatalf("accepted binding: err=%v calls=%d", err, calls)
		}
		digest, err := ft.ReceiptSHA256(x.committed.Fence, x.committed.Receipt)
		if err != nil || seen.Digest != digest || got.committedResult != x.committed.Result.GetRecordId() ||
			string(seen.Files[reportPath]) != reportGoTestJSON || len(got.fleetFiles) != len(seen.Files) {
			t.Fatalf(
				"bound return differs: digest=%q err=%v files=%d committed=%q",
				seen.Digest,
				err,
				len(seen.Files),
				got.committedResult,
			)
		}
	})
}
