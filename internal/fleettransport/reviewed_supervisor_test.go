package fleettransport

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
)

// launchAuthority answers the worker's identity and the authority's current policy.
type launchAuthority struct {
	identity WorkerIdentity
	policy   Policy
}

func (a launchAuthority) Identify(context.Context) (WorkerIdentity, error) { return a.identity, nil }

func (a launchAuthority) Authorize(context.Context, *wire.Frame) (Policy, error) {
	return a.policy, nil
}

// launchState is the one durable record the supervisor writes before a launch.
type launchState struct {
	revision uint64
	owner    Ownership
}

func (s *launchState) Load(context.Context, Key) (Ownership, uint64, error) {
	return s.owner, s.revision, nil
}

func (s *launchState) Save(_ context.Context, _ Key, expected uint64, next Ownership) (uint64, error) {
	if expected != s.revision {
		return 0, errResidue
	}
	s.revision++
	s.owner = next
	return s.revision, nil
}

func (s *launchState) List(context.Context) ([]Key, error) { return nil, nil }

// launchFake starts nothing. It records the ordinary launch streams so a test
// can prove exactly which launch the supervisor asked for.
type launchFake struct {
	streams []Streams
}

func (f *launchFake) Reserve(_ context.Context, fence *wire.Fence) (Scope, error) {
	return Scope{ID: "fake-scope", Incarnation: "one", Fence: fence}, nil
}

func (f *launchFake) Start(_ context.Context, _ Scope, _ Installed, _ Environment, streams Streams) error {
	f.streams = append(f.streams, streams)
	return nil
}

func (f *launchFake) Inspect(_ context.Context, scope Scope) (Observation, error) {
	return Observation{State: ScopeNotStarted, Empty: true, Scope: scope}, nil
}

func (f *launchFake) Wait(_ context.Context, scope Scope) (Observation, error) {
	return Observation{State: ScopeExited, Empty: true, Scope: scope}, nil
}

func (f *launchFake) Stop(context.Context, Scope) error { return nil }

// reviewedCall is one reviewed launch the supervisor requested, as received.
type reviewedCall struct {
	streams Streams
	attempt reviewedAttempt
}

// reviewedRecorder runs reviewed launches through the real ScopeRuntime and
// records each request. Its ordinary Start refuses without launching anything.
type reviewedRecorder struct {
	*ScopeRuntime
	calls    []reviewedCall
	ordinary int
}

func (r *reviewedRecorder) StartReviewed(
	ctx context.Context,
	scope Scope,
	installed Installed,
	env Environment,
	streams Streams,
	attempt reviewedAttempt,
) error {
	r.calls = append(r.calls, reviewedCall{streams: streams, attempt: attempt})
	return r.ScopeRuntime.StartReviewed(ctx, scope, installed, env, streams, attempt)
}

func (r *reviewedRecorder) Start(context.Context, Scope, Installed, Environment, Streams) error {
	r.ordinary++
	return errors.New("ordinary launch refused in reviewed test")
}

// startAttempt drives the production ownedAttempt.start for one installed attempt
// over a real reviewed or ordinary spool, with the given authority policy.
func startAttempt(
	ctx context.Context,
	t *testing.T,
	installed Installed,
	env Environment,
	policy Policy,
	runtime Runtime,
) (*ownedAttempt, error) {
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
	spool, err := NewEgress().Open(ctx, ws, root)
	isoMust(t, err)
	t.Cleanup(func() { _ = spool.Close() })
	a := destination.attempt(ownerKey(fence))
	a.owner = Ownership{Plan: ws.Plan, Status: &wire.Status{Phase: wire.Phase_PHASE_PROVISIONING}, SpoolRoot: root}
	a.spool = spool
	err = a.start(ctx, installed, env)
	return a, err
}

