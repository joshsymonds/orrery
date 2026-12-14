//go:build proofreplay

package integration_test

import (
	"path/filepath"
	"testing"

	"github.com/joshsymonds/orrery/internal/enginehost"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

func TestProofRelease(t *testing.T) {
	for _, mode := range []string{"no-merge", "clean-merge"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			r := &traceReplay{evidenceKillRig: newEvidenceKillRig(t), at: newClockDriver(t).Now()}
			stepReadoptWrite(t, filepath.Join(r.f.root, "config", "orrery", "role-definitions.toml"), roleDefinitionsText(evidenceKillAgent, "verifier"))
			replayWrite(t, r.repo, proof.StagePolicyPath, `version=1
[[bindings]]
stage="release"
scope={required=true, phases=["green"]}
`)
			r.prepare(t)
			st := traceStore(t, r.f.dbPath)
			t.Cleanup(func() { traceCheck(t, st.Close()) })
			e, err := st.Epic(ctx, traceProducer)
			traceCheck(t, err)
			if e.ProofStages == nil {
				t.Fatal("no pinned stages")
			}
			policy, err := e.ProofStages.Policy(e.ProofPin)
			traceCheck(t, err)
			git := func(args ...string) string { return replayGit(t, r.repo, args...) }
			tip := e.StoredBase
			origin := tip
			if mode == "clean-merge" {
				git("switch", "-qc", "upstream", tip)
				replayWrite(t, r.repo, "upstream", "new main")
				git("add", "upstream")
				git("commit", "-qm", "advance")
				git("push", "-q", "origin", "HEAD:main")
				origin = git("rev-parse", "HEAD")
				git("switch", "-qc", "candidate", tip)
				git("merge", "-q", "--no-ff", "-m", "integrate main", origin)
			}
			head := git("rev-parse", "HEAD")
			traceCheck(t, st.EndEpic(ctx, e.ID, store.PhaseClean, "reviewed", nil, r.at))
			traceCheck(t, st.StartRelease(ctx, e.ID, r.at))
			const node = "publish"
			traceCheck(t, st.StartNodes(ctx, e.ID, []store.NodeRun{{Path: node, Node: node, ID: node, Kind: "release", Attempt: 1, Mark: 2}}, nil, r.at))
			traceCheck(t, st.PrepareNode(ctx, e.ID, node, 1, head, ""))
			traceCheck(t, st.RecordCandidate(ctx, e.ID, store.ReleaseRun{Attempt: 1, Start: tip, Head: head, Passed: true, At: r.at, Evidence: origin + " refs/heads/main"}))
			flow, err := st.EpicFlow(ctx, e.ID)
			traceCheck(t, err)
			if flow.Epic.Phase != store.PhaseReleasing || len(flow.Releases) != 1 || flow.Releases[0].Head != head || flow.Releases[0].Start != tip || !flow.Releases[0].Passed {
				t.Fatalf("release candidate mismatch: %s %+v", flow.Epic.Phase, flow.Releases)
			}
			remote := git("ls-remote", "origin", "refs/heads/main")
			if remote != origin+"\trefs/heads/main" {
				t.Fatal(remote)
			}
			d, err := st.Delivery(ctx, &v1.DeliveryGetRequest{Change: e.ID})
			traceCheck(t, err)
			rev := proof.AgreementRevision{Contract: d.Contract, Version: d.Version, Plan: d.Plan.Revision}
			spec := proof.ActivationSpec{Actor: r.actor, Authority: e.ProofPin.Authority, Host: e.Host, Repository: e.Repository, Design: d.Design, Change: e.ID, Snapshot: d.Snapshot, Original: rev, Effective: rev, Authorized: rev, TargetRef: "main", AgreementBase: e.Base, ExecutionBase: e.StoredBase, Candidate: head, Node: node, Attempt: 1, Generation: 2, PolicyDigest: e.ProofStages.SHA256, DeclarationDigest: e.ProofPin.SHA256, InputDigest: traceHash([]byte(head)), ResolutionDigest: traceHash([]byte(tip + origin))}
			auth := proof.RunAuthority{Access: enginehost.ProofRunAccess(st, r.actor), Isolation: e.Repository}
			key, err := st.PrepareStage(ctx, auth, spec, policy.Bindings[0])
			t.Logf("private origin=%s tip=%s candidate=%s stage=%s", origin, tip, head, key.Key())
			if err != nil && head != tip {
				// Compare the exact same recorded head and authority under the
				// provisional identity that composition uses before installation.
				spec.Provisional = true
				control, controlErr := st.PrepareStage(ctx, auth, spec, policy.Bindings[0])
				t.Logf("provisional control stage=%s err=%v", control.Key(), controlErr)
			}
			traceCheck(t, err)
		})
	}
}
