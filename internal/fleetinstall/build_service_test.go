//go:build linux

package fleetinstall

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	ft "github.com/joshsymonds/orrery/internal/fleettransport"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
	"github.com/joshsymonds/orrery/internal/releasestep"
	"github.com/joshsymonds/orrery/internal/store"
)

func releaseFixture(t *testing.T, root string, m ToolManifest) RuntimeReader {
	t.Helper()
	bootstrap, err := json.Marshal(struct {
		toolSelector
		Inputs BuildInputs
	}{toolSelector{m.System, m.Lock, m.Entry}, m.Inputs})
	exportOK(t, err)
	disclosure, err := json.Marshal(struct {
		toolSelector
		Members  []ObjectPin
		Transfer json.RawMessage `json:"Transfer,omitempty"`
	}{toolSelector{m.System, m.Lock, m.Entry}, m.Members, m.Transfer})
	exportOK(t, err)
	return releaseFixtureRecords(t, root, m, bootstrap, disclosure)
}

// releaseFixtureRecords writes a verified release whose bootstrap and disclosure
// records are the given bytes, so a test can pin the exact on-disk encoding.
func releaseFixtureRecords(t *testing.T, root string, m ToolManifest, bootstrap, disclosure []byte) RuntimeReader {
	t.Helper()
	commit := strings.Repeat("a", 40)
	desc := fmt.Sprintf(
		"orrery-fleet-runtime-v1 %s 1 %s %s %s\n%s %s\n",
		m.System,
		commit,
		runtimeHash("worker"),
		runtimeHash("runner"),
		sum(bootstrap),
		sum(disclosure),
	)
	for name, data := range map[string]string{
		"bin/orrery-fleet-worker": "worker", "libexec/orrery/bwrap": "runner",
		"share/orrery/entry/devenv.lock": "locked", "share/orrery/entry/devenv.nix": "module",
		"share/orrery/commit": commit + "\n", "share/orrery/fleet-runtime": desc,
		"share/orrery/fleet-bootstrap": string(bootstrap), "share/orrery/fleet-disclosure": string(disclosure),
	} {
		path := filepath.Join(root, name)
		exportOK(t, os.MkdirAll(filepath.Dir(path), 0700))
		exportOK(t, os.WriteFile(path, []byte(data), 0555))
	}
	for _, name := range []string{".", "bin", "libexec", "libexec/orrery", "share", "share/orrery"} {
		path := filepath.Join(root, name)
		exportOK(t, os.Chmod(path, 0555))
		t.Cleanup(func() {
			if err := os.Chmod(path, 0700); err != nil {
				t.Error(err)
			}
		})
	}
	return RuntimeReader{
		Deployment: func(context.Context) (string, error) { return root, nil },
		Release: func(context.Context) (RuntimeRelease, error) {
			return RuntimeRelease{Output: root, Commit: commit, DescriptorSHA256: runtimeHash(desc)}, nil
		},
	}
}

// The disclosure record's deployment entry is read from its canonical literal
// encoding: the keys are "Deployment" and "Step" with the default spellings.
func TestDeploymentOperationReadsLiteralDisclosure(t *testing.T) {
	const disclosure = `{"System":"x86_64-linux","Lock":"lock","Entry":"devenv","Members":[],` +
		`"Deployment":{"Step":{"Step":"deploy","Target":"fleet","Undo":"undo","Kind":"command",` +
		`"Params":{"run":["make","deploy"],"check":["make","check"]},"Source":"reviewed"}}}`
	m := ToolManifest{System: "x86_64-linux", Lock: "lock", Entry: "devenv"}
	root := t.TempDir()
	exportOK(t, os.Chmod(root, 0700))
	bootstrap := []byte(`{"System":"x86_64-linux","Lock":"lock","Entry":"devenv"}`)
	reader := releaseFixtureRecords(t, root, m, bootstrap, []byte(disclosure))
	project := Project{
		Origin:     fleet.Authority{Name: "origin", OriginPC: true},
		Repository: root,
		CommonDir:  filepath.Join(root, ".git"),
	}
	commit := strings.Repeat("a", 40)
	got, err := reader.DeploymentOperation(t.Context(), commit, project)
	exportOK(t, err)
	want := store.EpicReleaseStep{
		Step:   "deploy",
		Target: "fleet",
		Undo:   "undo",
		Kind:   "command",
		Params: releasestep.Params{Run: []string{"make", "deploy"}, Check: []string{"make", "check"}},
		Source: "reviewed",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("deployment operation = %+v, want %+v", got, want)
	}
}

