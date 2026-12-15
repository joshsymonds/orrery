package fleetinstall

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetinventory"
	"github.com/joshsymonds/orrery/internal/fleettransport"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
)

// AcceptedRelease pins the runtime and controller policy. Only the installation
// service publishes AcceptedRelease and ServicePolicy (controller), or
// RuntimeRelease and WorkerRecord (worker). RuntimeReader and the local
// protected record readers still verify the installed output and policy pins.
// None of these records is an exchange payload.
type AcceptedRelease struct {
	Runtime      RuntimeRelease
	PolicySHA256 string
}

// DeployedSite pairs endpoint measurements with private restrictions.
type DeployedSite struct {
	Endpoint    fleetinventory.Endpoint
	Local       LocalPolicy
	Measurement Deployment
}

// ServicePolicy is the controller installation record.
type ServicePolicy struct {
	PolicyDeployment
	Controller fleet.Authority
	Journal    ServiceIdentity
	Sites      []DeployedSite
	Paths      []fleetinventory.Path
}

// Occurrence and ApprovedOccurrence belong to the authenticated job
// producer at durable submission. The later grant owner alone joins a fence.
type Occurrence struct {
	Checkout fleet.Checkout
	Edits    []fleet.Edit
	Minimum  fleet.Dimensions
	Files    []string
	Source   fleettransport.SourceInputs
	Limits   Limits
}

// ApprovedOccurrence retains the protected work record shape.
type ApprovedOccurrence struct {
	RequestSHA256, PolicySHA256 string
	Occurrence
	Builder string
	Fence   *wire.Fence
	Route   fleet.Route
}

// WorkerRecord is the fixed installation record.
type WorkerRecord struct {
	Local      *LocalPolicy          `json:"local,omitempty"`
	Commitment *DeploymentCommitment `json:"commitment,omitempty"`
	Binding    FixedBinding
	Deployment Deployment
	Policy     PolicyDeployment
}

// RequestSHA256 is the work record key shared by publisher and reader.
func RequestSHA256(req *fv.FleetRequest) (string, error) {
	if req.GetRequestId() == "" {
		return "", ErrApprovalAbsent
	}
	data, err := proto.MarshalOptions{Deterministic: true}.Marshal(req)
	if err != nil {
		return "", fmt.Errorf("encode approved request: %w", err)
	}
	return runtimeHash(string(data)), nil
}

// Approval errors distinguish missing authority, rotation and protocol incompatibility.
var (
	ErrApprovalAbsent = errors.New("missing private approval source")
	ErrApprovalStale  = errors.New("private approval changed")
	ErrApprovalPeer   = errors.New("incompatible approval service")
)

// DeploymentID is shared across the two installations. PolicySHA256 covers
// the exact protected policy bytes. Generation rotates on redeployment even
// when the release and policy are unchanged.
type DeploymentID struct {
	Commit, DescriptorSHA256, PolicySHA256, Generation string
}

// DeploymentPublisher is the private installation boundary. Each operation
// publishes a complete local generation or leaves it unavailable. Controller
// verifies the encoded policy digest against both pins. Worker verifies its
// own binding, measurements and policy pins independently. Neither operation
// sends the other site its local record.
type DeploymentPublisher interface {
	Controller(context.Context, DeploymentID, AcceptedRelease, ServicePolicy) error
	Worker(context.Context, DeploymentID, RuntimeRelease, WorkerRecord) error
}

// StartupSources are independent authenticated reads. Release comes from
// accepted update provenance, never the running or incoming executable.
// Deployment comes from installed service authority, never release membership.
// Publishers must verify the local records against both before publication.
type StartupSources struct {
	Release    func(context.Context) (RuntimeRelease, error)
	Deployment func(context.Context) (DeploymentID, error)
}

