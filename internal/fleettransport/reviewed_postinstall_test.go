package fleettransport

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
)

// postinstallRuntime records reviewed launches. Its ordinary Start is inherited
// from launchFake, which records streams, so any ordinary fallback is visible.
type postinstallRuntime struct {
	*launchFake
	calls []reviewedCall
	err   error // returned by every reviewed launch, so a fake failure is observable
}

func (r *postinstallRuntime) StartReviewed(
	_ context.Context,
	_ Scope,
	_ Installed,
	_ Environment,
	streams Streams,
	attempt reviewedAttempt,
) error {
	r.calls = append(r.calls, reviewedCall{streams: streams, attempt: attempt})
	return r.err
}

// postinstallCase installs an approved attempt through the production installer
// with no preloaded private binding. The workspace carries the permission the
// way production's workspace(policy) does. The returned policy is the fresh
// second authorization: independent permission, released mapping and the
// verified grant and revision, with no binding.
func postinstallCase(t *testing.T) (Installed, Policy) {
	t.Helper()
	ws, blobs, grant, revision, permission := rehydrateCase(t)
	held := permission
	ws.Policy.ReviewedPermission = &held
	ws.Policy.reviewedInstall = verifiedInstallOf(grant, revision)
	installed, err := NewInstaller().Install(t.Context(), ws, blobs)
	isoMust(t, err)
	if installed.Workspace.Policy.Reviewed == nil {
		t.Fatal("installed workspace carries no rebuilt binding")
	}
	fresh := permission
	return installed, Policy{
		ReviewedPermission: &fresh,
		ReviewedOutputs:    slices.Clone(ws.Policy.ReviewedOutputs),
		reviewedInstall:    verifiedInstallOf(grant, revision),
	}
}

// startInstalled opens the spool at provisioning from the pristine installed
// workspace, then presents the attempt under test to the production start. Only
// the admission sees the mutated installed attempt, so every refusal is an
// admission refusal and not an earlier spool failure.
func startInstalled(
	ctx context.Context,
	t *testing.T,
	pristine, installed Installed,
	policy Policy,
	runtime Runtime,
) (*ownedAttempt, error) {
	t.Helper()
	ws := pristine.Workspace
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
	err = a.start(ctx, installed, Environment{})
	return a, err
}

