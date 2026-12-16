package fleettransport

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"slices"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
)

// JournalController implements Controller over the injected R1 journal and private custody adapters.
type JournalController struct {
	cfg        ControllerConfig
	completion Completion
}

// NewController executes only already journaled grants. Concurrent sessions
// share no process-local ownership: private revisions fence session updates
// and the R1 sequence fences publication and release, including across restart.
func NewController(config ControllerConfig) *JournalController {
	return &JournalController{cfg: config}
}

var _ Controller = (*JournalController)(nil)

type exchange struct {
	*JournalController
	Intent
	key            Key
	rev            uint64
	link           Link
	dispatchCancel bool
	// reviewed is the approved binding of this execution; nil means ordinary work.
	reviewed *ReviewedBinding
}

// Adapter errors can contain paths, arguments or unredacted diagnostics.
// Never project them onto the control plane.
type controllerError wire.Reason

const (
	errUnsupportedWork  = controllerError(wire.Reason_REASON_UNSUPPORTED)
	errWorkAuthority    = controllerError(wire.Reason_REASON_AUTHORITY)
	errStaleGrant       = controllerError(wire.Reason_REASON_STALE)
	errReturnIntegrity  = controllerError(wire.Reason_REASON_INTEGRITY)
	errUnresolvedEffect = controllerError(wire.Reason_REASON_UNRESOLVED)
)

func (reason controllerError) Error() string { return wire.Reason(reason).String() }

func controllerDenied(err error) (Report, error) {
	reason := errUnresolvedEffect
	if !errors.As(err, &reason) {
		reason = errUnresolvedEffect
	}
	return Report{Reason: wire.Reason(reason), EffectUncertain: true}, reason
}

func (c *JournalController) configured() bool {
	return c.cfg.Clock != nil && c.cfg.Journal != nil && c.cfg.Binder != nil && c.cfg.Authority != nil &&
		c.cfg.Checker != nil &&
		c.cfg.State != nil &&
		c.cfg.Links != nil &&
		c.cfg.Returns != nil
}

// Execute claims the private intent once, before any bootstrap or work.
func (c *JournalController) Execute(ctx context.Context, in Execution) (report Report, err error) {
	if !c.configured() || c.cfg.Builder == nil {
		return controllerDenied(errUnsupportedWork)
	}
	grant := in.Grant
	key := Key{RequestID: grant.Request.GetRequestId(), AttemptID: grant.Attempt.GetRecordId()}
	session := &exchange{
		JournalController: c,
		key:               key,
		Intent:            Intent{Grant: grant, Binding: in.Binding, Route: in.Route},
		reviewed:          in.Reviewed,
	}
	access, err := session.authorize(ctx)
	if err != nil {
		return controllerDenied(err)
	}
	if err = session.predecessors(ctx); err != nil {
		return controllerDenied(err)
	}
	if access.Policy.Cold {
		access, err = session.prepareTools(ctx, access)
		if err != nil {
			return controllerDenied(err)
		}
	}
	plan, blobs, err := c.cfg.Builder.Build(ctx, in, access)
	if blobs == nil {
		return controllerDenied(errWorkAuthority)
	}
	defer func() {
		if closeErr := blobs.Close(); closeErr != nil && err == nil {
			report.Reason, err = wire.Reason_REASON_UNRESOLVED, errUnresolvedEffect
		}
	}()
	if err != nil {
		return controllerDenied(errWorkAuthority)
	}
	if in.Reviewed != nil {
		// The reviewed source and request are served from the approved binding only.
		_, exact, encodeErr := in.Reviewed.Encoded()
		if encodeErr != nil {
			return controllerDenied(errWorkAuthority)
		}
		blobs = reviewedBlobs{Blobs: blobs, exact: exact}
	}
	session.Plan = plan
	if !session.boundPlan(access) {
		return controllerDenied(errReturnIntegrity)
	}
	session.Report = Report{Fence: plan.Fence, Residue: true, EffectUncertain: true}
	if err = session.create(ctx, access); err != nil {
		return controllerDenied(err)
	}
	return session.run(ctx, blobs, in.Observe)
}

