package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/fleet"
	fi "github.com/joshsymonds/orrery/internal/fleetinstall"
	ft "github.com/joshsymonds/orrery/internal/fleettransport"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/hostrelay"
	"github.com/joshsymonds/orrery/internal/hosts"
	"github.com/joshsymonds/orrery/internal/store"
)

const disclosureChange = "unit/print"
const diagnosticDump = "test-artifacts/diagnostic.dump"

func disclosureRelease(t *testing.T, manifest fleet.Declaration, reports map[string]string) fi.RuntimeReader {
	t.Helper()
	section := fi.TransferRestrictions{Version: fi.TransferVersion}
	for name, report := range reports {
		paths := []string{diagnosticDump}
		if report != "" {
			paths = append([]string{report}, paths...)
		}
		section.Rules = append(
			section.Rules,
			fi.TransferRule{
				Profile:   name,
				Argv:      manifest.Profiles[name].Argv,
				Report:    report,
				Redaction: fi.RedactionNone,
				Outputs: fleet.Outputs{
					Paths:    paths,
					MaxBytes: 268435456,
					Return:   fleet.DeliveryReturn,
					Dump:     fleet.DeliveryReturn,
				},
				Uses: []ft.MaterialUse{ft.Code, ft.Comparison, fi.ToolMaterial},
			},
		)
	}
	data, err := section.Canonical()
	stagingCheck(t, err)
	const root = "/nix/store/tools"
	inputs := fi.BuildInputs{
		Store:              map[string]string{root: policyHash("nar")},
		Nix:                root,
		Bash:               root,
		Coreutils:          root,
		Devenv:             root,
		NixSHA256:          policyHash("nix"),
		RegistrationSHA256: policyHash("db"),
	}
	record := func(k string, value any, transfer json.RawMessage) string {
		raw, encodeErr := json.Marshal(
			map[string]any{
				"System":   map[string]string{"amd64": "x86_64-linux", "arm64": "aarch64-linux"}[runtime.GOARCH],
				"Lock":     policyHash("locked"),
				"Entry":    "devenv",
				k:          value,
				"Transfer": transfer,
			},
		)
		stagingCheck(t, encodeErr)
		return string(raw)
	}
	bootstrap := record("Inputs", inputs, nil)
	disclosure := record(
		"Members",
		[]fi.ObjectPin{{Use: fi.ToolMaterial, Kind: "tool", Path: "bin", SHA256: policyHash("bin")}},
		data,
	)
	reader, commit := installedArtifacts(t)
	release, err := reader.Release(t.Context())
	stagingCheck(t, err)
	dir := filepath.Join(release.Output, "share/orrery")
	descriptor, err := os.ReadFile(filepath.Join(dir, "fleet-runtime"))
	stagingCheck(t, err)
	stagingCheck(t, os.Chmod(dir, 0700))
	for file, body := range map[string]string{"fleet-bootstrap": bootstrap, "fleet-disclosure": disclosure, "fleet-runtime": string(descriptor) + policyHash(bootstrap) + " " + policyHash(disclosure) + "\n"} {
		path := filepath.Join(dir, file)
		if file == "fleet-runtime" {
			stagingCheck(t, os.Remove(path))
		}
		stagingCheck(t, os.WriteFile(path, []byte(body), 0555))
	}
	stagingCheck(t, os.Chmod(dir, 0555))
	reader.Release = func(ctx context.Context) (fi.RuntimeRelease, error) {
		return fi.ReleaseOutput(ctx, release.Output, commit)
	}
	return reader
}

type disclosureHome struct {
	*productionHome
	git        policyFixture
	code, base string
	manifest   fleet.Declaration
	reader     fi.RuntimeReader
	db         *sql.DB
}

func (d *disclosureHome) execute(t *testing.T, query string, args ...any) {
	t.Helper()
	_, err := d.db.ExecContext(t.Context(), query, args...)
	stagingCheck(t, err)
}

