package fleettransport

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/fleet"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
)

// restartCase installs an approved attempt through the production installer with
// no preloaded private binding, as postinstallCase does, and also returns the
// blobs the install verified. The fresh policy carries only the independent
// permission, the released mapping and the verified grant and revision.
func restartCase(t *testing.T) (Installed, Policy, sourceBlobs) {
	t.Helper()
	ws, blobs, grant, revision, permission := rehydrateCase(t)
	held := permission
	ws.Policy.ReviewedPermission = &held
	ws.Policy.reviewedInstall = verifiedInstallOf(grant, revision)
	installed, err := NewInstaller().Install(t.Context(), ws, blobs)
	isoMust(t, err)
	fresh := permission
	return installed, Policy{
		Tool:               ws.Policy.Tool,
		Outputs:            ws.Policy.Outputs,
		Redactions:         ws.Policy.Redactions,
		ReviewedPermission: &fresh,
		ReviewedOutputs:    slices.Clone(ws.Policy.ReviewedOutputs),
		reviewedInstall:    verifiedInstallOf(grant, revision),
	}, blobs
}

// restartAttempt presents an installed reviewed attempt as a supervisor record
// that survived a restart. Its retained upload blobs sit where production keeps
// them, beside the attempt's work root, and the record holds an open receipt.
func restartAttempt(
	t *testing.T,
	installed Installed,
	policy Policy,
	runtime Runtime,
	blobs sourceBlobs,
) (*ownedAttempt, string) {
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
	// The record's work root is the installed root, so its on-disk reviewed layout
	// is the one install wrote. Retained uploads sit beside it, as production keeps them.
	work := installed.Workspace.Root
	upload := filepath.Join(filepath.Dir(work), "upload")
	isoMust(t, os.MkdirAll(upload, 0o700))
	for digest, data := range blobs {
		isoMust(t, os.WriteFile(filepath.Join(upload, digest), data, 0o600))
	}
	destination := NewSupervisor(WorkerConfig{
		PrivateRoot: t.TempDir(),
		State:       &launchState{},
		Authority:   launchAuthority{identity: identity, policy: policy},
		Runtime:     runtime,
		Egress:      NewEgress(),
	})
	a := destination.attempt(ownerKey(fence))
	a.owner = Ownership{
		Plan:      ws.Plan,
		Owner:     "one",
		Root:      work,
		SpoolRoot: reviewedRoot(t),
		Status:    &wire.Status{Phase: wire.Phase_PHASE_RUNNING},
		Scope:     Scope{ID: "fake-scope", Incarnation: "one", Fence: fence},
		Receipt:   &wire.Receipt{},
	}
	return a, upload
}

