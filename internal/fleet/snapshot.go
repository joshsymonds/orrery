package fleet

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
)

// Snapshotter is the local, read-only companion to Resolver. Snapshot reads
// Selection.CodeCommit and (only when requested) BaseCommit, both full IDs.
// Tree is the selected profile subtree. No ref, checkout, edit data or installed
// declaration supplies code. Refuse if exact comparison needs unapproved data.
type Snapshotter interface {
	Snapshot(context.Context, SnapshotRequest) (Snapshot, error)
}

// SnapshotRequest narrows the immutable selection by subtree and private disclosure policy.
type SnapshotRequest struct {
	Selection  Selection
	Tree       string
	BaseCommit string // empty means no Git comparison
	// Mandatory for every returned object, including comparison metadata.
	// Paths are literal repository paths; Data is borrowed, read-only.
	Approve func(context.Context, SnapshotObject) error
}

// SnapshotObject is a regular blob (Git mode 0100644 or 0100755) or one
// explicitly approved comparison object. Commit and Path identify its use,
// not just its content: approval of one path never approves another alias.
type SnapshotObject struct {
	Commit string
	Path   string
	OID    string
	Kind   string // Git type: blob, tree or commit
	Mode   uint32
	Data   []byte
}

// Snapshot holds only the approved subset, not the entire repository behind the code pin.
type Snapshot struct {
	Profile     Profile // local only, selected from the independently resolved declaration
	Declaration *fleetv1.FleetRevision
	Code        *fleetv1.FleetRevision
	Files       []SnapshotObject // regular blobs only; before explicit edits
	Comparison  *SnapshotComparison
}

// SnapshotComparison retains the requested endpoint separately from the
// merge base. Objects is the bounded graph needed in addition to regular
// files, not permission to traverse arbitrary history on the worker.
type SnapshotComparison struct {
	Base            *fleetv1.FleetRevision
	MergeBaseCommit string
	Files           []SnapshotObject
	Objects         []SnapshotObject
}

// ValidSnapshotPath applies exactly the declaration's literal file grammar at
// the transport boundary too (not filepath.Clean, and never a pathspec).
func ValidSnapshotPath(name string) bool { return canonicalPath(name) }

// Snapshot binds the selected profile again rather than trusting a candidate's
// tree. R1 hashes the whole repository; the second pass retains selected bytes
// only. No declaration revision is ever passed to snapshotFiles.
func (resolver LocalResolver) Snapshot(ctx context.Context, req SnapshotRequest) (Snapshot, error) {
	sel := req.Selection
	if req.Approve == nil || sel.RequiredProfile == "" {
		return Snapshot{}, errors.New("missing snapshot disclosure policy or profile")
	}
	resolved, err := resolver.Resolve(ctx, sel)
	if err != nil {
		return Snapshot{}, err
	}
	profile := resolved.Manifest.Profiles[sel.RequiredProfile]
	if profile.Tree != req.Tree {
		return Snapshot{}, errors.New("snapshot tree differs from selected profile")
	}
	reader := objectReader{common: sel.CommonDir, host: hostexec.Local{Environ: []string{
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_ALLOW_PROTOCOL=",
		"GIT_OPTIONAL_LOCKS=0",
		"GIT_GRAFT_FILE=/dev/null",
	}}}
	if checkErr := reader.checkRepository(ctx, sel.Repository); checkErr != nil {
		return Snapshot{}, checkErr
	}
	var protected []string
	for _, other := range resolved.Manifest.Profiles {
		for _, name := range other.Inputs.SiteBound {
			protected = append(protected, strings.ToLower(path.Join(other.Tree, name)))
		}
	}
	result := Snapshot{Code: resolved.Code, Profile: profile, Declaration: resolved.Declaration}
	var metadata []SnapshotObject
	result.Files, metadata, err = reader.snapshotFiles(ctx, req, result.Code, protected)
	if err != nil {
		return Snapshot{}, err
	}
	if req.BaseCommit != "" {
		result.Comparison, err = reader.comparison(ctx, req, metadata, protected)
		if err != nil {
			return Snapshot{}, err
		}
	}
	return result, nil
}

func (r *objectReader) snapshotFiles(ctx context.Context, req SnapshotRequest, revision *fleetv1.FleetRevision,
	protected []string) ([]SnapshotObject, []SnapshotObject, error) {
	files, err := r.list(ctx, revision.Tree, "")
	if err != nil {
		return nil, nil, err
	}
	prefix := ""
	if req.Tree != "." {
		prefix = req.Tree + "/"
	}
	selected := make(fileIndex)
	var trees []SnapshotObject
	if req.BaseCommit != "" {
		trees = append(trees, SnapshotObject{Commit: revision.Commit, Path: ".", Kind: "tree", OID: revision.Tree})
	}
	for _, name := range slices.Sorted(maps.Keys(files)) {
		file := files[name]
		if outsideSnapshot(name, prefix) {
			// Even the raw root tree would reveal sibling names and IDs.
			if req.BaseCommit != "" {
				return nil, nil, errors.New("exact Git comparison would expose unselected paths")
			}
			continue
		}
		if !canonicalPath(name) {
			return nil, nil, errors.New("unsafe snapshot path")
		}
		if file.mode == "040000" {
			if req.BaseCommit != "" {
				trees = append(trees, SnapshotObject{Commit: revision.Commit, Path: name, OID: file.oid, Kind: "tree"})
			}
			continue
		}
		if !file.regular() || pathConflict(protected, []string{strings.ToLower(name)}) {
			return nil, nil, errors.New("protected or non-regular snapshot file")
		}
		selected[name] = file
	}
	blobs, err := r.snapshotBlobs(ctx, req, revision.Commit, selected)
	if err != nil {
		return nil, nil, err
	}
	return blobs, trees, nil
}

