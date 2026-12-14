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
	Argv            []string
	Profile, Report string
	Limits          Limits
	Diagnostic      fleet.Profile
}

// Project binds a repository at one authenticated origin. Project declarations
// pin their approved blob digest across code revisions. Installed declarations
// additionally require a release in the delivery journal.
type Project struct {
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
	Binding fleet.Binding
	Source  fleettransport.SourceInputs
	Scope   Scope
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
	Deployment PolicyDeployment
	Origin     fleet.Authority
	Job        Job
	Resolution fleet.Resolution
	Local      LocalPolicy
	Candidate  fleet.Candidate
	Endpoint   fleettransport.Endpoint
}

// Site rebuilds destination authorization without trusting controller policy.
type Site struct {
	Read func(context.Context, string, fleet.Route) (SiteWork, error)
}

func (site SiteWork) work(req *fleetv1.FleetRequest) (Work, error) {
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

func (site SiteWork) matches(grant fleettransport.Grant, route fleet.Route) bool {
	candidate, host := site.Candidate, site.Endpoint.Worker
	lease := grant.Lease.GetLease()
	return fleetinventory.Pinned(host) && candidate.RequestID == grant.Request.RequestId &&
		candidate.Route == route && slices.Contains(candidate.Profile.Routes, route) &&
		proto.Equal(candidate.Origin, grant.Request.Origin) && proto.Equal(candidate.Destination, host.Machine) &&
		proto.Equal(lease.GetMachine(), host.Machine) && slices.Equal(candidate.DeviceIDs, lease.GetDeviceIds())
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
	site, err := s.Read(ctx, grant.Request.RequestId, route)
	if err != nil || ctx.Err() != nil || !site.matches(grant, route) {
		return fleettransport.Access{}, errors.New("local destination changed")
	}
	work, err := site.work(grant.Request)
	if err != nil || !reflect.DeepEqual(site.Candidate.Profile, work.Profile) {
		return fleettransport.Access{}, errors.New("local work changed")
	}
	policy, err := work.Policy(site.Endpoint.Worker, site.Local)
	if err != nil {
		return fleettransport.Access{}, err
	}
	for _, id := range site.Candidate.DeviceIDs {
		if len(policy.Devices[id]) == 0 {
			return fleettransport.Access{}, errors.New("device outside local scope")
		}
	}
	return fleettransport.Access{Candidate: site.Candidate, Endpoint: site.Endpoint, Policy: policy}, nil
}

const blobKind = "blob"
