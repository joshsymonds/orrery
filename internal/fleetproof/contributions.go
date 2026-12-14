package fleetproof

import (
	"slices"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// Contributions checks the installed workload roles, never a repository name.
// Checks supplies whole-exercise validation even for a single-role selector.
type Contributions struct{ Checks TraceChecks }

var _ ProjectChecks = Contributions{}

const (
	oracleRole = "oracle"
	strictRole = "strict"
	probeRole  = "relocation"
)

// Contribution requires both contributions by default and for R12.
func (c Contributions) Contribution(trace Trace, requirement string) Verdict {
	check := &contributionCheck{exercise: trace.Exercise, verdict: Verdict{Outcome: Proven}}
	if c.Checks == nil || trace.Exercise == nil || trace.Current == nil {
		check.issue(Incomplete, "missing-common-checks")
		return check.verdict
	}
	check.merge(c.Checks.Compare(trace.Exercise.Exercised, trace.Current))
	check.merge(c.Checks.Common(trace))
	if !proto.Equal(trace.Current, trace.Exercise.Exercised) {
		check.issue(Contradictory, "stale-installation")
	}
	switch requirement {
	case "R10":
		check.project(oracleRole, "oracle-check")
	case "R11":
		check.project(strictRole, "strict-suite")
	case "", "R12":
		check.project(oracleRole, "oracle-check")
		check.project(strictRole, "strict-suite")
	default:
		check.issue(Contradictory, "unknown-contribution")
	}
	return check.verdict
}

type contributionCheck struct {
	exercise *v1.FleetExercise
	verdict  Verdict
	link     Finding
}

func (c *contributionCheck) merge(other Verdict) {
	if other.Outcome == Contradictory || c.verdict.Outcome == Proven {
		c.verdict.Outcome = other.Outcome
	}
	c.verdict.Findings = append(c.verdict.Findings, other.Findings...)
}

func (c *contributionCheck) issue(outcome Outcome, code string) {
	finding := c.link
	finding.Outcome, finding.Code = outcome, code
	c.merge(Verdict{Outcome: outcome, Findings: []Finding{finding}})
}

func (c *contributionCheck) project(role, gate string) {
	main := c.profile(role)
	c.execution(main)
	suite := c.profile(gate)
	c.companion(main, suite)
	c.execution(suite)
	if role == strictRole {
		probe := c.profile(probeRole)
		c.companion(main, probe)
		c.relocation(probe)
	}
}

func (c *contributionCheck) companion(main, other *v1.ProofProfile) {
	if main == nil || other == nil {
		return
	}
	if main.Slot != other.Slot || main.ProjectId != other.ProjectId ||
		main.InvocationSha256 == other.InvocationSha256 ||
		!proto.Equal(main.Pins.GetCodeRevision(), other.Pins.GetCodeRevision()) ||
		!proto.Equal(main.Pins.GetDeclaration(), other.Pins.GetDeclaration()) ||
		main.Pins.GetSource() != other.Pins.GetSource() {
		c.issue(Contradictory, "wrong-companion")
	}
}

func (c *contributionCheck) profile(role string) *v1.ProofProfile {
	c.link = Finding{WorkloadID: role}
	var found *v1.ProofProfile
	for _, profile := range c.exercise.GetExercised().GetProfiles() {
		if profile.GetWorkloadId() != role {
			continue
		}
		if found != nil {
			c.issue(Contradictory, "duplicate-role")
		}
		found = profile
	}
	if found == nil {
		c.issue(Incomplete, "missing-role")
		return nil
	}
	if found.Slot == "" || found.ProjectId == "" || found.InvocationSha256 == "" || !releasedPins(found.Pins) {
		c.issue(Incomplete, "missing-project-pins")
	}
	return found
}

func releasedPins(pins *fv.FleetPins) bool {
	code, declaration := pins.GetCodeRevision(), pins.GetDeclaration()
	switch pins.GetSource() {
	case fv.FleetSource_FLEET_SOURCE_PROJECT:
		if declaration.GetCommit() != code.GetCommit() || declaration.GetTree() != code.GetTree() {
			return false
		}
	case fv.FleetSource_FLEET_SOURCE_INSTALLED:
		if declaration.GetCommit() == "" || declaration.GetTree() == "" {
			return false
		}
	default:
		return false
	}
	return code.GetCommit() != "" && code.GetTree() != "" &&
		declaration.GetSha256() != "" && declaration.GetBlob() != "" &&
		pins.GetDeclarationVersion() != 0 &&
		pinnedToolchain(pins)
}

func pinnedToolchain(pins *fv.FleetPins) bool {
	return pins.Profile != "" && pins.ToolEntry != "" && pins.LockPath != "" && pins.LockSha256 != "" &&
		pins.Runner.GetSha256() != "" && pins.Capabilities.GetSha256() != "" && pins.Policy.GetSha256() != ""
}

func (c *contributionCheck) history(profile *v1.ProofProfile, hist *v1.ProofHistory) {
	c.link = Finding{WorkloadID: profile.WorkloadId, RequestID: hist.RequestId}
	if hist.Source != v1.ProofSource_PROOF_SOURCE_JOURNAL || ValidateLinks(hist) != nil ||
		!proto.Equal(hist.Pins, profile.Pins) || hist.InvocationSha256 != profile.InvocationSha256 {
		c.issue(Contradictory, "journal-binding")
	}
	if !slices.ContainsFunc(hist.Keys, func(key *fv.FleetWorkKey) bool {
		return key.GetRepository() == profile.ProjectId && key.GetWorkId() != "" &&
			key.GetKind() == fv.FleetWorkKind_FLEET_WORK_KIND_GATE
	}) {
		c.issue(Contradictory, "wrong-gate-key")
	}
}

func (c *contributionCheck) execution(profile *v1.ProofProfile) {
	if profile == nil {
		return
	}
	accepted := 0
	for _, hist := range c.exercise.Histories {
		if hist.GetWorkloadId() != profile.WorkloadId {
			continue
		}
		c.history(profile, hist)
		for _, obs := range c.exercise.Observations {
			if obs.GetRequestId() != hist.RequestId || !obs.GetAcceptance().GetAccepted() {
				continue
			}
			accepted++
			c.accepted(profile, hist, obs)
		}
	}
	if accepted == 0 {
		c.issue(Incomplete, "missing-accepted-gate")
	}
	if accepted > 1 {
		c.issue(Contradictory, "multiple-accepted-gates")
	}
}

func contributionRecord(hist *v1.ProofHistory, id string) *fv.FleetRecord {
	for _, record := range hist.Records {
		if record.GetRecordId() == id {
			return record
		}
	}
	return nil
}

func (c *contributionCheck) accepted(profile *v1.ProofProfile, hist *v1.ProofHistory, obs *v1.ProofObservation) {
	acceptance := obs.GetAcceptance()
	record := contributionRecord(hist, acceptance.ResultId)
	result := record.GetResult()
	c.link.RecordID, c.link.ObservationID = acceptance.ResultId, obs.ObservationId
	if result.GetOutcome() != fv.FleetOutcome_FLEET_OUTCOME_SUCCEEDED || result.ExitStatus == nil ||
		result.GetExitStatus() != 0 ||
		result.EffectUncertain {
		c.issue(Contradictory, "unsuccessful-result")
		return
	}
	if acceptance.EffectId == "" || !observedFalse(acceptance.Late) || !observedFalse(acceptance.EffectUncertain) ||
		!c.fresh(obs, v1.ProofSource_PROOF_SOURCE_ORIGIN, record.Recorded) || obs.RecordId != record.RecordId {
		c.issue(Contradictory, "invalid-acceptance")
	}
	run := contributionRun{
		profile: profile,
		hist:    hist,
		result:  record,
		attempt: contributionRecord(hist, result.AttemptId),
		lease:   contributionRecord(hist, result.LeaseId),
	}
	if !run.fenced(obs) {
		c.issue(Contradictory, "acceptance-fence")
		return
	}
	c.inspect(run)
}

func observedFalse(value *bool) bool { return value != nil && !*value }

func proofBefore(first, second *timestamppb.Timestamp) bool {
	return first.IsValid() && second.IsValid() && first.AsTime().Before(second.AsTime())
}

func (c *contributionCheck) fresh(obs *v1.ProofObservation, source v1.ProofSource, since *timestamppb.Timestamp) bool {
	if slices.ContainsFunc(c.exercise.Observations, func(next *v1.ProofObservation) bool {
		return next.GetSupersedesObservationId() == obs.ObservationId
	}) {
		return false
	}
	return obs.ObservationId != "" && obs.Source == source && obs.Provenance == c.exercise.Provenance &&
		since.IsValid() && obs.Observed.IsValid() && !proofBefore(obs.Observed, since) && !proofBefore(c.exercise.Ended, obs.Observed) &&
		(obs.ValidUntil == nil || proofBefore(obs.Observed, obs.ValidUntil))
}

type contributionRun struct {
	profile                *v1.ProofProfile
	hist                   *v1.ProofHistory
	result, attempt, lease *fv.FleetRecord
}

func (run contributionRun) fenced(obs *v1.ProofObservation) bool {
	lease := run.lease.GetLease()
	return lease != nil && run.attempt.GetAttempt() != nil && obs.AttemptId == run.attempt.RecordId &&
		obs.LeaseId == run.lease.RecordId &&
		obs.GrantId == lease.GrantId &&
		obs.HolderId == lease.HolderId &&
		proto.Equal(obs.Machine, lease.Machine)
}

func (c *contributionCheck) inspect(run contributionRun) {
	var destination *v1.ProofDestination
	var tests *v1.ProofWorkload
	var device *v1.ProofObservation
	for _, obs := range c.exercise.Observations {
		if obs.GetRequestId() != run.hist.RequestId || obs.GetAttemptId() != run.attempt.RecordId {
			continue
		}
		c.link.ObservationID = obs.ObservationId
		switch {
		case obs.GetDestination() != nil:
			if destination != nil || !c.resultFact(run, obs, v1.ProofSource_PROOF_SOURCE_DESTINATION) {
				c.issue(Contradictory, "destination-fence")
			}
			destination = obs.GetDestination()
		case obs.GetWorkload() != nil:
			if tests != nil || !c.resultFact(run, obs, v1.ProofSource_PROOF_SOURCE_TEST_REPORT) {
				c.issue(Contradictory, "report-fence")
			}
			tests = obs.GetWorkload()
		case obs.GetDevice() != nil && run.profile.WorkloadId == oracleRole:
			if device != nil {
				c.issue(Contradictory, "ambiguous-device")
			}
			device = obs
		}
	}
	c.link.ObservationID = ""
	c.destination(run, destination)
	c.tests(run, tests)
	if run.profile.WorkloadId == oracleRole {
		c.oracle(run, destination, tests, device)
	}
}

func (c *contributionCheck) resultFact(run contributionRun, obs *v1.ProofObservation, source v1.ProofSource) bool {
	return run.fenced(obs) && obs.RecordId == run.result.RecordId && c.fresh(obs, source, run.result.Recorded)
}

func (c *contributionCheck) destination(run contributionRun, dest *v1.ProofDestination) {
	if dest == nil {
		c.issue(Incomplete, "missing-destination")
		return
	}
	profile := run.profile
	if !proto.Equal(dest.Pins, profile.Pins) || dest.BaseCommit != profile.Pins.GetCodeRevision().GetCommit() ||
		dest.InvocationSha256 != profile.InvocationSha256 || dest.InputSha256 == "" || dest.InputSha256 != profile.InputSha256 ||
		dest.WorktreeSha256 == "" || dest.WorktreeSha256 != profile.WorktreeSha256 {
		c.issue(Contradictory, "destination-pins")
	}
	if !successfulExecution(run, dest) {
		c.issue(Contradictory, "destination-execution")
	}
}

func successfulExecution(run contributionRun, dest *v1.ProofDestination) bool {
	return dest.ProcessId != "" && dest.Outcome == fv.FleetOutcome_FLEET_OUTCOME_SUCCEEDED && dest.ExitStatus != nil &&
		dest.GetExitStatus() == 0 &&
		proofBefore(dest.Started, dest.Ended) &&
		!proofBefore(dest.Started, run.attempt.Recorded) &&
		!proofBefore(run.result.Recorded, dest.Ended) &&
		dest.Measured.GetAttemptId() == run.attempt.RecordId &&
		proto.Equal(dest.Measured.GetMachine(), run.lease.GetLease().Machine) &&
		slices.ContainsFunc(run.hist.Records, func(record *fv.FleetRecord) bool {
			return proto.Equal(record.GetReadings(), dest.Measured)
		})
}

func (c *contributionCheck) tests(run contributionRun, tests *v1.ProofWorkload) {
	if tests == nil {
		c.issue(Incomplete, "missing-tests")
		return
	}
	profile := run.profile
	if tests.InvocationSha256 != profile.InvocationSha256 || tests.Platform == "" ||
		tests.Platform != profile.Platform ||
		len(tests.Tools) == 0 ||
		!slices.Equal(tests.Tools, profile.Tools) {
		c.issue(Contradictory, "test-invocation")
	}
	if !tests.GetGameFree() || (profile.WorkloadId == strictRole && !tests.GetStrict()) {
		c.issue(Contradictory, "test-mode")
	}
	if !passingTests(tests) {
		c.issue(Contradictory, "test-counts")
	}
	if !reportBound(run.result, tests.Report) {
		c.issue(Contradictory, "unbound-report")
	}
}

func passingTests(tests *v1.ProofWorkload) bool {
	return tests.GetPassed() > 0 && tests.Failed != nil && tests.GetFailed() == 0 && tests.Skipped != nil &&
		tests.GetSkipped() == 0 &&
		tests.ExitStatus != nil &&
		tests.GetExitStatus() == 0
}

func reportBound(record *fv.FleetRecord, report *fv.FleetEvidence) bool {
	return report.GetArtifactId() != "" && report.Sha256 != "" && report.SizeBytes > 0 &&
		slices.ContainsFunc(record.Evidence, func(item *fv.FleetEvidence) bool { return proto.Equal(item, report) })
}

func (c *contributionCheck) oracle(
	run contributionRun,
	dest *v1.ProofDestination,
	tests *v1.ProofWorkload,
	obs *v1.ProofObservation,
) {
	if !c.isolated(run, dest) {
		c.issue(Contradictory, "oracle-cache")
	}
	if obs == nil {
		c.issue(Incomplete, "missing-device")
		return
	}
	c.link.ObservationID = obs.ObservationId
	if !run.fenced(obs) || obs.RecordId != run.attempt.RecordId ||
		!c.fresh(obs, v1.ProofSource_PROOF_SOURCE_DESTINATION, dest.GetStarted()) ||
		!proofBefore(obs.Observed, dest.GetEnded()) {
		c.issue(Contradictory, "device-fence")
	}
	device := obs.GetDevice()
	if !oracleDriver(run.profile, device) {
		c.issue(Contradictory, "oracle-driver")
	}
	if !oracleHeap(run, device) {
		c.issue(Contradictory, "oracle-heap")
	}
	if !sameDevice(run, dest, tests, device.DeviceId) {
		c.issue(Contradictory, "oracle-device")
	}
	if c.conflict(run, device.DeviceId) {
		c.issue(Contradictory, "conflicting-lease")
	}
}

func (c *contributionCheck) isolated(run contributionRun, dest *v1.ProofDestination) bool {
	if !dest.GetCacheIsolated() || dest.CacheId == "" || dest.CacheScope == "" ||
		dest.CacheScope != run.profile.CacheScope {
		return false
	}
	for _, obs := range c.exercise.Observations {
		if obs.GetDestination().GetCacheId() == dest.CacheId &&
			(obs.RequestId != run.hist.RequestId || obs.AttemptId != run.attempt.RecordId) {
			return false
		}
	}
	return true
}

func oracleDriver(profile *v1.ProofProfile, device *v1.ProofDevice) bool {
	return device.GetAuthorized() && device.Family == "amd" && device.Family == profile.DeviceFamily &&
		device.Icd == "vulkan" &&
		device.Icd == profile.Icd &&
		device.GetForkVerified() &&
		device.ForkSha256 != "" &&
		device.ForkSha256 == profile.ForkSha256
}

func oracleHeap(run contributionRun, device *v1.ProofDevice) bool {
	return device.HeapId != "" && (device.HeapKind == "shared" || device.HeapKind == "dedicated") &&
		device.FreeBytes != nil && device.GetFreeBytes() >= 0 && device.UsableBytes != nil && device.GetUsableBytes() > 0 &&
		run.profile.RequiredHeapBytes != nil && run.profile.GetRequiredHeapBytes() >= 0 &&
		device.GetUsableBytes() >= max(run.profile.GetRequiredHeapBytes(), run.hist.Minimum.GetVramBytes())
}

func sameDevice(run contributionRun, dest *v1.ProofDestination, tests *v1.ProofWorkload, id string) bool {
	lease := run.lease.GetLease()
	measured := dest.GetMeasured()
	return id != "" && id == tests.GetDeviceId() && slices.Contains(lease.DeviceIds, id) &&
		slices.Contains(run.profile.ExclusiveResources, id) && measured.GetActual().GetGpuCount() == 1 &&
		slices.Equal(measured.GetDeviceIds(), []string{id})
}

// Expiry alone is not release. Compare the actual lease intervals, including
// other requests whose holder names or request-local record IDs coincide.
func (c *contributionCheck) conflict(run contributionRun, id string) bool {
	end := leaseEnd(run.hist, run.lease)
	for _, hist := range c.exercise.Histories {
		for _, record := range hist.GetRecords() {
			if record == run.lease || !competingLease(record.GetLease(), run.lease.GetLease(), id) {
				continue
			}
			if !proofBefore(end, record.Recorded) && !proofBefore(leaseEnd(hist, record), run.lease.Recorded) {
				return true
			}
		}
	}
	return false
}

func competingLease(other, own *fv.FleetLease, id string) bool {
	return other != nil && !other.Released && proto.Equal(other.Machine, own.Machine) &&
		(own.ExclusiveHost || other.ExclusiveHost || slices.Contains(other.DeviceIds, id) || slices.Contains(other.Resources, id))
}

func leaseEnd(hist *v1.ProofHistory, start *fv.FleetRecord) *timestamppb.Timestamp {
	for _, record := range hist.Records {
		if record.GetSupersedesRecordId() == start.RecordId && record.GetLease().GetReleased() {
			return record.Recorded
		}
	}
	return nil
}

func (c *contributionCheck) relocation(profile *v1.ProofProfile) {
	if profile == nil {
		return
	}
	if !profile.GetSiteBound() || !observedFalse(profile.DumpPermitted) {
		c.issue(Contradictory, "relocation-policy")
	}
	found := false
	for _, hist := range c.exercise.Histories {
		if hist.GetWorkloadId() != probeRole {
			continue
		}
		found = true
		c.history(profile, hist)
		c.refusal(hist, profile.Pins.GetPolicy().GetSha256())
	}
	if !found {
		c.issue(Incomplete, "missing-relocation")
	}
}

func (c *contributionCheck) decline(hist *v1.ProofHistory) *fv.FleetRecord {
	var ruling *fv.FleetRecord
	for _, record := range hist.Records {
		if record.GetRuling() != nil {
			ruling = record
		}
		if record.GetAttempt() != nil || record.GetLease() != nil || record.GetResult() != nil ||
			record.GetRuling().GetDecision() == fv.FleetDecision_FLEET_DECISION_GRANT {
			c.issue(Contradictory, "relocation-executed")
		}
	}
	if ruling.GetRuling().GetDecision() != fv.FleetDecision_FLEET_DECISION_DECLINE {
		c.issue(Incomplete, "missing-decline")
	}
	for _, other := range c.exercise.Histories {
		if other.GetPreviousRequestId() == hist.RequestId {
			c.issue(Contradictory, "relocation-fallback")
		}
	}
	return ruling
}

func (c *contributionCheck) refusal(hist *v1.ProofHistory, policy string) {
	ruling := c.decline(hist)
	found := false
	for _, obs := range c.exercise.Observations {
		if obs.GetRequestId() != hist.RequestId {
			continue
		}
		c.link.ObservationID = obs.ObservationId
		if probeMovement(obs) {
			c.issue(Contradictory, "relocation-movement")
		}
		denial := obs.GetDenial()
		if denial == nil {
			continue
		}
		found = true
		if !c.fresh(obs, v1.ProofSource_PROOF_SOURCE_POLICY, ruling.GetRecorded()) ||
			obs.RecordId != ruling.GetRecordId() ||
			denial.RelocationId != hist.RequestId ||
			denial.PolicySha256 != policy {
			c.issue(Contradictory, "unrelated-refusal")
		}
		if !denial.GetSiteBound() || !denial.GetSyntheticInput() || !denial.GetRelocationRequested() ||
			!denial.GetDenied() {
			c.issue(Contradictory, "not-denied")
		}
	}
	if !found {
		c.issue(Incomplete, "missing-refusal")
	}
}

func probeMovement(obs *v1.ProofObservation) bool {
	if denial := obs.GetDenial(); denial != nil {
		return !observedFalse(denial.Fallback) || !observedFalse(denial.Transferred) ||
			!observedFalse(denial.OutputEscaped) ||
			!observedFalse(denial.DumpEscaped)
	}
	return obs.GetProcess() != nil || obs.GetDestination() != nil || obs.GetWorkload() != nil ||
		obs.GetAcceptance() != nil ||
		(obs.GetArtifact() != nil && !observedFalse(obs.GetArtifact().Transferred))
}
