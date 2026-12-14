package fleettransport

import (
	"context"
	"errors"
	"io"
	"strings"

	"google.golang.org/protobuf/proto"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
)

// WorkerStdio serves private framed requests, not a network listener.
type WorkerStdio struct {
	auth       WorkerAuthority
	supervisor Supervisor
	fence      *wire.Fence
}

// NewStdio binds a single authenticated connection to a longer-lived local
// supervisor. Neither the reader, writer nor their cancellation owns a job.
func NewStdio(auth WorkerAuthority, supervisor Supervisor) *WorkerStdio {
	return &WorkerStdio{auth: auth, supervisor: supervisor}
}

var errWorkerAuthority = errors.New("worker authority unavailable")
var errResidue = errors.New("attempt ownership unresolved")

func identifyWorker(ctx context.Context, auth WorkerAuthority) (WorkerIdentity, error) {
	if auth == nil {
		return WorkerIdentity{}, errWorkerAuthority
	}
	id, err := auth.Identify(ctx)
	fresh := id.Observation.Freshness
	if err != nil || !fresh.Authenticated || fresh.ObservedAt.IsZero() || id.AsOf.Before(fresh.ObservedAt) ||
		!id.AsOf.Before(fresh.ValidUntil) ||
		!completeReady(workerReady(id, []byte{1})) {
		return WorkerIdentity{}, errWorkerAuthority
	}
	return id, nil
}

func workerReady(id WorkerIdentity, challenge []byte) *wire.Ready {
	return &wire.Ready{Challenge: challenge, Machine: id.Observation.Machine, Helper: id.Helper, Runner: id.Runner}
}

// Serve authenticates a session and recovers local ownership before accepting requests.
func (w *WorkerStdio) Serve(ctx context.Context, src io.Reader, dst io.Writer) error {
	hello, err := ReadFrame(src)
	if err != nil || hello.GetHello() == nil || w.supervisor == nil {
		return ErrFrame
	}
	id, err := identifyWorker(ctx, w.auth)
	if err != nil {
		return err
	}
	if opErr := w.supervisor.Recover(ctx); opErr != nil {
		return errResidue
	}
	ready := workerReady(id, hello.GetHello().Challenge)
	if opErr := WriteFrame(
		dst,
		&wire.Frame{Version: ProtocolVersion, Operation: &wire.Frame_Ready{Ready: ready}},
	); opErr != nil {
		return opErr
	}
	return w.serveRequests(ctx, src, dst, ready)
}

func (w *WorkerStdio) serveRequests(ctx context.Context, src io.Reader, dst io.Writer, ready *wire.Ready) error {
	bound := w.fence
	for {
		frame, readErr := ReadFrame(src)
		if errors.Is(readErr, io.EOF) {
			return nil
		}
		if readErr != nil {
			return readErr
		}
		if bound == nil {
			bound = frame.Fence
		}
		if !workerRequest(frame) || !proto.Equal(bound, frame.Fence) ||
			!proto.Equal(ready.Machine, bound.GetMachine()) {
			return ErrFrame
		}
		current, idErr := identifyWorker(ctx, w.auth)
		if idErr != nil || !proto.Equal(ready, workerReady(current, ready.Challenge)) {
			return errWorkerAuthority
		}
		if _, err := w.auth.Authorize(ctx, frame); err != nil {
			return errWorkerAuthority
		}
		if err := w.supervisor.Handle(ctx, frame, func(reply *wire.Frame) error {
			if !proto.Equal(bound, reply.GetFence()) {
				return ErrFrame
			}
			return WriteFrame(dst, reply)
		}); err != nil {
			return errResidue
		}
	}
}

func workerRequest(request *wire.Frame) bool {
	return request.GetPrepare() != nil || request.GetUpload() != nil || request.GetLaunch() != nil ||
		request.GetInspect() != nil ||
		request.GetResume() != nil ||
		request.GetCancel() != nil ||
		request.GetCollect() != nil ||
		request.GetAcknowledge() != nil ||
		request.GetCleanup() != nil
}

type workerReply struct {
	fence *wire.Fence
	send  func(*wire.Frame) error
}

func (reply workerReply) emit(request *wire.Frame) error {
	request.Version = ProtocolVersion
	request.Fence = reply.fence
	return reply.send(proto.CloneOf(request))
}

func (reply workerReply) refuse(reason wire.Reason) error {
	return reply.emit(&wire.Frame{Operation: &wire.Frame_Refused{Refused: &wire.Refusal{Reason: reason}}})
}

