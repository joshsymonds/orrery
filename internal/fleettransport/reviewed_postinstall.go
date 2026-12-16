package fleettransport

// admittedBinding is the approved binding a reviewed launch may carry. A
// preloaded policy binding must be exactly the installed one. Without a
// preloaded binding, the binding the installer rebuilt is reauthorized against
// the fresh policy alone, and nothing else admits it.
func admittedBinding(ws Workspace, policy Policy) (*ReviewedBinding, error) {
	if policy.Reviewed != nil {
		if !sameReviewed(policy, ws) {
			return nil, ErrReviewed
		}
		return policy.Reviewed, nil
	}
	return reauthorizeInstalled(ws, policy)
}

// reauthorizeInstalled reproduces the installed binding from the fresh policy's
// verified grant and approved revision, the attempt's fence and manifest
// descriptor, the independent permission and the released output mapping. The
// reproduced binding must equal the installed one on every field. Its source and
// recipe are the installed binding's own, which the manifest descriptor
// authenticates: rebuilding recomputes the exact descriptor and refuses any other.
func reauthorizeInstalled(ws Workspace, policy Policy) (*ReviewedBinding, error) {
	installed, in, permission := ws.Policy.Reviewed, policy.reviewedInstall, policy.ReviewedPermission
	if installed == nil || in == nil || permission == nil || ws.Reviewed == nil || *ws.Reviewed != *permission {
		return nil, ErrReviewed
	}
	source, err := installed.Source.Encode()
	if err != nil {
		return nil, ErrReviewed
	}
	fresh := Workspace{
		Plan:     ws.Plan,
		Root:     ws.Root,
		Policy:   Policy{ReviewedOutputs: policy.ReviewedOutputs},
		Reviewed: permission,
	}
	rebuilt, err := rebuildReviewedBinding(
		fresh, reviewedMaterial{source: source, request: installed.Request.Recipe}, in.grant, in.revision,
	)
	if err != nil {
		return nil, err
	}
	if !reviewedBindingEqual(installed, rebuilt) {
		return nil, ErrReviewed
	}
	return rebuilt, nil
}
