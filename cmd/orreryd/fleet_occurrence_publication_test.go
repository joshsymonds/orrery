package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleet"
	fi "github.com/joshsymonds/orrery/internal/fleetinstall"
	ft "github.com/joshsymonds/orrery/internal/fleettransport"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/store"
)

type approvalProbe struct {
	peer       fi.FixedBinding
	deliveries int
	evidence   fi.OccurrenceEvidence
}

func (p *approvalProbe) Current(context.Context) (fi.FixedBinding, string, error) {
	return p.peer, fi.ApprovalProtocol, nil
}
func (p *approvalProbe) Deliver(_ context.Context, e fi.OccurrenceEvidence, _ *wire.Fence) error {
	p.deliveries++
	p.evidence = e
	return nil
}

func TestFleetR9_OccurrencePublication(t *testing.T) {
	ctx := t.Context()
	h := productionFixture(t)
	d := fi.DeploymentID{
		Commit:           h.accepted.Runtime.Commit,
		DescriptorSHA256: h.accepted.Runtime.DescriptorSHA256,
		PolicySHA256:     h.accepted.PolicySHA256,
		Generation:       "verified-install",
	}
	h.connections.Deployment = func(context.Context) (fi.DeploymentID, error) { return d, nil }
	evaluations, transfers := 0, 0
	tools := h.connections.Tools
	h.connections.Tools = func(c context.Context, state ControllerState, f FixedService) (fi.DeploymentPorts, error) {
		ports, err := tools(c, state, f)
		ports.Produce = func(context.Context, fi.BuildRequest) (fi.BuildReceipt, error) {
			evaluations++
			return fi.BuildReceipt{}, fi.ErrApprovalAbsent
		}
		ports.Stage = func(context.Context, ft.Intent, ft.Access) error { transfers++; return fi.ErrApprovalAbsent }
		return ports, err
	}
	for _, id := range []string{"original", "later"} {
		t.Run(id, func(t *testing.T) {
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
			if source.Publish == nil {
				t.Fatal("missing authenticated producer")
			}
			stagingCheck(t, source.Publish(ctx, &b, req))
			refused := 0
			refuse := func(err error) {
				t.Helper()
				if err == nil {
					t.Fatal("unexpected approval")
				}
				refused++
			}
			_, err = service.Records.Approval(ctx, req)
			refuse(err)
			stagingCheck(t, h.Store.SaveFleetRequest(ctx, req))
			site := h.open(t)
			invBoard, err := site.Inventory(ctx, b, h.At)
			if err != nil || len(invBoard.Routes) != 1 || len(invBoard.Findings) == 0 ||
				invBoard.Findings[0].Code != "cold" ||
				h.proofs != 0 {
				t.Fatalf("cold inventory findings=%v receipts=%d err=%v", invBoard.Findings, h.proofs, err)
			}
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
			ports.Connection = probe
			ports.Intent = func(context.Context, ft.Key) (ft.Intent, error) { return ft.Intent{}, fi.ErrApprovalAbsent }
			refuse(ports.Send(ctx, d, &wire.Fence{RequestId: req.RequestId, AttemptId: "withheld"}))
			if probe.deliveries != 0 || evaluations != 0 || transfers != 0 {
				t.Fatal("withheld work disclosed")
			}
			t.Logf(
				"first request cold after restart, withheld decision publications=1 readiness=%d receipts=%d evaluations=%d transfers=%d",
				h.reads,
				h.proofs,
				evaluations,
				transfers,
			)
			if id == "original" {
				fixture := stagingFixture{installedHome: h.installedHome}
				fixture.grant(t, req)
				fixture.intent.Route = work.PreparationRoute
				fixture.intent.Binding = b
				fixture.intent.Plan, err = ft.PreparationPlan(
					fixture.intent.Grant,
					work.ColdBuilders[h.Worker.Binding.Name],
				)
				stagingCheck(t, err)
				ports.Intent = func(context.Context, ft.Key) (ft.Intent, error) { return fixture.intent, nil }
				fence := fixture.intent.Plan.Fence
				bad := proto.CloneOf(fence)
				bad.LeaseId = "changed"
				refuse(ports.Send(ctx, d, bad))
				jobs.connect = func(context.Context, string) fi.ApprovalConnection { return probe }
				fixture.intent.Report = ft.Report{Fence: fence, Residue: true, EffectUncertain: true}
				state := new(approvalState)
				reader.Intent = func(context.Context, *wire.Fence) (ft.Intent, error) { return state.saved, nil }
				reader.exports = installedExports{installed, installed.verify}
				inventory, _, err := reader.inventory(ctx, req.RequestId)
				stagingCheck(t, err)
				for _, ep := range inventory.Endpoints {
					if ep.Host.Name != h.Worker.Binding.Name {
						continue
					}
					a := &fixture.builder.access
					for _, candidate := range invBoard.Routes {
						a.Candidate = candidate
					}
					a.Endpoint = ft.Endpoint{
						Worker:      ep.Host,
						Helper:      ep.Helper,
						Local:       ep.Local,
						SSHHost:     ep.SSHHost,
						Observation: fleet.Observation{Host: ep.Host.Name, Machine: ep.Host.Machine},
						Reach: fleet.Reach{
							Origin:      req.Origin,
							Destination: ep.Host.Machine,
							Route:       fixture.intent.Route,
						},
					}
					a.Policy = ep.Policy
				}
				staged := false
				_, err = ft.CreateAndStage(
					ctx,
					state,
					&fixture.builder,
					fixture.intent,
					func(_ context.Context, _ ft.Intent, _ ft.Access) error {
						if probe.deliveries != 1 || state.saved.Plan.Fence == nil {
							return fi.ErrApprovalAbsent
						}
						staged = true
						return nil
					},
				)
				stagingCheck(t, err)
				if !staged || probe.evidence.BindingSHA256 != work.ColdBuilders[h.Worker.Binding.Name] {
					t.Fatal("missing approval before bootstrap")
				}

				digest, e := probe.evidence.Digest(fence)
				stagingCheck(t, e)
				if probe.deliveries != 1 || probe.evidence.Route != work.PreparationRoute ||
					probe.evidence.JobSHA256 == "" {
					t.Fatal("incorrect handoff")
				}
				t.Logf(
					"granted handoff approval=%s digest=%s deliveries=%d substituted fence refused",
					probe.evidence.JobSHA256,
					digest,
					probe.deliveries,
				)
			}
			path := filepath.Join(repo, "env.lock")
			stagingCheck(t, os.WriteFile(path, []byte("edited"), 0600))
			_, err = site.Inventory(ctx, b, h.At)
			refuse(err)
			stagingCheck(t, os.WriteFile(path, []byte("locked"), 0600))
			stagingCheck(t, h.Store.EndNodeCheck(ctx, row.ID, store.NodeCheckEnd{}, h.At))
			_, err = service.Records.Approval(ctx, req)
			refuse(err)
			if evaluations != 0 || transfers != 0 {
				t.Fatal("unauthorized work")
			}
			t.Logf(
				"project=%s stale edits and stale occurrence refused refusals=%d evaluations=%d transfers=%d",
				id,
				refused,
				evaluations,
				transfers,
			)
		})
	}
}

type approvalState struct{ saved ft.Intent }

func (s *approvalState) Load(context.Context, ft.Key) (ft.Intent, uint64, error) {
	return s.saved, 1, nil
}
func (s *approvalState) Save(_ context.Context, _ ft.Key, _ uint64, in ft.Intent) (uint64, error) {
	s.saved = in
	return 1, nil
}
func (s *approvalState) List(context.Context) ([]ft.Key, error) { return nil, fi.ErrApprovalAbsent }