// TestFleetR9_ReviewedRestartReopen proves that a restarted reviewed attempt
// whose fresh authority verifies the install and releases its mapping, but which
// carries no preloaded binding, reopens its guarded spool with the binding
// rebuilt from retained blobs. It never launches again, and every missing,
// substituted or stale input is refused with custody kept.
func TestFleetR9_ReviewedRestartReopen(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	t.Run("reopens-spool-without-second-launch", func(t *testing.T) {
		installed, policy, blobs := restartCase(t)
		runtime := &postinstallRuntime{launchFake: &launchFake{}}
		a, _ := restartAttempt(t, installed, policy, runtime, blobs)
		observed := Observation{State: ScopeExited, Empty: true, Scope: a.owner.Scope}
		isoMust(t, a.resumeScope(t.Context(), policy, observed))
		if a.owner.Status.Phase != wire.Phase_PHASE_AWAITING_ACK {
			t.Fatalf("restart left phase %v, not awaiting ack", a.owner.Status.Phase)
		}
		spool, ok := a.spool.(*guardedSpool)
		if !ok || spool.reviewed == nil {
			t.Fatalf("restart did not reopen the guarded reviewed spool: %T", a.spool)
		}
		if !reviewedBindingEqual(spool.reviewed.binding, installed.Workspace.Policy.Reviewed) {
			t.Fatal("reopened spool does not carry the rebuilt installed binding")
		}
		if len(runtime.calls) != 0 || len(runtime.streams) != 0 {
			t.Fatalf("restart launched again: reviewed %d, ordinary %d", len(runtime.calls), len(runtime.streams))
		}
	})

	t.Run("restart-restores-installed-layout", func(t *testing.T) {
		installed, policy, blobs := restartCase(t)
		runtime := &postinstallRuntime{launchFake: &launchFake{}}
		a, _ := restartAttempt(t, installed, policy, runtime, blobs)
		ws, err := a.restartWorkspace(t.Context(), policy)
		isoMust(t, err)
		saved := localBindings{
			Tree:       installed.Tree,
			Home:       installed.Home,
			Temp:       installed.Temp,
			Reports:    installed.Reports,
			TreeSHA256: installed.TreeSHA256,
		}
		restored := restoredInstall(ws, saved)
		if restored.ReviewerRoot != installed.ReviewerRoot || restored.RequestFile != installed.RequestFile ||
			restored.Reviewed == nil || installed.Reviewed == nil || *restored.Reviewed != *installed.Reviewed {
			t.Fatalf("restart restored layout %q %q %+v, install recorded %q %q %+v",
				restored.ReviewerRoot, restored.RequestFile, restored.Reviewed,
				installed.ReviewerRoot, installed.RequestFile, installed.Reviewed)
		}
		if !reviewedBindingEqual(restored.Workspace.Policy.Reviewed, installed.Workspace.Policy.Reviewed) {
			t.Fatal("restored record does not carry the rebuilt binding")
		}
		ordinary := restoredInstall(ordinaryInstall(t, installed).Workspace, saved)
		if ordinary.Reviewed != nil || ordinary.ReviewerRoot != "" || ordinary.RequestFile != "" {
			t.Fatal("ordinary restart gained reviewed layout")
		}
	})

	t.Run("refused-without-losing-custody", func(t *testing.T) {
		sourceDigest := func(installed Installed) string {
			return installed.Workspace.Plan.Manifest.GetReviewed().GetSource().GetSha256()
		}
		mutations := map[string]func(installed Installed, p *Policy, upload string){
			"missing-retained-source": func(installed Installed, _ *Policy, upload string) {
				isoMust(t, os.Remove(filepath.Join(upload, sourceDigest(installed))))
			},
			"substituted-retained-source": func(installed Installed, _ *Policy, upload string) {
				path := filepath.Join(upload, sourceDigest(installed))
				stat, err := os.Stat(path)
				isoMust(t, err)
				isoMust(t, os.WriteFile(path, bytes.Repeat([]byte("x"), int(stat.Size())), 0o600))
			},
			"stale-permission-for-other-attempt": func(_ Installed, p *Policy, _ string) {
				perm := *p.ReviewedPermission
				perm.Attempt = "stale-attempt"
				p.ReviewedPermission = &perm
			},
			"no-released-mapping": func(_ Installed, p *Policy, _ string) {
				p.ReviewedOutputs = nil
			},
			"missing-verified-install": func(_ Installed, p *Policy, _ string) {
				p.reviewedInstall = nil
			},
		}
		for name, mutate := range mutations {
			t.Run(name, func(t *testing.T) {
				installed, policy, blobs := restartCase(t)
				runtime := &postinstallRuntime{launchFake: &launchFake{}}
				a, upload := restartAttempt(t, installed, policy, runtime, blobs)
				mutate(installed, &policy, upload)
				work := a.owner.Root
				observed := Observation{State: ScopeExited, Empty: true, Scope: a.owner.Scope}
				if err := a.resumeScope(t.Context(), policy, observed); err != nil {
					t.Fatalf("refusal returned an error instead of custody: %v", err)
				}
				if a.owner.Status.Phase != wire.Phase_PHASE_UNKNOWN {
					t.Fatalf("refused restart left phase %v, not unknown", a.owner.Status.Phase)
				}
				if a.owner.Root != work || a.spool != nil {
					t.Fatal("refused restart lost custody or opened a spool")
				}
				if len(runtime.calls) != 0 || len(runtime.streams) != 0 {
					t.Fatal("refused restart launched")
				}
			})
		}
	})
}
