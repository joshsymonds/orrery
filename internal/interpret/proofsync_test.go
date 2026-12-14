package interpret

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestProofSyncStages(t *testing.T) {
	t.Parallel()
	f, act := newComposition(t)
	run := func(mode, origin, account string) {
		t.Helper()
		f.mode = mode
		act.Run.Result = fmt.Sprintf(
			`{"base":%q,"origin":%q,"merge":%q,"account":%q}`,
			f.epic.Base,
			origin,
			act.Run.Revision,
			account,
		)
		if err := f.runner().advanceTakeMain(t.Context(), f.epic, act, time.Time{}); err != nil {
			t.Fatal(err)
		}
	}
	run("waiting", "main", "resolver")
	if f.syncEnd.Outcome != "" || f.key.Stage != "take_main" {
		t.Fatalf("outstanding %+v", f.syncEnd)
	}
	f.prior = f.key
	run("red", "main", "resolver")
	if f.key != f.prior || f.syncEnd.Outcome != outcomeFailed || f.syncEnd.Merge != "" ||
		nodeGit(t, f.epic.Repository, "rev-parse", nodeBranchName) != f.epic.StoredBase {
		t.Fatalf("restart %+v", f.syncEnd)
	}
	run("stale", "next", "resolver")
	if f.key == f.prior || !strings.Contains(f.syncEnd.Output, "missing") {
		t.Fatalf("changed selection basis %+v", f.syncEnd)
	}
	f.prior = f.key
	run("stale", "next", "edited")
	if f.key == f.prior || f.syncEnd.Outcome != outcomeFailed {
		t.Fatalf("resolver edit %+v", f.syncEnd)
	}
	run("scope", "next", "edited")
	if f.syncEnd.Outcome != outcomePassed || f.syncEnd.Merge != act.Run.Revision ||
		!strings.Contains(f.syncEnd.Output, "unaffected by origin") || !strings.Contains(f.syncEnd.Output, "carried") ||
		nodeGit(t, f.epic.Repository, "rev-parse", nodeBranchName) != act.Run.Revision {
		t.Fatalf("sync %+v", f.syncEnd)
	}
}
