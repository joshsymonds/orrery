package fleetinstall

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetinventory"
	ft "github.com/joshsymonds/orrery/internal/fleettransport"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// ToolManifest is selected only from a verified release output. Members
// have no occurrence commit until bound to a particular request.
type ToolManifest struct {
	System, Lock, Entry string
	Inputs              BuildInputs
	Members             []ObjectPin
}

type toolSelector struct{ System, Lock, Entry string }

// ReleasedTools reopens the independent bootstrap and disclosure records.
// The accepted output identity covers the complete immutable Nix closure.
func (r RuntimeReader) ReleasedTools(ctx context.Context, commit string, pins *fv.FleetPins) (ToolManifest, error) {
	release, err := r.Verify(ctx, commit)
	if err != nil {
		return ToolManifest{}, err
	}
	root := filepath.Join(filepath.Dir(filepath.Dir(release.Helper)), "share/orrery")
	accepted, err := r.Release(ctx)
	descriptor, readErr := os.ReadFile(filepath.Join(root, "fleet-runtime"))
	if err != nil || readErr != nil || accepted.Commit != commit || accepted.Output != filepath.Dir(filepath.Dir(release.Helper)) || sum(descriptor) != accepted.DescriptorSHA256 {
		return ToolManifest{}, errRuntime
	}
	_, hashes, found := strings.Cut(strings.TrimSuffix(string(descriptor), "\n"), "\n")
	bootstrapHash, disclosureHash, split := strings.Cut(hashes, " ")
	if !found || !split {
		return ToolManifest{}, errRuntime
	}
	var bootstrap struct {
		toolSelector
		Inputs BuildInputs
	}
	var disclosure struct {
		toolSelector
		Members []ObjectPin
	}
	for _, record := range []struct {
		name, digest string
		target       any
	}{{"fleet-bootstrap", bootstrapHash, &bootstrap}, {"fleet-disclosure", disclosureHash, &disclosure}} {
		path := filepath.Join(root, record.name)
		if !immutableFile(path, false) {
			return ToolManifest{}, errRuntime
		}
		data, readErr := os.ReadFile(filepath.Clean(path))
		if readErr != nil || sum(data) != record.digest || json.Unmarshal(data, record.target) != nil {
			return ToolManifest{}, errRuntime
		}
	}
	system := map[string]string{"amd64": "x86_64-linux", "arm64": "aarch64-linux"}[runtime.GOARCH]
	expected := toolSelector{system, pins.GetLockSha256(), pins.GetToolEntry()}
	if system == "" || bootstrap.toolSelector != expected || disclosure.toolSelector != expected || bootstrap.Inputs.verifyRoots() != nil ||
		!lowerHex(bootstrap.Inputs.NixSHA256, digestLength) || !lowerHex(bootstrap.Inputs.RegistrationSHA256, digestLength) {
		return ToolManifest{}, errRuntime
	}
	m := ToolManifest{system, expected.Lock, expected.Entry, bootstrap.Inputs, disclosure.Members}
	if _, err = m.Select(pins); err != nil {
		return ToolManifest{}, err
	}
	return m, nil
}

// Select returns exact paths for an independently authorized selector.
func (m ToolManifest) Select(pins *fv.FleetPins) ([]string, error) {
	if m.Lock != pins.GetLockSha256() || !lowerHex(m.Lock, digestLength) || m.Entry != "devenv" || m.Entry != pins.GetToolEntry() || len(m.Members) == 0 {
		return nil, errExport
	}
	paths := make([]string, 0, len(m.Members))
	seen := make(map[string]bool)
	for _, p := range m.Members {
		if p.Use != ToolMaterial || p.Kind != string(ToolMaterial) || p.Commit != "" || p.OID != "" || !fs.ValidPath(p.Path) || p.Path == "." || seen[p.Path] || !lowerHex(p.SHA256, digestLength) {
			return nil, errExport
		}
		seen[p.Path] = true
		paths = append(paths, p.Path)
	}
	return paths, nil
}