// Current joins independently authenticated deployment and release identities.
func (s StartupSources) Current(ctx context.Context) (DeploymentID, error) {
	if s.Release == nil || s.Deployment == nil {
		return DeploymentID{}, ErrApprovalAbsent
	}
	release, err := s.Release(ctx)
	if err != nil {
		return DeploymentID{}, fmt.Errorf("accepted runtime: %w", err)
	}
	deployment, err := s.Deployment(ctx)
	if err != nil {
		return DeploymentID{}, fmt.Errorf("installed authority: %w", err)
	}
	if ctx.Err() != nil || release.Output == "" || deployment.Generation == "" ||
		deployment.Commit != release.Commit || deployment.DescriptorSHA256 != release.DescriptorSHA256 ||
		!lowerHex(deployment.Commit, commitLength) ||
		!lowerHex(deployment.DescriptorSHA256, digestLength) ||
		!lowerHex(deployment.PolicySHA256, digestLength) {
		return DeploymentID{}, ErrApprovalStale
	}
	return deployment, nil
}

// DurableOccurrences joins the authenticated original workspace and job to
// the committed request. Publish must store them together or fail closed.
// Read revalidates selection, origin, edits, comparison, limits, lock, entry
// and eligible builder. A pending request or manifest cannot supply these.
type DurableOccurrences interface {
	Publish(context.Context, DeploymentID, *fv.FleetRequest, ApprovedOccurrence) error
	Read(context.Context, DeploymentID, string) (*fv.FleetRequest, ApprovedOccurrence, error)
}

// ApprovalProtocol is an optional capability of the existing authenticated
// fixed service. Older peers retain all existing operations but cannot receive
// occurrence evidence. No fallback to ordinary forwarding.
const ApprovalProtocol = "orrery-occurrence/1"

// OccurrenceEvidence carries only identities and logical scope. Object paths
// are tree-relative. Checkout, source bytes, secrets, host mappings and policy
// remain private. JobSHA256 binds the original private record to this scope.
type OccurrenceEvidence struct {
	transfer                            func(CommandProjection) (TransferFacts, error)
	Projection                          json.RawMessage `json:"projection,omitempty"`
	BindingSHA256                       string          `json:"bindingSha256,omitempty"`
	Files                               []string        `json:"files,omitempty"`
	Tools                               []string        `json:"tools,omitempty"`
	Comparison                          string
	Minimum                             fleet.Dimensions
	Edits                               []fleet.Edit
	Protocol                            string
	Deployment                          DeploymentID
	Owner, Journal                      ServiceIdentity
	RequestID, RequestSHA256, JobSHA256 string
	Route                               fleet.Route
	Builder                             string
	Scope                               Scope
}

// ApprovalConnection is implemented on the existing restricted service
// socket. Current reauthenticates that socket at disclosure and consumption.
// Deliver must recheck the live grant before sending, with no implicit retry.
type ApprovalConnection interface {
	Current(context.Context) (FixedBinding, string, error)
	Deliver(context.Context, OccurrenceEvidence, *wire.Fence) error
}

// TransferSource is the controller's protected selection for one command.
// The installation is reopened when deriving each grant transcript.
type TransferSource struct {
	Installation func(context.Context, DeploymentID, *fv.FleetPins) (TransferInstallation, error)
	Profile      fleet.Profile
	Report       string
}

// ApprovalPorts observes readiness without a receipt, attempt or disclosure.
// Scope derives tree pins and outputs from the verified private job.
// Intent reads only a currently authorized durable attempt, including its
// original fence. Neither observation nor successful delivery starts work.
type ApprovalPorts struct {
	Transfer      *TransferSource
	Scoped        bool
	BindingSHA256 string
	Startup       StartupSources
	Jobs          DurableOccurrences
	Scope         func(context.Context, *fv.FleetRequest, Occurrence) (Scope, error)
	Binding       FixedBinding
	Connection    ApprovalConnection
	Intent        func(context.Context, fleettransport.Key) (fleettransport.Intent, error)
}

func (job ApprovedOccurrence) matchesDeployment(deployment DeploymentID, digest string) bool {
	return job.RequestSHA256 == digest && job.PolicySHA256 == deployment.PolicySHA256 &&
		(job.Source.BaseCommit != "" || lowerHex(job.Checkout.Material, digestLength)) && job.Source.BaseCommit == job.Checkout.Comparison && job.Builder != ""
}