func newDisclosureHome(t *testing.T, reports map[string]string) *disclosureHome {
	t.Helper()
	h := productionFixture(t)
	f := policyFixture{repo: h.jobs["original"].Binding.Selection.Repository, host: hostexec.NewLocal()}
	f.commit(t, "devenv.lock", "locked")
	read := func(name string) string {
		data, err := os.ReadFile(filepath.Join("../..", name))
		stagingCheck(t, err)
		return string(data)
	}
	f.commit(t, ".orrery/project.toml", read(".orrery/project.toml"))
	raw := read(fleet.DeclarationPath)
	manifest, err := (fleet.TOMLParser{}).Parse([]byte(raw))
	stagingCheck(t, err)
	base := f.commit(t, fleet.DeclarationPath, raw)
	code := f.commit(t, "source", "checked")
	f.git(t, "update-ref", "refs/remotes/origin/main", base)
	db, err := sql.Open("sqlite3", filepath.Join(h.State, "orrery.db"))
	stagingCheck(t, err)
	t.Cleanup(func() {
		if closeErr := db.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	})
	d := &disclosureHome{h, f, code, base, manifest, disclosureRelease(t, manifest, reports), db}
	d.execute(t, "UPDATE epics SET host='desk',stored_base=? WHERE id=?", code, disclosureChange)
	spec := evidence.Item{Capture: manifest.Profiles["capture"].Argv, Limit: 30}
	item, err := json.Marshal(spec)
	stagingCheck(t, err)
	d.execute(t, "INSERT INTO epic_requirements VALUES (?,1,'R1','claim','','',?)", disclosureChange, string(item))
	for name, body := range map[string]string{"hosts.toml": strings.ReplaceAll(h.Files["hosts.toml"], "lab.invalid", "127.0.0.2"), "classes.toml": strings.ReplaceAll(h.Files["classes.toml"], "fixed", "home")} {
		stagingCheck(t, os.WriteFile(filepath.Join(h.Config, name), []byte(body), 0600))
	}
	h.state.Machines, err = hosts.Load(h.Getenv)
	stagingCheck(t, err)
	hostMap, ok := h.state.Hosts.(hostexec.Map)
	if !ok {
		t.Fatal("missing synthetic host map")
	}
	hostMap["lab"] = publicationHost{
		&productionOrigin{Host: hostexec.NewLocal(), machine: "lab", boot: "boot-lab"},
		h.Home,
	}
	return d
}

func (d *disclosureHome) openReaders(t *testing.T) *productionReaders {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	who := new(publicationWho)
	relay, err := hostrelay.Listen(
		ctx,
		hostrelay.Config{
			WhoIs:   who,
			Secret:  "synthetic-service-secret",
			Address: "127.0.0.1:0",
			Hosts:   d.state.Machines.Hosts,
			Handler: http.NotFoundHandler(),
		},
	)
	stagingCheck(t, err)
	who.address = relay.Addr().String()
	stopped := make(chan error, 1)
	go func() { stopped <- relay.Serve(ctx) }()
	t.Cleanup(func() {
		cancel()
		if e := <-stopped; e != nil {
			t.Error(e)
		}
	})
	p := &productionReaders{
		state:       d.state,
		connections: d.connections,
		root:        d.root,
		runtime:     d.reader,
		builders:    make(map[string]fi.DeploymentPorts),
	}
	p.state.Relay = relay
	p.connections.Release = d.reader.Release
	failures, err := p.publishController(ctx)
	stagingCheck(t, err)
	policy, err := p.policy(ctx, p.generation.Commit)
	stagingCheck(t, err)
	if len(policy.Projects) != 1 || len(policy.Projects[0].Rules) != 4 || len(policy.Paths) == 0 {
		t.Fatalf("publication failures=%v projects=%d paths=%d", failures, len(policy.Projects), len(policy.Paths))
	}
	for _, site := range policy.Sites {
		if !site.Endpoint.Host.Worker {
			continue
		}
		binding := policy.binding(site)
		ports, toolsErr := d.tools(
			ctx,
			p.state,
			FixedService{
				Peer: hostrelay.FixedPeer{
					Binding: binding,
					Current: func(context.Context) (fi.FixedBinding, error) { return binding, nil },
				},
			},
		)
		stagingCheck(t, toolsErr)
		p.fixed = map[string]FixedService{binding.Worker.Name: {Peer: hostrelay.FixedPeer{Binding: binding}}}
		p.builders[binding.Worker.Name] = ports
	}
	return p
}

