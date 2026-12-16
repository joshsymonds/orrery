package fleettransport

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"maps"
	"path"
	"reflect"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
)

var errSource = errors.New("fleet source identity, membership or authorization mismatch")

const (
	regularMode    = 0o100644
	executableMode = 0o100755
	blobKind       = "blob"
	commitKind     = "commit"
	treeKind       = "tree"
)

// SourceBuilder prepares the controller side of a transfer.
// B is the sealed reader view; construction and policy checks use the
// private writable collection, never a consumer-supplied reader.
type SourceBuilder[B Blobs] struct {
	SourceConfig
	seal func(sourceBlobs) B
}

var _ Builder = SourceBuilder[Blobs]{}

// NewBuilder requires both trusted adapters; there is no checkout fallback.
func NewBuilder(config SourceConfig) SourceBuilder[Blobs] {
	return SourceBuilder[Blobs]{SourceConfig: config, seal: func(data sourceBlobs) Blobs { return data }}
}

// Keep the approved bytes, not a recipe to re-open mutable caller data. Only
// entries actually referenced by the finished manifest are inserted.
type sourceBlobs map[string][]byte

func (b sourceBlobs) Open(ctx context.Context, digest string) (io.ReadCloser, error) {
	data, ok := b[digest]
	if !ok || ctx.Err() != nil {
		return nil, errSource
	}
	return io.NopCloser(bytes.NewReader(data)), nil
}

func (b sourceBlobs) Close() error { clear(b); return nil }

func sourceHash(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }

func (b sourceBlobs) add(data []byte) *wire.Blob {
	sum := sourceHash(data)
	b[sum] = bytes.Clone(data)
	return &wire.Blob{Sha256: sum, SizeBytes: int64(len(data))}
}

// Build revalidates the occurrence and seals only its independently authorized bytes.
func (b SourceBuilder[B]) Build(ctx context.Context, exec Execution, access Access) (Plan, B, error) {
	var empty B
	if b.seal == nil {
		return Plan{}, empty, errSource
	}
	plan, blobs, err := b.prepare(ctx, exec, access)
	if err != nil {
		return Plan{}, empty, err
	}
	return plan, b.seal(blobs), nil
}

func (b SourceBuilder[B]) prepare(ctx context.Context, exec Execution, access Access) (Plan, sourceBlobs, error) {
	candidate := access.Candidate
	if !b.revalidated(ctx, exec, access) {
		return Plan{}, nil, errSource
	}
	fence, err := sourceFence(exec.Grant, candidate)
	if err != nil {
		return Plan{}, nil, err
	}
	// Reviewed material is refused before any source object is read.
	if checkErr := reviewedGrant(exec, access, fence); checkErr != nil {
		return Plan{}, nil, checkErr
	}
	snap, err := b.resolve(ctx, exec, access)
	if err != nil {
		return Plan{}, nil, err
	}
	manifest, err := sourceManifest(exec, access)
	if err != nil {
		return Plan{}, nil, err
	}
	blobs := make(sourceBlobs)
	if checkErr := blobs.snapshot(manifest, snap, exec.Source.BaseCommit); checkErr != nil {
		return Plan{}, nil, checkErr
	}
	if checkErr := blobs.explicit(manifest, exec.Source, exec.Binding.Selection.Edits, snap.Profile); checkErr != nil {
		return Plan{}, nil, checkErr
	}
	if checkErr := attachReviewed(manifest, exec.Reviewed); checkErr != nil {
		return Plan{}, nil, checkErr
	}
	if _, envErr := sandboxVariables(access.Policy.Tool.Environment, manifest); envErr != nil {
		return Plan{}, nil, errSource
	}
	files, err := sourceLayout(ctx, manifest, access.Policy, blobs)
	if err != nil {
		return Plan{}, nil, err
	}
	manifest.InstalledTreeSha256 = files.digest()
	fence.ManifestSha256, err = ManifestSHA256(manifest)
	frame := &wire.Frame{Version: ProtocolVersion, Fence: fence, Operation: &wire.Frame_Prepare{Prepare: manifest}}
	if err != nil || checkFrame(frame) != nil || proto.Size(frame) > MaxFrameBytes || ctx.Err() != nil {
		return Plan{}, nil, errSource
	}
	return Plan{Fence: fence, Manifest: manifest}, blobs, nil
}

