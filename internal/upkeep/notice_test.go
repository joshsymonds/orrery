package upkeep_test

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/route"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
	"github.com/joshsymonds/orrery/internal/upkeep"
)

const (
	noticeRepo   = "/work/upkeep-notice-repo"
	noticeLedger = "orrery-7c8d9e0/upkeep-ledger"
	noticeEpic   = "orrery-7c8d9e0/upkeep-made"
	noticeDraft  = "orrery-7c8d9e0/upkeep-draft"
)

// fakeRouter stands in for the router under the pass. It keeps each notice the pass routes, in the order it routed
// them.
type fakeRouter struct {
	notices []route.Notice
}

func (r *fakeRouter) Notify(_ context.Context, n route.Notice) {
	r.notices = append(r.notices, n)
}

// fakeClock stands in for the clock under the pass. It reads the instant it holds.
type fakeClock struct {
	at time.Time
}

func (c *fakeClock) now() time.Time {
	return c.at
}

// openNoticeStore returns a new store file's store, and the path it is at.
func openNoticeStore(t *testing.T) (*store.Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "orrery.db")
	storetest.Seed(t, path)
	s, err := store.Open(t.Context(), path, storetest.NoSync())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Errorf("close store: %v", err)
		}
	})
	return s, path
}

// execRaw runs query with args on the store file at path, through a connection of its own. It writes the rows the store
// has no call to write yet: an upkeep authorization, and an upkeep notice a drafting pass sets aside.
func execRaw(t *testing.T, path, query string, args ...any) int64 {
	t.Helper()
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatalf("open %s: %v", path, err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			t.Errorf("close %s: %v", path, err)
		}
	}()
	result, err := db.ExecContext(t.Context(), query, args...)
	if err != nil {
		t.Fatalf("exec %q: %v", query, err)
	}
	id, err := result.LastInsertId()
	if err != nil {
		t.Fatalf("last insert id of %q: %v", query, err)
	}
	return id
}

// grantUpkeep inserts a live upkeep authorization for repository and returns its id.
func grantUpkeep(t *testing.T, path, repository string) int64 {
	t.Helper()
	query := "INSERT INTO upkeep_authorizations (repository, words, granted) " +
		"VALUES (?, 'Keep the ledger clear', 1700000400)"
	return execRaw(t, path, query, repository)
}

// createLedger creates the epic whose gate reports the failures the upkeep epics fix, as an accepted epic of
// repository.
func createLedger(t *testing.T, s *store.Store, repository string) {
	t.Helper()
	created := time.Unix(1_700_000_000, 0)
	if err := s.CreateEpic(t.Context(), store.EpicRow{
		ID: noticeLedger, Repository: repository, Title: "Synthetic ledger epic", Phase: "accepted", Created: created,
		Changed: created,
	}); err != nil {
		t.Fatalf("CreateEpic %s: %v", noticeLedger, err)
	}
}

// recordFailure records one occurrence of the failure of test in the ledger epic, at unix second at.
func recordFailure(t *testing.T, s *store.Store, test, source string, at int64) {
	t.Helper()
	if err := s.RecordFailure(t.Context(), store.FailureRecord{
		Epic: noticeLedger, Source: source, Commit: "commit-upkeep", Ruling: store.FailureRulingBase,
		KeyLines: "key lines of " + source,
		Identity: store.FailureIdentity{
			Package: "example.com/synthetic/upkeep", Test: test, File: "upkeep/synthetic_test.go", Sign: "sign-a",
			Kind: store.FailureKindAssertion, Description: "boom",
		},
	}, time.Unix(at, 0)); err != nil {
		t.Fatalf("RecordFailure of %s: %v", test, err)
	}
}

// itemIDs returns the id of each failure item of repository, by its test.
func itemIDs(t *testing.T, s *store.Store, repository string) map[string]int64 {
	t.Helper()
	items, err := s.FailureItems(t.Context(), repository)
	if err != nil {
		t.Fatalf("FailureItems(%q): %v", repository, err)
	}
	ids := make(map[string]int64, len(items))
	for _, item := range items {
		ids[item.Identity.Test] = item.ID
	}
	return ids
}

// requireNames fails the test unless text names each of names.
func requireNames(t *testing.T, what, text string, names ...string) {
	t.Helper()
	for _, name := range names {
		if !strings.Contains(text, name) {
			t.Fatalf("%s = %q, want it to name %q", what, text, name)
		}
	}
}