func approvedFixture(lock string) ToolManifest {
	const bash = "/nix/store/bash"
	m := ToolManifest{
		System: map[string]string{"amd64": "x86_64-linux", "arm64": "aarch64-linux"}[runtime.GOARCH],
		Entry:  "devenv",
		Lock:   lock,
		Inputs: BuildInputs{
			FileSHA256:         map[string]string{"devenv.lock": lock, "devenv.nix": runtimeHash("module")},
			Files:              []string{"devenv.lock", "devenv.nix"},
			Nix:                bash,
			Devenv:             bash,
			Bash:               bash,
			Coreutils:          bash,
			NixSHA256:          runtimeHash("nix"),
			RegistrationSHA256: runtimeHash("db"),
			Store:              map[string]string{bash: runtimeHash("approved NAR")},
		},
	}
	pin := func(path, data string, mode os.FileMode) {
		m.Members = append(
			m.Members,
			ObjectPin{Use: ToolMaterial, Kind: "tool", Path: path, Mode: uint32(mode), SHA256: runtimeHash(data)},
		)
	}
	for _, path := range []string{"bin", "nix", "nix/store", "nix/store/bash", "nix/store/bash/bin"} {
		pin(path, "", os.ModeDir|0700)
	}
	for _, name := range []string{"bash", "mv", "cat", "env"} {
		pin("bin/"+name, bash+"/bin/"+name, os.ModeSymlink|0777)
		pin("nix/store/bash/bin/"+name, "approved executable", 0700)
	}
	pin("devenv-env", "export PATH\nPATH='/nix/store/bash/bin'\nout='/nix/store/bash'\n", 0600)
	pin(
		"bin/devenv",
		"#!/bin/sh\n[ \"$#\" = 1 ] && [ \"$1\" = print-dev-env ] || exit 1\nexec /tool/bin/cat /tool/devenv-env\n",
		0700,
	)
	return m
}

type buildRig struct {
	*exportRig
	service    BuildService
	client     BuildClient
	request    BuildRequest
	install    BuildInstallation
	local      SiteWork
	limits     Limits
	plan       ft.Plan
	builder    FixedBinding
	controller string
}

