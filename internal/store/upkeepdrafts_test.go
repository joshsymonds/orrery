package store

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// This file checks the upkeep drafting store: the drafting slot a repository holds, the ledger mark a drafting run reads,
// the drafting runs it records, and the upkeep epic a run makes over failure items. The records are invented and their
// times are unix seconds the test gives the store, so no test reads a clock. Authorizations, set asides and upkeep epics
// are inserted straight into their tables, so each test needs only the writes it checks.

const (
	upkeepEpicOne = "orrery-8d9e0f1/upkeep-one"
	upkeepStep    = "orrery-8d9e0f1/upkeep-draft"
)

// upkeepGrant inserts a live upkeep authorization for repository and returns its id.
func upkeepGrant(t *testing.T, s *Store, repository string) int64 {
	t.Helper()
	result, err := s.fixtureExec(
		context.Background(),
		`INSERT INTO upkeep_authorizations (repository, words, granted) VALUES (?, 'Keep the ledger clear', 1700000400)`,
		repository,
	)
	if err != nil {
		t.Fatalf("insert upkeep authorization of %s: %v", repository, err)
	}
	id, err := result.LastInsertId()
	if err != nil {
		t.Fatalf("upkeep authorization id: %v", err)
	}
	return id
}

// upkeepSetAside sets item aside the way the drafting pass does: its state is set aside and an upkeep_set_asides row
// records why.
func upkeepSetAside(t *testing.T, s *Store, item int64) {
	t.Helper()
	ctx := context.Background()
	at := time.Unix(1_700_000_500, 0)
	if err := s.SetFailureState(ctx, item, FailureSetAside, "Set aside by the drafting pass", at); err != nil {
		t.Fatalf("set failure item %d aside: %v", item, err)
	}
	if _, err := s.fixtureExec(
		ctx,
		`INSERT INTO upkeep_set_asides (item, reason, step, at) VALUES (?, 'Not a ledger fix', 'step-set-aside', 1700000500)`,
		item,
	); err != nil {
		t.Fatalf("insert the set aside of failure item %d: %v", item, err)
	}
}

// upkeepCount returns the value of the one-column count query, failing the test on error.
func upkeepCount(t *testing.T, s *Store, query string, args ...any) int {
	t.Helper()
	var n int
	if err := s.read.QueryRowContext(context.Background(), query, args...).Scan(&n); err != nil {
		t.Fatalf("count %q: %v", query, err)
	}
	return n
}

// upkeepMark returns the ledger mark of repository, failing the test on error.
func upkeepMark(t *testing.T, s *Store, repository string) string {
	t.Helper()
	mark, err := s.UpkeepLedgerMark(context.Background(), repository)
	if err != nil {
		t.Fatalf("UpkeepLedgerMark(%q): %v", repository, err)
	}
	return mark
}