// TestUpkeepNoticePass_RoutesEachKindOnce checks that a pass routes each untold upkeep notice of each kind once, with
// the text it says, oldest first, and that a later pass routes none of them again.
func TestUpkeepNoticePass_RoutesEachKindOnce(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s, path := openNoticeStore(t)
	authorization := grantUpkeep(t, path, noticeRepo)
	createLedger(t, s, noticeRepo)
	recordFailure(t, s, "TestOpenOne", "gate:one", 1_700_000_200)
	recordFailure(t, s, "TestOpenTwo", "gate:two", 1_700_000_210)
	ids := itemIDs(t, s, noticeRepo)

	// A drafting run that ends failed stores a draft_failed notice, and an epic made of an open item stores an
	// epic_created notice. Set aside is written by a later task, so its notice is stored here.
	if err := s.StartUpkeepDraft(ctx, store.UpkeepDraft{
		Step: noticeDraft, Repository: noticeRepo, Authorization: authorization, Started: time.Unix(1_700_000_300, 0),
	}); err != nil {
		t.Fatalf("StartUpkeepDraft: %v", err)
	}
	if err := s.EndUpkeepDraft(
		ctx, noticeDraft, store.UpkeepDraftFailed, "no contract passed", time.Unix(1_700_000_310, 0),
	); err != nil {
		t.Fatalf("EndUpkeepDraft: %v", err)
	}
	if err := s.RecordUpkeepEpic(
		ctx, noticeEpic, noticeRepo, authorization, []int64{ids["TestOpenOne"]}, time.Unix(1_700_000_320, 0),
	); err != nil {
		t.Fatalf("RecordUpkeepEpic: %v", err)
	}
	execRaw(t, path,
		`INSERT INTO upkeep_notices (repository, kind, epic, items, text, at) VALUES (?, ?, '', ?, ?, ?)`,
		noticeRepo, store.UpkeepNoticeSetAside, fmt.Sprintf("[%d]", ids["TestOpenTwo"]),
		fmt.Sprintf("Set aside failure item %d (TestOpenTwo): not a ledger fix", ids["TestOpenTwo"]),
		1_700_000_330,
	)

	untold, err := s.UpkeepNotices(ctx)
	if err != nil {
		t.Fatalf("UpkeepNotices: %v", err)
	}
	if len(untold) != 3 {
		t.Fatalf("untold upkeep notices = %d, want 3", len(untold))
	}
	router := &fakeRouter{}
	clk := &fakeClock{at: time.Unix(1_700_000_600, 0)}
	pass := upkeep.NewNoticePass(upkeep.Config{Store: s, Router: router, Now: clk.now})

	pass.Once(ctx)

	if len(router.notices) != len(untold) {
		t.Fatalf("routed notices = %d, want %d", len(router.notices), len(untold))
	}
	keys := make(map[string]bool, len(router.notices))
	for i, n := range router.notices {
		if n.Source.Kind != upkeep.SourceKind {
			t.Fatalf("routed notice %d has source kind %q, want %q", i, n.Source.Kind, upkeep.SourceKind)
		}
		desk, err := n.Desk(ctx)
		if err != nil {
			t.Fatalf("desk notice %d: %v", i, err)
		}
		if desk.Body != untold[i].Text {
			t.Fatalf("routed notice %d says %q, want the notice's text %q", i, desk.Body, untold[i].Text)
		}
		keys[n.Key.Epic] = true
	}
	if len(keys) != len(untold) {
		t.Fatalf("routed notices have %d distinct keys, want %d", len(keys), len(untold))
	}
	if rest, err := s.UpkeepNotices(ctx); err != nil || len(rest) != 0 {
		t.Fatalf("untold upkeep notices after the pass = %+v, %v; want none", rest, err)
	}

	pass.Once(ctx)

	if len(router.notices) != len(untold) {
		t.Fatalf("routed notices after a later pass = %d, want %d", len(router.notices), len(untold))
	}
}

// TestUpkeepEpicVisibleNotice_NamesRepositoryAndItems checks that the notice of an upkeep epic made with
// RecordUpkeepEpic is routed with the repository, the epic and each item it fixes named, on the desk and in the push.
func TestUpkeepEpicVisibleNotice_NamesRepositoryAndItems(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s, path := openNoticeStore(t)
	authorization := grantUpkeep(t, path, noticeRepo)
	createLedger(t, s, noticeRepo)
	recordFailure(t, s, "TestOpenOne", "gate:one", 1_700_000_200)
	recordFailure(t, s, "TestOpenTwo", "gate:two", 1_700_000_210)
	ids := itemIDs(t, s, noticeRepo)
	items := []int64{ids["TestOpenOne"], ids["TestOpenTwo"]}
	if err := s.RecordUpkeepEpic(
		ctx, noticeEpic, noticeRepo, authorization, items, time.Unix(1_700_000_220, 0),
	); err != nil {
		t.Fatalf("RecordUpkeepEpic: %v", err)
	}
	router := &fakeRouter{}
	pass := upkeep.NewNoticePass(upkeep.Config{
		Store: s, Router: router, Now: (&fakeClock{at: time.Unix(1_700_000_230, 0)}).now,
	})

	pass.Once(ctx)

	if len(router.notices) != 1 {
		t.Fatalf("routed notices = %d, want 1", len(router.notices))
	}
	desk, err := router.notices[0].Desk(ctx)
	if err != nil {
		t.Fatalf("desk notice: %v", err)
	}
	push, err := router.notices[0].Push(ctx)
	if err != nil {
		t.Fatalf("push notice: %v", err)
	}
	names := []string{
		noticeRepo, noticeEpic,
		fmt.Sprintf("failure item %d (TestOpenOne)", items[0]),
		fmt.Sprintf("failure item %d (TestOpenTwo)", items[1]),
	}
	requireNames(t, "desk body", desk.Body, names...)
	requireNames(t, "push summary", push.Summary, names...)
}
