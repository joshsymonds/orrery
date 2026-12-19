package interpret

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/build"
	"github.com/joshsymonds/orrery/internal/fleetctl"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

func TestShipperSelectionSurvivesArrivals(t *testing.T) {
	t.Parallel()
	w := twoReleaseWorld(t)
	log := w.pass()
	calls := w.fakes.steps.calls
	if len(calls) != 1 || calls[0].Role != "shipper" {
		t.Fatalf("no decision: %s", log)
	}
	w.endStep(
		calls[0].ID,
		"done",
		"done",
		map[string]any{"status": "done", "members": []string{releaseSecondEpic}, "reason": "unblock dependents"},
	)
	w.pass()
	for _, suffix := range []string{"third", "fourth"} {
		w.createEpic("orrery-1a2b3c4/"+suffix, store.PhaseClean, tagStep())
		w.pass()
	}
	selection, err := w.s.Shipping(t.Context(), releaseSecondEpic)
	if err != nil || selection.State != store.ShippingSelected || selection.Reason != "unblock dependents" ||
		!slices.Equal(selection.Members, []string{releaseSecondEpic}) {
		t.Fatalf("selection %+v %v", selection, err)
	}
	if got := w.fakes.steps.calls; len(got) != 2 || got[1].Epic != releaseSecondEpic || got[1].ReadOnly {
		t.Fatalf("expected one selected publisher: %+v %s", got, w.logs)
	}
	if len(releaseRunsOf(w.flowOf(runEpic).Releases, store.ReleasePartCandidate)) != 0 {
		t.Fatal("prepared unselected work")
	}
}

func twoReleaseWorld(t *testing.T) *releaseWorld {
	t.Helper()
	w := newReleaseWorld(t, &recordingEnding{})
	mergeRemote(t, w.repo)
	nodeEpicBranch(t, w.repo, "epic.txt")
	nodeGit(t, w.repo, "branch", releaseSecondBranch, "main")
	w.createEpic(runEpic, store.PhaseClean, tagStep())
	w.createEpic(releaseSecondEpic, store.PhaseClean, tagStep())
	return w
}

// releaseOverlap holds the second Change's first listing until the first add owns the repository lock.
type releaseOverlap struct {
	hostexec.Host
	adding chan string

	// Only the second Change's drive writes these. The test reads them after the drives settle.
	path       string
	listLocked bool
	listing    string
}

func (h *releaseOverlap) locked(ctx context.Context, call hostexec.GitCall) {
	owner, _ := fleetctl.OwnerOf(ctx)
	switch {
	case owner.Epic == runEpic && call.Args[1] == "add":
		h.adding <- call.Args[3]
	case owner.Epic == releaseSecondEpic && call.Args[1] == "list" && h.listing == "":
		h.listLocked = true
	}
}

func (h *releaseOverlap) Git(ctx context.Context, call hostexec.GitCall) ([]byte, error) {
	owner, _ := fleetctl.OwnerOf(ctx)
	if owner.Epic != releaseSecondEpic || h.path != "" ||
		!slices.Equal(call.Args, []string{"worktree", "list", "--porcelain"}) {
		return h.Host.Git(ctx, call)
	}
	h.path = <-h.adding
	out, err := h.Host.Git(ctx, call)
	if err != nil {
		return out, fmt.Errorf("list during release preparation: %w", err)
	}
	h.listing = string(out)
	return out, nil
}

func TestConcurrentReleasePreparationIsolation(t *testing.T) {
	t.Parallel()
	w := twoReleaseWorld(t)
	local := hostexec.NewLocal()
	h := &releaseOverlap{Host: local, adding: make(chan string)}
	local.WorktreeLocked = h.locked
	// Exercise the underlying worktree lock independently of publication.
	done := make(chan error, 2)
	for _, id := range []string{runEpic, releaseSecondEpic} {
		ctx := fleetctl.WithOwner(t.Context(), fleetctl.Owner{Epic: id, Seq: 1})
		path := w.stepWorktree(build.Slug(id))
		go func() { done <- build.AddWorktree(ctx, h, w.repo, path, "main") }()
	}
	for range 2 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	if !h.listLocked {
		t.Fatal("second preparation did not take the worktree listing lock")
	}
	if !strings.Contains(h.listing, "worktree "+h.path+"\n") {
		t.Fatalf("first listing omitted %s: %s", h.path, h.listing)
	}
	t.Log("overlapping preparations: epic-runner held the add lock at epic-second's worktree list; " +
		"the locked listing saw the completed registration, avoiding a partial commondir read")
}