func (b *buildRig) occurrence(t *testing.T, m ToolManifest) {
	t.Helper()
	f := b.exportRig
	source := fv.FleetSource_FLEET_SOURCE_PROJECT
	origin := fleet.Authority{
		Name:     "origin",
		Mapping:  "origin",
		BootID:   "boot",
		OriginPC: true,
		Machine:  &fv.FleetMachine{MachineId: "origin", Incarnation: "boot"},
	}
	limits := func() Limits {
		paths, err := m.Select(f.req.Pins)
		exportOK(t, err)
		return Limits{
			Tools:   paths,
			Code:    m.Inputs.Files,
			Outputs: fleet.Outputs{Return: fleet.DeliveryDeny, Dump: fleet.DeliveryDeny},
		}
	}
	b.limits = limits()
	rule := Rule{Argv: f.req.Argv, Profile: "check", Limits: limits()}
	project := Project{
		Repository:        "/paper",
		CommonDir:         "/git",
		Source:            source,
		Origin:            origin,
		DeclarationSHA256: runtimeHash("declaration"),
		Rules:             []Rule{rule},
	}
	d := PolicyDeployment{
		Projects: []Project{project},
		Catalog:  fleet.Catalog{Entries: []string{"devenv"}, Platforms: []string{"linux"}},
	}
	policy, catalog, err := d.Pins()
	exportOK(t, err)
	f.release.Pins.Policy, f.release.Pins.Capabilities = policy, catalog
	f.profile.Outputs = b.limits.Outputs
	f.profile.Capabilities.Platform = "linux"
	f.profile.Argv = f.req.Argv
	f.profile.Routes = []fleet.Route{f.work.Route}
	binding := fleet.Binding{
		RequestID: "job",
		Arrived:   time.Unix(100, 0).UTC(),
		Origin:    origin.Machine,
		Argv:      f.req.Argv,
		Keys: []*fv.FleetWorkKey{
			{Kind: fv.FleetWorkKind_FLEET_WORK_KIND_COMMAND, Repository: project.Repository, WorkId: "occurrence"},
		},
		Policy:       policy,
		Capabilities: catalog,
		Runner:       f.release.Pins.Runner,
		Checkout:     fleet.Checkout{Host: origin.Name, BootID: origin.BootID, Mapping: origin.Mapping},
		Selection: fleet.Selection{
			Repository:      project.Repository,
			CommonDir:       project.CommonDir,
			CodeCommit:      "source",
			RequiredProfile: "check",
			RequiredSource:  source,
		},
	}
	res := fleet.Resolution{
		Source:      source,
		Code:        f.req.Pins.CodeRevision,
		Declaration: &fv.FleetRevision{Commit: "source", Sha256: project.DeclarationSHA256},
		Manifest: &fleet.Declaration{
			Version:  1,
			Profiles: map[string]fleet.Profile{"check": f.profile},
		},
		LockSHA256: map[string]string{"devenv.lock": m.Lock},
	}
	f.req, _, err = res.BindApprovedProfile(binding)
	exportOK(t, err)
	f.work.Binding = binding
	b.local = SiteWork{
		Origin:     origin,
		Deployment: d,
		Resolution: res,
		Endpoint:   f.access.Endpoint,
		Local:      LocalPolicy{Tool: f.access.Policy.Tool, Limits: limits()},
		Job:        Job{Binding: binding, Scope: Scope{Outputs: b.limits.Outputs}},
	}
	for name, hash := range m.Inputs.FileSHA256 {
		b.local.Job.Scope.Objects = append(
			b.local.Job.Scope.Objects,
			ObjectPin{
				Use:    ft.Code,
				Kind:   "blob",
				Commit: "source",
				Path:   name,
				Mode:   0100644,
				OID:    "blob-" + name,
				SHA256: hash,
			},
		)
	}
}

func (b *buildRig) journal(_ context.Context, key ft.Key) (ft.OwnerEvidence, error) {
	g := b.work.Grant
	if key.RequestID != "job" || key.AttemptID != "attempt" {
		return ft.OwnerEvidence{}, errExport
	}
	return ft.OwnerEvidence{
		Intent:  ft.Intent{Grant: g, Route: b.work.Route, Plan: b.plan},
		Pins:    []*fv.FleetPins{b.req.Pins},
		History: fleet.History{Request: b.req, Records: []*fv.FleetRecord{g.Board, g.Ruling, g.Lease, g.Attempt}},
	}, nil
}

func (b *buildRig) grant() {
	worker := b.builder.Worker.Machine
	b.work.Grant = ft.Grant{
		Request: b.req,
		Board: &fv.FleetRecord{
			RequestId: "job",
			RecordId:  "board",
			Body:      &fv.FleetRecord_Board{Board: &fv.FleetBoard{Generation: 1, RequestIds: []string{"job"}}},
		},
		Ruling: &fv.FleetRecord{
			RequestId: "job",
			RecordId:  "ruling",
			Body: &fv.FleetRecord_Ruling{
				Ruling: &fv.FleetRuling{
					BoardId:         "board",
					BoardGeneration: 1,
					Decision:        fv.FleetDecision_FLEET_DECISION_GRANT,
				},
			},
		},
		Lease: &fv.FleetRecord{
			RequestId: "job",
			RecordId:  "lease",
			Body: &fv.FleetRecord_Lease{
				Lease: &fv.FleetLease{RulingId: "ruling", GrantId: "grant", HolderId: "holder", Machine: worker},
			},
		},
		Attempt: &fv.FleetRecord{
			RequestId: "job",
			RecordId:  "attempt",
			Body: &fv.FleetRecord_Attempt{
				Attempt: &fv.FleetAttempt{LeaseId: "lease", GrantId: "grant", HolderId: "holder", Machine: worker},
			},
		},
	}
}

