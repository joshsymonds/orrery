package fleettransport

import (
	"bytes"
	"path/filepath"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
)

// Installed locations for reviewed work, relative to the workspace root. The
// reviewer root and the request are separate from the candidate tree and the
// reporter root, and only the reports directory holds reporter output.
const (
	reviewerDir         = "reviewer"
	requestDir          = "request"
	reviewedSourceFile  = "source.json"
	reviewedRequestFile = "request.pb"
	reviewedResult      = "result.json"
	reviewedMembers     = "members"
)

// reviewedMaterial is the verified reviewed content the destination installs.
type reviewedMaterial struct {
	source  []byte
	request []byte
}

// verifyReviewed checks, on receipt and for each use separately, the blobs the
// descriptor names. The descriptor must attest to the independent permission;
// the source must be the canonical encoding of the tree the manifest declares;
// the request must be the canonical encoding of a FleetRequest for this fence.
// Ordinary work returns nil.
func verifyReviewed(ws Workspace, blobs sourceBlobs) (*reviewedMaterial, error) {
	manifest := ws.Plan.Manifest
	if attestReviewed(manifest, ws.Reviewed) != nil {
		return nil, errSource
	}
	descriptor := manifest.GetReviewed()
	if descriptor == nil {
		return nil, nil
	}
	// The destination knows its own tool policy; proof and deployment are
	// checked by the Authority that derived the permission, not here.
	tool := ws.Policy.Tool
	if ws.Reviewed.Tool != (ReviewedTool{Entry: tool.Entry, LockSHA256: tool.LockSHA256, ClosureSHA256: tool.ClosureSHA256}) {
		return nil, errSource
	}
	derived, err := reviewedSourceOf(manifest)
	if err != nil {
		return nil, errSource
	}
	want, err := derived.Encode()
	if err != nil {
		return nil, errSource
	}
	source, err := receivedBlob(blobs, descriptor.GetSource())
	if err != nil || !bytes.Equal(source, want) {
		return nil, errSource
	}
	request, err := receivedBlob(blobs, descriptor.GetRequest())
	if err != nil {
		return nil, errSource
	}
	var message fleetv1.FleetRequest
	if proto.Unmarshal(request, &message) != nil || message.GetRequestId() != ws.Plan.Fence.GetRequestId() ||
		message.GetRequestId() == "" {
		return nil, errSource
	}
	if canonical, marshalErr := (proto.MarshalOptions{Deterministic: true}).Marshal(&message); marshalErr != nil ||
		!bytes.Equal(canonical, request) {
		return nil, errSource
	}
	return &reviewedMaterial{source: source, request: request}, nil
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
	if d.write(filepath.Join(reviewerDir, reviewedSourceFile), material.source, 0o400) != nil ||
		d.write(filepath.Join(requestDir, reviewedRequestFile), material.request, 0o400) != nil {
		return errSource
	}
	return nil
}

// reviewedSourceOf is the reviewed representation of the authenticated code
// tree that this build resolved. Only regular files qualify: a mode outside the
// two canonical regular modes refuses the whole reviewed source.
func reviewedSourceOf(manifest *wire.Manifest) (ReviewedSource, error) {
	source := ReviewedSource{Revision: manifest.GetPins().GetCodeRevision().GetCommit()}
	for _, file := range manifest.GetCode() {
		if mode := file.GetMode(); mode != regularMode && mode != executableMode {
			return ReviewedSource{}, errSource
		}
		source.Files = append(source.Files, ReviewedFile{
			Path:      file.GetPath(),
			Mode:      file.GetMode() & 0o777,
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
	derived, err := reviewedSourceOf(manifest)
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
