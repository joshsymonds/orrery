package fleetinstall

import (
	"context"
	"errors"
	"path"
	"path/filepath"
	"reflect"
	"slices"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetinventory"
	"github.com/joshsymonds/orrery/internal/fleettransport"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// Rule is protected installation data, never read from the worktree.
// Diagnostic is only used for approved commands without a declaration.
type Rule struct {
	Done            bool          `json:"done,omitempty"`
	Transfer        *TransferRule `json:"transfer,omitempty"`
	Argv            []string
	Profile, Report string
	Limits          Limits
	Diagnostic      fleet.Profile
}

// Project binds a repository at one authenticated origin. Project declarations
// pin their approved blob digest across code revisions. Installed declarations
// additionally require a release in the delivery journal.
type Project struct {
	Revisions                                map[string]string `json:"revisions,omitempty"`
	Origin                                   fleet.Authority
	Repository, CommonDir, DeclarationSHA256 string
	Source                                   fleetv1.FleetSource
	Release                                  store.FleetRelease
	Rules                                    []Rule
}

// PolicyDeployment is the common versioned policy installed at both ends.
// Local device nodes, paths and connections are supplied separately.
type PolicyDeployment struct {
	Projects []Project
	Catalog  fleet.Catalog
}

// Pins computes the component identities consumed by inventory and the owner.
func (d PolicyDeployment) Pins() (policy, catalog *fleetv1.FleetComponent, err error) {
	policy, err = component("work-policy-v1", d.Projects)
	if err != nil {
		return nil, nil, err
	}
	catalog, err = component("capabilities-v1", d.Catalog)
	return policy, catalog, err
}

// Project selects exactly one authenticated repository.
func (d PolicyDeployment) Project(origin fleet.Authority, repo string) (Project, error) {
	var found []Project
	for _, p := range d.Projects {
		if p.Repository == repo && p.Origin.Name == origin.Name {
			found = append(found, p)
		}
	}
	if len(found) != 1 || !filepath.IsAbs(repo) || !filepath.IsAbs(found[0].CommonDir) ||
		!fleetinventory.SameBinding(found[0].Origin, origin) || !origin.OriginPC {
		return Project{}, errors.New("missing or ambiguous authenticated repository")
	}
	return found[0].validated()
}

func (p Project) validated() (Project, error) {
	switch p.Source {
	case fleetv1.FleetSource_FLEET_SOURCE_INSTALLED:
		if p.Release.Repository != p.Repository || p.Release.Commit == "" || p.DeclarationSHA256 == "" {
			return Project{}, errors.New("missing installed release")
		}
	case fleetv1.FleetSource_FLEET_SOURCE_PROJECT:
		if p.Release != (store.FleetRelease{}) || p.DeclarationSHA256 == "" {
			return Project{}, errors.New("ambiguous project declaration")
		}
	case fleetv1.FleetSource_FLEET_SOURCE_LEGACY_ORIGIN_ONLY:
		if p.Release != (store.FleetRelease{}) || p.DeclarationSHA256 != "" {
			return Project{}, errors.New("ambiguous origin diagnostic")
		}
	default:
		return Project{}, errors.New("unknown declaration provenance")
	}
	return p, nil
}

// Select refuses unknown and ambiguous vectors, including diagnostic fallback.
func (p Project) Select(argv []string) (Rule, error) {
	var matches []Rule
	for _, r := range p.Rules {
		if slices.Equal(argv, r.Argv) {
			matches = append(matches, r)
		}
	}
	legacy := p.Source == fleetv1.FleetSource_FLEET_SOURCE_LEGACY_ORIGIN_ONLY
	if len(matches) != 1 || (matches[0].Profile == "") != legacy {
		return Rule{}, errors.New("missing or ambiguous authorized command")
	}
	return matches[0], nil
}

// Job is read by occurrence from protected work state, never from a manifest.
type Job struct {
	// Cold builders may receive preparation grants for these exact inputs.
	ColdBuilders     map[string]string
	PreparationRoute fleet.Route
	Production       *BuildReceipt
	Preparing        bool
	ClosureSHA256    string
	BuildDigest      string
	PreparationInput string
	Binding          fleet.Binding
	Source           fleettransport.SourceInputs
	Scope            Scope
}

// Work is a freshly revalidated occurrence.
type Work struct {
	Job
	Rule       Rule
	Profile    fleet.Profile
	Request    *fleetv1.FleetRequest
	Resolution fleet.Resolution
}

func (d PolicyDeployment) supports(p fleet.Profile) bool {
	a, k := p.Capabilities, d.Catalog
	return slices.Contains(k.Platforms, a.Platform) && slices.Contains(k.Entries, p.Toolchain.Entry) &&
		subset(a.Tools, k.Tools) && (a.GPU == "" || slices.Contains(k.GPUs, a.GPU)) &&
		(a.ICD == "" || slices.Contains(k.ICDs, a.ICD)) && (a.Fork == "" || slices.Contains(k.Forks, a.Fork))
}

// Resolve joins a fresh authenticated Git read to the durable request.
// Source and command checks precede all endpoint lookup.
func (d PolicyDeployment) Resolve(ctx context.Context, origin fleet.Authority, job Job, git fleet.LocalResolver,
	request *fleetv1.FleetRequest) (Work, error) {
	binding := job.Binding
	project, err := d.Project(origin, binding.Selection.Repository)
	if err != nil {
		return Work{}, err
	}
	rule, err := project.Select(binding.Argv)
	if err != nil {
		return Work{}, err
	}
	if !d.bound(origin, binding, project, rule) {
		return Work{}, errors.New("changed work, origin or policy pins")
	}
	resolved, err := git.Resolve(ctx, binding.Selection)
	if err != nil {
		return Work{}, errors.New("stale code, command or declaration")
	}
	return d.resolveProfile(job, project, rule, resolved, request)
}

func (d PolicyDeployment) bound(origin fleet.Authority, binding fleet.Binding, project Project, rule Rule) bool {
	policy, catalog, err := d.Pins()
	selection, checkout := binding.Selection, binding.Checkout
	return err == nil && proto.Equal(policy, binding.Policy) && proto.Equal(catalog, binding.Capabilities) &&
		checkout.Host == origin.Name && checkout.BootID == origin.BootID && checkout.Mapping == origin.Mapping &&
		proto.Equal(
			origin.Machine,
			binding.Origin,
		) && selection.CommonDir == project.CommonDir && selection.InstalledCommit == project.Release.Commit &&
		selection.RequiredSource == project.Source && selection.RequiredProfile == rule.Profile
}

func (d PolicyDeployment) resolveProfile(
	job Job,
	project Project,
	rule Rule,
	resolved fleet.Resolution,
	request *fleetv1.FleetRequest,
) (Work, error) {
	binding := job.Binding
	fresh, profile, err := resolved.BindApprovedProfile(binding)
	if err != nil || !proto.Equal(fresh, request) || fresh.Pins.Declaration.GetSha256() != project.DeclarationSHA256 {
		return Work{}, errors.New("stale code, command or declaration")
	}
	if rule.Profile == "" {
		profile = rule.Diagnostic
		if !diagnostic(profile, binding, resolved) {
			return Work{}, errors.New("invalid origin diagnostic")
		}
	} else {
		profile.Toolchain.LockSHA256 = fresh.Pins.LockSha256
	}
	if !d.supports(profile) {
		return Work{}, errors.New("unsupported command capabilities")
	}
	return Work{job, rule, profile, fresh, resolved}, nil
}

func diagnostic(profile fleet.Profile, binding fleet.Binding, resolved fleet.Resolution) bool {
	return resolved.Manifest == nil && slices.Equal(profile.Argv, binding.Argv) &&
		profile.Locality == fleet.LocalityOrigin &&
		len(binding.Files) == 0 && len(profile.Inputs.Portable)+len(profile.Inputs.SiteBound) == 0 &&
		profile.Outputs.Return != fleet.DeliveryReturn &&
		profile.Outputs.Dump != fleet.DeliveryReturn
}

// CheckSource performs disclosure checks before opening any route.
func (w Work) CheckSource(ctx context.Context, git fleet.LocalResolver, policy fleettransport.Policy) error {
	if w.Rule.Profile == "" {
		return nil
	}
	if policy.AllowSource == nil || w.Source.BaseCommit != w.Binding.Checkout.Comparison {
		return errors.New("changed comparison authority")
	}
	if err := w.explicit(ctx, policy); err != nil {
		return err
	}
	s := w.Binding.Selection
	_, err := git.Snapshot(ctx, fleet.SnapshotRequest{Selection: s, Tree: w.Profile.Tree,
		BaseCommit: w.Binding.Checkout.Comparison, Approve: func(ctx context.Context, o fleet.SnapshotObject) error {
			use := fleettransport.Comparison
			if o.Kind == blobKind && o.Commit == s.CodeCommit {
				use = fleettransport.Code
			}
			return policy.AllowSource(ctx, fleettransport.Material{Use: use, Object: o})
		}})
	if err != nil {
		return errors.New("source or comparison disclosure refused")
	}
	return nil
}

func (w Work) explicit(ctx context.Context, policy fleettransport.Policy) error {
	inputs := []struct {
		use   fleettransport.MaterialUse
		files []fleettransport.FileData
	}{
		{fleettransport.WorkingEdit, w.Source.Edits}, {fleettransport.Portable, w.Source.Portable},
	}
	count := len(w.Source.Edits)
	for _, edit := range w.Binding.Selection.Edits {
		if edit.Deleted {
			count++
			obj := fleet.SnapshotObject{Path: path.Join(w.Profile.Tree, edit.Path)}
			if policy.AllowSource(ctx, fleettransport.Material{Use: fleettransport.WorkingEdit, Object: obj}) != nil {
				return errors.New("unauthorized deletion")
			}
		}
	}
	if count != len(w.Binding.Selection.Edits) || len(w.Source.Portable) != len(w.Profile.Inputs.Portable) {
		return errors.New("incomplete explicit inputs")
	}
	for _, input := range inputs {
		seen := make(map[string]bool)
		for _, file := range input.files {
			obj := fleet.SnapshotObject{
				Path: path.Join(w.Profile.Tree, file.Path),
				Mode: file.Mode,
				Kind: blobKind,
				Data: file.Data,
			}
			if !fleet.ValidSnapshotPath(file.Path) || seen[file.Path] ||
				policy.AllowSource(ctx, fleettransport.Material{Use: input.use, Object: obj}) != nil {
				return errors.New("unauthorized explicit input")
			}
			seen[file.Path] = true
		}
	}
	return nil
}

// SiteWork is read from protected destination state. Resolution is the
// independently installed declaration and approved job pins, never a manifest.
type SiteWork struct {
	passive bool
	fixed   *CommandProjection
	spot    *SpotRecord
	// reviewed is the immutable copy BindFixedReviewed verified for a fixed final reviewed occurrence. Only that binding
	// writes it, and it is never set from a caller's value.
	reviewed *fleettransport.ReviewedPermission
	// BuildBinding commits to private origin selectors omitted from the wire.
	BuildBinding string
	BuildLimits  Limits // private job disclosure approval, independent of local limits
	Deployment   PolicyDeployment
	Origin       fleet.Authority
	Job          Job
	Resolution   fleet.Resolution
	Local        LocalPolicy
	Candidate    fleet.Candidate
	Endpoint     fleettransport.Endpoint
	// ReviewedOutputs is the released rule's reviewed ceiling for this selection. Nil is ordinary work. It only
	// restricts a reviewed binding and never grants permission.
	ReviewedOutputs []fleettransport.ReviewedOutput
}

type siteGrantKey struct{}

// GrantSite restricts reads to the grant supplied by Current. A bare request
// identifier cannot authorize reconstruction.
func GrantSite(read func(context.Context, fleettransport.Grant, fleet.Route) (SiteWork, error)) Site {
	return Site{Read: func(ctx context.Context, id string, route fleet.Route) (SiteWork, error) {
		grant, ok := ctx.Value(siteGrantKey{}).(fleettransport.Grant)
		if !ok || id == "" || grant.Request.GetRequestId() != id || read == nil {
			return SiteWork{}, errors.New("missing site grant")
		}
		return read(ctx, grant, route)
	}}
}

// Site rebuilds destination authorization without trusting controller policy.
type Site struct {
	Publication func(context.Context, *fleetv1.FleetRequest, *SiteWork) error
	Read        func(context.Context, string, fleet.Route) (SiteWork, error)
	// Reviewed is nil for ordinary work. When set, Current consults it after
	// the local destination, work and policy checks, so reviewed permission is
	// only ever derived from this Site's own protected reads.
	Reviewed *ReviewedSources
}

func (site *SiteWork) work(req *fleetv1.FleetRequest) (Work, error) {
	if site.fixed != nil {
		return site.fixedWork(req)
	}
	binding := site.Job.Binding
	project, err := site.Deployment.Project(site.Origin, binding.Selection.Repository)
	if err != nil {
		return Work{}, err
	}
	rule, err := project.Select(binding.Argv)
	if err != nil || !site.Deployment.bound(site.Origin, binding, project, rule) {
		return Work{}, errors.New("changed destination approval")
	}
	return site.Deployment.resolveProfile(site.Job, project, rule, site.Resolution, req)
}

func (site *SiteWork) matches(grant fleettransport.Grant, route fleet.Route) bool {
	if site.fixed != nil && !fleettransport.MatchesGrant(site.fixed.Fence, grant) {
		return false
	}
	candidate, host := site.Candidate, site.Endpoint.Worker
	lease := grant.Lease.GetLease()
	return !site.passive && fleetinventory.Pinned(host) && candidate.RequestID == grant.Request.RequestId &&
		candidate.Route == route && slices.Contains(candidate.Profile.Routes, route) &&
		proto.Equal(candidate.Origin, grant.Request.Origin) && proto.Equal(candidate.Destination, host.Machine) &&
		proto.Equal(lease.GetMachine(), host.Machine) && slices.Equal(candidate.DeviceIDs, lease.GetDeviceIds())
}

func (site *SiteWork) grantedWork(ctx context.Context, grant fleettransport.Grant) (Work, error) {
	if site.spot != nil {
		return site.spot.verifiedWork(ctx, grant, *site)
	}
	return site.work(grant.Request)
}

// Current rebuilds local authorization for every phase.
func (s Site) Current(
	ctx context.Context,
	grant fleettransport.Grant,
	route fleet.Route,
) (fleettransport.Access, error) {
	if s.Read == nil || grant.Request.GetRequestId() == "" {
		return fleettransport.Access{}, errors.New("missing local authority")
	}
	site, err := s.Read(context.WithValue(ctx, siteGrantKey{}, grant), grant.Request.RequestId, route)
	if err != nil || ctx.Err() != nil || !site.matches(grant, route) {
		return fleettransport.Access{}, errors.New("local destination changed")
	}
	if s.Publication != nil && len(site.BuildLimits.Tools) > 0 {
		if publicationErr := s.Publication(ctx, grant.Request, &site); publicationErr != nil {
			return fleettransport.Access{}, publicationErr
		}
	}
	work, err := site.grantedWork(ctx, grant)
	if err != nil || !reflect.DeepEqual(site.Candidate.Profile, work.Profile) {
		return fleettransport.Access{}, errors.New("local work changed")
	}
	policy, err := site.grantedPolicy(work, grant)
	if err != nil {
		return fleettransport.Access{}, err
	}
	access := fleettransport.Access{Candidate: site.Candidate, Endpoint: site.Endpoint, Policy: policy}
	if site.reviewed != nil {
		// A bound fixed permission and independent ReviewedSources would be two sources of permission.
		if s.Reviewed != nil {
			return fleettransport.Access{}, fleettransport.ErrReviewedPermission
		}
		permission := *site.reviewed
		access.Reviewed = &permission
		return access, nil
	}
	if s.Reviewed == nil {
		return access, nil
	}
	return s.Reviewed.Apply(ctx, grant, route, access)
}

func (site *SiteWork) grantedPolicy(work Work, grant fleettransport.Grant) (fleettransport.Policy, error) {
	policy, err := work.Policy(site.Endpoint.Worker, site.Local)
	if err != nil {
		return fleettransport.Policy{}, err
	}
	if site.spot != nil {
		// The signed project key was derived with the private repository and
		// common directory. The owner cannot recompute it from logical paths.
		policy.Tool.Project = work.Binding.Selection.Repository
	}
	policy.ReviewedOutputs = slices.Clone(site.ReviewedOutputs)
	if toolErr := work.localTools(grant, &policy); toolErr != nil {
		return fleettransport.Policy{}, toolErr
	}
	for _, id := range site.Candidate.DeviceIDs {
		if len(policy.Devices[id]) == 0 {
			return fleettransport.Policy{}, errors.New("device outside local scope")
		}
	}
	return policy, nil
}

const blobKind = "blob"

// BuildEvidence is the eligible builder's result, separate from both the
// copied store and the work's disclosure grants.
type BuildEvidence struct {
	Builder       FixedBinding
	Inputs        BuildInputs
	Members       []ObjectPin
	ClosureSHA256 string
}

// Digest binds the independent build receipt to the exact release and occurrence.
// Keep it under service custody outside the project and export cache.
func (e BuildEvidence) Digest(req *fleetv1.FleetRequest, runtime Runtime, binding fleet.Binding) (string, error) {
	data, err := proto.MarshalOptions{Deterministic: true}.Marshal(req)
	if err != nil {
		return "", errors.New("invalid build request")
	}
	pin, err := component(
		"build-v1",
		[]any{"build-v1", data, runtime, binding.Checkout, binding.Selection, binding.Files, e},
	)
	if err != nil {
		return "", err
	}
	return pin.Sha256, nil
}

// Verify checks independently authenticated build evidence. It confers no
// disclosure rights. Scope, deployment and destination must all agree.
func (e BuildEvidence) Verify(
	req *fleetv1.FleetRequest,
	runtime Runtime,
	binding fleet.Binding,
	expected string,
) error {
	digest, err := e.Digest(req, runtime, binding)
	inputs := e.Inputs
	if err != nil || !e.Builder.Valid() || digest != expected || runtime.Commit == "" || req.GetRequestId() == "" ||
		req.GetPins().GetToolEntry() == "" || !lowerHex(req.GetPins().GetLockSha256(), digestLength) ||
		!lowerHex(inputs.NixSHA256, digestLength) || !lowerHex(e.ClosureSHA256, digestLength) || len(e.Members) == 0 {
		return errors.New("missing or substituted build evidence")
	}
	return inputs.verifyRoots()
}

func (inputs BuildInputs) verifyRoots() error {
	for _, root := range slices.Concat([]string{inputs.Nix, inputs.Bash, inputs.Devenv, inputs.Coreutils}, inputs.Requisites) {
		if inputs.Store[root] == "" {
			return errors.New("missing approved build root")
		}
	}
	for root, hash := range inputs.Store {
		if !storeName(root) || !lowerHex(hash, digestLength) {
			return errors.New("invalid approved NAR")
		}
	}
	return nil
}

// IsolatedBuild runs evaluation through the authenticated build service.
// The controller has no local evaluation fallback.
type IsolatedBuild func(context.Context, string, Runtime, BuildInputs) error

// Exports connects the isolated evaluator to the checked export service.
func (build IsolatedBuild) Exports(services ExportServices) (*Exporter, error) {
	exporter, err := NewExports(services)
	if err != nil {
		return nil, err
	}
	if build == nil {
		return nil, errors.New("missing eligible build service")
	}
	exporter.build = build
	return exporter, nil
}

// ScopeFor pins only approved uses from authenticated work. The declaration
// selects the tree but cannot authorize any path in it.
func (w Work) ScopeFor(ctx context.Context, git fleet.LocalResolver, grant Limits, members []ObjectPin) (Scope, error) {
	if w.Rule.Transfer != nil && (len(grant.Objects) == 0 || !w.matchesTransfer(*w.Rule.Transfer) ||
		!equalBuild(grant.Outputs, w.Profile.Outputs) || len(grant.Devices) != 0) {
		return Scope{}, ErrApprovalStale
	}
	scope := Scope{Outputs: grant.Outputs, Devices: slices.Clone(grant.Devices)}
	grantAllows, ruleAllows := grant.checker(), w.Rule.checker()
	add := func(pin ObjectPin) error {
		if !w.includes(pin) || !grantAllows(pin) || !ruleAllows(pin) {
			return errors.New("material outside authorized work")
		}
		scope.Objects = append(scope.Objects, pin)
		return nil
	}
	for _, member := range members {
		if member.Use != ToolMaterial || add(member) != nil {
			return Scope{}, errors.New("build member outside authorized work")
		}
	}
	err := w.CheckSource(
		ctx,
		git,
		fleettransport.Policy{
			AllowSource: func(_ context.Context, m fleettransport.Material) error { return add(PinMaterial(m)) },
		},
	)
	if err != nil {
		return Scope{}, err
	}
	if w.Rule.Transfer != nil && !slices.Equal(scope.Objects[len(members):], grant.Objects) {
		return Scope{}, ErrApprovalStale
	}
	return scope, nil
}

func (w Work) localTools(grant fleettransport.Grant, policy *fleettransport.Policy) error {
	if policy.Tool.Entry != lockedToolEntry {
		return nil
	}
	// Only a verified published generation is usable. Never import a
	// provisioner-provided directory as a fallback for managed delivery.
	policy.Tool.LockedSource = ""
	switch {
	case w.PreparationInput != "":
		policy.BuildInput = w.PreparationInput
	case w.Production != nil && fleettransport.MatchesGrant(w.Production.Production.Fence, grant):
		policy.BuildInput = w.Production.Production.Scope.BindingSHA256
	case w.ClosureSHA256 == "":
		binding, bindErr := component("binding-v1", w.Binding)
		if bindErr != nil {
			return bindErr
		}
		policy.BuildInput = binding.Sha256
	}
	if policy.Tool.ClosureSHA256 == "" {
		policy.Tool.ClosureSHA256 = w.ClosureSHA256
	}
	if w.ClosureSHA256 != "" && policy.Tool.ClosureSHA256 != w.ClosureSHA256 {
		return errors.New("changed local closure")
	}
	return nil
}