func newBuildRig(t *testing.T) *buildRig {
	t.Helper()
	f := newExportRig(t)
	b := &buildRig{exportRig: f, controller: t.TempDir()}
	parent := t.TempDir()
	exportOK(t, os.Chmod(parent, 0700))
	m := approvedFixture(f.req.Pins.LockSha256)
	reader := releaseFixture(t, filepath.Join(parent, "release"), m)
	record, err := reader.Release(t.Context())
	exportOK(t, err)
	f.release, err = reader.Verify(t.Context(), record.Commit)
	exportOK(t, err)
	f.site.access.Policy.Tool.Runner = f.release.Pins.Runner
	f.access.Policy.Tool.Runner = f.release.Pins.Runner
	b.builder = FixedBinding{
		Worker: f.access.Endpoint.Worker,
		Controller: fleet.Authority{
			Name:       "controller",
			Controller: true,
			Machine:    &fv.FleetMachine{MachineId: "controller", Incarnation: "control"},
			Mapping:    "control",
			BootID:     "control",
		},
		Owner: ServiceIdentity{
			Protocol:  FixedOwner,
			Principal: "owner",
			Revision:  record.Commit,
		},
		Journal: ServiceIdentity{Protocol: FixedJournal, Principal: "control", Revision: record.Commit},
	}
	b.occurrence(t, m)
	scope, err := NewBuildScope(f.req, f.work.Binding, f.release, b.builder)
	exportOK(t, err)
	b.request = BuildRequest{Scope: scope, Route: f.work.Route}
	b.grant()
	b.plan, err = ft.PreparationPlan(b.work.Grant, scope.BindingSHA256)
	exportOK(t, err)
	b.request.Fence = proto.CloneOf(b.plan.Fence)
	b.install = BuildInstallation{
		Root:         parent,
		Runtime:      reader,
		Authority:    f,
		Restrictions: &f.site,
		Exchange:     f.exchange,
		Evidence:     b.journal,
		Current:      func(context.Context) (FixedBinding, error) { return b.builder, nil },
		Occurrence:   func(context.Context, string) (SiteWork, Limits, error) { return b.local, b.limits, nil },
	}
	b.service, err = b.install.Open(scope)
	exportOK(t, err)
	f.Exporter = b.service.Exports
	work, err := b.service.Work(t.Context(), scope)
	exportOK(t, err)
	f.access.Policy = work.Policy
	f.site.access.Policy.Tool.Project = work.Policy.Tool.Project
	f.build = func(ctx context.Context, dir string, r Runtime, inputs BuildInputs) error {
		if filepath.Dir(dir) != f.Root || !sameRelease(r, f.release) {
			return errExport
		}
		inputs.Nix = ""
		inputs.Devenv = ""
		return f.buildFixture(ctx, dir, r, inputs)
	}
	b.client = BuildClient{
		Builder:  b.builder,
		Runtime:  releaseFixture(t, filepath.Join(b.controller, "release"), m),
		Exchange: b.exchangeBuild,
	}
	return b
}
func (b *buildRig) exchangeBuild(ctx context.Context, call BuildCall) (BuildReply, error) {
	data, err := json.Marshal(call)
	if err != nil {
		return BuildReply{}, err
	}
	var received BuildCall
	if decodeErr := json.Unmarshal(data, &received); decodeErr != nil {
		return BuildReply{}, decodeErr
	}
	if call.Open != nil {
		exporter := *b.service.Exports
		exporter.Exchange = func(_ context.Context, _ ft.Execution, _ ft.Endpoint, send func(io.ReadWriter) error) error {
			return call.Open(send)
		}
		service := b.service
		service.Exports = &exporter
		return service.Handle(ctx, received)
	}
	return b.service.Handle(ctx, received)
}

