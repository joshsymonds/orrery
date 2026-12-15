package fleetinstall

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleettransport"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
)

// DeploymentProtocol and ScopeProtocol are independent optional capabilities.
const (
	DeploymentProtocol = "orrery-deployment/1"
	ScopeProtocol      = "orrery-scoped-occurrence/1"
)

// DeploymentCommitment is installation data only. T50 authenticates Canonical
// on the installation channel after StartupSources.Current, hashing the entire
// ServicePolicy and deriving both Pins from the complete PolicyDeployment.
// Select the authorized machine from fresh measurements. T47 additionally
// checks launcher ownership. A commitment grants neither disclosure nor work.
type DeploymentCommitment struct {
	Protocol     string             `json:"protocol"`
	Deployment   DeploymentID       `json:"deployment"`
	WorkPolicy   *fv.FleetComponent `json:"workPolicy"`
	Capabilities *fv.FleetComponent `json:"capabilities"`
	Destination  *fv.FleetMachine   `json:"destination"`
}

// Canonical encodes the complete installation transcript in field order.
func (d DeploymentCommitment) Canonical() ([]byte, error) {
	if d.Protocol != DeploymentProtocol || d.WorkPolicy.GetVersion() != "work-policy-v1" ||
		d.Capabilities.GetVersion() != "capabilities-v1" {
		return nil, ErrApprovalPeer
	}
	id := d.Deployment
	if !lowerHex(id.Commit, commitLength) || id.Generation == "" ||
		!lowerHex(id.DescriptorSHA256, digestLength) || !lowerHex(id.PolicySHA256, digestLength) ||
		!lowerHex(d.WorkPolicy.Sha256, digestLength) || !lowerHex(d.Capabilities.Sha256, digestLength) ||
		d.Destination.GetMachineId() == "" || d.Destination.GetIncarnation() == "" {
		return nil, ErrApprovalStale
	}
	return encodeScope(d)
}

func encodeScope(value any) ([]byte, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return nil, fmt.Errorf("encode deployment scope: %w", err)
	}
	return data, nil
}

// CommandProjection carries logical identities only. ProjectSHA256 identifies
// the selected authenticated repository without exposing its location.
// Pins includes both revisions, declaration source/ref/version, profile,
// tool entry and lock. T51 validates the complete private project, installed
// release (when applicable), exact rule, edits, comparison and durable job.
// Reject nonportable or credential-bearing commands before projection. Never
// rewrite argv. Scope carries approved objects and outputs, never local limits.
type CommandProjection struct {
	Protocol      string               `json:"protocol"`
	Installation  DeploymentCommitment `json:"installation"`
	ProjectSHA256 string               `json:"projectSha256"`
	JobSHA256     string               `json:"jobSha256"`
	RequestSHA256 string               `json:"requestSha256"`
	Origin        *fv.FleetMachine     `json:"origin"`
	Pins          *fv.FleetPins        `json:"pins"`
	Comparison    string               `json:"comparison"`
	Builder       string               `json:"builder"`
	Argv          []string             `json:"argv"`
	Scope         Scope                `json:"scope"`
	Route         fleet.Route          `json:"route"`
	Fence         *wire.Fence          `json:"fence"`
}

// Canonical is the exact authenticated journal value. Slice order is
// significant. Request and attempt identities are in the complete fence.
func (p CommandProjection) Canonical() ([]byte, error) {
	if p.Protocol != ScopeProtocol {
		return nil, ErrApprovalPeer
	}
	if _, err := p.Installation.Canonical(); err != nil {
		return nil, err
	}
	if !lowerHex(p.ProjectSHA256, digestLength) || !lowerHex(p.JobSHA256, digestLength) ||
		!lowerHex(p.RequestSHA256, digestLength) || p.Comparison == "" || p.Builder == "" ||
		p.Origin.GetMachineId() == "" || p.Origin.GetIncarnation() == "" || len(p.Argv) == 0 ||
		!p.hasAttempt() ||
		p.Route == (fleet.Route{}) || !p.Scope.portable() || !p.validPins() {
		return nil, ErrApprovalStale
	}
	return encodeScope(p)
}

func (p CommandProjection) hasAttempt() bool {
	f := p.Fence
	return f.GetRequestId() != "" && f.GetAttemptId() != "" && f.BoardGeneration != nil &&
		f.BoardId != "" && f.RulingId != "" && f.GrantId != "" && f.LeaseId != "" && f.HolderId != "" &&
		lowerHex(f.ManifestSha256, digestLength) && proto.Equal(f.Machine, p.Installation.Destination)
}

