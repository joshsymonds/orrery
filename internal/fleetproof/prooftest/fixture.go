// Package prooftest builds invented evidence for tests only. It has no live
// dependencies and must not be imported by controller or verifier code.
package prooftest

import (
	"crypto/sha256"
	"fmt"
	"slices"
	"testing"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// Shared invented identities and exercise clock offsets.
const (
	Synthetic = v1.ProofProvenance_PROOF_PROVENANCE_SYNTHETIC
	DeviceID  = "device-a"
	leaseID   = "lease"
	attemptID = "attempt"
	resultID  = "result"

	// Seconds on the invented timeline shared by the independent sources.
	boardAt         = 4
	grantAt         = 5
	leaseAt         = 6
	startAt         = 7
	DeviceAt        = 8
	endAt           = 9
	resultAt        = 10
	returnAt        = 11
	releaseRulingAt = 12
	releaseAt       = 13
	cleanupAt       = 14
	snapshotAt      = 18
	expiryAt        = 19
	sealedAt        = 20

	wallUsec    = (endAt - startAt) * 1_000_000
	cpuUsec     = 1_000_000
	cpuShare    = float64(cpuUsec) / wallUsec
	coreFloor   = 0.25
	peakRAM     = 1 << 28
	peakVRAM    = 1 << 27
	utilization = 0.75
	heapNeed    = 1 << 30
	usableHeap  = 2 << 30
	passes      = 3
	reportBytes = 128
)

// FourSlots returns a fresh synthetic seed, not a complete live proof. It has
// one successful remote occurrence per slot on a common board. Tests can add
// further workloads, loss, denials and pressure or damage individual joins.
func FourSlots(tb testing.TB) *v1.FleetExercise {
	tb.Helper()
	exercise := &v1.FleetExercise{
		Version: 1, ExerciseId: "exercise-amber", ReceiptId: "receipt-amber", Provenance: Synthetic,
		Scenario: &v1.FleetScenarioRef{Version: 1, ScenarioId: "quartet"}, Started: At(0), Ended: At(sealedAt),
		Exercised: &v1.ProofTuple{
			Installation:   component("installation"),
			Deployment:     component("deployment"),
			ScenarioSha256: Digest("quartet"),
			Releases: []*v1.ProofRelease{{ChangeId: "release-a", Release: component("release"),
				DeliveredCommit: object("release"), DeployedCommit: object("release")}},
		},
	}
	slots := []string{"amber", "blue", "coral", "jade"}
	requests := make([]string, len(slots))
	for index, slot := range slots {
		requests[index] = "request-" + slot
	}
	for index, workload := range []string{"oracle", "strict", "check", "command"} {
		profile := Declaration(slots[index], workload)
		history := occurrence(profile, requests[index], requests)
		exercise.Exercised.Profiles = append(exercise.Exercised.Profiles, profile)
		exercise.Histories = append(exercise.Histories, history)
		exercise.Observations = append(exercise.Observations, observations(profile, history)...)
	}
	return exercise
}

// At returns an instant on the invented exercise clock.
func At(second int64) *timestamppb.Timestamp {
	return &timestamppb.Timestamp{Seconds: second}
}

// Digest hashes an invented fixture label.
func Digest(label string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(label))) }

func object(label string) string { return Digest(label)[:40] }

func component(label string) *fv.FleetComponent {
	return &fv.FleetComponent{Version: "v1", Sha256: Digest(label)}
}

func revision(label string) *fv.FleetRevision {
	return &fv.FleetRevision{Commit: object(label), Tree: object(label + "-tree"),
		Blob: object(label + "-blob"), Sha256: Digest(label)}
}

// Declaration builds an invented workload profile.
func Declaration(slot, workload string) *v1.ProofProfile {
	profile := &v1.ProofProfile{
		Slot:             slot,
		ProjectId:        "project-" + slot,
		WorkloadId:       workload,
		InvocationSha256: Digest(workload),
		WorktreeSha256:   Digest(slot + "-tree"),
		InputSha256:      Digest(slot + "-inputs"),
		Platform:         "linux",
		Tools:            []string{"tool-a"},
		CacheScope:       "attempt",
		SiteBound:        proto.Bool(false),
		ExclusiveHost:    proto.Bool(false),
		Disposable:       proto.Bool(false),
		DumpPermitted:    proto.Bool(false),
		Pins: &fv.FleetPins{
			CodeRevision: revision(slot), Source: fv.FleetSource_FLEET_SOURCE_PROJECT,
			Declaration: revision(slot + "-manifest"), DeclarationVersion: 1, Profile: workload,
			LockPath: "lock-key", LockSha256: Digest(slot + "-lock"), ToolEntry: "tool-a",
			Runner: component("runner"), Capabilities: component("capabilities"), Policy: component("policy"),
		},
	}
	profile.Pins.Declaration.Commit = profile.Pins.CodeRevision.Commit
	profile.Pins.Declaration.Tree = profile.Pins.CodeRevision.Tree
	if workload == "oracle" {
		profile.DeviceFamily, profile.Icd, profile.ForkSha256 = "amd", "vulkan", Digest("fork")
		profile.RequiredHeapBytes = proto.Int64(heapNeed)
		profile.ExclusiveResources = []string{DeviceID}
	}
	return profile
}