// Observe reads the original job without contacting a destination or granting work.
func (p ApprovalPorts) Observe(ctx context.Context, id string) (OccurrenceEvidence, error) {
	if Missing(p.Jobs) || p.Scope == nil || id == "" {
		return OccurrenceEvidence{}, ErrApprovalAbsent
	}
	deployment, err := p.Startup.Current(ctx)
	if err != nil {
		return OccurrenceEvidence{}, err
	}
	req, job, err := p.Jobs.Read(ctx, deployment, id)
	if err != nil {
		return OccurrenceEvidence{}, fmt.Errorf("durable approval: %w", err)
	}
	digest, err := RequestSHA256(req)
	if err != nil {
		return OccurrenceEvidence{}, err
	}
	if req.RequestId != id || !job.matchesDeployment(deployment, digest) || p.Scoped && !job.allowsCommand(req) {
		return OccurrenceEvidence{}, ErrApprovalStale
	}
	scope, err := p.Scope(ctx, req, job.Occurrence)
	if err != nil {
		return OccurrenceEvidence{}, fmt.Errorf("approved scope: %w", err)
	}
	pin, err := component(ApprovalProtocol, []any{deployment, job, scope})
	if err != nil {
		return OccurrenceEvidence{}, err
	}
	if ctx.Err() != nil {
		return OccurrenceEvidence{}, fmt.Errorf("observe approval: %w", ctx.Err())
	}
	return OccurrenceEvidence{
		transfer:      p.Transfer.selector(ctx, deployment, req, job.Occurrence),
		BindingSHA256: p.BindingSHA256, Files: job.Files, Tools: job.Limits.Tools,
		Comparison: job.Checkout.Comparison, Minimum: job.Minimum, Edits: job.Edits,
		Protocol:      ApprovalProtocol,
		Deployment:    deployment,
		Owner:         p.Binding.Owner,
		Journal:       p.Binding.Journal,
		RequestID:     id,
		RequestSHA256: digest,
		JobSHA256:     pin.Sha256,
		Builder:       job.Builder,
		Scope:         scope,
	}, nil
}

// Send revalidates readiness against the live attempt before disclosure.
func (p ApprovalPorts) Send(ctx context.Context, expected DeploymentID, fence *wire.Fence) error {
	if Missing(p.Connection) || p.Intent == nil || fence.GetAttemptId() == "" {
		return ErrApprovalAbsent
	}
	intent, err := p.Intent(ctx, fleettransport.Key{RequestID: fence.GetRequestId(), AttemptID: fence.AttemptId})
	if err != nil {
		return fmt.Errorf("current attempt: %w", err)
	}
	if intent.CancelRequested || !proto.Equal(intent.Plan.Fence, fence) ||
		!fleettransport.MatchesGrant(fence, intent.Grant) ||
		!proto.Equal(p.Binding.Worker.Machine, fence.Machine) {
		return ErrApprovalStale
	}
	evidence, err := p.Observe(ctx, fence.RequestId)
	if err != nil {
		return err
	}
	digest, err := RequestSHA256(intent.Grant.Request)
	if err != nil {
		return err
	}
	if !evidence.validScope(expected) || intent.Route == (fleet.Route{}) || evidence.RequestSHA256 != digest {
		return ErrApprovalStale
	}
	if projectErr := p.bindIntent(&evidence, intent); projectErr != nil {
		return projectErr
	}
	return p.deliver(ctx, evidence, fence)
}

func (p ApprovalPorts) bindIntent(evidence *OccurrenceEvidence, intent fleettransport.Intent) error {
	evidence.Route = intent.Route
	if p.Scoped {
		return ProjectOccurrence(evidence, intent.Grant, intent.Plan.Fence)
	}
	return nil
}

