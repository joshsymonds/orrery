package enginehost

import (
	"context"
	"strings"
	"testing"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

const archiveStages = `version=1
[[bindings]]
stage="task"
scope={required=true,phases=["green"]}
`

type archiveService struct{ proof.UnavailableStages }

// The archive fixture inspects pinned historical declarations, including absent policies.
func (archiveService) CheckDeliveryPolicy(store.ChangeRow) error { return nil }

func (archiveService) CheckStagePolicy(_ context.Context, p proof.StagePolicy) error {
	if len(p.Bindings) != 1 || p.Bindings[0].Stage != "task" {
		return proof.ErrUnavailable
	}
	return nil
}

func TestProofActivationPin(t *testing.T) {
	for _, tc := range []struct {
		name, policy       string
		available, success bool
	}{
		{"mixed versions and held restart", archiveStages, true, true},
		{"archive without policy", "", true, true},
		{"missing delivery service", "", false, false},
		{"unavailable", archiveStages, false, false},
		{"malformed", "version=1\n[[bindings]]", true, false},
		{"unknown phase", strings.Replace(archiveStages, "green", "unknown", 1), true, false},
		{"unsupported version", strings.Replace(archiveStages, "version=1", "version=2", 1), true, false},
		{"unsupported control", strings.Replace(archiveStages, "task", "other", 1), true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newDeliveryFixture(t, false)
			ctx := t.Context()
			first, held := f.proposal.Proposed.Changes[0], f.proposal.Proposed.Changes[1]
			stepGitTestCommit(t, first.Repository, map[string]string{proof.DeclarationPath: projectProof})
			reviewProof(t, first, nil)
			files := map[string]string{proof.DeclarationPath: projectProof}
			if tc.policy != "" {
				files[proof.StagePolicyPath] = tc.policy
			}
			base := stepGitTestCommit(t, held.Repository, files)
			reviewProof(t, held, nil)
			begin := f.plan(t)
			stepGitTestCommit(t, held.Repository, map[string]string{proof.StagePolicyPath: "version=22"})
			if _, err := f.owner.Decide(ctx, connect.NewRequest(begin)); err != nil {
				t.Fatal(err)
			}
			cfg := ServeConfig{
				Delivery:  f.store,
				Contracts: contractTestContracts(f.store),
				Epics:     f.store,
				Host:      "controller",
			}
			if tc.available {
				cfg.ProofStages = archiveService{}
			}
			if err := newDeliveryService(cfg).drainStarts(ctx); err != nil {
				t.Fatal(err)
			}
			a, errA := f.store.Epic(ctx, first.Id)
			b, errB := f.store.Epic(ctx, held.Id)
			if !tc.success {
				if errA == nil || errB == nil {
					t.Fatal("partial execution after policy rejection", errA, errB)
				}
				return
			}
			if errA != nil || errB != nil || a.ProofPin == nil || a.ProofStages != nil || b.ProofPin == nil ||
				b.Phase != store.PhaseHeld {
				t.Fatal(a.ProofStages, b.Phase, errA, errB)
			}
			if tc.policy == "" {
				if b.ProofStages != nil {
					t.Fatal("activated absent policy")
				}
				return
			}
			if b.ProofStages == nil ||
				b.ProofStages.GitObject != stepGitTestRun(
					t,
					held.Repository,
					"rev-parse",
					base+":"+proof.StagePolicyPath,
				) ||
				string(b.ProofStages.Original) != tc.policy {
				t.Fatal(b.ProofStages)
			}
			if err := newDeliveryService(ServeConfig{Delivery: f.store}).drainStarts(ctx); err != nil {
				t.Fatal(err)
			}
			after, err := f.store.Epic(ctx, held.Id)
			if err != nil || after.ProofStages == nil || after.ProofStages.SHA256 != b.ProofStages.SHA256 {
				t.Fatal(after.ProofStages, err)
			}
		})
	}
}
