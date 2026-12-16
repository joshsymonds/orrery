package fleetinstall

import (
	"bytes"
	"context"
	"reflect"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"

	ft "github.com/joshsymonds/orrery/internal/fleettransport"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
)

// PolicyPins never substitutes a commitment for a complete installed policy.
// A scoped installation retains only its authenticated component commitments.
func (record WorkerRecord) PolicyPins() (*fv.FleetComponent, *fv.FleetComponent, error) {
	if record.Deployment.Scoped {
		if record.Commitment == nil || !record.MatchesCommitment(record.Commitment.Deployment) {
			return nil, nil, ErrApprovalStale
		}
		// These pins suffice for passive discovery only. A transfer must also
		// reproduce the catalog and the selected profile from the journal.
		return record.Commitment.WorkPolicy, record.Commitment.Capabilities, nil
	}
	policy, catalog, err := record.Policy.Pins()
	pins := record.Deployment.Pins
	if len(record.Policy.Projects) == 0 {
		policy = pins.Policy
		if policy.GetVersion() != "work-policy-v1" || !lowerHex(policy.GetSha256(), digestLength) {
			return nil, nil, ErrApprovalAbsent
		}
	}
	if err != nil || !proto.Equal(policy, pins.Policy) || !proto.Equal(catalog, pins.Capabilities) {
		return nil, nil, ErrApprovalStale
	}
	return policy, catalog, nil
}

// ProjectOccurrence binds the selected logical command to this exact manifest. Neither
// the repository selector nor the private tool allowlist crosses the relay.
func ProjectOccurrence(evidence *OccurrenceEvidence, grant ft.Grant, fence *wire.Fence) error {
	devices := grant.Lease.GetLease().GetDeviceIds()
	if len(evidence.Projection) != 0 || !ft.MatchesGrant(fence, grant) ||
		grant.Ruling.GetRuling().
			GetDecision() !=
			fv.FleetDecision_FLEET_DECISION_GRANT || !subset(devices, evidence.Scope.Devices) {
		return ErrApprovalStale
	}
	evidence.Scope.Devices = slices.Clone(devices)
	data, err := evidence.command(grant.Request, fence)
	if err != nil {
		return err
	}
	if evidence.transfer != nil {
		cmd, decodeErr := DecodeProjection(data)
		if decodeErr != nil {
			return decodeErr
		}
		facts, selectErr := evidence.transfer(cmd)
		if selectErr != nil {
			return selectErr
		}
		data, err = (TransferOccurrence{Protocol: TransferProtocol, Command: cmd, Facts: facts}).Canonical()
		if err != nil {
			return err
		}
		evidence.transfer = nil
	}
	evidence.Projection = data
	tools := make([]string, len(evidence.Tools))
	for i, name := range evidence.Tools {
		tools[i] = evidence.toolCommitment(name)
	}
	evidence.Tools = tools
	return nil
}

func (evidence OccurrenceEvidence) command(req *fv.FleetRequest, fence *wire.Fence) ([]byte, error) {
	if len(req.GetKeys()) == 0 || req.Keys[0].GetRepository() == "" || req.Pins == nil ||
		fence.GetRequestId() != req.RequestId ||
		!lowerHex(evidence.BindingSHA256, digestLength) ||
		!evidence.logical() {
		return nil, ErrApprovalStale
	}
	comparison := evidence.Comparison
	if comparison == "" {
		comparison = noComparison
	}
	projection := CommandProjection{
		Protocol: ScopeProtocol,
		Installation: DeploymentCommitment{
			Protocol:     DeploymentProtocol,
			Deployment:   evidence.Deployment,
			WorkPolicy:   req.Pins.Policy,
			Capabilities: req.Pins.Capabilities,
			Destination:  fence.Machine,
		},
		ProjectSHA256: runtimeHash(req.Keys[0].Repository),
		JobSHA256:     evidence.JobSHA256,
		RequestSHA256: evidence.RequestSHA256,
		Origin:        req.Origin,
		Pins:          req.Pins,
		Comparison:    comparison,
		Builder:       evidence.Builder,
		Argv:          req.Argv,
		Scope:         evidence.Scope,
		Route:         evidence.Route,
		Fence:         fence,
	}
	return projection.Canonical()
}

