package store

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

// This file checks the upkeep authorization store: a grant stores its owner's words once per repository, a revoke ends
// the live grant and returns the upkeep epics that have not settled, and the listing shows every grant newest first.
// The times are unix seconds the test gives the store, so no test reads a clock.

const (
	upkeepAuthRepo = "/work/upkeep-auth-repo"
	upkeepAuthEpic = "orrery-5e6f7a8/upkeep-auth"
)

func TestUpkeepAuthorizationStore_GrantRevokeList(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	grantedAt := time.Unix(1_700_007_000, 0)
	created := time.Unix(1_700_007_100, 0)
	revokedAt := time.Unix(1_700_007_200, 0)

	if _, err := s.GrantUpkeep(ctx, upkeepAuthRepo, " \t", grantedAt); err == nil {
		t.Fatal("GrantUpkeep with blank words: err = nil, want a refusal")
	}
	if listed, err := s.UpkeepAuthorizations(ctx); err != nil || len(listed) != 0 {
		t.Fatalf("UpkeepAuthorizations after a refused grant = %d, %v, want none", len(listed), err)
	}

	first, err := s.GrantUpkeep(ctx, upkeepAuthRepo, "Fix the failure ledger items.", grantedAt)
	if err != nil {
		t.Fatalf("GrantUpkeep: %v", err)
	}
	if first.Repository != upkeepAuthRepo || first.Words != "Fix the failure ledger items." ||
		!first.Granted.Equal(grantedAt) || !first.Revoked.IsZero() {
		t.Fatalf("GrantUpkeep = %+v, want the repository, the words and the grant time, live", first)
	}
	live, found, err := s.LiveUpkeepAuthorization(ctx, upkeepAuthRepo)
	if err != nil || !found || live.ID != first.ID || live.Words != first.Words {
		t.Fatalf("LiveUpkeepAuthorization = %+v, %t, %v, want the grant just made", live, found, err)
	}

	_, err = s.GrantUpkeep(ctx, upkeepAuthRepo, "Grant again.", created)
	if !errors.Is(err, ErrUpkeepGranted) || !strings.Contains(err.Error(), "Fix the failure ledger items.") {
		t.Fatalf("second GrantUpkeep: err = %v, want ErrUpkeepGranted naming the live grant's words", err)
	}

	createEpic(t, s, EpicRow{
		ID: upkeepAuthEpic, Repository: upkeepAuthRepo, Title: "Synthetic upkeep epic", Phase: "accepted",
		Created: created, Changed: created,
	})
	if err = s.RecordFailure(ctx, FailureRecord{
		Epic: upkeepAuthEpic, Source: "gate:upkeep-auth", Commit: ledgerCommit, Ruling: FailureRulingUpkeep,
		KeyLines: "--- FAIL: TestUpkeepAuth", Identity: ledgerIdentity("TestUpkeepAuth", "synthetic failure"),
	}, created); err != nil {
		t.Fatalf("RecordFailure: %v", err)
	}
	items, err := s.FailureItems(ctx, upkeepAuthRepo)
	if err != nil || len(items) != 1 {
		t.Fatalf("FailureItems = %d, %v, want the one item the failure made", len(items), err)
	}
	item := items[0].ID
	if _, err = s.fixtureExec(ctx,
		`INSERT INTO upkeep_epics (epic, repository, authorization, created) VALUES (?, ?, ?, ?)`,
		upkeepAuthEpic, upkeepAuthRepo, first.ID, created.Unix()); err != nil {
		t.Fatalf("insert upkeep epic: %v", err)
	}
	if _, err = s.fixtureExec(ctx,
		`INSERT INTO upkeep_epic_items (epic, item) VALUES (?, ?)`, upkeepAuthEpic, item); err != nil {
		t.Fatalf("insert upkeep epic item: %v", err)
	}

	revoked, err := s.RevokeUpkeep(ctx, upkeepAuthRepo, "Stop the upkeep.", revokedAt)
	if err != nil {
		t.Fatalf("RevokeUpkeep: %v", err)
	}
	if revoked.ID != first.ID || !revoked.Revoked.Equal(revokedAt) || revoked.RevokeWords != "Stop the upkeep." {
		t.Fatalf("RevokeUpkeep = %+v, want the grant revoked at %v with its words", revoked, revokedAt)
	}
	if len(revoked.Epics) != 1 || revoked.Epics[0].Epic != upkeepAuthEpic ||
		!slices.Equal(revoked.Epics[0].Items, []int64{item}) || !revoked.Epics[0].Settled.IsZero() {
		t.Fatalf("RevokeUpkeep epics = %+v, want the one unsettled upkeep epic %s with its item",
			revoked.Epics, upkeepAuthEpic)
	}
	if _, found, err = s.LiveUpkeepAuthorization(ctx, upkeepAuthRepo); err != nil || found {
		t.Fatalf("LiveUpkeepAuthorization after revoke: found = %t, err = %v, want none", found, err)
	}
	_, err = s.RevokeUpkeep(ctx, upkeepAuthRepo, "Stop again.", revokedAt)
	if !errors.Is(err, ErrNoUpkeepAuthorization) {
		t.Fatalf("second RevokeUpkeep: err = %v, want ErrNoUpkeepAuthorization", err)
	}

	second, err := s.GrantUpkeep(ctx, upkeepAuthRepo, "Fix the ledger again.", revokedAt)
	if err != nil || second.ID == first.ID {
		t.Fatalf("GrantUpkeep after a revoke = %+v, %v, want a new grant", second, err)
	}

	listed, err := s.UpkeepAuthorizations(ctx)
	if err != nil || len(listed) != 2 || listed[0].ID != second.ID || listed[1].ID != first.ID {
		t.Fatalf("UpkeepAuthorizations = %+v, %v, want the new grant then the revoked one", listed, err)
	}
	if got := listed[1]; got.Words != "Fix the failure ledger items." || got.RevokeWords != "Stop the upkeep." ||
		!got.Revoked.Equal(revokedAt) || len(got.Epics) != 1 || got.Epics[0].Epic != upkeepAuthEpic {
		t.Fatalf("the revoked grant in the listing = %+v, want its words, its revoke and its epic", got)
	}
	if got := listed[0]; got.Words != "Fix the ledger again." || !got.Revoked.IsZero() || len(got.Epics) != 0 {
		t.Fatalf("the live grant in the listing = %+v, want its words and no epics", got)
	}
}