// TestUpkeepDriverStartsEpicStore_SlotAndMark checks that a running drafting step and an unsettled upkeep epic each hold
// the repository's drafting slot, and that the ledger mark moves on a new open item or occurrence but not on an
// occurrence of a set-aside item.
func TestUpkeepDriverStartsEpicStore_SlotAndMark(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	authorization := upkeepGrant(t, s, ledgerRepo)
	createLedgerEpic(t, s, ledgerEpicA, ledgerRepo)
	createLedgerEpic(t, s, upkeepEpicOne, ledgerRepo)
	assertSlot := func(when, repository string, wantHeld bool, wantBy string) {
		t.Helper()
		held, by, err := s.UpkeepSlot(ctx, repository)
		if err != nil {
			t.Fatalf("UpkeepSlot(%q) %s: %v", repository, when, err)
		}
		if held != wantHeld || by != wantBy {
			t.Fatalf("UpkeepSlot(%q) %s = %v, %q, want %v, %q", repository, when, held, by, wantHeld, wantBy)
		}
	}
	assertMark := func(when, want string) {
		t.Helper()
		if mark := upkeepMark(t, s, ledgerRepo); mark != want {
			t.Fatalf("mark %s = %q, want %q", when, mark, want)
		}
	}

	assertSlot("with nothing running", ledgerRepo, false, "")
	assertMark("with no open items", "")

	recordLedger(t, s, ledgerEpicA, "gate:one", ledgerIdentity("TestOpenOne", "boom"), 1_700_000_200)
	assertMark("after a new open item", "1:1")
	recordLedger(t, s, ledgerEpicA, "gate:two", ledgerIdentity("TestOpenOne", "boom"), 1_700_000_210)
	assertMark("after an occurrence of an open item", "1:2")
	recordLedger(t, s, ledgerEpicA, "gate:three", ledgerIdentity("TestOpenTwo", "boom two"), 1_700_000_220)
	assertMark("after a second open item", "1:2,2:1")

	upkeepSetAside(t, s, 2)
	assertMark("after item 2 is set aside", "1:2")
	recordLedger(t, s, ledgerEpicA, "gate:four", ledgerIdentity("TestOpenTwo", "boom two"), 1_700_000_230)
	if got := upkeepCount(t, s, `SELECT COUNT(*) FROM failure_occurrences WHERE item = 2`); got != 2 {
		t.Fatalf("occurrences of set-aside item 2 = %d, want 2", got)
	}
	assertMark("after an occurrence of set-aside item 2", "1:2")

	if err := s.StartUpkeepDraft(ctx, UpkeepDraft{
		Step: upkeepStep, Repository: ledgerRepo, Authorization: authorization, Mark: "1:2",
		Started: time.Unix(1_700_000_600, 0),
	}); err != nil {
		t.Fatalf("StartUpkeepDraft: %v", err)
	}
	assertSlot("while the draft runs", ledgerRepo, true, upkeepStep)
	assertSlot("for another repository while the draft runs", ledgerOtherRepo, false, "")
	if running, err := s.RunningUpkeepDrafts(ctx); err != nil || len(running) != 1 || running[0].Step != upkeepStep {
		t.Fatalf("RunningUpkeepDrafts = %v, %v, want the one draft %s", running, err, upkeepStep)
	}
	if err := s.EndUpkeepDraft(ctx, upkeepStep, UpkeepDraftNone, "Nothing open to fix",
		time.Unix(1_700_000_700, 0)); err != nil {
		t.Fatalf("EndUpkeepDraft: %v", err)
	}
	assertSlot("after the draft ends", ledgerRepo, false, "")

	if _, err := s.fixtureExec(ctx,
		`INSERT INTO upkeep_epics (epic, repository, authorization, created) VALUES (?, ?, ?, 1700000800)`,
		upkeepEpicOne, ledgerRepo, authorization); err != nil {
		t.Fatalf("insert upkeep epic: %v", err)
	}
	assertSlot("while the upkeep epic is unsettled", ledgerRepo, true, upkeepEpicOne)
	assertSlot("for another repository while the upkeep epic is unsettled", ledgerOtherRepo, false, "")
	if _, err := s.fixtureExec(ctx,
		`UPDATE upkeep_epics SET settled = 1700000900, settled_phase = 'released' WHERE epic = ?`,
		upkeepEpicOne); err != nil {
		t.Fatalf("settle upkeep epic: %v", err)
	}
	assertSlot("after the upkeep epic settles", ledgerRepo, false, "")
}

