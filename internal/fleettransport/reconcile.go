package fleettransport

import (
	"context"
	"errors"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
)

func (c *JournalController) load(ctx context.Context, key Key) (*exchange, error) {
	if !c.configured() {
		return nil, errUnsupportedWork
	}
	intent, rev, err := c.cfg.State.Load(ctx, key)
	if err != nil || rev == 0 {
		return nil, errUnresolvedEffect
	}
	fence := intent.Plan.Fence
	digest, err := ManifestSHA256(intent.Plan.Manifest)
	if err != nil || !completeFence(fence) || fence.RequestId != key.RequestID || fence.AttemptId != key.AttemptID ||
		!proto.Equal(fence, controllerFence(intent.Grant, digest)) || !proto.Equal(fence, intent.Report.Fence) ||
		!proto.Equal(intent.Plan.Manifest.Pins, intent.Grant.Request.GetPins()) {
		return nil, errReturnIntegrity
	}
	return &exchange{JournalController: c, Intent: intent, rev: rev, key: key}, nil
}

func (x *exchange) save(ctx context.Context) error {
	rev, err := x.cfg.State.Save(ctx, x.key, x.rev, x.Intent)
	if err != nil {
		return errUnresolvedEffect
	}
	x.rev = rev
	return nil
}

// Cancel records a durable cancellation request and reconciles the exit race.
func (c *JournalController) Cancel(ctx context.Context, key Key) (Report, error) {
	return c.cancel(ctx, key, nil)
}

// CancelClaim carries the winning stop or shed claim across the private
// transport boundary. A plain Cancel competes for its own claim instead.
func (c *JournalController) CancelClaim(ctx context.Context, claim fleet.AttemptClaim) (Report, error) {
	key := Key{RequestID: claim.Attempt.RequestID, AttemptID: claim.Attempt.AttemptID}
	if c.completion == nil {
		return controllerDenied(errWorkAuthority)
	}
	return c.cancel(ctx, key, &claim)
}

func (c *JournalController) cancel(ctx context.Context, key Key, claim *fleet.AttemptClaim) (Report, error) {
	// Persist intent even if no link can be opened. A CAS miss isn't
	// permission to overwrite concurrent progress or a terminal receipt.
	var previous uint64
	for {
		session, err := c.load(ctx, key)
		if err != nil {
			return controllerDenied(err)
		}
		if session.CancelRequested || !session.Report.Residue || (c.completion != nil && session.Staged != nil) {
			return session.run(ctx, nil, nil)
		}
		if session.rev == previous {
			return controllerDenied(errUnresolvedEffect)
		}
		if c.completion != nil && previous == 0 && c.completion.CheckCancel(ctx, session.Plan.Fence, claim) != nil {
			return controllerDenied(errStaleGrant)
		}
		previous = session.rev
		session.CancelRequested = true
		if session.save(ctx) == nil {
			session.dispatchCancel = true
			return session.run(ctx, nil, nil)
		}
	}
}

// Reconcile resumes custody without issuing a new launch.
func (c *JournalController) Reconcile(ctx context.Context, key Key, observe Observer) (Report, error) {
	session, err := c.load(ctx, key)
	if err != nil {
		return controllerDenied(err)
	}
	return session.run(ctx, nil, observe)
}

// Only the creating Execute has upload handles. No resumed session can
// prepare a workspace or launch, even after losing the very first reply.
func (x *exchange) run(ctx context.Context, blobs Blobs, observe Observer) (Report, error) {
	head, err := x.refresh(ctx)
	if err != nil {
		return controllerDenied(err)
	}
	if !x.Report.Residue {
		if !x.cleared() {
			return controllerDenied(errReturnIntegrity)
		}
		return x.observed(ctx, nil)
	}
	// A preparation has no worker session to inspect or recreate.
	if x.Plan.Manifest.Tool == nil {
		if !x.destroyed(ctx) {
			return x.Report, errUnresolvedEffect
		}
		if err = x.save(ctx); err != nil {
			return controllerDenied(err)
		}
		return x.observed(ctx, nil)
	}
	if err = x.recoverStage(ctx, head); err != nil {
		return controllerDenied(err)
	}
	x.Report.Reason = wire.Reason_REASON_UNSPECIFIED
	err = x.recoverContact(ctx, blobs, observe, head)
	if err != nil && blobs == nil && (x.Report.LinkLost || errors.Is(err, errWorkAuthority)) && x.destroyed(ctx) {
		err = nil
	}
	if err != nil {
		failure, safe := controllerDenied(err)
		x.Report.Reason = failure.Reason
		err = safe
	}
	if saveErr := x.save(ctx); saveErr != nil {
		// A concurrent session may have cancelled or already finished.
		// Do not report our unpersisted cleanup as authoritative.
		return controllerDenied(saveErr)
	}
	return x.observed(ctx, err)
}

