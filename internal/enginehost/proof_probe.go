package enginehost

import (
	"context"
	"time"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

type probeReason struct{}

func probeFor(ctx context.Context, reason string) context.Context {
	return context.WithValue(ctx, probeReason{}, reason)
}

// Count the physical probe once, including setup and cleanup. The request
// manifest can be a template or the ledger's previous full measurement.
// Never log argv, paths, claim text, environment values or raw errors.
func (x projectExchange) traceProbe(
	ctx context.Context, start time.Time, result **v1.ProofRecord_Manifest, failure *error,
) {
	reason, _ := ctx.Value(probeReason{}).(string)
	if reason == "" {
		reason = "resolve"
	}
	actual := (*result).GetDigest()
	x.project.Logger.InfoContext(ctx, "proof discovery",
		"reason", reason, "stage", x.project.Stage.Stage, "phase", x.req.Phase,
		"recipe", x.recipe.ID, "candidate", x.req.Candidate, "requested", x.req.Manifest.Digest,
		"actual", actual, "match", actual != "" && x.req.Manifest.Digest == actual,
		"failed", *failure != nil, "elapsed", time.Since(start))
}