func (d *disclosureHome) producer(t *testing.T, name string) (enginehost.FleetInvocation, fv.FleetWorkKind) {
	t.Helper()
	ctx := t.Context()
	argv := d.manifest.Profiles[name].Argv
	inv := enginehost.FleetInvocation{
		ID:         name,
		Host:       d.origin.Name,
		Repository: d.git.repo,
		Workspace:  d.git.repo,
		Revision:   d.code,
		Argv:       argv,
		Launch:     argv,
		Limit:      30 * time.Second,
		Epic:       disclosureChange,
	}
	switch name {
	case "capture":
		inv.Kind = grants.KindCapture
		stagingCheck(
			t,
			d.Store.AddEvidenceRun(
				ctx,
				store.EvidenceRun{
					ID:       name,
					Epic:     inv.Epic,
					Item:     "R1",
					Revision: d.code,
					Phase:    "green",
					Source:   "captured",
					Created:  d.At,
					Spec:     evidence.Item{Capture: argv, Limit: 30},
				},
			),
		)
		return inv, fv.FleetWorkKind_FLEET_WORK_KIND_EVIDENCE_RUN
	case "command":
		inv.Kind, inv.Step = grants.KindCommand, "writer"
		stagingCheck(
			t,
			d.Store.ApplyEngine(
				ctx,
				[]store.EngineOp{
					store.StepAdd{
						ID:        inv.Step,
						Agent:     "implementer",
						Prompt:    "work",
						Workspace: d.git.repo,
						Epic:      inv.Epic,
						Host:      inv.Host,
					},
				},
				d.At,
			),
		)
		id, err := d.Store.AddCommandRun(
			ctx,
			store.CommandRun{
				Caller:     inv.Step,
				Host:       inv.Host,
				Dir:        d.git.repo,
				Repository: d.git.repo,
				Argv:       argv,
				Run:        argv,
				Limit:      inv.Limit,
				Created:    d.At,
				State:      store.CommandQueued,
			},
		)
		stagingCheck(t, err)
		inv.ID = strconv.FormatInt(id, 10)
		return inv, fv.FleetWorkKind_FLEET_WORK_KIND_COMMAND
	default:
		inv.Kind, inv.Gate = grants.KindNodeCheck, name
		stagingCheck(
			t,
			d.Store.AddNodeCheck(
				ctx,
				store.NodeCheck{ID: name, Epic: inv.Epic, Gate: name, Revision: d.code, Argv: argv, Limit: 30},
				d.At,
			),
		)
		return inv, fv.FleetWorkKind_FLEET_WORK_KIND_GATE
	}
}

