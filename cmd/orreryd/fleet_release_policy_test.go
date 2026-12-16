package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetinstall"
	"github.com/joshsymonds/orrery/internal/fleetinventory"
	ft "github.com/joshsymonds/orrery/internal/fleettransport"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/releasestep"
	"github.com/joshsymonds/orrery/internal/store"
)

const policyDeclaration = `version=1
[profiles.print]
argv=["print","proof"]
tree="."
base="edited"
edits=["text"]
locality="origin"
routes=[{class="lab", name="press"}]
toolchain={lock="lock",entry="print",cache="attempt"}
inputs={portable=["page"],site_bound=["private/raw"]}
outputs={paths=["proof"],max_bytes=32,return="local",dump="deny"}
capabilities={platform="linux", tools=["print"]}
exclusive={host=false,device=false,resources=[]}
minimum={cpu_cores=1}
estimate={cpu_cores=1}
`

func policyDelivery(t *testing.T, st *store.Store, file string, p store.FleetRelease) {
	t.Helper()
	ctx := t.Context()
	at := time.Unix(100, 0)
	if err := st.ProposeContract(
		ctx,
		p.Contract,
		store.ContractVersion{Title: "Publish", Body: "{}", Writer: "writer", At: 1},
	); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite3", file)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	}()
	for _, query := range []string{
		"INSERT INTO delivery_agreements VALUES ('unit','unit')",
		`INSERT INTO delivery_plans VALUES ('unit',1,1,'{"revision":1,"version":1,"changes":[{"id":"unit/print","authorizedVersion":1,"authorizedPlan":1,"specification":"{}"}]}')`,
		"INSERT INTO delivery_changes VALUES ('unit/print','unit',1,1,1,0,1,1)",
		"INSERT INTO delivery_decisions VALUES ('unit',1,'begin',1,1,'owner','',2,'ship','','','','')",
	} {
		if _, err = db.ExecContext(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	if err = st.CreateEpic(
		ctx,
		store.ChangeRow{
			ID:         p.Change,
			Repository: p.Repository,
			Created:    at,
			Changed:    at,
			Phase:      "released",
			ReleaseSteps: []store.EpicReleaseStep{
				{
					Step: "Install",
					Kind: releasestep.KindCommand,
					Params: releasestep.Params{
						Check: []string{"verify-ref", fleet.InstalledRef, "{candidate}"},
						Run:   []string{"install-ref", "{candidate}"},
					},
				},
			},
		},
	); err != nil {
		t.Fatal(err)
	}
	if err = st.RecordCandidate(
		ctx,
		p.Change,
		store.ReleaseRun{Attempt: 1, Head: p.Commit, Passed: true, At: at},
	); err != nil {
		t.Fatal(err)
	}
	if err = st.RecordRelease(
		ctx,
		p.Change,
		store.ReleaseRun{
			Part:     store.ReleasePartStep,
			Position: 1,
			Attempt:  1,
			Step:     "Install",
			Start:    p.Commit,
			End:      "done",
			Head:     p.Commit,
			Passed:   true,
			At:       at,
			Evidence: "check verify-ref " + fleet.InstalledRef + " " + p.Commit + " exited 0 after run: the postcondition holds",
		},
	); err != nil {
		t.Fatal(err)
	}
}

type policyFixture struct {
	repo                      string
	host                      *hostexec.Local
	d                         fleetinstall.PolicyDeployment
	job                       fleetinstall.Job
	req                       *fv.FleetRequest
	runtime                   fleetinstall.Runtime
	site                      PolicyEndpoint
	services                  workServices
	reads, prepares, contacts int
	// granted and grantErr are what the synthetic verified installed release answers for its transfer rules.
	granted  []fleetinstall.TransferRule
	grantErr error
}

func (f *policyFixture) git(t *testing.T, args ...string) string {
	t.Helper()
	data, err := f.host.Git(t.Context(), hostexec.GitCall{Dir: f.repo, Args: args, Env: []string{
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "GIT_AUTHOR_NAME=test", "GIT_COMMITTER_NAME=test",
		"GIT_AUTHOR_EMAIL=test@example.invalid", "GIT_COMMITTER_EMAIL=test@example.invalid",
		"GIT_AUTHOR_DATE=2001-01-01T00:00:00Z", "GIT_COMMITTER_DATE=2001-01-01T00:00:00Z"}})
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(data))
}

func (f *policyFixture) commit(t *testing.T, name, data string) string {
	t.Helper()
	file := filepath.Join(f.repo, name)
	if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	f.git(t, "add", "-A")
	f.git(t, "commit", "-qm", "work")
	return f.git(t, "rev-parse", "HEAD")
}

func (f *policyFixture) Ready(
	_ context.Context,
	work fleetinstall.Work,
	r fleetinstall.Runtime,
	p *ft.Policy,
	_ fleet.Authority,
) error {
	f.reads++
	if !proto.Equal(work.Request, f.req) || r.Commit != f.runtime.Commit ||
		p.Tool.ClosureSHA256 != policyHash("export") ||
		p.Tool.LockSHA256 != f.req.Pins.LockSha256 {
		return errors.New("changed independent readiness")
	}
	return nil
}

func (f *policyFixture) Prepare(
	_ context.Context,
	_ fleet.Binding,
	_ fleetinstall.Runtime,
	p ft.Policy,
) (fleetinstall.LockedExport, error) {
	f.prepares++
	return fleetinstall.LockedExport{Revision: "export", Tool: p.Tool}, nil
}

func (f *policyFixture) Deliver(
	context.Context,
	ft.Execution,
	ft.Access,
	fleetinstall.LockedExport,
) (ft.ToolConfig, error) {
	f.contacts++
	return ft.ToolConfig{}, errors.New("unexpected delivery")
}

func policyHash(value string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(value))) }

