package fleettransport

import (
	"context"

	"google.golang.org/protobuf/proto"
)

// reviewedLauncher is the one launch a reviewed attempt may take. Ordinary
// Runtime has no reviewed launch, so a runtime without this refuses reviewed work.
type reviewedLauncher interface {
	StartReviewed(context.Context, Scope, Installed, Environment, Streams, reviewedAttempt) error
}

// launchFunc performs the single launch that admission selected for a scope.
type launchFunc func(context.Context, Scope, Environment) error

// admitLaunch decides, before any scope is reserved, which launch the authorized
// policy may take. Ordinary work keeps Runtime.Start. Reviewed work must be the
// installed reviewed attempt, authorized under the same binding and permission,
// spooled privately, and run by a runtime with the reviewed launch. Anything
// else is refused; ordinary launch is never a fallback for reviewed work.
func (a *ownedAttempt) admitLaunch(installed Installed, policy Policy) (launchFunc, error) {
	if installed.Workspace.Policy.Reviewed == nil && policy.Reviewed == nil && policy.ReviewedPermission == nil {
		return func(ctx context.Context, scope Scope, env Environment) error {
			return a.Runtime.Start(ctx, scope, installed, env, a.spool.Streams())
		}, nil
	}
	if err := authorizeReviewed(installed.Workspace.Plan, installed.Workspace.Policy); err != nil {
		return nil, err
	}
	launcher, ok := a.Runtime.(reviewedLauncher)
	wrapped := a.spool
	guarded, isGuarded := guardedSpoolOf(wrapped)
	if !ok || !isGuarded || guarded.reviewed == nil || !sameReviewed(policy, installed.Workspace) {
		return nil, ErrReviewed
	}
	return func(ctx context.Context, scope Scope, env Environment) error {
		// Reporter stdout reaches only the private sink. Diagnostics keep the
		// destination's progress notifications over the guarded stderr.
		streams := wrapped.Streams()
		streams.Stdout = nil
		return launcher.StartReviewed(ctx, scope, installed, env, streams, reviewedAttempt{
			Binding:    policy.Reviewed,
			Permission: policy.ReviewedPermission,
			Result:     reviewedWriter{guarded},
		})
	}, nil
}

// guardedSpoolOf finds the guarded spool under the destination's notifying
// wrapper, which only signals progress on its streams and forwards everything
// else. Reviewed state lives on the guarded spool itself.
func guardedSpoolOf(spool Spool) (*guardedSpool, bool) {
	if wrapped, ok := spool.(notifyingSpool); ok {
		spool = wrapped.Spool
	}
	guarded, ok := spool.(*guardedSpool)
	return guarded, ok
}

// sameReviewed requires the authority's current reviewed policy to name the
// same binding the attempt was installed and spooled under, with a permission
// that matches it.
func sameReviewed(authorized Policy, ws Workspace) bool {
	installed := ws.Policy.Reviewed
	if authorized.Reviewed == nil || authorized.ReviewedPermission == nil || installed == nil {
		return false
	}
	current, _, errCurrent := authorized.Reviewed.Encoded()
	recorded, _, errRecorded := installed.Encoded()
	return errCurrent == nil && errRecorded == nil && proto.Equal(current, recorded) &&
		authorized.ReviewedPermission.Matches(authorized.Reviewed)
}
