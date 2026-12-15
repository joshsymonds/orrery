package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"slices"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetproof"
	ft "github.com/joshsymonds/orrery/internal/fleettransport"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
	"github.com/joshsymonds/orrery/internal/testreport"
)

const (
	proofDestination = v1.ProofSource_PROOF_SOURCE_DESTINATION
	proofTests       = v1.ProofSource_PROOF_SOURCE_TEST_REPORT
	proofCollector   = v1.ProofSource_PROOF_SOURCE_COLLECTOR
	proofOrigin      = v1.ProofSource_PROOF_SOURCE_ORIGIN
	proofPolicy      = v1.ProofSource_PROOF_SOURCE_POLICY
)

type workCapture struct {
	ft.WorkEvent
	facts []*v1.ProofObservation
	at    *timestamppb.Timestamp
}

func (capture *workCapture) fact(src v1.ProofSource, record string) *v1.ProofObservation {
	fence := capture.Plan.Fence
	obs := &v1.ProofObservation{
		Source:     src,
		Observed:   capture.at,
		Provenance: v1.ProofProvenance_PROOF_PROVENANCE_LIVE,
		RequestId:  fence.RequestId,
		RecordId:   record,
		LeaseId:    fence.LeaseId,
		GrantId:    fence.GrantId,
		HolderId:   fence.HolderId,
		AttemptId:  fence.AttemptId,
		Machine:    fence.Machine,
	}
	capture.facts = append(capture.facts, obs)
	return obs
}