func (d *disclosureHome) publishWork(t *testing.T, p *productionReaders, name, report string) fi.Work {
	t.Helper()
	ctx := t.Context()
	inv, kind := d.producer(t, name)
	jobs := p.occurrences(p.state)
	policy, err := p.policy(ctx, p.generation.Commit)
	stagingCheck(t, err)
	installed, err := p.runtime.Verify(ctx, p.generation.Commit)
	stagingCheck(t, err)
	pol, caps, err := policy.Pins()
	stagingCheck(t, err)
	origin := authorizedOrigin(d.origin, policy.Projects[0], pol, caps, installed.Pins.Runner)
	origin.Host = d.originHost
	origin.Publish = jobs.issue
	auth, err := enginehost.FleetWorkFactory(
		func(context.Context, string, string) (enginehost.FleetOrigin, error) { return origin, nil },
	)(
		ctx,
		p.state.FleetInstallation,
		nil,
	)
	stagingCheck(t, err)
	source, err := auth.Resolve(ctx, inv)
	stagingCheck(t, err)
	if source.Verified.Report != report {
		t.Fatal("wrong protected report", source.Verified.Report)
	}
	in := source.Inputs
	b := fleet.Binding{
		RequestID:    in.RequestID,
		Arrived:      source.Arrived,
		Argv:         inv.Argv,
		Keys:         []*fv.FleetWorkKey{{Kind: kind, WorkId: inv.ID, Repository: d.git.repo}},
		Origin:       in.Origin,
		Selection:    in.Selection,
		Checkout:     in.Checkout,
		Runner:       in.Runner,
		Policy:       in.Policy,
		Capabilities: in.Capabilities,
		Submitted:    in.Submitted,
		Prior:        in.Prior,
		Provenance:   in.Provenance,
	}
	req, err := auth.Bind(ctx, b)
	stagingCheck(t, err)
	stagingCheck(t, source.Publish(ctx, &b, req))
	stagingCheck(t, d.Store.SaveFleetRequest(ctx, req))
	job, err := jobs.approval(ctx, req)
	stagingCheck(t, err)
	work, err := policy.Resolve(
		ctx,
		d.origin,
		fi.Job{Binding: b, Source: job.Source},
		fleet.OnOrigin(d.originHost),
		req,
	)
	stagingCheck(t, err)
	scope, err := work.ScopeFor(ctx, fleet.OnOrigin(d.originHost), job.Limits, nil)
	stagingCheck(t, err)
	work.Scope = scope
	counts := make(map[string]int)
	for _, pin := range scope.Objects {
		if len(pin.SHA256) != 64 || pin.Commit != d.code && pin.Commit != d.base {
			t.Fatal("unrelated material", pin)
		}
		switch pin.Kind {
		case "tree", "commit":
			counts[pin.Kind]++
		case "blob":
			switch {
			case pin.Use == ft.Code && pin.Commit == d.code:
				counts["code"]++
			case pin.Use == ft.Comparison && pin.Commit == d.base:
				counts["base"]++
			default:
				t.Fatal("wrong revision use")
			}
		}
	}
	out := scope.Outputs
	if counts["code"] != 5 || counts["base"] != 4 || counts["tree"] != 4 || counts["commit"] != 2 ||
		len(scope.Objects) != 15 ||
		out.MaxBytes != 268435456 ||
		out.Dump != fleet.DeliveryReturn ||
		!slices.Contains(out.Paths, diagnosticDump) ||
		!slices.Equal(out.Paths, d.manifest.Profiles[name].Outputs.Paths) {
		t.Fatalf("material=%v output=%v", counts, out)
	}
	t.Logf(
		"report=%q dump=%s bytes=%d code=%d base=%d trees=%d commits=%d",
		report,
		diagnosticDump,
		out.MaxBytes,
		counts["code"],
		counts["base"],
		counts["tree"],
		counts["commit"],
	)
	return work
}

