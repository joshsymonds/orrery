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
	"github.com/joshsymonds/orrery/internal/store"
)

// ToolManifest is selected only from a verified release output. Members
// have no occurrence commit until bound to a particular request.
type ToolManifest struct {
	System, Lock, Entry string
	Inputs              BuildInputs
	Members             []ObjectPin
	transferRelease     transferRelease
	Transfer            json.RawMessage `json:"-"` // optional public restrictions, decoded only for transfer
}

type toolSelector struct{ System, Lock, Entry string }

// DeploymentOperation reads the reviewed operation independently of any
// checkout or tool selection. Older outputs authorize no operation.
func (r RuntimeReader) DeploymentOperation(
	ctx context.Context,
	commit string,
	project Project,
) (store.EpicReleaseStep, error) {
	root, hashes, _, err := r.toolHashes(ctx, commit)
	if err != nil {
		return store.EpicReleaseStep{}, err
	}
	_, digest, ok := strings.Cut(hashes, " ")
	path := filepath.Join(root, "fleet-disclosure")
	if !ok || !immutableFile(path, false) {
		return store.EpicReleaseStep{}, errRuntime
	}
	data, err := os.ReadFile(filepath.Clean(path))
	if err != nil || sum(data) != digest {
		return store.EpicReleaseStep{}, errRuntime
	}
	d, err := deploymentStep(data)
	if err != nil {
		return store.EpicReleaseStep{}, errRuntime
	}
	if !project.Origin.OriginPC || project.Origin.Name == "" ||
		!filepath.IsAbs(project.Repository) ||
		project.CommonDir != filepath.Join(project.Repository, ".git") ||
		len(d.Params.Run) == 0 || len(d.Params.Check) == 0 {
		return store.EpicReleaseStep{}, ErrApprovalAbsent
	}
	return d, nil
}

// deploymentStep reads the Step of the disclosure record's Deployment entry, with
// the members named as its canonical encoding spells them. Other members are ignored.
func deploymentStep(data []byte) (store.EpicReleaseStep, error) {
	var step store.EpicReleaseStep
	record, err := objectMembers(data)
	if err != nil {
		return store.EpicReleaseStep{}, err
	}
	deployment, err := objectMembers(record["Deployment"])
	if err != nil {
		return store.EpicReleaseStep{}, err
	}
	err = decodeFields(deployment["Step"], false, []jsonField{
		{"Step", &step.Step}, {"Target", &step.Target}, {"Undo", &step.Undo},
		{"Kind", &step.Kind}, {"Params", &step.Params}, {"Source", &step.Source},
	})
	return step, err
}

