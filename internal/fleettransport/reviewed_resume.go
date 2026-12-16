package fleettransport

import (
	"bytes"
	"context"
	"os"
	"path/filepath"

	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
)

// restartRebuilds reports whether a restarted reviewed attempt must rebuild its
// approved binding before the guarded spool reopens. The fresh authority must
// carry the verified install input and the independent permission for a reviewed
// descriptor, and no preloaded binding. Every other shape keeps its path.
func restartRebuilds(manifest *wire.Manifest, policy Policy) bool {
	return manifest.GetReviewed() != nil && policy.Reviewed == nil &&
		policy.ReviewedPermission != nil && policy.reviewedInstall != nil
}

// restartWorkspace is the workspace a restarted attempt reopens its spool and
// drives with. Only the restart shape of restartRebuilds is rebuilt. The
// binding is reconstructed from the attempt's retained upload blobs, verified
// on use exactly as install verifies them, and then checked against the fresh
// permission and released mapping by withInstalledBinding. Nothing is launched,
// persisted or preloaded here. Missing or substituted material refuses the
// restart and leaves the attempt's custody in place.
func (a *ownedAttempt) restartWorkspace(ctx context.Context, policy Policy) (Workspace, error) {
	ws := a.workspace(policy)
	if !restartRebuilds(ws.Plan.Manifest, policy) {
		return ws, nil
	}
	uploads, err := uploadsFor(a.owner)
	if err != nil || uploads.verify(ctx) != nil {
		return Workspace{}, errResidue
	}
	blobs, err := receiveSource(ctx, ws.Plan.Manifest, uploads)
	if err != nil {
		return Workspace{}, err
	}
	material, present, err := verifyReviewedMaterial(ws, blobs)
	if err != nil || !present {
		return Workspace{}, errSource
	}
	if !reviewedLayoutHolds(ws.Root, material) {
		return Workspace{}, errResidue
	}
	return withInstalledBinding(ws, material)
}

// reviewedLayoutHolds reports whether the installed reviewed source and request
// still hold exactly the verified bytes. A missing or different file refuses the
// restart rather than being read as trusted workspace content.
func reviewedLayoutHolds(base string, material reviewedMaterial) bool {
	root, err := os.OpenRoot(base)
	if err != nil {
		return false
	}
	defer func() { _ = root.Close() }()
	source, sourceErr := root.ReadFile(filepath.Join(reviewerDir, reviewedSourceFile))
	request, requestErr := root.ReadFile(filepath.Join(requestDir, reviewedRequestFile))
	return sourceErr == nil && requestErr == nil &&
		bytes.Equal(source, material.source) && bytes.Equal(request, material.request)
}

// restoredInstall is the installed record a restarted attempt waits and finishes
// with, rebuilt from its saved local bindings. A reviewed attempt also restores
// the exact reviewed layout that install recorded under the same root.
func restoredInstall(ws Workspace, saved localBindings) Installed {
	installed := Installed{
		Workspace:  ws,
		Tree:       saved.Tree,
		Home:       saved.Home,
		Temp:       saved.Temp,
		Reports:    saved.Reports,
		TreeSHA256: saved.TreeSHA256,
	}
	if ws.Plan.Manifest.GetReviewed() != nil {
		installed.ReviewerRoot = filepath.Join(ws.Root, reviewerDir)
		installed.RequestFile = filepath.Join(ws.Root, requestDir, reviewedRequestFile)
		installed.Reviewed = &ReviewedLayout{Root: installed.Reports, Result: reviewedResult, Members: reviewedMembers}
	}
	return installed
}