func TestFleetR9_ControllerDisclosure(t *testing.T) {
	ctx := t.Context()
	reports := map[string]string{
		"check":         "test-artifacts/check.json",
		"check_changed": "test-artifacts/check-changed.json",
		"capture":       "",
		"command":       "",
	}
	d := newDisclosureHome(t, reports)
	p := d.openReaders(t)
	var work fi.Work
	for _, name := range []string{"check", "check_changed", "capture", "command"} {
		if !t.Run(name, func(t *testing.T) { work = d.publishWork(t, p, name, reports[name]) }) {
			return
		}
	}
	req := work.Request
	t.Run("restart", func(t *testing.T) {
		p = d.openReaders(t)
		_, err := p.occurrences(p.state).approval(ctx, req)
		stagingCheck(t, err)
	})
	t.Run("cold", func(t *testing.T) {
		job, err := p.occurrences(p.state).approval(ctx, req)
		stagingCheck(t, err)
		policy, err := p.policy(ctx, p.generation.Commit)
		stagingCheck(t, err)
		installed, err := p.runtime.Verify(ctx, p.generation.Commit)
		stagingCheck(t, err)
		installed.Pins.Policy, installed.Pins.Capabilities, err = policy.Pins()
		stagingCheck(t, err)
		work.ColdBuilders = make(map[string]string)
		stagingCheck(
			t,
			readBuilder(ctx, &work.Job, p.builders[job.Builder], work, installed, fleet.History{Request: req}, job),
		)
		if work.ColdBuilders[job.Builder] == "" || d.proofs != 0 || d.reads == 0 {
			t.Fatal("missing cold eligibility")
		}
		for _, site := range policy.Sites {
			if site.Endpoint.Host.Name != job.Builder {
				continue
			}
			git := fleet.OnOrigin(d.originHost)
			jobs := p.occurrences(p.state)
			reader := releaseReader{
				ReleasePolicy: ReleasePolicy{jobs: &jobs},
				exports:       installedExports{service: InstalledServices{deployments: p.builders}},
			}
			ep := PolicyEndpoint{Route: fi.RouteBinding{Endpoint: site.Endpoint}, Local: site.Local}
			origin := releasedOrigin{git: git, runtime: installed}
			stagingCheck(t, reader.authorizeEndpoint(ctx, origin, work, &ep))
			if !ep.Route.Endpoint.Policy.Cold || ep.Route.Endpoint.Policy.BuildInput != work.ColdBuilders[job.Builder] {
				t.Fatal("cold policy did not bind the builder")
			}
			ep.Local.Transfers = nil
			if reader.authorizeEndpoint(ctx, origin, work, &ep) == nil {
				t.Fatal("site without disclosure authority accepted")
			}
			ports, siteErr := jobs.ports(work, site.Endpoint.Host, true)
			stagingCheck(t, siteErr)
			evidence, observeErr := ports.Observe(ctx, req.RequestId)
			stagingCheck(t, observeErr)
			if !slices.Equal(evidence.Scope.Objects, job.Limits.Objects) {
				t.Fatal("withheld approval changed material")
			}
			altered := work
			altered.Scope.Objects = slices.Clone(work.Scope.Objects)
			altered.Scope.Objects[0].SHA256 = policyHash("unrelated material")
			stale, staleErr := jobs.ports(altered, site.Endpoint.Host, true)
			stagingCheck(t, staleErr)
			if _, observeErr = stale.Observe(ctx, req.RequestId); observeErr == nil {
				t.Fatal("substituted material reached approval")
			}
			probe := &approvalProbe{peer: ports.Binding}
			ports.Connection = probe
			ports.Intent = func(context.Context, ft.Key) (ft.Intent, error) { return ft.Intent{}, fi.ErrApprovalAbsent }
			withheld := &wire.Fence{RequestId: req.RequestId, AttemptId: "withheld"}
			if ports.Send(ctx, p.generation, withheld) == nil || probe.deliveries != 0 {
				t.Fatal("pre-grant disclosure")
			}
			t.Logf(
				"cold eligible before any receipt, receipts=%d pre-grant transfers=%d evaluations=0, missing endpoint policy refused",
				d.proofs,
				probe.deliveries,
			)
			return
		}
		t.Fatal("missing eligible site")
	})
	t.Run("excessive", func(t *testing.T) {
		for _, change := range []func(*fleet.Profile){
			func(p *fleet.Profile) { p.Outputs.MaxBytes++ },
			func(p *fleet.Profile) { p.Outputs.Paths = []string{"private"} },
			func(p *fleet.Profile) { p.Locality = fleet.LocalityOrigin },
			func(p *fleet.Profile) { p.Inputs.Portable = []string{"undeclared"} },
		} {
			altered := work
			change(&altered.Profile)
			if _, err := altered.Disclosure(ctx, fleet.OnOrigin(d.originHost), *work.Rule.Transfer); err == nil {
				t.Fatal("expanded disclosure")
			}
		}
		t.Log("changed paths, excessive size, expanded locality and undeclared material refused")
	})
	t.Run("substitution", func(t *testing.T) {
		for _, edit := range []func(*fv.FleetRequest){func(r *fv.FleetRequest) { r.Keys[0].Repository = "/other" }, func(r *fv.FleetRequest) { r.Pins.CodeRevision.Commit = d.base }} {
			changed := proto.CloneOf(req)
			edit(changed)
			if _, err := p.occurrences(p.state).approval(ctx, changed); err == nil {
				t.Fatal("substitution accepted")
			}
		}
		d.execute(t, "UPDATE epics SET stored_base=? WHERE id=?", d.base, disclosureChange)
		if _, err := p.occurrences(p.state).approval(ctx, req); err == nil {
			t.Fatal("changed agreement revision accepted")
		}
		d.execute(t, "UPDATE epics SET stored_base=? WHERE id=?", d.code, disclosureChange)
		_, err := p.occurrences(p.state).approval(ctx, req)
		stagingCheck(t, err)
		d.execute(t, "UPDATE command_runs SET state='ended' WHERE id=?", req.Keys[0].WorkId)
		if _, err := p.occurrences(p.state).approval(ctx, req); err == nil {
			t.Fatal("changed producer accepted")
		}
		t.Log("repository, revision and ended producer refused")
	})
}

