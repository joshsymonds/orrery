package fleettransport

import (
	"context"
	"errors"
	"os"
	"slices"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/protocol"
)

// FixedSelection comes from the current restricted owner lookup, independently
// of the delivered approval. Only one profile and the capability vocabulary
// are needed to reproduce their commitments. No origin checkout is included.
type FixedSelection struct {
	Profile   fleet.Profile    `json:"profile"`
	Catalog   fleet.Catalog    `json:"catalog"`
	Origin    *fv.FleetMachine `json:"origin"`
	Freshness fleet.Freshness  `json:"freshness"`
	SSHHost   string           `json:"sshhost"`
}

// OwnerEvidence is a single-use read from the independent controller service.
// Never retain it across operations or send checkout selectors to the worker.
type OwnerEvidence struct {
	Selection      *FixedSelection
	ApprovalDigest string
	Intent         Intent
	History        fleet.History
	Binding        string
	Pins           []*fv.FleetPins
	// Reviewed is the independently approved permission of a reviewed attempt,
	// and ReviewedRevision its approved source revision. Both are nil or empty
	// for ordinary work.
	Reviewed         *ReviewedPermission
	ReviewedRevision string
	// Proof is the controller's trusted approval projection, present only for
	// a signed spot reply with a current matching approval. Nil leaves ordinary
	// evidence fully usable.
	Proof *ActivityProof
}

// EvidenceSource is bound to one authenticated destination by the installation.
type EvidenceSource func(context.Context, Key) (OwnerEvidence, error)

// OwnerSource runs on the managed controller. Peer must read the authenticated
// service binding, never a name supplied by the requesting worker.
func (c *JournalController) OwnerSource(peer func() (fleet.Authority, bool)) EvidenceSource {
	return c.ownerSource(peer, nil)
}

func (c *JournalController) ownerSource(peer func() (fleet.Authority, bool), spot *spotStream) EvidenceSource {
	return func(ctx context.Context, key Key) (OwnerEvidence, error) {
		if c == nil || !c.configured() || peer == nil || ctx.Err() != nil {
			return OwnerEvidence{}, errWorkerAuthority
		}
		host, ok := peer()
		if !ok || !host.Worker || host.Controller || host.BootID == "" || host.Mapping == "" {
			return OwnerEvidence{}, errWorkerAuthority
		}
		var observed WorkEvent
		out, err := c.boundEvidence(ctx, key, host, spot, &observed)
		current, ok := peer()
		if err != nil || !ok || !sameOwner(host, current) {
			return OwnerEvidence{}, errWorkerAuthority
		}
		c.recordWork(out.Intent, observed)
		return out, nil
	}
}

func (c *JournalController) boundEvidence(
	ctx context.Context,
	key Key,
	host fleet.Authority,
	spot *spotStream,
	observed *WorkEvent,
) (OwnerEvidence, error) {
	in, rev, err := c.cfg.State.Load(ctx, key)
	if err != nil || rev == 0 || !validIntentKey(key, in) ||
		!matchesGrant(in.Grant, in.Plan.Fence) {
		return OwnerEvidence{}, errWorkerAuthority
	}
	access, err := c.cfg.Authority.Current(ctx, in.Grant, in.Route)
	if err != nil || !sameOwner(host, access.Endpoint.Worker) ||
		!boundWorker(access, in.Grant, in.Route, in.Plan.Fence) ||
		!configured(access) ||
		!freshRoute(access, c.cfg.Clock.Now()) {
		return OwnerEvidence{}, errWorkerAuthority
	}
	if !spot.permits(access.Endpoint, in) {
		return OwnerEvidence{}, errWorkerAuthority
	}
	pin, err := (OwnerConnection{access.Endpoint, in.Plan.Fence, in.Grant}).digest()
	if err != nil {
		return OwnerEvidence{}, errWorkerAuthority
	}
	out, err := c.ownerRead(ctx, key, in, rev)
	if err != nil {
		return OwnerEvidence{}, err
	}
	out.Reviewed, out.ReviewedRevision, err = projectReviewed(in, access)
	if err != nil {
		return OwnerEvidence{}, err
	}
	out.ApprovalDigest, err = approvalDigest(ctx, spot, access.Policy, in)
	if err != nil {
		return OwnerEvidence{}, err
	}
	out.Selection = fixedSelection(out, access)
	*observed = WorkEvent{Owner: &access.Endpoint.Observation, Fork: access.Candidate.Profile.Capabilities.Fork}
	out.Binding = pin
	return out, nil
}