// TestUpkeepDriverStartsEpicStore_RecordEpicMarksFixing checks that RecordUpkeepEpic stores the epic and its items, moves
// each open or set-aside item to fixing, drops the set aside of a set-aside item and stores an epic_created notice that
// names the repository and each item. It checks that an item of another repository is refused with nothing written.
func TestUpkeepDriverStartsEpicStore_RecordEpicMarksFixing(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	authorization := upkeepGrant(t, s, ledgerRepo)
	createLedgerEpic(t, s, ledgerEpicA, ledgerRepo)
	createLedgerEpic(t, s, ledgerEpicB, ledgerOtherRepo)
	createLedgerEpic(t, s, upkeepEpicOne, ledgerRepo)
	recordLedger(t, s, ledgerEpicA, "gate:one", ledgerIdentity("TestOpenItem", "open failure"), 1_700_000_200)
	recordLedger(t, s, ledgerEpicA, "gate:two", ledgerIdentity("TestSetAsideItem", "set aside failure"), 1_700_000_210)
	upkeepSetAside(t, s, 2)
	recordLedger(t, s, ledgerEpicB, "gate:three", ledgerIdentity("TestForeignItem", "foreign failure"), 1_700_000_220)
	at := time.Unix(1_700_000_800, 0)

	err := s.RecordUpkeepEpic(ctx, upkeepEpicOne, ledgerRepo, authorization, []int64{1, 3}, at)
	if err == nil || !strings.Contains(err.Error(), "failure item 3") {
		t.Fatalf("RecordUpkeepEpic with a foreign item: err = %v, want a refusal naming failure item 3", err)
	}
	states := map[int64]string{}
	for _, item := range append(ledgerItems(t, s, ledgerRepo, 2), ledgerItems(t, s, ledgerOtherRepo, 1)...) {
		states[item.ID] = item.State
	}
	if states[1] != FailureOpen || states[2] != FailureSetAside || states[3] != FailureOpen {
		t.Fatalf("states after the refusal = %v, want item 1 open, item 2 set aside, item 3 open", states)
	}
	if n := upkeepCount(t, s, `SELECT COUNT(*) FROM upkeep_epics`); n != 0 {
		t.Fatalf("upkeep epics after the refusal = %d, want 0", n)
	}
	if n := upkeepCount(t, s, `SELECT COUNT(*) FROM upkeep_epic_items`); n != 0 {
		t.Fatalf("upkeep epic items after the refusal = %d, want 0", n)
	}
	if notices, err := sqlcgen.New(s.read).ListUntoldUpkeepNotices(ctx); err != nil || len(notices) != 0 {
		t.Fatalf("untold notices after the refusal = %v, %v, want none", notices, err)
	}

	if err = s.RecordUpkeepEpic(ctx, upkeepEpicOne, ledgerRepo, authorization, []int64{1, 2}, at); err != nil {
		t.Fatalf("RecordUpkeepEpic: %v", err)
	}
	for _, item := range ledgerItems(t, s, ledgerRepo, 2) {
		if item.State != FailureFixing || !strings.Contains(item.Words, upkeepEpicOne) {
			t.Fatalf("item %d = state %q, words %q, want fixing, naming %s",
				item.ID, item.State, item.Words, upkeepEpicOne)
		}
	}
	if n := upkeepCount(t, s, `SELECT COUNT(*) FROM upkeep_set_asides WHERE item = 2`); n != 0 {
		t.Fatalf("set asides of item 2 after the epic = %d, want 0", n)
	}
	if n := upkeepCount(t, s, `SELECT COUNT(*) FROM upkeep_epic_items WHERE epic = ?`, upkeepEpicOne); n != 2 {
		t.Fatalf("items of upkeep epic = %d, want 2", n)
	}
	if n := upkeepCount(t, s,
		`SELECT COUNT(*) FROM upkeep_epics WHERE epic = ? AND repository = ? AND authorization = ?`,
		upkeepEpicOne, ledgerRepo, authorization); n != 1 {
		t.Fatalf("upkeep epic rows = %d, want 1", n)
	}
	notices, err := sqlcgen.New(s.read).ListUntoldUpkeepNotices(ctx)
	if err != nil || len(notices) != 1 {
		t.Fatalf("untold notices = %v, %v, want the one epic_created notice", notices, err)
	}
	notice := notices[0]
	if notice.Kind != UpkeepNoticeEpicCreated || notice.Repository != ledgerRepo || notice.Epic != upkeepEpicOne {
		t.Fatalf("notice = kind %q, repository %q, epic %q, want epic_created of %s about %s",
			notice.Kind, notice.Repository, notice.Epic, ledgerRepo, upkeepEpicOne)
	}
	if notice.Items != "[1,2]" {
		t.Fatalf("notice items = %s, want [1,2]", notice.Items)
	}
	for _, want := range []string{ledgerRepo, "failure item 1 (TestOpenItem)", "failure item 2 (TestSetAsideItem)"} {
		if !strings.Contains(notice.Text, want) {
			t.Fatalf("notice text %q does not name %q", notice.Text, want)
		}
	}
}