// TestFleetR9_CurrentProducerReviewedSubcommand pins who may produce a work item. An ordinary capture needs its argv in the
// agreement's evidence vectors. A reviewed reporter subcommand is not an evidence vector: it is authorized only as the argv
// its reviewed original approved, under that original's own change and a rule that carries the reviewed roles. Neither the
// roles alone, nor an argv alone, nor another change's agreement authorizes it.
func TestFleetR9_CurrentProducerReviewedSubcommand(t *testing.T) {
	const change = "test-1234567/proof"
	argv := []string{"go", "run", "./scripts/proofproject", "run", "go-whole"}
	roles := &fi.ReviewedRoles{
		Result:     "test-artifacts/result.json",
		Members:    []string{"test-artifacts/member.txt"},
		Diagnostic: diagnosticDump,
	}
	reviewedWork := func(reviewed *fi.ReviewedRoles, kind fv.FleetWorkKind) fi.Work {
		rule := fi.Rule{Argv: argv, Profile: "run"}
		if reviewed != nil {
			rule.Transfer = &fi.TransferRule{Reviewed: reviewed}
		}
		return fi.Work{
			Job:     fi.Job{Binding: fleet.Binding{Argv: argv}},
			Rule:    rule,
			Request: &fv.FleetRequest{Keys: []*fv.FleetWorkKey{{Kind: kind}}},
		}
	}
	capture := fv.FleetWorkKind_FLEET_WORK_KIND_CAPTURE
	agreement := store.FleetAgreement{Change: change}
	cases := []struct {
		name      string
		agreement store.FleetAgreement
		change    string
		work      fi.Work
		reviewed  []string
		want      bool
	}{
		{
			name:      "reviewed subcommand of the attributed change, with reviewed roles and the approved argv",
			agreement: agreement, change: change, work: reviewedWork(roles, capture), reviewed: argv, want: true,
		},
		{
			name:      "reviewed roles from another change's agreement",
			agreement: store.FleetAgreement{Change: "test-1234567/other"}, change: change,
			work: reviewedWork(roles, capture), reviewed: argv,
		},
		{
			name:      "approved argv differs from the rule's argv",
			agreement: agreement, change: change, work: reviewedWork(roles, capture),
			reviewed: []string{"go", "run", "./scripts/proofproject", "discover", "go-whole"},
		},
		{
			name:      "reviewed roles without a reviewed original",
			agreement: agreement, change: change, work: reviewedWork(roles, capture),
		},
		{
			name:      "argv with no reviewed roles on the rule",
			agreement: agreement, change: change, work: reviewedWork(nil, capture), reviewed: argv,
		},
		{
			name:      "ordinary capture whose argv is an evidence vector",
			agreement: store.FleetAgreement{Change: change, Evidence: [][]string{argv}}, change: change,
			work: reviewedWork(nil, capture), want: true,
		},
		{
			name:      "ordinary capture whose argv is not an evidence vector",
			agreement: store.FleetAgreement{Change: change, Evidence: [][]string{{"go", "test"}}}, change: change,
			work: reviewedWork(nil, capture),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := currentProducer(tc.agreement, tc.change, tc.work, tc.reviewed); got != tc.want {
				t.Fatalf("currentProducer = %t, want %t", got, tc.want)
			}
		})
	}
}
