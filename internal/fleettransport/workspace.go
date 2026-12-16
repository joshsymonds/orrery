package fleettransport

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
)

// SourceInstaller operates only inside a supervisor-issued exclusive root.
type SourceInstaller struct{}

var _ Installer = SourceInstaller{}

// NewInstaller creates a stateless destination verifier.
func NewInstaller() SourceInstaller { return SourceInstaller{} }

const (
	sourceDirMode  = 0o700
	sourceFileMode = 0o600
	checkout       = "tree"
	gitDir         = checkout + "/.git"
	staging        = ".git/incoming"
	oidSHA1        = 40
	oidSHA256      = 64
)

// Install accepts a plan already fenced by the supervisor and authorized by
// WorkerAuthority. Never use a manifest as authority to select a local path.
func (SourceInstaller) Install(ctx context.Context, ws Workspace, in Blobs) (Installed, error) {
	if in == nil || !sourcePlanValid(ws) {
		return Installed{}, errSource
	}
	blobs, err := receiveSource(ctx, ws.Plan.Manifest, in)
	if err != nil {
		return Installed{}, err
	}
	material, reviewedPresent, err := verifyReviewedMaterial(ws, blobs)
	if err != nil {
		return Installed{}, err
	}
	var reviewed *reviewedMaterial
	if reviewedPresent {
		reviewed = &material
		if ws, err = withInstalledBinding(ws, material); err != nil {
			return Installed{}, err
		}
	}
	files, err := sourceLayout(ctx, ws.Plan.Manifest, ws.Policy, blobs)
	if err != nil || files.digest() != ws.Plan.Manifest.InstalledTreeSha256 {
		return Installed{}, errSource
	}
	inputs, err := siteInputs(ctx, ws)
	if err != nil {
		return Installed{}, err
	}
	root, err := freshRoot(ws.Root)
	if err != nil {
		return Installed{}, err
	}
	dest := destination{root: root, ws: ws, blobs: blobs}
	result, installErr := dest.populate(ctx, files, inputs, reviewed)
	if installErr != nil {
		for _, name := range dest.owned {
			if root.RemoveAll(name) != nil {
				installErr = errors.Join(installErr, errors.New("source cleanup incomplete"))
			}
		}
	}
	if root.Close() != nil {
		return Installed{}, errors.Join(installErr, errors.New("source workspace close failed"))
	}
	return result, installErr
}

// withInstalledBinding carries the approved binding into the workspace for
// reviewed work the authority verified under this permission and a released
// ceiling. The binding is rebuilt from the verified blobs, or matched exactly
// against a preloaded one. Verified install input without its independent
// permission or its released ceiling is refused before anything is materialized;
// it is never installed silently. Without verified install input the workspace
// is unchanged.
func withInstalledBinding(ws Workspace, material reviewedMaterial) (Workspace, error) {
	if ws.Policy.reviewedInstall == nil {
		return ws, nil
	}
	if ws.Reviewed == nil || len(ws.Policy.ReviewedOutputs) == 0 {
		return ws, ErrReviewedPermission
	}
	binding, err := installedBinding(ws, material)
	if err != nil {
		return ws, err
	}
	ws.Policy.Reviewed = binding
	return ws, nil
}

func sourcePlanValid(ws Workspace) bool {
	manifest, fence := ws.Plan.Manifest, ws.Plan.Fence
	frame := &wire.Frame{Version: ProtocolVersion, Fence: fence, Operation: &wire.Frame_Prepare{Prepare: manifest}}
	if checkFrame(frame) != nil || proto.Size(frame) > MaxFrameBytes || ws.Policy.AllowSource == nil {
		return false
	}
	if manifest.Origin.GetMachineId() == "" || manifest.Origin.GetIncarnation() == "" ||
		manifest.OriginOnly && !proto.Equal(manifest.Origin, fence.Machine) ||
		len(manifest.SiteInputIds) > 0 && !manifest.OriginOnly {
		return false
	}
	return sourceToolValid(manifest, ws.Policy.Tool) && validRevisions(manifest)
}