func validIntentKey(key Key, in Intent) bool {
	return completeFence(in.Plan.Fence) && ownerKey(in.Plan.Fence) == key
}

func sameOwner(a, b fleet.Authority) bool {
	return a.Name == b.Name && a.Mapping == b.Mapping && a.BootID == b.BootID && proto.Equal(a.Machine, b.Machine) &&
		a.Worker == b.Worker && a.Controller == b.Controller && a.OriginPC == b.OriginPC && a.LaunchedClass == b.LaunchedClass &&
		slices.Equal(a.DeviceIDs, b.DeviceIDs) && slices.Equal(a.Resources, b.Resources)
}

func (c *JournalController) ownerRead(ctx context.Context, key Key, in Intent, rev uint64) (OwnerEvidence, error) {
	// Only the requested output names are needed to reconstruct source policy.
	in.Binding = fleet.Binding{Files: slices.Clone(in.Binding.Files)}
	in.Report = Report{Status: in.Report.Status, Fence: in.Plan.Fence}
	in.Cursor = nil
	out := OwnerEvidence{Intent: in}
	for _, work := range in.Grant.Request.Keys {
		pins, err := c.cfg.Journal.ReadFleetPins(ctx, work)
		if err != nil {
			return OwnerEvidence{}, errWorkerAuthority
		}
		out.Pins = append(out.Pins, pins)
	}
	history, err := c.cfg.Journal.ReadFleetHistory(ctx, key.RequestID)
	if err != nil || history.ValidateLinks() != nil || !proto.Equal(history.Request, in.Grant.Request) {
		return OwnerEvidence{}, errWorkerAuthority
	}
	// A superseded worker must not learn the successor's journal.
	session := exchange{JournalController: c, key: key, Intent: in}
	head, err := session.scan(history.Records)
	if err != nil || !head.owns(in.Grant) {
		return OwnerEvidence{}, errWorkerAuthority
	}
	latest, current, err := c.cfg.State.Load(ctx, key)
	if err != nil || current < rev || current != rev && !sameDecision(in, latest) || ctx.Err() != nil {
		return OwnerEvidence{}, errWorkerAuthority
	}
	out.History = history
	return out, nil
}

// Progress saves can advance the cursor while a worker reads authority.
// Require a stable decision, including both possible receipt dispositions.
func sameDecision(a, b Intent) bool {
	return a.CancelRequested == b.CancelRequested && a.Route == b.Route && proto.Equal(a.Plan.Fence, b.Plan.Fence) &&
		proto.Equal(a.Plan.Manifest, b.Plan.Manifest) && slices.Equal(a.Binding.Files, b.Binding.Files) &&
		sameGrant(a.Grant, b.Grant) &&
		a.Report.Status.GetReceiptSha256() == b.Report.Status.GetReceiptSha256() &&
		(a.Staged == nil && b.Staged == nil || a.Staged != nil && b.Staged != nil && a.Staged.ReceiptSHA256 == b.Staged.ReceiptSHA256)
}

func sameGrant(a, b Grant) bool {
	return proto.Equal(a.Request, b.Request) && proto.Equal(a.Board, b.Board) && proto.Equal(a.Ruling, b.Ruling) &&
		proto.Equal(a.Lease, b.Lease) && proto.Equal(a.Attempt, b.Attempt)
}