func (x *exchange) boundary(ctx context.Context, at Boundary) error {
	if x.cfg.Barrier != nil && x.cfg.Barrier(ctx, x.key, at) != nil {
		return errUnresolvedEffect
	}
	if ctx.Err() != nil {
		return errUnresolvedEffect
	}
	return nil
}

func (x *exchange) authorize(ctx context.Context) (Access, error) {
	head, err := x.history(ctx)
	if err != nil {
		return Access{}, err
	}
	if !head.active(x.Grant) {
		return Access{}, errStaleGrant
	}
	request := x.Grant.Request
	if !supportedRequest(request) {
		return Access{}, errUnsupportedWork
	}
	if x.cfg.Binder.Revalidate(ctx, x.Binding, request) != nil || !x.pinned(ctx) {
		return Access{}, errWorkAuthority
	}
	access, err := x.cfg.Authority.Current(ctx, x.Grant, x.Route)
	if err != nil || !x.eligible(access.Candidate) || x.reviewedAccess(access) != nil {
		return Access{}, errWorkAuthority
	}
	if expiry := x.Grant.Lease.GetLease().Expires; expiry != nil &&
		(!expiry.IsValid() || !x.cfg.Clock.Now().Before(expiry.AsTime())) {
		return Access{}, errStaleGrant
	}
	if x.Plan.Fence != nil && !x.boundPlan(access) {
		return Access{}, errWorkAuthority
	}
	return access, nil
}

func supportedRequest(request *fv.FleetRequest) bool {
	if request == nil || request.Pins == nil {
		return false
	}
	pins := request.Pins
	return pins.GetDeclarationVersion() == fleet.Version &&
		(pins.Source == fv.FleetSource_FLEET_SOURCE_PROJECT || pins.Source == fv.FleetSource_FLEET_SOURCE_INSTALLED) &&
		knownMessage(request.ProtoReflect())
}

func (x *exchange) pinned(ctx context.Context) bool {
	request := x.Grant.Request
	for _, key := range request.Keys {
		pins, err := x.cfg.Journal.ReadFleetPins(ctx, key)
		if err != nil || !proto.Equal(pins, request.Pins) {
			return false
		}
	}
	return len(request.Keys) != 0
}

func (x *exchange) eligible(candidate fleet.Candidate) bool {
	request, lease := x.Grant.Request, x.Grant.Lease.GetLease()
	profile := &candidate.Profile
	if candidate.Route != x.Route || !proto.Equal(candidate.Origin, request.Origin) ||
		!proto.Equal(candidate.Destination, lease.Machine) || !slices.Equal(candidate.DeviceIDs, lease.DeviceIds) ||
		!slices.Equal(profile.Exclusive.Resources, lease.Resources) || profile.Exclusive.Host != lease.ExclusiveHost ||
		!slices.Equal(profile.Argv, request.Argv) || request.OriginOnly != (profile.Locality == fleet.LocalityOrigin) ||
		(request.OriginOnly && !proto.Equal(request.Origin, lease.Machine)) {
		return false
	}
	if !proto.Equal(candidate.Inventory.Policy, request.Pins.Policy) || candidate.Inventory.StoreUnavailable {
		return false
	}
	// The immutable request also includes any higher gate minimum. Never
	// check just the declaration's floor against this worker.
	if floor := request.Minimum; floor != nil {
		profile.Minimum = fleet.Dimensions{CPUCores: floor.CpuCores, RAMBytes: floor.RamBytes,
			GPUCount: floor.GpuCount, VRAMBytes: floor.VramBytes}
	}
	facts := &candidate.Inventory.Facts
	facts.AsOf = x.cfg.Clock.Now()
	// Do not mutate the shared snapshot or filter by holder, device, pool
	// or machine: those can all be shared with a different reservation.
	facts.Leases = slices.DeleteFunc(slices.Clone(facts.Leases), func(record *fv.FleetRecord) bool {
		return proto.Equal(record, x.Grant.Lease)
	})
	return x.cfg.Checker.Check(candidate).Satisfied
}