func (b SourceBuilder[B]) revalidated(ctx context.Context, exec Execution, access Access) bool {
	req := exec.Grant.Request
	return b.Binder != nil && b.Snapshots != nil && access.Policy.AllowSource != nil &&
		req.GetPins().GetProfile() != "" &&
		b.Binder.Revalidate(ctx, exec.Binding, req) == nil
}

func (b SourceBuilder[B]) resolve(ctx context.Context, exec Execution, access Access) (fleet.Snapshot, error) {
	req, candidate := exec.Grant.Request, access.Candidate
	selection := exec.Binding.Selection
	selection.RequiredProfile = req.Pins.Profile
	snap, err := b.Snapshots.Snapshot(ctx, fleet.SnapshotRequest{Selection: selection, Tree: candidate.Profile.Tree,
		BaseCommit: exec.Source.BaseCommit, Approve: func(ctx context.Context, obj fleet.SnapshotObject) error {
			use := Comparison
			if obj.Commit == selection.CodeCommit && obj.Kind == blobKind {
				use = Code
			}
			return approveSource(ctx, access.Policy, use, obj)
		}})
	// Inventory fills an omitted lock digest from the pinned code tree.
	if snap.Profile.Toolchain.LockSHA256 == "" && candidate.Profile.Toolchain.LockSHA256 != "" {
		snap.Profile.Toolchain.LockSHA256 = req.Pins.LockSha256
	}
	if err != nil || !proto.Equal(snap.Code, req.Pins.CodeRevision) ||
		!proto.Equal(snap.Declaration, req.Pins.Declaration) ||
		!reflect.DeepEqual(snap.Profile, candidate.Profile) {
		return fleet.Snapshot{}, errSource
	}
	return snap, nil
}

// The controller checks journal currency. Here bind exactly the records and
// destination to which the source is about to be disclosed.
func sourceFence(grant Grant, candidate fleet.Candidate) (*wire.Fence, error) {
	if !linkedSourceGrant(grant) {
		return nil, errSource
	}
	board, lease := grant.Board.GetBoard(), grant.Lease.GetLease()
	req := grant.Request
	if !slices.Contains(board.RequestIds, req.RequestId) || !proto.Equal(candidate.Origin, req.Origin) ||
		!proto.Equal(candidate.Destination, lease.Machine) || !slices.Equal(candidate.DeviceIDs, lease.DeviceIds) ||
		req.OriginOnly && !proto.Equal(req.Origin, lease.Machine) {
		return nil, errSource
	}
	for _, record := range []*fleetv1.FleetRecord{grant.Board, grant.Ruling, grant.Lease, grant.Attempt} {
		if record.RequestId != req.RequestId {
			return nil, errSource
		}
	}
	return &wire.Fence{
		RequestId:       req.RequestId,
		BoardId:         grant.Board.RecordId,
		BoardGeneration: proto.Uint64(board.Generation),
		RulingId:        grant.Ruling.RecordId,
		GrantId:         lease.GrantId,
		LeaseId:         grant.Lease.RecordId,
		HolderId:        lease.HolderId,
		AttemptId:       grant.Attempt.RecordId,
		Machine:         proto.CloneOf(lease.Machine),
	}, nil
}

func linkedSourceGrant(g Grant) bool {
	board, ruling, lease, attempt := g.Board.GetBoard(), g.Ruling.GetRuling(), g.Lease.GetLease(), g.Attempt.GetAttempt()
	if board == nil || ruling == nil || lease == nil || attempt == nil || lease.Released ||
		ruling.Decision != fleetv1.FleetDecision_FLEET_DECISION_GRANT || ruling.BoardId != g.Board.RecordId ||
		ruling.BoardGeneration != board.Generation || lease.RulingId != g.Ruling.RecordId || attempt.LeaseId != g.Lease.RecordId ||
		attempt.GrantId != lease.GrantId || attempt.HolderId != lease.HolderId || !proto.Equal(attempt.Machine, lease.Machine) {
		return false
	}
	return true
}