func (x *exchange) recoverStage(ctx context.Context, head journalHead) error {
	// A sealed receipt survives a lost commit and even a lost destination.
	// Publish it before reconnecting. No subscription or second exit needed.
	if x.completion != nil && x.Staged != nil && head.active(x.Grant) {
		if !x.validStage(x.Staged.Receipt) {
			return errReturnIntegrity
		}
		return x.publish(ctx)
	}
	return nil
}

func (x *exchange) observed(ctx context.Context, err error) (Report, error) {
	if err != nil && x.Report.Residue {
		x.recordWork(x.Intent, WorkEvent{Interrupted: true, Collected: x.Report.Collection != nil})
	}
	if x.completion != nil && x.completion.ObserveFleet(ctx, x.Report) != nil {
		return x.Report, errors.Join(err, errUnresolvedEffect)
	}
	return x.Report, err
}

func (x *exchange) recoverContact(ctx context.Context, blobs Blobs, observe Observer, head journalHead) error {
	var err error
	if x.Report.Cleanup == nil {
		err = x.contact(ctx, blobs, observe, head)
		if x.link != nil && x.link.Close() != nil && err == nil {
			err = x.disconnected()
		}
	}
	if err == nil && x.Report.Cleanup != nil {
		err = x.finishBootstrap(ctx)
	}
	return err
}

func (x *exchange) contact(ctx context.Context, blobs Blobs, observe Observer, head journalHead) error {
	if blobs != nil {
		if err := x.beforeWork(ctx, BeforeConnect); err != nil {
			if x.cfg.Stage != nil {
				return err
			}
			x.Report.Residue, x.Report.EffectUncertain = false, false
			x.Report.Status = &wire.Status{Phase: wire.Phase_PHASE_NOT_STARTED}
			return err
		}
	} else if opErr := x.boundary(ctx, BeforeConnect); opErr != nil {
		return opErr
	}
	// Reattachment and cleanup require fresh endpoint authority (also
	// checked by Linker), NOT a new grant on the replacement machine.
	access, err := x.cfg.Authority.Current(ctx, x.Grant, x.Route)
	if err != nil || !proto.Equal(access.Candidate.Destination, x.Plan.Fence.Machine) ||
		!proto.Equal(access.Candidate.Origin, x.Grant.Request.Origin) || access.Candidate.Route != x.Route {
		return errWorkAuthority
	}
	// A paused session must not reinstall a bootstrap after another
	// session has already recorded disposal or cancellation.
	if blobs != nil && x.completion != nil && x.completion.CheckWork(ctx, x.Plan.Fence) != nil {
		return errStaleGrant
	}
	if !x.currentRevision(ctx) {
		return errUnresolvedEffect
	}
	x.link, err = x.cfg.Links.Connect(ctx, x.Grant, x.Route, x.Plan)
	if err != nil {
		return x.disconnected()
	}
	x.Report.LinkLost = false
	return x.drive(ctx, blobs, observe, head)
}

func (x *exchange) drive(ctx context.Context, blobs Blobs, observe Observer, head journalHead) error {
	if x.Report.Collection != nil {
		return x.cleanup(ctx)
	}
	if x.Report.ResultID != "" {
		return x.acknowledge(ctx, x.Staged.ReceiptSHA256, false)
	}
	if !head.active(x.Grant) && x.Report.Status.GetPhase() == wire.Phase_PHASE_AWAITING_ACK &&
		validSHA256(x.Report.Status.ReceiptSha256) {
		return x.acknowledge(ctx, x.Report.Status.ReceiptSha256, true)
	}
	if blobs != nil {
		if err := x.launch(ctx, blobs); err != nil {
			return err
		}
	} else if opErr := x.inspect(ctx, head); opErr != nil {
		return opErr
	}
	return x.follow(ctx, observe, head.active(x.Grant), blobs == nil)
}

