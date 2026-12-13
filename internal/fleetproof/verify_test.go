package fleetproof

import (
	"crypto/sha256"
	"fmt"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleetproof/prooftest"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

const (
	oracle = iota
	advancing
	stuck
	spot
)

const (
	holdAt     = 5
	cpuAt      = 7
	pressureAt = 8
	handoffAt  = 9
	reliefAt   = 10
	cpuEnd     = 11
	acceptedAt = 12
	releasedAt = 13
	gpuAt      = 15
	resubmitAt = 20
	recoveryAt = 24
	lastAt     = 40
	wallMicros = 4_000_000
	cpuMicros  = 2_000_000
	ramPeak    = 4096
	vramPeak   = 1024
	fraction   = 0.25
)

func tick(seconds int64) *stamp   { return &stamp{Seconds: seconds} }
func hashFor(label string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(label))) }
func reference(id string) *fv.FleetEvidence {
	return &fv.FleetEvidence{ArtifactId: id, Sha256: hashFor(id), SizeBytes: 100}
}

type example struct {
	*v1.FleetExercise
	profile         *v1.ProofProfile
	history         *v1.ProofHistory
	machine         *fv.FleetMachine
	label, instance string
	at              int64
}

func (ex example) record(kind string, when int64) *record {
	rec := &record{RequestId: ex.history.RequestId, RecordId: kind + ex.label, Recorded: tick(when)}
	ex.history.Records = append(ex.history.Records, rec)
	return rec
}

