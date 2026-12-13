package fleetproof

import (
	"math"
	"slices"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

func (c check) dimensions(dim *fv.FleetDimensions) {
	cores := dim.GetCpuCores()
	c.require(
		cores >= 0 && !math.IsInf(cores, 0) && dim.GetRamBytes() >= 0 && dim.GetGpuCount() >= 0 &&
			dim.GetVramBytes() >= 0,
		"invalid-dimensions",
	)
}

func (c check) status(actual *int32, expected int32, code string) {
	if actual == nil {
		c.add(Incomplete, code)
		return
	}
	c.require(*actual == expected, code)
}

func (a *audit) execution(run *attempt) {
	exec, profile := run.execution, run.profile
	position := run.at(run.result)
	position.require(proto.Equal(exec.Pins, profile.Pins), "destination-pins")
	position.text(exec.BaseCommit, profile.Pins.GetCodeRevision().GetCommit(), "base")
	position.text(exec.InvocationSha256, profile.InvocationSha256, "invocation")
	position.text(exec.WorktreeSha256, profile.WorktreeSha256, "worktree")
	position.text(exec.InputSha256, profile.InputSha256, "inputs")
	position.need(exec.ProcessId != "", "process-id")
	position.ordered(run.start.Recorded, exec.Started, "start")
	position.ordered(exec.Started, exec.Ended, "interval")
	position.ordered(exec.Ended, run.result.Recorded, "result-time")
	position.ordered(exec.Ended, run.lease.GetLease().Expires, "expired-lease")
	result := run.result.GetResult()
	position.require(result.Outcome == exec.Outcome, "outcome")
	position.outcome(result, exec)
	a.outcomes[exec.Outcome] = true
	if run.remote() {
		a.remote = true
	}
	a.measure(run)
}

func (run *attempt) remote() bool {
	return run.lease.GetLease().Machine.MachineId != run.history.Origin.GetMachineId()
}

func (c check) outcome(result *fv.FleetResult, exec *v1.ProofDestination) {
	switch result.Outcome {
	case success, failed:
		if result.ExitStatus == nil {
			c.add(Incomplete, "exit-status")
			return
		}
		c.status(exec.ExitStatus, *result.ExitStatus, "exit-status")
		c.require((result.Outcome == success) == (*result.ExitStatus == 0), "exit-outcome")
	case interrupted, lost:
		if result.ExitStatus != nil {
			c.status(exec.ExitStatus, *result.ExitStatus, "interrupted-status")
		}
	default:
		c.add(Incomplete, "unresolved-outcome")
	}
}

func (a *audit) measure(run *attempt) {
	position := run.at(run.sample)
	actual, logged := run.execution.Measured, run.sample.GetReadings()
	if actual == nil || logged == nil {
		position.add(Incomplete, "attempt-readings")
		return
	}
	position.text(actual.AttemptId, run.start.RecordId, "measurement-attempt")
	position.require(proto.Equal(actual.Machine, run.lease.GetLease().Machine), "measurement-machine")
	position.ordered(run.execution.Ended, run.sample.Recorded, "final-sample")
	var wall *int64
	if run.execution.Started.IsValid() && run.execution.Ended.IsValid() {
		elapsed := run.execution.Ended.AsTime().Sub(run.execution.Started.AsTime()).Microseconds()
		wall = &elapsed
	}
	position.reading(actual, wall)
	position.reading(logged, wall)
	position.compareMeasurements(actual, logged)
	devices := run.lease.GetLease().DeviceIds
	position.require(
		containsAll(devices, actual.DeviceIds) && containsAll(actual.DeviceIds, devices),
		"measured-devices",
	)
	if actual.Actual != nil && actual.Actual.GpuCount != nil {
		position.require(*actual.Actual.GpuCount >= run.history.Minimum.GetGpuCount(), "gpu-floor")
	}
	if actual.Actual.GetGpuCount() > 0 {
		a.gpu = true
	}
}

func (c check) reading(reading *fv.FleetReadings, wall *int64) {
	dim := reading.Actual
	c.dimensions(dim)
	c.need(reading.WallUsec != nil && reading.CpuUsec != nil, "time-readings")
	if reading.WallUsec != nil {
		c.require(sameReading(reading.WallUsec, wall) && *reading.WallUsec > 0, "wall-usec")
	}
	if dim == nil {
		c.add(Incomplete, "actual-dimensions")
		return
	}
	c.need(dim.CpuCores != nil && dim.RamBytes != nil && dim.GpuCount != nil, "actual-dimensions")
	if reading.CpuUsec != nil && dim.CpuCores != nil && reading.GetWallUsec() > 0 {
		c.require(*dim.CpuCores == float64(*reading.CpuUsec)/float64(*reading.WallUsec), "cpu-ratio")
	}
	c.graphics(reading, dim)
}

func (c check) graphics(reading *fv.FleetReadings, dim *fv.FleetDimensions) {
	devices := map[string]bool{}
	for _, id := range reading.DeviceIds {
		c.require(id != "" && !devices[id], "device-identity")
		devices[id] = true
	}
	if dim.GpuCount != nil {
		c.require(int64(len(reading.DeviceIds)) == *dim.GpuCount, "gpu-count")
	}
	if dim.GetGpuCount() > 0 {
		c.need(dim.VramBytes != nil && reading.GpuUtilization != nil, "gpu-readings")
	}
	if value := reading.GpuUtilization; value != nil {
		c.require(*value >= 0 && *value <= 1, "gpu-fraction")
	}
}

func sameReading[T comparable](left, right *T) bool {
	return left == nil || right == nil || *left == *right
}

func (c check) compareMeasurements(actual, logged *fv.FleetReadings) {
	c.require(sameReading(actual.WallUsec, logged.WallUsec), "wall-usec")
	c.require(sameReading(actual.CpuUsec, logged.CpuUsec), "cpu-usec")
	c.require(sameReading(actual.GpuUtilization, logged.GpuUtilization), "gpu-utilization")
	c.require(slices.Equal(actual.DeviceIds, logged.DeviceIds), "device-list")
	left, right := actual.Actual, logged.Actual
	if left == nil || right == nil {
		return
	}
	c.require(sameReading(left.RamBytes, right.RamBytes), "ram-peak")
	c.require(sameReading(left.VramBytes, right.VramBytes), "vram-peak")
	c.require(sameReading(left.GpuCount, right.GpuCount), "gpu-count")
	if sameReading(left.VramBytes, right.VramBytes) && sameReading(actual.GpuUtilization, logged.GpuUtilization) {
		c.need((left.VramBytes == nil) == (right.VramBytes == nil) &&
			(actual.GpuUtilization == nil) == (logged.GpuUtilization == nil), "missing-gpu-fields")
	}
}

// The driver assigns the measured repeat its own occurrence role. Nothing
// else about the installed invocation may change under a feedback link.
func sameInvocation(first, repeat *v1.ProofProfile) bool {
	copyProfile := proto.CloneOf(repeat)
	copyProfile.WorkloadId = first.WorkloadId
	return proto.Equal(first, copyProfile)
}

func (a *audit) feedback(req *request) {
	history := req.history
	if dim := history.Estimate; dim != nil {
		fields := []bool{dim.CpuCores != nil, dim.RamBytes != nil, dim.GpuCount != nil, dim.VramBytes != nil}
		if slices.Contains(fields, true) && slices.Contains(fields, false) {
			a.partial = true
		}
	}
	if history.PreviousRequestId == "" && history.FeedbackId == "" {
		return
	}
	prev := a.requests[history.PreviousRequestId]
	if prev == nil {
		req.add(Incomplete, "previous-request")
		return
	}
	req.require(prev != req && sameInvocation(prev.profile, req.profile), "feedback-workload")
	rec := prev.records[history.FeedbackId]
	feedback := rec.GetFeedback()
	if feedback == nil {
		req.add(Incomplete, "feedback-record")
		return
	}
	run := prev.runs[feedback.AttemptId]
	if run == nil {
		req.add(Contradictory, "feedback-attempt")
		return
	}
	req.ordered(rec.Recorded, history.Arrived, "feedback-order")
	req.require(!prev.retired[history.FeedbackId] && feedback.ReadingsId == run.sample.GetRecordId() &&
		feedback.ResultId == run.result.GetRecordId(), "stale-feedback")
	req.require(proto.Equal(feedback.Estimate, history.Estimate), "feedback-estimate")
	req.need(feedback.Estimate != nil && !proto.Equal(feedback.Estimate, prev.history.Estimate), "unchanged-estimate")
	a.correction = true
}

type progression struct {
	previous, pressure, handoff *observation
	stuck, preserved            bool
}

func (a *audit) progress(run *attempt) {
	var state progression
	for _, obs := range run.facts {
		sample := obs.GetProcess()
		if sample == nil {
			continue
		}
		position := run.fact(obs)
		position.require(obs.Source == destination, "process-source")
		position.text(sample.ProcessId, run.execution.ProcessId, "process-continuity")
		position.ordered(run.execution.Started, obs.Observed, "process-start")
		position.ordered(obs.Observed, run.execution.Ended, "process-end")
		if sample.CpuUsec == nil || sample.ProgressUnits == nil || sample.ProgressUnit == "" {
			position.add(Incomplete, "progress-counters")
			continue
		}
		measured := run.execution.Measured
		if measured != nil && measured.CpuUsec != nil {
			position.require(*sample.CpuUsec >= 0 && *sample.CpuUsec <= *measured.CpuUsec, "process-cpu")
		}
		state.observe(run, obs, sample)
	}
	if state.preserved && run.execution.Outcome == success && run.accepted != nil {
		a.preserved = true
	}
	if state.stuck && run.disposableStall() {
		a.stalled = true
	}
}

func (run *attempt) disposableStall() bool {
	return run.profile.GetDisposable() && run.profile.GetDumpPermitted() && run.hasDump() &&
		run.execution.Outcome != success
}

func (state *progression) observe(run *attempt, obs *observation, sample *v1.ProofProcess) {
	position := run.fact(obs)
	prev := state.previous.GetProcess()
	if prev != nil {
		position.ordered(state.previous.Observed, obs.Observed, "progress-order")
		position.text(sample.ProgressUnit, prev.ProgressUnit, "progress-unit")
		position.require(!prev.GetEnded() && sample.GetCpuUsec() >= prev.GetCpuUsec() &&
			sample.GetProgressUnits() >= prev.GetProgressUnits(), "regressed-progress")
	}
	if sample.GetStalled() && prev != nil {
		position.flag(sample.Ended, false, "stall-after-exit")
		position.require(sample.GetProgressUnits() == prev.GetProgressUnits(), "false-stall")
		state.stuck = state.previous.Observed.AsTime().Before(obs.Observed.AsTime())
	}
	if sample.GetRelief() && state.handoff != nil {
		position.advanced(state.handoff, obs)
		position.flag(sample.Pressure, false, "unrelieved-pressure")
		state.preserved = true
	}
	if sample.GetHandoff() && state.pressure != nil {
		position.advanced(state.pressure, obs)
		position.need(run.handoff(state.pressure, obs), "handoff-ruling")
		state.handoff = obs
	}
	if sample.GetPressure() {
		state.pressure = obs
	}
	state.previous = obs
}

func (c check) advanced(from, to *observation) {
	first, last := from.GetProcess(), to.GetProcess()
	c.flag(first.Ended, false, "ended-process")
	c.flag(last.Ended, false, "ended-process")
	c.require(last.GetProgressUnits() > first.GetProgressUnits() && last.GetCpuUsec() > first.GetCpuUsec() &&
		from.Observed.AsTime().Before(to.Observed.AsTime()), "false-progress")
}

func (run *attempt) handoff(pressure, obs *observation) bool {
	ruling := run.records[obs.RecordId].GetRuling()
	wake := run.records[ruling.GetWakeId()].GetWake()
	pulse := run.records[wake.GetPulseId()].GetPulse()
	if pulse.GetAttemptId() != run.start.RecordId || pulse.GetReadingsId() == "" {
		return false
	}
	position := run.fact(obs)
	reading := run.records[pulse.ReadingsId]
	position.ordered(pressure.Observed, run.records[wake.PulseId].Recorded, "pressure-pulse")
	position.ordered(run.records[obs.RecordId].Recorded, obs.Observed, "handoff-time")
	if proto.Equal(reading.Recorded, pressure.Observed) && reading.GetReadings().CpuUsec != nil {
		position.require(reading.GetReadings().GetCpuUsec() == pressure.GetProcess().GetCpuUsec(), "pressure-reading")
	}
	for _, rec := range run.history.Records {
		if rec.GetNextLook().GetRulingId() == obs.RecordId {
			return true
		}
	}
	return false
}

const (
	outbound = "outbound"
	returned = "return"
	dump     = "dump"
)

func evidenceOK(ref *fv.FleetEvidence) bool {
	return ref.GetArtifactId() != "" && digestOK(ref.GetSha256()) && ref.GetSizeBytes() >= 0
}

func hasEvidence(rec *record, ref *fv.FleetEvidence) bool {
	for _, item := range rec.GetEvidence() {
		if proto.Equal(item, ref) {
			return true
		}
	}
	return false
}

func (run *attempt) hasDump() bool {
	for _, obs := range run.facts {
		artifact := obs.GetArtifact()
		if artifact.GetKind() == dump && artifact.Direction == returned && artifact.GetTransferred() {
			return true
		}
	}
	return false
}

type transfer struct {
	artifact *v1.ProofArtifact
	sources  map[v1.ProofSource]bool
}

func (run *attempt) transfers() {
	pairs := map[string]*transfer{}
	input := false
	for _, obs := range run.facts {
		artifact := obs.GetArtifact()
		if artifact == nil {
			continue
		}
		position := run.fact(obs)
		id := artifact.Evidence.GetArtifactId()
		pair := pairs[id]
		if pair == nil {
			pair = &transfer{artifact: artifact, sources: make(map[v1.ProofSource]bool)}
			pairs[id] = pair
		}
		position.require(proto.Equal(pair.artifact, artifact), "transfer-mismatch")
		pair.sources[obs.Source] = true
		run.transfer(obs, artifact)
		if artifact.Direction == outbound && artifact.Evidence.GetSha256() == run.profile.InputSha256 {
			input = true
		}
	}
	for _, pair := range pairs {
		peer := collector
		if pair.artifact.Direction == outbound {
			peer = origin
		}
		run.need(pair.sources[destination] && pair.sources[peer], "transfer-endpoints")
	}
	if run.remote() {
		run.need(input, "input-transfer")
	}
	run.joinEvidence(run.start, pairs, outbound)
	if run.accepted != nil {
		run.need(len(run.result.GetEvidence()) > 0, "return-evidence")
		run.joinEvidence(run.result, pairs, returned)
	}
}

func (run *attempt) joinEvidence(rec *record, pairs map[string]*transfer, direction string) {
	for _, ref := range rec.GetEvidence() {
		pair := pairs[ref.GetArtifactId()]
		if pair == nil {
			run.at(rec).add(Incomplete, "missing-transfer")
			continue
		}
		run.at(rec).
			require(pair.artifact.Direction == direction && proto.Equal(pair.artifact.Evidence, ref), "artifact-join")
	}
}

func (run *attempt) transfer(obs *observation, artifact *v1.ProofArtifact) {
	position := run.fact(obs)
	position.need(evidenceOK(artifact.Evidence) && artifact.Kind != "", "artifact-reference")
	position.flag(artifact.Permitted, true, "transfer-permission")
	position.flag(artifact.Verified, true, "transfer-verification")
	position.flag(artifact.Transferred, true, "transfer-state")
	if artifact.Kind == dump {
		position.flag(run.profile.DumpPermitted, true, "forbidden-dump")
	}
	switch artifact.Direction {
	case outbound:
		position.require(obs.Source == origin || obs.Source == destination, "outbound-source")
		position.require(hasEvidence(run.start, artifact.Evidence), "outbound-hash")
		position.ordered(run.lease.Recorded, obs.Observed, "transfer-before-grant")
		position.ordered(obs.Observed, run.execution.GetStarted(), "transfer-start")
	case returned:
		position.require(obs.Source == collector || obs.Source == destination, "return-source")
		position.require(hasEvidence(run.result, artifact.Evidence), "return-hash")
		position.ordered(run.execution.GetEnded(), obs.Observed, "return-time")
		if run.accepted != nil {
			position.ordered(obs.Observed, run.accepted.Observed, "accepted-before-return")
		}
	default:
		position.add(Contradictory, "transfer-direction")
	}
}