// TestUpkeepDriverStartsEpicStore_EndDraftKeepsOutcome checks that EndUpkeepDraft stores the outcome and why of a run,
// that a failed run stores a draft_failed notice naming its step and why while another outcome stores none, that a
// refused outcome ends nothing, and that the reads return the runs ended and the newest run.
func TestUpkeepDriverStartsEpicStore_EndDraftKeepsOutcome(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	authorization := upkeepGrant(t, s, ledgerRepo)
	const (
		failedStep = "orrery-9e0f1a2/upkeep-failed"
		noneStep   = "orrery-9e0f1a2/upkeep-none"
		failedWhy  = "the gate box was unreachable"
		noneWhy    = "nothing open to fix"
	)
	start := func(step string, at int64) {
		t.Helper()
		if err := s.StartUpkeepDraft(ctx, UpkeepDraft{
			Step: step, Repository: ledgerRepo, Authorization: authorization, Mark: "1:2", Started: time.Unix(at, 0),
		}); err != nil {
			t.Fatalf("StartUpkeepDraft %s: %v", step, err)
		}
	}
	running := func() []string {
		t.Helper()
		drafts, err := s.RunningUpkeepDrafts(ctx)
		if err != nil {
			t.Fatalf("RunningUpkeepDrafts: %v", err)
		}
		steps := make([]string, 0, len(drafts))
		for _, draft := range drafts {
			steps = append(steps, draft.Step)
		}
		return steps
	}

	start(failedStep, 1_700_000_600)
	if err := s.EndUpkeepDraft(ctx, failedStep, UpkeepDraftFailed, failedWhy, time.Unix(1_700_000_700, 0)); err != nil {
		t.Fatalf("EndUpkeepDraft %s: %v", failedStep, err)
	}
	if steps := running(); len(steps) != 0 {
		t.Fatalf("running drafts after the failed run = %v, want none", steps)
	}
	notices, err := sqlcgen.New(s.read).ListUntoldUpkeepNotices(ctx)
	if err != nil || len(notices) != 1 {
		t.Fatalf("untold notices after the failed run = %v, %v, want one", notices, err)
	}
	if notices[0].Kind != UpkeepNoticeDraftFailed || notices[0].Repository != ledgerRepo {
		t.Fatalf("notice = kind %q, repository %q, want draft_failed of %s",
			notices[0].Kind, notices[0].Repository, ledgerRepo)
	}
	for _, want := range []string{failedStep, failedWhy} {
		if !strings.Contains(notices[0].Text, want) {
			t.Fatalf("notice text %q does not name %q", notices[0].Text, want)
		}
	}

	start(noneStep, 1_700_000_800)
	if err = s.EndUpkeepDraft(ctx, noneStep, "running", "", time.Unix(1_700_000_850, 0)); err == nil {
		t.Fatalf("EndUpkeepDraft with outcome running: err = nil, want a refusal")
	}
	if steps := running(); len(steps) != 1 || steps[0] != noneStep {
		t.Fatalf("running drafts after a refused outcome = %v, want %s still running", steps, noneStep)
	}
	if err = s.EndUpkeepDraft(ctx, noneStep, UpkeepDraftNone, noneWhy, time.Unix(1_700_000_900, 0)); err != nil {
		t.Fatalf("EndUpkeepDraft %s: %v", noneStep, err)
	}
	if n := upkeepCount(t, s, `SELECT COUNT(*) FROM upkeep_notices`); n != 1 {
		t.Fatalf("notices after a run that ended none = %d, want the one draft_failed notice", n)
	}
	if err = s.EndUpkeepDraft(ctx, noneStep, UpkeepDraftNone, noneWhy, time.Unix(1_700_000_950, 0)); err == nil {
		t.Fatalf("EndUpkeepDraft of an ended run: err = nil, want a refusal")
	}
	last, ok, err := s.LastUpkeepDraft(ctx, ledgerRepo)
	if err != nil || !ok {
		t.Fatalf("LastUpkeepDraft = %v, %v, %v, want the newest run", last, ok, err)
	}
	if last.Step != noneStep || last.Outcome != UpkeepDraftNone || last.Why != noneWhy ||
		!last.Ended.Equal(time.Unix(1_700_000_900, 0)) {
		t.Fatalf("LastUpkeepDraft = %+v, want %s ended none because %q at 1700000900", last, noneStep, noneWhy)
	}
	if _, ok, err = s.LastUpkeepDraft(ctx, ledgerOtherRepo); err != nil || ok {
		t.Fatalf("LastUpkeepDraft of another repository = %v, %v, want none", ok, err)
	}
}