// fixedScope authenticates the enclosing journal digest before deriving
// the expected canonical command from the live grant and authenticated job.
func (site SiteApprovals) fixedScope(
	ctx context.Context,
	evidence OccurrenceEvidence,
	fence *wire.Fence,
	grant ft.Grant,
) (VerifiedScope, error) {
	if site.Worker == nil {
		if len(evidence.Projection) != 0 {
			return VerifiedScope{}, ErrApprovalAbsent
		}
		return VerifiedScope{}, nil
	}
	record := *site.Worker
	policy, catalog, err := record.PolicyPins()
	if err != nil || !record.Binding.Matches(site.Binding) {
		return VerifiedScope{}, ErrApprovalStale
	}
	if len(evidence.Projection) == 0 && len(record.Policy.Projects) > 0 {
		return VerifiedScope{}, nil
	}
	projection, err := record.projectedCommand(evidence)
	if err != nil {
		return VerifiedScope{}, err
	}
	verifier := ScopeVerifier{
		Installed: func(call context.Context) (DeploymentCommitment, error) {
			id, readErr := site.Startup.Current(call)
			return DeploymentCommitment{
				Protocol:     DeploymentProtocol,
				Deployment:   id,
				WorkPolicy:   policy,
				Capabilities: catalog,
				Destination:  record.Binding.Worker.Machine,
			}, readErr
		},
		Journal: func(_ context.Context, key ft.Key) (ft.Grant, []byte, error) {
			if key.RequestID != fence.RequestId || key.AttemptID != fence.AttemptId ||
				!slices.Equal(evidence.Scope.Devices, grant.Lease.GetLease().GetDeviceIds()) {
				return ft.Grant{}, nil, ErrApprovalStale
			}
			data, deriveErr := evidence.command(grant.Request, fence)
			return grant, data, deriveErr
		},
	}
	return verifier.Verify(ctx, projection)
}

// ToolLimits recovers only members of the independently installed release.
func (evidence OccurrenceEvidence) ToolLimits(manifest ToolManifest) []string {
	if len(evidence.Projection) == 0 {
		return evidence.Tools
	}
	approved := make(map[string]bool, len(evidence.Tools))
	for _, digest := range evidence.Tools {
		approved[digest] = true
	}
	var tools []string
	for _, pin := range manifest.Members {
		if approved[evidence.toolCommitment(pin.Path)] {
			tools = append(tools, pin.Path)
		}
	}
	return tools
}

// RestorePreparation checks a protected receipt without calling the journal.
// Passive work can verify a build but cannot pass Site.Current.
func (record WorkerRecord) RestorePreparation(
	site SiteWork,
	evidence OccurrenceEvidence,
	req *fv.FleetRequest,
	fence *wire.Fence,
) (SiteWork, error) {
	policy, catalog, err := record.PolicyPins()
	if err != nil || !proto.Equal(policy, req.GetPins().GetPolicy()) ||
		!proto.Equal(catalog, req.GetPins().GetCapabilities()) ||
		!proto.Equal(record.Binding.Worker.Machine, fence.GetMachine()) {
		return SiteWork{}, ErrApprovalStale
	}
	if len(evidence.Projection) != 0 || len(record.Policy.Projects) == 0 {
		expected, deriveErr := evidence.command(req, fence)
		projection, decodeErr := record.projectedCommand(evidence)
		actual, encodeErr := projection.Canonical()
		if deriveErr != nil || decodeErr != nil || encodeErr != nil || !bytes.Equal(expected, actual) {
			return SiteWork{}, ErrApprovalStale
		}
		if len(record.Policy.Projects) == 0 {
			site.fixed = &projection
		}
	}
	site.passive = true
	site.Job.Scope = evidence.Scope
	return site, nil
}

// PolicyPins supplies build recovery with the same verified installation.
func (site *SiteWork) PolicyPins() (*fv.FleetComponent, *fv.FleetComponent, error) {
	if site.fixed == nil {
		return site.Deployment.Pins()
	}
	projection := site.fixed
	if len(site.Deployment.Projects) != 0 {
		return nil, nil, ErrApprovalStale
	}
	_, catalog, err := site.Deployment.Pins()
	if err != nil || !proto.Equal(catalog, projection.Installation.Capabilities) {
		return nil, nil, ErrApprovalStale
	}
	return proto.CloneOf(projection.Installation.WorkPolicy), catalog, nil
}

func (site *SiteWork) fixedWork(req *fv.FleetRequest) (Work, error) {
	projection := *site.fixed
	binding := site.Job.Binding
	digest, digestErr := RequestSHA256(req)
	if digestErr != nil || digest != projection.RequestSHA256 || !proto.Equal(req.Pins, projection.Pins) {
		return Work{}, ErrApprovalStale
	}
	if !site.matchesSelection(projection) {
		return Work{}, ErrApprovalStale
	}
	policy, catalog, err := site.PolicyPins()
	if err != nil || !proto.Equal(policy, binding.Policy) || !proto.Equal(catalog, binding.Capabilities) {
		return Work{}, ErrApprovalStale
	}
	rule := Rule{Argv: projection.Argv, Profile: projection.Pins.Profile, Limits: site.Local.Limits}
	rule.Limits.Redactions = nil
	return site.Deployment.resolveProfile(
		site.Job,
		Project{DeclarationSHA256: projection.Pins.Declaration.Sha256},
		rule,
		site.Resolution,
		req,
	)
}

