package enginehost

import (
	"context"
	"fmt"
	"maps"
	"regexp"
	"slices"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

func commandResultSummary(
	ctx context.Context,
	st *store.Store,
	run store.CommandRun,
	req *v1.ReadCommandRequest,
) (*v1.ReadCommandResponse, error) {
	reply, err := commandSummary(run, req)
	if err != nil || req.GetWait() || req.GetOffset() != 0 || reviewedRow(run) || run.Fenced {
		return reply, err
	}
	reply.Accounting, err = commandAccounting(ctx, st, run)
	return reply, err
}

// Read only after ownCommand. A producer's observations describe its checkout,
// never the joining caller's checkout, and cannot authorize proof reuse.
func commandAccounting(ctx context.Context, st *store.Store, run store.CommandRun) (*v1.CommandAccounting, error) {
	physical := run
	if run.Producer != 0 {
		var err error
		physical, err = st.CommandRunByID(ctx, run.Producer)
		if err != nil {
			return nil, fmt.Errorf("accounting producer: %w", err)
		}
		if physical.Action == "" || physical.Producer != 0 {
			return nil, ErrCommandNotFound
		}
	}
	a := &v1.CommandAccounting{PhysicalRequest: commandRunID(physical.ID), Subscriber: run.Producer != 0}
	if !physical.Created.IsZero() {
		a.SubmittedMs = physical.Created.UnixMilli()
	}
	if !physical.Launched.IsZero() {
		a.LaunchedMs = proto.Int64(physical.Launched.UnixMilli())
		a.JoinedAfterLaunch = a.Subscriber && run.Created.After(physical.Launched)
	}
	if !physical.End.Ended.IsZero() {
		a.EndedMs = proto.Int64(physical.End.Ended.UnixMilli())
	}
	if validSourceStamp.MatchString(physical.SourceStamp) {
		a.SourceStamp = physical.SourceStamp
	}
	sel := store.CommandSelection{Caller: run.Caller, Physical: physical.ID}
	err := st.CommandCharges(ctx, sel, func(row store.CommandCharge) error {
		a.Attempts = append(a.Attempts, commandAttempt(row))
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("physical attempts: %w", err)
	}
	return a, nil
}

var validSourceStamp = regexp.MustCompile(
	`^source HEAD=([a-f0-9]{40}|[a-f0-9]{64}) (dirty=(true|false|unknown)|changes=[a-f0-9]{64})$`,
)

// Select fields explicitly. A shared attempt must never reveal the
// producer's session, role, environment, dumps or arbitrary diagnostic text.
func commandAttempt(row store.CommandCharge) *v1.CommandAttempt {
	f := row.Feedback
	a := &v1.CommandAttempt{AttemptId: row.ID, Machine: row.Machine, GrantedUs: row.Started, CompletedUs: row.Completed,
		Outcome: f.GetOutcome(), Submitted: f.GetSubmitted(), Actual: f.GetActual(), SignedError: f.GetSignedError(),
		Sizing: f.GetProvenance().GetSizing(), SizingSources: f.GetProvenance().GetSizingSources()}
	r := f.GetReadings()
	if r == nil {
		return a
	}
	a.CpuUsec, a.WallUsec, a.GpuUtilization = r.CpuUsec, r.WallUsec, r.GpuUtilization
	if r.ExecutionStart.IsValid() {
		a.ExecutionStartUs = proto.Int64(r.ExecutionStart.AsTime().UnixMicro())
	}
	if r.ExecutionEnd.IsValid() {
		a.ExecutionEndUs = proto.Int64(r.ExecutionEnd.AsTime().UnixMicro())
	}
	a.WaitMaxRssBytes, a.SampledTreePssBytes = r.WaitMaxRssBytes, r.SampledTreePssBytes
	a.ScopeMemoryPeakBytes = r.ScopeMemoryPeakBytes
	if r.Progress != nil {
		a.LogicalIoBytes, a.CpuPressureFullUsec = r.Progress.IoBytes, r.Progress.HeldUsec
	}
	for _, io := range r.ScopeBlockIo {
		if blockDeviceName.MatchString(io.GetDevice()) {
			a.ScopeBlockIo = append(a.ScopeBlockIo, io)
		}
	}
	a.Missing = accountingKeys(slices.Collect(maps.Keys(r.GetScope().GetMissing())))
	a.Resets = accountingKeys(r.GetScope().GetReset_())
	return a
}

var blockDeviceName = regexp.MustCompile(`^[0-9]{1,10}:[0-9]{1,10}$`)

func accountingKeys(keys []string) []string {
	out := make([]string, 0, len(keys))
	for _, key := range keys {
		switch key {
		case "cpu_usec",
			"wall_usec",
			"memory_bytes",
			"io_bytes",
			"scope_block_io",
			"gpu",
			"vram_bytes",
			"devices",
			"scope_memory_peak":
			out = append(out, key)
		default:
			out = append(out, "other")
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}