func (p CommandProjection) validPins() bool {
	pins := p.Pins
	switch pins.GetSource() {
	case fv.FleetSource_FLEET_SOURCE_INSTALLED:
		if pins.DeclarationRef != fleet.InstalledRef {
			return false
		}
	case fv.FleetSource_FLEET_SOURCE_PROJECT:
		if pins.DeclarationRef != "" {
			return false
		}
	default:
		return false
	}
	return pins.CodeRevision.GetCommit() != "" && pins.Declaration.GetCommit() != "" &&
		pins.Declaration.GetBlob() != "" && lowerHex(pins.Declaration.GetSha256(), digestLength) &&
		pins.DeclarationVersion != 0 && pins.Profile != "" && logicalPath(pins.LockPath) &&
		lowerHex(pins.LockSha256, digestLength) && pins.ToolEntry != "" &&
		proto.Equal(
			pins.Policy,
			p.Installation.WorkPolicy,
		) && proto.Equal(pins.Capabilities, p.Installation.Capabilities)
}

// VerifiedScope retains an immutable snapshot. Its zero value is unavailable.
// It is local proof of a join, never a serializable credential or execution grant.
type VerifiedScope struct{ canonical string }

// Projection returns an independent copy for local reconstruction.
func (v VerifiedScope) Projection() (CommandProjection, error) {
	if v.canonical == "" {
		return CommandProjection{}, ErrApprovalAbsent
	}
	return DecodeProjection([]byte(v.canonical))
}

// DecodeProjection refuses alternate encodings, omitted fields, duplicates
// and unknown fields before verification. Decoding confers no authority.
func DecodeProjection(data []byte) (CommandProjection, error) {
	return decodeCanonical[CommandProjection](data)
}

func decodeCanonical[T interface{ Canonical() ([]byte, error) }](data []byte) (T, error) {
	var value, zero T
	if err := json.Unmarshal(data, &value); err != nil {
		return zero, fmt.Errorf("decode scope: %w", err)
	}
	canonical, err := value.Canonical()
	if err != nil {
		return zero, fmt.Errorf("validate canonical scope: %w", err)
	}
	if !bytes.Equal(data, canonical) {
		return zero, ErrApprovalStale
	}
	return value, nil
}

// ScopeVerifier is shared by T51 fixed and T47 agentless consumers.
// Installed independently authenticates the current local installation and
// machine. Journal must authenticate the live uncancelled grant and exact
// canonical bytes independently derived from the protected job and persisted
// fence (including manifest), never echo the incoming projection. T51 must
// recheck the binding and grant before disclosure. T47 verifies the signed
// journal and current launcher selection. Recheck authority at every phase.
type ScopeVerifier struct {
	Installed func(context.Context) (DeploymentCommitment, error)
	Journal   func(context.Context, fleettransport.Key) (fleettransport.Grant, []byte, error)
}

// Verify compares the full value before exposing a typed snapshot.
func (s ScopeVerifier) Verify(ctx context.Context, projection CommandProjection) (VerifiedScope, error) {
	return s.verify(ctx, projection, bytes.Equal)
}

// The spot journal signs a commitment covering the canonical projection
// together with the launcher and measured execution configuration.
func (s ScopeVerifier) verify(
	ctx context.Context,
	projection CommandProjection,
	matches func([]byte, []byte) bool,
) (VerifiedScope, error) {
	if s.Installed == nil || s.Journal == nil {
		return VerifiedScope{}, ErrApprovalAbsent
	}
	data, err := projection.Canonical()
	if err != nil {
		return VerifiedScope{}, err
	}
	if installErr := s.checkInstallation(ctx, projection.Installation); installErr != nil {
		return VerifiedScope{}, installErr
	}
	key := fleettransport.Key{RequestID: projection.Fence.RequestId, AttemptID: projection.Fence.AttemptId}
	grant, expected, err := s.Journal(ctx, key)
	if err != nil {
		return VerifiedScope{}, fmt.Errorf("authenticated scope: %w", err)
	}
	req := grant.Request
	digest, err := RequestSHA256(req)
	if err != nil {
		return VerifiedScope{}, err
	}
	if ctx.Err() != nil || !matches(expected, data) || !fleettransport.MatchesGrant(projection.Fence, grant) ||
		digest != projection.RequestSHA256 || !proto.Equal(req.Pins, projection.Pins) || !proto.Equal(req.Origin, projection.Origin) ||
		!slices.Equal(req.Argv, projection.Argv) {
		return VerifiedScope{}, ErrApprovalStale
	}
	return VerifiedScope{canonical: string(data)}, nil
}

func (s ScopeVerifier) checkInstallation(ctx context.Context, received DeploymentCommitment) error {
	installed, err := s.Installed(ctx)
	if err != nil {
		return fmt.Errorf("installed commitment: %w", err)
	}
	expected, err := installed.Canonical()
	if err != nil {
		return err
	}
	actual, err := received.Canonical()
	if err != nil {
		return err
	}
	if !bytes.Equal(actual, expected) {
		return ErrApprovalStale
	}
	return nil
}

// ScopedSite reconstructs paths, tools, measurements and restrictions from
// independent local sources. Require Scope.permitted, SiteWork.matches and
// Site.Current before use. No fallback to a projected PolicyDeployment.
type ScopedSite interface {
	Reconstruct(context.Context, VerifiedScope) (SiteWork, error)
}