func (x *exchange) inspect(ctx context.Context, head journalHead) error {
	query := &wire.Frame{Operation: &wire.Frame_Inspect{Inspect: &wire.Inspect{}}}
	if x.dispatchCancel && x.completion != nil {
		live, err := x.history(ctx)
		if err != nil || !live.active(x.Grant) || !x.currentRevision(ctx) {
			return errUnresolvedEffect
		}
	}
	if x.dispatchCancel || (x.completion == nil && (x.CancelRequested || !head.active(x.Grant))) {
		query.Operation = &wire.Frame_Cancel{Cancel: &wire.Cancel{}}
	}
	return x.send(ctx, query)
}

func (x *exchange) disconnected() error {
	x.Report.LinkLost = true
	return errUnresolvedEffect
}

func (x *exchange) send(ctx context.Context, frame *wire.Frame) error {
	frame.Version, frame.Fence = ProtocolVersion, x.Plan.Fence
	if checkFrame(frame) != nil || proto.Size(frame) > MaxFrameBytes {
		return errReturnIntegrity
	}
	if x.link.Send(ctx, frame) != nil {
		return x.disconnected()
	}
	return nil
}

func (x *exchange) receive(ctx context.Context) (*wire.Frame, error) {
	frame, err := x.link.Receive(ctx)
	if err != nil {
		if errors.Is(err, ErrFrame) || errors.Is(err, ErrLength) || errors.Is(err, ErrVersion) {
			return nil, errReturnIntegrity
		}
		return nil, x.disconnected()
	}
	if checkFrame(frame) != nil || !proto.Equal(frame.Fence, x.Plan.Fence) || proto.Size(frame) > MaxFrameBytes {
		return nil, errReturnIntegrity
	}
	if denied := frame.GetRefused(); denied != nil {
		if denied.Reason == wire.Reason_REASON_UNSPECIFIED {
			return nil, errReturnIntegrity
		}
		return nil, controllerError(denied.Reason)
	}
	return frame, nil
}

func (x *exchange) follow(ctx context.Context, observe Observer, active, reconnect bool) (err error) {
	var sink Import
	if active && x.Staged == nil {
		access, checkErr := x.authorize(ctx)
		if checkErr != nil {
			return checkErr
		}
		sink, err = x.cfg.Returns.Begin(ctx, x.Plan, access.Policy, observe)
		if err != nil {
			return errReturnIntegrity
		}
		defer func() {
			if sink.Close() != nil && err == nil {
				err = errUnresolvedEffect
			}
		}()
	}
	return x.stream(ctx, sink, reconnect)
}

func (x *exchange) stream(ctx context.Context, sink Import, reconnect bool) error {
	for {
		frame, readErr := x.receive(ctx)
		if readErr != nil {
			return readErr
		}
		switch {
		case frame.GetReceipt() != nil:
			return x.collect(ctx, frame.GetReceipt(), sink)
		case frame.GetStatus() != nil:
			status := frame.GetStatus()
			if end, statusErr := x.status(ctx, status, sink, reconnect); end || statusErr != nil {
				return statusErr
			}
			reconnect = false
		case frame.GetProgress() != nil && sink != nil:
			if sink.Progress(ctx, frame.Fence, frame.GetProgress()) != nil {
				return errReturnIntegrity
			}
			x.Cursor = sink.Cursor()
		case frame.GetPulse() != nil && sink != nil:
			if sink.Pulse(ctx, frame.Fence, frame.GetPulse()) != nil {
				return errReturnIntegrity
			}
			x.recordWork(
				x.Intent,
				WorkEvent{Pulse: frame.GetPulse(), Cursor: sink.Cursor()},
			)
		default:
			return errReturnIntegrity
		}
	}
}