// TestFleetR9_ReviewedPostinstallLaunch proves that an attempt installed without
// preloaded private bytes is launched through the production start only when the
// fresh policy reauthorizes the installed binding exactly, and refuses every
// substitution, stale or missing authority, and any permission-only shape.
func TestFleetR9_ReviewedPostinstallLaunch(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	t.Run("installed-binding-admitted-on-fresh-policy", func(t *testing.T) {
		installed, policy := postinstallCase(t)
		runtime := &postinstallRuntime{launchFake: &launchFake{}}
		a, err := startInstalled(t.Context(), t, installed, installed, policy, runtime)
		isoMust(t, err)
		if len(runtime.calls) != 1 || len(runtime.streams) != 0 {
			t.Fatalf("reviewed launches %d, ordinary %d", len(runtime.calls), len(runtime.streams))
		}
		call := runtime.calls[0]
		carried := call.attempt.Binding
		if carried == nil || !reviewedBindingEqual(carried, installed.Workspace.Policy.Reviewed) {
			t.Fatal("reviewed launch did not carry the installed binding exactly")
		}
		exchange, _, err := carried.Encoded()
		isoMust(t, err)
		if !proto.Equal(exchange, installed.Workspace.Plan.Manifest.GetReviewed()) {
			t.Fatal("carried binding does not reproduce the manifest descriptor")
		}
		if call.attempt.Permission == nil || *call.attempt.Permission != *policy.ReviewedPermission {
			t.Fatal("reviewed launch used a permission other than the fresh independent one")
		}
		writer, ok := call.attempt.Result.(reviewedWriter)
		spool, spoolOK := a.spool.(*guardedSpool)
		if !ok || !spoolOK || writer.spool != spool {
			t.Fatalf("reviewed result is not the spool's private writer: %T", call.attempt.Result)
		}
		if call.streams.Stdout != nil {
			t.Fatal("reviewed launch exposed a public stdout stream")
		}
	})

	t.Run("refused-before-any-launch", func(t *testing.T) {
		mutations := map[string]func(*Installed, *Policy){
			"missing-verified-grant-and-revision": func(_ *Installed, p *Policy) {
				p.reviewedInstall = nil
			},
			"stale-approved-revision": func(_ *Installed, p *Policy) {
				p.reviewedInstall = &verifiedReviewedInstall{
					grant:    p.reviewedInstall.grant,
					revision: strings.Repeat("9", 40),
				}
			},
			"changed-grant-request": func(_ *Installed, p *Policy) {
				grant := cloneGrant(p.reviewedInstall.grant)
				grant.Request.RequestId = "substituted-request"
				p.reviewedInstall = &verifiedReviewedInstall{grant: grant, revision: p.reviewedInstall.revision}
			},
			"permission-for-other-proof": func(_ *Installed, p *Policy) {
				perm := *p.ReviewedPermission
				perm.Proof++
				p.ReviewedPermission = &perm
			},
			"released-mapping-changed": func(_ *Installed, p *Policy) {
				outputs := slices.Clone(p.ReviewedOutputs)
				outputs[0].MaxBytes++
				p.ReviewedOutputs = outputs
			},
			"no-released-mapping": func(_ *Installed, p *Policy) {
				p.ReviewedOutputs = nil
			},
			"permission-withdrawn-permission-only-shape": func(_ *Installed, p *Policy) {
				p.ReviewedPermission = nil
			},
			"installed-binding-substituted": func(i *Installed, _ *Policy) {
				i.Workspace.Policy.Reviewed = substituted(i.Workspace.Policy.Reviewed, func(b *ReviewedBinding) {
					b.Deployment = "other-deployment"
				})
			},
			"installed-permission-differs": func(i *Installed, _ *Policy) {
				other := *i.Workspace.Reviewed
				other.Proof++
				i.Workspace.Reviewed = &other
			},
			"ordinary-install-reviewed-authority": func(i *Installed, _ *Policy) {
				*i = ordinaryInstall(t, *i)
			},
		}
		for name, mutate := range mutations {
			t.Run(name, func(t *testing.T) {
				pristine, policy := postinstallCase(t)
				installed := pristine
				mutate(&installed, &policy)
				runtime := &postinstallRuntime{launchFake: &launchFake{}}
				if _, err := startInstalled(t.Context(), t, pristine, installed, policy, runtime); err == nil {
					t.Fatal("unauthorized reviewed attempt launched")
				}
				if len(runtime.calls) != 0 || len(runtime.streams) != 0 {
					t.Fatalf(
						"refused attempt reached a launch: reviewed %d, ordinary %d",
						len(runtime.calls),
						len(runtime.streams),
					)
				}
			})
		}
	})
}

// TestFleetR9_ReviewedPostinstallMissingGrant proves that an attempt installed
// without its verified grant never reaches an ordinary launch. The standalone
// install may materialize the reviewed bytes with no binding; executable admission
// must refuse them whatever the fresh policy carries, including no policy at all.
func TestFleetR9_ReviewedPostinstallMissingGrant(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	pristine, policy := postinstallCase(t)
	ws, blobs, _, _, permission := rehydrateCase(t)
	held := permission
	ws.Policy.ReviewedPermission = &held
	materialized, err := NewInstaller().Install(t.Context(), ws, blobs)
	isoMust(t, err)
	if materialized.Workspace.Policy.Reviewed != nil || materialized.Workspace.Plan.Manifest.GetReviewed() == nil {
		t.Fatal("standalone install without a verified grant did not materialize an unbound reviewed attempt")
	}
	installed := pristine
	installed.Workspace.Policy.Reviewed = nil
	permissionOnly := Policy{
		ReviewedPermission: policy.ReviewedPermission,
		ReviewedOutputs:    policy.ReviewedOutputs,
	}
	policies := map[string]Policy{
		"dropped-policy":           {},
		"permission-without-grant": permissionOnly,
	}
	for name, fresh := range policies {
		t.Run(name, func(t *testing.T) {
			runtime := &postinstallRuntime{launchFake: &launchFake{}}
			if _, err := startInstalled(t.Context(), t, pristine, installed, fresh, runtime); err == nil {
				t.Fatal("attempt installed without its verified grant launched")
			}
			if len(runtime.calls) != 0 || len(runtime.streams) != 0 {
				t.Fatalf(
					"refused attempt reached a launch: reviewed %d, ordinary %d",
					len(runtime.calls),
					len(runtime.streams),
				)
			}
		})
	}
}
