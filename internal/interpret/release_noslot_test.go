package interpret

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleetctl"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

// TestReleaseNoSlot: two clean epics with release steps, in one repository, both move to releasing, and each starts its
// release step 1 while the other's step 1 has not ended, so neither waits on the other.
func TestReleaseNoSlot(t *testing.T) {
	t.Parallel()
	w := twoReleaseWorld(t)
	w.pass()
	w.pass()
	requireLiveReleases(t, w)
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

func requireLiveReleases(t *testing.T, w *releaseWorld) {
	t.Helper()
	epics := []string{runEpic, releaseSecondEpic}
	for _, epic := range epics {
		flow := w.flowOf(epic)
		if phase := flow.Epic.Phase; phase != store.PhaseReleasing {
			t.Errorf(
				"phase of epic %s = %q, want releasing, runs=%+v releases=%+v",
				epic, phase, flow.Runs, flow.Releases,
			)
		}
	}
	if got := len(w.fakes.steps.calls); got != len(epics) {
		t.Fatalf("step starts = %d, want one release step 1 for each epic", got)
	}
	var first string
	for _, epic := range epics {
		id, started, ended := releaseStepState(t, w, epic, 1)
		if id == first {
			t.Errorf("both releases share step %s", id)
		}
		first = id
		if !started {
			t.Errorf("release step 1 of epic %s is not started, want it started while the other epic releases", epic)
		}
		if ended {
			t.Errorf("release step 1 of epic %s has ended, want it running: nothing ends a step in this test", epic)
		}
		if !slices.ContainsFunc(w.fakes.steps.calls, func(call enginehost.StepStart) bool {
			return call.ID == id && call.Epic == epic
		}) {
			t.Errorf("step %s of epic %s was not started by the runner", id, epic)
		}
		t.Logf("%s first step %s started=%t ended=%t", epic, id, started, ended)
	}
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
	w.runner.hosts = hostexec.Map{w.flowOf(runEpic).Epic.Host: h}
	w.pass()
	if !h.listLocked {
		t.Fatal("second preparation did not take the worktree listing lock")
	}
	if !strings.Contains(h.listing, "worktree "+h.path+"\n") {
		t.Fatalf("first listing omitted %s: %s", h.path, h.listing)
	}
	t.Log("overlapping preparations: epic-runner held the add lock at epic-second's worktree list; " +
		"the locked listing saw the completed registration, avoiding a partial commondir read")
	requireLiveReleases(t, w)
}

// releaseStepState returns the id of release step position of epic's release run, and whether that step is stored and
// whether it has ended.
func releaseStepState(t *testing.T, w *releaseWorld, epic string, position int) (id string, started, ended bool) {
	t.Helper()
	flow := w.flowOf(epic)
	i := slices.IndexFunc(flow.Runs, func(run store.NodeRun) bool { return run.Path == releaseNodePath })
	if i < 0 {
		t.Fatalf("epic %s has no release node run", epic)
	}
	run := flow.Runs[i]
	id = store.NodeWorkID(run.ID, run.Attempt, fmt.Sprintf("release %d", position))
	j := slices.IndexFunc(flow.Steps, func(step store.StepRow) bool { return step.ID == id })
	if j < 0 {
		return id, false, false
	}
	return id, true, flow.Steps[j].End != ""
}
