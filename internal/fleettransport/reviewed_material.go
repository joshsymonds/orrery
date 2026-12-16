package fleettransport

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"

	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
)

// Installed locations for reviewed work, relative to the workspace root. The
// reviewer root and the request are separate from the candidate tree and the
// reporter root, and only the reports directory holds reporter output.
const (
	reviewerDir         = "reviewer"
	requestDir          = "request"
	reviewedSourceFile  = "source.json"
	reviewedRequestFile = "request.json"
	reviewedResult      = "result.json"
	reviewedMembers     = "members"
	// reviewedTree is the materialized approved source, read-only at the reporter's /reviewed.
	reviewedTree = "tree"
	// reviewedFileMode is the read-only mode of the installed reviewed source and request.
	reviewedFileMode os.FileMode = 0o400
	// permissionBits keeps the permission bits of a source file mode.
	permissionBits = 0o777
)

// reviewedMaterial is the verified reviewed content the destination installs.
type reviewedMaterial struct {
	source  []byte
	request []byte
}

// verifyReviewedMaterial checks, on receipt and for each use separately, the blobs the
// descriptor names. The descriptor must attest to the independent permission;
// the source must be the canonical encoding of the tree the manifest declares;
// the request must be the exact canonical private recipe JSON the reporter
// reads, and the fence must name the attempt the permission approved. The bool
// is true only for reviewed work; ordinary work returns no material and no error
// once the permission and the manifest agree that there is no reviewed descriptor.
func verifyReviewedMaterial(ws Workspace, blobs sourceBlobs) (reviewedMaterial, bool, error) {
	manifest := ws.Plan.Manifest
	if attestReviewed(manifest, ws.Reviewed) != nil {
		return reviewedMaterial{}, false, errSource
	}
	descriptor := manifest.GetReviewed()
	if descriptor == nil {
		return reviewedMaterial{}, false, nil
	}
	// The destination knows its own tool policy; proof and deployment are
	// checked by the Authority that derived the permission, not here.
	tool := ws.Policy.Tool
	if ws.Reviewed.Tool != (ReviewedTool{Entry: tool.Entry, LockSHA256: tool.LockSHA256, ClosureSHA256: tool.ClosureSHA256}) {
		return reviewedMaterial{}, false, errSource
	}
	if ws.Reviewed.Request == "" || ws.Plan.Fence.GetRequestId() != ws.Reviewed.Request {
		return reviewedMaterial{}, false, errSource
	}
	if ws.Reviewed.Attempt == "" || ws.Plan.Fence.GetAttemptId() != ws.Reviewed.Attempt {
		return reviewedMaterial{}, false, errSource
	}
	source, err := reviewedSourceBlob(manifest, blobs)
	if err != nil {
		return reviewedMaterial{}, false, errSource
	}
	request, err := receivedBlob(blobs, descriptor.GetRequest())
	if err != nil || !validRecipe(request) {
		return reviewedMaterial{}, false, errSource
	}
	return reviewedMaterial{source: source, request: request}, true, nil
}

// reviewedSourceBlob is the descriptor's source blob, verified on receipt. The
// blob names its own revision, and only the authenticated tree under that
// revision may match it: the candidate, or the earlier comparison base.
func reviewedSourceBlob(manifest *wire.Manifest, blobs sourceBlobs) ([]byte, error) {
	source, err := receivedBlob(blobs, manifest.GetReviewed().GetSource())
	if err != nil {
		return nil, errSource
	}
	var named ReviewedSource
	if json.Unmarshal(source, &named) != nil {
		return nil, errSource
	}
	derived, err := authenticReviewedSource(manifest, named.Revision)
	if err != nil {
		return nil, errSource
	}
	want, err := derived.Encode()
	if err != nil || !bytes.Equal(source, want) {
		return nil, errSource
	}
	return source, nil
}

// receivedBlob returns a blob only when its exact size and digest match.
func receivedBlob(blobs sourceBlobs, blob *wire.Blob) ([]byte, error) {
	data, ok := blobs[blob.GetSha256()]
	if !ok || int64(len(data)) != blob.GetSizeBytes() || sourceHash(data) != blob.GetSha256() {
		return nil, errSource
	}
	return data, nil
}