func outsideSnapshot(name, prefix string) bool {
	return !strings.HasPrefix(name, prefix) && !strings.HasPrefix(prefix, name+"/")
}

func (r *objectReader) snapshotBlobs(ctx context.Context, req SnapshotRequest, commit string,
	files fileIndex) ([]SnapshotObject, error) {
	names := slices.Sorted(maps.Keys(files))
	const regular, executable = 0o100644, 0o100755
	objects := make([]SnapshotObject, 0, len(names))
	for len(names) > 0 {
		input, count := files.batch(names)
		data, err := r.git(ctx, r.common, input, "cat-file", "--batch")
		if err != nil {
			return nil, err
		}
		for _, name := range names[:count] {
			file := files[name]
			header, body, ok := bytes.Cut(data, []byte{'\n'})
			if !ok || string(header) != fmt.Sprintf("%s blob %d", file.oid, file.size) ||
				int64(len(body)) <= file.size || body[file.size] != '\n' {
				return nil, errors.New("invalid snapshot blob")
			}
			obj := SnapshotObject{Kind: "blob", OID: file.oid, Path: name, Commit: commit,
				Mode: regular, Data: body[:file.size:file.size]}
			if file.mode == "100755" {
				obj.Mode = executable
			}
			if req.Approve(ctx, obj) != nil {
				return nil, errors.New("snapshot file not approved")
			}
			objects = append(objects, obj)
			data = body[file.size+1:]
		}
		names = names[count:]
	}
	return objects, nil
}

func (r *objectReader) comparison(ctx context.Context, req SnapshotRequest, trees []SnapshotObject,
	protected []string) (*SnapshotComparison, error) {
	if req.BaseCommit == req.Selection.InstalledCommit {
		return nil, errors.New("installed declaration cannot supply comparison code")
	}
	base, err := r.commitTree(ctx, req.BaseCommit)
	if err != nil {
		return nil, err
	}
	files, baseTrees, err := r.snapshotFiles(ctx, req, base, protected)
	if err != nil {
		return nil, err
	}
	commits, err := r.ancestry(ctx, req.Selection.CodeCommit, base.Commit)
	if err != nil {
		return nil, err
	}
	result := &SnapshotComparison{Base: base, MergeBaseCommit: base.Commit, Files: files}
	result.Objects, err = r.metadata(ctx, req, slices.Concat(commits, trees, baseTrees))
	if err != nil {
		return nil, err
	}
	return result, nil
}

// Batch raw object reads, but check every use before deduplicating. A shared
// tree at two paths (or revisions) needs permission for both.
func (r *objectReader) metadata(
	ctx context.Context,
	req SnapshotRequest,
	objects []SnapshotObject,
) ([]SnapshotObject, error) {
	var input bytes.Buffer
	for _, obj := range objects {
		input.WriteString(obj.OID + "\n")
	}
	data, err := r.git(ctx, r.common, input.Bytes(), "cat-file", "--batch")
	if err != nil {
		return nil, err
	}
	var approved []SnapshotObject
	seen := make(map[string]bool)
	for _, obj := range objects {
		header, body, ok := bytes.Cut(data, []byte{'\n'})
		number, matched := strings.CutPrefix(string(header), obj.OID+" "+obj.Kind+" ")
		size, parseErr := strconv.Atoi(number)
		if !ok || !matched || parseErr != nil || size < 0 || size >= len(body) || body[size] != '\n' {
			return nil, errors.New("invalid comparison metadata")
		}
		obj.Data = body[:size:size]
		if req.Approve(ctx, obj) != nil {
			return nil, errors.New("comparison metadata not approved")
		}
		if !seen[obj.OID] {
			approved = append(approved, obj)
			seen[obj.OID] = true
		}
		data = body[size+1:]
	}
	return approved, nil
}

// The explicit base used by check-changed must be an ancestor. Cut history
// there, retaining only commit headers/bodies along the ancestry and NO
// intermediate trees. A merge needing another history is not representable.
func (r *objectReader) ancestry(ctx context.Context, code, base string) ([]SnapshotObject, error) {
	if _, err := r.git(ctx, r.common, nil, "merge-base", "--is-ancestor", base, code); err != nil {
		return nil, errors.New("comparison base not an ancestor")
	}
	data, err := r.git(ctx, r.common, nil, "rev-list", "--ancestry-path", "--parents", base+".."+code)
	if err != nil {
		return nil, err
	}
	ids := map[string]bool{base: true}
	var parents []string
	for line := range strings.Lines(string(data)) {
		fields := strings.Fields(line)
		if len(fields) < 2 || r.checkObject(ctx, fields[0]) != nil {
			return nil, errors.New("incomplete comparison ancestry")
		}
		ids[fields[0]] = true
		parents = append(parents, fields[1:]...)
	}
	if !ids[code] || slices.ContainsFunc(parents, func(id string) bool { return !ids[id] }) {
		return nil, errors.New("comparison requires unrelated history")
	}
	var commits []SnapshotObject
	for _, id := range slices.Sorted(maps.Keys(ids)) {
		commits = append(commits, SnapshotObject{Kind: "commit", Commit: id, OID: id})
	}
	return commits, nil
}
