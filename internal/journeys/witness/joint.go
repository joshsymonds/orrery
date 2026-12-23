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

// Command answers a joint request that carries a Task command's own report. It rules on applicability from the
// session's own reads and takes both verdicts from ruling, the command review's return. Without coverage it records no
// verdict. It refuses a joint request without a report, which Verify judges whole.
func Command(ctx context.Context, call Call, prompt string, ruling json.RawMessage) (json.RawMessage, error) {
	q, err := parseRequest(prompt)
	if err != nil {
		return nil, err
	}
	if q.expectation == "" || q.evidence == noEvidence {
		return nil, ErrUnsupported
	}
	var answer map[string]any
	if err = json.Unmarshal(ruling, &answer); err != nil {
		return nil, ErrUnsupported
	}
	v := &verifier{call: call, change: q.req.GetScope().GetChange(), snapshot: q.snapshot}
	a, err := v.applicability(ctx, q.req)
	if err != nil {
		return nil, err
	}
	answer["reviewUncertainties"] = answer["uncertainties"]
	delete(answer, "uncertainties")
	answer["action"], answer["basis"], answer["reason"] = a.Action, a.Basis, a.Reason
	if a.Action != succeeded {
		answer["execution"], answer["assertion"] = missing, missing
		answer["executionReason"], answer["assertionReason"] = "", ""
		answer["reviewUncertainties"] = []string{}
	}
	return encode("command ruling", answer)
}
