package main

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleet"
	fi "github.com/joshsymonds/orrery/internal/fleetinstall"
	"github.com/joshsymonds/orrery/internal/fleetinventory"
	ft "github.com/joshsymonds/orrery/internal/fleettransport"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
)

type toolSite struct{ access ft.Access }

func (s *toolSite) Current(context.Context, ft.Grant, fleet.Route) (ft.Access, error) {
	return s.access, nil
}

type stagingFixture struct {
	*installedHome
	builder, owner         toolSite
	receipt                *fi.BuildReceipt
	protected              string
	intent                 ft.Intent
	reads, builds, streams int
	sent                   int64
	lost                   bool
}

func stagingCheck(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func (f *stagingFixture) grant(t *testing.T, req *fv.FleetRequest) {
	t.Helper()
	m := f.Worker.Binding.Machine
	g := ft.Grant{
		Request: req,
		Board: &fv.FleetRecord{
			RecordId: "board",
			Body:     &fv.FleetRecord_Board{Board: &fv.FleetBoard{Generation: 1, RequestIds: []string{req.RequestId}}},
		},
		Ruling: &fv.FleetRecord{
			RecordId: "rule",
			Body: &fv.FleetRecord_Ruling{
				Ruling: &fv.FleetRuling{
					BoardId:         "board",
					BoardGeneration: 1,
					Decision:        fv.FleetDecision_FLEET_DECISION_GRANT,
				},
			},
		},
		Lease: &fv.FleetRecord{
			RecordId: "lease",
			Body: &fv.FleetRecord_Lease{
				Lease: &fv.FleetLease{RulingId: "rule", GrantId: "grant", HolderId: "holder", Machine: m},
			},
		},
		Attempt: &fv.FleetRecord{
			RecordId: "attempt",
			Body: &fv.FleetRecord_Attempt{
				Attempt: &fv.FleetAttempt{LeaseId: "lease", GrantId: "grant", HolderId: "holder", Machine: m},
			},
		},
	}
	records := []*fv.FleetRecord{g.Board, g.Ruling, g.Lease, g.Attempt}
	for _, r := range records {
		r.RequestId = req.RequestId
		r.Recorded = timestamppb.New(f.At)
	}
	stagingCheck(t, f.Store.AppendFleetRecords(t.Context(), fleet.Append{RequestID: req.RequestId, Records: records}))
	f.intent = ft.Intent{Grant: g, Route: f.builder.access.Candidate.Route, Binding: f.jobs["original"].Binding}
	f.intent.Plan.Fence = &wire.Fence{
		RequestId:       req.RequestId,
		BoardId:         "board",
		BoardGeneration: proto.Uint64(1),
		RulingId:        "rule",
		GrantId:         "grant",
		LeaseId:         "lease",
		AttemptId:       "attempt",
		HolderId:        "holder",
		Machine:         m,
	}
}

func (f *stagingFixture) plan(t *testing.T, manifest *wire.Manifest) {
	t.Helper()
	digest, err := ft.ManifestSHA256(manifest)
	stagingCheck(t, err)
	fence := proto.CloneOf(f.intent.Plan.Fence)
	fence.ManifestSha256 = digest
	f.intent.Plan = ft.Plan{Fence: fence, Manifest: manifest}
	f.intent.Report = ft.Report{Fence: fence, Residue: true, EffectUncertain: true}
}

func (f *stagingFixture) exchange(
	ctx context.Context,
	exec ft.Execution,
	ep ft.Endpoint,
	send func(io.ReadWriter) error,
) error {
	if !fleetinventory.SameBinding(ep.Worker, f.Worker.Binding) || exec.Route != f.intent.Route ||
		!sameInstalledBinding(exec.Binding, f.intent.Binding) {
		return fleet.ErrStaleRuling
	}
	f.streams++
	client, server := net.Pipe()
	done := make(chan error, 1)
	go func() {
		err := fi.ServeExport(ctx, &f.owner, exec, server)
		done <- errors.Join(err, server.Close())
	}()
	counted := &stageWriter{Conn: client}
	err := send(counted)
	f.sent += counted.bytes
	err = errors.Join(err, client.Close(), <-done)
	if f.lost {
		return errors.Join(err, io.ErrUnexpectedEOF)
	}
	return err
}

type stageWriter struct {
	net.Conn
	bytes int64
}

func (w *stageWriter) Write(data []byte) (int, error) {
	n, err := w.Conn.Write(data)
	w.bytes += int64(n)
	return n, err
}

func (f *stagingFixture) ports(t *testing.T) fi.DeploymentPorts {
	t.Helper()
	s := f.services
	fixed := s.Fixed["lab"].Peer
	b := s.Build
	b.Work = fleet.LocalBinder{}
	b.Snapshots = fleet.LocalResolver{}
	b.Authority = &f.builder
	b.Restrictions = &f.owner
	b.Runtime = s.verify
	b.Exchange = f.exchange
	b.Inputs = func(_ context.Context, req *fv.FleetRequest, _ fi.Runtime) (fi.BuildInputs, error) {
		return f.buildEvidence(req).Inputs, nil
	}
	exporter, err := fi.NewExports(b)
	stagingCheck(t, err)
	p, err := fi.NewDeployment(fi.DeploymentPorts{
		Builder: fixed.Binding, Current: fixed.Current,
		Read: func(context.Context, fi.BuildScope) (fi.ToolReadiness, error) {
			f.reads++
			return fi.ToolReadiness{Cold: f.receipt == nil, Receipt: f.receipt}, nil
		},
		Protected: func(context.Context, fi.BuildRequest) (string, error) { return f.protected, nil },
		Authorize: func(_ context.Context, r fi.BuildRequest) (ft.Grant, error) {
			if !proto.Equal(r.Fence, f.intent.Plan.Fence) || r.Route != f.intent.Route {
				return ft.Grant{}, fleet.ErrStaleRuling
			}
			return f.intent.Grant, nil
		},
		Produce: func(ctx context.Context, r fi.BuildRequest) (fi.BuildReceipt, error) {
			f.builds++
			evidence := f.buildEvidence(r.Scope.Request)
			cfg := f.builder.access.Policy.Tool
			cfg.CacheRoot = b.Root
			cfg.LockedSource = filepath.Join(b.Root, "export")
			cfg.ClosureSHA256 = evidence.ClosureSHA256
			if err := fixtureEvaluation(ctx, b.Root, fi.Runtime{}, evidence.Inputs); err != nil {
				return fi.BuildReceipt{}, err
			}
			if err := ft.PublishExport(ctx, &cfg); err != nil {
				return fi.BuildReceipt{}, err
			}
			f.receipt = &fi.BuildReceipt{Production: r, Evidence: evidence}
			digest, digestErr := f.receipt.Digest()
			f.protected = digest
			return *f.receipt, digestErr
		},
		Restrictions: &f.owner, Exchange: f.exchange, Stage: exporter.Stage,
	})
	stagingCheck(t, err)
	return p
}

func TestFleetR9_ManagedStaging(t *testing.T) {
	ctx := t.Context()
	f := &stagingFixture{installedHome: newInstalledHome(t)}
	f.services.Evaluate = nil
	top := f.services.Work.Topology
	f.services.Work.Topology = func(ctx context.Context, id string) ([]fleetinventory.Path, []PolicyEndpoint, error) {
		paths, sites, err := top(ctx, id)
		for i := range sites {
			sites[i].Local.Tool.ClosureSHA256 = ""
		}
		return paths, sites, err
	}
	p := f.ports(t)
	controller := ControllerServices{InstalledServices: f.services, Tools: map[string]fi.DeploymentPorts{"lab": p}}
	cfg := enginehost.FleetCutoverConfig{}
	cfg.Controller.Broker.Store = f.Store
	cfg.Controller.Broker.Clock = heldClock{at: f.At}
	stagingCheck(t, controller.Configure(ctx, &cfg))
	site, err := cfg.Factories.Inventory(
		ctx,
		enginehost.FleetInstallation{
			Store:      f.Store,
			Controller: "control",
			Clock:      cfg.Controller.Broker.Clock,
			Getenv:     f.Getenv,
			StateDir:   f.State,
		},
		enginehost.FleetProvider{},
	)
	stagingCheck(t, err)
	binding := f.jobs["original"].Binding
	s := f.services
	s.deployments = controller.Tools
	s.Work.Deployment = s.deployment
	s.Work.Job = s.job
	s.Work.Topology = s.topology
	s.Work.Intent = func(context.Context, *wire.Fence) (ft.Intent, error) { return f.intent, nil }
	reader := releaseReader{s.Work, s.verify, installedExports{s, s.verify}}
	lookup := func() fleetinventory.Installation {
		in, _, readErr := reader.inventory(ctx, "original")
		stagingCheck(t, readErr)
		for _, ep := range in.Endpoints {
			if ep.Host.Name == "lab" {
				f.builder.access.Policy = ep.Policy
				f.builder.access.Endpoint = ft.Endpoint{
					Worker:  ep.Host,
					Helper:  ep.Helper,
					SSHHost: ep.SSHHost,
					Local:   ep.Local,
				}
			}
		}
		return in
	}
	t.Run("repeated-passive-inventory", func(t *testing.T) {
		for range 2 {
			version, readErr := site.Inventory(ctx, binding, f.At)
			stagingCheck(t, readErr)
			if len(version.Findings) == 0 || version.Findings[0].Code != "cold" || len(version.Routes) != 1 {
				t.Fatalf("missing cold builder: %v", version.Findings)
			}
			for _, c := range version.Routes {
				f.builder.access.Candidate = c
			}
		}
		if f.reads < 2 || f.builds+f.streams != 0 || f.receipt != nil {
			t.Fatal("inventory evaluated tools")
		}
		t.Logf("passive reads=%d before grant evaluations=0 transfers=0 launches=0", f.reads)
	})
	t.Run("missing-installation-authority", func(t *testing.T) {
		missing := controller
		missing.Tools = nil
		stagingCheck(t, missing.Configure(ctx, &cfg))
		blocked, openErr := cfg.Factories.Inventory(
			ctx,
			enginehost.FleetInstallation{
				Store:      f.Store,
				Controller: "control",
				Clock:      cfg.Controller.Broker.Clock,
				Getenv:     f.Getenv,
				StateDir:   f.State,
			},
			enginehost.FleetProvider{},
		)
		stagingCheck(t, openErr)
		version, readErr := blocked.Inventory(ctx, binding, f.At)
		stagingCheck(t, readErr)
		if len(version.Routes) != 0 || len(version.Findings) == 0 || version.Findings[0].Field != "toolchain" ||
			f.builds+f.streams != 0 {
			t.Fatalf("unprotected installation fallback: %v", version.Findings)
		}
	})
	in := lookup()
	f.grant(t, in.Request)
	a := f.builder.access
	plan, planErr := ft.PreparationPlan(f.intent.Grant, a.Policy.BuildInput)
	stagingCheck(t, planErr)
	f.plan(t, plan.Manifest)
	stagingCheck(t, s.stageTools(ctx, f.intent, a))
	lookup()
	a = f.builder.access
	if a.Policy.Cold || a.Policy.Tool.ClosureSHA256 != f.closure || f.builds != 1 {
		t.Fatal("unverified publication")
	}
	f.owner.access = a
	owner := &f.owner.access.Policy.Tool
	owner.CacheRoot = t.TempDir()
	stagingCheck(t, os.Chmod(owner.CacheRoot, 0700))
	owner.Provisioner = filepath.Join(owner.CacheRoot, "runner")
	f.plan(t, &wire.Manifest{Pins: in.Request.Pins, Tool: &wire.Tool{ClosureSha256: f.closure}})
	stagingCheck(t, s.stageTools(ctx, f.intent, a))
	if f.sent == 0 || f.streams != 1 {
		t.Fatal("missing cold transfer")
	}
	source := a.Policy.Tool
	source.CacheRoot = s.Build.Root
	for _, tool := range []*ft.ToolConfig{&source, owner} {
		hit, hitErr := ft.CachedExport(ctx, tool)
		if !hit || hitErr != nil {
			t.Fatalf("unverified generation: %v", hitErr)
		}
	}
	src, err := ft.MeasureClosure(ctx, source.LockedSource, source)
	stagingCheck(t, err)
	installed, err := ft.MeasureClosure(ctx, owner.LockedSource, *owner)
	stagingCheck(t, err)
	if src != installed || src != f.closure || source.LockedSource == owner.LockedSource {
		t.Fatal("wrong destination generation")
	}
	t.Logf("granted cold stream bytes=%d measured source=%s installed=%s", f.sent, src, installed)
	f.sent = 0
	stagingCheck(t, s.stageTools(ctx, f.intent, a))
	if f.sent != 0 || f.builds != 1 || f.streams != 2 {
		t.Fatal("hit transferred bytes or rebuilt")
	}
	t.Log("verified hit: 0 additional archive bytes or evaluations")
	f.lost = true
	if err = s.stageTools(ctx, f.intent, a); !errors.Is(err, fi.ErrExportUncertain) {
		t.Fatalf("lost acknowledgement: %v", err)
	}
	owner.ClosureSHA256 = policyHash("changed")
	if err = s.stageTools(ctx, f.intent, a); err == nil || f.streams != 3 {
		t.Fatal("changed owner digest opened stream")
	}
	f.protected = policyHash("substitution")
	if _, _, err = reader.inventory(ctx, "original"); err == nil || f.builds != 1 {
		t.Fatal("accepted substituted publication")
	}
	t.Log("lost acknowledgement uncertain, changed owner digest and protected receipt refused")
}