func (reply workerReply) status(status *wire.Status) error {
	return reply.emit(&wire.Frame{Operation: &wire.Frame_Status{Status: status}})
}

func (reply workerReply) inspect(recorded Ownership) error {
	if err := reply.status(recorded.Status); err != nil {
		return err
	}
	switch {
	case recorded.Status.Phase == wire.Phase_PHASE_UNKNOWN:
		return nil
	case recorded.Cleanup != nil:
		return reply.cleaned(recorded.Cleanup)
	case recorded.Collection != nil:
		return reply.collected(recorded.Collection)
	case recorded.Receipt != nil:
		return reply.emit(&wire.Frame{Operation: &wire.Frame_Receipt{Receipt: recorded.Receipt}})
	default:
		return nil
	}
}

func (reply workerReply) cleaned(cleanup *wire.CleanupReceipt) error {
	return reply.emit(&wire.Frame{Operation: &wire.Frame_Cleaned{Cleaned: cleanup}})
}
func (reply workerReply) collected(ack *wire.CollectionAck) error {
	return reply.emit(&wire.Frame{Operation: &wire.Frame_Collected{Collected: ack}})
}

func (reply workerReply) Progress(_ context.Context, fence *wire.Fence, p *wire.Progress) error {
	if !proto.Equal(fence, reply.fence) || p == nil || p.Offset < 0 || p.Channel == wire.Channel_CHANNEL_UNSPECIFIED {
		return ErrFrame
	}
	return reply.emit(&wire.Frame{Operation: &wire.Frame_Progress{Progress: p}})
}
func (reply workerReply) Pulse(_ context.Context, fence *wire.Fence, p *fleetv1.FleetReadings) error {
	if !proto.Equal(fence, reply.fence) || p.GetAttemptId() != reply.fence.AttemptId ||
		!proto.Equal(p.GetMachine(), reply.fence.Machine) {
		return ErrFrame
	}
	return reply.emit(&wire.Frame{Operation: &wire.Frame_Pulse{Pulse: p}})
}

func validDisposition(ack *wire.CollectionAck, recorded Ownership) bool {
	return recorded.Receipt != nil && ack.ReceiptSha256 == recorded.Status.ReceiptSha256 &&
		(ack.GetDiscard() != nil || strings.TrimSpace(ack.GetCommittedResultId()) != "")
}

// A reader pins the spool but does not hold the effect lock while writing to
// a link. An interrupted download cannot stall process exit or cancellation.
func (a *ownedAttempt) stream(ctx context.Context, request *wire.Frame, reply workerReply) error {
	spool := a.spool
	recorded := a.owner
	if !a.matches() || spool == nil || recorded.Collection != nil || recorded.Cleanup != nil ||
		recorded.Status.Phase == wire.Phase_PHASE_UNKNOWN {
		a.mu.Unlock()
		return reply.refuse(wire.Reason_REASON_UNRESOLVED)
	}
	a.readers++
	a.mu.Unlock()
	defer func() { a.mu.Lock(); a.readers--; a.mu.Unlock() }()
	if cursor := request.GetResume(); cursor != nil {
		if cursor.StdoutOffset < 0 || cursor.StderrOffset < 0 || cursor.DiagnosticOffset < 0 {
			return reply.refuse(wire.Reason_REASON_INTEGRITY)
		}
		if err := spool.Replay(ctx, cursor, reply); err != nil {
			return errResidue
		}
		return reply.status(recorded.Status)
	}
	return reply.download(ctx, spool, recorded, request.GetCollect())
}

func (reply workerReply) download(ctx context.Context, spool Spool, recorded Ownership, collect *wire.Collect) error {
	if recorded.Receipt == nil || collect.ReceiptSha256 != recorded.Status.ReceiptSha256 ||
		!validSHA256(collect.Sha256) ||
		collect.Offset < 0 {
		return reply.refuse(wire.Reason_REASON_INTEGRITY)
	}
	offset := collect.Offset
	if err := spool.Collect(ctx, collect, func(chunk *wire.Chunk) error {
		if chunk.GetSha256() != collect.Sha256 || chunk.Offset != offset || len(chunk.Data) == 0 {
			return ErrFrame
		}
		offset += int64(len(chunk.Data))
		return reply.emit(&wire.Frame{Operation: &wire.Frame_Download{Download: chunk}})
	}); err != nil {
		return errResidue
	}
	return nil
}