// ReleasedTools reopens the independent bootstrap and disclosure records.
// The accepted output identity covers the complete immutable Nix closure.
func (r RuntimeReader) ReleasedTools(ctx context.Context, commit string, pins *fv.FleetPins) (ToolManifest, error) {
	root, hashes, descriptor, err := r.toolHashes(ctx, commit)
	if err != nil {
		return ToolManifest{}, err
	}
	bootstrapHash, disclosureHash, split := strings.Cut(hashes, " ")
	if !split {
		return ToolManifest{}, errRuntime
	}
	var bootstrap struct {
		toolSelector
		Inputs BuildInputs
	}
	var disclosure struct {
		toolSelector
		Members  []ObjectPin
		Transfer json.RawMessage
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
	if system == "" || bootstrap.toolSelector != expected || disclosure.toolSelector != expected ||
		bootstrap.Inputs.verifyRoots() != nil ||
		!lowerHex(bootstrap.Inputs.NixSHA256, digestLength) ||
		!lowerHex(bootstrap.Inputs.RegistrationSHA256, digestLength) {
		return ToolManifest{}, errRuntime
	}
	manifest := ToolManifest{
		System:   system,
		Lock:     expected.Lock,
		Entry:    expected.Entry,
		Inputs:   bootstrap.Inputs,
		Members:  disclosure.Members,
		Transfer: disclosure.Transfer,
	}
	if _, err = manifest.Select(pins); err != nil {
		return ToolManifest{}, err
	}
	return manifest.bindTransfer(commit, descriptor)
}

func (m ToolManifest) bindTransfer(commit, descriptor string) (ToolManifest, error) {
	if len(m.Transfer) != 0 {
		digest, hashErr := m.transferDigest()
		if hashErr != nil {
			return ToolManifest{}, hashErr
		}
		m.transferRelease = transferRelease{commit, descriptor, digest}
	}
	return m, nil
}

// Select returns exact paths for an independently authorized selector.
func (m ToolManifest) Select(pins *fv.FleetPins) ([]string, error) {
	if m.Lock != pins.GetLockSha256() || !lowerHex(m.Lock, digestLength) || m.Entry != lockedToolEntry ||
		m.Entry != pins.GetToolEntry() ||
		len(m.Members) == 0 {
		return nil, errExport
	}
	paths := make([]string, 0, len(m.Members))
	seen := make(map[string]bool)
	for _, pin := range m.Members {
		if pin.Use != ToolMaterial || pin.Kind != string(ToolMaterial) || pin.Commit != "" || pin.OID != "" ||
			!fs.ValidPath(pin.Path) ||
			pin.Path == "." ||
			seen[pin.Path] ||
			!lowerHex(pin.SHA256, digestLength) {
			return nil, errExport
		}
		seen[pin.Path] = true
		paths = append(paths, pin.Path)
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
	Writing   func(string) func()
	Pending   func(string) bool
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
	if !s.available(ctx) {
		return state, errExport
	}
	current, err := s.Current(ctx)
	if err != nil || !scope.Builder.Matches(current) {
		return state, errExport
	}
	work, err := s.Work(ctx, scope)
	if err != nil || !equalBuild(work.Scope, scope) || work.Binding.RequestID != scope.Request.GetRequestId() ||
		!approvedTool(scope.Request, work.Policy.Tool) {
		return state, errExport
	}
	release, err := s.verifyRelease(ctx, scope, work)
	if err != nil {
		return state, err
	}
	manifest, err := s.Runtime.ReleasedTools(ctx, scope.Commit, scope.Request.Pins)
	if err != nil {
		return state, err
	}
	releaseAllows, jobAllows, localAllows := work.Release.checker(), work.Job.checker(), work.Destination.checker()
	for i := range manifest.Members {
		p := &manifest.Members[i]
		p.Commit = scope.Request.Pins.CodeRevision.Commit
		if !releaseAllows(*p) || !jobAllows(*p) || !localAllows(*p) {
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
	policy.AllowSource = func(ctx context.Context, material ft.Material) error {
		if material.Use == ToolMaterial {
			if pending[material.Object.Path] != PinMaterial(material) {
				return errExport
			}
			delete(pending, material.Object.Path)
		}
		return b.Policy.AllowSource(ctx, material)
	}
	return policy, func() bool { return len(pending) == 0 }
}

func (s BuildService) granted(ctx context.Context, request BuildRequest) error {
	grant, err := s.Authorize(ctx, request)
	plan, planErr := ft.PreparationPlan(grant, request.Scope.BindingSHA256)
	if planErr != nil || !proto.Equal(plan.Fence, request.Fence) {
		return fleet.ErrStaleRuling
	}
	if err != nil || ctx.Err() != nil || !ft.MatchesGrant(request.Fence, grant) ||
		!proto.Equal(grant.Request, request.Scope.Request) ||
		!proto.Equal(request.Fence.GetMachine(), request.Scope.Builder.Worker.Machine) ||
		grant.Ruling.GetRuling().GetDecision() != fv.FleetDecision_FLEET_DECISION_GRANT {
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
	file, err := os.OpenFile(filepath.Clean(filepath.Join(dir, name)), os.O_WRONLY|os.O_CREATE|os.O_EXCL, privateFile)
	if err != nil {
		return fmt.Errorf("reserve production: %w", err)
	}
	defer func() { result = errors.Join(result, file.Close()) }()
	if _, err = file.Write(data); err != nil {
		return fmt.Errorf("record production: %w", err)
	}
	return errors.Join(file.Sync(), syncBuild(dir))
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

func (s BuildService) restore(ctx context.Context, state buildState) (ToolReadiness, LockedExport, error) {
	var ready ToolReadiness
	var locked LockedExport
	if _, err := os.Lstat(state.dir); errors.Is(err, fs.ErrNotExist) {
		return ToolReadiness{Cold: true}, locked, nil
	}
	var expected BuildRequest
	var receipt BuildReceipt
	var digest string
	if !privateBuildRoot(state.dir) {
		return ready, locked, ErrExportUncertain
	}
	if loadBuild(state.dir, "intent", &expected) != nil || loadBuild(state.dir, "receipt", &receipt) != nil ||
		loadBuild(state.dir, "digest", &digest) != nil {
		return ready, locked, ErrExportUncertain
	}
	actual, err := receipt.Digest()
	evidence := receipt.Evidence
	if err != nil || actual != digest || !equalBuild(expected, receipt.Production) ||
		!equalBuild(expected.Scope, state.Scope) ||
		!state.matchesEvidence(evidence) {
		return ready, locked, errExport
	}
	cfg := state.Policy.Tool
	cfg.CacheRoot = s.Exports.Root
	cfg.ClosureSHA256 = evidence.ClosureSHA256
	hit, err := ft.CachedExport(ctx, &cfg)
	if err != nil || !hit {
		return ready, locked, errExport
	}
	policy, complete := state.policy()
	if err = authorizeTree(ctx, policy, state.Scope.Request, cfg.LockedSource); err != nil || !complete() {
		return ready, locked, errExport
	}
	revision, err := exportRevision(state.Scope.Request, state.Scope.Commit, cfg)
	return ToolReadiness{Receipt: &receipt}, LockedExport{Revision: revision, Tool: cfg}, err
}

func (s BuildService) Read(ctx context.Context, scope BuildScope) (ToolReadiness, error) {
	state, err := s.resolve(ctx, scope)
	if err != nil {
		return ToolReadiness{}, err
	}
	if s.Pending != nil && s.Pending(state.dir) {
		return ToolReadiness{Cold: true}, nil
	}
	ready, _, err := s.restore(ctx, state)
	return ready, err
}

// Protected reads only the independent digest for the exact intent.
func (s BuildService) Protected(ctx context.Context, request BuildRequest) (string, error) {
	state, err := s.resolve(ctx, request.Scope)
	if err != nil {
		return "", err
	}
	var original BuildRequest
	var digest string
	if !privateBuildRoot(state.dir) || loadBuild(state.dir, "intent", &original) != nil ||
		!equalBuild(original, request) ||
		loadBuild(state.dir, "digest", &digest) != nil ||
		!lowerHex(digest, digestLength) {
		return "", errExport
	}
	return digest, nil
}

// Produce reuses a verified generation or reserves a single cold attempt.
func (s BuildService) Produce(ctx context.Context, request BuildRequest) (BuildReceipt, error) {
	var empty BuildReceipt
	state, err := s.resolve(ctx, request.Scope)
	if err != nil {
		return empty, err
	}
	if grantErr := s.granted(ctx, request); grantErr != nil {
		return empty, grantErr
	}
	ready, _, err := s.restore(ctx, state)
	if err != nil {
		return empty, err
	}
	if !ready.Cold {
		if !equalBuild(ready.Receipt.Production, request) {
			return empty, errExport
		}
		if grantErr := s.granted(ctx, request); grantErr != nil {
			return empty, grantErr
		}
		return *ready.Receipt, nil
	}
	return s.cold(ctx, request, state)
}

func (s BuildService) cold(ctx context.Context, request BuildRequest, state buildState) (BuildReceipt, error) {
	var empty BuildReceipt
	if err := os.Mkdir(state.dir, privateDir); err != nil {
		return empty, errors.Join(ErrExportUncertain, err)
	}
	if s.Writing != nil {
		done := s.Writing(state.dir)
		defer done()
	}
	if writeErr := syncBuild(s.Root); writeErr != nil {
		return empty, writeErr
	}
	if writeErr := saveBuild(state.dir, "intent", request); writeErr != nil {
		return empty, writeErr
	}
	exporter := *s.Exports
	exporter.Inputs = func(_ context.Context, req *fv.FleetRequest, _ Runtime) (BuildInputs, error) {
		if !proto.Equal(req, request.Scope.Request) {
			return BuildInputs{}, errExport
		}
		return state.inputs, nil
	}
	exporter.build = func(ctx context.Context, dir string, release Runtime, inputs BuildInputs) error {
		if checkErr := s.granted(ctx, request); checkErr != nil {
			return checkErr
		}
		if err := s.Exports.build(ctx, dir, release, inputs); err != nil {
			return err
		}
		return ft.PrivateExportModes(filepath.Join(dir, "export"))
	}
	policy, complete := state.policy()
	locked, err := exporter.Prepare(ctx, state.Binding, state.release, policy)
	if err != nil || !complete() {
		return empty, errors.Join(errExport, err)
	}
	fresh, err := s.resolve(ctx, request.Scope)
	if err != nil || !slices.Equal(fresh.members, state.members) || !reflect.DeepEqual(fresh.inputs, state.inputs) {
		return empty, errExport
	}
	if grantErr := s.granted(ctx, request); grantErr != nil {
		return empty, grantErr
	}
	return state.publish(request, locked.Tool.ClosureSHA256)
}

func (b buildState) publish(request BuildRequest, closure string) (BuildReceipt, error) {
	var empty BuildReceipt
	receipt := BuildReceipt{
		Production: request,
		Evidence: BuildEvidence{
			Builder:       request.Scope.Builder,
			Inputs:        b.inputs,
			Members:       b.members,
			ClosureSHA256: closure,
		},
	}
	digest, err := receipt.Digest()
	if err != nil {
		return empty, err
	}
	if writeErr := saveBuild(b.dir, "receipt", receipt); writeErr != nil {
		return empty, writeErr
	}
	if writeErr := saveBuild(b.dir, "digest", digest); writeErr != nil {
		return empty, writeErr
	}
	return receipt, nil
}

// Deliver reopens the original receipt and the current destination. Only
// the worker constructs cache paths and accesses the published generation.
func (s BuildService) Deliver(
	ctx context.Context,
	scope BuildScope,
	in ft.Execution,
	access ft.Access,
) (ft.ToolConfig, error) {
	state, err := s.resolve(ctx, scope)
	if err != nil || !proto.Equal(scope.Request, in.Grant.Request) {
		return ft.ToolConfig{}, errExport
	}
	ready, locked, err := s.restore(ctx, state)
	if err != nil || ready.Cold {
		return ft.ToolConfig{}, errors.Join(errExport, err)
	}
	in.Binding = state.Binding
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

func (i BuildInstallation) authorize(ctx context.Context, request BuildRequest) (ft.Grant, error) {
	read, err := i.Evidence(
		ctx,
		ft.Key{RequestID: request.Fence.GetRequestId(), AttemptID: request.Fence.GetAttemptId()},
	)
	if err != nil || !proto.Equal(read.Intent.Grant.Request, request.Scope.Request) {
		return ft.Grant{}, fleet.ErrStaleRuling
	}
	grant, err := read.ActiveGrant(request.Fence, request.Route)
	if err != nil {
		return ft.Grant{}, fmt.Errorf("check active build: %w", err)
	}
	manifest := read.Intent.Plan.Manifest
	digest, digestErr := ft.ManifestSHA256(manifest)
	if digestErr != nil || digest != request.Fence.ManifestSha256 ||
		!proto.Equal(manifest.GetPins(), grant.Request.Pins) {
		return ft.Grant{}, fleet.ErrStaleRuling
	}
	if manifest.GetTool() == nil {
		plan, planErr := ft.PreparationPlan(grant, request.Scope.BindingSHA256)
		if planErr != nil || !proto.Equal(plan.Manifest, manifest) {
			return ft.Grant{}, fleet.ErrStaleRuling
		}
	} else {
		access, accessErr := i.Authority.Current(ctx, grant, request.Route)
		closure := manifest.Tool.ClosureSha256
		if accessErr != nil || !lowerHex(closure, digestLength) || closure != access.Policy.Tool.ClosureSHA256 {
			return ft.Grant{}, fleet.ErrStaleRuling
		}
	}
	return grant, nil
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
	release.Pins.Policy, release.Pins.Capabilities, err = site.PolicyPins()
	return release, err
}

func (i BuildInstallation) work(ctx context.Context, scope BuildScope) (BuildWork, error) {
	var empty BuildWork
	site, job, err := i.Occurrence(ctx, scope.Request.GetRequestId())
	if err != nil || !fleetinventory.SameBinding(site.Endpoint.Worker, scope.Builder.Worker) {
		return empty, errExport
	}
	work, err := site.work(scope.Request)
	if err != nil {
		return empty, err
	}
	release, err := i.runtime(ctx, scope)
	if err != nil {
		return empty, err
	}
	bound, err := NewBuildScope(work.Request, work.Binding, release, scope.Builder)
	if site.BuildBinding != "" {
		if !lowerHex(site.BuildBinding, digestLength) {
			return empty, errExport
		}
		bound.BindingSHA256 = site.BuildBinding
	}
	if err != nil || !equalBuild(bound, scope) {
		return empty, errExport
	}
	manifest, err := i.Runtime.ReleasedTools(ctx, scope.Commit, work.Request.Pins)
	if err != nil {
		return empty, err
	}
	// Only the independent manifest supplies expected tool pins. The site
	// supplies the authenticated origin object pins, including the lock.
	objects := make([]ObjectPin, 0, len(work.Scope.Objects)+len(manifest.Members))
	for _, p := range work.Scope.Objects {
		if p.Use != ToolMaterial {
			if !job.permits(p) {
				return empty, errExport
			}
			objects = append(objects, p)
		}
	}
	for _, p := range manifest.Members {
		p.Commit = work.Binding.Selection.CodeCommit
		objects = append(objects, p)
	}
	work.Scope.Objects = objects
	policy, err := work.Policy(site.Endpoint.Worker, site.Local)
	if err != nil {
		return empty, err
	}
	return BuildWork{
		Scope:       bound,
		Binding:     work.Binding,
		Policy:      policy,
		Release:     work.Rule.Limits,
		Job:         job,
		Destination: site.Local.Limits,
	}, nil
}

type releasedEntry struct {
	BuildInstallation
	scope BuildScope
}

func (e releasedEntry) BindProfile(
	ctx context.Context,
	binding fleet.Binding,
) (*fv.FleetRequest, fleet.Profile, error) {
	site, _, err := e.Occurrence(ctx, binding.RequestID)
	if err != nil || !equalBuild(site.Job.Binding, binding) {
		return nil, fleet.Profile{}, errExport
	}
	work, err := site.work(e.scope.Request)
	return work.Request, work.Profile, err
}

func (e releasedEntry) Snapshot(ctx context.Context, request fleet.SnapshotRequest) (fleet.Snapshot, error) {
	var snap fleet.Snapshot
	site, _, err := e.Occurrence(ctx, e.scope.Request.GetRequestId())
	if err != nil || request.Approve == nil || !equalBuild(request.Selection, site.Job.Binding.Selection) {
		return snap, errExport
	}
	work, err := site.work(e.scope.Request)
	if err != nil || work.Profile.Tree != request.Tree {
		return snap, errExport
	}
	release, err := e.Runtime.Verify(ctx, e.scope.Commit)
	if err != nil {
		return snap, err
	}
	manifest, err := e.Runtime.ReleasedTools(ctx, e.scope.Commit, work.Request.Pins)
	if err != nil {
		return snap, err
	}
	root := filepath.Join(filepath.Dir(filepath.Dir(release.Helper)), "share/orrery/entry")
	snap = fleet.Snapshot{
		Profile:     work.Profile,
		Code:        work.Request.Pins.CodeRevision,
		Declaration: work.Request.Pins.Declaration,
	}
	for _, name := range manifest.Inputs.Files {
		path := filepath.Join(root, name)
		if !fs.ValidPath(name) || !immutableFile(path, false) {
			return fleet.Snapshot{}, errExport
		}
		data, readErr := os.ReadFile(filepath.Clean(path))
		if readErr != nil || sum(data) != manifest.Inputs.FileSHA256[name] {
			return fleet.Snapshot{}, errExport
		}
		object := fleet.SnapshotObject{
			Commit: request.Selection.CodeCommit,
			Kind:   blobKind,
			Path:   filepath.Join(request.Tree, name),
			Data:   data,
		}
		bindEntry(&object, work.Scope.Objects, data)
		if object.OID == "" || request.Approve(ctx, object) != nil {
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
	exporter, err := NewExports(
		ExportServices{
			Root:         cache,
			Work:         entry,
			Snapshots:    entry,
			Authority:    i.Authority,
			Restrictions: i.Restrictions,
			Exchange:     i.Exchange,
			Runtime: func(ctx context.Context, commit string) (Runtime, error) {
				if commit != scope.Commit {
					return Runtime{}, errRuntime
				}
				return i.runtime(ctx, scope)
			},
			Inputs: func(ctx context.Context, req *fv.FleetRequest, r Runtime) (BuildInputs, error) {
				manifest, readErr := i.Runtime.ReleasedTools(ctx, r.Commit, req.GetPins())
				return manifest.Inputs, readErr
			},
		},
	)
	if err != nil {
		return BuildService{}, err
	}
	return BuildService{
		Root:      journal,
		Runtime:   i.Runtime,
		Current:   i.Current,
		Work:      i.work,
		Authorize: i.authorize,
		Exports:   exporter,
	}, nil
}

func (s BuildService) deliverGranted(ctx context.Context, request BuildRequest) (string, error) {
	state, err := s.resolve(ctx, request.Scope)
	if err != nil {
		return "", err
	}
	grant, err := s.Authorize(ctx, request)
	if err != nil || !ft.MatchesGrant(request.Fence, grant) || !proto.Equal(grant.Request, request.Scope.Request) ||
		grant.Ruling.GetRuling().GetDecision() != fv.FleetDecision_FLEET_DECISION_GRANT {
		return "", fleet.ErrStaleRuling
	}
	plan, planErr := ft.PreparationPlan(grant, request.Scope.BindingSHA256)
	if planErr != nil || proto.Equal(plan.Fence, request.Fence) {
		return "", fleet.ErrStaleRuling
	}
	access, err := s.Exports.Authority.Current(ctx, grant, request.Route)
	if err != nil || !proto.Equal(access.Endpoint.Worker.Machine, request.Fence.Machine) {
		return "", fleet.ErrStaleRuling
	}
	key, err := component("delivery", ft.Key{RequestID: request.Fence.RequestId, AttemptID: request.Fence.AttemptId})
	if err != nil {
		return "", err
	}
	if err = saveBuild(state.dir, "delivery-"+key.Sha256, request); err != nil {
		return "", errors.Join(ErrExportUncertain, err)
	}
	cfg, err := s.Deliver(ctx, request.Scope, ft.Execution{Grant: grant, Route: request.Route}, access)
	if err != nil {
		return "", err
	}
	return cfg.ClosureSHA256, nil
}

func (r RuntimeReader) toolHashes(ctx context.Context, commit string) (string, string, string, error) {
	release, err := r.Verify(ctx, commit)
	if err != nil {
		return "", "", "", err
	}
	root := filepath.Join(filepath.Dir(filepath.Dir(release.Helper)), "share/orrery")
	accepted, err := r.Release(ctx)
	descriptor, readErr := os.ReadFile(filepath.Clean(filepath.Join(root, "fleet-runtime")))
	if err != nil || readErr != nil || accepted.Commit != commit ||
		accepted.Output != filepath.Dir(filepath.Dir(release.Helper)) ||
		sum(descriptor) != accepted.DescriptorSHA256 {
		return "", "", "", errRuntime
	}
	_, hashes, found := strings.Cut(strings.TrimSuffix(string(descriptor), "\n"), "\n")
	if !found {
		return "", "", "", errRuntime
	}
	return root, hashes, accepted.DescriptorSHA256, nil
}

func (s BuildService) available(ctx context.Context) bool {
	if ctx.Err() != nil || s.Current == nil || s.Work == nil || s.Authorize == nil || s.Exports == nil ||
		!privateBuildRoot(s.Root) ||
		!privateBuildRoot(s.Exports.Root) ||
		filepath.Dir(s.Root) != filepath.Dir(s.Exports.Root) ||
		s.Root == s.Exports.Root {
		return false
	}
	return true
}

func (s BuildService) verifyRelease(ctx context.Context, scope BuildScope, work BuildWork) (Runtime, error) {
	release, err := s.Exports.Runtime(ctx, scope.Commit)
	if err != nil || release.Commit != scope.Commit || !equalBuild(release.Pins, scope.Pins) ||
		!validComponents(scope.Pins) ||
		!validBuild(work.Policy, release, scope.Request) {
		return Runtime{}, errExport
	}
	measured, err := s.Runtime.Verify(ctx, scope.Commit)
	if err != nil || measured.Helper != release.Helper || measured.Provisioner != release.Provisioner ||
		!proto.Equal(measured.Pins.Runner, release.Pins.Runner) ||
		!proto.Equal(measured.Pins.Helper, release.Pins.Helper) {
		return Runtime{}, errRuntime
	}
	return release, nil
}

func (b buildState) matchesEvidence(e BuildEvidence) bool {
	return (b.Policy.Tool.ClosureSHA256 == "" || b.Policy.Tool.ClosureSHA256 == e.ClosureSHA256) &&
		e.Builder.Matches(b.Scope.Builder) &&
		reflect.DeepEqual(e.Inputs, b.inputs) &&
		slices.Equal(e.Members, b.members)
}

func bindEntry(object *fleet.SnapshotObject, pins []ObjectPin, data []byte) {
	for _, pin := range pins {
		if pin.Use == ft.Code && pin.Path == object.Path && pin.Commit == object.Commit && pin.SHA256 == sum(data) {
			object.Mode, object.OID = pin.Mode, pin.OID
		}
	}
}

// HasBootstrap distinguishes releases carrying authenticated offline inputs.
// The full selector and both records are verified again per request.
func (r RuntimeReader) HasBootstrap(ctx context.Context, commit string) bool {
	_, hashes, _, err := r.toolHashes(ctx, commit)
	left, right, ok := strings.Cut(hashes, " ")
	return err == nil && ok && lowerHex(left, digestLength) && lowerHex(right, digestLength)
}

// Inventory locates the protected production attempt without asking the
// controller journal (which itself consults readiness). No job, evaluation
// or disclosure is authorized by a cold answer.
func (s BuildService) Inventory(
	ctx context.Context,
	scope BuildScope,
	record WorkerRecord,
) (BuildRequest, bool, error) {
	if !s.available(ctx) || !record.Deployment.Eligible || !scope.Builder.Matches(record.Binding) ||
		!lowerHex(
			scope.BindingSHA256,
			digestLength,
		) || len(scope.Request.GetKeys()) == 0 || scope.Request.GetRequestId() == "" {
		return BuildRequest{}, false, errExport
	}
	current, err := s.Current(ctx)
	if err != nil || !scope.Builder.Matches(current) {
		return BuildRequest{}, false, errExport
	}
	if verifyErr := s.verifyInventory(ctx, scope, record); verifyErr != nil {
		return BuildRequest{}, false, verifyErr
	}
	return s.productionIntent(scope)
}

func (s BuildService) verifyInventory(ctx context.Context, scope BuildScope, record WorkerRecord) error {
	release, err := s.Runtime.Verify(ctx, scope.Commit)
	if err != nil {
		return err
	}
	release.Pins.Policy, release.Pins.Capabilities, err = record.PolicyPins()
	req := scope.Request
	if err != nil || !equalBuild(release.Pins, scope.Pins) || !equalBuild(scope.Pins, record.Deployment.Pins) ||
		!proto.Equal(req.GetPins().GetRunner(), scope.Pins.Runner) ||
		!proto.Equal(req.GetPins().GetPolicy(), scope.Pins.Policy) ||
		!proto.Equal(req.GetPins().GetCapabilities(), scope.Pins.Capabilities) {
		return errExport
	}
	manifest, err := s.Runtime.ReleasedTools(ctx, scope.Commit, req.Pins)
	if err != nil {
		return err
	}
	if len(record.Policy.Projects) > 0 && !record.Policy.supportsBuild(req, manifest) {
		return errExport
	}
	return nil
}

func (s BuildService) productionIntent(scope BuildScope) (BuildRequest, bool, error) {
	key, err := component("scope", scope)
	if err != nil {
		return BuildRequest{}, false, err
	}
	dir := filepath.Join(s.Root, key.Sha256)
	if _, err = os.Lstat(dir); errors.Is(err, fs.ErrNotExist) || s.Pending != nil && s.Pending(dir) {
		return BuildRequest{}, true, nil
	}
	var original BuildRequest
	if err != nil || !privateBuildRoot(dir) || loadBuild(dir, "intent", &original) != nil ||
		!equalBuild(original.Scope, scope) ||
		original.Fence.GetRequestId() != scope.Request.RequestId ||
		original.Fence.GetAttemptId() == "" ||
		!proto.Equal(original.Fence.GetMachine(), scope.Builder.Worker.Machine) {
		return BuildRequest{}, false, ErrExportUncertain
	}
	return original, false, nil
}

func (d PolicyDeployment) supportsBuild(req *fv.FleetRequest, manifest ToolManifest) bool {
	for _, p := range d.Projects {
		if !proto.Equal(p.Origin.Machine, req.Origin) || p.Repository != req.Keys[0].GetRepository() {
			continue
		}
		project, err := d.Project(p.Origin, p.Repository)
		if err != nil || project.DeclarationSHA256 != req.Pins.Declaration.GetSha256() ||
			project.Source != req.Pins.Source {
			return false
		}
		rule, err := project.Select(req.Argv)
		if err != nil || rule.Profile != req.Pins.Profile || rule.Profile == "" {
			return false
		}
		return manifest.Permitted(rule.Limits)
	}
	return false
}

// Permitted checks every disclosed member against each independent limit.
func (m ToolManifest) Permitted(limits ...Limits) bool {
	for _, limit := range limits {
		allowed := limit.checker()
		for _, member := range m.Members {
			if !allowed(member) {
				return false
			}
		}
	}
	return len(limits) > 0 && len(m.Members) > 0
}