func sourceManifest(exec Execution, access Access) (*wire.Manifest, error) {
	req, profile, lease := exec.Grant.Request, access.Candidate.Profile, exec.Grant.Lease.GetLease()
	tool := access.Policy.Tool
	if !validSHA256(tool.ClosureSHA256) || tool.Entry != req.Pins.ToolEntry || tool.LockSHA256 != req.Pins.LockSha256 ||
		!proto.Equal(tool.Runner, req.Pins.Runner) {
		return nil, errSource
	}
	cache := wire.Cache_CACHE_ATTEMPT
	if profile.Toolchain.Cache == fleet.CacheProject {
		cache = wire.Cache_CACHE_PROJECT
	}
	manifest := &wire.Manifest{
		Gate:         proto.CloneOf(exec.Source.Gate),
		Pins:         proto.CloneOf(req.Pins),
		Origin:       proto.CloneOf(req.Origin),
		OriginOnly:   req.OriginOnly,
		Argv:         slices.Clone(req.Argv),
		Tree:         profile.Tree,
		Tool:         &wire.Tool{Cache: cache, ClosureSha256: tool.ClosureSHA256},
		DeviceIds:    slices.Clone(lease.DeviceIds),
		LeaseExpires: proto.CloneOf(lease.Expires),
		Outputs:      sourceOutputs(exec, access),
	}
	// Only opaque local IDs, never the file, path, target or digest.
	for _, target := range profile.Inputs.SiteBound {
		var matches []string
		for id, input := range access.Policy.SiteInputs {
			if input.Target == target {
				matches = append(matches, id)
			}
		}
		if len(matches) != 1 || !manifest.OriginOnly || !fleet.ValidSnapshotPath(matches[0]) ||
			strings.Contains(matches[0], "/") {
			return nil, errSource
		}
		manifest.SiteInputIds = append(manifest.SiteInputIds, matches[0])
	}
	return manifest, nil
}

func sourceOutputs(exec Execution, access Access) *wire.OutputPolicy {
	profile := access.Candidate.Profile
	out := profile.Outputs
	delivery := map[fleet.Delivery]wire.Delivery{fleet.DeliveryDeny: wire.Delivery_DELIVERY_DENY,
		fleet.DeliveryLocal: wire.Delivery_DELIVERY_LOCAL, fleet.DeliveryReturn: wire.Delivery_DELIVERY_RETURN}
	outputs := &wire.OutputPolicy{
		MaxBytes: proto.Int64(out.MaxBytes),
		Files:    delivery[out.Return],
		Dumps:    delivery[out.Dump],
	}
	for _, name := range out.Paths {
		item := &wire.Output{
			Path:     name,
			Required: slices.Contains(exec.Binding.Files, path.Join(profile.Tree, name)),
			Delivery: outputs.Files,
		}
		// Fixed approvals identify the report independently. A diagnostic
		// path must always use the dump ceiling, including before handoff.
		if access.Policy.ApprovalDigest != nil && dumpName(name) {
			item.Dump, item.Delivery = true, outputs.Dumps
		}
		for _, artifact := range access.Candidate.Outputs {
			if artifact.Path == name {
				item.Dump = artifact.Dump
				item.Delivery = delivery[artifact.Delivery]
			}
		}
		outputs.Outputs = append(outputs.Outputs, item)
	}
	return outputs
}

func (b sourceBlobs) snapshot(manifest *wire.Manifest, snap fleet.Snapshot, base string) error {
	var err error
	manifest.Code, err = b.files(manifest.Tree, snap.Code.Commit, snap.Files)
	if err != nil || (snap.Comparison == nil) != (base == "") {
		return errSource
	}
	cmp := snap.Comparison
	if cmp == nil {
		return nil
	}
	if cmp.Base.GetCommit() != base || cmp.MergeBaseCommit != base {
		return errSource
	}
	files, err := b.files(manifest.Tree, base, cmp.Files)
	if err != nil {
		return err
	}
	comparison := &wire.Comparison{Base: proto.CloneOf(cmp.Base), MergeBaseCommit: base, BaseFiles: files}
	comparison.Base.Sha256 = indexSource(files).digest()
	for _, obj := range cmp.Objects {
		kind := wire.GitKind_GIT_KIND_COMMIT
		if obj.Kind == treeKind {
			kind = wire.GitKind_GIT_KIND_TREE
		} else if obj.Kind != commitKind {
			return errSource
		}
		comparison.Objects = append(
			comparison.Objects,
			&wire.GitObject{Oid: obj.OID, Kind: kind, Content: b.add(obj.Data)},
		)
	}
	manifest.Comparison = comparison
	return nil
}

func (b sourceBlobs) files(tree, commit string, objects []fleet.SnapshotObject) ([]*wire.File, error) {
	prefix := ""
	if tree != "." {
		prefix = tree + "/"
	}
	var files []*wire.File
	for _, obj := range objects {
		name, ok := strings.CutPrefix(obj.Path, prefix)
		if !ok || obj.Commit != commit || obj.Kind != blobKind {
			return nil, errSource
		}
		files = append(files, &wire.File{Path: name, Mode: obj.Mode, GitOid: obj.OID, Content: b.add(obj.Data)})
	}
	return files, nil
}

