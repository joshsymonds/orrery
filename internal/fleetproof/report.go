package fleetproof

import (
	"fmt"
	"io"
	"strings"
	"time"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

var _ Reporter = Verifier{}

const unknown = "unknown"

func (out Outcome) String() string {
	switch out {
	case Proven:
		return "Proven"
	case Contradictory:
		return "Contradictory"
	default:
		return "Incomplete"
	}
}

// Keep the receipt projection boundary even in diagnostics: no journal prose,
// paths, error text, arbitrary protobuf formatting, or terminal control bytes.
func alias(value string) string {
	if value == "" {
		return unknown
	}
	for _, ch := range value {
		valid := ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || ch >= '0' && ch <= '9' ||
			strings.ContainsRune("-_.+", ch)
		if !valid {
			return "redacted"
		}
	}
	return value
}

func optional[T bool | int64 | uint64 | float64 | int32](value *T) string {
	if value == nil {
		return unknown
	}
	return fmt.Sprint(*value)
}

func instant(value *stamp) string {
	if !value.IsValid() {
		return unknown
	}
	return value.AsTime().UTC().Format(time.RFC3339Nano)
}

func dimensions(dim *fv.FleetDimensions) string {
	if dim == nil {
		return unknown
	}
	return fmt.Sprintf(
		"cores=%s ram_bytes=%s gpu_count=%s vram_bytes=%s",
		optional(dim.CpuCores),
		optional(dim.RamBytes),
		optional(dim.GpuCount),
		optional(dim.VramBytes),
	)
}

func component(value *fv.FleetComponent) string {
	return alias(value.GetVersion()) + "@" + alias(value.GetSha256())
}

// Report emits the supplied combined verdict, not a new, weaker common verdict.
func (Verifier) Report(writer io.Writer, trace Trace, verdict Verdict) error {
	var out strings.Builder
	ex := trace.Exercise
	fmt.Fprintf(&out, "receipt=%s sha256=%s exercise=%s provenance=%s verdict=%s\n", alias(trace.Ref.GetReceiptId()),
		alias(trace.Ref.GetSha256()), alias(ex.GetExerciseId()), ex.GetProvenance(), verdict.Outcome)
	printTuple(&out, "exercised", ex.GetExercised())
	printTuple(&out, "deployed", trace.Current)
	for _, history := range ex.GetHistories() {
		fmt.Fprintf(
			&out,
			"%s queue=%s request=%s workload=%s estimate: %s\n",
			instant(history.GetArrived()),
			alias(history.GetQueueId()),
			alias(history.GetRequestId()),
			alias(history.GetWorkloadId()),
			dimensions(history.GetEstimate()),
		)
		for _, rec := range history.GetRecords() {
			printRecord(&out, rec)
		}
	}
	for _, obs := range ex.GetObservations() {
		printFact(&out, obs)
	}
	for _, finding := range verdict.Findings {
		fmt.Fprintf(
			&out,
			"%s %s workload=%s request=%s record=%s observation=%s\n",
			finding.Outcome,
			alias(finding.Code),
			alias(finding.WorkloadID),
			alias(finding.RequestID),
			alias(finding.RecordID),
			alias(finding.ObservationID),
		)
	}
	if _, err := io.WriteString(writer, out.String()); err != nil {
		return fmt.Errorf("write fleet proof: %w", err)
	}
	return nil
}

func printTuple(out *strings.Builder, label string, tuple *v1.ProofTuple) {
	fmt.Fprintf(
		out,
		"%s installation=%s deployment=%s scenario=%s\n",
		label,
		component(tuple.GetInstallation()),
		component(tuple.GetDeployment()),
		alias(tuple.GetScenarioSha256()),
	)
	for _, release := range tuple.GetReleases() {
		fmt.Fprintf(
			out,
			"  change=%s release=%s delivered=%s deployed=%s\n",
			alias(release.GetChangeId()),
			component(release.GetRelease()),
			alias(release.GetDeliveredCommit()),
			alias(release.GetDeployedCommit()),
		)
	}
	for _, profile := range tuple.GetProfiles() {
		pins := profile.GetPins()
		fmt.Fprintf(
			out,
			"  project=%s workload=%s code=%s manifest=%s worktree=%s lock=%s policy=%s\n",
			alias(profile.GetProjectId()),
			alias(profile.GetWorkloadId()),
			alias(pins.GetCodeRevision().GetCommit()),
			alias(pins.GetDeclaration().GetSha256()),
			alias(profile.GetWorktreeSha256()),
			alias(pins.GetLockSha256()),
			component(pins.GetPolicy()),
		)
	}
}

func machineName(machine *fv.FleetMachine) string {
	return alias(machine.GetMachineId()) + "@" + alias(machine.GetIncarnation())
}

func printRecord(out *strings.Builder, rec *record) {
	fmt.Fprintf(out, "  %s record=%s", instant(rec.GetRecorded()), alias(rec.GetRecordId()))
	if rec.GetSupersedesRecordId() != "" {
		fmt.Fprintf(out, " supersedes=%s", alias(rec.SupersedesRecordId))
	}
	switch body := rec.GetBody().(type) {
	case *fv.FleetRecord_Board:
		fmt.Fprintf(out, " board=%d", body.Board.Generation)
	case *fv.FleetRecord_Ruling:
		fmt.Fprintf(out, " decision=%s board=%s", body.Ruling.Decision, alias(body.Ruling.BoardId))
	case *fv.FleetRecord_NextLook:
		fmt.Fprintf(out, " next=%s", instant(body.NextLook.Due))
	case *fv.FleetRecord_Lease:
		lease := body.Lease
		fmt.Fprintf(
			out,
			" grant=%s holder=%s machine=%s released=%t",
			alias(lease.GrantId),
			alias(lease.HolderId),
			machineName(lease.Machine),
			lease.Released,
		)
		for _, device := range lease.DeviceIds {
			fmt.Fprintf(out, " exclusive_device=%s", alias(device))
		}
	case *fv.FleetRecord_Attempt:
		fmt.Fprintf(out, " attempt lease=%s", alias(body.Attempt.LeaseId))
	case *fv.FleetRecord_Feedback:
		fmt.Fprintf(out, " feedback: %s", dimensions(body.Feedback.Estimate))
	case *fv.FleetRecord_Result:
		fmt.Fprintf(out, " result=%s exit=%s", body.Result.Outcome, optional(body.Result.ExitStatus))
	}
	fmt.Fprintln(out)
}

func printFact(out *strings.Builder, obs *observation) {
	fmt.Fprintf(
		out,
		"%s observation=%s source=%s request=%s attempt=%s instance=%s",
		instant(obs.GetObserved()),
		alias(obs.GetObservationId()),
		obs.GetSource(),
		alias(obs.GetRequestId()),
		alias(obs.GetAttemptId()),
		alias(obs.GetInstanceId()),
	)
	switch body := obs.GetFact().(type) {
	case *v1.ProofObservation_Destination:
		exec := body.Destination
		fmt.Fprintf(
			out,
			" machine=%s start=%s end=%s outcome=%s",
			machineName(obs.Machine),
			instant(exec.Started),
			instant(exec.Ended),
			exec.Outcome,
		)
		if read := exec.Measured; read != nil {
			fmt.Fprintf(
				out,
				" wall_usec=%s cpu_usec=%s %s gpu_utilization=%s",
				optional(read.WallUsec),
				optional(read.CpuUsec),
				dimensions(read.Actual),
				optional(read.GpuUtilization),
			)
		}
	case *v1.ProofObservation_Cost:
		cost := body.Cost
		fmt.Fprintf(
			out,
			" billable_usec=%s hourly_usd_micros=%s actual_usd_micros=%s budget_authorized=%s",
			optional(cost.BillableUsec),
			optional(cost.HourlyUsdMicros),
			optional(cost.ActualUsdMicros),
			optional(cost.BudgetAuthorized),
		)
	case *v1.ProofObservation_Provider:
		fact := body.Provider
		fmt.Fprintf(
			out,
			" action=%s list_success=%s uncertain=%s rows=%d receipt_sha256=%s",
			alias(fact.Action),
			optional(fact.ListSucceeded),
			optional(fact.Uncertain),
			len(fact.Instances),
			alias(fact.Receipt.GetSha256()),
		)
		for _, row := range fact.Instances {
			fmt.Fprintf(out, " occupant=%s", alias(row.GetInstanceId()))
		}
	case *v1.ProofObservation_Cleanup:
		cleanup := body.Cleanup
		fmt.Fprintf(
			out,
			" cleanup worktree_removed=%s lease_released=%s pending=%s idle=%s retired=%s",
			optional(cleanup.WorktreeRemoved),
			optional(cleanup.LeaseReleased),
			optional(cleanup.CollectionPending),
			optional(cleanup.Idle),
			optional(cleanup.Retired),
		)
	case *v1.ProofObservation_Acceptance:
		fmt.Fprintf(out, " accepted=%s late=%s", optional(body.Acceptance.Accepted), optional(body.Acceptance.Late))
	case *v1.ProofObservation_Process:
		fmt.Fprintf(
			out,
			" progress=%s pressure=%s handoff=%s relief=%s stalled=%s",
			optional(body.Process.ProgressUnits),
			optional(body.Process.Pressure),
			optional(body.Process.Handoff),
			optional(body.Process.Relief),
			optional(body.Process.Stalled),
		)
	case *v1.ProofObservation_Artifact:
		fmt.Fprintf(
			out,
			" direction=%s sha256=%s",
			alias(body.Artifact.Direction),
			alias(body.Artifact.Evidence.GetSha256()),
		)
	case *v1.ProofObservation_Intervention:
		fmt.Fprintf(out, " interrupted=%s", optional(body.Intervention.Interrupted))
	default:
		printContribution(out, obs)
	}
	fmt.Fprintln(out)
}

func printContribution(out *strings.Builder, obs *observation) {
	switch body := obs.GetFact().(type) {
	case *v1.ProofObservation_Device:
		dev := body.Device
		fmt.Fprintf(
			out,
			" device=%s family=%s icd=%s authorized=%s fork=%s fork_verified=%s heap=%s usable_bytes=%s free_bytes=%s",
			alias(dev.DeviceId),
			alias(dev.Family),
			alias(dev.Icd),
			optional(dev.Authorized),
			alias(dev.ForkSha256),
			optional(dev.ForkVerified),
			alias(dev.HeapKind),
			optional(dev.UsableBytes),
			optional(dev.FreeBytes),
		)
	case *v1.ProofObservation_Workload:
		tests := body.Workload
		fmt.Fprintf(
			out,
			" tests invocation=%s game_free=%s strict=%s passed=%s failed=%s skipped=%s exit=%s device=%s report_sha256=%s",
			alias(tests.InvocationSha256),
			optional(tests.GameFree),
			optional(tests.Strict),
			optional(tests.Passed),
			optional(tests.Failed),
			optional(tests.Skipped),
			optional(tests.ExitStatus),
			alias(tests.DeviceId),
			alias(tests.Report.GetSha256()),
		)
	case *v1.ProofObservation_Denial:
		fmt.Fprintf(
			out,
			" relocation_denied=%s fallback=%s transferred=%s output_escaped=%s dump_escaped=%s",
			optional(body.Denial.Denied),
			optional(body.Denial.Fallback),
			optional(body.Denial.Transferred),
			optional(body.Denial.OutputEscaped),
			optional(body.Denial.DumpEscaped),
		)
	}
}