// OwnerService exists only after exclusive recovery. Bootstrap and supervisor
// markers live on this destination and share the same private root.
type OwnerService struct {
	session string
	owner   OwnerHandoff
	auth    *DestinationAuthority
	done    <-chan struct{}
	host    fleet.Authority
	pins    fleet.ExecutionPins
	busy    *gateBusy
	// activity is the destination's exclusion owner for this private root. It is
	// nil until the SSH branch wires it, and the service stays closed while nil.
	activity *ActivityOwner
}

// activityExclusion offers the exclusion owner only when one is wired for this
// service's own private root. Nil, or an owner for any other root, is closed.
func (s *OwnerService) activityExclusion() (*ActivityOwner, error) {
	if s == nil || s.activity == nil || s.busy == nil || s.activity.root != s.busy.root {
		return nil, ErrActivityRefused
	}
	return s.activity, nil
}

func copyPins(pins fleet.ExecutionPins) fleet.ExecutionPins {
	return fleet.ExecutionPins{Helper: proto.CloneOf(pins.Helper), Runner: proto.CloneOf(pins.Runner),
		Capabilities: proto.CloneOf(pins.Capabilities), Policy: proto.CloneOf(pins.Policy)}
}

func (s *OwnerService) matchesInstallation(access Access, grant Grant) bool {
	pins := grant.Request.GetPins()
	return sameOwner(s.host, access.Endpoint.Worker) && proto.Equal(s.pins.Capabilities, pins.GetCapabilities()) &&
		proto.Equal(s.pins.Policy, pins.GetPolicy())
}

// StartOwner uses the service lifetime, independent of each session context.
func StartOwner(
	ctx context.Context,
	cfg WorkerConfig,
	host fleet.Authority,
	pins fleet.ExecutionPins,
) (*OwnerService, error) {
	auth, ok := cfg.Authority.(*DestinationAuthority)
	if !ok || auth == nil || !host.Worker || host.Controller || host.Mapping == "" || host.BootID == "" ||
		auth.Evidence == nil {
		return nil, errWorkerAuthority
	}
	local := *auth
	local.Journal = nil
	local.Lookup = nil
	service := &OwnerService{host: host.Snapshot(), pins: copyPins(pins), busy: &gateBusy{root: cfg.PrivateRoot}}
	if cfg.Spot != nil {
		service.session = cfg.Spot.SessionID()
		if service.session == "" || !sameOwner(host, cfg.Spot.Worker) {
			return nil, errWorkerAuthority
		}
	}
	local.Sample = func(ctx context.Context) (WorkerIdentity, error) { return service.measure(ctx, auth) }
	local.service = service
	service.auth = &local
	cfg.Authority = &local
	cfg.Busy = service.busy
	// One runtime serves both the worker and the activity inventory it reads.
	if cfg.Runtime == nil {
		cfg.Runtime = NewRuntime(cfg.Hooks)
	}
	service.wireActivity(cfg)
	lifetime, cancel := context.WithCancel(ctx)
	service.done = lifetime.Done()
	handoff, err := NewOwnerFactory()(lifetime, cfg)
	if err != nil {
		cancel()
		return nil, err
	}
	service.owner = handoff
	if _, err = service.Owner(ctx); err != nil {
		cancel()
		return nil, err
	}
	context.AfterFunc(ctx, cancel)
	return service, nil
}

func (s *OwnerService) measure(ctx context.Context, auth *DestinationAuthority) (WorkerIdentity, error) {
	select {
	case <-s.done:
		return WorkerIdentity{}, errWorkerAuthority
	default:
	}
	if ctx.Err() != nil || auth.Sample == nil {
		return WorkerIdentity{}, errWorkerAuthority
	}
	id, err := auth.Sample(ctx)
	sample := id.Observation
	if err != nil || sample.Host != s.host.Name || sample.BootID != s.host.BootID ||
		sample.Mapping != s.host.Mapping ||
		!proto.Equal(sample.Machine, s.host.Machine) ||
		!proto.Equal(id.Helper, s.pins.Helper) ||
		!proto.Equal(id.Runner, s.pins.Runner) {
		return WorkerIdentity{}, errWorkerAuthority
	}
	return id, nil
}

