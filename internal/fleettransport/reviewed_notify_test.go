package fleettransport

import (
	"context"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/fleet"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
)

// foreignSpool is a Spool wrapper the production worker never installs.
type foreignSpool struct{ Spool }

// startWrappedAttempt is startAttempt with the spool wrapped the way NewWorker
// wraps every spool, so admission sees the same outer type production does.
func startWrappedAttempt(
	ctx context.Context,
	t *testing.T,
	installed Installed,
	env Environment,
	policy Policy,
	runtime Runtime,
	wrap func(Spool) Spool,
) (*ownedAttempt, Spool, error) {
	t.Helper()
	ws := installed.Workspace
	fence := ws.Plan.Fence
	runner := ws.Plan.Manifest.GetPins().GetRunner()
	now := time.Unix(1700000000, 0)
	identity := WorkerIdentity{
		Helper: runner,
		Runner: runner,
		AsOf:   now,
		Observation: fleet.Observation{
			Machine:   fence.Machine,
			Freshness: fleet.Freshness{Authenticated: true, ObservedAt: now, ValidUntil: now.Add(time.Hour)},
		},
	}
	root := reviewedRoot(t)
	destination := NewSupervisor(WorkerConfig{
		PrivateRoot: t.TempDir(),
		State:       &launchState{},
		Authority:   launchAuthority{identity: identity, policy: policy},
		Runtime:     runtime,
	})
	raw, err := NewEgress().Open(ctx, ws, root)
	isoMust(t, err)
	t.Cleanup(func() { _ = raw.Close() })
	a := destination.attempt(ownerKey(fence))
	a.owner = Ownership{Plan: ws.Plan, Status: &wire.Status{Phase: wire.Phase_PHASE_PROVISIONING}, SpoolRoot: root}
	a.spool = wrap(raw)
	err = a.start(ctx, installed, env)
	return a, raw, err
}

// TestFleetR9_ReviewedLaunchThroughNotifyingWrapper proves that an approved
// reviewed attempt, spooled exactly as NewWorker spools it, enters StartReviewed
// once with private stdout and the outer notifying stderr, while any other
// wrapper is refused without an ordinary launch.
func TestFleetR9_ReviewedLaunchThroughNotifyingWrapper(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	ctx := t.Context()
	notifying := func(s Spool) Spool {
		return notifyingSpool{s, &notifications{changed: make(chan struct{})}}
	}

	t.Run("approved-wrapped-launch-enters-once", func(t *testing.T) {
		rc, _ := reviewedSpoolCase(ctx, t, nil)
		runtime := &reviewedRecorder{ScopeRuntime: rc.runner}
		policy := Policy{Reviewed: rc.binding, ReviewedPermission: rc.permission}
		a, raw, err := startWrappedAttempt(ctx, t, rc.installed, rc.env, policy, runtime, notifying)
		isoMust(t, err)
		if len(runtime.calls) != 1 || runtime.ordinary != 0 {
			t.Fatalf("reviewed launches %d, ordinary %d", len(runtime.calls), runtime.ordinary)
		}
		call := runtime.calls[0]
		if call.attempt.Binding != rc.binding || call.attempt.Permission != rc.permission {
			t.Fatal("reviewed launch used a binding or permission other than the authorized ones")
		}
		guard, ok := raw.(*guardedSpool)
		if !ok {
			t.Fatalf("raw spool is %T, not the guarded spool", raw)
		}
		writer, ok := call.attempt.Result.(reviewedWriter)
		if !ok || writer.spool != guard {
			t.Fatalf("reviewed result is not the guarded spool's private writer: %T", call.attempt.Result)
		}
		if call.streams.Stdout != nil {
			t.Fatal("reviewed launch received a stdout stream")
		}
		if _, notified := call.streams.Stderr.(notifyingWriter); !notified {
			t.Fatalf("reviewed stderr bypassed the outer notifying stream: %T", call.streams.Stderr)
		}
		if _, notified := call.streams.Diagnostic.(notifyingWriter); !notified {
			t.Fatalf("reviewed diagnostic bypassed the outer notifying stream: %T", call.streams.Diagnostic)
		}
		isoMust(t, a.spool.Close())
	})

	t.Run("foreign-wrapper-refused-without-launch", func(t *testing.T) {
		rc, _ := reviewedSpoolCase(ctx, t, nil)
		runtime := &reviewedRecorder{ScopeRuntime: rc.runner}
		policy := Policy{Reviewed: rc.binding, ReviewedPermission: rc.permission}
		foreign := func(s Spool) Spool { return foreignSpool{s} }
		if _, _, err := startWrappedAttempt(ctx, t, rc.installed, rc.env, policy, runtime, foreign); err == nil {
			t.Fatal("reviewed attempt launched through an unknown wrapper")
		}
		if len(runtime.calls) != 0 || runtime.ordinary != 0 {
			t.Fatalf("refused attempt reached a launch: reviewed %d, ordinary %d", len(runtime.calls), runtime.ordinary)
		}
	})

	t.Run("doubly-wrapped-refused-without-launch", func(t *testing.T) {
		rc, _ := reviewedSpoolCase(ctx, t, nil)
		runtime := &reviewedRecorder{ScopeRuntime: rc.runner}
		policy := Policy{Reviewed: rc.binding, ReviewedPermission: rc.permission}
		double := func(s Spool) Spool { return notifying(notifying(s)) }
		if _, _, err := startWrappedAttempt(ctx, t, rc.installed, rc.env, policy, runtime, double); err == nil {
			t.Fatal("reviewed attempt launched through a doubly wrapped spool")
		}
		if len(runtime.calls) != 0 || runtime.ordinary != 0 {
			t.Fatalf("refused attempt reached a launch: reviewed %d, ordinary %d", len(runtime.calls), runtime.ordinary)
		}
	})
}
