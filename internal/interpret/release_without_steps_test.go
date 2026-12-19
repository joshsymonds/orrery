package interpret

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

type unpinnedDeliveryStore struct {
	Store
	err error
}

func (s unpinnedDeliveryStore) OrdinaryDeliveryMember(_ context.Context, id string) (bool, error) {
	return id == runEpic, s.err
}

func TestUnpinnedDeliveryCannotEndAsStandaloneWork(t *testing.T) {
	t.Parallel()
	w := newReleaseWorldIn(t, nil, t.TempDir())
	w.runner.ending = w.s
	w.createEpic(runEpic, store.PhaseClean)
	epic := w.flowOf(runEpic).Epic
	for _, readErr := range []error{nil, errors.New("membership unavailable")} {
		w.runner.store = unpinnedDeliveryStore{Store: w.s, err: readErr}
		want := readErr
		if want == nil {
			want = proof.ErrUnavailable
		}
		_, err := w.runner.compositionProof(t.Context(), epic, Action{}, compositionTarget{stage: kindIntegrate})
		if !errors.Is(err, want) {
			t.Errorf("composition error %v, want %v", err, want)
		}
		err = w.runner.endEpic(t.Context(), epic, Action{Outcome: phaseDone}, runClock())
		if !errors.Is(err, want) {
			t.Errorf("ending error %v, want %v", err, want)
		}
	}
	if got := w.flowOf(runEpic).Epic; got.Phase != store.PhaseClean || !got.Landing.IsZero() {
		t.Fatalf("unproven delivery ended %s, landing %v", got.Phase, got.Landing)
	}
}

