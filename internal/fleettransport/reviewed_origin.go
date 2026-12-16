package fleettransport

import "context"

// ReviewedSource derives the reviewed file list of one authenticated Git tree
// before any permission or manifest exists. The revision must be exactly the
// pinned candidate code revision or the earlier comparison base of this
// execution, and the grant, route and pins are checked before any source object
// is read. The list is the pre-edit snapshot, with every object approved one by
// one. It is private selection evidence for the Authority only: it grants no
// permission, launches nothing and never takes edits, portable inputs or files
// supplied by the caller.
func (b SourceBuilder[B]) ReviewedSource(
	ctx context.Context,
	exec Execution,
	access Access,
	revision string,
) (ReviewedSource, error) {
	if !b.revalidated(ctx, exec, access) || exec.Route != access.Candidate.Route {
		return ReviewedSource{}, errSource
	}
	req, base := exec.Grant.Request, exec.Source.BaseCommit
	if revision != req.GetPins().GetCodeRevision().GetCommit() && (base == "" || revision != base) {
		return ReviewedSource{}, errSource
	}
	fence, err := sourceFence(exec.Grant, access.Candidate)
	if err != nil {
		return ReviewedSource{}, err
	}
	if checkErr := reviewedGrant(exec, access, fence); checkErr != nil {
		return ReviewedSource{}, checkErr
	}
	snap, err := b.resolve(ctx, exec, access)
	if err != nil {
		return ReviewedSource{}, err
	}
	manifest, err := sourceManifest(exec, access)
	if err != nil {
		return ReviewedSource{}, err
	}
	// The snapshot fills only the authenticated file lists; its bytes are discarded.
	if checkErr := make(sourceBlobs).snapshot(manifest, snap, base); checkErr != nil {
		return ReviewedSource{}, checkErr
	}
	return authenticReviewedSource(manifest, revision)
}