func newPolicyFixture(t *testing.T, installed bool) *policyFixture {
	t.Helper()
	f := &policyFixture{repo: t.TempDir(), host: hostexec.NewLocal()}
	f.git(t, "init", "-q", "-b", "main")
	base := f.commit(t, "lock", "old-lock")
	code := f.commit(t, "text", "authorized")
	release := f.commit(t, fleet.DeclarationPath, policyDeclaration)
	origin := fleet.Authority{Name: "press", Machine: &fv.FleetMachine{MachineId: "machine", Incarnation: "one"},
		Mapping: "trusted", BootID: "boot", Worker: true, OriginPC: true, DeviceIDs: []string{"card", "other"}}
	p := fleetinstall.Project{Origin: origin, Repository: f.repo, CommonDir: filepath.Join(f.repo, ".git"),
		DeclarationSHA256: policyHash(policyDeclaration), Source: fv.FleetSource_FLEET_SOURCE_PROJECT}
	file := filepath.Join(t.TempDir(), "state.db")
	st := openPaneStore(t, file)
	if installed {
		f.git(t, "update-ref", fleet.InstalledRef, release)
		p.Source = fv.FleetSource_FLEET_SOURCE_INSTALLED
		p.Release = store.FleetRelease{
			Contract:   "unit",
			Change:     "unit/print",
			Repository: f.repo,
			Command:    "Install",
			Position:   1,
			Commit:     release,
			Version:    1,
			Plan:       1,
		}
		policyDelivery(t, st, file, p.Release)
	} else {
		code = release
		base = ""
	}
	sel := fleet.Selection{Repository: f.repo, CommonDir: p.CommonDir, CodeCommit: code, RequiredSource: p.Source,
		InstalledCommit: p.Release.Commit, RequiredProfile: "print"}
	limit := fleetinstall.Limits{
		Code:       []string{"lock", "text", fleet.DeclarationPath},
		Comparison: []string{"lock"},
		Site:       []string{"private/raw"},
		Devices:    []string{"card"},
		Portable:   []string{"page"},
		Edits:      []string{"text"},
		Redactions: [][]byte{[]byte("GAME-CANARY"), []byte("SECRET-CANARY")},
		Outputs: fleet.Outputs{
			Paths:    []string{"proof"},
			MaxBytes: 32,
			Return:   fleet.DeliveryLocal,
			Dump:     fleet.DeliveryDeny,
		},
	}
	f.job.Scope = fleetinstall.Scope{Outputs: limit.Outputs, Devices: []string{"card", "other"}}
	f.job.Source = ft.SourceInputs{
		BaseCommit: base,
		Portable:   []ft.FileData{{Path: "page", Mode: 0100644, Data: []byte("public")}},
	}
	f.job.Scope.Objects = append(
		f.job.Scope.Objects,
		fleetinstall.PinMaterial(
			ft.Material{
				Use:    ft.Portable,
				Object: fleet.SnapshotObject{Path: "page", Mode: 0100644, Kind: "blob", Data: []byte("public")},
			},
		),
	)
	git := fleet.OnOrigin(f.host)
	_, err := git.Snapshot(t.Context(), fleet.SnapshotRequest{Selection: sel, Tree: ".", BaseCommit: base,
		Approve: func(_ context.Context, obj fleet.SnapshotObject) error {
			use := ft.Comparison
			if obj.Kind != "blob" {
				limit.Metadata = append(limit.Metadata, obj.OID)
			} else if obj.Commit == code {
				use = ft.Code
			}
			f.job.Scope.Objects = append(
				f.job.Scope.Objects,
				fleetinstall.PinMaterial(ft.Material{Use: use, Object: obj}),
			)
			return nil
		}})
	if err != nil {
		t.Fatal(err)
	}
	argv := []string{"print", "proof"}
	p.Rules = []fleetinstall.Rule{{Argv: argv, Profile: "print", Limits: limit}}
	f.d = fleetinstall.PolicyDeployment{Projects: []fleetinstall.Project{p},
		Catalog: fleet.Catalog{Platforms: []string{"linux"}, Tools: []string{"print"}, Entries: []string{"print"}}}
	policy, caps, err := f.d.Pins()
	if err != nil {
		t.Fatal(err)
	}
	runner := &fv.FleetComponent{Version: "v1", Sha256: policyHash("runner")}
	pins := fleet.ExecutionPins{Runner: runner, Policy: policy, Capabilities: caps, Helper: runner}
	f.runtime = fleetinstall.Runtime{Commit: release, Pins: pins}
	f.job.Binding = fleet.Binding{
		Checkout: fleet.Checkout{
			Host:       origin.Name,
			BootID:     origin.BootID,
			Mapping:    origin.Mapping,
			Directory:  f.repo,
			Comparison: base,
		},
		Selection: sel,
		RequestID: "work",
		Arrived:   time.Unix(100, 0),
		Argv:      argv,
		Origin:    origin.Machine,
		Keys: []*fv.FleetWorkKey{
			{Repository: f.repo, WorkId: "job", Kind: fv.FleetWorkKind_FLEET_WORK_KIND_COMMAND},
		},
		Runner:       runner,
		Policy:       policy,
		Capabilities: caps,
	}
	f.req, err = (fleet.LocalBinder{Resolver: git}).Bind(t.Context(), f.job.Binding)
	if err != nil {
		t.Fatal(err)
	}
	if err = st.SaveFleetRequest(t.Context(), f.req); err != nil {
		t.Fatal(err)
	}
	f.site = PolicyEndpoint{
		Route: fleetinstall.RouteBinding{
			Endpoint: fleetinventory.Endpoint{Host: origin, Local: true, Helper: runner},
			Pins:     pins,
			Authenticate: func() (fleetinstall.ServiceIdentity, bool) {
				f.contacts++
				return fleetinstall.ServiceIdentity{}, false
			},
		},
		Local: fleetinstall.LocalPolicy{
			Limits: limit,
			Site: map[string]ft.LocalInput{
				"opaque": {Target: "private/raw", Path: "/private/file", SHA256: policyHash("private")},
			},
			Devices: map[string][]string{"card": {"/dev/one"}, "other": {"/dev/two"}},
			Tool: ft.ToolConfig{
				Entry:         "print",
				LockSHA256:    policyHash("old-lock"),
				ClosureSHA256: policyHash("export"),
				Runner:        runner,
				TrustDomain:   "private",
			},
		},
	}
	r := ReleasePolicy{
		Store:      st,
		Deployment: func(context.Context) (fleetinstall.PolicyDeployment, string, error) { return f.d, release, nil },
		Origin:     func(context.Context, string) (fleet.Authority, hostexec.Host, error) { return origin, f.host, nil },
		Job:        func(context.Context, string) (fleetinstall.Job, error) { return f.job, nil },
		Topology: func(context.Context, string) ([]fleetinventory.Path, []PolicyEndpoint, error) {
			return []fleetinventory.Path{
				{
					Reach: fleet.Reach{
						Origin:      origin.Machine,
						Destination: origin.Machine,
						Route:       fleet.Route{Class: "lab", Name: "press"},
					},
				},
			}, []PolicyEndpoint{
				f.site,
			}, nil
		},
		Intent: func(context.Context, *wire.Fence) (ft.Intent, error) {
			f.contacts++
			return ft.Intent{}, errors.New("unexpected route")
		},
		Ceiling: func(context.Context, string) ([]fleetinstall.TransferRule, error) {
			return f.granted, f.grantErr
		},
	}
	f.services, err = r.Derive(func(context.Context, string) (fleetinstall.Runtime, error) { return f.runtime, nil }, f)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func TestFleetR9_ReleasePolicy(t *testing.T) {
	for _, name := range []string{"destination", "legacy-diagnostic", "released-ref", "later-project", "stale-pin", "source-denied", "comparison-denied", "local-only", "canaries", "output-escalation", "changed-policy", "wrong-origin", "wrong-vector", "missing-profile"} {
		t.Run(name, func(t *testing.T) {
			f := newPolicyFixture(t, name != "later-project")
			ctx := t.Context()
			in, err := f.services.lookup(ctx, "work")
			if err != nil {
				t.Fatal(err)
			}
			p := in.Endpoints[0].Policy
			if f.reads != 1 || f.prepares != 0 || len(p.Devices) != 1 || len(p.Devices["card"]) != 1 ||
				p.Tool.Project == "" ||
				len(p.Redactions) != 4 {
				t.Fatal("missing device, cache, redaction or tool policy")
			}
			t.Logf("verified readiness checks=%d evaluations during lookup=%d", f.reads, f.prepares)
			switch name {
			case "destination":
				checkPolicySite(t, f, in)
				return
			case "legacy-diagnostic":
				checkDiagnostic(t, f, in)
				return
			case "released-ref":
				t.Log("authorized untagged command release with older code")
				if in.Resolution.Code.Commit == in.Resolution.Declaration.Commit ||
					in.Resolution.Declaration.Commit != f.runtime.Commit ||
					in.Request.Pins.DeclarationRef != fleet.InstalledRef ||
					in.Request.Pins.LockSha256 != policyHash("old-lock") {
					t.Fatal("lost independent pins")
				}
				origin, readErr := f.services.origins(ctx, "press", f.repo)
				if readErr != nil || origin.Authorize(f.req) != nil || origin.Required(f.req.Argv) != "print" {
					t.Fatal("unbound origin")
				}
				return
			case "later-project":
				if in.Resolution.Source != fv.FleetSource_FLEET_SOURCE_PROJECT ||
					in.Resolution.Code.Commit != in.Resolution.Declaration.Commit {
					t.Fatal("joined wrong project")
				}
				return
			case "stale-pin":
				f.git(t, "update-ref", fleet.InstalledRef, f.job.Binding.Selection.CodeCommit)
			case "source-denied":
				f.site.Local.Limits.Code = []string{"lock"}
			case "comparison-denied":
				f.site.Local.Limits.Metadata = nil
			case "local-only":
				if p.SiteInputs["opaque"].Target != "private/raw" || p.Outputs.Return != fleet.DeliveryLocal {
					t.Fatal("lost local mapping")
				}
				f.site.Local.Site = nil
			case "canaries":
				for _, value := range []string{"GAME-CANARY", "SECRET-CANARY", "private"} {
					obj := fleet.SnapshotObject{Path: "page", Kind: "blob", Mode: 0100644, Data: []byte(value)}
					m := ft.Material{Use: ft.Portable, Object: obj}
					f.job.Scope.Objects = append(f.job.Scope.Objects, fleetinstall.PinMaterial(m))
					f.job.Source.Portable[0].Data = obj.Data
					_, checkErr := f.services.lookup(ctx, "work")
					if checkErr == nil || f.reads != 1 || f.prepares != 0 {
						t.Fatalf("canary check %v", checkErr)
					}
				}
				if f.contacts != 0 {
					t.Fatal("contact during disclosure refusal")
				}
				t.Log("checked 3 canary refusals, 0 contacts")
				return
			case "output-escalation":
				f.site.Local.Limits.Outputs.Paths = []string{"elsewhere"}
				if _, err = f.services.lookup(ctx, "work"); err == nil {
					t.Fatal("path escalation")
				}
				f.site.Local.Limits.Outputs.Paths = []string{"proof"}
				f.site.Local.Limits.Outputs.MaxBytes--
			case "changed-policy":
				f.d.Projects[0].Rules[0].Limits.ProjectCache = true
			case "wrong-origin":
				f.job.Binding.Checkout.BootID = "changed"
			case "wrong-vector":
				f.job.Binding.Argv = []string{"print", "other"}
			case "missing-profile":
				f.job.Binding.Selection.RequiredProfile = "missing"
			}
			if _, err = f.services.lookup(
				ctx,
				"work",
			); err == nil || f.contacts != 0 || f.reads != 1 ||
				f.prepares != 0 {
				t.Fatalf("refusal=%v contacts=%d preparations=%d", err, f.contacts, f.prepares)
			}
			t.Logf("checked refusal, 0 contacts and 0 additional preparations: %v", err)
		})
	}
}

func checkPolicySite(t *testing.T, f *policyFixture, in fleetinventory.Installation) {
	t.Helper()
	origin := f.d.Projects[0].Origin
	profile := in.Resolution.Manifest.Profiles["print"]
	profile.Toolchain.LockSHA256 = f.req.Pins.LockSha256
	route := profile.Routes[0]
	site := fleetinstall.SiteWork{
		Deployment: f.d,
		Origin:     origin,
		Job:        f.job,
		Resolution: in.Resolution,
		Local:      f.site.Local,
		Endpoint:   ft.Endpoint{Worker: origin},
		Candidate: fleet.Candidate{
			RequestID:   "work",
			Profile:     profile,
			Origin:      origin.Machine,
			Destination: origin.Machine,
			Route:       route,
			DeviceIDs:   []string{"card"},
		},
	}
	reads := 0
	authority := fleetinstall.Site{Read: func(context.Context, string, fleet.Route) (fleetinstall.SiteWork, error) {
		reads++
		return site, nil
	}}
	lease := &fv.FleetLease{Machine: origin.Machine, DeviceIds: []string{"card"}}
	grant := ft.Grant{Request: f.req, Lease: &fv.FleetRecord{Body: &fv.FleetRecord_Lease{Lease: lease}}}
	access, err := authority.Current(t.Context(), grant, route)
	if err != nil || access.Policy.AllowSource == nil ||
		access.Policy.Tool.Project != in.Endpoints[0].Policy.Tool.Project {
		t.Fatalf("destination approval: %v", err)
	}
	site.Local.Limits.Outputs.MaxBytes--
	if _, err = authority.Current(t.Context(), grant, route); err == nil {
		t.Fatal("reused old site ceiling")
	}
	site.Local.Limits.Outputs.MaxBytes++
	lease.DeviceIds = []string{"other"}
	site.Candidate.DeviceIDs = lease.DeviceIds
	if _, err = authority.Current(t.Context(), grant, route); err == nil || reads != 3 {
		t.Fatalf("device escape, reads=%d", reads)
	}
}

func checkDiagnostic(t *testing.T, f *policyFixture, in fleetinventory.Installation) {
	t.Helper()
	project := &f.d.Projects[0]
	project.Release = store.FleetRelease{}
	project.Source = fv.FleetSource_FLEET_SOURCE_LEGACY_ORIGIN_ONLY
	project.DeclarationSHA256 = ""
	profile := in.Resolution.Manifest.Profiles["print"]
	profile.Inputs = fleet.Inputs{}
	profile.Toolchain.LockSHA256 = f.req.Pins.LockSha256
	project.Rules[0].Diagnostic = profile
	project.Rules[0].Profile = ""
	binding := &f.job.Binding
	binding.Selection.InstalledCommit = ""
	binding.Selection.RequiredProfile = ""
	binding.Selection.RequiredSource = project.Source
	var err error
	binding.Policy, binding.Capabilities, err = f.d.Pins()
	if err != nil {
		t.Fatal(err)
	}
	git := fleet.OnOrigin(f.host)
	req, err := (fleet.LocalBinder{Resolver: git}).Bind(t.Context(), *binding)
	if err != nil {
		t.Fatal(err)
	}
	f.job.Source = ft.SourceInputs{}
	f.job.Scope.Objects = nil
	work, err := f.d.Resolve(t.Context(), project.Origin, f.job, git, req)
	if err != nil || !work.Request.OriginOnly || work.Profile.Locality != fleet.LocalityOrigin {
		t.Fatalf("diagnostic: %v", err)
	}
	binding.Selection.RequiredProfile = "print"
	if _, err = f.d.Resolve(t.Context(), project.Origin, f.job, git, req); err == nil {
		t.Fatal("missing required profile became a diagnostic")
	}
}

// TestFleetR9_ReviewedOriginOutputs reads the origin through the verified installed release. Only that release's reviewed
// rule maps its profile, an unverified project maps none, and conflicting rules for one profile are refused.
func TestFleetR9_ReviewedOriginOutputs(t *testing.T) {
	reviewed := fleetinstall.TransferRule{
		Profile:   "print",
		Argv:      []string{"print", "proof"},
		Redaction: fleetinstall.RedactionLocal,
		Outputs: fleet.Outputs{
			Paths:    []string{"proof/result.json", "proof/member.txt", "proof/diagnostic.dump"},
			MaxBytes: 32,
			Return:   fleet.DeliveryReturn,
			Dump:     fleet.DeliveryReturn,
		},
		Uses: []ft.MaterialUse{ft.Code},
		Reviewed: &fleetinstall.ReviewedRoles{
			Result:     "proof/result.json",
			Members:    []string{"proof/member.txt"},
			Diagnostic: "proof/diagnostic.dump",
		},
	}
	want, err := reviewed.ReviewedOutputs()
	if err != nil {
		t.Fatal(err)
	}
	// repin rebuilds the deployment's policy pins after its rules change, as an installed release would carry them.
	repin := func(t *testing.T, f *policyFixture) {
		t.Helper()
		policy, caps, pinErr := f.d.Pins()
		if pinErr != nil {
			t.Fatal(pinErr)
		}
		f.runtime.Pins.Policy, f.runtime.Pins.Capabilities = policy, caps
	}
	t.Run("verified-release", func(t *testing.T) {
		f := newPolicyFixture(t, true)
		f.d.Projects[0].Rules[0].Transfer = &reviewed
		repin(t, f)
		origin, readErr := f.services.origins(t.Context(), "press", f.repo)
		if readErr != nil {
			t.Fatal(readErr)
		}
		if !reflect.DeepEqual(origin.ReviewedOutputs, map[string][]ft.ReviewedOutput{"print": want}) {
			t.Fatalf("origin reviewed outputs: %+v", origin.ReviewedOutputs)
		}
	})
	t.Run("unverified-project", func(t *testing.T) {
		f := newPolicyFixture(t, false)
		f.d.Projects[0].Rules[0].Transfer = &reviewed
		repin(t, f)
		origin, readErr := f.services.origins(t.Context(), "press", f.repo)
		if readErr != nil {
			t.Fatal(readErr)
		}
		if origin.ReviewedOutputs != nil {
			t.Fatalf("unverified project mapped reviewed outputs: %+v", origin.ReviewedOutputs)
		}
	})
	t.Run("ambiguous-profile", func(t *testing.T) {
		f := newPolicyFixture(t, true)
		other := reviewed
		other.Argv = []string{"print", "other"}
		other.Reviewed = &fleetinstall.ReviewedRoles{
			Result:     "proof/result.json",
			Members:    []string{"proof/diagnostic.dump"},
			Diagnostic: "proof/member.txt",
		}
		f.d.Projects[0].Rules[0].Transfer = &reviewed
		f.d.Projects[0].Rules = append(f.d.Projects[0].Rules, fleetinstall.Rule{
			Argv: other.Argv, Profile: "print", Limits: f.d.Projects[0].Rules[0].Limits, Transfer: &other,
		})
		repin(t, f)
		if _, readErr := f.services.origins(t.Context(), "press", f.repo); readErr == nil {
			t.Fatal("ambiguous reviewed outputs accepted")
		}
	})
}