func (ex example) rule(kind string, when int64, decision fv.FleetDecision, wake string) *record {
	rec := ex.record(kind, when)
	rec.Body = &fv.FleetRecord_Ruling{
		Ruling: &fv.FleetRuling{
			Decision:        decision,
			BoardId:         "board",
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
		Observed:      tick(when),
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
	ex.profile.ExclusiveHost = proto.Bool(true)
	hold := ex.rule("wait", holdAt, fv.FleetDecision_FLEET_DECISION_HOLD, "")
	look := ex.record("look", holdAt)
	look.Body = &fv.FleetRecord_NextLook{
		NextLook: &fv.FleetNextLook{RulingId: hold.RecordId, Due: tick(releasedAt), Explanation: "check-release"},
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
		Expires:       tick(lastAt),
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
	if ex.label == "-blue" {
		ex.pressure()
	}
	if outcome == failed {
		ex.stall()
	}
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
	if ex.label == "-blue" {
		sample.SupersedesRecordId = "partial-blue"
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
	ex.fact("execution", end, destination, "result").Fact = &v1.ProofObservation_Destination{
		Destination: &v1.ProofDestination{
			Pins: proto.CloneOf(
				ex.profile.Pins,
			),
			BaseCommit:       ex.profile.Pins.CodeRevision.Commit,
			WorktreeSha256:   ex.profile.WorktreeSha256,
			InputSha256:      ex.profile.InputSha256,
			InvocationSha256: ex.profile.InvocationSha256,
			Measured:         proto.CloneOf(read),
			Started:          tick(ex.at),
			Ended:            tick(end),
			ProcessId:        "pid" + ex.label,
			Outcome:          outcome,
			ExitStatus:       body.ExitStatus,
		},
	}
	if outcome != interrupted {
		report := reference("report" + ex.label)
		result.Evidence = []*fv.FleetEvidence{report}
		ex.transfer(report, "report", returned, end+1)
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
	release := proto.CloneOf(lease)
	release.Released = true
	release.RulingId = ex.rule("free", end+1, fv.FleetDecision_FLEET_DECISION_RELEASE, "").RecordId
	closed := ex.record("release", end+2)
	closed.SupersedesRecordId = ownership.RecordId
	closed.Body = &fv.FleetRecord_Lease{Lease: release}
	ex.fact("cleanup", end+2, collector, "release").Fact = &v1.ProofObservation_Cleanup{
		Cleanup: &v1.ProofCleanup{
			WorktreeRemoved:   proto.Bool(true),
			LeaseReleased:     proto.Bool(true),
			CollectionPending: proto.Bool(false),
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
		Readings: &fv.FleetReadings{AttemptId: "attempt-blue", Machine: ex.machine, CpuUsec: proto.Int64(pressureAt)},
	}
	pulse := ex.record("pulse", pressureAt)
	pulse.Body = &fv.FleetRecord_Pulse{
		Pulse: &fv.FleetPulse{AttemptId: "attempt-blue", ReadingsId: partial.RecordId, Observation: "pressure"},
	}
	wake := ex.record("wake", pressureAt)
	wake.Body = &fv.FleetRecord_Wake{Wake: &fv.FleetWake{PulseId: pulse.RecordId, Explanation: "handoff"}}
	rule := ex.rule("preserve", handoffAt, fv.FleetDecision_FLEET_DECISION_RECONCILE, wake.RecordId)
	ex.record("look", handoffAt).Body = &fv.FleetRecord_NextLook{
		NextLook: &fv.FleetNextLook{RulingId: rule.RecordId, Explanation: "recheck", Due: tick(reliefAt)},
	}
	ex.process("pressure", pressureAt, 1).Pressure = proto.Bool(true)
	ex.process("handoff", handoffAt, handoffAt).Handoff = proto.Bool(true)
	ex.Observations[len(ex.Observations)-1].RecordId = rule.RecordId
	relief := ex.process("relief", reliefAt, reliefAt)
	relief.Relief, relief.Pressure = proto.Bool(true), proto.Bool(false)
}

func (ex example) stall() {
	ex.profile.Disposable, ex.profile.DumpPermitted = proto.Bool(true), proto.Bool(true)
	ex.process("prior", pressureAt, 1)
	ex.process("stuck", reliefAt, 1).Stalled = proto.Bool(true)
}

func (ex example) resubmit() {
	dim := &fv.FleetDimensions{CpuCores: proto.Float64(float64(cpuMicros) / wallMicros), RamBytes: proto.Int64(ramPeak)}
	feedback := ex.record("revise", releasedAt)
	feedback.Body = &fv.FleetRecord_Feedback{
		Feedback: &fv.FleetFeedback{
			AttemptId:   "attempt-coral",
			ResultId:    "result-coral",
			ReadingsId:  "sample-coral",
			Estimate:    dim,
			Explanation: "measured",
		},
	}
	prev := ex.history
	ex.history = proto.CloneOf(prev)
	ex.history.RequestId = "later"
	ex.history.Keys[0].WorkId = "later-work"
	ex.history.Arrived = tick(resubmitAt)
	ex.history.Estimate = proto.CloneOf(dim)
	ex.history.PreviousRequestId, ex.history.FeedbackId = prev.RequestId, feedback.RecordId
	ex.history.Records = nil
	ex.label = "-later"
	board := ex.record("board", resubmitAt)
	board.RecordId = "board"
	board.Body = &fv.FleetRecord_Board{Board: &fv.FleetBoard{Generation: 1, RequestIds: []string{"later"}}}
	ex.Histories = append(ex.Histories, ex.history)
	ex.at = recoveryAt
	ex.work(success, "", "")
}

func invented(t *testing.T) Trace {
	t.Helper()
	seed := prooftest.FourSlots(t)
	seed.Observations = nil
	seed.Ended = tick(lastAt)
	for index, history := range seed.Histories {
		history.Records = history.Records[:1]
		history.Observed = tick(lastAt)
		profile := seed.Exercised.Profiles[index]
		ex := example{
			FleetExercise: seed,
			profile:       profile,
			history:       history,
			label:         "-" + profile.Slot,
			at:            cpuAt,
			machine:       &fv.FleetMachine{MachineId: "shared", Incarnation: "boot"},
		}
		switch index {
		case oracle:
			ex.at = gpuAt
			ex.waiting()
			ex.work(success, "wake-amber", "")
		case advancing:
			ex.work(success, "", "")
			ex.fact("probe", holdAt, policy, "attempt").Fact = &v1.ProofObservation_Denial{
				Denial: &v1.ProofDenial{
					RelocationId:        "probe",
					PolicySha256:        profile.Pins.Policy.Sha256,
					SiteBound:           proto.Bool(true),
					SyntheticInput:      proto.Bool(true),
					RelocationRequested: proto.Bool(true),
					Denied:              proto.Bool(true),
					Fallback:            proto.Bool(false),
					Transferred:         proto.Bool(false),
					OutputEscaped:       proto.Bool(false),
					DumpEscaped:         proto.Bool(false),
				},
			}
		case stuck:
			ex.work(failed, "", "")
			ex.resubmit()
		case spot:
			ex.spotWork()
		}
	}
	data, err := (proto.MarshalOptions{Deterministic: true}).Marshal(seed)
	if err != nil {
		t.Fatal(err)
	}
	return Trace{
		Exercise: seed,
		Current:  proto.CloneOf(seed.Exercised),
		Ref:      &v1.FleetReceiptRef{Version: Version, ReceiptId: seed.ReceiptId, Sha256: hashFor(string(data))},
	}
}

func factByID(ex *v1.FleetExercise, id string) *observation {
	for _, obs := range ex.Observations {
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

func TestFleetR12_CompleteTrace(t *testing.T) {
	trace := invented(t)
	verifier := Verifier{}
	before := proto.CloneOf(trace.Exercise)
	verdict := verifier.Common(trace)
	if verdict.Outcome != Proven || len(verdict.Findings) != 0 || !proto.Equal(before, trace.Exercise) {
		t.Fatalf("fixture: %+v", verdict)
	}
	t.Logf(
		"synthetic common verdict=%s: four projects, CPU packing, exclusive service, pressure relief, stuck dump, corrected estimate and spot recovery",
		verdict.Outcome,
	)
	t.Run("inspectable safe receipt", func(t *testing.T) {
		var out strings.Builder
		trace.Exercise.Histories[0].Records[1].GetRuling().Explanation = "PRIVATE /secret/path"
		if err := verifier.Report(&out, trace, verdict); err != nil {
			t.Fatal(err)
		}
		for _, text := range []string{trace.Ref.ReceiptId, trace.Ref.Sha256, "SYNTHETIC", "exercised installation=", "deployed installation=", trace.Current.Deployment.Sha256, trace.Current.Releases[0].DeliveredCommit, "request=request-jade", "attempt=attempt-jade", "grant=grant-jade", "machine=spot@first", "INTERRUPTED", "FAILED", "SUCCEEDED", "ram_bytes=unknown", "ram_bytes=4096", "gpu_count=1", "gpu_utilization=0.25", "billable_usec=5000000 hourly_usd_micros=unknown", "actual_usd_micros=12", "lease_released=true", "retired=true", "rows=0"} {
			if !strings.Contains(out.String(), text) {
				t.Errorf("report missing %q", text)
			}
		}
		if strings.Contains(out.String(), "PRIVATE") {
			t.Error("journal prose leaked")
		}
		t.Logf(
			"%s receipt=%s digest=%s verified timeline, unknown price, actual cost and cleanup",
			verdict.Outcome,
			trace.Ref.ReceiptId,
			trace.Ref.Sha256,
		)
	})
}

type damage struct {
	name, code string
	outcome    Outcome
	change     func(*v1.FleetExercise)
}

func damaged(t *testing.T, cases []damage) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			trace := invented(t)
			tc.change(trace.Exercise)
			verdict := (Verifier{}).Common(trace)
			if verdict.Outcome != tc.outcome ||
				!slices.ContainsFunc(
					verdict.Findings,
					func(item Finding) bool { return item.Code == tc.code && item.Outcome == tc.outcome },
				) {
				t.Fatalf("want %s %s; got %+v", tc.outcome, tc.code, verdict)
			}
			t.Logf("%s: %s", verdict.Outcome, tc.code)
		})
	}
}

func removeFact(id string) func(*v1.FleetExercise) {
	return func(ex *v1.FleetExercise) {
		ex.Observations = slices.DeleteFunc(
			ex.Observations,
			func(obs *observation) bool { return obs.ObservationId == id },
		)
	}
}

func TestFleetR12_DamagedTrace(t *testing.T) {
	damaged(t, []damage{
		{"no destination", "destination", Incomplete, removeFact("execution-blue")},
		{"missing start is not epoch", "start", Incomplete, func(ex *v1.FleetExercise) {
			factByID(ex, "execution-blue").GetDestination().Started = nil
		}},
		{"empty journal", "missing-attempt", Incomplete, func(ex *v1.FleetExercise) {
			ex.Histories[oracle].Records = nil
		}},
		{"ambiguous record ID", "duplicate-record", Contradictory, func(ex *v1.FleetExercise) {
			recordByID(ex.Histories[advancing], "release-blue").RecordId = "admit-blue"
		}},
		{"input before grant", "transfer-before-grant", Contradictory, func(ex *v1.FleetExercise) {
			factByID(ex, "inputPROOF_SOURCE_ORIGIN-blue").Observed = tick(holdAt)
		}},
		{"no compatible CPU activity", "cpu-overlap", Incomplete, func(ex *v1.FleetExercise) {
			logged := recordByID(ex.Histories[advancing], "sample-blue").GetReadings()
			measured := factByID(ex, "execution-blue").GetDestination().Measured
			for _, read := range []*fv.FleetReadings{logged, measured} {
				read.Actual.GpuCount, read.Actual.VramBytes = proto.Int64(1), proto.Int64(vramPeak)
				read.DeviceIds, read.GpuUtilization = []string{"extra-device"}, proto.Float64(fraction)
			}
			recordByID(ex.Histories[advancing], "lease-blue").GetLease().DeviceIds = []string{"extra-device"}
		}},
		{"service detached from wait", "exclusive-wait-service", Incomplete, func(ex *v1.FleetExercise) {
			recordByID(ex.Histories[oracle], "admit-amber").GetRuling().WakeId = ""
		}},
		{"no relief", "pressure-relief", Incomplete, removeFact("relief-blue")},
		{"missing input endpoint", "transfer-endpoints", Incomplete, removeFact("inputPROOF_SOURCE_DESTINATION-blue")},
		{"missing denial", "movement-denial", Incomplete, removeFact("probe-blue")},
		{"missing accepted result", "accepted-effect", Incomplete, removeFact("effect-blue")},
		{"missing cleanup", "cleanup", Incomplete, removeFact("cleanup-blue")},
		{"mixed sources", "mixed-provenance", Contradictory, func(ex *v1.FleetExercise) {
			factByID(ex, "execution-amber").Provenance = v1.ProofProvenance_PROOF_PROVENANCE_LIVE
		}},
		{
			"origin restriction",
			"locality",
			Contradictory,
			func(ex *v1.FleetExercise) { ex.Histories[advancing].OriginOnly = proto.Bool(true) },
		},
		{"unreasoned grant", "ruling-reason", Incomplete, func(ex *v1.FleetExercise) {
			recordByID(ex.Histories[advancing], "admit-blue").GetRuling().Explanation = ""
		}},
		{
			"no supersession",
			"superseding-evidence",
			Incomplete,
			func(ex *v1.FleetExercise) { recordByID(ex.Histories[advancing], "sample-blue").SupersedesRecordId = "" },
		},
		{
			"changed process",
			"process-continuity",
			Contradictory,
			func(ex *v1.FleetExercise) { factByID(ex, "handoff-blue").GetProcess().ProcessId = "other" },
		},
		{
			"missing counters",
			"progress-counters",
			Incomplete,
			func(ex *v1.FleetExercise) { factByID(ex, "pressure-blue").GetProcess().CpuUsec = nil },
		},
		{"wall time independent", "wall-usec", Contradictory, func(ex *v1.FleetExercise) {
			factByID(ex, "execution-coral").GetDestination().Measured.WallUsec = proto.Int64(cpuMicros)
		}},
		{"denied dump transfer", "transfer-permission", Contradictory, func(ex *v1.FleetExercise) {
			factByID(ex, "dumpPROOF_SOURCE_COLLECTOR-coral").GetArtifact().Permitted = proto.Bool(false)
		}},
		{
			"earlier correction target absent",
			"stale-observation",
			Contradictory,
			func(ex *v1.FleetExercise) { factByID(ex, "pressure-blue").SupersedesObservationId = "future" },
		},
		{"contradiction dominates gap", "base", Contradictory, func(ex *v1.FleetExercise) {
			ex.GapCodes = []string{"missing"}
			factByID(ex, "execution-blue").GetDestination().BaseCommit = "other"
		}},
		{
			"absent project",
			"missing-workload",
			Incomplete,
			func(ex *v1.FleetExercise) { ex.Histories = ex.Histories[1:] },
		},
		{
			"stale combination",
			"stale-deployment",
			Contradictory,
			func(ex *v1.FleetExercise) { ex.Exercised.Deployment.Sha256 = hashFor("prior") },
		},
		{
			"separate queue",
			"queue",
			Contradictory,
			func(ex *v1.FleetExercise) { ex.Histories[spot].QueueId = "elsewhere" },
		},
		{
			"unrelated command missing",
			"competing-board",
			Incomplete,
			func(ex *v1.FleetExercise) { ex.Histories[spot].Keys[0].Kind = fv.FleetWorkKind_FLEET_WORK_KIND_GATE },
		},
		{"bypass", "journal-links", Contradictory, func(ex *v1.FleetExercise) {
			recordByID(ex.Histories[oracle], "lease-amber").GetLease().RulingId = "self"
		}},
		{
			"wrong holder",
			"holder-fence",
			Contradictory,
			func(ex *v1.FleetExercise) { factByID(ex, "execution-blue").HolderId = "other" },
		},
		{"lock changed", "destination-pins", Contradictory, func(ex *v1.FleetExercise) {
			factByID(ex, "execution-blue").GetDestination().Pins.LockSha256 = hashFor("changed")
		}},
		{"wrong tree", "worktree", Contradictory, func(ex *v1.FleetExercise) {
			factByID(ex, "execution-coral").GetDestination().WorktreeSha256 = hashFor("changed")
		}},
		{"false progress", "false-progress", Contradictory, func(ex *v1.FleetExercise) {
			factByID(ex, "relief-blue").GetProcess().ProgressUnits = proto.Uint64(handoffAt)
		}},
		{"false stall", "false-stall", Contradictory, func(ex *v1.FleetExercise) {
			factByID(ex, "stuck-coral").GetProcess().ProgressUnits = proto.Uint64(reliefAt)
		}},
		{
			"missing interrupted CPU",
			"time-readings",
			Incomplete,
			func(ex *v1.FleetExercise) { factByID(ex, "execution-jade").GetDestination().Measured.CpuUsec = nil },
		},
		{"missing failed RAM", "actual-dimensions", Incomplete, func(ex *v1.FleetExercise) {
			factByID(ex, "execution-coral").GetDestination().Measured.Actual.RamBytes = nil
		}},
		{"wrong VRAM", "vram-peak", Contradictory, func(ex *v1.FleetExercise) {
			factByID(ex, "execution-amber").GetDestination().Measured.Actual.VramBytes = proto.Int64(0)
		}},
		{"count is not utilization", "gpu-utilization", Contradictory, func(ex *v1.FleetExercise) {
			factByID(ex, "execution-amber").GetDestination().Measured.GpuUtilization = proto.Float64(1)
		}},
		{"wrong CPU normalization", "cpu-ratio", Contradictory, func(ex *v1.FleetExercise) {
			factByID(ex, "execution-blue").GetDestination().Measured.Actual.CpuCores = proto.Float64(1)
		}},
		{
			"feedback zero fills unknown",
			"feedback-estimate",
			Contradictory,
			func(ex *v1.FleetExercise) { ex.Histories[projectCount].Estimate.VramBytes = proto.Int64(0) },
		},
		{
			"exclusive overlap",
			"exclusive-overlap",
			Contradictory,
			func(ex *v1.FleetExercise) { recordByID(ex.Histories[advancing], "release-blue").Recorded = tick(gpuAt) },
		},
		{"duplicate acceptance", "duplicate-effect", Contradictory, func(ex *v1.FleetExercise) {
			obs := proto.CloneOf(factByID(ex, "effect-blue"))
			obs.ObservationId = "again"
			ex.Observations = append(ex.Observations, obs)
		}},
		{"wrong return", "return-hash", Contradictory, func(ex *v1.FleetExercise) {
			factByID(ex, "reportPROOF_SOURCE_COLLECTOR-blue").GetArtifact().Evidence.Sha256 = hashFor("wrong")
		}},
		{"exit mismatch", "exit-status", Contradictory, func(ex *v1.FleetExercise) {
			factByID(ex, "execution-coral").GetDestination().ExitStatus = proto.Int32(0)
		}},
		{
			"denial escaped",
			"dump-escape",
			Contradictory,
			func(ex *v1.FleetExercise) { factByID(ex, "probe-blue").GetDenial().DumpEscaped = proto.Bool(true) },
		},
	})
}