func sourceToolValid(manifest *wire.Manifest, tool ToolConfig) bool {
	pins := manifest.Pins
	return tool.Entry != "" && tool.Entry == pins.ToolEntry && validSHA256(tool.LockSHA256) &&
		tool.LockSHA256 == pins.LockSha256 && validSHA256(tool.ClosureSHA256) &&
		tool.ClosureSHA256 == manifest.Tool.GetClosureSha256() && proto.Equal(tool.Runner, pins.Runner)
}

func validRevisions(manifest *wire.Manifest) bool {
	code := manifest.Pins.CodeRevision
	width := len(code.GetCommit())
	if width != oidSHA1 && width != oidSHA256 || !validSourceOID(code.Commit, width) ||
		!validSourceOID(code.Tree, width) ||
		!validSHA256(code.Sha256) ||
		code.Blob != "" {
		return false
	}
	cmp := manifest.Comparison
	if cmp == nil {
		return true
	}
	return validSourceOID(cmp.Base.GetCommit(), width) && validSourceOID(cmp.Base.Tree, width) && cmp.Base.Blob == "" &&
		cmp.MergeBaseCommit == cmp.Base.Commit && len(cmp.Objects) > 0
}

func receiveSource(ctx context.Context, manifest *wire.Manifest, in Blobs) (sourceBlobs, error) {
	var contents []*wire.Blob
	for _, file := range slices.Concat(manifest.Code, manifest.Comparison.GetBaseFiles(), manifest.PortableInputs) {
		contents = append(contents, file.GetContent())
	}
	for _, edit := range manifest.Edits {
		if edit.GetWrite() != nil {
			contents = append(contents, edit.GetWrite().Content)
		}
	}
	for _, obj := range manifest.Comparison.GetObjects() {
		contents = append(contents, obj.GetContent())
	}
	if reviewed := manifest.GetReviewed(); reviewed != nil {
		contents = append(contents, reviewed.GetSource(), reviewed.GetRequest())
	}
	blobs := make(sourceBlobs)
	for _, blob := range contents {
		if !validSHA256(blob.GetSha256()) || blob.SizeBytes < 0 || ctx.Err() != nil {
			return nil, errSource
		}
		if data, ok := blobs[blob.Sha256]; ok {
			if int64(len(data)) != blob.SizeBytes {
				return nil, errSource
			}
			continue
		}
		data, err := receiveBlob(ctx, in, blob)
		if err != nil {
			return nil, err
		}
		blobs[blob.Sha256] = data
	}
	return blobs, nil
}

func receiveBlob(ctx context.Context, in Blobs, blob *wire.Blob) ([]byte, error) {
	if blob.SizeBytes == 0 && blob.Sha256 == sourceHash(nil) {
		return nil, nil
	}
	reader, err := in.Open(ctx, blob.Sha256)
	if err != nil {
		return nil, errSource
	}
	data, readErr := io.ReadAll(io.LimitReader(reader, blob.SizeBytes+1))
	if reader.Close() != nil || readErr != nil || int64(len(data)) != blob.SizeBytes ||
		sourceHash(data) != blob.Sha256 {
		return nil, errSource
	}
	return data, nil
}

func siteInputs(ctx context.Context, ws Workspace) ([]LocalInput, error) {
	var inputs []LocalInput
	seen := make(map[string]bool)
	for _, id := range ws.Plan.Manifest.SiteInputIds {
		input, ok := ws.Policy.SiteInputs[id]
		if !ok || seen[id] || id == "" || !directPath(input.Path) {
			return nil, errSource
		}
		seen[id] = true
		host := hostexec.Local{}
		data, err := host.ReadRooted(ctx, filepath.Dir(input.Path), filepath.Base(input.Path))
		if err != nil || sourceHash(data) != input.SHA256 {
			return nil, errSource
		}
		inputs = append(inputs, input)
	}
	return inputs, nil
}

func directPath(name string) bool {
	resolved, err := filepath.EvalSymlinks(name)
	return err == nil && filepath.IsAbs(name) && name == resolved && name != "/"
}

func freshRoot(name string) (*os.Root, error) {
	if !directPath(name) {
		return nil, errSource
	}
	root, err := os.OpenRoot(name)
	if err != nil {
		return nil, errSource
	}
	info, err := root.Stat(".")
	if err != nil || !privateSourceRoot(info) {
		return nil, errors.Join(errSource, root.Close())
	}
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil || len(entries) != 0 {
		return nil, errors.Join(errSource, root.Close())
	}
	return root, nil
}

