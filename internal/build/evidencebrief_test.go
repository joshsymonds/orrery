package build

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/store"
)

// evidenceBriefWakes is the EvidenceGatherers of the brief tests. It records the epic each wake names, in order.
type evidenceBriefWakes struct {
	mu    sync.Mutex
	epics []string
}

// Wake records epic as woken.
func (w *evidenceBriefWakes) Wake(_ context.Context, epic string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.epics = append(w.epics, epic)
}

// woken returns the epics woken, in order.
func (w *evidenceBriefWakes) woken() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.epics)
}

func TestTaskCapturesDoNotFileGathererBriefs(t *testing.T) {
	t.Parallel()
	f := newPassFixture(t)
	wakes := &evidenceBriefWakes{}
	ev := enginehost.NewEvidence(enginehost.EvidenceConfig{
		Store: f.store, StateDir: f.stateDir, Briefs: f.store, Gatherers: wakes,
	})
	t.Cleanup(ev.Close)
	f.runner = New(Config{
		Store:    f.store,
		Steps:    f.steps,
		Evidence: ev,
		Checks:   f.checks,
		Getenv:   f.getenv,
		StateDir: f.stateDir,
		Now:      passClock,
	})

	f.pass()
	if check := f.lastCheck(); check.ID != f.checkID(StageRed, 0, 0) || check.Revision != f.base ||
		check.Path != store.OrdinaryReceiptPath(1, 0, StageRed, 0) {
		t.Fatalf("unexpected capture: %+v", check)
	}
	f.setBuild(store.TaskBuild{Stage: StageGreen, Base: f.base, Attempt: 1, Revision: f.base})
	f.pass()
	if check := f.lastCheck(); check.ID != f.checkID(StageGreen, 1, 0) || check.Revision != f.base ||
		check.Path != store.OrdinaryReceiptPath(1, 0, StageGreen, 0) {
		t.Fatalf("unexpected capture: %+v", check)
	}

	ev.Close()
	if runs, err := f.store.EvidenceRuns(f.ctx, passEpic); err != nil || len(runs) != 0 {
		t.Fatalf("unexpected briefs %+v: %v", runs, err)
	}
	if woken := wakes.woken(); len(woken) != 0 {
		t.Fatalf("gatherers woken = %q, want no wakes", woken)
	}
	if _, err := os.Stat(filepath.Join(f.stateDir, "evidence-worktrees")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("evidence worktrees stat = %v, want no directory added", err)
	}
}