func occurrence(profile *v1.ProofProfile, requestID string, requests []string) *v1.ProofHistory {
	kind := fv.FleetWorkKind_FLEET_WORK_KIND_GATE
	if profile.WorkloadId == "command" {
		kind = fv.FleetWorkKind_FLEET_WORK_KIND_COMMAND
	}
	history := &v1.ProofHistory{
		Source: v1.ProofSource_PROOF_SOURCE_JOURNAL, Observed: At(snapshotAt), QueueId: "board-room", Arrived: At(1),
		WorkloadId: profile.WorkloadId, RequestId: requestID, Pins: proto.CloneOf(profile.Pins),
		Keys:   []*fv.FleetWorkKey{{Repository: profile.ProjectId, Kind: kind, WorkId: "work-" + profile.Slot}},
		Origin: &fv.FleetMachine{MachineId: "origin", Incarnation: "origin-one"}, OriginOnly: proto.Bool(false),
		InvocationSha256: profile.InvocationSha256, Minimum: &fv.FleetDimensions{CpuCores: proto.Float64(coreFloor)},
		Estimate: &fv.FleetDimensions{CpuCores: proto.Float64(1)},
	}
	machine := &fv.FleetMachine{MachineId: "worker-" + profile.Slot, Incarnation: "boot-" + profile.Slot}
	lease := &fv.FleetLease{
		RulingId:  "grant-ruling",
		GrantId:   "grant-" + profile.Slot,
		HolderId:  "holder-" + profile.Slot,
		Machine:   machine,
		DeviceIds: slices.Clone(profile.ExclusiveResources),
		Expires:   At(expiryAt),
	}
	attempt := &fv.FleetAttempt{
		LeaseId:  leaseID,
		GrantId:  lease.GrantId,
		Machine:  proto.CloneOf(machine),
		HolderId: lease.HolderId,
	}
	readings := &fv.FleetReadings{
		AttemptId: attemptID,
		Machine:   proto.CloneOf(machine),
		WallUsec:  proto.Int64(wallUsec),
		CpuUsec:   proto.Int64(cpuUsec),
		Actual: &fv.FleetDimensions{CpuCores: proto.Float64(cpuShare),
			RamBytes: proto.Int64(peakRAM), GpuCount: proto.Int64(0)},
	}
	if profile.DeviceFamily != "" {
		readings.Actual.GpuCount, readings.Actual.VramBytes = proto.Int64(1), proto.Int64(peakVRAM)
		readings.DeviceIds, readings.GpuUtilization = slices.Clone(lease.DeviceIds), proto.Float64(utilization)
		history.Minimum.GpuCount = proto.Int64(1)
	}
	result := &fv.FleetResult{AttemptId: attemptID, LeaseId: leaseID, Machine: proto.CloneOf(machine),
		Outcome: fv.FleetOutcome_FLEET_OUTCOME_SUCCEEDED, ExitStatus: proto.Int32(0)}
	release := proto.CloneOf(lease)
	release.RulingId, release.Released = "release-ruling", true
	report := &fv.FleetEvidence{
		ArtifactId: "report-" + profile.Slot,
		Sha256:     Digest(profile.Slot + "-report"),
		SizeBytes:  reportBytes,
	}
	history.Records = []*fv.FleetRecord{
		{RecordId: "board", Recorded: At(boardAt), Body: &fv.FleetRecord_Board{Board: &fv.FleetBoard{
			Generation: 1, RequestIds: slices.Clone(requests),
		}}},
		ruling("grant-ruling", grantAt, fv.FleetDecision_FLEET_DECISION_GRANT),
		{RecordId: leaseID, Recorded: At(leaseAt), Body: &fv.FleetRecord_Lease{Lease: lease}},
		{RecordId: attemptID, Recorded: At(startAt), Body: &fv.FleetRecord_Attempt{Attempt: attempt}},
		{RecordId: "sample", Recorded: At(endAt), Body: &fv.FleetRecord_Readings{Readings: readings}},
		{
			RecordId: resultID,
			Recorded: At(resultAt),
			Body:     &fv.FleetRecord_Result{Result: result},
			Evidence: []*fv.FleetEvidence{report},
		},
		ruling("release-ruling", releaseRulingAt, fv.FleetDecision_FLEET_DECISION_RELEASE),
		{
			RecordId:           "release",
			Recorded:           At(releaseAt),
			SupersedesRecordId: leaseID,
			Body:               &fv.FleetRecord_Lease{Lease: release},
		},
	}
	for _, record := range history.Records {
		record.RequestId = requestID
	}
	return history
}

