package fleettransport

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/fleet"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
)

// originalDigest is the comparison digest of the permission and revision the
// installed attempt was approved under. Provision retains it for recovery.
func originalDigest(t *testing.T, installed Installed) string {
	t.Helper()
	evidence, err := newReviewedEvidence(
		*installed.Workspace.Reviewed,
		installed.Workspace.Policy.reviewedInstall.revision,
	)
	isoMust(t, err)
	return evidence.Digest
}

// writeCheckpoint publishes the private installed checkpoint that provision
// writes and recovery reads back. An empty digest leaves the field out.
func writeCheckpoint(t *testing.T, dir string, installed Installed, digest string) {
	t.Helper()
	checkpoint := map[string]string{
		"tree":       installed.Tree,
		"home":       installed.Home,
		"temp":       installed.Temp,
		"reports":    installed.Reports,
		"treeSha256": installed.TreeSHA256,
	}
	if digest != "" {
		checkpoint["reviewedDigest"] = digest
	}
	data, err := json.Marshal(checkpoint)
	isoMust(t, err)
	isoMust(t, os.WriteFile(filepath.Join(dir, "installed"), data, 0o600))
}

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
	writeCheckpoint(t, filepath.Dir(work), installed, originalDigest(t, installed))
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
		// The transfer commits only to source, request and output bounds. Each
		// other permission fact changes the rebuilt binding and must be refused.
		substitute := func(change func(*ReviewedPermission)) func(Installed, *Policy, string) {
			return func(_ Installed, p *Policy, _ string) {
				perm := *p.ReviewedPermission
				change(&perm)
				p.ReviewedPermission = &perm
			}
		}
		mutations := map[string]func(installed Installed, p *Policy, upload string){
			"substituted-proof": substitute(func(perm *ReviewedPermission) { perm.Proof++ }),
			"substituted-deployment": substitute(func(perm *ReviewedPermission) {
				perm.Deployment = "substituted-deployment"
			}),
			// Well-formed substitutes, so the digest comparison refuses them, not format validation.
			"substituted-candidate": substitute(func(perm *ReviewedPermission) {
				perm.Candidate = outputSHA([]byte("substituted-candidate"))[:40]
			}),
			"substituted-reporter": substitute(func(perm *ReviewedPermission) {
				perm.Reporter = outputSHA([]byte("substituted-reporter"))
			}),
			"substituted-selection": substitute(func(perm *ReviewedPermission) {
				perm.Selection = outputSHA([]byte("substituted-selection"))
			}),
			"missing-checkpoint-digest": func(installed Installed, _ *Policy, upload string) {
				writeCheckpoint(t, filepath.Dir(upload), installed, "")
			},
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

	t.Run("open-spool-reverifies-original-on-each-reconcile", func(t *testing.T) {
		installed, policy, blobs := restartCase(t)
		runtime := &postinstallRuntime{launchFake: &launchFake{}}
		a, _ := restartAttempt(t, installed, policy, runtime, blobs)
		observed := Observation{State: ScopeExited, Empty: true, Scope: a.owner.Scope}
		isoMust(t, a.resumeScope(t.Context(), policy, observed))
		if a.owner.Status.Phase != wire.Phase_PHASE_AWAITING_ACK || a.spool == nil {
			t.Fatalf("first reconcile left phase %v", a.owner.Status.Phase)
		}
		open := a.spool
		substituted := policy
		perm := *policy.ReviewedPermission
		perm.Selection = outputSHA([]byte("substituted-selection"))
		substituted.ReviewedPermission = &perm
		isoMust(t, a.resumeScope(t.Context(), substituted, observed))
		if a.owner.Status.Phase != wire.Phase_PHASE_UNKNOWN {
			t.Fatalf("reconcile with a substituted permission left phase %v, not unknown", a.owner.Status.Phase)
		}
		if a.spool != open {
			t.Fatal("refused reconcile lost the open spool custody")
		}
		isoMust(t, a.resumeScope(t.Context(), policy, observed))
		if a.owner.Status.Phase != wire.Phase_PHASE_AWAITING_ACK {
			t.Fatalf("repeated reconcile with the original authority left phase %v", a.owner.Status.Phase)
		}
		ws, err := a.restartWorkspace(t.Context(), policy)
		isoMust(t, err)
		if !reviewedBindingEqual(ws.Policy.Reviewed, installed.Workspace.Policy.Reviewed) {
			t.Fatal("repeated reconcile does not drive with the rebuilt installed binding")
		}
		if len(runtime.calls) != 0 || len(runtime.streams) != 0 {
			t.Fatal("repeated reconcile launched")
		}
	})
}

// closureTools resolves the closure its manifest names, as the toolchain does for an installed attempt.
type closureTools struct{ closure string }

func (c closureTools) Resolve(context.Context, Installed) (Environment, error) {
	return Environment{ClosureSHA256: c.closure}, nil
}