func TestFleetR9_BuildService(t *testing.T) {
	t.Run("cold-success", testBuildCold)
	t.Run("copied-NAR", testCopiedNAR)
	for _, name := range []string{"changed-preparation", "absent-authority", "changed-builder", "withheld-ruling", "release-denied-member", "job-denied-member", "destination-denied-member", "substituted-NAR", "substituted-receipt", "restart-interrupted"} {
		t.Run(name, func(t *testing.T) { testBuildRefusal(t, name) })
	}
}

func testBuildCold(t *testing.T) {
	b := newBuildRig(t)
	ctx := t.Context()
	r := b.request
	ready, err := b.client.Read(ctx, r.Scope)
	exportOK(t, err)
	if !ready.Cold || b.builds != 0 {
		t.Fatal("expected passive cold read")
	}
	receipt, err := b.client.Produce(ctx, r)
	exportOK(t, err)
	digest, err := b.client.Protected(ctx, r)
	exportOK(t, err)
	exportOK(t, receipt.Verify(r, b.work.Binding, digest))
	actual, err := receipt.Digest()
	exportOK(t, err)
	files, err := os.ReadDir(b.Root)
	exportOK(t, err)
	control, err := os.ReadDir(b.controller)
	exportOK(t, err)
	if len(files) != 1 || !strings.HasPrefix(files[0].Name(), "closure-") || len(control) != 1 || b.builds != 1 ||
		actual != digest {
		t.Fatal("unexpected build location or residue")
	}
	t.Logf(
		"worker=%s controller=%s worker evaluations=%d controller evaluations=0 cleanup=only published closure receipt=%s protected=%s",
		b.Root,
		b.controller,
		b.builds,
		actual,
		digest,
	)
	t.Run("restart-verified-reuse", func(t *testing.T) {
		restart := *b
		var openErr error
		restart.service, openErr = b.install.Open(r.Scope)
		exportOK(t, openErr)
		restart.service.Exports.build = b.build
		restart.client.Exchange = restart.exchangeBuild
		read, readErr := restart.client.Read(t.Context(), r.Scope)
		exportOK(t, readErr)
		if read.Cold || read.Receipt == nil {
			t.Fatal("missing restored receipt")
		}
		reused, reuseErr := restart.client.Produce(t.Context(), r)
		exportOK(t, reuseErr)
		exportOK(t, reused.Verify(r, b.work.Binding, digest))
		if b.builds != 1 {
			t.Fatal("reevaluated")
		}
		t.Logf("restored=%s worker evaluations=%d controller evaluations=0", digest, b.builds)
	})
	b.access.Policy.Tool.ClosureSHA256 = receipt.Evidence.ClosureSHA256
	b.site.access.Policy.Tool.ClosureSHA256 = receipt.Evidence.ClosureSHA256
	b.plan.Manifest = &wire.Manifest{Pins: b.req.Pins, Tool: &wire.Tool{ClosureSha256: receipt.Evidence.ClosureSHA256}}
	b.plan.Fence.ManifestSha256, err = ft.ManifestSHA256(b.plan.Manifest)
	exportOK(t, err)
	b.access.ReleaseCommit = r.Scope.Commit
	b.access.OpenExport = func(send func(io.ReadWriter) error) error { return b.exchange(ctx, b.work, b.access.Endpoint, send) }
	err = b.client.Stage(
		ctx,
		ft.Intent{Plan: b.plan, Grant: b.work.Grant, Binding: b.work.Binding, Route: b.work.Route},
		b.access,
	)
	exportOK(t, err)
	dest := b.site.access.Policy.Tool
	hit, err := ft.CachedExport(ctx, &dest)
	if !hit || receipt.Evidence.ClosureSHA256 != dest.ClosureSHA256 {
		t.Fatal("missing published generation", err)
	}
	exportOK(t, err)
	d, err := ft.MeasureClosure(ctx, dest.LockedSource, dest)
	exportOK(t, err)
	if d != receipt.Evidence.ClosureSHA256 || b.received == 0 {
		t.Fatal("wrong delivery")
	}
	t.Logf("worker closure=%s destination=%s", receipt.Evidence.ClosureSHA256, d)
}