// Owner measures the live installation again on every read.
func (s *OwnerService) Owner(ctx context.Context) (fleet.OwnerStatus, error) {
	select {
	case <-s.done:
		return fleet.OwnerStatus{}, errWorkerAuthority
	default:
	}
	id, err := identifyWorker(ctx, s.auth)
	if err != nil {
		return fleet.OwnerStatus{}, errWorkerAuthority
	}
	status := fleet.OwnerStatus{
		Authority:      s.host.Snapshot(),
		Installed:      copyPins(s.pins),
		Recovered:      true,
		WorkerProtocol: ProtocolVersion,
		Peer: fleet.Peer{
			Transport: protocol.FleetProtocolVersion,
			Features:  fleet.Active{}.Advertise(),
			Freshness: id.Observation.Freshness,
			AsOf:      id.AsOf,
		},
	}

	if err = s.pins.Check(status, id.AsOf, ProtocolVersion); err != nil {
		return fleet.OwnerStatus{}, errWorkerAuthority
	}
	return status, nil
}

func (s *OwnerService) matchesEndpoint(endpoint Endpoint) bool {
	return endpoint.Local && sameOwner(s.host, endpoint.Worker)
}

func (s *OwnerService) checkBusy(ctx context.Context, fence *wire.Fence, id string) (*wire.Fence, error) {
	digest, err := messageDigest(fence)
	if err != nil || !completeFence(fence) || id != bootstrapID(digest) {
		return nil, errWorkerAuthority
	}
	if _, err = s.Owner(ctx); err != nil {
		return nil, errWorkerAuthority
	}
	a, grant, err := s.auth.current(ctx, ownerInspect(fence))
	if err != nil || !sameOwner(a.Endpoint.Worker, s.host) {
		return nil, errWorkerAuthority
	}
	if a.Policy.BuildInput != "" {
		plan, planErr := PreparationPlan(grant, a.Policy.BuildInput)
		if planErr != nil {
			return nil, errWorkerAuthority
		}
		return plan.Fence, nil
	}
	return fence, nil
}

// Acquire verifies independent custody before even the helper transfer.
func (s *OwnerService) Acquire(ctx context.Context, fence *wire.Fence, id string) error {
	// The private root is initialized exactly as the destination initializes it,
	// so the activity lock is always taken and never skipped for an absent root.
	if err := holder.PrepareDir(s.busy.root); err != nil {
		return errors.Join(ErrActivityRefused, err)
	}
	// The shared custody lasts through the held check and the start of custody,
	// so an exclusion cannot be published between them. A held exclusion in this
	// root admits no competing custody; its exact lease is the only way to end it.
	release, err := shareActivity(s.busy.root)
	if err != nil {
		return err
	}
	defer release()
	prior, err := s.checkBusy(ctx, fence, id)
	if err != nil {
		return err
	}
	if err = s.busy.Acquire(ctx, fence, id); err != nil || proto.Equal(prior, fence) {
		return err
	}
	// The protected production record binds the previous input fence to
	// this grant. Its marker can now retire without a gap in ownership.
	return (SessionBootstrap{Busy: s.busy}).Cleanup(ctx, prior, Endpoint{})
}

// Release retires only the bootstrap marker, never the supervisor's.
func (s *OwnerService) Release(ctx context.Context, fence *wire.Fence, id string) error {
	if _, err := s.checkBusy(ctx, fence, id); err != nil {
		return err
	}
	record, _, err := (ownershipFiles{s.busy.root}).Load(ctx, ownerKey(fence))
	if err != nil || record.Cleanup == nil || !record.Cleanup.BusyReleased || !proto.Equal(record.Plan.Fence, fence) {
		return errWorkerAuthority
	}
	return s.busy.Release(ctx, fence, id)
}