func (p ApprovalPorts) deliver(ctx context.Context, evidence OccurrenceEvidence, fence *wire.Fence) error {
	peer, protocol, err := p.Connection.Current(ctx)
	if err != nil {
		return fmt.Errorf("approval connection: %w", err)
	}
	if protocol != ApprovalProtocol {
		return ErrApprovalPeer
	}
	if !p.Binding.Matches(peer) || ctx.Err() != nil {
		return ErrApprovalStale
	}
	if p.Scoped {
		fresh, readErr := p.Observe(ctx, evidence.RequestID)
		if readErr != nil || fresh.JobSHA256 != evidence.JobSHA256 {
			return ErrApprovalStale
		}
	}
	// Negotiation can block across cancellation or generation rotation.
	if checkErr := p.recheck(ctx, evidence, fence); checkErr != nil {
		return checkErr
	}
	if err = p.Connection.Deliver(ctx, evidence, fence); err != nil {
		return fmt.Errorf("deliver approval: %w", err)
	}
	return nil
}

func (p ApprovalPorts) recheck(ctx context.Context, evidence OccurrenceEvidence, fence *wire.Fence) error {
	current, err := p.Startup.Current(ctx)
	if err != nil || current != evidence.Deployment {
		return ErrApprovalStale
	}
	in, err := p.Intent(ctx, fleettransport.Key{RequestID: fence.RequestId, AttemptID: fence.AttemptId})
	if err != nil || in.CancelRequested || !proto.Equal(in.Plan.Fence, fence) || in.Route != evidence.Route ||
		!fleettransport.MatchesGrant(
			fence,
			in.Grant,
		) || in.Grant.Ruling.GetRuling().GetDecision() != fv.FleetDecision_FLEET_DECISION_GRANT {
		return ErrApprovalStale
	}
	digest, err := RequestSHA256(in.Grant.Request)
	if err != nil || evidence.RequestSHA256 != digest {
		return ErrApprovalStale
	}
	return nil
}

func logicalPath(name string) bool { return name != "." && fs.ValidPath(name) }

func (evidence OccurrenceEvidence) logical() bool {
	for _, paths := range [][]string{evidence.Files, evidence.Tools} {
		for _, path := range paths {
			if !logicalPath(path) {
				return false
			}
		}
	}
	for _, edit := range evidence.Edits {
		if !logicalPath(edit.Path) {
			return false
		}
	}
	return true
}

func (s Scope) portable() bool {
	for _, pin := range s.Objects {
		// Git names the root tree ".". It is metadata, never a file path.
		if pin.Use == fleettransport.Comparison && pin.Kind == treeKind && pin.Path == "." &&
			lowerHex(pin.OID, commitLength) {
			continue
		}
		if pin.Path != "" && !logicalPath(pin.Path) {
			return false
		}
	}
	for _, names := range [][]string{s.Outputs.Paths, s.Devices} {
		for _, name := range names {
			if !logicalPath(name) {
				return false
			}
		}
	}
	return true
}

// Digest joins the precise exchange to a single attempt. The journal
// derives this independently from the authorized job and persisted fence.
func (evidence OccurrenceEvidence) Digest(fence *wire.Fence) (string, error) {
	pin, err := component(ApprovalProtocol, []any{ApprovalProtocol, evidence, fence})
	if err != nil {
		return "", err
	}
	return pin.Sha256, nil
}

// SiteApprovals runs only inside the authenticated worker service handler.
// Local reconstructs SiteWork from installed restrictions, local measurements
// and the scoped evidence. It must verify the job pins and resolve all host
// paths locally. Current reads the live grant and expected Digest from the authenticated journal.
// The result still goes through Site.Current at each phase.
type SiteApprovals struct {
	Worker  *WorkerRecord
	Startup StartupSources
	Binding FixedBinding
	Current func(context.Context, *wire.Fence) (fleettransport.Grant, string, error)
	Local   func(context.Context, OccurrenceEvidence) (SiteWork, error)
}

func (evidence OccurrenceEvidence) matchesPeer(peer FixedBinding, deployment DeploymentID, fence *wire.Fence) bool {
	return evidence.Owner == peer.Owner && evidence.Journal == peer.Journal && evidence.Deployment == deployment &&
		lowerHex(
			evidence.JobSHA256,
			digestLength,
		) && evidence.logical() && evidence.Scope.portable() && evidence.Builder != "" &&
		evidence.Route != (fleet.Route{}) && evidence.RequestID == fence.GetRequestId() &&
		proto.Equal(fence.GetMachine(), peer.Worker.Machine)
}