func testBuildRefusal(t *testing.T, name string) {
	t.Helper()
	b := newBuildRig(t)
	ctx := t.Context()
	r := b.request
	expected := 0
	switch name {
	case "changed-preparation":
		plan, planErr := ft.PreparationPlan(b.work.Grant, runtimeHash("another binding"))
		exportOK(t, planErr)
		b.plan = plan
		r.Fence = plan.Fence
	case "absent-authority":
		b.service.Work = nil
	case "changed-builder":
		b.builder.Owner.Principal = "other"
	case "withheld-ruling":
		b.work.Grant.Ruling = nil
	case "release-denied-member":
		b.local.Deployment.Projects[0].Rules[0].Limits.Tools = b.local.Deployment.Projects[0].Rules[0].Limits.Tools[1:]
	case "job-denied-member":
		b.limits.Tools = b.limits.Tools[1:]
	case "destination-denied-member":
		b.local.Local.Limits.Tools = b.local.Local.Limits.Tools[1:]
	case "restart-interrupted":
		state, err := b.service.resolve(ctx, r.Scope)
		exportOK(t, err)
		exportOK(t, os.Mkdir(state.dir, 0700))
		exportOK(t, saveBuild(state.dir, "intent", r))
		b.service, err = b.install.Open(r.Scope)
		exportOK(t, err)
		b.service.Exports.build = b.build
		if _, readErr := b.client.Read(ctx, r.Scope); !errors.Is(readErr, ErrExportUncertain) {
			t.Fatalf("lost interrupted intent: %v", readErr)
		}

	case "substituted-receipt", "substituted-NAR":
		receipt, err := b.client.Produce(ctx, r)
		exportOK(t, err)
		expected = 1
		state, err := b.service.resolve(ctx, r.Scope)
		exportOK(t, err)
		if name == "substituted-NAR" {
			receipt.Evidence.Inputs.Store[receipt.Evidence.Inputs.Nix] = runtimeHash("other")
		} else {
			receipt.Evidence.ClosureSHA256 = runtimeHash("other")
		}
		data, err := json.Marshal(receipt)
		exportOK(t, err)
		exportOK(t, os.WriteFile(filepath.Join(state.dir, "receipt"), data, 0600))
	}
	_, err := b.client.Produce(ctx, r)
	if err == nil || b.builds != expected || b.contacts != 0 || b.received != 0 {
		t.Fatalf("unexpected production %v", err)
	}
	t.Logf(
		"refused %s worker evaluations=%d controller evaluations=0 transfers=%d bytes=%d",
		name,
		b.builds,
		b.contacts,
		b.received,
	)
}

func testCopiedNAR(t *testing.T) {
	dir := t.TempDir()
	// Stand in only for nix-store --dump. Its input must be the private copy.
	const dump = `#!/bin/sh
[ "$1" = --dump ] && [ "$NIX_REMOTE" = local ] || exit 1
IFS= read -r value < "$2" || [ -n "$value" ] || exit 1
printf %s "$value"
`
	nix := filepath.Join(dir, "nix-store")
	source, target := filepath.Join(dir, "release"), filepath.Join(dir, "copy")
	exportOK(t, os.WriteFile(nix, []byte(dump), 0700))
	exportOK(t, os.WriteFile(source, []byte("approved"), 0600))
	exportOK(t, copyObject(source, target))
	verify := func() error {
		return verifyCopiedNAR(t.Context(), dir, nix, sum([]byte(dump)), target, runtimeHash("approved"))
	}
	exportOK(t, verify())
	exportOK(t, os.WriteFile(target, []byte("substitution"), 0600))
	if verify() == nil {
		t.Fatal("accepted changed private store copy")
	}
	t.Log("approved copied NAR matched, substituted copy denied before evaluation or transfer")
}

// TransferReleaseFixture exposes the immutable Linux fixture to external contract tests.
func TransferReleaseFixture(t *testing.T, lock string, section []byte) RuntimeReader {
	t.Helper()
	manifest := approvedFixture(lock)
	manifest.Transfer = section
	return releaseFixture(t, t.TempDir(), manifest)
}