// installReviewed writes the verified reviewed source and private request as
// read-only files in their own directories, and creates the member directory
// of the reporter layout. Nothing reporter-facing is written here.
func (d *destination) installReviewed(material *reviewedMaterial) error {
	for _, dir := range []string{reviewerDir, requestDir} {
		if d.root.Mkdir(dir, sourceDirMode) != nil {
			return errSource
		}
		d.owned = append(d.owned, dir)
	}
	if d.root.Mkdir(filepath.Join("reports", reviewedMembers), sourceDirMode) != nil {
		return errSource
	}
	if d.write(filepath.Join(reviewerDir, reviewedSourceFile), material.source, reviewedFileMode) != nil ||
		d.write(filepath.Join(requestDir, reviewedRequestFile), material.request, reviewedFileMode) != nil {
		return errSource
	}
	return d.installReviewedTree(material.source)
}

// installReviewedTree materializes the approved tree from its verified blobs,
// so the reporter reads the reviewed bytes at /reviewed, never the candidate
// tree that holds the same relative paths at /work.
func (d *destination) installReviewedTree(source []byte) error {
	var approved ReviewedSource
	if json.Unmarshal(source, &approved) != nil {
		return errSource
	}
	tree := filepath.Join(reviewerDir, reviewedTree)
	if d.root.Mkdir(tree, sourceDirMode) != nil {
		return errSource
	}
	for _, file := range approved.Files {
		data, ok := d.blobs[file.SHA256]
		if !ok || int64(len(data)) != file.SizeBytes {
			return errSource
		}
		target := filepath.Join(tree, file.Path)
		if d.root.MkdirAll(filepath.Dir(target), sourceDirMode) != nil ||
			d.write(target, data, os.FileMode(file.Mode)) != nil {
			return errSource
		}
	}
	return nil
}

// reviewedSourceOf is the reviewed representation of the authenticated code
// tree that this build resolved. Only regular files qualify: a mode outside the
// two canonical regular modes refuses the whole reviewed source.
func reviewedSourceOf(manifest *wire.Manifest) (ReviewedSource, error) {
	return reviewedSourceAt(manifest.GetPins().GetCodeRevision().GetCommit(), manifest.GetCode())
}

// authenticReviewedSource is the reviewed tree that the manifest authenticates
// under the given revision: the candidate code tree, or the earlier comparison
// base whose files the manifest already carries. No other revision qualifies.
func authenticReviewedSource(manifest *wire.Manifest, revision string) (ReviewedSource, error) {
	if revision == manifest.GetPins().GetCodeRevision().GetCommit() {
		return reviewedSourceOf(manifest)
	}
	if cmp := manifest.GetComparison(); cmp != nil && revision == cmp.GetBase().GetCommit() {
		return reviewedSourceAt(revision, cmp.GetBaseFiles())
	}
	return ReviewedSource{}, errSource
}

// reviewedSourceAt is the reviewed representation of one tree at a revision.
func reviewedSourceAt(revision string, files []*wire.File) (ReviewedSource, error) {
	source := ReviewedSource{Revision: revision}
	for _, file := range files {
		if mode := file.GetMode(); mode != regularMode && mode != executableMode {
			return ReviewedSource{}, errSource
		}
		source.Files = append(source.Files, ReviewedFile{
			Path:      file.GetPath(),
			Mode:      file.GetMode() & permissionBits,
			SHA256:    file.GetContent().GetSha256(),
			SizeBytes: file.GetContent().GetSizeBytes(),
		})
	}
	slices.SortFunc(source.Files, func(a, b ReviewedFile) int { return strings.Compare(a.Path, b.Path) })
	if source.validate() != nil {
		return ReviewedSource{}, errSource
	}
	return source, nil
}

// reviewedGrant checks an approved binding against this grant, its fence and the
// independently derived permission. Ordinary work passes untouched. Reviewed work
// with no permission, or one for different material, is refused before any
// source object is read.
func reviewedGrant(exec Execution, access Access, fence *wire.Fence) error {
	if exec.Reviewed == nil {
		return nil
	}
	return exec.Reviewed.Authorize(exec.Grant, fence, access.Reviewed)
}

// attachReviewed sets the manifest's descriptor to the exact exchange of an
// approved binding, but only when that binding names the authenticated code
// tree this build resolved, file for file. Ordinary work carries no descriptor.
func attachReviewed(manifest *wire.Manifest, binding *ReviewedBinding) error {
	if binding == nil {
		return nil
	}
	derived, err := authenticReviewedSource(manifest, binding.Source.Revision)
	if err != nil || derived.Revision != binding.Source.Revision || !slices.Equal(derived.Files, binding.Source.Files) {
		return errSource
	}
	exchange, _, err := binding.Encoded()
	if err != nil {
		return errSource
	}
	manifest.Reviewed = exchange
	return nil
}