func ruling(id string, second int64, decision fv.FleetDecision) *fv.FleetRecord {
	return &fv.FleetRecord{RecordId: id, Recorded: At(second), Body: &fv.FleetRecord_Ruling{Ruling: &fv.FleetRuling{
		BoardId: "board", BoardGeneration: 1, Decision: decision, Explanation: "reason-" + id,
	}}}
}

func observations(profile *v1.ProofProfile, history *v1.ProofHistory) []*v1.ProofObservation {
	attempt := history.Records[3].GetAttempt()
	fact := func(id string, source v1.ProofSource, second int64) *v1.ProofObservation {
		return &v1.ProofObservation{
			ObservationId: id + "-" + profile.Slot,
			Source:        source,
			Provenance:    Synthetic,
			Observed:      At(second),
			RequestId:     history.RequestId,
			RecordId:      resultID,
			LeaseId:       attempt.LeaseId,
			GrantId:       attempt.GrantId,
			HolderId:      attempt.HolderId,
			Machine:       proto.CloneOf(attempt.Machine),
			AttemptId:     attemptID,
		}
	}
	destination := fact("execution", v1.ProofSource_PROOF_SOURCE_DESTINATION, resultAt)
	destination.Fact = &v1.ProofObservation_Destination{Destination: &v1.ProofDestination{
		Pins:             proto.CloneOf(profile.Pins),
		WorktreeSha256:   profile.WorktreeSha256,
		BaseCommit:       profile.Pins.CodeRevision.Commit,
		InvocationSha256: profile.InvocationSha256,
		InputSha256:      profile.InputSha256,
		Started:          At(startAt),
		Ended:            At(endAt),
		Measured:         proto.CloneOf(history.Records[4].GetReadings()),
		Outcome:          fv.FleetOutcome_FLEET_OUTCOME_SUCCEEDED,
		ExitStatus:       proto.Int32(0),
		CacheId:          "cache-" + profile.Slot,
		CacheScope:       profile.CacheScope,
		CacheIsolated:    proto.Bool(true),
		ProcessId:        "process-" + profile.Slot,
	}}
	report := history.Records[5].Evidence[0]
	workload := fact("tests", v1.ProofSource_PROOF_SOURCE_TEST_REPORT, resultAt)
	workload.Fact = &v1.ProofObservation_Workload{Workload: &v1.ProofWorkload{
		InvocationSha256: profile.InvocationSha256, Platform: profile.Platform, Tools: slices.Clone(profile.Tools),
		GameFree: proto.Bool(true), Strict: proto.Bool(profile.WorkloadId == "strict"), Passed: proto.Uint64(passes),
		Failed: proto.Uint64(0), Skipped: proto.Uint64(0), ExitStatus: proto.Int32(0), Report: proto.CloneOf(report),
	}}
	artifact := fact("return", v1.ProofSource_PROOF_SOURCE_COLLECTOR, returnAt)
	artifact.Fact = &v1.ProofObservation_Artifact{Artifact: &v1.ProofArtifact{
		Kind: "report", Direction: "return", Evidence: proto.CloneOf(report), Permitted: proto.Bool(true),
		Transferred: proto.Bool(true), Verified: proto.Bool(true),
	}}
	accepted := fact("accepted", v1.ProofSource_PROOF_SOURCE_ORIGIN, returnAt)
	accepted.Fact = &v1.ProofObservation_Acceptance{Acceptance: &v1.ProofAcceptance{
		ResultId:        resultID,
		EffectId:        "effect-" + profile.Slot,
		Accepted:        proto.Bool(true),
		Late:            proto.Bool(false),
		EffectUncertain: proto.Bool(false),
	}}
	cleanup := fact("cleanup", v1.ProofSource_PROOF_SOURCE_DESTINATION, cleanupAt)
	cleanup.RecordId = "release"
	cleanup.Fact = &v1.ProofObservation_Cleanup{Cleanup: &v1.ProofCleanup{
		WorktreeRemoved: proto.Bool(true), LeaseReleased: proto.Bool(true), CollectionPending: proto.Bool(false),
	}}
	facts := []*v1.ProofObservation{destination, workload, artifact, accepted, cleanup}
	if profile.DeviceFamily != "" {
		device := fact("device", v1.ProofSource_PROOF_SOURCE_DESTINATION, DeviceAt)
		device.RecordId = attemptID
		workload.GetWorkload().DeviceId = DeviceID
		device.Fact = &v1.ProofObservation_Device{
			Device: &v1.ProofDevice{
				DeviceId:     DeviceID,
				Family:       profile.DeviceFamily,
				Icd:          profile.Icd,
				ForkSha256:   profile.ForkSha256,
				ForkVerified: proto.Bool(true),
				Authorized:   proto.Bool(true),
				HeapId:       "heap-one",
				HeapKind:     "shared",
				UsableBytes:  proto.Int64(usableHeap),
				FreeBytes:    proto.Int64(heapNeed),
			},
		}
		facts = append(facts, device)
	}
	return facts
}