func (b sourceBlobs) explicit(
	manifest *wire.Manifest,
	in SourceInputs,
	edits []fleet.Edit,
	profile fleet.Profile,
) error {
	writes := make(map[string]FileData)
	for _, file := range in.Edits {
		writes[file.Path] = file
	}
	if len(writes) != len(in.Edits) {
		return errSource
	}
	for _, edit := range edits {
		item := &wire.Edit{Path: edit.Path, Change: &wire.Edit_Delete{Delete: &wire.Delete{}}}
		if !edit.Deleted {
			file, ok := writes[edit.Path]
			if !ok || sourceHash(file.Data) != edit.SHA256 {
				return errSource
			}
			delete(writes, edit.Path)
			item.Change = &wire.Edit_Write{
				Write: &wire.File{Path: file.Path, Mode: file.Mode, Content: b.add(file.Data)},
			}
		}
		manifest.Edits = append(manifest.Edits, item)
	}
	if len(writes) != 0 || len(in.Portable) != len(profile.Inputs.Portable) {
		return errSource
	}
	for _, file := range in.Portable {
		if !slices.Contains(profile.Inputs.Portable, file.Path) {
			return errSource
		}
		manifest.PortableInputs = append(
			manifest.PortableInputs,
			&wire.File{Path: file.Path, Mode: file.Mode, Content: b.add(file.Data)},
		)
	}
	return nil
}

type sourceFiles map[string]*wire.File

func indexSource(files []*wire.File) sourceFiles {
	index := make(sourceFiles)
	for _, file := range files {
		index[file.GetPath()] = file
	}
	return index
}

// Like R1, but only the resulting literal paths, modes and content hashes,
// relative to the profile root. Git metadata and private mounts are not files.
func (files sourceFiles) digest() string { return files.withEdits(nil) }

// For a complete root we can additionally reconcile the original (pre-edit)
// file list and ordered edit identities against R1. Never demand unrelated
// blobs just to reproduce that repository-wide hash for a subtree.
func (files sourceFiles) withEdits(edits []*wire.Edit) string {
	hash := sha256.New()
	for _, name := range slices.Sorted(maps.Keys(files)) {
		file := files[name]
		fmt.Fprintf(hash, "%o\x00%s\x00%s\n", file.GetMode(), name, file.GetContent().GetSha256())
	}
	for _, edit := range edits {
		fmt.Fprintf(
			hash,
			"edit\x00%s\x00%t\x00%s\n",
			edit.GetPath(),
			edit.GetDelete() != nil,
			edit.GetWrite().GetContent().GetSha256(),
		)
	}
	return fmt.Sprintf("%x", hash.Sum(nil))
}

func approveSource(ctx context.Context, policy Policy, use MaterialUse, obj fleet.SnapshotObject) error {
	if obj.Kind != "" && len(policy.SiteInputs) > 0 {
		sum := sourceHash(obj.Data)
		for _, private := range policy.SiteInputs {
			if private.SHA256 == sum {
				return errSource
			}
		}
	}
	if ctx.Err() != nil || policy.AllowSource == nil ||
		policy.AllowSource(ctx, Material{Use: use, Object: obj}) != nil {
		return errSource
	}
	return nil
}

// Reserve every component including directories, so case aliases, file/dir
// conflicts and attempts to reuse a deletion cannot depend on creation order.
type sourcePaths map[string]string

func (paths sourcePaths) reserve(name string) error {
	if !fleet.ValidSnapshotPath(name) {
		return errSource
	}
	key := strings.ToLower(name)
	if paths[key] != "" {
		return errSource
	}
	paths[key] = name
	for dir := path.Dir(name); dir != "."; dir = path.Dir(dir) {
		key = strings.ToLower(dir)
		if prev := paths[key]; prev != "" && prev != dir+"/" {
			return errSource
		}
		paths[key] = dir + "/"
	}
	return nil
}

