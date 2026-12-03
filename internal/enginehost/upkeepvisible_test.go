package enginehost

import (
	"testing"
	"time"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// upkeepVisibleEpic is the upkeep epic of the visibility test. epicServiceID is the ordinary epic beside it.
const upkeepVisibleEpic = "synthetic-repo-0a1b2c3/upkeep-visible"

// TestUpkeepEpicVisible_ListEpics checks that ListEpics marks the upkeep epic, which an upkeep authorization made over one
// ledger item, and leaves the ordinary epic of the same repository unmarked.
func TestUpkeepEpicVisible_ListEpics(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := epicTestStore(t)
	repo := stepGitTestRepo(t)
	upkeepDriverSeedEpic(t, st, repo)
	items := upkeepDriverFailures(t, st, repo)
	upkeepDriverEpic(t, st, repo, upkeepVisibleEpic)
	at := time.Unix(contractEpicAt, 0)
	authorization, err := st.GrantUpkeep(ctx, repo, upkeepDriverWords, at)
	if err != nil {
		t.Fatalf("GrantUpkeep: %v", err)
	}
	if err = st.RecordUpkeepEpic(ctx, upkeepVisibleEpic, repo, authorization.ID, items[:1], at); err != nil {
		t.Fatalf("RecordUpkeepEpic: %v", err)
	}

	client := newEpicsClient(t, startEpicServer(t, st))
	listed, err := client.ListEpics(ctx, connect.NewRequest(&v1.ListEpicsRequest{}))
	if err != nil {
		t.Fatalf("ListEpics: %v", err)
	}
	upkeep := map[string]bool{}
	for _, summary := range listed.Msg.GetEpics() {
		upkeep[summary.GetId()] = summary.GetUpkeep()
	}
	if len(upkeep) != 2 {
		t.Fatalf("ListEpics lists %d epics, want the upkeep epic and the ordinary one", len(upkeep))
	}
	if !upkeep[upkeepVisibleEpic] {
		t.Errorf("ListEpics marks %s as upkeep = false, want true", upkeepVisibleEpic)
	}
	if upkeep[epicServiceID] {
		t.Errorf("ListEpics marks %s as upkeep = true, want false", epicServiceID)
	}
}