func privateSourceRoot(info fs.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	const otherWriters = 0o022
	return ok && int(stat.Uid) == os.Geteuid() && info.Mode().Perm()&otherWriters == 0
}

type destination struct {
	root  *os.Root
	ws    Workspace
	blobs sourceBlobs
	owned []string
}

func (d *destination) populate(
	ctx context.Context,
	files sourceFiles,
	inputs []LocalInput,
	reviewed *reviewedMaterial,
) (Installed, error) {
	for _, dir := range []string{checkout, "home", "tmp", "reports"} {
		if d.root.Mkdir(dir, sourceDirMode) != nil {
			return Installed{}, errSource
		}
		d.owned = append(d.owned, dir)
	}
	if err := d.installGit(ctx); err != nil {
		return Installed{}, err
	}
	top := path.Join(checkout, d.ws.Plan.Manifest.Tree)
	for name, file := range files {
		target := path.Join(top, name)
		if ctx.Err() != nil || d.root.MkdirAll(path.Dir(target), sourceDirMode) != nil {
			return Installed{}, errSource
		}
		if err := d.write(target, d.blobs[file.Content.Sha256], fs.FileMode(file.Mode).Perm()); err != nil {
			return Installed{}, err
		}
	}
	if err := d.audit(ctx, files); err != nil {
		return Installed{}, err
	}
	base := d.ws.Root
	installed := Installed{
		Workspace:  d.ws,
		Tree:       filepath.Join(base, top),
		Home:       filepath.Join(base, "home"),
		Temp:       filepath.Join(base, "tmp"),
		Reports:    filepath.Join(base, "reports"),
		Inputs:     inputs,
		TreeSHA256: files.digest(),
	}
	if reviewed == nil {
		return installed, nil
	}
	if err := d.installReviewed(reviewed); err != nil {
		return Installed{}, err
	}
	installed.ReviewerRoot = filepath.Join(base, reviewerDir)
	installed.RequestFile = filepath.Join(base, requestDir, reviewedRequestFile)
	installed.Reviewed = &ReviewedLayout{Root: installed.Reports, Result: reviewedResult, Members: reviewedMembers}
	return installed, nil
}

func (d *destination) write(name string, data []byte, mode fs.FileMode) error {
	file, err := d.root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, sourceFileMode)
	if err != nil {
		return errSource
	}
	_, err = file.Write(data)
	if err == nil {
		err = file.Chmod(mode)
	}
	if file.Close() != nil || err != nil {
		return errSource
	}
	return nil
}

// Verify the final directory membership from disk, not just successful writes.
func (d *destination) audit(ctx context.Context, files sourceFiles) error {
	manifest := d.ws.Plan.Manifest
	expected := files.expectedPaths(manifest.Tree)
	err := fs.WalkDir(d.root.FS(), checkout, func(name string, entry fs.DirEntry, err error) error {
		if err != nil || ctx.Err() != nil {
			return errSource
		}
		if name == gitDir && manifest.Comparison != nil && entry.IsDir() {
			return fs.SkipDir
		}
		file, ok := expected[name]
		if !ok || entry.IsDir() != (file == nil) {
			return errSource
		}
		delete(expected, name)
		if file == nil {
			return nil
		}
		info, err := entry.Info()
		if err != nil || !verifiedMode(info, file) {
			return errSource
		}
		data, err := d.root.ReadFile(name)
		if err != nil || sourceHash(data) != file.Content.Sha256 {
			return errSource
		}
		return nil
	})
	if err != nil || len(expected) != 0 {
		return errSource
	}
	return nil
}

func (files sourceFiles) expectedPaths(tree string) sourceFiles {
	expected := make(sourceFiles)
	for name, file := range files {
		target := path.Join(checkout, tree, name)
		expected[target] = file
		for dir := path.Dir(target); dir != "."; dir = path.Dir(dir) {
			expected[dir] = nil
		}
	}
	return expected
}

func verifiedMode(info fs.FileInfo, file *wire.File) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && stat.Nlink == 1 && info.Mode() == fs.FileMode(file.Mode).Perm() &&
		info.Size() == file.Content.SizeBytes
}