// BuildWork is reopened from authenticated occurrence and local site
// readers. Binding is local to the snapshotter, never received on the wire.
type BuildWork struct {
	Scope                     BuildScope
	Binding                   fleet.Binding
	Policy                    ft.Policy
	Release, Job, Destination Limits
}

// BuildService owns one worker's private production journal and exporter.
type BuildService struct {
	Root      string
	Runtime   RuntimeReader
	Exports   *Exporter
	Current   func(context.Context) (FixedBinding, error)
	Work      func(context.Context, BuildScope) (BuildWork, error)
	Authorize func(context.Context, BuildRequest) (ft.Grant, error)
}

type buildState struct {
	BuildWork
	release Runtime
	inputs  BuildInputs
	members []ObjectPin
	dir     string
}

func equalBuild(a, b any) bool {
	x, err := component("service", a)
	y, other := component("service", b)
	return err == nil && other == nil && x.Sha256 == y.Sha256
}

func (s BuildService) resolve(ctx context.Context, scope BuildScope) (buildState, error) {
	var state buildState
	if ctx.Err() != nil || s.Current == nil || s.Work == nil || s.Authorize == nil || s.Exports == nil || !privateBuildRoot(s.Root) || !privateBuildRoot(s.Exports.Root) ||
		filepath.Dir(s.Root) != filepath.Dir(s.Exports.Root) || s.Root == s.Exports.Root {
		return state, errExport
	}
	current, err := s.Current(ctx)
	if err != nil || !scope.Builder.Matches(current) {
		return state, errExport
	}
	work, err := s.Work(ctx, scope)
	if err != nil || !equalBuild(work.Scope, scope) || work.Binding.RequestID != scope.Request.GetRequestId() || !approvedTool(scope.Request, work.Policy.Tool) {
		return state, errExport
	}
	release, err := s.Exports.Runtime(ctx, scope.Commit)
	if err != nil || release.Commit != scope.Commit || !equalBuild(release.Pins, scope.Pins) || !validComponents(scope.Pins) || !validBuild(work.Policy, release, scope.Request) {
		return state, errExport
	}
	measured, err := s.Runtime.Verify(ctx, scope.Commit)
	if err != nil || measured.Helper != release.Helper || measured.Provisioner != release.Provisioner || !proto.Equal(measured.Pins.Runner, release.Pins.Runner) || !proto.Equal(measured.Pins.Helper, release.Pins.Helper) {
		return state, errRuntime
	}
	manifest, err := s.Runtime.ReleasedTools(ctx, scope.Commit, scope.Request.Pins)
	if err != nil {
		return state, err
	}
	for i := range manifest.Members {
		p := &manifest.Members[i]
		p.Commit = scope.Request.Pins.CodeRevision.Commit
		if !work.Release.permits(*p) || !work.Job.permits(*p) || !work.Destination.permits(*p) {
			return state, errExport
		}
	}
	key, err := component("scope", scope)
	if err != nil {
		return state, err
	}
	return buildState{work, release, manifest.Inputs, manifest.Members, filepath.Join(s.Root, key.Sha256)}, nil
}

func (b buildState) policy() (ft.Policy, func() bool) {
	pending := make(map[string]ObjectPin, len(b.members))
	for _, p := range b.members {
		pending[p.Path] = p
	}
	policy := b.Policy
	policy.AllowSource = func(ctx context.Context, m ft.Material) error {
		if m.Use == ToolMaterial {
			if pending[m.Object.Path] != PinMaterial(m) {
				return errExport
			}
			delete(pending, m.Object.Path)
		}
		return b.Policy.AllowSource(ctx, m)
	}
	return policy, func() bool { return len(pending) == 0 }
}

func (s BuildService) granted(ctx context.Context, r BuildRequest) error {
	g, err := s.Authorize(ctx, r)
	if err != nil || ctx.Err() != nil || !ft.MatchesGrant(r.Fence, g) || !proto.Equal(g.Request, r.Scope.Request) ||
		!proto.Equal(r.Fence.GetMachine(), r.Scope.Builder.Worker.Machine) ||
		g.Ruling.GetRuling().GetDecision() != fv.FleetDecision_FLEET_DECISION_GRANT {
		return fleet.ErrStaleRuling
	}
	return nil
}

