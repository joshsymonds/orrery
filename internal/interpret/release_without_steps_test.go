package interpret

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

func TestDeliveryWithoutPublication(t *testing.T) {
	t.Parallel()
	for _, missing := range []string{"", "solution", "regression", "deployment"} {
		t.Run("missing_"+missing, func(t *testing.T) {
			t.Parallel()
			w := newReleaseWorld(t, nil)
			origin := mergeRemote(t, w.repo)
			before := nodeGit(t, origin, "rev-parse", "main")
			head := nodeEpicBranch(t, w.repo, "work")
			w.runner.ending = w.s
			w.createEpicOn(releaseFlow, head, runEpic, store.PhaseClean)
			w.pinRelease(runEpic)
			w.ledger.missing = missing
			logs := w.pass()
			epic := w.flowOf(runEpic).Epic
			want, drives := "done", []string{"suite", "published"}
			if missing != "" {
				want = store.PhaseStopped
				if missing != "deployment" {
					drives = drives[:1]
					if !epic.Landing.IsZero() {
						t.Errorf("landed before approval of %s", missing)
					}
				}
				if !strings.Contains(epic.Parked, missing) {
					t.Errorf("park %q did not name missing %s", epic.Parked, missing)
				}
			}
			if epic.Phase != want || !slices.Equal(w.ledger.drives, drives) {
				t.Fatalf("phase %s, proofs %v, want %s %v: %s", epic.Phase, w.ledger.drives, want, drives, logs)
			}
			for _, req := range w.ledger.requests {
				if req.Candidate != head || req.ExecutionBase != head || req.Tip != head || req.Origin != before {
					t.Fatalf("reviewed wrong revision: %+v", req)
				}
			}
			if len(w.fakes.checks.calls) != 0 || len(w.fakes.steps.calls) != 0 ||
				nodeGit(t, origin, "rev-parse", "main") != before {
				t.Fatal("release with no effects started a step or moved origin")
			}
		})
	}
}

func TestDeliveryWithoutPublicationRequiresSpecialist(t *testing.T) {
	t.Parallel()
	w := newReleaseWorld(t, nil)
	mergeRemote(t, w.repo)
	head := nodeEpicBranch(t, w.repo, "work")
	w.runner.ending = w.s
	w.runner.reviewers = &releaseReviewers{}
	w.reviewerList = defaultReleaseReviewer(t, true)
	w.createEpicOn(releaseFlow, head, runEpic, store.PhaseClean)
	w.pinRelease(runEpic)
	logs := w.pass()
	if len(w.fakes.steps.calls) != 1 || w.fakes.steps.calls[0].Revision != head ||
		!w.fakes.steps.calls[0].ReadOnly || len(w.ledger.drives) != 0 || !w.flowOf(runEpic).Epic.Landing.IsZero() {
		t.Fatalf("expected pending specialist at %s, got %+v: %s", head, w.fakes.steps.calls, logs)
	}
	w.endStep(w.reviewID(), "done", "done", map[string]any{"status": "done"})
	logs = w.pass()
	if epic := w.flowOf(runEpic).Epic; epic.Phase != "done" || epic.Landing.IsZero() ||
		!slices.Equal(w.ledger.drives, []string{"suite", "published"}) || len(w.fakes.steps.calls) != 1 {
		t.Fatalf("phase %s, proofs %v after specialist approval: %s", epic.Phase, w.ledger.drives, logs)
	}
}

func TestDeliveryWithoutStagePolicy(t *testing.T) {
	t.Parallel()
	w := newReleaseWorld(t, nil)
	head := nodeEpicBranch(t, w.repo, "work")
	w.runner.ending = w.s
	w.createEpicOn(releaseFlow, head, runEpic, store.PhaseClean)
	pin, err := proof.Resolve(t.Context(), releaseDeclaration{}, proof.ResolveRequest{
		Repository: w.repo, Base: head, Authority: "reviewed",
	})
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(pin)
	if err != nil {
		t.Fatal(err)
	}
	execStoreFile(t, w.path, "INSERT INTO proof_pins(change_id,version,git_object,sha256,pin_json) VALUES($1,$2,$3,$4,$5)",
		runEpic, pin.Version, pin.GitObject, pin.SHA256, data)
	epic := w.flowOf(runEpic).Epic
	if _, err = w.runner.compositionProof(t.Context(), epic, Action{}, compositionTarget{stage: kindIntegrate}); !errors.Is(err, proof.ErrUnavailable) {
		t.Errorf("missing stage policy allowed composition: %v", err)
	}
	logs := w.pass()
	epic = w.flowOf(runEpic).Epic
	if epic.Phase != store.PhaseStopped || !epic.Landing.IsZero() || !strings.Contains(epic.Parked, "policy") {
		t.Fatalf("phase %s, landing %s, park %q: %s", epic.Phase, epic.Landing, epic.Parked, logs)
	}
}