// boundPlan is the shared gate of the controller and the destination's ordinary
// and preloaded work. Reviewed work passes only with its full binding.
func (x *exchange) boundPlan(access Access) bool {
	return x.reviewedAccess(access) == nil && x.boundFence() && x.boundManifest(access, x.Plan.Manifest)
}

// boundFence requires the plan's fence to be the grant's complete fence over
// exactly this manifest digest.
func (x *exchange) boundFence() bool {
	fence := x.Plan.Fence
	digest, err := ManifestSHA256(x.Plan.Manifest)
	return err == nil && completeFence(fence) && proto.Equal(fence, controllerFence(x.Grant, digest))
}

func (x *exchange) boundManifest(access Access, manifest *wire.Manifest) bool {
	request, lease := x.Grant.Request, x.Grant.Lease.GetLease()
	tool := access.Policy.Tool
	if !proto.Equal(tool.Runner, request.Pins.Runner) || tool.Entry != request.Pins.ToolEntry ||
		tool.LockSHA256 != request.Pins.LockSha256 {
		return false
	}
	return proto.Equal(manifest.Pins, request.Pins) && proto.Equal(manifest.Origin, request.Origin) &&
		manifest.OriginOnly == request.OriginOnly && slices.Equal(manifest.Argv, request.Argv) &&
		slices.Equal(manifest.DeviceIds, lease.DeviceIds) && proto.Equal(manifest.LeaseExpires, lease.Expires) &&
		manifest.Tree == access.Candidate.Profile.Tree && validSHA256(manifest.InstalledTreeSha256) &&
		validSHA256(manifest.Tool.GetClosureSha256()) && manifest.Tool.ClosureSha256 == access.Policy.Tool.ClosureSHA256
}

func controllerFence(grant Grant, digest string) *wire.Fence {
	lease := grant.Lease.GetLease()
	return &wire.Fence{RequestId: grant.Request.GetRequestId(), BoardId: grant.Board.GetRecordId(),
		BoardGeneration: proto.Uint64(grant.Board.GetBoard().GetGeneration()), RulingId: grant.Ruling.GetRecordId(),
		GrantId: lease.GetGrantId(), LeaseId: grant.Lease.GetRecordId(), HolderId: lease.GetHolderId(),
		AttemptId: grant.Attempt.GetRecordId(), Machine: lease.GetMachine(), ManifestSha256: digest}
}

// A cancellation or a reconciliation taking custody while Execute is paused
// fences the old writer. Recheck the journal after any blocking adapter call.
func (x *exchange) beforeWork(ctx context.Context, at Boundary) error {
	if opErr := x.boundary(ctx, at); opErr != nil {
		return opErr
	}
	if _, err := x.authorize(ctx); err != nil {
		return err
	}
	head, err := x.history(ctx)
	if err != nil {
		return err
	}
	if !head.active(x.Grant) {
		return errStaleGrant
	}
	if x.completion != nil && x.completion.CheckWork(ctx, x.Plan.Fence) != nil {
		return errStaleGrant
	}
	if !x.currentRevision(ctx) || x.CancelRequested {
		return errUnresolvedEffect
	}
	return nil
}

func (x *exchange) currentRevision(ctx context.Context) bool {
	intent, rev, err := x.cfg.State.Load(ctx, x.key)
	return err == nil && rev == x.rev && proto.Equal(intent.Plan.Fence, x.Plan.Fence) &&
		intent.CancelRequested == x.CancelRequested
}