// Use Git's own object format and collision checks. Incoming filenames are
// generated digests, never project paths. No project files even exist while
// Git runs. A no-comparison attempt retains no Git directory at all.
func (d *destination) git(ctx context.Context, input []byte, args ...string) ([]byte, error) {
	host := hostexec.Local{
		Environ: []string{
			"GIT_CONFIG_GLOBAL=/dev/null",
			"GIT_CONFIG_NOSYSTEM=1",
			"GIT_ALLOW_PROTOCOL=",
			"GIT_ATTR_NOSYSTEM=1",
		},
	}
	out, err := host.Git(ctx, hostexec.GitCall{Dir: filepath.Join(d.ws.Root, checkout), Args: args, Stdin: input})
	if err != nil {
		return nil, errors.New("invalid staged Git comparison")
	}
	return out, nil
}

func (d *destination) installGit(ctx context.Context) error {
	manifest := d.ws.Plan.Manifest
	format := "sha1"
	if len(manifest.Pins.CodeRevision.Commit) == oidSHA256 {
		format = "sha256"
	}
	if _, err := d.git(ctx, nil, "init", "--template=", "--object-format="+format); err != nil {
		return err
	}
	if d.root.Mkdir(path.Join(checkout, staging), sourceDirMode) != nil {
		return errSource
	}
	objects, err := sourceObjects(manifest)
	if err != nil {
		return err
	}
	for _, kind := range []string{blobKind, treeKind, commitKind} {
		if checkErr := d.storeObjects(ctx, kind, objects[kind]); checkErr != nil {
			return checkErr
		}
	}
	if manifest.Comparison == nil {
		if d.root.RemoveAll(gitDir) != nil {
			return errSource
		}
		return nil
	}
	if d.root.RemoveAll(path.Join(checkout, staging)) != nil {
		return errSource
	}
	return d.verifyGit(ctx, objects)
}

type objectSet map[string]map[string]string // type -> Git OID -> verified SHA-256

func sourceObjects(manifest *wire.Manifest) (objectSet, error) {
	objects := objectSet{blobKind: {}, treeKind: {}, commitKind: {}}
	for _, file := range slices.Concat(manifest.Code, manifest.Comparison.GetBaseFiles()) {
		if prior := objects[blobKind][file.GitOid]; prior != "" && prior != file.Content.Sha256 {
			return nil, errSource
		}
		objects[blobKind][file.GitOid] = file.Content.Sha256
	}
	for _, obj := range manifest.Comparison.GetObjects() {
		kind := commitKind
		if obj.Kind == wire.GitKind_GIT_KIND_TREE {
			kind = treeKind
		} else if obj.Kind != wire.GitKind_GIT_KIND_COMMIT {
			return nil, errSource
		}
		if !validSourceOID(obj.Oid, len(manifest.Pins.CodeRevision.Commit)) || objects[kind][obj.Oid] != "" {
			return nil, errSource
		}
		objects[kind][obj.Oid] = obj.Content.Sha256
	}
	return objects, nil
}

func (d *destination) storeObjects(ctx context.Context, kind string, objects map[string]string) error {
	if len(objects) == 0 {
		return nil
	}
	var input, expected bytes.Buffer
	for oid, sum := range objects {
		name := path.Join(staging, oid)
		if err := d.write(path.Join(checkout, name), d.blobs[sum], sourceFileMode); err != nil {
			return err
		}
		input.WriteString(name + "\n")
		expected.WriteString(oid + "\n")
	}
	got, err := d.git(ctx, input.Bytes(), "hash-object", "-w", "--no-filters", "--stdin-paths", "-t", kind)
	if err != nil || !bytes.Equal(got, expected.Bytes()) {
		return errSource
	}
	return nil
}

