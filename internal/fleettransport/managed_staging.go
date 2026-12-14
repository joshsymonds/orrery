package fleettransport

import (
	"context"

	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
)

const lockedEntry = "devenv"

// Preparation is an input-only intent. It has no runnable tool or upload
// handles. Only the creating writer can promote its revision to a launch.
func (x *exchange) prepareTools(ctx context.Context, access Access) (Access, error) {
	if x.cfg.Stage == nil || !validSHA256(access.Policy.BuildInput) {
		return Access{}, errWorkAuthority
	}
	plan, planErr := PreparationPlan(x.Grant, access.Policy.BuildInput)
	if planErr != nil {
		return Access{}, planErr
	}
	x.Plan = plan
	x.Report = Report{Fence: x.Plan.Fence, Residue: true, EffectUncertain: true}
	if err := x.create(ctx, access); err != nil {
		return Access{}, err
	}
	// Production has drained and published a protected receipt. The owner
	// retains its marker until the final bootstrap has acquired custody.
	now, err := x.cfg.Authority.Current(ctx, x.Grant, x.Route)
	if err != nil || now.Policy.Cold || !validSHA256(now.Policy.Tool.ClosureSHA256) ||
		now.Policy.BuildInput != access.Policy.BuildInput || !sameEndpoint(access.Endpoint, now.Endpoint) ||
		!x.currentRevision(ctx) || !sameOwner(access.Endpoint.Worker, now.Endpoint.Worker) {
		return Access{}, errUnresolvedEffect
	}
	return now, nil
}

// PreparationPlan is reproducible from independent occurrence and journal
// reads at both ends. A nil Tool makes the manifest non-executable.
func PreparationPlan(grant Grant, input string) (Plan, error) {
	if !validSHA256(input) || !linkedSourceGrant(grant) || grant.Request == nil {
		return Plan{}, errWorkAuthority
	}
	req := grant.Request
	manifest := &wire.Manifest{
		Pins:                req.Pins,
		Origin:              req.Origin,
		OriginOnly:          req.OriginOnly,
		Argv:                req.Argv,
		InstalledTreeSha256: input,
	}
	digest, err := ManifestSHA256(manifest)
	if err != nil {
		return Plan{}, errWorkAuthority
	}
	return Plan{Manifest: manifest, Fence: controllerFence(grant, digest)}, nil
}

func promotesBuild(prev, next Intent) bool {
	return prev.stageable() && next.stageable() && prev.Plan.Manifest.Tool == nil &&
		validSHA256(prev.Plan.Manifest.InstalledTreeSha256) &&
		validSHA256(next.Plan.Manifest.Tool.GetClosureSha256()) &&
		prev.Route == next.Route && sameGrant(prev.Grant, next.Grant)
}

func (x *exchange) create(ctx context.Context, expected Access) error {
	if x.cfg.Stage == nil {
		if expected.Policy.Tool.Entry == lockedEntry {
			return errWorkAuthority
		}
		return x.save(ctx)
	}
	if !x.stageable() {
		return errWorkAuthority
	}
	if err := x.save(ctx); err != nil {
		return err
	}
	return stageSaved(
		ctx,
		x.cfg.State,
		x.cfg.Authority,
		x.Intent,
		x.rev,
		func(ctx context.Context, in Intent, access Access) error {
			if !sameEndpoint(expected.Endpoint, access.Endpoint) || !x.stageCurrent(ctx, expected) ||
				x.cfg.Bootstrap.Ensure(ctx, in.Plan.Fence, access.Endpoint) != nil || !x.stageCurrent(ctx, expected) {
				return errUnresolvedEffect
			}
			if err := x.cfg.Stage(ctx, in, access); err != nil || !x.currentRevision(ctx) || ctx.Err() != nil ||
				!expected.Policy.Cold && !x.stageCurrent(ctx, expected) {
				return errUnresolvedEffect
			}
			return nil
		},
	)
}

func (x *exchange) stageCurrent(ctx context.Context, expected Access) bool {
	if ctx.Err() != nil || !x.currentRevision(ctx) ||
		x.completion != nil && x.completion.CheckWork(ctx, x.Plan.Fence) != nil {
		return false
	}
	check := *x
	if expected.Policy.Cold {
		check.Plan = Plan{}
	}
	now, err := check.authorize(ctx)
	return err == nil && sameEndpoint(expected.Endpoint, now.Endpoint) &&
		sameOwner(expected.Endpoint.Worker, now.Endpoint.Worker) &&
		now.Policy.Cold == expected.Policy.Cold &&
		now.Policy.BuildInput == expected.Policy.BuildInput &&
		boundWorker(now, x.Grant, x.Route, x.Plan.Fence) &&
		configured(now) &&
		freshRoute(now, x.cfg.Clock.Now()) &&
		x.currentRevision(ctx)
}