func (x *exchange) launch(ctx context.Context, blobs Blobs) error {
	if opErr := x.beforeWork(ctx, BeforeStage); opErr != nil {
		return opErr
	}
	if opErr := x.send(ctx, &wire.Frame{Operation: &wire.Frame_Prepare{Prepare: x.Plan.Manifest}}); opErr != nil {
		return opErr
	}
	frame, err := x.receive(ctx)
	if err != nil {
		return err
	}
	if frame.GetStatus().GetPhase() != wire.Phase_PHASE_STAGING || frame.GetStatus().CancelRequested ||
		frame.GetStatus().ReceiptSha256 != "" {
		return errReturnIntegrity
	}
	x.Report.Status = frame.GetStatus()
	if opErr := x.save(ctx); opErr != nil {
		return opErr
	}
	if sendErr := x.transfer(ctx, blobs); sendErr != nil {
		return sendErr
	}
	x.recordWork(x.Intent, WorkEvent{Uploaded: true})
	if opErr := x.beforeWork(ctx, BeforeLaunch); opErr != nil {
		return opErr
	}
	return x.send(ctx, &wire.Frame{Operation: &wire.Frame_Launch{Launch: &wire.Launch{}}})
}

func (x *exchange) transfer(ctx context.Context, blobs Blobs) error {
	seen := make(map[string]int64)
	for _, blob := range controllerUploads(x.Plan.Manifest) {
		if !validSHA256(blob.GetSha256()) || blob.SizeBytes < 0 {
			return errReturnIntegrity
		}
		if size, ok := seen[blob.Sha256]; ok && size == blob.SizeBytes {
			continue
		} else if ok {
			return errReturnIntegrity
		}
		seen[blob.Sha256] = blob.SizeBytes
		if opErr := x.upload(ctx, blobs, blob); opErr != nil {
			return opErr
		}
	}
	return nil
}

func controllerUploads(manifest *wire.Manifest) []*wire.Blob {
	var set []*wire.Blob
	for _, files := range [][]*wire.File{manifest.Code, manifest.Comparison.GetBaseFiles(), manifest.PortableInputs} {
		for _, file := range files {
			set = append(set, file.GetContent())
		}
	}
	for _, object := range manifest.Comparison.GetObjects() {
		set = append(set, object.GetContent())
	}
	for _, edit := range manifest.Edits {
		if write := edit.GetWrite(); write != nil {
			set = append(set, write.Content)
		}
	}
	if reviewed := manifest.GetReviewed(); reviewed != nil {
		set = append(set, reviewed.GetSource(), reviewed.GetRequest())
	}
	return set
}

func (x *exchange) upload(ctx context.Context, blobs Blobs, blob *wire.Blob) (err error) {
	hash := sha256.New()
	if blob.SizeBytes == 0 {
		if hex.EncodeToString(hash.Sum(nil)) != blob.Sha256 {
			return errReturnIntegrity
		}
		return nil
	}
	reader, err := blobs.Open(ctx, blob.Sha256)
	if err != nil {
		return errReturnIntegrity
	}
	defer func() {
		if reader.Close() != nil && err == nil {
			err = errUnresolvedEffect
		}
	}()
	const uploadChunk = MaxFrameBytes / 2
	for offset := int64(0); offset < blob.SizeBytes; {
		data := make([]byte, min(blob.SizeBytes-offset, uploadChunk))
		if _, err = io.ReadFull(reader, data); err != nil {
			return errReturnIntegrity
		}
		hash.Write(data)
		chunk := &wire.Chunk{Sha256: blob.Sha256, Offset: offset, Data: data}
		if opErr := x.send(ctx, &wire.Frame{Operation: &wire.Frame_Upload{Upload: chunk}}); opErr != nil {
			return opErr
		}
		offset += int64(len(data))
	}
	var extra [1]byte
	if count, end := reader.Read(
		extra[:],
	); count != 0 || !errors.Is(end, io.EOF) ||
		hex.EncodeToString(hash.Sum(nil)) != blob.Sha256 {
		return errReturnIntegrity
	}
	return nil
}