func (paths sourcePaths) check(
	ctx context.Context,
	ws Workspace,
	blobs sourceBlobs,
	use MaterialUse,
	file *wire.File,
) error {
	manifest := ws.Plan.Manifest
	commit := ""
	switch use {
	case Code:
		commit = manifest.Pins.CodeRevision.Commit
	case Comparison:
		commit = manifest.Comparison.Base.Commit
	case WorkingEdit, Portable: // Explicit material has no Git identity.
	}
	if file == nil || file.Mode != regularMode && file.Mode != executableMode ||
		!validSourceOID(file.GitOid, len(commit)) {
		return errSource
	}
	if use != WorkingEdit || paths[strings.ToLower(file.Path)] != file.Path {
		if err := paths.reserve(file.Path); err != nil {
			return err
		}
	}
	obj := fleet.SnapshotObject{
		Commit: commit,
		Path:   path.Join(manifest.Tree, file.Path),
		Kind:   blobKind,
		Mode:   file.Mode,
		OID:    file.GitOid,
		Data:   blobs[file.Content.GetSha256()],
	}
	return approveSource(ctx, ws.Policy, use, obj)
}

func validSourceOID(oid string, width int) bool {
	return len(oid) == width && strings.Trim(oid, "0123456789abcdef") == ""
}

func sourceLayout(ctx context.Context, manifest *wire.Manifest, policy Policy, blobs sourceBlobs) (sourceFiles, error) {
	ws := Workspace{Plan: Plan{Manifest: manifest}, Policy: policy}
	if manifest.Tree != "." && !fleet.ValidSnapshotPath(manifest.Tree) {
		return nil, errSource
	}
	paths, basePaths, err := reservedInputs(policy)
	if err != nil {
		return nil, err
	}
	for _, file := range manifest.Code {
		if checkErr := paths.check(ctx, ws, blobs, Code, file); checkErr != nil {
			return nil, checkErr
		}
	}
	if checkErr := checkBase(ctx, ws, basePaths, blobs); checkErr != nil {
		return nil, checkErr
	}
	files := indexSource(manifest.Code)
	if manifest.Tree == "." && files.withEdits(manifest.Edits) != manifest.Pins.CodeRevision.Sha256 {
		return nil, errSource
	}
	if checkErr := files.apply(ctx, ws, paths, blobs); checkErr != nil {
		return nil, checkErr
	}
	for _, file := range manifest.PortableInputs {
		if checkErr := paths.check(ctx, ws, blobs, Portable, file); checkErr != nil {
			return nil, checkErr
		}
		files[file.Path] = file
	}
	if !slices.ContainsFunc(manifest.Code, func(file *wire.File) bool {
		return path.Join(manifest.Tree, file.Path) == manifest.Pins.LockPath &&
			file.Content.GetSha256() == manifest.Pins.LockSha256
	}) {
		return nil, errSource
	}
	return files, nil
}

func reservedInputs(policy Policy) (sourcePaths, sourcePaths, error) {
	paths := make(sourcePaths)
	for _, input := range policy.SiteInputs {
		if paths.reserve(input.Target) != nil {
			return nil, nil, errSource
		}
	}
	return paths, maps.Clone(paths), nil
}

func checkBase(ctx context.Context, ws Workspace, basePaths sourcePaths, blobs sourceBlobs) error {
	if cmp := ws.Plan.Manifest.Comparison; cmp != nil {
		for _, file := range cmp.BaseFiles {
			if err := basePaths.check(ctx, ws, blobs, Comparison, file); err != nil {
				return err
			}
		}
		if cmp.Base.GetSha256() != indexSource(cmp.BaseFiles).digest() {
			return errSource
		}
	}
	return nil
}

func (files sourceFiles) apply(ctx context.Context, ws Workspace, paths sourcePaths, blobs sourceBlobs) error {
	manifest := ws.Plan.Manifest
	seen := make(map[string]bool)
	for _, edit := range manifest.Edits {
		name := edit.GetPath()
		full := path.Join(manifest.Tree, name)
		if !fleet.ValidSnapshotPath(name) || seen[name] || strings.EqualFold(full, manifest.Pins.LockPath) ||
			strings.EqualFold(full, fleet.DeclarationPath) {
			return errSource
		}
		seen[name] = true
		if write := edit.GetWrite(); write != nil {
			if write.Path != name || files[name] == nil && paths[strings.ToLower(name)] != "" {
				return errSource
			}
			if err := paths.check(ctx, ws, blobs, WorkingEdit, write); err != nil {
				return err
			}
			files[name] = write
			continue
		}
		if edit.GetDelete() == nil || files[name] == nil {
			return errSource
		}
		if checkErr := approveSource(ctx, ws.Policy, WorkingEdit, fleet.SnapshotObject{Path: full}); checkErr != nil {
			return checkErr
		}
		delete(files, name)
	}
	return nil
}