func (site *SiteWork) matchesSelection(projection CommandProjection) bool {
	binding := site.Job.Binding
	if !proto.Equal(projection.Origin, site.Origin.Machine) || !site.Origin.OriginPC ||
		!slices.Equal(binding.Argv, projection.Argv) ||
		runtimeHash(binding.Selection.Repository) != projection.ProjectSHA256 || binding.Selection.CommonDir != "" ||
		binding.Selection.RequiredProfile != projection.Pins.Profile ||
		site.Candidate.Route != projection.Route ||
		!proto.Equal(site.Endpoint.Worker.Machine, projection.Installation.Destination) ||
		!site.matchesScope(projection.Scope) ||
		!projection.Scope.permitted(site.Local.Limits) {
		return false
	}
	return site.matchesCheckout(projection)
}

func (site *SiteWork) matchesCheckout(projection CommandProjection) bool {
	checkout := site.Job.Binding.Checkout
	comparison := checkout.Comparison
	if comparison == "" {
		comparison = noComparison
	}
	return comparison == projection.Comparison && checkout.Host == site.Origin.Name &&
		checkout.Mapping == site.Origin.Mapping &&
		checkout.BootID == site.Origin.BootID
}

// Publication adds independently verified tool members to preparation,
// and may reorder them relative to source pins during execution recovery.
func (site *SiteWork) matchesScope(approved Scope) bool {
	actual := site.Job.Scope
	if site.Job.Production == nil {
		return reflect.DeepEqual(actual, approved)
	}
	source, tools := splitObjects(actual.Objects)
	expected, pins := splitObjects(approved.Objects)
	if !slices.Equal(source, expected) || !slices.Equal(tools, site.Job.Production.Evidence.Members) {
		return false
	}
	if site.Job.PreparationInput == "" && !slices.Equal(tools, pins) {
		return false
	}
	approved.Objects, actual.Objects = nil, nil
	return reflect.DeepEqual(approved, actual)
}

func splitObjects(objects []ObjectPin) (source, tools []ObjectPin) {
	for _, pin := range objects {
		if pin.Use == ToolMaterial {
			tools = append(tools, pin)
		} else {
			source = append(source, pin)
		}
	}
	return source, tools
}

func (evidence OccurrenceEvidence) toolCommitment(name string) string {
	return runtimeHash(evidence.JobSHA256 + name)
}

func (job ApprovedOccurrence) allowsCommand(req *fv.FleetRequest) bool {
	// The approved vector can include shell text. Check private values before
	// disclosure without parsing or rewriting the command.
	for _, arg := range req.Argv {
		if dir := job.Checkout.Directory; dir != "" && strings.Contains(arg, dir) {
			return false
		}
		for _, key := range req.Keys {
			if repo := key.GetRepository(); strings.HasPrefix(repo, "/") && strings.Contains(arg, repo) {
				return false
			}
		}
		for _, secret := range job.Limits.Redactions {
			if strings.Contains(arg, string(secret)) {
				return false
			}
		}
	}
	return true
}

func (record WorkerRecord) projectedCommand(evidence OccurrenceEvidence) (CommandProjection, error) {
	if !record.Deployment.Scoped {
		return DecodeProjection(evidence.Projection)
	}
	occ, err := decodeCanonical[TransferOccurrence](evidence.Projection)
	return occ.Command, err
}

// CheckTransfer checks a journal-authenticated selection against freshly opened
// release members. Passive receipt recovery uses the same selection check.
func (evidence OccurrenceEvidence) CheckTransfer(inst TransferInstallation, job TransferJob) (TransferFacts, error) {
	occ, err := decodeCanonical[TransferOccurrence](evidence.Projection)
	if err != nil {
		return TransferFacts{}, err
	}
	// Preparation omits closure pins until the build is sealed, but the
	// transfer rule must still permit the committed tool members.
	rule, err := inst.Tools.SelectTransfer(occ.Command.Pins, occ.Command.Argv, occ.Facts.Report)
	if err != nil || !slices.Contains(rule.Uses, ToolMaterial) {
		return TransferFacts{}, ErrApprovalStale
	}
	job.Report = occ.Facts.Report
	job.Occurrence.Edits = evidence.Edits
	job.Occurrence.Checkout.Comparison = evidence.Comparison
	job.Occurrence.Source.BaseCommit = evidence.Comparison
	facts, err := inst.Select(occ.Command, job)
	if err != nil || !reflect.DeepEqual(facts, occ.Facts) || len(evidence.Tools) != len(inst.Tools.Members) ||
		len(evidence.ToolLimits(inst.Tools)) != len(evidence.Tools) {
		return TransferFacts{}, ErrApprovalStale
	}
	return facts, nil
}

// ApprovalCommand extracts the logical pins for relay framing only. The
// installed record determines which protocol is required during verification.
func ApprovalCommand(data []byte) (CommandProjection, error) {
	if cmd, err := DecodeProjection(data); err == nil {
		return cmd, nil
	}
	occ, err := decodeCanonical[TransferOccurrence](data)
	return occ.Command, err
}