func (s SiteApprovals) grant(
	ctx context.Context,
	evidence OccurrenceEvidence,
	fence *wire.Fence,
) (fleettransport.Grant, error) {
	grant, expected, err := s.Current(ctx, fence)
	if err != nil {
		return fleettransport.Grant{}, fmt.Errorf("current grant: %w", err)
	}
	digest, err := RequestSHA256(grant.Request)
	if err != nil {
		return fleettransport.Grant{}, err
	}
	actual, err := evidence.Digest(fence)
	if err != nil {
		return fleettransport.Grant{}, err
	}
	if !fleettransport.MatchesGrant(fence, grant) || expected != actual || digest != evidence.RequestSHA256 {
		return fleettransport.Grant{}, ErrApprovalStale
	}
	return grant, nil
}

// Reconstruct joins authenticated evidence with independent destination limits.
func (s SiteApprovals) Reconstruct(
	ctx context.Context,
	peer FixedBinding,
	evidence OccurrenceEvidence,
	fence *wire.Fence,
) (SiteWork, error) {
	if s.Current == nil || s.Local == nil {
		return SiteWork{}, ErrApprovalAbsent
	}
	if evidence.Protocol != ApprovalProtocol {
		return SiteWork{}, ErrApprovalPeer
	}
	deployment, err := s.Startup.Current(ctx)
	if err != nil {
		return SiteWork{}, err
	}
	if !s.Binding.Matches(peer) || !evidence.matchesPeer(peer, deployment, fence) {
		return SiteWork{}, ErrApprovalStale
	}
	grant, err := s.grant(ctx, evidence, fence)
	if err != nil {
		return SiteWork{}, err
	}
	return s.reconstructGrant(ctx, peer, evidence, fence, grant)
}

func (s SiteApprovals) reconstructGrant(
	ctx context.Context,
	peer FixedBinding,
	evidence OccurrenceEvidence,
	fence *wire.Fence,
	grant fleettransport.Grant,
) (SiteWork, error) {
	proof, err := s.fixedScope(ctx, evidence, fence, grant)
	if err != nil {
		return SiteWork{}, err
	}
	work, err := s.Local(ctx, evidence)
	if err != nil {
		return SiteWork{}, fmt.Errorf("local restrictions: %w", err)
	}
	if ctx.Err() != nil || !work.matches(grant, evidence.Route) ||
		!fleetinventory.SameBinding(peer.Worker, work.Endpoint.Worker) ||
		work.Job.Binding.RequestID != evidence.RequestID ||
		!evidence.Scope.permitted(work.Local.Limits) {
		return SiteWork{}, ErrApprovalStale
	}
	if proof.canonical != "" && len(work.Deployment.Projects) == 0 {
		projection, decodeErr := proof.Projection()
		if decodeErr != nil {
			return SiteWork{}, decodeErr
		}
		work.fixed = &projection
	}
	work.Job.Scope = evidence.Scope
	return work, nil
}

func (s Scope) permitted(limits Limits) bool {
	allows := limits.checker()
	for _, pin := range s.Objects {
		if !allows(pin) {
			return false
		}
	}
	return withinOutputs(s.Outputs, limits.Outputs) && subset(s.Devices, limits.Devices)
}

func (evidence OccurrenceEvidence) validScope(expected DeploymentID) bool {
	return evidence.logical() && evidence.Deployment == expected && evidence.Scope.portable()
}

func (source *TransferSource) selector(
	ctx context.Context,
	deployment DeploymentID,
	req *fv.FleetRequest,
	job Occurrence,
) func(CommandProjection) (TransferFacts, error) {
	if source == nil {
		return nil
	}
	return func(cmd CommandProjection) (TransferFacts, error) {
		if source.Installation == nil {
			return TransferFacts{}, ErrApprovalAbsent
		}
		local, err := source.Installation(ctx, deployment, req.Pins)
		if err != nil {
			return TransferFacts{}, err
		}
		return local.Select(cmd, TransferJob{Profile: source.Profile, Report: source.Report, Occurrence: job})
	}
}
