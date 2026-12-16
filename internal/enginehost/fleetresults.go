package enginehost

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"hash"

	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	ft "github.com/joshsymonds/orrery/internal/fleettransport"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/keylines"
	"github.com/joshsymonds/orrery/internal/store"
)

func matchingFence(wireFence *wire.Fence, owner fleet.AttemptFence) bool {
	return wireFence != nil && completeFence(owner) &&
		sameFence(
			owner,
			fleet.AttemptFence{
				RequestID: wireFence.RequestId,
				AttemptID: wireFence.AttemptId,
				LeaseID:   wireFence.LeaseId,
				GrantID:   wireFence.GrantId,
				HolderID:  wireFence.HolderId,
				Machine:   wireFence.Machine,
			},
		)
}

func matchingCommit(commit ft.Committed, owner fleet.AttemptFence) bool {
	if !matchingFence(commit.Fence, owner) || commit.Receipt == nil {
		return false
	}
	digest, err := ft.ReceiptSHA256(commit.Fence, commit.Receipt)
	result, sample := commit.Result.GetResult(), commit.Readings.GetReadings()
	return err == nil && commit.Result.GetRecordId() == "result-"+digest &&
		commit.Readings.GetRecordId() == "readings-"+digest &&
		commit.Result.RequestId == owner.RequestID &&
		commit.Readings.RequestId == owner.RequestID &&
		result.GetAttemptId() == owner.AttemptID &&
		sample.GetAttemptId() == owner.AttemptID &&
		result.LeaseId == owner.LeaseID &&
		proto.Equal(result.Machine, owner.Machine) &&
		proto.Equal(sample.Machine, owner.Machine) &&
		proto.Equal(result, commit.Receipt.Result) &&
		proto.Equal(sample, commit.Receipt.Readings) &&
		!result.EffectUncertain
}

// Each connection can start at a durable nonzero cursor. Live tails are for
// display only. Reconstruct final output from the sealed streams on readopt.
type fleetStream struct {
	tail   []byte
	offset int64
	digest hash.Hash
	lines  *keylines.Writer
}

type fleetObserver struct {
	attempt fleet.AttemptFence
	fence   *wire.Fence
	limit   int
	streams map[wire.Channel]*fleetStream
	lines   keylines.Collector
	live    *LiveRuns
	entry   *liveRunEntry
	stalled bool
	// bind, when set, is the reviewed binding of this occurrence's return. It runs on the verified return before any of its
	// evidence is accepted, and a refusal returns no evidence. Nil for ordinary work.
	bind func(context.Context, ReviewedImported) error
}

func observeFleet(run gateRun, attempt fleet.AttemptFence, limit int) *fleetObserver {
	observer := &fleetObserver{
		attempt: attempt,
		limit:   limit,
		live:    run.Live,
		streams: make(map[wire.Channel]*fleetStream),
	}
	for _, ch := range []wire.Channel{wire.Channel_CHANNEL_STDOUT, wire.Channel_CHANNEL_STDERR, wire.Channel_CHANNEL_DIAGNOSTIC} {
		observer.streams[ch] = &fleetStream{digest: sha256.New(), lines: observer.lines.Writer()}
	}
	if live := observer.live; live != nil {
		observer.entry = &liveRunEntry{
			LiveRun: LiveRun{Grant: attempt.GrantID, Host: run.Run.Host, Machine: attempt.Machine.MachineId},
			stop:    make(chan struct{}),
		}
		live.mu.Lock()
		live.runs[attempt.GrantID] = observer.entry
		live.mu.Unlock()
		if live.report != nil {
			live.report(attempt.GrantID, attempt.Machine.MachineId)
		}
	}
	return observer
}

func (o *fleetObserver) close() {
	if o.live != nil {
		o.live.unregister(o.entry)
	}
}

func (o *fleetObserver) accept(ctx context.Context, fence *wire.Fence) bool {
	if ctx.Err() != nil || !matchingFence(fence, o.attempt) {
		return false
	}
	if o.fence == nil {
		o.fence = proto.CloneOf(fence)
	}
	return proto.Equal(fence, o.fence)
}