// The intent directory is the exclusive create. A crash before the final
// digest leaves an uncertain generation that no retry may overwrite.
func saveBuild(dir, name string, value any) (result error) {
	data, err := json.Marshal(value)
	if err != nil {
		return fmt.Errorf("encode production: %w", err)
	}
	f, err := os.OpenFile(filepath.Join(dir, name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, privateFile)
	if err != nil {
		return fmt.Errorf("reserve production: %w", err)
	}
	defer func() { result = errors.Join(result, f.Close()) }()
	if _, err = f.Write(data); err != nil {
		return fmt.Errorf("record production: %w", err)
	}
	return errors.Join(f.Sync(), syncBuild(dir))
}

func syncBuild(path string) error {
	dir, err := os.Open(filepath.Clean(path))
	if err != nil {
		return fmt.Errorf("open journal: %w", err)
	}
	return errors.Join(dir.Sync(), dir.Close())
}

func loadBuild(dir, name string, value any) error {
	path := filepath.Join(dir, name)
	info, err := os.Lstat(path)
	if err != nil || info.Mode() != privateFile {
		return ErrExportUncertain
	}
	data, err := os.ReadFile(filepath.Clean(path))
	if err != nil || json.Unmarshal(data, value) != nil {
		return ErrExportUncertain
	}
	return nil
}

func (s BuildService) restore(ctx context.Context, b buildState) (ToolReadiness, LockedExport, error) {
	var ready ToolReadiness
	var locked LockedExport
	if _, err := os.Lstat(b.dir); errors.Is(err, fs.ErrNotExist) {
		return ToolReadiness{Cold: true}, locked, nil
	}
	var expected BuildRequest
	var receipt BuildReceipt
	var digest string
	if !privateBuildRoot(b.dir) || loadBuild(b.dir, "intent", &expected) != nil || loadBuild(b.dir, "receipt", &receipt) != nil || loadBuild(b.dir, "digest", &digest) != nil {
		return ready, locked, ErrExportUncertain
	}
	actual, err := receipt.Digest()
	e := receipt.Evidence
	if err != nil || actual != digest || !equalBuild(expected, receipt.Production) || !equalBuild(expected.Scope, b.Scope) ||
		!e.Builder.Matches(b.Scope.Builder) || !reflect.DeepEqual(e.Inputs, b.inputs) || !slices.Equal(e.Members, b.members) {
		return ready, locked, errExport
	}
	cfg := b.Policy.Tool
	cfg.CacheRoot = s.Exports.Root
	cfg.ClosureSHA256 = e.ClosureSHA256
	hit, err := ft.CachedExport(ctx, &cfg)
	if err != nil || !hit {
		return ready, locked, errExport
	}
	policy, complete := b.policy()
	if err = authorizeTree(ctx, policy, b.Scope.Request, cfg.LockedSource); err != nil || !complete() {
		return ready, locked, errExport
	}
	revision, err := exportRevision(b.Scope.Request, b.Scope.Commit, cfg)
	return ToolReadiness{Receipt: &receipt}, LockedExport{Revision: revision, Tool: cfg}, err
}

func (s BuildService) Read(ctx context.Context, scope BuildScope) (ToolReadiness, error) {
	b, err := s.resolve(ctx, scope)
	if err != nil {
		return ToolReadiness{}, err
	}
	ready, _, err := s.restore(ctx, b)
	return ready, err
}

func (s BuildService) Protected(ctx context.Context, r BuildRequest) (string, error) {
	b, err := s.resolve(ctx, r.Scope)
	if err != nil {
		return "", err
	}
	var original BuildRequest
	var digest string
	if !privateBuildRoot(b.dir) || loadBuild(b.dir, "intent", &original) != nil || !equalBuild(original, r) || loadBuild(b.dir, "digest", &digest) != nil || !lowerHex(digest, digestLength) {
		return "", errExport
	}
	return digest, nil
}

func (s BuildService) Produce(ctx context.Context, r BuildRequest) (BuildReceipt, error) {
	var empty BuildReceipt
	b, err := s.resolve(ctx, r.Scope)
	if err != nil {
		return empty, err
	}
	if err = s.granted(ctx, r); err != nil {
		return empty, err
	}
	ready, _, err := s.restore(ctx, b)
	if err != nil {
		return empty, err
	}
	if !ready.Cold {
		if err = s.granted(ctx, r); err != nil {
			return empty, err
		}
		return *ready.Receipt, nil
	}
	if err = os.Mkdir(b.dir, privateDir); err != nil {
		return empty, errors.Join(ErrExportUncertain, err)
	}
	if err = syncBuild(s.Root); err != nil {
		return empty, err
	}
	if err = saveBuild(b.dir, "intent", r); err != nil {
		return empty, err
	}
	exporter := *s.Exports
	exporter.Inputs = func(_ context.Context, req *fv.FleetRequest, _ Runtime) (BuildInputs, error) {
		if !proto.Equal(req, r.Scope.Request) {
			return BuildInputs{}, errExport
		}
		return b.inputs, nil
	}
	exporter.build = func(ctx context.Context, dir string, release Runtime, inputs BuildInputs) error {
		if checkErr := s.granted(ctx, r); checkErr != nil {
			return checkErr
		}
		if err := s.Exports.build(ctx, dir, release, inputs); err != nil {
			return err
		}
		return ft.PrivateExportModes(filepath.Join(dir, "export"))
	}
	policy, complete := b.policy()
	locked, err := exporter.Prepare(ctx, b.Binding, b.release, policy)
	if err != nil || !complete() {
		return empty, errors.Join(errExport, err)
	}
	fresh, err := s.resolve(ctx, r.Scope)
	if err != nil || !slices.Equal(fresh.members, b.members) || !reflect.DeepEqual(fresh.inputs, b.inputs) {
		return empty, errExport
	}
	if err = s.granted(ctx, r); err != nil {
		return empty, err
	}
	receipt := BuildReceipt{Production: r, Evidence: BuildEvidence{Builder: r.Scope.Builder, Inputs: b.inputs, Members: b.members, ClosureSHA256: locked.Tool.ClosureSHA256}}
	digest, err := receipt.Digest()
	if err != nil {
		return empty, err
	}
	if err = saveBuild(b.dir, "receipt", receipt); err != nil {
		return empty, err
	}
	if err = saveBuild(b.dir, "digest", digest); err != nil {
		return empty, err
	}
	return receipt, nil
}

// Deliver reopens the original receipt and the current destination. Only
// the worker constructs cache paths and accesses the published generation.
func (s BuildService) Deliver(ctx context.Context, scope BuildScope, in ft.Execution, access ft.Access) (ft.ToolConfig, error) {
	b, err := s.resolve(ctx, scope)
	if err != nil || !proto.Equal(scope.Request, in.Grant.Request) {
		return ft.ToolConfig{}, errExport
	}
	ready, locked, err := s.restore(ctx, b)
	if err != nil || ready.Cold {
		return ft.ToolConfig{}, errors.Join(errExport, err)
	}
	in.Binding = b.Binding
	return s.Exports.Deliver(ctx, in, access, locked)
}

// BuildInstallation joins the same protected local job, independent limits,
// measured service and authenticated journal used by the fixed owner.
type BuildInstallation struct {
	Root                    string
	Runtime                 RuntimeReader
	Current                 func(context.Context) (FixedBinding, error)
	Occurrence              func(context.Context, string) (SiteWork, Limits, error)
	Evidence                ft.EvidenceSource
	Authority, Restrictions ft.Authority
	Exchange                ExportStream
}

func (i BuildInstallation) authorize(ctx context.Context, r BuildRequest) (ft.Grant, error) {
	read, err := i.Evidence(ctx, ft.Key{RequestID: r.Fence.GetRequestId(), AttemptID: r.Fence.GetAttemptId()})
	if err != nil || !proto.Equal(read.Intent.Grant.Request, r.Scope.Request) {
		return ft.Grant{}, fleet.ErrStaleRuling
	}
	return read.ActiveGrant(r.Fence, r.Route)
}

func (i BuildInstallation) runtime(ctx context.Context, scope BuildScope) (Runtime, error) {
	release, err := i.Runtime.Verify(ctx, scope.Commit)
	if err != nil {
		return Runtime{}, err
	}
	site, _, err := i.Occurrence(ctx, scope.Request.GetRequestId())
	if err != nil {
		return Runtime{}, fmt.Errorf("read build deployment: %w", err)
	}
	release.Pins.Policy, release.Pins.Capabilities, err = site.Deployment.Pins()
	return release, err
}

func (i BuildInstallation) work(ctx context.Context, scope BuildScope) (BuildWork, error) {
	var empty BuildWork
	site, job, err := i.Occurrence(ctx, scope.Request.GetRequestId())
	if err != nil || !fleetinventory.SameBinding(site.Endpoint.Worker, scope.Builder.Worker) {
		return empty, errExport
	}
	w, err := site.work(scope.Request)
	if err != nil {
		return empty, err
	}
	release, err := i.runtime(ctx, scope)
	if err != nil {
		return empty, err
	}
	bound, err := NewBuildScope(w.Request, w.Binding, release, scope.Builder)
	if err != nil || !equalBuild(bound, scope) {
		return empty, errExport
	}
	manifest, err := i.Runtime.ReleasedTools(ctx, scope.Commit, w.Request.Pins)
	if err != nil {
		return empty, err
	}
	// Only the independent manifest supplies expected tool pins. The site
	// supplies the authenticated origin object pins, including the lock.
	objects := make([]ObjectPin, 0, len(w.Scope.Objects)+len(manifest.Members))
	for _, p := range w.Scope.Objects {
		if p.Use != ToolMaterial {
			if !job.permits(p) {
				return empty, errExport
			}
			objects = append(objects, p)
		}
	}
	for _, p := range manifest.Members {
		p.Commit = w.Binding.Selection.CodeCommit
		objects = append(objects, p)
	}
	w.Scope.Objects = objects
	policy, err := w.Policy(site.Endpoint.Worker, site.Local)
	if err != nil {
		return empty, err
	}
	return BuildWork{Scope: bound, Binding: w.Binding, Policy: policy, Release: w.Rule.Limits, Job: job, Destination: site.Local.Limits}, nil
}

type releasedEntry struct {
	BuildInstallation
	scope BuildScope
}

func (e releasedEntry) BindProfile(ctx context.Context, binding fleet.Binding) (*fv.FleetRequest, fleet.Profile, error) {
	site, _, err := e.Occurrence(ctx, binding.RequestID)
	if err != nil || !equalBuild(site.Job.Binding, binding) {
		return nil, fleet.Profile{}, errExport
	}
	work, err := site.work(e.scope.Request)
	return work.Request, work.Profile, err
}

func (e releasedEntry) Snapshot(ctx context.Context, r fleet.SnapshotRequest) (fleet.Snapshot, error) {
	var snap fleet.Snapshot
	site, _, err := e.Occurrence(ctx, e.scope.Request.GetRequestId())
	if err != nil || r.Approve == nil || !equalBuild(r.Selection, site.Job.Binding.Selection) {
		return snap, errExport
	}
	w, err := site.work(e.scope.Request)
	if err != nil || w.Profile.Tree != r.Tree {
		return snap, errExport
	}
	release, err := e.Runtime.Verify(ctx, e.scope.Commit)
	if err != nil {
		return snap, err
	}
	manifest, err := e.Runtime.ReleasedTools(ctx, e.scope.Commit, w.Request.Pins)
	if err != nil {
		return snap, err
	}
	root := filepath.Join(filepath.Dir(filepath.Dir(release.Helper)), "share/orrery/entry")
	snap = fleet.Snapshot{Profile: w.Profile, Code: w.Request.Pins.CodeRevision, Declaration: w.Request.Pins.Declaration}
	for _, name := range manifest.Inputs.Files {
		path := filepath.Join(root, name)
		if !fs.ValidPath(name) || !immutableFile(path, false) {
			return fleet.Snapshot{}, errExport
		}
		data, readErr := os.ReadFile(filepath.Clean(path))
		if readErr != nil || sum(data) != manifest.Inputs.FileSHA256[name] {
			return fleet.Snapshot{}, errExport
		}
		object := fleet.SnapshotObject{Commit: r.Selection.CodeCommit, Kind: blobKind, Path: filepath.Join(r.Tree, name), Data: data}
		for _, pin := range w.Scope.Objects {
			if pin.Use == ft.Code && pin.Path == object.Path && pin.Commit == object.Commit && pin.SHA256 == sum(data) {
				object.Mode, object.OID = pin.Mode, pin.OID
			}
		}
		if object.OID == "" || r.Approve(ctx, object) != nil {
			return fleet.Snapshot{}, errExport
		}
		snap.Files = append(snap.Files, object)
	}
	return snap, nil
}

// Open binds one immutable occurrence. It never opens a controller path.
func (i BuildInstallation) Open(scope BuildScope) (BuildService, error) {
	if i.Current == nil || i.Occurrence == nil || i.Evidence == nil || !privateBuildRoot(i.Root) {
		return BuildService{}, errExport
	}
	entry := releasedEntry{i, scope}
	journal, cache := filepath.Join(i.Root, "receipts"), filepath.Join(i.Root, "exports")
	for _, dir := range []string{journal, cache} {
		if err := os.MkdirAll(dir, privateDir); err != nil || !privateBuildRoot(dir) {
			return BuildService{}, errors.Join(errExport, err)
		}
	}
	exporter, err := NewExports(ExportServices{Root: cache, Work: entry, Snapshots: entry, Authority: i.Authority, Restrictions: i.Restrictions, Exchange: i.Exchange,
		Runtime: func(ctx context.Context, commit string) (Runtime, error) {
			if commit != scope.Commit {
				return Runtime{}, errRuntime
			}
			return i.runtime(ctx, scope)
		},
		Inputs: func(ctx context.Context, req *fv.FleetRequest, r Runtime) (BuildInputs, error) {
			manifest, readErr := i.Runtime.ReleasedTools(ctx, r.Commit, req.GetPins())
			return manifest.Inputs, readErr
		}})
	if err != nil {
		return BuildService{}, err
	}
	return BuildService{Root: journal, Runtime: i.Runtime, Current: i.Current, Work: i.work, Authorize: i.authorize, Exports: exporter}, nil
}

func (s BuildService) deliverGranted(ctx context.Context, r BuildRequest) (string, error) {
	b, err := s.resolve(ctx, r.Scope)
	if err != nil {
		return "", err
	}
	grant, err := s.Authorize(ctx, r)
	if err != nil || !ft.MatchesGrant(r.Fence, grant) || !proto.Equal(grant.Request, r.Scope.Request) ||
		grant.Ruling.GetRuling().GetDecision() != fv.FleetDecision_FLEET_DECISION_GRANT {
		return "", fleet.ErrStaleRuling
	}
	access, err := s.Exports.Authority.Current(ctx, grant, r.Route)
	if err != nil || !proto.Equal(access.Endpoint.Worker.Machine, r.Fence.Machine) {
		return "", fleet.ErrStaleRuling
	}
	key, err := component("delivery", ft.Key{RequestID: r.Fence.RequestId, AttemptID: r.Fence.AttemptId})
	if err != nil {
		return "", err
	}
	if err = saveBuild(b.dir, "delivery-"+key.Sha256, r); err != nil {
		return "", errors.Join(ErrExportUncertain, err)
	}
	cfg, err := s.Deliver(ctx, r.Scope, ft.Execution{Grant: grant, Route: r.Route}, access)
	if err != nil {
		return "", err
	}
	return cfg.ClosureSHA256, nil
}
