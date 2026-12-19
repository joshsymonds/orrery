package witness

import (
	"context"
	"encoding/json"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

// Joint rules on one joint request at a pinned snapshot exactly as Verify rules on a joint prompt, for a caller whose
// prompt carries several requests, such as the integrated release review. It reads through call, the step session's
// own proof_get, and returns the applicability ruling and both verdicts as one structured judgment. It refuses a
// request that is not an applicability request of one Change, or that names no snapshot or expectation.
func Joint(
	ctx context.Context, call Call, snapshot string, req *v1.ProofRecord, expectation string,
) (json.RawMessage, error) {
	if snapshot == "" || expectation == "" || req.GetRequest().GetApplicability() == nil ||
		req.GetScope().GetChange() == "" {
		return nil, ErrUnsupported
	}
	v := &verifier{call: call, change: req.GetScope().GetChange(), snapshot: snapshot}
	return v.joint(ctx, req, expectation)
}