// ConnectOwner hands a verified local session to the recovered owner.
func (s *OwnerService) ConnectOwner(ctx context.Context, b OwnerConnection) (*os.File, error) {
	if !sameOwner(s.host, b.Endpoint.Worker) {
		return nil, errWorkerAuthority
	}
	file, err := s.owner.ConnectOwner(ctx, b)
	if err != nil {
		return nil, errWorkerAuthority
	}
	return file, nil
}

// StageExecution reconstructs the active grant from the journal. A bootstrap
// reservation must already protect delivery. Inspection alone cannot stage.
func (s *OwnerService) StageExecution(ctx context.Context, fence *wire.Fence) (Execution, Access, error) {
	if !completeFence(fence) || !s.busy.bootstrapHeld(fence) {
		return Execution{}, Access{}, errWorkerAuthority
	}
	frame := &wire.Frame{Version: ProtocolVersion, Fence: fence, Operation: &wire.Frame_Launch{Launch: &wire.Launch{}}}
	access, grant, err := s.auth.current(ctx, frame)
	if err != nil || !s.busy.bootstrapHeld(fence) {
		return Execution{}, Access{}, errWorkerAuthority
	}
	return Execution{Grant: grant, Route: access.Candidate.Route}, access, nil
}

func approvalDigest(ctx context.Context, spot *spotStream, policy Policy, in Intent) (string, error) {
	if spot != nil || policy.ApprovalDigest == nil {
		return "", nil
	}
	digest, err := policy.ApprovalDigest(ctx, in.Plan.Fence, in.Route)
	if err != nil || digest == "" {
		return "", errWorkerAuthority
	}
	return digest, nil
}

// WorkEvent is delivered synchronously inside the controller. Its fields
// borrow the checked session values only for the duration of the call.
// Neither this callback nor observation storage is available to the peer.
type WorkEvent struct {
	Plan            Plan
	Attempt         *fv.FleetRecord
	Owner           *fleet.Observation
	Fork            string
	Uploaded        bool
	Pulse           *fv.FleetReadings
	Cursor          *wire.Cursor
	Receipt         *wire.Receipt
	Verified        bool
	Report          []byte
	Result, Release *fv.FleetRecord
	Late            bool
	LateDigest      string
	Cleanup         *wire.CleanupReceipt
	Interrupted     bool
	Collected       bool
}

// WorkObserver routes checked events only to installed exercise occurrences.
type WorkObserver map[string]func(WorkEvent)

func (c *JournalController) recordWork(in Intent, event WorkEvent) {
	record := c.cfg.Work[in.Plan.Fence.GetRequestId()]
	if record != nil {
		event.Plan = in.Plan
		event.Attempt = in.Grant.Attempt
		record(event)
	}
}

// MatchesOutputs compares every output role and bound with the selected
// profile before a fixed owner acknowledges an execution approval.
func MatchesOutputs(in Intent, candidate fleet.Candidate) bool {
	return proto.Equal(
		in.Plan.Manifest.GetOutputs(),
		sourceOutputs(Execution{Binding: in.Binding}, Access{Candidate: candidate}),
	)
}

func fixedSelection(out OwnerEvidence, access Access) *FixedSelection {
	if out.ApprovalDigest == "" || out.Intent.CancelRequested {
		return nil
	}
	candidate := access.Candidate
	origin := candidate.Inventory.Facts.Origin
	return &FixedSelection{
		Profile:   candidate.Profile,
		Catalog:   candidate.Inventory.Known,
		Origin:    origin.Machine,
		Freshness: origin.Freshness,
		SSHHost:   access.Endpoint.SSHHost,
	}
}
