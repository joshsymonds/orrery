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
	// The transfer commits to source, request and output bounds only. The fresh
	// permission's other facts and its revision must equal the approval this
	// attempt launched under, as retained at provision. The digest is a comparison
	// only: it authorizes nothing, and the checks below still apply.
	saved, err := readInstalled(ws)
	if err != nil {
		return Workspace{}, err
	}
	fresh, err := evidenceDigest(*policy.ReviewedPermission, policy.reviewedInstall.revision)
	if err != nil || saved.ReviewedDigest == "" || fresh != saved.ReviewedDigest {
		return Workspace{}, ErrReviewedPermission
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
	source, sourceErr := root.ReadFile(filepath.Join(reviewerDir, reviewedSourceFile))
	request, requestErr := root.ReadFile(filepath.Join(requestDir, reviewedRequestFile))
	if root.Close() != nil {
		return false
	}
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

// evidenceDigest is the comparison digest of one permission and approved
// revision, the reviewedEvidence digest the owner's reply already commits to. It
// is retained only to recognize a different approval after restart, and it
// authorizes nothing by itself.
func evidenceDigest(permission ReviewedPermission, revision string) (string, error) {
	evidence, err := newReviewedEvidence(permission, revision)
	if err != nil {
		return "", err
	}
	return evidence.Digest, nil
}

// installedEvidenceDigest is the digest provision retains with the installed
// checkpoint. Only a reviewed install carrying its verified input and independent
// permission retains one; ordinary and preloaded-only installs retain none.
func installedEvidenceDigest(installed Installed) (string, error) {
	in := installed.Workspace.Policy.reviewedInstall
	if installed.Workspace.Plan.Manifest.GetReviewed() == nil || installed.Workspace.Reviewed == nil || in == nil {
		return "", nil
	}
	return evidenceDigest(*installed.Workspace.Reviewed, in.revision)
}
