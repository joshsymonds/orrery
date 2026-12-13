package fleet

import (
	"context"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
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
	Code       *fleetv1.FleetRevision
	Files      []SnapshotObject // regular blobs only; before explicit edits
	Comparison *SnapshotComparison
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
