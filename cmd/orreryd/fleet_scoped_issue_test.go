package main

import (
	"bytes"
	"context"
	"slices"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/enginehost"
	fi "github.com/joshsymonds/orrery/internal/fleetinstall"
	ft "github.com/joshsymonds/orrery/internal/fleettransport"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hostrelay"
	"github.com/joshsymonds/orrery/internal/store"
)

func TestFleetR9_ScopedIssue(t *testing.T) {
	ctx := t.Context()
	h := productionFixture(t)
	d := fi.DeploymentID{
		Commit:           h.accepted.Runtime.Commit,
		DescriptorSHA256: h.accepted.Runtime.DescriptorSHA256,
		PolicySHA256:     h.accepted.PolicySHA256,
		Generation:       "verified-install",
	}
	h.connections.Deployment = func(context.Context) (fi.DeploymentID, error) { return d, nil }
	const id = "later"
	service, err := productionController(ctx, h.state, h.connections, h.executable)
	service = awaitControllerSettled(t, service)
	stagingCheck(t, err)
	cfg := enginehost.FleetCutoverConfig{Getenv: h.Getenv, StateDir: h.State}
	cfg.Controller.Broker.Store = h.Store
	cfg.Controller.Broker.Clock = h.state.Clock
	stagingCheck(t, service.Configure(ctx, &cfg))
	authority, err := cfg.Factories.Work(ctx, h.state.FleetInstallation, nil)
	stagingCheck(t, err)
	b := h.jobs[id].Binding
	repo := b.Selection.Repository
	stagingCheck(
		t,
		h.Store.CreateEpic(
			ctx,
			store.ChangeRow{
				ID:         id,
				Host:       h.origin.Name,
				Repository: repo,
				Title:      id,
				Phase:      "accepted",
				Created:    h.At,
				Changed:    h.At,
			},
		),
	)
	row := store.NodeCheck{
		ID:       "check-" + id,
		Epic:     id,
		Gate:     "ordinary",
		Revision: b.Selection.CodeCommit,
		Argv:     b.Argv,
		Limit:    30,
	}
	stagingCheck(t, h.Store.AddNodeCheck(ctx, row, h.At))
	inv := enginehost.FleetInvocation{
		Kind:       grants.KindNodeCheck,
		ID:         row.ID,
		Epic:       id,
		Host:       h.origin.Name,
		Gate:       row.Gate,
		Revision:   row.Revision,
		Repository: repo,
		Workspace:  repo,
		Argv:       b.Argv,
		Launch:     b.Argv,
		Limit:      30 * time.Second,
	}
	source, err := authority.Resolve(ctx, inv)
	stagingCheck(t, err)
	input := source.Inputs
	b.RequestID, b.Arrived = input.RequestID, source.Arrived
	b.Keys = []*fv.FleetWorkKey{{Repository: repo, WorkId: row.ID, Kind: fv.FleetWorkKind_FLEET_WORK_KIND_GATE}}
	b.Selection, b.Checkout = input.Selection, input.Checkout
	b.Policy, b.Capabilities, b.Runner = input.Policy, input.Capabilities, input.Runner
	b.Submitted, b.Prior, b.Provenance = input.Submitted, input.Prior, input.Provenance
	req, err := authority.Bind(ctx, b)
	stagingCheck(t, err)
	stagingCheck(t, source.Publish(ctx, &b, req))
	stagingCheck(t, h.Store.SaveFleetRequest(ctx, req))
	service, err = productionController(ctx, h.state, h.connections, h.executable)
	service = awaitControllerSettled(t, service)
	stagingCheck(t, err)
	jobs := service.Work.jobs
	installed := service.InstalledServices
	installed.deployments = service.Tools
	installed.Work.Deployment = installed.deployment
	installed.Work.Job = installed.job
	reader := releaseReader{ReleasePolicy: installed.Work, runtime: installed.verify}
	_, work, err := reader.work(ctx, req.RequestId)
	stagingCheck(t, err)
	ports, err := jobs.ports(work, h.Worker.Binding, true)
	stagingCheck(t, err)
	probe := &approvalProbe{peer: ports.Binding}
	fixture := stagingFixture{installedHome: h.installedHome}
	fixture.grant(t, req)
	fixture.intent.Route = work.PreparationRoute
	fixture.intent.Binding = b
	fixture.intent.Plan, err = ft.PreparationPlan(
		fixture.intent.Grant,
		work.ColdBuilders[h.Worker.Binding.Name],
	)
	stagingCheck(t, err)
	in := fixture.intent
	jobs.connect = func(context.Context, string) fi.ApprovalConnection { return probe }
	reader.Intent = func(context.Context, *wire.Fence) (ft.Intent, error) { return in, nil }
	reader.exports = installedExports{installed, installed.verify}
	inventory, _, err := reader.inventory(ctx, req.RequestId)
	stagingCheck(t, err)
	var policy ft.Policy
	for _, ep := range inventory.Endpoints {
		if ep.Host.Name == h.Worker.Binding.Name {
			policy = ep.Policy
		}
	}
	if policy.Approve == nil || policy.ApprovalDigest == nil {
		t.Fatal("missing fixed authorization")
	}
	stagingCheck(t, policy.Approve(ctx, in))
	fence := in.Plan.Fence
	e := probe.evidence
	p, err := fi.DecodeProjection(e.Projection)
	stagingCheck(t, err)
	digest, err := e.Digest(fence)
	stagingCheck(t, err)
	current, err := policy.ApprovalDigest(ctx, fence, in.Route)
	stagingCheck(t, err)
	if current != digest || len(h.deployment.Projects) < 2 || !slices.Equal(p.Argv, b.Argv) ||
		p.ProjectSHA256 != policyHash(repo) ||
		!proto.Equal(p.Pins, req.Pins) ||
		!proto.Equal(p.Fence, fence) ||
		p.Installation.Deployment != d ||
		!proto.Equal(p.Installation.WorkPolicy, b.Policy) {
		t.Fatal("journal did not bind exact later command and full deployment")
	}
	data, err := hostrelay.MarshalApproval(e, fence)
	stagingCheck(t, err)
	leaks := 0
	for _, secret := range []string{repo, b.Selection.CommonDir, h.jobs["original"].Binding.Selection.Repository, "private", h.root} {
		if bytes.Contains(data, []byte(secret)) {
			leaks++
		}
	}
	refused := 0
	deny := func() {
		t.Helper()
		if policy.Approve(ctx, fixture.intent) == nil {
			t.Fatal("approved substituted intent")
		}
		refused++
	}
	in.CancelRequested = true
	deny()
	in = fixture.intent
	in.Route.Name = "other"
	deny()
	in = fixture.intent
	in.Plan.Fence = proto.CloneOf(fence)
	in.Plan.Fence.LeaseId = "other"
	deny()
	in = fixture.intent
	in.Binding.Argv = []string{"other"}
	deny()
	in = fixture.intent
	in.Grant.Request = proto.CloneOf(req)
	in.Grant.Request.Keys[0].WorkId = "other"
	deny()
	in = fixture.intent
	d.Generation = "rotated"
	deny()
	if probe.deliveries != 1 || refused != 6 || leaks != 0 {
		t.Fatalf("deliveries=%d refused=%d leaks=%d", probe.deliveries, refused, leaks)
	}
	t.Logf(
		"multi-project restart, later project exact command %q cold preparation journal verified, cancellation and route/fence/command/job/generation substitutions checked: successful authorizations=%d refused authorizations=%d private-field leaks=%d unauthorized transfers=%d",
		p.Argv,
		probe.deliveries,
		refused,
		leaks,
		probe.deliveries-1,
	)
}