func (x *exchange) status(ctx context.Context, status *wire.Status, sink Import, reconnect bool) (bool, error) {
	if status.ReceiptSha256 != "" && !validSHA256(status.ReceiptSha256) {
		return true, errReturnIntegrity
	}
	// A status advertisement alone is not a validated receipt or an
	// authorization to repeat a discard after restart.
	if status.Phase != wire.Phase_PHASE_AWAITING_ACK {
		x.Report.Status = status
	}
	switch status.Phase {
	case wire.Phase_PHASE_UNKNOWN:
		return true, errUnresolvedEffect
	case wire.Phase_PHASE_NOT_STARTED:
		if x.Staged != nil || status.ReceiptSha256 != "" {
			return true, errReturnIntegrity
		}
		x.Report.EffectUncertain = false
		return true, x.cleanup(ctx)
	case wire.Phase_PHASE_STAGING:
		// No launch retry. Warden can request cancellation of staging.
		return true, errUnresolvedEffect
	case wire.Phase_PHASE_RUNNING, wire.Phase_PHASE_PROVISIONING, wire.Phase_PHASE_COLLECTING:
		if saveErr := x.save(ctx); saveErr != nil {
			return true, saveErr
		}
		if reconnect && sink != nil {
			return false, x.resume(ctx, sink)
		}
	case wire.Phase_PHASE_AWAITING_ACK:
		return true, x.awaitReceipt(ctx, status, sink)
	case wire.Phase_PHASE_COLLECTED, wire.Phase_PHASE_CLEANING, wire.Phase_PHASE_CLEANED:
		return false, nil
	default:
		return true, errReturnIntegrity
	}
	return false, nil
}

func (x *exchange) resume(ctx context.Context, sink Import) error {
	cursor := sink.Cursor()
	if cursor == nil {
		cursor = &wire.Cursor{}
	}
	return x.send(ctx, &wire.Frame{Operation: &wire.Frame_Resume{Resume: cursor}})
}

func (x *exchange) collect(ctx context.Context, receipt *wire.Receipt, sink Import) error {
	digest, err := ReceiptSHA256(x.Plan.Fence, receipt)
	announced := x.Report.Status.GetReceiptSha256()
	if err != nil || !x.scoped(receipt) || (announced != "" && digest != announced) {
		return errReturnIntegrity
	}
	if opErr := x.boundary(ctx, BeforeCollect); opErr != nil {
		return opErr
	}
	head, err := x.refresh(ctx)
	if err != nil {
		return err
	}
	if head.committed.Result != nil {
		if !x.validStage(receipt) {
			return errReturnIntegrity
		}
		return x.acknowledge(ctx, digest, false)
	}
	if !head.active(x.Grant) {
		x.recordWork(x.Intent, WorkEvent{Receipt: receipt, Late: true})
		// Only permanent journal displacement permits disposal, never a
		// deadline, expiry, validation failure or failed append.
		return x.acknowledge(ctx, digest, true)
	}
	x.recordWork(x.Intent, WorkEvent{Receipt: receipt})
	return x.importReceipt(ctx, receipt, digest, sink)
}

func (x *exchange) importReceipt(ctx context.Context, receipt *wire.Receipt, digest string, sink Import) error {
	if _, err := x.authorize(ctx); err != nil {
		return err
	}
	if x.Staged == nil {
		if err := x.stage(ctx, receipt, digest, sink); err != nil {
			return err
		}
	}
	if !x.validStage(receipt) {
		return errReturnIntegrity
	}
	if opErr := x.save(ctx); opErr != nil {
		return opErr
	}
	if err := x.publish(ctx); err != nil {
		return err
	}
	return x.acknowledge(ctx, digest, false)
}