func TestDeliveryWithoutPublication(t *testing.T) {
	t.Parallel()
	for _, missing := range []string{"", "solution", "regression", "deployment"} {
		name := "approved"
		if missing != "" {
			name = "missing_" + missing
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w, origin, head := unpublishedWorld(t, false)
			before := nodeGit(t, origin, "rev-parse", "main")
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

func unpublishedWorld(t *testing.T, specialist bool) (*releaseWorld, string, string) {
	t.Helper()
	w := newReleaseWorld(t, nil)
	origin := mergeRemote(t, w.repo)
	head := nodeEpicBranch(t, w.repo, "work")
	w.runner.ending = w.s
	if specialist {
		w.runner.reviewers = &releaseReviewers{}
		w.reviewerList = defaultReleaseReviewer(t, true)
	}
	w.createEpicOn(releaseFlow, head, runEpic, store.PhaseClean)
	w.pinRelease(runEpic)
	return w, origin, head
}

func TestDeliveryWithoutPublicationRequiresSpecialist(t *testing.T) {
	t.Parallel()
	w, _, head := unpublishedWorld(t, true)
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
	execStoreFile(
		t,
		w.path,
		"INSERT INTO proof_pins(change_id,version,git_object,sha256,pin_json) VALUES($1,$2,$3,$4,$5)",
		runEpic,
		pin.Version,
		pin.GitObject,
		pin.SHA256,
		data,
	)
	epic := w.flowOf(runEpic).Epic
	_, err = w.runner.compositionProof(t.Context(), epic, Action{}, compositionTarget{stage: kindIntegrate})
	if !errors.Is(err, proof.ErrUnavailable) {
		t.Errorf("missing stage policy allowed composition: %v", err)
	}
	logs := w.pass()
	epic = w.flowOf(runEpic).Epic
	if epic.Phase != store.PhaseStopped || !epic.Landing.IsZero() || !strings.Contains(epic.Parked, "policy") {
		t.Fatalf("phase %s, landing %s, park %q: %s", epic.Phase, epic.Landing, epic.Parked, logs)
	}
}

// A candidate row is evidence about the observed branch. A mismatched tip
// must never reach the reviewer under the identity of the integrated head.
func TestUnpublishedBranchMoved(t *testing.T) {
	t.Parallel()
	w := newReleaseWorld(t, nil)
	mergeRemote(t, w.repo)
	base := nodeGit(t, w.repo, "rev-parse", "main")
	nodeEpicBranch(t, w.repo, "unexpected")
	w.runner.ending = w.s
	w.createEpicOn(releaseFlow, base, runEpic, store.PhaseClean)
	w.pinRelease(runEpic)
	logs := w.pass()
	flow := w.flowOf(runEpic)
	if flow.Epic.Phase != store.PhaseStopped || !flow.Epic.Landing.IsZero() ||
		len(releaseRunsOf(flow.Releases, store.ReleasePartCandidate)) != 0 || len(w.ledger.requests) != 0 {
		t.Fatalf("phase %s, selected %+v, reviewed %+v: %s", flow.Epic.Phase, flow.Releases, w.ledger.requests, logs)
	}
}

func TestUnpublishedTargetMovedDuringReview(t *testing.T) {
	t.Parallel()
	w, origin, head := unpublishedWorld(t, false)
	var moved string
	w.ledger.during = func() { moved = mergeOriginCommit(t, origin, "other") }
	logs := w.pass()
	flow := w.flowOf(runEpic)
	attempt := runAt(t, w.s, releaseNodePath).Attempt
	if flow.Epic.Phase != phaseDone || moved == "" || store.ReleaseGeneration(flow.Releases, attempt) != 0 ||
		!slices.Equal(w.ledger.drives, []string{"suite", "published"}) ||
		slices.ContainsFunc(w.ledger.requests, func(req ReleaseRequest) bool {
			return req.Generation != 0 || req.Candidate != head
		}) {
		t.Fatalf(
			"phase %s, candidates %+v, drives %v, want only one review: %s",
			flow.Epic.Phase,
			flow.Releases,
			w.ledger.drives,
			logs,
		)
	}
	if len(w.fakes.steps.calls) != 0 || len(w.fakes.checks.calls) != 0 ||
		nodeGit(t, origin, "rev-parse", "main") != moved {
		t.Fatal("unexpected merge or publication")
	}
}

func TestReleaseWaitsForRecoveringCheck(t *testing.T) {
	t.Parallel()
	w, _, _ := unpublishedWorld(t, false)
	w.ledger.waiting = true
	logs := w.pass()
	row := w.flowOf(runEpic).Epic
	if row.Phase != store.PhaseReleasing || !row.Landing.IsZero() || len(w.ledger.drives) != 0 {
		t.Fatalf("recovering check ended release in %s: %s", row.Phase, logs)
	}
	w.ledger.waiting = false
	logs = w.pass()
	if w.flowOf(runEpic).Epic.Phase != phaseDone || !slices.Equal(w.ledger.drives, []string{"suite", "published"}) {
		t.Fatalf("recovery did not complete once: %v %s", w.ledger.drives, logs)
	}
}

func TestReleaseReadRecovery(t *testing.T) {
	t.Parallel()
	for _, recoverRead := range []bool{false, true} {
		w, _, _ := unpublishedWorld(t, false)
		wake := make(chan func(), 1)
		w.runner.afterFunc = func(_ time.Duration, fn func()) {
			select {
			case wake <- fn:
			default:
				t.Error("duplicate timer")
			}
		}
		w.ledger.readFailure = errors.New("read authority: connection reset")
		logs := w.pass()
		if row := w.flowOf(
			runEpic,
		).Epic; row.Phase != store.PhaseReleasing || !row.Landing.IsZero() ||
			len(w.ledger.drives) != 0 {
			t.Fatalf("read failure ended release in %s: %s", row.Phase, logs)
		}
		select {
		case fn := <-wake:
			fn()
		default:
			t.Fatal("no recovery wake")
		}
		want := store.PhaseStopped
		if recoverRead {
			w.ledger.readFailure = nil
			want = phaseDone
		}
		logs = w.pass()
		if got := w.flowOf(runEpic).Epic.Phase; got != want {
			t.Fatalf("got %s, want %s: %s", got, want, logs)
		}
	}
}
