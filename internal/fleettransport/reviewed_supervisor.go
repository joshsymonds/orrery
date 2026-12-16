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
	if ordinaryAttempt(installed, policy) {
		return func(ctx context.Context, scope Scope, env Environment) error {
			return a.Runtime.Start(ctx, scope, installed, env, a.spool.Streams())
		}, nil
	}
	if err := authorizeReviewed(installed.Workspace.Plan, installed.Workspace.Policy); err != nil {
		return nil, err
	}
	launcher, ok := a.Runtime.(reviewedLauncher)
	// The worker's own notifying wrapper is the only one admitted, and only one layer deep.
	outer := a.spool
	inner := outer
	if wrapper, wrapped := inner.(notifyingSpool); wrapped {
		inner = wrapper.Spool
	}
	spool, guarded := inner.(*guardedSpool)
	if !ok || !guarded || spool.reviewed == nil {
		return nil, ErrReviewed
	}
	binding, err := admittedBinding(installed.Workspace, policy)
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context, scope Scope, env Environment) error {
		// Progress and diagnostics keep the outer notifying streams; stdout stays private to the guarded sink.
		streams := outer.Streams()
		streams.Stdout = nil
		return launcher.StartReviewed(ctx, scope, installed, env, streams, reviewedAttempt{
			Binding:    binding,
			Permission: policy.ReviewedPermission,
			Result:     reviewedWriter{spool},
		})
	}, nil
}

// ordinaryAttempt reports whether ordinary Runtime.Start may run. Any reviewed
// trace refuses it: the manifest's reviewed descriptor, the installed workspace's
// binding, permission or verified install, the installed reviewed layout and
// reviewer paths, or any reviewed binding, permission or verified grant of the
// fresh policy. A dropped or empty policy never makes reviewed work ordinary.
func ordinaryAttempt(installed Installed, policy Policy) bool {
	ws := installed.Workspace
	return ws.Plan.Manifest.GetReviewed() == nil &&
		ws.Reviewed == nil && ws.Policy.Reviewed == nil && ws.Policy.ReviewedPermission == nil &&
		ws.Policy.reviewedInstall == nil &&
		installed.Reviewed == nil && installed.ReviewerRoot == "" && installed.RequestFile == "" &&
		policy.Reviewed == nil && policy.ReviewedPermission == nil && policy.reviewedInstall == nil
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
