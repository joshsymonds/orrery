package main

import (
	"context"
	"errors"
	"reflect"
	"slices"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetinstall"
	"github.com/joshsymonds/orrery/internal/fleetinventory"
	"github.com/joshsymonds/orrery/internal/fleettransport"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

// ReleasePolicy reads protected deployment and occurrence state. Origin
// returns the authenticated host connection together with its measured identity.
// Topology is passive and must return privately owned data on each read.
type ReleasePolicy struct {
	Store      *store.Store
	Deployment func(context.Context) (fleetinstall.Deployment, string, error)
	Origin     func(context.Context, string) (fleet.Authority, hostexec.Host, error)
	Job        func(context.Context, string) (fleetinstall.Job, error)
	Topology   func(context.Context, string) ([]fleetinventory.Path, []PolicyEndpoint, error)
	Intent     func(context.Context, *wire.Fence) (fleettransport.Intent, error)
}

// PolicyEndpoint keeps connection authentication and site limits private.
type PolicyEndpoint struct {
	Route fleetinstall.RouteBinding
	Local fleetinstall.LocalPolicy
}

type releaseReader struct {
	ReleasePolicy
	runtime fleetinstall.VerifyRuntime
	exports fleetinstall.Exports
}

type releasedOrigin struct {
	enginehost.FleetOrigin
	deployment fleetinstall.Deployment
	runtime    fleetinstall.Runtime
	git        fleet.LocalResolver
}

func (r releaseReader) read(ctx context.Context, name, repo string) (releasedOrigin, error) {
	d, commit, err := r.Deployment(ctx)
	if err != nil || commit == "" {
		return releasedOrigin{}, errors.New("missing deployment provenance")
	}
	a, host, err := r.Origin(ctx, name)
	if err != nil || a.Name != name || fleetinstall.Missing(host) {
		return releasedOrigin{}, errors.New("unauthenticated origin")
	}
	project, err := d.Project(a, repo)
	if err != nil {
		return releasedOrigin{}, err
	}
	if project.Release.Commit != "" {
		if err = r.Store.VerifyFleetRelease(ctx, project.Release); err != nil {
			return releasedOrigin{}, err
		}
	}
	runtime, err := r.runtime(ctx, commit)
	if err != nil || runtime.Commit != commit || runtime.Pins.Runner == nil {
		return releasedOrigin{}, errors.New("changed installation runtime")
	}
	policy, catalog, err := d.Pins()
	if err != nil || !proto.Equal(policy, runtime.Pins.Policy) || !proto.Equal(catalog, runtime.Pins.Capabilities) {
		return releasedOrigin{}, errors.New("changed policy or capability catalog")
	}
	origin := enginehost.FleetOrigin{Authority: a, CommonDir: project.CommonDir, InstalledCommit: project.Release.Commit,
		RequiredSource: project.Source, Policy: policy, Capabilities: catalog, Runner: runtime.Pins.Runner, Reports: make(map[string]string)}
	for _, rule := range project.Rules {
		origin.Reports[rule.Profile] = rule.Report
	}
	origin.Required = func(argv []string) string {
		rule, selectErr := project.Select(argv)
		if selectErr != nil {
			return ""
		}
		return rule.Profile
	}
	origin.Authorize = func(req *fleetv1.FleetRequest) error {
		rule, selectErr := project.Select(req.Argv)
		if selectErr != nil || req.Pins.Profile != rule.Profile || req.Pins.Source != project.Source ||
			req.Pins.Declaration.GetSha256() != project.DeclarationSHA256 {
			return errors.New("unauthorized vector or declaration")
		}
		return nil
	}
	return releasedOrigin{origin, d, runtime, fleet.OnOrigin(host)}, nil
}

func (r releaseReader) work(ctx context.Context, id string) (releasedOrigin, fleetinstall.Work, error) {
	job, err := r.Job(ctx, id)
	b := job.Binding
	if err != nil || id == "" || b.RequestID != id {
		return releasedOrigin{}, fleetinstall.Work{}, errors.New("missing authorized work")
	}
	o, err := r.read(ctx, b.Checkout.Host, b.Selection.Repository)
	if err != nil {
		return releasedOrigin{}, fleetinstall.Work{}, err
	}
	h, err := r.Store.ReadFleetHistory(ctx, id)
	if err != nil || !proto.Equal(o.Runner, b.Runner) {
		return releasedOrigin{}, fleetinstall.Work{}, errors.New("missing request or changed runner")
	}
	if b.Selection.RequiredProfile == "" {
		job.Binding.Selection.RequiredProfile = o.Required(b.Argv)
	}
	w, err := o.deployment.Resolve(ctx, o.Authority, job, o.git, h.Request)
	return o, w, err
}

func (r releaseReader) inventory(ctx context.Context, id string) (fleetinventory.Installation, []PolicyEndpoint, error) {
	o, w, err := r.work(ctx, id)
	if err != nil {
		return fleetinventory.Installation{}, nil, err
	}
	paths, sites, err := r.Topology(ctx, id)
	if err != nil {
		return fleetinventory.Installation{}, nil, errors.New("missing protected topology")
	}
	in := fleetinventory.Installation{Request: w.Request, Resolution: w.Resolution, Pins: o.runtime.Pins,
		Catalog: o.deployment.Catalog, Outputs: w.Profile.Outputs, Paths: paths}
	if w.Rule.Profile == "" {
		in.OriginProfile = w.Profile
	}
	for i := range sites {
		site := &sites[i]
		ep := &site.Route.Endpoint
		if !reflect.DeepEqual(site.Route.Pins, in.Pins) {
			return fleetinventory.Installation{}, nil, errors.New("changed endpoint pins")
		}
		if ep.Host.Worker && !ep.Host.Controller && slices.ContainsFunc(paths, func(p fleetinventory.Path) bool {
			return proto.Equal(p.Reach.Origin, w.Request.Origin) && proto.Equal(p.Reach.Destination, ep.Host.Machine) &&
				slices.Contains(w.Profile.Routes, p.Reach.Route)
		}) {
			ep.Policy, err = w.Policy(ep.Host, site.Local)
			if err != nil {
				return fleetinventory.Installation{}, nil, err
			}
			if err = w.CheckSource(ctx, o.git, ep.Policy); err != nil {
				return fleetinventory.Installation{}, nil, err
			}
			export, prepErr := r.exports.Prepare(ctx, w.Binding, o.runtime, ep.Policy)
			if prepErr != nil || export.Revision == "" || export.Tool.ClosureSHA256 == "" ||
				export.Tool.ClosureSHA256 != ep.Policy.Tool.ClosureSHA256 {
				return fleetinventory.Installation{}, nil, errors.New("unverified locked export")
			}
		}
		in.Endpoints = append(in.Endpoints, *ep)
	}
	return in, sites, nil
}

func (r releaseReader) route(ctx context.Context, f *wire.Fence) (fleetinstall.RouteBinding, error) {
	intent, err := r.Intent(ctx, f)
	if err != nil || !proto.Equal(intent.Plan.Fence, f) || !fleettransport.MatchesGrant(f, intent.Grant) {
		return fleetinstall.RouteBinding{}, fleet.ErrStaleRuling
	}
	history, err := r.Store.ReadFleetHistory(ctx, f.RequestId)
	if err != nil {
		return fleetinstall.RouteBinding{}, fleet.ErrStaleRuling
	}
	owner, _ := store.FleetOwner(history)
	if !fleettransport.MatchesGrant(f, fleettransport.GrantAt(history, owner)) {
		return fleetinstall.RouteBinding{}, fleet.ErrStaleRuling
	}
	in, sites, err := r.inventory(ctx, f.RequestId)
	if err != nil {
		return fleetinstall.RouteBinding{}, err
	}
	var matches []fleetinstall.RouteBinding
	for _, site := range sites {
		ep := site.Route.Endpoint
		if ep.Policy.AllowSource != nil && proto.Equal(ep.Host.Machine, f.Machine) &&
			slices.ContainsFunc(in.Paths, func(p fleetinventory.Path) bool {
				return proto.Equal(p.Reach.Origin, in.Request.Origin) && proto.Equal(p.Reach.Destination, f.Machine) &&
					p.Reach.Route == intent.Route && slices.Equal(p.Devices, intent.Grant.Lease.GetLease().GetDeviceIds())
			}) {
			matches = append(matches, site.Route)
		}
	}
	if len(matches) != 1 {
		return fleetinstall.RouteBinding{}, errors.New("missing or ambiguous authorized route")
	}
	return matches[0], nil
}

// Derive supplies the passive work adapter to deriveInstallation.
func (p ReleasePolicy) Derive(runtime fleetinstall.VerifyRuntime, exports fleetinstall.Exports) (workServices, error) {
	if p.Store == nil || p.Deployment == nil || p.Origin == nil || p.Job == nil || p.Topology == nil || p.Intent == nil ||
		runtime == nil || fleetinstall.Missing(exports) {
		return workServices{}, errors.New("missing work authority")
	}
	r := releaseReader{p, runtime, exports}
	return workServices{
		origins: func(ctx context.Context, name, repo string) (enginehost.FleetOrigin, error) {
			o, err := r.read(ctx, name, repo)
			return o.FleetOrigin, err
		},
		lookup: func(ctx context.Context, id string) (fleetinventory.Installation, error) {
			in, _, err := r.inventory(ctx, id)
			return in, err
		},
		source: func(ctx context.Context, b fleet.Binding) (fleettransport.Builder, error) {
			o, w, err := r.work(ctx, b.RequestID)
			if err != nil {
				return nil, err
			}
			if b.Selection.RequiredProfile == "" {
				b.Selection.RequiredProfile = o.Required(b.Argv)
			}
			if !reflect.DeepEqual(b, w.Binding) {
				return nil, fleet.ErrStaleRuling
			}
			return fleettransport.NewBuilder(fleettransport.SourceConfig{Binder: fleet.LocalBinder{Resolver: o.git}, Snapshots: o.git}), nil
		},
		resolve: r.route,
	}, nil
}
