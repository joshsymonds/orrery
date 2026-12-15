package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	fi "github.com/joshsymonds/orrery/internal/fleetinstall"
	ft "github.com/joshsymonds/orrery/internal/fleettransport"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
)

func disclosureOK(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

type disclosureJob struct {
	*grantedSpot
	limits fi.Limits
	source ft.SourceInputs
}

func (j disclosureJob) Read(
	ctx context.Context,
	d fi.DeploymentID,
	id string,
) (*fv.FleetRequest, fi.ApprovedOccurrence, error) {
	req, job, err := j.grantedSpot.Read(ctx, d, id)
	job.Limits, job.Source = j.limits, j.source
	job.Files = j.approval.Work.Binding.Files
	return req, job, err
}

func spotDisclosureRelease(t *testing.T, g *spotGuest, rule fi.Rule) {
	t.Helper()
	release := &g.record.Release
	share := filepath.Join(release.Output, "share/orrery")
	descriptor, err := os.ReadFile(filepath.Join(share, "fleet-runtime"))
	disclosureOK(t, err)
	e := (&installedHome{}).buildEvidence(&fv.FleetRequest{Pins: &fv.FleetPins{CodeRevision: &fv.FleetRevision{}}})
	e.Inputs.RegistrationSHA256 = policyHash("registration")
	transfer := fi.TransferRule{
		Profile:   rule.Profile,
		Argv:      rule.Argv,
		Outputs:   rule.Limits.Outputs,
		Report:    rule.Report,
		Redaction: fi.RedactionNone,
		Uses:      []ft.MaterialUse{fi.ToolMaterial, ft.Code, ft.Comparison},
	}
	other := transfer
	other.Profile = "private-other"
	section, err := (fi.TransferRestrictions{Version: fi.TransferVersion, Rules: []fi.TransferRule{transfer, other}}).Canonical()
	disclosureOK(t, err)
	system := map[string]string{"amd64": "x86_64-linux", "arm64": "aarch64-linux"}[runtime.GOARCH]
	record := func(values map[string]any) string {
		values["System"], values["Lock"], values["Entry"] = system, policyHash("locked"), "devenv"
		data, marshalErr := json.Marshal(values)
		disclosureOK(t, marshalErr)
		return string(data)
	}
	bootstrap := record(map[string]any{"Inputs": e.Inputs})
	disclosure := record(map[string]any{"Members": e.Members, "Transfer": json.RawMessage(section)})
	desc := string(descriptor) + policyHash(bootstrap) + " " + policyHash(disclosure) + "\n"
	disclosureOK(t, os.Chmod(share, 0700))
	disclosureOK(t, os.Remove(filepath.Join(share, "fleet-runtime")))
	for name, data := range map[string]string{"fleet-runtime": desc, "fleet-bootstrap": bootstrap, "fleet-disclosure": disclosure} {
		disclosureOK(t, os.WriteFile(filepath.Join(share, name), []byte(data), 0555))
	}
	disclosureOK(t, os.Chmod(share, 0555))
	release.DescriptorSHA256 = policyHash(desc)
}

func disclosureGrant(t *testing.T, g *spotGuest, f *wire.Fence) *grantedSpot {
	t.Helper()
	ctx := t.Context()
	binding := &g.job.Binding
	repo := policyFixture{repo: binding.Selection.Repository, host: hostexec.NewLocal()}
	decl := strings.NewReplacer(`class="fixed",name="existing"`, `class="gates",name="route"`, `["run-test"]`, `["scripts/in-devenv","-c","just check-changed"]`, `paths=[],max_bytes=0,return="deny",dump="deny"`, `paths=["report.json","diagnostic.dump"],max_bytes=1024,return="return",dump="return"`).
		Replace(installedDeclaration)
	binding.Selection.CodeCommit = repo.commit(t, fleet.DeclarationPath, decl)
	binding.Argv = []string{"scripts/in-devenv", "-c", "just check-changed"}
	binding.Files = []string{"report.json"}
	p := &g.policy.Projects[1]
	p.DeclarationSHA256 = policyHash(decl)
	rule := &p.Rules[0]
	rule.Argv, rule.Report = binding.Argv, "report.json"
	limits := &rule.Limits
	limits.Outputs = fleet.Outputs{
		Paths:    []string{"report.json", "diagnostic.dump"},
		MaxBytes: 1024,
		Return:   fleet.DeliveryReturn,
		Dump:     fleet.DeliveryReturn,
	}
	git := fleet.OnOrigin(hostexec.NewLocal())
	_, err := git.Snapshot(
		ctx,
		fleet.SnapshotRequest{
			Selection:  binding.Selection,
			Tree:       ".",
			BaseCommit: binding.Checkout.Comparison,
			Approve: func(_ context.Context, obj fleet.SnapshotObject) error {
				switch {
				case obj.Kind != "blob":
					limits.Metadata = append(limits.Metadata, obj.OID)
				case obj.Commit == binding.Selection.CodeCommit:
					limits.Code = append(limits.Code, obj.Path)
				default:
					limits.Comparison = append(limits.Comparison, obj.Path)
				}
				return nil
			},
		},
	)
	disclosureOK(t, err)
	pins := &g.record.Deployment.Pins
	pins.Policy, pins.Capabilities, err = g.policy.Pins()
	disclosureOK(t, err)
	spotDisclosureRelease(t, g, *rule)
	d := g.record.Deployment
	root := filepath.Join(g.home, "disclosure")
	disclosureOK(t, os.Mkdir(root, 0700))
	reader := fi.ServiceReader{
		Root:         root,
		Now:          g.state.Clock.Now,
		Controller:   g.state.Controller,
		Deployment:   func(string) (fi.Deployment, error) { return d, nil },
		Authenticate: func() (fi.ServicePeer, bool) { return d.Expected, true },
		ServiceRead:  g.probe,
		Observe:      g.probe,
	}
	ep, _, err := reader.Endpoint(ctx, d.Expected.Name)
	disclosureOK(t, err)
	g.record.Binding.Worker = ep.Host
	return g.prepareGrant(t, f, func(r *grantedSpot) {
		a := &r.approval
		w := &a.Work
		w.Source = ft.SourceInputs{Gate: &wire.Gate{Report: rule.Report}, BaseCommit: binding.Checkout.Comparison}
		w.Rule, w.Profile = *rule, a.Candidate.Profile
		w.Scope, err = w.ScopeFor(ctx, git, *limits, w.Scope.Objects)
		disclosureOK(t, err)
		a.Ports.Jobs = disclosureJob{r, *limits, w.Source}
		a.Ports.Scope = func(context.Context, *fv.FleetRequest, fi.Occurrence) (fi.Scope, error) { return w.Scope, nil }
		a.Candidate.Outputs = []fleet.Artifact{
			{Path: "diagnostic.dump", Regular: true, Dump: true, Delivery: fleet.DeliveryReturn},
		}
		r.access.Candidate = a.Candidate
		r.access.Policy, err = w.Policy(g.record.Binding.Worker, a.Local)
		disclosureOK(t, err)
		builder := ft.NewBuilder(ft.SourceConfig{Binder: fleet.LocalBinder{Resolver: git}, Snapshots: git})
		plan, blobs, buildErr := builder.Build(
			ctx,
			ft.Execution{Binding: w.Binding, Grant: r.intent.Grant, Source: w.Source, Route: r.intent.Route},
			r.access,
		)
		disclosureOK(t, buildErr)
		disclosureOK(t, blobs.Close())
		r.intent.Plan = plan
		r.intent.Binding = w.Binding
	})
}

func TestFleetR9_SpotDisclosure(t *testing.T) {
	t.Parallel()
	for _, origin := range []string{"vermissian", "gnomon"} {
		t.Run("both-origins/"+origin, func(t *testing.T) {
			t.Parallel()
			b, g, r, open, _ := scopedSpotSetup(
				t,
				origin,
				func(g *spotGuest, f *wire.Fence) *grantedSpot { return disclosureGrant(t, g, f) },
			)
			ctx := t.Context()
			worker := g.record.Binding.Worker
			_, err := open().Ready(ctx, func(context.Context) (fi.SpotRecord, error) { return g.record, nil })
			disclosureOK(t, err)
			before := g.contacts(t)
			refuse := func(t *testing.T, a fi.SpotApproval) {
				t.Helper()
				saved := r.approval
				r.approval = a
				defer func() { r.approval = saved }()
				fresh := g.record
				fresh.Binding.Fence = r.intent.Plan.Fence
				if _, signErr := fi.NewSpotJournal(ctx, fresh, a); signErr == nil {
					t.Fatal("controller signed unauthorized transfer")
				}
				if open().Bootstrap(ctx, worker) == nil || g.contacts(t) != before {
					t.Fatal("unauthorized SSH contact or approval")
				}
				t.Log("unauthorized contacts=0")
			}
			t.Run("substitution", func(t *testing.T) {
				a := r.approval
				a.Work.Binding.Argv = []string{"scripts/in-devenv", "-c", "just check"}
				refuse(t, a)
				a = r.approval
				a.Candidate.Outputs = []fleet.Artifact{{Path: "diagnostic.dump", Delivery: fleet.DeliveryReturn}}
				refuse(t, a)
				a = r.approval
				a.Work.Scope.Objects = slices.Clone(a.Work.Scope.Objects)
				a.Work.Scope.Objects[0].SHA256 = policyHash("substituted")
				refuse(t, a)
				a = r.approval
				a.Work.Scope.Objects = slices.Clone(a.Work.Scope.Objects)
				a.Work.Scope.Objects[len(a.Work.Scope.Objects)-1].SHA256 = policyHash("metadata")
				refuse(t, a)
				saved := r.intent.Binding.Files
				r.intent.Binding.Files = nil
				refuse(t, r.approval)
				r.intent.Binding.Files = saved
			})
			t.Run("excessive", func(t *testing.T) {
				a := r.approval
				a.Local.Limits.Outputs.MaxBytes--
				refuse(t, a)
				a = r.approval
				a.Local.Limits.Metadata = nil
				refuse(t, a)
				a = r.approval
				limited := a.Local.Limits
				limited.Outputs.Paths = []string{"report.json"}
				a.Ports.Jobs = disclosureJob{r, limited, a.Work.Source}
				refuse(t, a)
			})
			t.Run("local-only", func(t *testing.T) {
				a := r.approval
				a.Local.Limits.Redactions = [][]byte{[]byte("private")}
				refuse(t, a)
				a = r.approval
				a.Local.Tool.Environment = map[string]string{"TOKEN": "private"}
				refuse(t, a)
				a = r.approval
				a.Local.Limits.Outputs.Dump = fleet.DeliveryLocal
				refuse(t, a)
			})
			r.collect = func(auth ft.DestinationAuthority) {
				t.Run("report-dump", func(t *testing.T) { disclosureReturn(t, r, auth) })
			}
			launches := b.purchases
			r.exercise(t, g, open)
			t.Run("reconnect", func(t *testing.T) {
				if launches != 1 || b.purchases != launches || slices.Contains(b.calls, "replay-refused") {
					t.Fatal("repeated launch", b.calls)
				}
				t.Log("no repeated launch")
			})
			data, err := os.ReadFile(filepath.Join(g.root, "installation"))
			disclosureOK(t, err)
			var envelope struct{ Record fi.SpotRecord }
			disclosureOK(t, json.Unmarshal(data, &envelope))
			c := envelope.Record.Claim
			if c == nil || c.Transfer == nil || c.Transfer.Report != "report.json" ||
				strings.Contains(string(data), "private-other") {
				t.Fatal("missing selected permission or private disclosure")
			}
			t.Run("exact-vector", func(t *testing.T) {
				want := []string{"scripts/in-devenv", "-c", "just check-changed"}
				if !slices.Equal(c.Projection.Argv, want) || !slices.Equal(r.intent.Plan.Manifest.Argv, want) {
					t.Fatal("changed argv")
				}
				t.Logf("unchanged argv=%q", want)
			})
		})
	}
}

func disclosureReturn(t *testing.T, r *grantedSpot, auth ft.DestinationAuthority) {
	t.Helper()
	ctx := t.Context()
	policy, err := auth.Authorize(
		ctx,
		&wire.Frame{
			Version:   ft.ProtocolVersion,
			Fence:     r.intent.Plan.Fence,
			Operation: &wire.Frame_Launch{Launch: &wire.Launch{}},
		},
	)
	disclosureOK(t, err)
	root := t.TempDir()
	ws := ft.Workspace{Plan: r.intent.Plan, Policy: policy, Root: root}
	installed := ft.Installed{
		Workspace:  ws,
		Reports:    filepath.Join(root, "outputs"),
		TreeSHA256: ws.Plan.Manifest.InstalledTreeSha256,
	}
	disclosureOK(t, os.Mkdir(installed.Reports, 0700))
	const report = `{"ok":true}`
	disclosureOK(t, os.WriteFile(filepath.Join(installed.Reports, "report.json"), []byte(report), 0600))
	disclosureOK(
		t,
		os.WriteFile(
			filepath.Join(installed.Reports, "diagnostic.dump"),
			[]byte("stack\nAuthorization: private\nend"),
			0600,
		),
	)
	spool, err := ft.NewEgress().Open(ctx, ws, filepath.Join(root, "worker"))
	disclosureOK(t, err)
	defer func() { disclosureOK(t, spool.Close()) }()
	f := ws.Plan.Fence
	receipt, err := spool.Finish(
		ctx,
		installed,
		ft.Observation{
			Scope: ft.Scope{Fence: f, ID: "scope", Incarnation: "instance"},
			Empty: true,
			State: ft.ScopeExited,
			Result: &fv.FleetResult{
				Machine:    f.Machine,
				AttemptId:  f.AttemptId,
				LeaseId:    f.LeaseId,
				Outcome:    fv.FleetOutcome_FLEET_OUTCOME_FAILED,
				ExitStatus: proto.Int32(1),
			},
			Readings: &fv.FleetReadings{Machine: f.Machine, AttemptId: f.AttemptId, WallUsec: proto.Int64(0)},
		},
	)
	disclosureOK(t, err)
	in, err := ft.NewResultStore(filepath.Join(root, "controller")).Begin(ctx, ws.Plan, r.access.Policy, nil)
	disclosureOK(t, err)
	defer func() { disclosureOK(t, in.Close()) }()
	disclosureOK(t, in.Accept(ctx, receipt))
	digest, err := ft.ReceiptSHA256(f, receipt)
	disclosureOK(t, err)
	want := map[string]string{"report.json": report, "diagnostic.dump": "stack\nAuthorization: [redacted]\nend"}
	for _, artifact := range receipt.Artifacts {
		collect := &wire.Collect{ReceiptSha256: digest, Sha256: artifact.Evidence.Sha256}
		_, err = auth.Authorize(
			ctx,
			&wire.Frame{Version: ft.ProtocolVersion, Fence: f, Operation: &wire.Frame_Collect{Collect: collect}},
		)
		disclosureOK(t, err)
		var data strings.Builder
		disclosureOK(
			t,
			spool.Collect(
				ctx,
				collect,
				func(chunk *wire.Chunk) error {
					data.Write(chunk.Data)
					return in.WriteChunk(ctx, chunk)
				},
			),
		)
		name := artifact.Output.Path
		if data.String() != want[name] || artifact.Evidence.Sha256 != policyHash(want[name]) {
			t.Fatalf("wrong digest or redaction for %s", name)
		}
		delete(want, name)
	}
	stage, err := in.Seal(ctx)
	disclosureOK(t, err)
	if len(want) != 0 || stage.ReceiptSHA256 != digest {
		t.Fatal("incomplete return")
	}
	t.Logf("verified report sha256=%s and redacted dump", policyHash(report))
}
