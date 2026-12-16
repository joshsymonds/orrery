package fleetinstall

import (
	"context"

	"slices"
	"strings"
	"unicode/utf8"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	ft "github.com/joshsymonds/orrery/internal/fleettransport"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// TransferVersion identifies release rules. TransferProtocol identifies the grant-bound exchange.
const (
	noComparison     = "none"
	RedactionNone    = "none"
	RedactionLocal   = "local"
	TransferVersion  = "orrery-transfer/1"
	TransferProtocol = "orrery-transfer-occurrence/1"
)

// TransferRestrictions lives only in fleet-disclosure. The enclosing verified
// record supplies system, lock, entry and exact members. Rules are ceilings.
type TransferRestrictions struct {
	Rules   []TransferRule
	Version string
}

// TransferRule distinguishes reportless commands by an empty Report.
// Redaction names an obligation, never the private replacement patterns.
type TransferRule struct {
	Argv      []string
	Outputs   fleet.Outputs
	Profile   string
	Redaction string
	Report    string
	Uses      []ft.MaterialUse
	// Reviewed is absent from every legacy encoding. Present, it assigns each declared path to one reviewed role.
	Reviewed *ReviewedRoles
}

// transferRuleFields is TransferRule without its methods, so encoding it cannot recurse into MarshalJSON.
type transferRuleFields TransferRule

// transferLegacyFields is the six-field rule encoding that predates Reviewed.
type transferLegacyFields struct {
	Argv      []string
	Outputs   fleet.Outputs
	Profile   string
	Redaction string
	Report    string
	Uses      []ft.MaterialUse
}

// MarshalJSON keeps the signed bytes exact: a legacy rule omits Reviewed entirely, and a reviewed rule writes it
// last under the same PascalCase key. Without the omitempty tag, a nil pointer would be written as null.
func (r TransferRule) MarshalJSON() ([]byte, error) {
	if r.Reviewed != nil {
		return encodeScope(transferRuleFields(r))
	}
	return encodeScope(transferLegacyFields{r.Argv, r.Outputs, r.Profile, r.Redaction, r.Report, r.Uses})
}

func (r TransferRule) valid() bool {
	out := r.Outputs
	if !logicalPath(r.Profile) || len(r.Argv) == 0 || r.Argv[0] == "" ||
		(r.Redaction != RedactionLocal && r.Redaction != RedactionNone) ||
		!withinOutputs(out, out) || !allows(out.Return, out.Dump) ||
		(r.Report != "" && !slices.Contains(out.Paths, r.Report)) ||
		len(r.Uses) == 0 {
		return false
	}
	if r.Reviewed != nil && (r.Report != "" || !r.Reviewed.valid(out)) {
		return false
	}
	return r.validMembers()
}

func (r TransferRule) validMembers() bool {
	out := r.Outputs
	for _, arg := range r.Argv {
		if !utf8.ValidString(arg) || strings.ContainsRune(arg, 0) {
			return false
		}
	}
	for i, name := range out.Paths {
		if !logicalPath(name) || slices.Contains(out.Paths[:i], name) {
			return false
		}
	}
	for i, use := range r.Uses {
		switch use {
		case ft.Code, ft.Comparison, ft.Portable, ft.WorkingEdit, ToolMaterial:
			if slices.Contains(r.Uses[:i], use) {
				return false
			}
		default:
			return false
		}
	}
	return true
}

// Canonical refuses ambiguous selectors even when one alternative is narrower.
func (r TransferRestrictions) Canonical() ([]byte, error) {
	if r.Version != TransferVersion {
		return nil, ErrApprovalPeer
	}
	if len(r.Rules) == 0 {
		return nil, ErrApprovalAbsent
	}
	for i, rule := range r.Rules {
		if !rule.valid() {
			return nil, ErrApprovalStale
		}
		for _, prior := range r.Rules[:i] {
			if prior.Profile == rule.Profile && prior.Report == rule.Report && slices.Equal(prior.Argv, rule.Argv) {
				return nil, ErrApprovalStale
			}
		}
	}
	return encodeScope(r)
}

// DecodeTransfer accepts only the versioned canonical section. A successful
// decode alone proves neither installation nor permission.
func DecodeTransfer(data []byte) (TransferRestrictions, error) {
	if len(data) == 0 {
		return TransferRestrictions{}, ErrApprovalAbsent
	}
	return decodeCanonical[TransferRestrictions](data)
}

// Preserve the verified selector and members across copies of a mutable manifest.
type transferRelease struct{ commit, descriptor, digest string }

func (m ToolManifest) transferDigest() (string, error) {
	pin, err := component(TransferVersion, []any{toolSelector{m.System, m.Lock, m.Entry}, m.Members, sum(m.Transfer)})
	if err != nil {
		return "", err
	}
	return pin.Sha256, nil
}

// SelectTransfer requires a fresh ReleasedTools result. Recheck the member
// contract before selecting the exact vector and report role.
func (m ToolManifest) SelectTransfer(pins *fv.FleetPins, argv []string, report string) (TransferRule, error) {
	if _, err := m.Select(pins); err != nil {
		return TransferRule{}, err
	}
	restrictions, err := DecodeTransfer(m.Transfer)
	if err != nil {
		return TransferRule{}, err
	}
	digest, err := m.transferDigest()
	if err != nil || digest != m.transferRelease.digest {
		return TransferRule{}, ErrApprovalStale
	}
	for _, rule := range restrictions.Rules {
		if rule.Profile == pins.Profile && slices.Equal(rule.Argv, argv) && rule.Report == report {
			return rule, nil
		}
	}
	return TransferRule{}, ErrApprovalAbsent
}

// TransferFacts is the protected job's selection. ProfileSHA256 covers the
// complete resolved profile. Only its selected capabilities travel alongside
// the command, whose pins already identify the installed catalog.
type TransferFacts struct {
	ProfileSHA256      string
	Capabilities       fleet.Capabilities
	Report             string
	Redaction          string
	RestrictionsSHA256 string
}

func (f TransferFacts) valid(out fleet.Outputs) bool {
	return (f.Redaction == RedactionLocal || f.Redaction == RedactionNone) &&
		(f.Report == "" || slices.Contains(out.Paths, f.Report)) && withinOutputs(out, out) && allows(out.Return, out.Dump)
}

// TransferOccurrence uses a separate transcript so legacy consumers cannot
// silently discard obligations. Scope retains per-use pins and output bounds.
type TransferOccurrence struct {
	Protocol string
	Command  CommandProjection
	Facts    TransferFacts
}

// Canonical binds the additions to the complete existing attempt transcript.
func (occ TransferOccurrence) Canonical() ([]byte, error) {
	if occ.Protocol != TransferProtocol {
		return nil, ErrApprovalPeer
	}
	cmd, facts := occ.Command, occ.Facts
	if _, err := cmd.Canonical(); err != nil {
		return nil, err
	}
	if !facts.valid(cmd.Scope.Outputs) ||
		!lowerHex(facts.ProfileSHA256, digestLength) || !lowerHex(facts.RestrictionsSHA256, digestLength) ||
		facts.Capabilities.Platform == "" || len(cmd.Scope.Objects) == 0 ||
		(cmd.Comparison != noComparison && !lowerHex(cmd.Comparison, commitLength)) ||
		!lowerHex(cmd.Pins.CodeRevision.Commit, commitLength) ||
		!lowerHex(cmd.Pins.Declaration.Commit, commitLength) {
		return nil, ErrApprovalStale
	}
	return encodeScope(occ)
}

// VerifiedTransfer is a snapshot for local reconstruction only.
type VerifiedTransfer struct{ canonical string }

// Occurrence returns a fresh copy, never a mutable alias to the proof.
func (v VerifiedTransfer) Occurrence() (TransferOccurrence, error) {
	if v.canonical == "" {
		return TransferOccurrence{}, ErrApprovalAbsent
	}
	return decodeCanonical[TransferOccurrence]([]byte(v.canonical))
}

// TransferInstallation is local only. Load tools from the accepted runtime
// for the exact deployment and resolve the catalog from installed authority.
type TransferInstallation struct {
	Tools   ToolManifest
	Catalog fleet.Catalog
}

// TransferJob comes from the protected job or authenticated selected profile
// reader. Private occurrence fields never enter TransferOccurrence.
type TransferJob struct {
	Profile    fleet.Profile
	Report     string
	Occurrence Occurrence
}

// Select joins the protected, independently resolved profile with installed
// restrictions. Call only after checking the private job and command for secrets.
func (i TransferInstallation) Select(cmd CommandProjection, job TransferJob) (TransferFacts, error) {
	profile, report := job.Profile, job.Report
	if _, err := cmd.Canonical(); err != nil {
		return TransferFacts{}, err
	}
	if len(cmd.Scope.Objects) == 0 {
		return TransferFacts{}, ErrApprovalAbsent
	}
	rule, err := i.Tools.restrictedRule(cmd.Installation.Deployment, cmd.Pins, cmd.Argv, report, cmd.Scope.Outputs)
	if err != nil {
		return TransferFacts{}, err
	}
	policy := PolicyDeployment{Catalog: i.Catalog}
	_, catalog, err := policy.Pins()
	if err != nil {
		return TransferFacts{}, err
	}
	if !proto.Equal(catalog, cmd.Pins.Capabilities) || !policy.supports(profile) || !job.matches(cmd) ||
		!rule.accepts(cmd, job, i.Tools.Members) {
		return TransferFacts{}, ErrApprovalStale
	}
	digest, err := component("transfer-profile-v1", profile)
	if err != nil {
		return TransferFacts{}, err
	}
	return TransferFacts{digest.Sha256, profile.Capabilities, report, rule.Redaction, sum(i.Tools.Transfer)}, nil
}

func (j TransferJob) matches(cmd CommandProjection) bool {
	profile := j.Profile
	tool := profile.Toolchain
	job := ApprovedOccurrence{Occurrence: j.Occurrence}
	comparison := j.Occurrence.Checkout.Comparison
	if comparison == "" {
		comparison = noComparison
	}
	return comparison == cmd.Comparison && job.Source.BaseCommit == job.Checkout.Comparison &&
		job.allowsCommand(&fv.FleetRequest{Argv: cmd.Argv}) &&
		slices.Equal(profile.Argv, cmd.Argv) && slices.Contains(profile.Routes, cmd.Route) &&
		tool.Lock == cmd.Pins.LockPath && tool.LockSHA256 == cmd.Pins.LockSha256 && tool.Entry == cmd.Pins.ToolEntry &&
		withinOutputs(cmd.Scope.Outputs, profile.Outputs) && withinOutputs(profile.Outputs, cmd.Scope.Outputs)
}

func (r TransferRule) accepts(cmd CommandProjection, job TransferJob, members []ObjectPin) bool {
	work := Work{Profile: job.Profile}
	work.Binding.Selection.CodeCommit = cmd.Pins.CodeRevision.Commit
	work.Binding.Selection.Edits = job.Occurrence.Edits
	work.Binding.Checkout.Comparison = job.Occurrence.Checkout.Comparison
	source, tools := splitObjects(cmd.Scope.Objects)
	for _, pin := range source {
		if !slices.Contains(r.Uses, pin.Use) || !lowerHex(pin.SHA256, digestLength) || !work.includes(pin) {
			return false
		}
		if pin.Use == ft.Code && (pin.Kind != blobKind || pin.Path == "") {
			return false
		}
	}
	if len(tools) == 0 {
		return true
	}
	if !slices.Contains(r.Uses, ToolMaterial) || len(tools) != len(members) {
		return false
	}
	for idx, pin := range tools {
		if !work.includes(pin) {
			return false
		}
		pin.Commit = ""
		if pin != members[idx] {
			return false
		}
	}
	return true
}

// TransferObserver may report availability before a grant. Its input and
// result carry no job, material, evaluation request or execution authority.
type TransferObserver interface {
	ObserveTransfer(context.Context, DeploymentID) error
}

// TransferVerifier observes installation separately from disclosure. Journal
// must supply the complete independently authenticated transfer transcript
// and current grant. Resolve reads the selected profile from verified local
// sources by job identity. Neither lookup may trust the incoming facts.
type TransferVerifier struct {
	Scope     ScopeVerifier
	Installed func(context.Context, DeploymentID) (TransferInstallation, error)
	Resolve   func(context.Context, string) (TransferJob, error)
}

// Verify reuses the full grant and installation checks. A verified selection
// still requires local limits, redaction material and Site.Current at use.
func (s TransferVerifier) Verify(ctx context.Context, data []byte) (VerifiedTransfer, error) {
	if s.Installed == nil || s.Resolve == nil {
		return VerifiedTransfer{}, ErrApprovalAbsent
	}
	occ, err := decodeCanonical[TransferOccurrence](data)
	if err != nil {
		return VerifiedTransfer{}, err
	}
	cmd := occ.Command
	transcript := string(data)
	if _, err = s.Scope.verify(
		ctx,
		cmd,
		func(expected, _ []byte) bool { return string(expected) == transcript },
	); err != nil {
		return VerifiedTransfer{}, err
	}
	local, err := s.Installed(ctx, cmd.Installation.Deployment)
	if err != nil {
		return VerifiedTransfer{}, err
	}
	job, err := s.Resolve(ctx, cmd.JobSHA256)
	if err != nil {
		return VerifiedTransfer{}, err
	}
	facts, err := local.Select(cmd, job)
	if err != nil {
		return VerifiedTransfer{}, err
	}
	occ.Facts = facts
	expected, err := occ.Canonical()
	if err != nil || ctx.Err() != nil || string(expected) != transcript {
		return VerifiedTransfer{}, ErrApprovalStale
	}
	return VerifiedTransfer{transcript}, nil
}

// TransferSite must resolve host mappings and redactions locally, intersect
// release, job and local limits, and refuse any missing obligation.
type TransferSite interface {
	ReconstructTransfer(context.Context, VerifiedTransfer) (SiteWork, error)
}