func (x *exchange) stage(ctx context.Context, receipt *wire.Receipt, digest string, sink Import) error {
	if sink == nil {
		return errReturnIntegrity
	}
	if err := x.catchUp(ctx, receipt, sink); err != nil {
		return err
	}
	if sink.Accept(ctx, receipt) != nil {
		return errReturnIntegrity
	}
	seen := make(map[string]bool)
	for _, artifact := range receipt.Artifacts {
		if artifact.GetOutput().GetDelivery() != wire.Delivery_DELIVERY_RETURN {
			continue
		}
		if !validJournalEvidence(artifact.Evidence) {
			return errReturnIntegrity
		}
		if !seen[artifact.Evidence.Sha256] {
			if err := x.download(ctx, digest, artifact.Evidence, sink); err != nil {
				return err
			}
			seen[artifact.Evidence.Sha256] = true
		}
	}
	sealed, err := sink.Seal(ctx)
	if err != nil {
		return errReturnIntegrity
	}
	x.Staged = &sealed
	if !x.validStage(receipt) {
		x.Staged = nil
		return errReturnIntegrity
	}
	if x.cfg.Work[x.key.RequestID] == nil {
		return nil
	}
	return x.recordStage(sink, receipt)
}

func (x *exchange) recordStage(sink Import, receipt *wire.Receipt) error {
	event := WorkEvent{Receipt: receipt, Verified: true}
	if receiver, ok := sink.(*receiving); ok {
		report := x.Plan.Manifest.Gate.GetReport()
		for _, artifact := range receipt.Artifacts {
			if report == "" || artifact.Output.Path != report || artifact.Output.Dump {
				continue
			}
			data, err := receiver.verified(artifact.Evidence, receipt)
			if err != nil {
				return errReturnIntegrity
			}
			event.Report = data
		}
	}
	x.recordWork(x.Intent, event)
	return nil
}

func (x *exchange) download(ctx context.Context, digest string, evidence *fv.FleetEvidence, sink Import) error {
	if evidence.SizeBytes == 0 {
		return nil
	}
	collect := &wire.Collect{ReceiptSha256: digest, Sha256: evidence.Sha256}
	if opErr := x.send(ctx, &wire.Frame{Operation: &wire.Frame_Collect{Collect: collect}}); opErr != nil {
		return opErr
	}
	for offset := int64(0); offset < evidence.SizeBytes; {
		frame, err := x.receive(ctx)
		if err != nil {
			return err
		}
		chunk := frame.GetDownload()
		if chunk.GetSha256() != evidence.Sha256 || chunk.Offset != offset || len(chunk.Data) == 0 ||
			int64(len(chunk.Data)) > evidence.SizeBytes-offset || sink.WriteChunk(ctx, chunk) != nil {
			return errReturnIntegrity
		}
		offset += int64(len(chunk.Data))
	}
	return nil
}

// Inspect may deliver the sealed receipt before any stream replay. Request
// only missing redacted bytes, starting at the importer's durable cursor.
func (x *exchange) catchUp(ctx context.Context, receipt *wire.Receipt, sink Import) error {
	end := &wire.Cursor{
		StdoutOffset:     receipt.Stdout.GetSizeBytes(),
		StderrOffset:     receipt.Stderr.GetSizeBytes(),
		DiagnosticOffset: receipt.Diagnostic.GetSizeBytes(),
	}
	cursor := receivedCursor(sink)
	if proto.Equal(cursor, end) {
		return nil
	}
	if opErr := x.send(ctx, &wire.Frame{Operation: &wire.Frame_Resume{Resume: cursor}}); opErr != nil {
		return opErr
	}
	for !proto.Equal(cursor, end) {
		frame, err := x.receive(ctx)
		if err != nil {
			return err
		}
		if frame.GetProgress() == nil || sink.Progress(ctx, frame.Fence, frame.GetProgress()) != nil {
			return errReturnIntegrity
		}
		cursor = receivedCursor(sink)
		if cursor.StdoutOffset > end.StdoutOffset || cursor.StderrOffset > end.StderrOffset ||
			cursor.DiagnosticOffset > end.DiagnosticOffset {
			return errReturnIntegrity
		}
		x.Cursor = sink.Cursor()
	}
	return nil
}

func (x *exchange) awaitReceipt(ctx context.Context, status *wire.Status, sink Import) error {
	frame, err := x.receive(ctx)
	if err != nil {
		return err
	}
	digest, err := ReceiptSHA256(x.Plan.Fence, frame.GetReceipt())
	if err != nil || (status.ReceiptSha256 != "" && digest != status.ReceiptSha256) {
		return errReturnIntegrity
	}
	return x.collect(ctx, frame.GetReceipt(), sink)
}