// TestFleetR9_ReviewedLaunch proves that the production start hands an installed
// reviewed attempt to the real reviewed launch with exactly its approved binding,
// permission and private result, and that every other shape is refused or stays
// on the ordinary launch unchanged.
func TestFleetR9_ReviewedLaunch(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	ctx := t.Context()

	t.Run("validated-reviewed-attempt-launches-exact-call", func(t *testing.T) {
		rc, _ := reviewedSpoolCase(ctx, t, nil)
		runtime := &reviewedRecorder{ScopeRuntime: rc.runner}
		policy := Policy{Reviewed: rc.binding, ReviewedPermission: rc.permission}
		a, err := startAttempt(ctx, t, rc.installed, rc.env, policy, runtime)
		isoMust(t, err)
		if len(runtime.calls) != 1 || runtime.ordinary != 0 {
			t.Fatalf("reviewed launches %d, ordinary %d", len(runtime.calls), runtime.ordinary)
		}
		call := runtime.calls[0]
		if call.attempt.Binding != rc.binding || call.attempt.Permission != rc.permission {
			t.Fatal("reviewed launch used a binding or permission other than the authorized ones")
		}
		writer, ok := call.attempt.Result.(reviewedWriter)
		spool, spoolOK := a.spool.(*guardedSpool)
		if !ok || !spoolOK || writer.spool != spool {
			t.Fatalf("reviewed result is not the spool's private writer: %T", call.attempt.Result)
		}
		spoolStreams := a.spool.Streams()
		if call.streams.Stdout != nil || call.streams.Stderr != spoolStreams.Stderr ||
			call.streams.Diagnostic != spoolStreams.Diagnostic {
			t.Fatal("reviewed launch streams are not nil stdout with the guarded stderr")
		}

		// The reporter's private result is finished, collected and cleaned up
		// through the same real spool the launch wrote to.
		obs, err := rc.runner.Wait(ctx, a.owner.Scope)
		isoMust(t, err)
		if obs.State != ScopeExited || obs.Result.GetExitStatus() != 0 {
			t.Fatalf("reviewed exit: %v", obs)
		}
		receipt, err := a.spool.Finish(ctx, rc.installed, obs)
		isoMust(t, err)
		if receipt.Stdout.GetSizeBytes() != 0 || len(receipt.Artifacts) != 3 {
			t.Fatalf("receipt: %v", receipt)
		}
		for _, artifact := range receipt.Artifacts {
			data := reviewedCollect(ctx, t, a.spool, a.owner.Scope, receipt, artifact.Evidence.Sha256)
			want := map[string]string{
				"out/result.json": isoRecipeAt, "out/member.txt": "member-bytes", "out/probe.txt": "reviewed",
			}[artifact.Output.GetPath()]
			if string(data) != want {
				t.Fatalf("collected %s: %q", artifact.Output.GetPath(), data)
			}
		}
		isoMust(t, a.spool.Close())
		id, err := messageDigest(a.owner.Plan.Fence)
		isoMust(t, err)
		cleanup, err := outputRoot(filepath.Join(a.owner.SpoolRoot, id), false)
		isoMust(t, err)
		if err = cleanup.discard(); err != nil {
			t.Fatalf("finished reviewed spool not cleaned: %v", err)
		}
		if entries := entryCount(t, filepath.Join(a.owner.SpoolRoot, id)); entries != 0 {
			t.Fatalf("%d entries survived cleanup", entries)
		}
	})

	t.Run("refused-before-any-launch", func(t *testing.T) {
		mutations := map[string]func(*testing.T, *Installed, *Policy){
			"authority-withdraws-reviewed": func(_ *testing.T, _ *Installed, p *Policy) {
				*p = Policy{}
			},
			"permission-for-other-proof": func(_ *testing.T, _ *Installed, p *Policy) {
				perm := *p.ReviewedPermission
				perm.Proof++
				p.ReviewedPermission = &perm
			},
			"binding-substituted": func(_ *testing.T, _ *Installed, p *Policy) {
				binding := *p.Reviewed
				binding.Proof++
				p.Reviewed = &binding
			},
			"ordinary-install-reviewed-authority": func(t *testing.T, i *Installed, _ *Policy) {
				t.Helper()
				*i = ordinaryInstall(t, *i)
			},
		}
		for name, mutate := range mutations {
			t.Run(name, func(t *testing.T) {
				rc, _ := reviewedSpoolCase(ctx, t, nil)
				installed := rc.installed
				policy := Policy{Reviewed: rc.binding, ReviewedPermission: rc.permission}
				mutate(t, &installed, &policy)
				runtime := &reviewedRecorder{ScopeRuntime: rc.runner}
				if _, err := startAttempt(ctx, t, installed, rc.env, policy, runtime); err == nil {
					t.Fatal("unvalidated reviewed attempt launched")
				}
				if len(runtime.calls) != 0 || runtime.ordinary != 0 {
					t.Fatalf(
						"refused attempt reached a launch: reviewed %d, ordinary %d",
						len(runtime.calls),
						runtime.ordinary,
					)
				}
			})
		}
	})

	t.Run("runtime-without-reviewed-launch-refused", func(t *testing.T) {
		rc, _ := reviewedSpoolCase(ctx, t, nil)
		fake := &launchFake{}
		policy := Policy{Reviewed: rc.binding, ReviewedPermission: rc.permission}
		if _, err := startAttempt(ctx, t, rc.installed, rc.env, policy, fake); err == nil {
			t.Fatal("reviewed attempt started on a runtime without the reviewed launch")
		}
		if len(fake.streams) != 0 {
			t.Fatal("reviewed attempt fell back to the ordinary launch")
		}
	})

	t.Run("ordinary-attempt-untouched", func(t *testing.T) {
		rc, _ := reviewedSpoolCase(ctx, t, nil)
		installed := ordinaryInstall(t, rc.installed)
		fake := &launchFake{}
		a, err := startAttempt(ctx, t, installed, rc.env, Policy{}, fake)
		isoMust(t, err)
		if len(fake.streams) != 1 {
			t.Fatalf("ordinary launches: %d", len(fake.streams))
		}
		spoolStreams := a.spool.Streams()
		if fake.streams[0].Stdout != spoolStreams.Stdout || fake.streams[0].Stderr != spoolStreams.Stderr ||
			fake.streams[0].Diagnostic != spoolStreams.Diagnostic {
			t.Fatal("ordinary launch streams changed")
		}
	})

	// An installed workspace that still carries one reviewed trace is not
	// ordinary, even when the fresh policy is dropped. None may reach ordinary Start.
	// Every trace is checked directly against ordinaryAttempt. The spool's own
	// Open refuses a workspace whose permission has no binding before start runs,
	// so only the traces that Open admits are driven through the start path.
	t.Run("inconsistent-install-never-ordinary", func(t *testing.T) {
		traces := map[string]struct {
			mutate func(*Installed, *isoCase)
			opens  bool
		}{
			"workspace-reviewed-permission": {func(i *Installed, rc *isoCase) {
				i.Workspace.Reviewed = rc.permission
			}, true},
			"workspace-policy-permission": {func(i *Installed, rc *isoCase) {
				i.Workspace.Policy.ReviewedPermission = rc.permission
			}, false},
			"workspace-verified-install": {func(i *Installed, _ *isoCase) {
				i.Workspace.Policy.reviewedInstall = verifiedInstallOf(Grant{}, "revision")
			}, true},
			"layout-without-descriptor": {func(i *Installed, _ *isoCase) {
				i.Reviewed = &ReviewedLayout{Root: "reviewed", Result: "reviewed/result", Members: "reviewed/members"}
				i.ReviewerRoot, i.RequestFile = "reviewer", "request"
			}, true},
		}
		for name, trace := range traces {
			t.Run(name, func(t *testing.T) {
				rc, _ := reviewedSpoolCase(ctx, t, nil)
				installed := ordinaryInstall(t, rc.installed)
				trace.mutate(&installed, &rc)
				if ordinaryAttempt(installed, Policy{}) {
					t.Fatal("inconsistent installed workspace is ordinary")
				}
				if !trace.opens {
					return
				}
				runtime := &reviewedRecorder{ScopeRuntime: rc.runner}
				if _, err := startAttempt(ctx, t, installed, rc.env, Policy{}, runtime); err == nil {
					t.Fatal("inconsistent installed workspace launched")
				}
				if runtime.ordinary != 0 || len(runtime.calls) != 0 {
					t.Fatalf(
						"inconsistent install reached a launch: ordinary %d, reviewed %d",
						runtime.ordinary,
						len(runtime.calls),
					)
				}
			})
		}
	})
}

// ordinaryInstall installs the same attempt as ordinary work: no reviewed
// descriptor and no binding. The fence names the changed manifest, as a real
// ordinary attempt's fence would.
func ordinaryInstall(t *testing.T, installed Installed) Installed {
	t.Helper()
	manifest := proto.CloneOf(installed.Workspace.Plan.Manifest)
	manifest.Reviewed = nil
	fence := proto.CloneOf(installed.Workspace.Plan.Fence)
	digest, err := ManifestSHA256(manifest)
	isoMust(t, err)
	fence.ManifestSha256 = digest
	installed.Workspace.Plan = Plan{Fence: fence, Manifest: manifest}
	installed.Workspace.Policy = Policy{
		Tool:    installed.Workspace.Policy.Tool,
		Outputs: installed.Workspace.Policy.Outputs,
	}
	installed.Workspace.Reviewed = nil
	installed.Reviewed = nil
	installed.ReviewerRoot, installed.RequestFile = "", ""
	return installed
}