func (o *fleetObserver) Progress(ctx context.Context, fence *wire.Fence, progress *wire.Progress) error {
	stream := o.streams[progress.GetChannel()]
	if !o.accept(ctx, fence) || stream == nil || progress.Offset < 0 ||
		stream.offset != 0 && progress.Offset != stream.offset {
		return fleet.ErrStaleRuling
	}
	if _, err := stream.digest.Write(progress.Redacted); err != nil {
		return fmt.Errorf("hash fleet progress: %w", err)
	}
	if _, err := stream.lines.Write(progress.Redacted); err != nil {
		return fmt.Errorf("collect fleet output: %w", err)
	}
	stream.offset = progress.Offset + int64(len(progress.Redacted))
	stream.tail = append(stream.tail, progress.Redacted...)
	stream.tail = stream.tail[max(0, len(stream.tail)-o.limit):]
	if live := o.live; live != nil {
		stdout, stderr := o.streams[wire.Channel_CHANNEL_STDOUT], o.streams[wire.Channel_CHANNEL_STDERR]
		live.mu.Lock()
		o.entry.Newest = liveNewest(string(stdout.tail), string(stderr.tail))
		o.entry.KeyLines = o.lines.Lines()
		live.mu.Unlock()
	}
	return nil
}

func (o *fleetObserver) Pulse(ctx context.Context, fence *wire.Fence, sample *fv.FleetReadings) error {
	if !o.accept(ctx, fence) || sample.GetAttemptId() != o.attempt.AttemptID ||
		!proto.Equal(sample.Machine, o.attempt.Machine) {
		return fleet.ErrStaleRuling
	}
	live := o.live
	if live == nil {
		return nil
	}
	progress := sample.Progress
	signal := &fv.FleetPulse{
		AttemptId: sample.AttemptId,
		Progress:  proto.CloneOf(progress),
		Scope:     proto.CloneOf(sample.Scope),
	}
	pulse := &hostexec.Pulse{
		Signal:                  signal,
		StallUsec:               progress.GetStallUsec(),
		LongestEarlierStallUsec: progress.GetLongestStallUsec(),
		MemoryBytes:             progress.GetMemoryBytes(),
		OutputBytes:             progress.GetOutputBytes(),
		CPUMinuteUsec:           progress.GetCpuUsec(),
		IOMinuteBytes:           progress.GetIoBytes(),
	}
	if sample.ExecutionEnd != nil {
		pulse.SampledAt = sample.ExecutionEnd.AsTime()
	}
	if progress == nil {
		// Some scope providers expose only the execution counters. Preserve
		// presence rather than fabricating minute rates or stall durations.
		signal.Progress = &fv.FleetProgress{CpuUsec: sample.CpuUsec, WallUsec: sample.WallUsec}
		if sample.Actual != nil {
			signal.Progress.MemoryBytes = sample.Actual.RamBytes
		}
	}
	if progress.GetLastProgress() != nil {
		pulse.OutputAt = progress.LastProgress.AsTime()
	}
	live.mu.Lock()
	o.entry.Pulse = pulse
	report := live.reportStall
	live.mu.Unlock()
	stalled := pulse.StallUsec > 0
	if report != nil && (stalled || o.stalled) {
		if err := report(
			o.attempt.GrantID,
			grants.StallReport{Stall: time.Duration(pulse.StallUsec) * time.Microsecond, Ended: !stalled},
		); err != nil {
			return fmt.Errorf("report destination stall: %w", err)
		}
	}
	o.stalled = stalled
	return nil
}

type resultReplay interface {
	ReplayResult(context.Context, ft.Key, ft.Observer) error
}

func (d *fleetDispatch) ReplayResult(ctx context.Context, key ft.Key, out ft.Observer) error {
	replay, ok := d.RecoverableController.(resultReplay)
	if !ok {
		return fleet.ErrRulingsUnavailable
	}
	if err := replay.ReplayResult(ctx, key, out); err != nil {
		return fmt.Errorf("read committed streams: %w", err)
	}
	return nil
}

