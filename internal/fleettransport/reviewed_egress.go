package fleettransport

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"google.golang.org/protobuf/proto"
)

// reviewedState is the reviewed attempt's private state under one spool. The
// sink is open only until the result is sealed. Redactions are the policy's
// secrets and apply to every returned output, reopen included.
type reviewedState struct {
	binding    *ReviewedBinding
	dir        string
	sink       *reviewedSink
	redactions [][]byte
}

// authorizeReviewed admits a reviewed attempt only when the plan's descriptor,
// the approved binding and the independent permission all agree. Ordinary work
// must carry none of them, so a descriptor without a binding is refused too.
func authorizeReviewed(plan Plan, policy Policy) error {
	manifest := plan.Manifest
	if policy.Reviewed == nil {
		if manifest.GetReviewed() != nil || policy.ReviewedPermission != nil {
			return ErrReviewedPermission
		}
		return nil
	}
	binding, permission := policy.Reviewed, policy.ReviewedPermission
	if permission == nil || !permission.Matches(binding) {
		return ErrReviewedPermission
	}
	exchange, _, err := binding.Encoded()
	if err != nil {
		return err
	}
	if !proto.Equal(manifest.GetReviewed(), exchange) {
		return ErrReviewed
	}
	if plan.Fence.GetRequestId() != binding.Request.RequestID ||
		plan.Fence.GetAttemptId() != binding.Request.AttemptID {
		return ErrReviewedSubstitution
	}
	return attestReviewed(manifest, permission)
}

// openReviewedSpool attaches the reviewed state to a spool whose receipt store
// is already open. A sealed attempt is reopened and verified without a launch.
// An unsealed result is only ever created fresh, never reused.
func openReviewedSpool(set *returnSet, root string, workspace Workspace) (*reviewedState, error) {
	id, err := messageDigest(workspace.Plan.Fence)
	if err != nil {
		return nil, errReturn
	}
	state := &reviewedState{
		binding:    workspace.Policy.Reviewed,
		dir:        filepath.Join(root, id),
		redactions: workspace.Policy.Redactions,
	}
	_, statErr := os.Lstat(filepath.Join(state.dir, reviewedSealFile))
	switch {
	case statErr == nil:
		return state, verifySealedReviewed(set, state)
	case !errors.Is(statErr, fs.ErrNotExist):
		return nil, errReturn
	}
	state.sink, err = openReviewedSink(state.dir, set.Manifest.Outputs.GetMaxBytes())
	if err != nil {
		return nil, err
	}
	return state, nil
}

// verifySealedReviewed proves that the receipt returns exactly the sealed
// outputs and that no returned byte is a secret or is redacted by policy. It
// reads only the spool's own blobs; the reporter's workspace is not needed.
func verifySealedReviewed(set *returnSet, state *reviewedState) error {
	seal, err := readReviewedSeal(state.dir)
	if err != nil || set.receipt == nil {
		return errReturn
	}
	returned := make(map[string]bool, len(set.receipt.Artifacts))
	for _, artifact := range set.receipt.Artifacts {
		name, ref := artifact.GetOutput().GetPath(), artifact.GetEvidence()
		if seal.Outputs[name] != (sealDigest{Size: ref.GetSizeBytes(), SHA256: ref.GetSha256()}) {
			return errReturn
		}
		data, verifyErr := set.verified(ref, set.receipt)
		if verifyErr != nil || set.clean(string(data)) != string(data) || containsAny(data, state.redactions) {
			return errReturn
		}
		returned[name] = true
	}
	for name := range seal.Outputs {
		if !returned[name] && set.paths[name].GetDelivery() == returnFiles {
			return errReturn
		}
	}
	return nil
}

// reviewedFiles returns the approved outputs of a reviewed attempt, sealed in
// its private sink. A seal left by an interrupted Finish is reopened, never
// sealed again with different outputs.
func (s *guardedSpool) reviewedFiles(installed Installed) (map[string][]byte, error) {
	state := s.reviewed
	if _, err := os.Lstat(filepath.Join(state.dir, reviewedSealFile)); err == nil {
		return reopenReviewed(installed, state.binding, state.dir, state.redactions)
	}
	if state.sink == nil {
		return nil, errReturn
	}
	return finishReviewed(installed, state.binding, state.sink, state.redactions)
}

// reviewedWriter is the only route for reporter stdout in a reviewed attempt.
// It writes the private sink and never the public stdout channel.
type reviewedWriter struct{ spool *guardedSpool }

func (w reviewedWriter) Write(data []byte) (int, error) {
	s := w.spool
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.failed || s.receipt != nil || s.reviewed.sink == nil {
		return 0, errReturn
	}
	n, err := s.reviewed.sink.Write(data)
	if err != nil {
		s.failed = true
	}
	return n, err
}
