// Package joinedtest supplies fake external systems for the installed fleet path.
// Its controller-live wire data never leaves a private temporary test store.
package joinedtest

import (
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleetproof/prooftest"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

const (
	outbound        = "outbound"
	returned        = "return"
	dump            = "dump"
	launchAction    = "launch"
	interruptAction = "interrupt"
	retireAction    = "retire"
	destination     = v1.ProofSource_PROOF_SOURCE_DESTINATION
	origin          = v1.ProofSource_PROOF_SOURCE_ORIGIN
	collector       = v1.ProofSource_PROOF_SOURCE_COLLECTOR
	provider        = v1.ProofSource_PROOF_SOURCE_PROVIDER
	billing         = v1.ProofSource_PROOF_SOURCE_BILLING
	operator        = v1.ProofSource_PROOF_SOURCE_OPERATOR
	policy          = v1.ProofSource_PROOF_SOURCE_POLICY
	success         = fv.FleetOutcome_FLEET_OUTCOME_SUCCEEDED
	failed          = fv.FleetOutcome_FLEET_OUTCOME_FAILED
	interrupted     = fv.FleetOutcome_FLEET_OUTCOME_INTERRUPTED
	holdAt          = 5
	cpuAt           = 7
	pressureAt      = 8
	handoffAt       = 9
	reliefAt        = 10
	cpuEnd          = 11
	acceptedAt      = 12
	releasedAt      = 13
	gpuAt           = 15
	resubmitAt      = 20
	recoveryAt      = 24
	lastAt          = 40
	wallMicros      = 4_000_000
	cpuMicros       = 2_000_000
	ramPeak         = 4096
	vramPeak        = 1024
	fraction        = 0.25
)

type record = fv.FleetRecord
type observation = v1.ProofObservation

func reference(id string) *fv.FleetEvidence {
	return &fv.FleetEvidence{ArtifactId: id, Sha256: prooftest.Digest(id), SizeBytes: ramPeak}
}

// The script models source events, not a receipt. The queue writes these
// records under the actual submitted request, with globally unique IDs.
type example struct {
	*v1.FleetExercise
	profile         *v1.ProofProfile
	history         *v1.ProofHistory
	machine         *fv.FleetMachine
	label, instance string
	at              int64
}

func (ex example) record(kind string, when int64) *record {
	rec := &record{RequestId: ex.history.RequestId, RecordId: kind + ex.label, Recorded: prooftest.At(when)}
	ex.history.Records = append(ex.history.Records, rec)
	return rec
}

func (ex example) rule(kind string, when int64, decision fv.FleetDecision, wake string) *record {
	rec := ex.record(kind, when)
	rec.Body = &fv.FleetRecord_Ruling{
		Ruling: &fv.FleetRuling{
			Decision:        decision,
			BoardId:         ex.history.Records[0].RecordId,
			BoardGeneration: 1,
			Explanation:     "because-" + kind,
			WakeId:          wake,
		},
	}
	return rec
}

func (ex example) fact(id string, when int64, source v1.ProofSource, kind string) *observation {
	obs := &observation{
		ObservationId: id + ex.label,
		Observed:      prooftest.At(when),
		Provenance:    ex.Provenance,
		Source:        source,
		RequestId:     ex.history.RequestId,
		RecordId:      kind + ex.label,
		LeaseId:       "lease" + ex.label,
		GrantId:       "grant" + ex.label,
		HolderId:      "holder" + ex.label,
		AttemptId:     "attempt" + ex.label,
		Machine:       proto.CloneOf(ex.machine),
		InstanceId:    ex.instance,
	}
	ex.Observations = append(ex.Observations, obs)
	return obs
}

func (ex example) waiting() {
	hold := ex.rule("wait", holdAt, fv.FleetDecision_FLEET_DECISION_HOLD, "")
	look := ex.record("look", holdAt)
	look.Body = &fv.FleetRecord_NextLook{
		NextLook: &fv.FleetNextLook{
			RulingId:    hold.RecordId,
			Due:         prooftest.At(releasedAt),
			Explanation: "check-release",
		},
	}
	ex.record("held", holdAt).Body = &fv.FleetRecord_Hold{
		Hold: &fv.FleetHold{NextLookId: look.RecordId, RulingId: hold.RecordId, Explanation: "host-busy"},
	}
	ex.record("wake", releasedAt).Body = &fv.FleetRecord_Wake{
		Wake: &fv.FleetWake{NextLookId: look.RecordId, Explanation: "now-free"},
	}
}

func (ex example) transfer(ref *fv.FleetEvidence, kind, direction string, when int64) {
	peer, rec := collector, "result"
	if direction == outbound {
		peer, rec = origin, "attempt"
	}
	for _, source := range []v1.ProofSource{destination, peer} {
		obs := ex.fact(kind+source.String(), when, source, rec)
		obs.Fact = &v1.ProofObservation_Artifact{
			Artifact: &v1.ProofArtifact{
				Kind:        kind,
				Direction:   direction,
				Evidence:    proto.CloneOf(ref),
				Permitted:   proto.Bool(true),
				Verified:    proto.Bool(true),
				Transferred: proto.Bool(true),
			},
		}
	}
}

func (ex example) work(outcome fv.FleetOutcome, wake, priorRelease string) {
	grant := ex.rule("admit", ex.at-1, fv.FleetDecision_FLEET_DECISION_GRANT, wake)
	lease := &fv.FleetLease{
		RulingId: grant.RecordId,
		GrantId:  "grant" + ex.label,
		HolderId: "holder" + ex.label,
		Machine: proto.CloneOf(
			ex.machine,
		),
		Expires:       prooftest.At(lastAt),
		ExclusiveHost: ex.profile.GetExclusiveHost(),
		DeviceIds:     ex.profile.ExclusiveResources,
	}
	ownership := ex.record("lease", ex.at-1)
	ownership.Body = &fv.FleetRecord_Lease{Lease: lease}
	ownership.SupersedesRecordId = priorRelease
	start := ex.record("attempt", ex.at)
	start.Body = &fv.FleetRecord_Attempt{
		Attempt: &fv.FleetAttempt{
			LeaseId:  ownership.RecordId,
			HolderId: lease.HolderId,
			GrantId:  lease.GrantId,
			Machine:  proto.CloneOf(ex.machine),
		},
	}
	input := reference("inputs" + ex.label)
	input.Sha256 = ex.profile.InputSha256
	start.Evidence = []*fv.FleetEvidence{input}
	ex.transfer(input, "input", outbound, ex.at)
	if ex.label == "-progress" {
		ex.pressure()
	}
	if outcome == failed {
		ex.stall()
	}
	ex.complete(outcome, lease, ownership, start)
}

func (ex example) complete(outcome fv.FleetOutcome, lease *fv.FleetLease, ownership, start *record) {
	read := &fv.FleetReadings{
		AttemptId: start.RecordId,
		Machine:   proto.CloneOf(ex.machine),
		WallUsec:  proto.Int64(wallMicros),
		CpuUsec:   proto.Int64(cpuMicros),
		Actual: &fv.FleetDimensions{
			CpuCores: proto.Float64(float64(cpuMicros) / wallMicros),
			RamBytes: proto.Int64(ramPeak),
			GpuCount: proto.Int64(0),
		},
	}
	if len(lease.DeviceIds) > 0 {
		read.Actual.GpuCount, read.Actual.VramBytes = proto.Int64(1), proto.Int64(vramPeak)
		read.DeviceIds, read.GpuUtilization = lease.DeviceIds, proto.Float64(fraction)
	}
	end := ex.at + (cpuEnd - cpuAt)
	sample := ex.record("sample", end)
	sample.Body = &fv.FleetRecord_Readings{Readings: read}
	if ex.label == "-progress" {
		sample.SupersedesRecordId = "partial-progress"
	}
	result := ex.record("result", end)
	body := &fv.FleetResult{
		AttemptId: start.RecordId,
		LeaseId:   ownership.RecordId,
		Machine:   proto.CloneOf(ex.machine),
		Outcome:   outcome,
	}
	result.Body = &fv.FleetRecord_Result{Result: body}
	if outcome == success {
		body.ExitStatus = proto.Int32(0)
	}
	if outcome == failed {
		body.ExitStatus = proto.Int32(1)
	}
	execution := ex.fact("execution", end, destination, "result")
	execution.Fact = &v1.ProofObservation_Destination{
		Destination: &v1.ProofDestination{
			Pins: proto.CloneOf(
				ex.profile.Pins,
			),
			BaseCommit:       ex.profile.Pins.CodeRevision.Commit,
			WorktreeSha256:   ex.profile.WorktreeSha256,
			InputSha256:      ex.profile.InputSha256,
			InvocationSha256: ex.profile.InvocationSha256,
			Measured:         proto.CloneOf(read),
			Started:          prooftest.At(ex.at),
			Ended:            prooftest.At(end),
			ProcessId:        "pid" + ex.label,
			Outcome:          outcome,
			ExitStatus:       body.ExitStatus,
		},
	}
	ex.collect(outcome, end, execution, result)
	release := proto.CloneOf(lease)
	release.Released = true
	release.RulingId = ex.rule("free", end+1, fv.FleetDecision_FLEET_DECISION_RELEASE, "").RecordId
	closed := ex.record("release", end+collectionLag)
	closed.SupersedesRecordId = ownership.RecordId
	closed.Body = &fv.FleetRecord_Lease{Lease: release}
	ex.fact("cleanup", end+collectionLag, collector, "release").Fact = &v1.ProofObservation_Cleanup{
		Cleanup: &v1.ProofCleanup{
			WorktreeRemoved:   proto.Bool(true),
			LeaseReleased:     proto.Bool(true),
			CollectionPending: proto.Bool(false),
		},
	}
}

func (ex example) collect(outcome fv.FleetOutcome, end int64, execution *observation, result *record) {
	if outcome != interrupted {
		report := reference("report" + ex.label)
		result.Evidence = []*fv.FleetEvidence{report}
		ex.transfer(report, "report", returned, end+1)
		if outcome == success {
			ex.tests(execution, report, end)
		}
	}
	if outcome == failed {
		ref := reference("dump" + ex.label)
		result.Evidence = append(result.Evidence, ref)
		ex.transfer(ref, dump, returned, end+1)
	}
	ex.fact("effect", end+1, origin, "result").Fact = &v1.ProofObservation_Acceptance{
		Acceptance: &v1.ProofAcceptance{
			ResultId:        result.RecordId,
			EffectId:        "effect" + ex.label,
			Accepted:        proto.Bool(outcome != interrupted),
			Late:            proto.Bool(outcome == interrupted),
			EffectUncertain: proto.Bool(false),
		},
	}
}

func (ex example) process(id string, when int64, units uint64) *v1.ProofProcess {
	process := &v1.ProofProcess{
		ProcessId:     "pid" + ex.label,
		ProgressUnit:  "pages",
		ProgressUnits: proto.Uint64(units),
		CpuUsec:       proto.Int64(when),
		Ended:         proto.Bool(false),
	}
	ex.fact(id, when, destination, "attempt").Fact = &v1.ProofObservation_Process{Process: process}
	return process
}

func (ex example) pressure() {
	partial := ex.record("partial", pressureAt)
	partial.Body = &fv.FleetRecord_Readings{
		Readings: &fv.FleetReadings{
			AttemptId: "attempt-progress",
			Machine:   ex.machine,
			CpuUsec:   proto.Int64(pressureAt),
		},
	}
	pulse := ex.record("pulse", pressureAt)
	pulse.Body = &fv.FleetRecord_Pulse{
		Pulse: &fv.FleetPulse{AttemptId: "attempt-progress", ReadingsId: partial.RecordId, Observation: "pressure"},
	}
	wake := ex.record("wake", pressureAt)
	wake.Body = &fv.FleetRecord_Wake{Wake: &fv.FleetWake{PulseId: pulse.RecordId, Explanation: "handoff"}}
	rule := ex.rule("preserve", handoffAt, fv.FleetDecision_FLEET_DECISION_RECONCILE, wake.RecordId)
	ex.record("look", handoffAt).Body = &fv.FleetRecord_NextLook{
		NextLook: &fv.FleetNextLook{RulingId: rule.RecordId, Explanation: "recheck", Due: prooftest.At(reliefAt)},
	}
	ex.process("pressure", pressureAt, 1).Pressure = proto.Bool(true)
	ex.process("handoff", handoffAt, handoffAt).Handoff = proto.Bool(true)
	ex.Observations[len(ex.Observations)-1].RecordId = rule.RecordId
	relief := ex.process("relief", reliefAt, reliefAt)
	relief.Relief, relief.Pressure = proto.Bool(true), proto.Bool(false)
}

func (ex example) stall() {
	ex.process("prior", pressureAt, 1)
	ex.process("stuck", reliefAt, 1).Stalled = proto.Bool(true)
}

const (
	firstBill    = 5_000_000
	secondCharge = 12
	retireAt     = 31
	zeroAt       = 32
)

func (ex example) spotWork() {
	ex.machine = &fv.FleetMachine{MachineId: spotName, Incarnation: "first"}
	ex.instance = "one"
	ex.work(interrupted, "", "")
	ex.list("empty", holdAt, false)
	ex.launchBox()
	intervention := ex.fact("operator", reliefAt, operator, "attempt")
	intervention.ValidUntil = prooftest.At(cpuEnd)
	intervention.Fact = &v1.ProofObservation_Intervention{Intervention: &v1.ProofIntervention{
		InterventionId: "interrupt-one",
		FenceId:        "present-loss",
		Authorized:     proto.Bool(true),
		Owned:          proto.Bool(true),
		Disposable:     proto.Bool(true),
		OtherWork: proto.Bool(
			false,
		),
		CollectionPending:  proto.Bool(false),
		OccupancyUncertain: proto.Bool(false),
		Interrupted:        proto.Bool(true),
		EffectUncertain:    proto.Bool(false),
	}}
	ex.action(interruptAction, "release", cpuEnd)
	ex.list("absent", acceptedAt, false)
	bill := ex.fact("bill", releasedAt, billing, "release")
	bill.Fact = &v1.ProofObservation_Cost{
		Cost: &v1.ProofCost{Receipt: reference("billing-one"), BillableUsec: proto.Int64(firstBill)},
	}
	ex.instance = "two"
	ex.label = "-new"
	ex.at = recoveryAt
	ex.machine = &fv.FleetMachine{MachineId: spotName, Incarnation: "second"}
	ex.work(success, "", "release-loss")
	ex.launchBox()
	cleanup := factByID(ex.FleetExercise, "cleanup-new").GetCleanup()
	cleanup.Idle, cleanup.Retired = proto.Bool(true), proto.Bool(true)
	ex.action(retireAction, "release", retireAt)
	ex.list("zero", zeroAt, false)
	final := ex.fact("bill", lastAt, billing, "release")
	final.Fact = &v1.ProofObservation_Cost{
		Cost: &v1.ProofCost{Receipt: reference("billing-two"), ActualUsdMicros: proto.Int64(secondCharge)},
	}
}

func (ex example) launchBox() {
	budget := ex.fact("budget", ex.at-1, policy, "lease")
	budget.ValidUntil = prooftest.At(ex.at)
	budget.Fact = &v1.ProofObservation_Cost{
		Cost: &v1.ProofCost{
			Receipt:                  reference("authority" + ex.label),
			BudgetAuthorized:         proto.Bool(true),
			BudgetRemainingUsdMicros: proto.Int64(ramPeak),
		},
	}
	ex.action(launchAction, "lease", ex.at-1)
	ex.list("present", ex.at, true)
}

func (ex example) list(id string, when int64, present bool) {
	list := &v1.ProofProvider{
		ClassId:       "box",
		Action:        "list",
		ListSucceeded: proto.Bool(true),
		Uncertain:     proto.Bool(false),
		Authorized:    proto.Bool(true),
	}
	if present {
		list.Instances = []*v1.ProofInstance{
			{
				InstanceId: ex.instance,
				Machine:    proto.CloneOf(ex.machine),
				Spot:       proto.Bool(true),
				Pending:    proto.Bool(false),
				Uncertain:  proto.Bool(false),
			},
		}
	}
	ex.Observations = append(
		ex.Observations,
		&observation{
			ObservationId: id + ex.label,
			Provenance:    ex.Provenance,
			Source:        provider,
			Observed:      prooftest.At(when),
			ValidUntil:    prooftest.At(lastAt),
			Fact:          &v1.ProofObservation_Provider{Provider: list},
		},
	)
}

func (ex example) action(action, kind string, when int64) {
	obs := ex.fact(action, when, provider, kind)
	ref := reference(action + ex.label)
	obs.Fact = &v1.ProofObservation_Provider{
		Provider: &v1.ProofProvider{
			ClassId: "box", Action: action, Authorized: proto.Bool(true), Uncertain: proto.Bool(false), Receipt: ref,
		},
	}
	rec := recordByID(ex.history, obs.RecordId)
	rec.Evidence = append(rec.Evidence, proto.CloneOf(ref))
}

func factByID(exercise *v1.FleetExercise, id string) *observation {
	for _, obs := range exercise.Observations {
		if obs.ObservationId == id {
			return obs
		}
	}
	return nil
}

func recordByID(history *v1.ProofHistory, id string) *record {
	for _, rec := range history.Records {
		if rec.RecordId == id {
			return rec
		}
	}
	return nil
}

func (ex example) tests(execution *observation, report *fv.FleetEvidence, end int64) {
	dest := execution.GetDestination()
	dest.CacheId, dest.CacheIsolated, dest.CacheScope = "cache"+ex.label, proto.Bool(true), ex.profile.CacheScope
	tests := &v1.ProofWorkload{
		Report:           report,
		InvocationSha256: ex.profile.InvocationSha256,
		Platform:         ex.profile.Platform,
		Tools:            ex.profile.Tools,
		Passed:           proto.Uint64(1),
		Failed:           proto.Uint64(0),
		Skipped:          proto.Uint64(0),
		ExitStatus:       proto.Int32(0),
		GameFree:         proto.Bool(true),
		Strict:           proto.Bool(ex.profile.WorkloadId == "strict"),
	}
	ex.fact("tests", end, v1.ProofSource_PROOF_SOURCE_TEST_REPORT, "result").Fact = &v1.ProofObservation_Workload{
		Workload: tests,
	}
	if ex.profile.DeviceFamily != "" {
		tests.DeviceId = prooftest.DeviceID
		ex.fact("device", ex.at+1, destination, "attempt").Fact = &v1.ProofObservation_Device{
			Device: &v1.ProofDevice{
				DeviceId:     prooftest.DeviceID,
				Family:       family,
				Icd:          icd,
				ForkSha256:   ex.profile.ForkSha256,
				Authorized:   proto.Bool(true),
				ForkVerified: proto.Bool(true),
				HeapId:       "one",
				HeapKind:     "shared",
				UsableBytes:  ex.profile.RequiredHeapBytes,
				FreeBytes:    proto.Int64(1),
			},
		}
	}
}

func (ex example) refusal() {
	ruling := ex.rule("deny", holdAt, fv.FleetDecision_FLEET_DECISION_DECLINE, "")
	denial := &v1.ProofDenial{
		RelocationId:        ex.history.RequestId,
		PolicySha256:        ex.profile.Pins.Policy.Sha256,
		SiteBound:           proto.Bool(true),
		SyntheticInput:      proto.Bool(true),
		RelocationRequested: proto.Bool(true),
		Denied:              proto.Bool(true),
		Fallback:            proto.Bool(false),
		Transferred:         proto.Bool(false),
		OutputEscaped:       proto.Bool(false),
		DumpEscaped:         proto.Bool(false),
	}
	ex.Observations = append(
		ex.Observations,
		&observation{
			ObservationId: "denied",
			Observed:      prooftest.At(holdAt),
			RequestId:     ruling.RequestId,
			RecordId:      ruling.RecordId,
			Source:        policy,
			Provenance:    ex.Provenance,
			Fact:          &v1.ProofObservation_Denial{Denial: denial},
		},
	)
}

func (ex example) script(board []string) {
	when := int64(holdAt - 1)
	if ex.label == "-again" {
		when = resubmitAt
		board = []string{ex.history.RequestId}
		ex.at = recoveryAt
	}
	ex.record("board", when).Body = &fv.FleetRecord_Board{Board: &fv.FleetBoard{Generation: 1, RequestIds: board}}
	switch ex.label {
	case "-relocation":
		ex.refusal()
	case "-loss":
		ex.spotWork()
	case "-stall":
		ex.work(failed, "", "")
	case "-exclusive":
		ex.at = gpuAt
		ex.waiting()
		ex.work(success, "wake-exclusive", "")
	case "-cpu":
		ex.work(success, "", "")
		ex.record("feedback", releasedAt).Body = &fv.FleetRecord_Feedback{
			Feedback: &fv.FleetFeedback{
				AttemptId:   "attempt-cpu",
				ReadingsId:  "sample-cpu",
				ResultId:    "result-cpu",
				Estimate:    correction(),
				Explanation: "progress",
			},
		}
	default:
		ex.work(success, "", "")
	}
}

func correction() *fv.FleetDimensions {
	return &fv.FleetDimensions{CpuCores: proto.Float64(float64(cpuMicros) / wallMicros), RamBytes: proto.Int64(ramPeak)}
}