// TestFleetR9_ReviewedCheckpointRecovery proves recovery from the checkpoint a
// real provision retained when it launched an approved attempt. The process
// then restarts with the same private root, the same durable record and the
// same fresh authority. It reopens its spool from that checkpoint and never
// launches the attempt a second time.
func TestFleetR9_ReviewedCheckpointRecovery(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	ctx := t.Context()
	ws, blobs, grant, revision, permission := rehydrateCase(t)
	private := reviewedRoot(t)
	dir := filepath.Join(private, "attempt-one")
	isoMust(t, os.Mkdir(dir, 0o700))
	ws.Root = filepath.Join(dir, "work")
	isoMust(t, os.Mkdir(ws.Root, 0o700))
	held := permission
	ws.Policy.ReviewedPermission = &held
	ws.Policy.reviewedInstall = verifiedInstallOf(grant, revision)
	installed, err := NewInstaller().Install(ctx, ws, blobs)
	isoMust(t, err)
	fresh := permission
	policy := Policy{
		Tool:               ws.Policy.Tool,
		Outputs:            ws.Policy.Outputs,
		Redactions:         ws.Policy.Redactions,
		ReviewedPermission: &fresh,
		ReviewedOutputs:    slices.Clone(ws.Policy.ReviewedOutputs),
		reviewedInstall:    verifiedInstallOf(grant, revision),
	}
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
	state := &launchState{}
	runtime := &postinstallRuntime{launchFake: &launchFake{}}
	newDestination := func() *Destination {
		return NewSupervisor(WorkerConfig{
			PrivateRoot: private,
			State:       state,
			Authority:   launchAuthority{identity: identity, policy: policy},
			Installer:   NewInstaller(),
			Tools:       closureTools{closure: ws.Plan.Manifest.Tool.GetClosureSha256()},
			Runtime:     runtime,
			Egress:      NewEgress(),
		})
	}

	first := newDestination().attempt(ownerKey(fence))
	first.owner = Ownership{
		Owner:     "one",
		Root:      ws.Root,
		SpoolRoot: reviewedRoot(t),
		Plan:      ws.Plan,
		Status:    &wire.Status{Phase: wire.Phase_PHASE_PROVISIONING},
	}
	isoMust(t, first.takeLock())
	first.owner.BusyID = directoryID(first.lock)
	isoMust(t, first.save(ctx, first.owner))
	isoMust(t, first.provision(ctx, installed))
	if len(runtime.calls) != 1 || len(runtime.streams) != 0 {
		t.Fatalf("provision launched reviewed %d, ordinary %d", len(runtime.calls), len(runtime.streams))
	}
	data, err := os.ReadFile(filepath.Join(dir, "installed"))
	isoMust(t, err)
	var checkpoint map[string]string
	isoMust(t, json.Unmarshal(data, &checkpoint))
	if checkpoint["reviewedDigest"] != originalDigest(t, installed) {
		t.Fatal("launch checkpoint did not retain the approved comparison digest")
	}
	isoMust(t, first.spool.Close())
	first.spool = nil
	isoMust(t, first.lock.Close())
	first.lock = nil

	// The retained upload blobs sit beside the work root, as production keeps them.
	upload := filepath.Join(dir, "upload")
	isoMust(t, os.Mkdir(upload, 0o700))
	for digest, data := range blobs {
		isoMust(t, os.WriteFile(filepath.Join(upload, digest), data, 0o600))
	}
	recorded, rev, err := state.Load(ctx, ownerKey(fence))
	isoMust(t, err)
	restarted := newDestination().attempt(ownerKey(fence))
	restarted.owner, restarted.revision = recorded, rev
	isoMust(t, restarted.takeLock())

	// The retained checkpoint verifies the fresh authority and rebuilds the
	// approved binding before any spool is touched.
	rebuilt, err := restarted.restartWorkspace(ctx, policy)
	isoMust(t, err)
	if !reviewedBindingEqual(rebuilt.Policy.Reviewed, installed.Workspace.Policy.Reviewed) {
		t.Fatal("retained checkpoint did not rebuild the installed binding")
	}
	substituted := policy
	changed := fresh
	changed.Proof++
	substituted.ReviewedPermission = &changed
	if _, err := restarted.restartWorkspace(ctx, substituted); !errors.Is(err, ErrReviewedPermission) {
		t.Fatalf("retained checkpoint accepted a substituted permission: %v", err)
	}

	// The launch left an unsealed result, which is created fresh and never reused.
	// The restart therefore refuses to reopen the spool, keeps its custody and
	// never launches the attempt again.
	observed := Observation{State: ScopeExited, Empty: true, Scope: recorded.Scope}
	isoMust(t, restarted.resumeScope(ctx, policy, observed))
	if restarted.owner.Status.Phase != wire.Phase_PHASE_UNKNOWN || restarted.spool != nil {
		t.Fatalf("restart over an unsealed launched result left phase %v, spool %T",
			restarted.owner.Status.Phase, restarted.spool)
	}
	if restarted.owner.Root != ws.Root {
		t.Fatal("restart lost the attempt's custody")
	}
	if len(runtime.calls) != 1 || len(runtime.streams) != 0 {
		t.Fatalf("restart launched again: reviewed %d, ordinary %d", len(runtime.calls), len(runtime.streams))
	}
}