func (o *fleetObserver) verified(receipt *wire.Receipt) bool {
	for _, pair := range []struct {
		channel wire.Channel
		blob    *wire.Blob
	}{
		{wire.Channel_CHANNEL_STDOUT, receipt.Stdout}, {wire.Channel_CHANNEL_STDERR, receipt.Stderr}, {wire.Channel_CHANNEL_DIAGNOSTIC, receipt.Diagnostic},
	} {
		s, blob := o.streams[pair.channel], pair.blob
		if blob == nil || s.offset != blob.SizeBytes || fmt.Sprintf("%x", s.digest.Sum(nil)) != blob.Sha256 {
			return false
		}
		s.lines.Flush()
	}
	return true
}

func (o *fleetObserver) importResult(
	ctx context.Context,
	transport FleetTransport,
	returned ft.Committed,
	held grants.Grant,
	plan gatePlan,
) (gateResult, error) {
	// The binding belongs to the occurrence, not to the observer that a replay below may replace.
	bind := o.bind
	key := transportKey(o.attempt)
	commit, err := transport.ReadResult(ctx, key)
	if err != nil || !matchingCommit(commit, o.attempt) || !proto.Equal(commit.Fence, returned.Fence) ||
		!proto.Equal(commit.Result, returned.Result) ||
		!proto.Equal(commit.Readings, returned.Readings) ||
		!proto.Equal(commit.Receipt, returned.Receipt) ||
		!o.accept(ctx, commit.Fence) {
		return gateResult{}, errors.Join(err, fleet.ErrStaleRuling)
	}
	// A full live stream is usable once its sizes and hashes match. Only
	// reconnects and incomplete local observations need sealed replay.
	if !o.verified(commit.Receipt) {
		if o, err = o.recovered(ctx, transport, key, commit); err != nil {
			return gateResult{}, err
		}
	}
	files, err := verifiedFiles(ctx, transport, commit)
	if err != nil {
		return gateResult{}, err
	}
	err = bindReturn(ctx, bind, commit, files)
	if err != nil {
		return gateResult{}, err
	}
	result, err := o.gateResult(commit.Receipt, held, plan, files)
	result.committedResult = commit.Result.RecordId
	return result, err
}

// recovered replays the sealed streams into a fresh observer when the live observation is incomplete. A transport that cannot
// replay, or a replay that still does not verify against the receipt, is a stale ruling.
func (o *fleetObserver) recovered(
	ctx context.Context,
	transport FleetTransport,
	key ft.Key,
	commit ft.Committed,
) (*fleetObserver, error) {
	replay, ok := transport.(resultReplay)
	if !ok {
		return nil, fleet.ErrStaleRuling
	}
	next := observeFleet(gateRun{}, o.attempt, o.limit)
	next.fence = commit.Fence
	if err := replay.ReplayResult(ctx, key, next); err != nil {
		return nil, fmt.Errorf("recover fleet output: %w", err)
	}
	if !next.verified(commit.Receipt) {
		return nil, fleet.ErrStaleRuling
	}
	return next, nil
}

// bindReturn runs the occurrence's reviewed binding on the verified return before any of its evidence is accepted. Ordinary
// work has no binding, so a nil bind accepts the return unchanged.
func bindReturn(
	ctx context.Context,
	bind func(context.Context, ReviewedImported) error,
	commit ft.Committed,
	files map[string][]byte,
) error {
	if bind == nil {
		return nil
	}
	digest, err := ft.ReceiptSHA256(commit.Fence, commit.Receipt)
	if err != nil {
		return errors.Join(ErrReviewedReturn, err)
	}
	imported := ReviewedImported{
		Digest:   digest,
		Fence:    commit.Fence,
		Receipt:  commit.Receipt,
		Result:   commit.Result,
		Readings: commit.Readings,
		Files:    files,
	}
	if err = bind(ctx, imported); err != nil {
		return fmt.Errorf("bind reviewed return: %w", err)
	}
	return nil
}

