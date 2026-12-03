package enginehost

import (
	"testing"
	"time"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// upkeepVisibleEpic is the upkeep epic of the visibility test. epicServiceID is the ordinary epic beside it.
const upkeepVisibleEpic = "synthetic-repo-0a1b2c3/upkeep-visible"

// upkeepDriverWords are the owner's words the upkeep authorization was granted with.
const upkeepDriverWords = "Synthetic upkeep authorization words."

// upkeepDriverSeedEpic stores epicServiceID as an accepted epic of repo, so the repository has an epic to take its id
// prefix from, and no contract holds it. It fails the test on error.
func upkeepDriverSeedEpic(t *testing.T, st *store.Store, repo string) {
	t.Helper()
	upkeepDriverEpic(t, st, repo, epicServiceID)
}

// upkeepDriverEpic stores id as an accepted epic of repo, with no contract. It fails the test on error.
func upkeepDriverEpic(t *testing.T, st *store.Store, repo, id string) {
	t.Helper()
	created := time.Unix(contractEpicAt, 0)
	if err := st.CreateEpic(t.Context(), store.EpicRow{
		ID: id, Repository: repo, Title: "Epic service", Phase: epicPhaseAccepted, Created: created, Changed: created,
	}); err != nil {
		t.Fatalf("CreateEpic %s: %v", id, err)
	}
}

// upkeepDriverFailures records two failure items of repo under epicServiceID, and returns their ids in ledger order.
// It fails the test on error.
func upkeepDriverFailures(t *testing.T, st *store.Store, repo string) []int64 {
	t.Helper()
	at := time.Unix(contractEpicAt, 0)
	for _, name := range []string{"TestFlakyOne", "TestFlakyTwo"} {
		rec := store.FailureRecord{
			Epic: epicServiceID, Source: "source-" + name, Commit: contractTestMainCommit,
			Ruling: store.FailureRulingUpkeep, KeyLines: "--- FAIL: " + name,
			Identity: store.FailureIdentity{
				Package: "example.com/synthetic/pkg", Test: name, Kind: store.FailureKindHang,
				Description: "timed out under load",
			},
		}
		if err := st.RecordFailure(t.Context(), rec, at); err != nil {
			t.Fatalf("RecordFailure %s: %v", name, err)
		}
	}
	items, err := st.FailureItems(t.Context(), repo)
	if err != nil {
		t.Fatalf("FailureItems: %v", err)
	}
	ids := make([]int64, 0, len(items))
	for _, item := range items {
		ids = append(ids, item.ID)
	}
	if len(ids) != 2 {
		t.Fatalf("ledger has %d items, want 2", len(ids))
	}
	return ids
}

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
