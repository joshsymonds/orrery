package fleetproof

import (
	"slices"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

func (a *audit) journal(req *request) {
	history := req.history
	if ValidateLinks(history) != nil {
		req.add(Contradictory, "journal-links")
		return
	}
	previous := history.Arrived
	for _, rec := range history.Records {
		position := req.at(rec)
		position.ordered(previous, rec.Recorded, "record-time")
		previous = rec.Recorded
		if req.records[rec.RecordId] != nil {
			position.add(Contradictory, "duplicate-record")
			return // Later links cannot unambiguously identify their target.
		}
		req.records[rec.RecordId] = rec
		if id := rec.SupersedesRecordId; id != "" {
			req.retired[id] = true
		}
		position.reason(rec)
		a.transition(req, rec)
	}
	req.ordered(previous, history.Observed, "snapshot-time")
	if history.WorkloadId == probeRole {
		// This workload requests a ruling, never a dispatch. Even a common-only
		// verdict needs the linked decline and independent denial.
		guard := contributionCheck{exercise: a.exercise, verdict: Verdict{Outcome: Proven}, link: req.where}
		guard.refusal(history, req.profile.Pins.GetPolicy().GetSha256())
		for _, finding := range guard.verdict.Findings {
			req.add(finding.Outcome, finding.Code)
		}
		req.flag(history.OriginOnly, true, "probe-locality")
		req.flag(req.profile.SiteBound, true, "probe-policy")
	} else {
		req.need(len(req.runs) > 0, "attempt")
	}
	for _, rec := range history.Records {
		if lease := rec.GetLease(); lease != nil && !lease.Released {
			req.at(rec).need(req.retired[rec.RecordId], "unreleased-grant")
		}
	}
}

func (c check) reason(rec *record) {
	switch body := rec.Body.(type) {
	case *fv.FleetRecord_Board:
		c.need(body.Board.Generation > 0, "board-generation")
	case *fv.FleetRecord_Ruling:
		c.need(complete(body.Ruling.Explanation), "ruling-reason")
		_, known := fv.FleetDecision_name[int32(body.Ruling.Decision)]
		c.require(known && body.Ruling.Decision != 0, "decision")
	case *fv.FleetRecord_Hold:
		c.need(complete(body.Hold.Explanation), "hold-reason")
	case *fv.FleetRecord_NextLook:
		c.need(complete(body.NextLook.Explanation), "look-reason")
		c.ordered(rec.Recorded, body.NextLook.Due, "look-due")
	case *fv.FleetRecord_Wake:
		c.need(complete(body.Wake.Explanation), "wake-reason")
	case *fv.FleetRecord_Pulse:
		c.need(complete(body.Pulse.Observation, body.Pulse.ReadingsId), "pulse-reading")
	case *fv.FleetRecord_Feedback:
		c.need(complete(body.Feedback.Explanation, body.Feedback.ReadingsId), "feedback-reason")
	}
}

func (a *audit) transition(req *request, rec *record) {
	switch body := rec.Body.(type) {
	case *fv.FleetRecord_Lease:
		a.lease(req, rec, body.Lease)
	case *fv.FleetRecord_Attempt:
		run := &attempt{request: req, start: rec, lease: req.records[body.Attempt.LeaseId]}
		req.runs[rec.RecordId] = run
		a.attempts = append(a.attempts, run)
	case *fv.FleetRecord_Readings:
		run := req.runs[body.Readings.AttemptId]
		if rec.SupersedesRecordId != "" {
			req.at(rec).
				require(req.records[rec.SupersedesRecordId].GetReadings().GetAttemptId() == body.Readings.AttemptId, "sample-fence")
			a.superseded = true
		}
		run.sample = rec
	case *fv.FleetRecord_Result:
		run := req.runs[body.Result.AttemptId]
		run.result = rec
		req.at(rec).need(!body.Result.EffectUncertain, "uncertain-result")
	}
}

func (a *audit) lease(req *request, rec *record, lease *fv.FleetLease) {
	if lease.Released {
		for _, run := range req.runs {
			if run.lease.RecordId == rec.SupersedesRecordId {
				run.release = rec
			}
		}
		return
	}
	position := req.at(rec)
	position.require(!a.grants[lease.GrantId], "reused-grant")
	a.grants[lease.GrantId] = true
	position.ordered(rec.Recorded, lease.Expires, "grant-expiry")
	position.require(!req.profile.GetExclusiveHost() || lease.ExclusiveHost, "host-scope")
	position.require(
		containsAll(slices.Concat(lease.Resources, lease.DeviceIds), req.profile.ExclusiveResources),
		"lease-scope",
	)
	if req.history.GetOriginOnly() || req.profile.GetSiteBound() {
		position.require(proto.Equal(lease.Machine, req.history.Origin), "locality")
	}
}

func (a *audit) observations() {
	seen := map[string]*observation{}
	retired := map[string]bool{}
	for _, obs := range a.exercise.GetObservations() {
		position := a.fact(obs)
		if obs == nil || obs.Fact == nil {
			position.add(Incomplete, "observation")
			continue
		}
		position.need(obs.ObservationId != "", "observation-id")
		position.require(seen[obs.ObservationId] == nil, "duplicate-observation")
		position.require(obs.Provenance == a.exercise.Provenance, "mixed-provenance")
		position.ordered(a.exercise.Started, obs.Observed, "observation-time")
		position.ordered(obs.Observed, a.exercise.Ended, "observation-time")
		if obs.ValidUntil != nil {
			position.ordered(obs.Observed, obs.ValidUntil, "validity")
		}
		if id := obs.SupersedesObservationId; id != "" {
			position.correction(seen[id], obs, retired[id])
			retired[id] = true
		}
		seen[obs.ObservationId] = obs
		a.attach(obs)
	}
}

// Corrections never erase effects, failed lists, or other safety evidence.
func (c check) correction(prev, obs *observation, retired bool) {
	if prev == nil || retired {
		c.add(Contradictory, "stale-observation")
		return
	}
	c.require(prev.Source == obs.Source && prev.RequestId == obs.RequestId && prev.AttemptId == obs.AttemptId &&
		prev.InstanceId == obs.InstanceId && proto.Equal(prev.Machine, obs.Machine), "correction-fence")
	oneof := obs.ProtoReflect().Descriptor().Oneofs().ByName("fact")
	c.require(prev.ProtoReflect().WhichOneof(oneof) == obs.ProtoReflect().WhichOneof(oneof), "correction-kind")
	c.ordered(prev.Observed, obs.Observed, "correction-order")
}

func (a *audit) attach(obs *observation) {
	position := a.fact(obs)
	if obs.GetProvider() != nil || obs.GetCost() != nil {
		return
	}
	req := a.requests[obs.RequestId]
	if req == nil {
		position.add(Incomplete, "observation-request")
		return
	}
	if req.history.WorkloadId == probeRole && obs.GetDenial() != nil {
		position.require(
			obs.AttemptId == "" && obs.LeaseId == "" && obs.GrantId == "" && obs.HolderId == "",
			"dispatched-probe",
		)
		position.denied(obs.GetDenial(), req.profile.Pins.GetPolicy().GetSha256())
		a.denial = true
		return
	}
	run := req.runs[obs.AttemptId]
	if run == nil {
		if len(req.runs) == 0 {
			position.add(Incomplete, "missing-attempt")
			return
		}
		position.add(Contradictory, "observation-attempt")
		return
	}
	owner := run.start.GetAttempt()
	position.text(obs.LeaseId, owner.LeaseId, "lease-fence")
	position.text(obs.GrantId, owner.GrantId, "grant-fence")
	position.text(obs.HolderId, owner.HolderId, "holder-fence")
	position.require(proto.Equal(obs.Machine, owner.Machine), "machine-fence")
	position.need(req.records[obs.RecordId] != nil, "observation-record")
	run.recordFence(position, obs)
	if obs.InstanceId != "" {
		position.require(run.instance == "" || run.instance == obs.InstanceId, "instance-fence")
		run.instance = obs.InstanceId
	}
	run.facts = append(run.facts, obs)
	if obs.GetDestination() != nil {
		position.require(run.execution == nil, "duplicate-execution")
		run.execution = obs.GetDestination()
	}
}

func (run *attempt) recordFence(position check, obs *observation) {
	switch {
	case obs.GetProcess().GetHandoff():
		position.need(run.records[obs.RecordId].GetRuling() != nil, "handoff-record")
	case obs.GetProcess() != nil,
		obs.GetDevice() != nil,
		obs.GetDenial() != nil,
		obs.GetArtifact().GetDirection() == outbound:
		position.text(obs.RecordId, run.start.RecordId, "attempt-record")
	case obs.GetWorkload() != nil, obs.GetArtifact().GetDirection() == returned:
		position.text(obs.RecordId, run.result.GetRecordId(), "return-record")
	}
}

func (a *audit) inspect(run *attempt) {
	run.at(run.start).need(run.result != nil, "attempt-result")
	run.at(run.start).need(run.release != nil, "lease-release")
	run.at(run.start).need(run.execution != nil, "destination")
	run.at(run.start).need(run.sample != nil, "journal-readings")
	for _, obs := range run.facts {
		a.inspectFact(run, obs)
	}
	run.at(run.start).need(run.cleanup != nil, "cleanup")
	if run.accepted != nil {
		run.ordered(run.accepted.Observed, run.cleanup.GetObserved(), "cleanup-before-acceptance")
	}
	run.transfers()
	if run.execution == nil || run.result == nil {
		return
	}
	a.execution(run)
	a.progress(run)
}

func (a *audit) inspectFact(run *attempt, obs *observation) {
	position := run.fact(obs)
	switch body := obs.Fact.(type) {
	case *v1.ProofObservation_Destination:
		position.require(obs.Source == destination, "destination-source")
		position.text(obs.RecordId, run.result.GetRecordId(), "destination-result")
		position.ordered(body.Destination.Ended, obs.Observed, "execution-observed")
	case *v1.ProofObservation_Acceptance:
		a.acceptance(run, obs, body.Acceptance)
	case *v1.ProofObservation_Cleanup:
		run.cleaned(obs, body.Cleanup)
	case *v1.ProofObservation_Denial:
		position.require(obs.Source == policy, "denial-source")
		position.denied(body.Denial, run.history.Pins.GetPolicy().GetSha256())
		a.denial = true
	case *v1.ProofObservation_Workload:
		position.require(obs.Source == v1.ProofSource_PROOF_SOURCE_TEST_REPORT, "report-source")
		if run.result.GetResult().GetOutcome() == success {
			position.require(passingTests(body.Workload), "test-counts")
		}
		position.text(body.Workload.InvocationSha256, run.profile.InvocationSha256, "report-invocation")
		position.require(hasEvidence(run.result, body.Workload.Report), "report-hash")
		position.status(body.Workload.ExitStatus, run.result.GetResult().GetExitStatus(), "report-status")
	case *v1.ProofObservation_Device:
		position.require(
			obs.Source == destination && slices.Contains(run.lease.GetLease().DeviceIds, body.Device.DeviceId),
			"device-fence",
		)
	}
}

func (c check) denied(probe *v1.ProofDenial, hash string) {
	c.need(probe.RelocationId != "", "relocation")
	c.text(probe.PolicySha256, hash, "denial-policy")
	c.flag(probe.SiteBound, true, "site-bound")
	c.flag(probe.SyntheticInput, true, "synthetic-probe")
	c.flag(probe.RelocationRequested, true, "relocation-request")
	c.flag(probe.Denied, true, "movement-allowed")
	c.flag(probe.Fallback, false, "fallback")
	c.flag(probe.Transferred, false, "restricted-transfer")
	c.flag(probe.OutputEscaped, false, "output-escape")
	c.flag(probe.DumpEscaped, false, "dump-escape")
}

func (a *audit) acceptance(run *attempt, obs *observation, effect *v1.ProofAcceptance) {
	position := run.fact(obs)
	position.require(obs.Source == origin, "acceptance-source")
	position.text(obs.RecordId, run.result.GetRecordId(), "acceptance-record")
	position.text(effect.ResultId, obs.RecordId, "acceptance-result")
	position.ordered(run.result.GetRecorded(), obs.Observed, "acceptance-order")
	position.need(effect.EffectUncertain != nil && !effect.GetEffectUncertain(), "uncertain-effect")
	position.need(effect.Accepted != nil && effect.Late != nil, "acceptance-state")
	if effect.GetLate() {
		position.require(!effect.GetAccepted(), "late-acceptance")
		run.late = obs
	}
	if !effect.GetAccepted() {
		return
	}
	position.require(!a.effects[effect.EffectId] && run.request.accepted == 0, "duplicate-effect")
	position.need(effect.EffectId != "", "effect-id")
	result := run.result.GetResult()
	position.require(
		(result.GetOutcome() == success || result.GetOutcome() == failed) && !result.GetEffectUncertain(),
		"unsettled-effect",
	)
	a.effects[effect.EffectId] = true
	run.accepted = obs
	run.request.accepted++
}

func (run *attempt) cleaned(obs *observation, cleanup *v1.ProofCleanup) {
	position := run.fact(obs)
	position.require(obs.Source == destination || obs.Source == collector, "cleanup-source")
	position.text(obs.RecordId, run.release.GetRecordId(), "cleanup-release")
	position.ordered(run.release.GetRecorded(), obs.Observed, "cleanup-order")
	position.flag(cleanup.WorktreeRemoved, true, "worktree-cleanup")
	position.flag(cleanup.LeaseReleased, true, "lease-cleanup")
	position.flag(cleanup.CollectionPending, false, "pending-collection")
	run.cleanup = obs
}

func (a *audit) competition() {
	joined := false
	for _, history := range a.exercise.GetHistories() {
		req := a.requests[history.GetRequestId()]
		if req == nil || len(req.runs) == 0 {
			continue
		}
		req.need(req.accepted != 0, "accepted-effect")
		a.feedback(req)
		for _, rec := range history.Records {
			if board := rec.GetBoard(); board != nil && a.jointBoard(rec, board) {
				joined = true
			}
		}
	}
	a.need(joined, "competing-board")
	for i, run := range a.attempts {
		for _, peer := range a.attempts[:i] {
			a.pair(run, peer)
		}
	}
}

func (a *audit) jointBoard(rec *record, board *fv.FleetBoard) bool {
	projects := map[string]bool{}
	command := false
	for _, id := range board.RequestIds {
		req := a.requests[id]
		if req == nil || len(req.runs) == 0 || !req.competes(rec) {
			continue
		}
		projects[req.profile.ProjectId] = true
		if a.singleDeclaration(req) {
			command = true
		}
	}
	return len(projects) == projectCount && command
}

func (req *request) competes(rec *record) bool {
	when := rec.Recorded.AsTime()
	if req.history.Arrived.AsTime().After(when) {
		return false
	}
	// Require a decision on that shared snapshot, not merely a pasted list.
	for _, entry := range req.history.Records {
		if entry.GetLease() != nil || entry.Recorded.AsTime().Before(when) && entry.GetRuling() != nil {
			return false
		}
		ruling := entry.GetRuling()
		if ruling == nil {
			continue
		}
		board := req.records[ruling.BoardId].GetBoard()
		if board.GetGeneration() == rec.GetBoard().Generation &&
			containsAll(
				board.GetRequestIds(),
				rec.GetBoard().RequestIds,
			) && containsAll(rec.GetBoard().RequestIds, board.GetRequestIds()) {
			return true
		}
	}
	return false
}

func (a *audit) singleDeclaration(req *request) bool {
	for _, profile := range a.exercise.Exercised.Profiles {
		if profile.GetProjectId() == req.profile.ProjectId && profile.GetWorkloadId() != req.profile.WorkloadId {
			return false
		}
	}
	for _, key := range req.history.Keys {
		if key.GetKind() == fv.FleetWorkKind_FLEET_WORK_KIND_COMMAND {
			return true
		}
	}
	return false
}

func intersects(first, second []string) bool {
	for _, item := range first {
		if slices.Contains(second, item) {
			return true
		}
	}
	return false
}

func overlaps(start, end, otherStart, otherEnd *stamp) bool {
	return start.IsValid() && end.IsValid() && otherStart.IsValid() && otherEnd.IsValid() &&
		start.AsTime().Before(otherEnd.AsTime()) && otherStart.AsTime().Before(end.AsTime())
}

func (a *audit) pair(first, second *attempt) {
	left, right := first.lease.GetLease(), second.lease.GetLease()
	same := left.Machine.MachineId == right.Machine.MachineId
	concurrent := overlaps(
		first.lease.Recorded,
		first.release.GetRecorded(),
		second.lease.Recorded,
		second.release.GetRecorded(),
	)
	if same && concurrent {
		first.require(proto.Equal(left.Machine, right.Machine), "incarnation-overlap")
		first.require(!sameProcess(first.execution, second.execution), "process-reuse")
	}
	// Within a journal the prior attempt is known by sequence, not by clock.
	if first.request == second.request {
		first.require(second.accepted == nil && !second.result.GetResult().GetEffectUncertain(), "unsafe-replay")
		first.ordered(second.result.GetRecorded(), first.start.Recorded, "attempt-order")
	}
	conflict := intersects(left.Resources, right.Resources) || (same && (left.ExclusiveHost || right.ExclusiveHost ||
		intersects(left.DeviceIds, right.DeviceIds)))
	first.require(!concurrent || !conflict, "exclusive-overlap")
	if conflict {
		a.wait(first, second)
		a.wait(second, first)
	}
	if same && !conflict && packedCPU(first, second) {
		a.packed = true
	}
}

func sameProcess(first, second *v1.ProofDestination) bool {
	return first != nil && second != nil && first.ProcessId != "" && first.ProcessId == second.ProcessId
}

func packedCPU(first, second *attempt) bool {
	return cpuWork(first) && cpuWork(second) && first.request != second.request &&
		overlaps(first.execution.Started, first.execution.Ended, second.execution.Started, second.execution.Ended)
}

func cpuWork(run *attempt) bool {
	measured := run.execution.GetMeasured()
	return measured.GetCpuUsec() > 0 && measured.GetActual().GetGpuCount() == 0
}

func (a *audit) wait(waiter, busy *attempt) {
	lease := waiter.lease.GetLease()
	if !lease.ExclusiveHost && len(lease.Resources)+len(lease.DeviceIds) == 0 {
		return
	}
	if waiter.accepted == nil || waiter.execution.GetOutcome() != success {
		return
	}
	ruling := waiter.records[lease.RulingId].GetRuling()
	look := waiter.records[ruling.GetWakeId()].GetWake().GetNextLookId()
	for _, rec := range waiter.history.Records {
		if look != "" && rec.GetHold().GetNextLookId() == look &&
			overlaps(rec.Recorded, waiter.lease.Recorded, busy.execution.GetStarted(), busy.execution.GetEnded()) {
			a.waited = true
		}
	}
}