func (d *destination) verifyGit(ctx context.Context, objects objectSet) error {
	manifest := d.ws.Plan.Manifest
	code, cmp := manifest.Pins.CodeRevision, manifest.Comparison
	for name, value := range map[string]string{"shallow": cmp.Base.Commit, "refs/remotes/origin/main": cmp.Base.Commit} {
		target := path.Join(gitDir, name)
		if d.root.MkdirAll(path.Dir(target), sourceDirMode) != nil ||
			d.write(target, []byte(value+"\n"), sourceFileMode) != nil {
			return errSource
		}
	}
	if _, err := d.git(
		ctx,
		nil,
		"-c",
		"core.logAllRefUpdates=false",
		"update-ref",
		"--no-deref",
		"HEAD",
		code.Commit,
	); err != nil {
		return err
	}
	merge, err := d.git(ctx, nil, "merge-base", "HEAD", "origin/main")
	if err != nil || string(merge) != cmp.MergeBaseCommit+"\n" {
		return errSource
	}
	if checkErr := d.verifyCommits(ctx, objects[commitKind]); checkErr != nil {
		return checkErr
	}
	seen := make(map[string]bool)
	if checkErr := d.verifyTree(ctx, objects[treeKind], seen, code, manifest.Code); checkErr != nil {
		return checkErr
	}
	if checkErr := d.verifyTree(ctx, objects[treeKind], seen, cmp.Base, cmp.BaseFiles); checkErr != nil {
		return checkErr
	}
	if len(seen) != len(objects[treeKind]) {
		return errSource
	}
	_, err = d.git(ctx, nil, "read-tree", "HEAD")
	return err
}

func (d *destination) verifyCommits(ctx context.Context, commits map[string]string) error {
	lines, err := d.git(ctx, nil, "rev-list", "--parents", "HEAD")
	if err != nil {
		return err
	}
	base := d.ws.Plan.Manifest.Comparison.Base.Commit
	for line := range strings.Lines(string(lines)) {
		fields := strings.Fields(line)
		if len(fields) == 0 || (len(fields) == 1) != (fields[0] == base) {
			return errSource
		}
		id := fields[0]
		if commits[id] == "" {
			return errSource
		}
		obj := fleet.SnapshotObject{OID: id, Commit: id, Kind: commitKind, Data: d.blobs[commits[id]]}
		if checkErr := approveSource(ctx, d.ws.Policy, Comparison, obj); checkErr != nil {
			return checkErr
		}
		delete(commits, id)
	}
	if len(commits) != 0 {
		return errSource
	}
	return nil
}

func (d *destination) verifyTree(ctx context.Context, trees map[string]string, seen map[string]bool,
	revision *fleetv1.FleetRevision, files []*wire.File) error {
	root, err := d.git(ctx, nil, "rev-parse", revision.Commit+"^{tree}")
	if err != nil || string(root) != revision.Tree+"\n" {
		return errSource
	}
	listing, err := d.git(ctx, nil, "ls-tree", "-rtz", revision.Tree)
	if err != nil {
		return err
	}
	dirs := map[string]string{".": revision.Tree}
	expected := make(map[string]string)
	for _, file := range files {
		expected[path.Join(d.ws.Plan.Manifest.Tree, file.Path)] = fmt.Sprintf("%o blob %s", file.Mode, file.GitOid)
	}
	if checkErr := checkTreeListing(listing, expected, dirs); checkErr != nil {
		return checkErr
	}
	for name, oid := range dirs {
		obj := fleet.SnapshotObject{
			OID:    oid,
			Kind:   treeKind,
			Path:   name,
			Commit: revision.Commit,
			Data:   d.blobs[trees[oid]],
		}
		if trees[oid] == "" || approveSource(ctx, d.ws.Policy, Comparison, obj) != nil {
			return errSource
		}
		seen[oid] = true
	}
	return nil
}

func checkTreeListing(listing []byte, expected, dirs map[string]string) error {
	for _, line := range bytes.Split(bytes.TrimSuffix(listing, []byte{0}), []byte{0}) {
		meta, raw, ok := bytes.Cut(line, []byte{'\t'})
		name := string(raw)
		if !ok || !fleet.ValidSnapshotPath(name) {
			return errSource
		}
		if oid, tree := strings.CutPrefix(string(meta), "040000 tree "); tree {
			if dirs[name] != "" {
				return errSource
			}
			dirs[name] = oid
			continue
		}
		if expected[name] != string(meta) {
			return errSource
		}
		delete(expected, name)
	}
	if len(expected) != 0 {
		return errSource
	}
	return nil
}