func verifiedFiles(ctx context.Context, transport FleetTransport, commit ft.Committed) (map[string][]byte, error) {
	files := make(map[string][]byte)
	if len(commit.Receipt.Artifacts) != len(commit.Result.Evidence) {
		return nil, fleet.ErrStaleRuling
	}
	key := ft.Key{RequestID: commit.Fence.RequestId, AttemptID: commit.Fence.AttemptId}
	for i, artifact := range commit.Receipt.Artifacts {
		ref := artifact.GetEvidence()
		if artifact.GetOutput().GetDelivery() != wire.Delivery_DELIVERY_RETURN || ref.GetArtifactId() == "" ||
			ref.SizeBytes < 0 ||
			!proto.Equal(ref, commit.Result.Evidence[i]) ||
			!fleet.ValidSnapshotPath(artifact.Output.Path) {
			return nil, fleet.ErrStaleRuling
		}
		if _, dup := files[artifact.Output.Path]; dup {
			return nil, fleet.ErrStaleRuling
		}
		data, err := readCommittedMember(ctx, transport, key, ref.ArtifactId, ref.SizeBytes, ref.Sha256)
		if errors.Is(err, errCommittedMember) {
			return nil, errors.Join(err, fleet.ErrStaleRuling)
		}
		if err != nil {
			return nil, fmt.Errorf("open fleet evidence: %w", err)
		}
		files[artifact.Output.Path] = data
	}
	return files, nil
}

func (o *fleetObserver) gateResult(
	receipt *wire.Receipt,
	held grants.Grant,
	plan gatePlan,
	files map[string][]byte,
) (gateResult, error) {
	status := receipt.Result
	stdout, stderr := o.streams[wire.Channel_CHANNEL_STDOUT], o.streams[wire.Channel_CHANNEL_STDERR]
	result := gateResult{
		fleetFiles:  files,
		Exit:        -1,
		TimedOut:    receipt.TimedOut,
		Stdout:      string(stdout.tail),
		Stderr:      string(stderr.tail),
		StdoutBytes: stdout.offset,
		StderrBytes: stderr.offset,
		KeyLines:    o.lines.Lines(),
		Members:     held.Members,
		grant:       held.ID,
		placed:      held.Placed,
		started:     plan.started,
		queued:      plan.queued,
		granted:     plan.granted,
		report:      plan.report,
	}
	if status.ExitStatus != nil {
		result.Exit = int(*status.ExitStatus)
	}
	switch status.Outcome {
	case fv.FleetOutcome_FLEET_OUTCOME_SUCCEEDED:
		if result.Exit != 0 || result.TimedOut {
			return gateResult{}, fleet.ErrStaleRuling
		}
	case fv.FleetOutcome_FLEET_OUTCOME_FAILED:
		if result.Exit == 0 {
			return gateResult{}, fleet.ErrStaleRuling
		}
	case fv.FleetOutcome_FLEET_OUTCOME_INTERRUPTED, fv.FleetOutcome_FLEET_OUTCOME_CANCELLED:
		if !result.TimedOut {
			result.Reason = "managed execution stopped"
			result.stopReason = result.Reason
			result.stopChoice = "stop"
			result.outputKept = true
		}
	default:
		return gateResult{}, fleet.ErrStaleRuling
	}
	result.placed.Machine, result.placed.Instance = o.attempt.Machine.MachineId, o.attempt.Machine.Incarnation
	sample := proto.CloneOf(receipt.Readings)
	sample.Dumps = nil
	for _, a := range receipt.Artifacts {
		if a.Output.Dump {
			sample.Dumps = append(sample.Dumps, proto.CloneOf(a.Evidence))
		}
	}
	entry := store.ProcessRun{}
	applyExecution(&entry, sample)
	result.execution, result.Cost = entry.Execution, entry.Cost
	result.fleetOutcome = status.Outcome
	return result, nil
}