func proofHash(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func (c *ProofCollection) recordWork(event ft.WorkEvent) {
	id := c.requests[event.Plan.Fence.GetRequestId()]
	if c.observeWork(event) != nil && c.Gap(id, proofCollector) != nil {
		c.Fail(id)
	}
}

func (c *ProofCollection) observeWork(event ft.WorkEvent) error {
	fence := event.Plan.Fence
	id := c.requests[fence.GetRequestId()]
	if id == "" {
		return nil
	}
	if !matchesProofAttempt(fence, event.Attempt) {
		return fleetproof.ErrUnavailable
	}
	capture := workCapture{WorkEvent: event, at: timestamppb.New(c.Now())}
	gap, err := capture.collect()
	if err != nil {
		return err
	}
	for _, fact := range capture.facts {
		// The same operation can be observed again during readoption. Keep
		// its first observation time, including across daemon restarts.
		identity := proto.CloneOf(fact)
		if identity.GetProcess() == nil {
			identity.Observed = nil
		}
		data, marshalErr := proto.MarshalOptions{Deterministic: true}.Marshal(identity)
		if marshalErr != nil {
			return fleetproof.ErrUnavailable
		}
		fact.ObservationId = proofHash(data)
	}
	if len(capture.facts) == 0 && gap == 0 {
		return nil
	}
	if c.RecordBatch(id, gap, capture.facts...) != nil {
		return fleetproof.ErrUnavailable
	}
	return nil
}

func (capture *workCapture) collect() (v1.ProofSource, error) {
	fence, manifest := capture.Plan.Fence, capture.Plan.Manifest
	switch {
	case capture.Owner != nil:
		return 0, capture.devices()
	case capture.Uploaded:
		capture.inputs(proofOrigin)
	case capture.Pulse != nil:
		return 0, capture.progress()
	case capture.Receipt != nil:
		return capture.received(manifest)
	case capture.LateDigest != "":
		capture.acceptance("result-"+capture.LateDigest, true, false)
	case capture.Result != nil:
		if capture.Result.RequestId != fence.RequestId || capture.Result.GetResult().GetAttemptId() != fence.AttemptId {
			return 0, fleetproof.ErrUnavailable
		}
		capture.acceptance(capture.Result.RecordId, false, capture.Result.GetResult().EffectUncertain)
	case capture.Cleanup != nil:
		if !capture.Release.GetLease().GetReleased() || capture.Release.SupersedesRecordId != fence.LeaseId {
			return proofCollector, nil
		}
		capture.fact(proofCollector, capture.Release.RecordId).Fact = &v1.ProofObservation_Cleanup{
			Cleanup: &v1.ProofCleanup{
				WorktreeRemoved: proto.Bool(
					capture.Cleanup.WorkspaceRemoved,
				),
				LeaseReleased:     proto.Bool(true),
				CollectionPending: proto.Bool(capture.Cleanup.Collection == nil),
			},
		}
	case capture.Interrupted:
		capture.fact(proofCollector, fence.AttemptId).Fact = &v1.ProofObservation_Cleanup{
			Cleanup: &v1.ProofCleanup{CollectionPending: proto.Bool(!capture.Collected)},
		}
		return proofCollector, nil
	default:
		return 0, fleetproof.ErrUnavailable
	}
	return 0, nil
}

func (capture *workCapture) progress() error {
	fence := capture.Plan.Fence
	sample := capture.Pulse
	if !capture.scoped(sample) {
		return fleetproof.ErrUnavailable
	}
	process := &v1.ProofProcess{ProcessId: sample.ProcessScopeId, CpuUsec: sample.CpuUsec}
	if capture.Cursor != nil {
		total := capture.Cursor.StdoutOffset + capture.Cursor.StderrOffset + capture.Cursor.DiagnosticOffset
		if total >= 0 {
			process.ProgressUnit = "bytes"
			process.ProgressUnits = proto.Uint64(uint64(total))
		}
	}
	if progress := sample.Progress; progress != nil {
		if progress.OutputBytes != nil && *progress.OutputBytes >= 0 {
			process.ProgressUnit = "bytes"
			process.ProgressUnits = proto.Uint64(uint64(*progress.OutputBytes))
		}
		if progress.StallUsec != nil {
			process.Stalled = proto.Bool(*progress.StallUsec > 0)
		}
	}
	fact := capture.fact(proofDestination, fence.AttemptId)
	if sample.ExecutionEnd.IsValid() {
		fact.Observed = sample.ExecutionEnd
	}
	fact.Fact = &v1.ProofObservation_Process{Process: process}
	return nil
}

func (capture *workCapture) scoped(sample *fv.FleetReadings) bool {
	fence := capture.Plan.Fence
	return sample.GetAttemptId() == fence.AttemptId && proto.Equal(sample.Machine, fence.Machine)
}

func (capture *workCapture) acceptance(record string, late, uncertain bool) {
	effect := &v1.ProofAcceptance{
		ResultId:        record,
		Accepted:        proto.Bool(!late && !uncertain),
		Late:            proto.Bool(late),
		EffectUncertain: proto.Bool(uncertain),
	}
	if effect.GetAccepted() {
		effect.EffectId = record
	}
	capture.fact(proofOrigin, record).Fact = &v1.ProofObservation_Acceptance{Acceptance: effect}
}

func (capture *workCapture) devices() error {
	owner, fence := capture.Owner, capture.Plan.Fence
	if !owner.Freshness.Authenticated || !proto.Equal(owner.Machine, fence.Machine) {
		return fleetproof.ErrUnavailable
	}
	for _, physical := range owner.Devices {
		if !slices.Contains(capture.Plan.Manifest.GetDeviceIds(), physical.ID) {
			continue
		}
		if !physical.Freshness.Authenticated || capture.at.AsTime().Before(physical.Freshness.ObservedAt) ||
			!capture.at.AsTime().Before(physical.Freshness.ValidUntil) {
			return fleetproof.ErrUnavailable
		}
		device := &v1.ProofDevice{
			DeviceId:   physical.ID,
			Family:     physical.GPU,
			Icd:        physical.ICD,
			Authorized: proto.Bool(true),
		}
		if digest, err := hex.DecodeString(physical.Fork); err == nil && len(digest) == sha256.Size {
			device.ForkSha256 = physical.Fork
			if capture.Fork != "" {
				device.ForkVerified = proto.Bool(physical.Fork == capture.Fork)
			}
		}
		observeHeap(owner, physical, device)
		fact := capture.fact(proofDestination, fence.AttemptId)
		fact.ValidUntil = timestamppb.New(physical.Freshness.ValidUntil)
		fact.Fact = &v1.ProofObservation_Device{Device: device}
	}
	return nil
}

func (capture *workCapture) transfer(src v1.ProofSource, record, kind, direction string, ref *fv.FleetEvidence) {
	capture.fact(src, record).Fact = &v1.ProofObservation_Artifact{
		Artifact: &v1.ProofArtifact{
			Kind:        kind,
			Direction:   direction,
			Evidence:    ref,
			Permitted:   proto.Bool(true),
			Transferred: proto.Bool(true),
			Verified:    proto.Bool(true),
		},
	}
}

func (capture *workCapture) inputs(src v1.ProofSource) {
	for _, file := range capture.Plan.Manifest.GetPortableInputs() {
		blob := file.GetContent()
		if blob == nil {
			continue
		}
		// Attempt references are optional. Preserve the actual uploaded
		// digest even if the grant journal did not name the file.
		ref := &fv.FleetEvidence{ArtifactId: "input-" + blob.Sha256, Sha256: blob.Sha256, SizeBytes: blob.SizeBytes}
		for _, named := range capture.Attempt.Evidence {
			if named.GetSha256() == blob.Sha256 && named.GetSizeBytes() == blob.SizeBytes {
				ref = named
				break
			}
		}
		capture.transfer(src, capture.Attempt.RecordId, "input", "outbound", ref)
		if src == proofDestination && capture.Receipt.Readings.ExecutionStart.IsValid() {
			// At this checkpoint the worker has verified the installed inputs.
			capture.facts[len(capture.facts)-1].Observed = capture.Receipt.Readings.ExecutionStart
		}
	}
}

func (capture *workCapture) received(manifest *wire.Manifest) (v1.ProofSource, error) {
	receipt, fence := capture.Receipt, capture.Plan.Fence
	digest, err := ft.ReceiptSHA256(fence, receipt)
	if err != nil || !capture.scoped(receipt.Readings) || receipt.Result.GetAttemptId() != fence.AttemptId ||
		receipt.Result.LeaseId != fence.LeaseId ||
		!proto.Equal(receipt.Result.Machine, fence.Machine) {
		return 0, fleetproof.ErrUnavailable
	}
	record := "result-" + digest
	invocation, err := fleetproof.InvocationDigest(manifest.Argv)
	if err != nil {
		return 0, fleetproof.ErrUnavailable
	}
	src := proofDestination
	if capture.Verified {
		src = proofCollector
	} else {
		capture.inputs(proofDestination)
		execution := &v1.ProofDestination{
			Pins:             manifest.Pins,
			WorktreeSha256:   receipt.InstalledTreeSha256,
			BaseCommit:       receipt.Base.GetCommit(),
			InvocationSha256: invocation,
			Started:          receipt.Readings.ExecutionStart,
			Ended:            receipt.Readings.ExecutionEnd,
			Measured:         receipt.Readings,
			Outcome:          receipt.Result.Outcome,
			ExitStatus:       receipt.Result.ExitStatus,
			ProcessId:        receipt.Readings.ProcessScopeId,
		}
		if len(manifest.PortableInputs) == 1 {
			execution.InputSha256 = manifest.PortableInputs[0].Content.GetSha256()
		}
		capture.fact(src, record).Fact = &v1.ProofObservation_Destination{Destination: execution}
	}
	if capture.Late {
		return 0, nil
	}
	return capture.artifacts(src, record, invocation)
}

func (capture *workCapture) artifacts(src v1.ProofSource, record, invocation string) (v1.ProofSource, error) {
	receipt := capture.Receipt
	report := capture.Plan.Manifest.Gate.GetReport()
	found := false
	for _, artifact := range receipt.Artifacts {
		if artifact.GetOutput() == nil || artifact.GetEvidence() == nil {
			return src, nil
		}
		kind := "output"
		if artifact.Output.Dump {
			kind = "dump"
		} else if report != "" && artifact.Output.Path == report {
			kind = "report"
			if capture.Verified {
				tests, valid := checkedProofReport(artifact.Evidence, capture.Report)
				if !valid || found {
					return proofTests, nil
				}
				tests.InvocationSha256, tests.ExitStatus = invocation, receipt.Result.ExitStatus
				capture.fact(proofTests, record).Fact = &v1.ProofObservation_Workload{Workload: tests}
				found = true
			}
		}
		capture.transfer(src, record, kind, "return", artifact.Evidence)
	}
	if capture.Verified && report != "" && !found {
		return proofTests, nil
	}
	return 0, nil
}

func checkedProofReport(ref *fv.FleetEvidence, data []byte) (*v1.ProofWorkload, bool) {
	if len(data) == 0 || ref.GetSizeBytes() != int64(len(data)) || ref.Sha256 != proofHash(data) {
		return nil, false
	}
	format := testreport.FormatGoTestJSON
	if bytes.HasPrefix(bytes.TrimSpace(data), []byte("<")) {
		format = testreport.FormatJUnit
	}
	tests, err := testreport.Read(format, data)
	if err != nil || len(tests) == 0 {
		return nil, false
	}
	counts := map[string]uint64{}
	for _, test := range tests {
		counts[test.Outcome]++
	}
	return &v1.ProofWorkload{
		Report:  ref,
		Passed:  proto.Uint64(counts["pass"]),
		Failed:  proto.Uint64(counts["fail"]),
		Skipped: proto.Uint64(counts["skip"]),
	}, true
}

// observeRefusal is private to the broker's synthetic, non-executable
// relocation stream. A transport failure is never evidence of denial.
func (c *ProofCollection) observeRefusal(request string, history fleet.History) error {
	id := c.requests[request]
	if id == "" || history.Request.GetRequestId() != request || !history.Request.OriginOnly ||
		len(history.Records) == 0 {
		return fleetproof.ErrUnavailable
	}
	for _, rec := range history.Records {
		if rec.GetAttempt() != nil || rec.GetLease() != nil || rec.GetResult() != nil {
			return c.policyGap(id)
		}
	}
	ruling := history.Records[len(history.Records)-1]
	if ruling.RequestId != request || ruling.GetRuling().GetDecision() != fv.FleetDecision_FLEET_DECISION_DECLINE {
		return c.policyGap(id)
	}
	denial := &v1.ProofDenial{
		RelocationId:        request,
		PolicySha256:        history.Request.Pins.GetPolicy().GetSha256(),
		SiteBound:           proto.Bool(true),
		SyntheticInput:      proto.Bool(true),
		RelocationRequested: proto.Bool(true),
		Denied:              proto.Bool(true),
		Fallback:            proto.Bool(false),
		Transferred:         proto.Bool(false),
		OutputEscaped:       proto.Bool(false),
		DumpEscaped:         proto.Bool(false),
	}
	if c.Record(
		id,
		&v1.ProofObservation{
			ObservationId: proofHash([]byte(request + "\x00" + ruling.RecordId)),
			Source:        proofPolicy,
			Provenance:    v1.ProofProvenance_PROOF_PROVENANCE_LIVE,
			Observed:      timestamppb.New(c.Now()),
			RequestId:     request,
			RecordId:      ruling.RecordId,
			Fact:          &v1.ProofObservation_Denial{Denial: denial},
		},
	) != nil {
		return fleetproof.ErrUnavailable
	}
	return nil
}

func observeHeap(owner *fleet.Observation, d fleet.Device, device *v1.ProofDevice) {
	for _, h := range owner.Heaps {
		if slices.Contains(d.HeapIDs, h.ID) {
			device.HeapId, device.HeapKind, device.FreeBytes = h.ID, string(h.Kind), h.FreeBytes
			device.UsableBytes = h.TotalBytes
			if h.LimitBytes != nil && h.TotalBytes != nil && *h.LimitBytes < *h.TotalBytes {
				device.UsableBytes = h.LimitBytes
			}
			break
		}
	}
}

func matchesProofAttempt(fence *wire.Fence, record *fv.FleetRecord) bool {
	attempt := record.GetAttempt()
	return fence.GetAttemptId() != "" &&
		record.GetRecordId() == fence.AttemptId &&
		record.RequestId == fence.RequestId &&
		attempt.GetLeaseId() == fence.LeaseId &&
		attempt.GetGrantId() == fence.GrantId &&
		attempt.GetHolderId() == fence.HolderId &&
		proto.Equal(attempt.GetMachine(), fence.Machine)
}

func (c *ProofCollection) policyGap(id string) error {
	if c.Gap(id, proofPolicy) != nil {
		return fleetproof.ErrUnavailable
	}
	return nil
}
