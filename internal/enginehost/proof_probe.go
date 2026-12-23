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
func (x *projectExchange) traceProbe(
	ctx context.Context, start time.Time, requested string, result **v1.ProofRecord_Manifest, failure *error,
) {
	reason, ok := ctx.Value(probeReason{}).(string)
	if !ok || reason == "" {
		reason = "resolve"
	}
	actual := (*result).GetDigest()
	x.project.Logger.InfoContext(ctx, "proof discovery",
		"reason", reason, "stage", x.project.Stage.Stage, "phase", x.req.Phase,
		"recipe", x.recipe.ID, "candidate", x.req.Candidate, "requested", requested,
		"actual", actual, "match", actual != "" && requested == actual,
		"failed", *failure != nil, "elapsed", time.Since(start))
}
